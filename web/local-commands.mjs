import {editingSession} from './sharedassets/live-editors.mjs';
import {localizeError, t} from './sharedweb/i18n.mjs';
import {runBusy, runStoppable, runTone, timeoutSeconds, summaryParts} from './sharedassets/command-run.mjs';
import {$, dialog} from './sharedweb/ui.mjs';
import {graphEditor} from './graph-editor.mjs';
import {sameValue} from './graph-history.mjs';
import {graphContent} from './graph-model.mjs';
import {commandSelection} from './command-selection.mjs';

import {commandData} from './local-commands-data.mjs';
import {commandList} from './local-commands-list.mjs';

const statusKeys = {
  deleted_notice: 'web.commands.deleted_notice',
  loading: 'web.commands.loading',
  saving: 'web.commands.saving',
  deleted_done: 'web.commands.deleted_done',
  saved_done: 'web.commands.saved_done',
  modified: 'web.commands.unsaved_changes',
};

// The server can normalize paths, names and aliases. Either the submitted or
// confirmed value of each field represents saved content; independent fields
// can be undone separately. This comparison never rewrites draft/history data.
function matchesSavedContent(current, {submitted, saved}) {
  if (sameValue(current, saved) || sameValue(current, submitted)) return true;
  if (!current || !submitted || !saved || [current, submitted, saved].some(value => typeof value !== 'object')) return false;
  if (Array.isArray(current) !== Array.isArray(saved) || Array.isArray(submitted) !== Array.isArray(saved)) return false;
  const keys = Object.keys(saved);
  return keys.length === Object.keys(current).length && keys.length === Object.keys(submitted).length &&
    keys.every(key => Object.hasOwn(current, key) && Object.hasOwn(submitted, key) &&
      matchesSavedContent(current[key], {submitted:submitted[key], saved:saved[key]}));
}

function commandContent(command) {
  return {name:command.name, aliases:command.aliases ?? [], description:command.description ?? '',
    allow_concurrent:command.allow_concurrent === true, notify_on_completion:command.notify_on_completion !== false,
    timeout_seconds:command.timeout_seconds ?? null, graph:graphContent(command.graph)};
}

export function localCommands(options) {
  const panel = $('#local-commands');
  if (!panel) return {open: async () => {}, relocalize() {}, stop() {}};
  const form = /** @type {HTMLFormElement} */ ($('#command-form'));
  const view = {
    ...options, panel, form,
    status: $('#commands-status'), refreshButton: $('#commands-refresh'),
    field: name => /** @type {any} */ (form.elements.namedItem(name)),
    data: commandData(options), editing: editingSession(),
    catalog: {revision: '', commands: []}, selected: '', objectRevision: '',
    busy: false, submitting: false, dirty: false, visible: !options.desktop,
    directoryStale: false, generation: 0, edits: 0, runStates: {},
  };
  bindEditor(view);
  bindActions(view);
  return handles(view);
}

function bindEditor(view) {
  const {form, field, editing, desktop, editors} = view;
  view.selection = commandSelection({
    post: view.data.batch, confirm: view.actions.confirm, locked: () => view.busy,
    lock: value => setBusy(view, value), active: () => Boolean(view.session()?.active && editing.active),
    beforeDelete: async ids => !ids.has(view.selected) || await canDiscard(view),
    deleted: ids => {
      const removed = new Set(ids);
      const commands = view.catalog.commands.filter(command => !removed.has(command.id));
      view.catalog = {...view.catalog, commands};
      if (removed.has(view.selected)) populate(view);
      else paint(view);
    },
    settled: () => refreshDirectory(view),
  });
  view.directory = commandList({
    selection: view.selection,
    choose: id => choose(view, id),
    changed: () => pageChanged(view),
  });
  const editor = view.editor = graphEditor({
    container: $('#command-graph-editor'), onChange: () => edited(view), browse: apply => browse(view, apply),
    focusMode: desktop?.focusMode, primaryMod: desktop?.primaryMod,
  });
  view.live = editors?.register({
    editingSession: editing,
    ownsInput: el => form.contains(el),
    target: () => view.catalog.revision ? {
      kind: 'command', node_id: editors.nodeID, command_id: view.selected, baseline_revision: view.objectRevision,
    } : null,
    busy: () => view.busy || view.data.uncertain || editor.changingGeometry || runBusy(view.runStates[view.selected]),
    read: () => ({
      name: field('name').value, aliases: field('aliases').value, description: field('description').value,
      allow_concurrent: field('allow_concurrent').checked, notify_on_completion: field('notify_on_completion').checked,
      timeout: field('timeout').value, timeout_unit: field('timeout_unit').value, graph: editor.rawSnapshot(),
    }),
    apply: value => {
      for (const name of ['name', 'aliases', 'description', 'timeout', 'timeout_unit']) field(name).value = value[name] ?? '';
      field('allow_concurrent').checked = Boolean(value.allow_concurrent);
      if (Object.hasOwn(value, 'notify_on_completion')) field('notify_on_completion').checked = value.notify_on_completion !== false;
      editor.replaceLiveGraph(value.graph);
      edited(view);
    },
    commit: id => mutate(view, false, id),
  });
}

function handles(view) {
  return {
    open: id => open(view, id),
    relocalize: () => relocalize(view),
    stop: () => stop(view),
    closeState: () => closeState(view),
    setVisible: visible => setVisible(view, visible),
    canSwitchCommand: async id => id === view.selected || !view.busy && (!view.editing.active || await canDiscard(view)),
    currentCommand: () => view.selected || undefined,
    focusCommand: () => view.editor.focus(),
    changed() { view.directoryStale = true; flushDirectory(view); },
    dispose() { stop(view); view.live?.dispose(); view.editor.dispose(); },
  };
}

function metadataValid(view) {
  return view.field('name').validity?.valid && view.field('timeout').validity?.valid;
}

function bindActions(view) {
  const {desktop, listen, panel, guarded, form, refreshButton, selection} = view;
  if (!desktop) {
    listen($('#commands-open'), 'click', () => guarded(() => open(view)));
    listen($('#commands-close'), 'click', () => void closeBrowser(view));
    listen(panel, 'cancel', event => { event.preventDefault(); void closeBrowser(view); });
    listen(panel, 'close', () => {
      // An earlier close event can arrive after the browser reopened the panel.
      if (!panel.hasAttribute('open') && view.editing.active) end(view);
    });
  }
  listen(refreshButton, 'click', async () => {
    if (!view.busy && await canDiscard(view) && !view.busy) {
      await guarded(() => refresh(view, view.selected, {manual: true}));
    }
  });
  listen($('#command-new'), 'click', () => void choose(view, ''));
  listen(form, 'input', () => edited(view));
  // Native number constraints fire before submit, including during checkValidity().
  listen($('#command-graph-editor'), 'invalid', event => {
    if (event.target.type !== 'number') return;
    event.preventDefault();
    if (metadataValid(view)) paintSaveError(view, view.editor.reportInvalidNumber(event.target));
  }, true);
  listen(form, 'submit', event => { event.preventDefault(); void mutate(view); });
  listen($('#command-delete'), 'click', () => void mutate(view, true));
  listen($('#commands-manage'), 'click', () => { selection.toggle(); paint(view); });
  listen($('#commands-select-all'), 'change', selection.selectAll);
  listen($('#commands-delete-selected'), 'click', () => void selection.submit());
  listen($('#commands-search'), 'input', () => pageChanged(view));
  listen($('#command-logs'), 'click', () => runAction(view, 'logs'));
  listen($('#command-stop-all'), 'click', () => runAction(view, 'stop-all'));
  listen(document, 'keydown', event => {
    if (!view.visible || !view.editing.active || event.defaultPrevented || event.isComposing || event.keyCode === 229) return;
    if (event.target?.closest?.('dialog.management-confirm')) return;
    if (event.key === 'Escape' && view.editor.exitFocus()) { event.preventDefault(); return; }
    const primary = desktop ? desktop.primaryMod(event) : event.ctrlKey;
    if (primary && event.key.toLowerCase() === 's' && !event.altKey && !event.shiftKey) {
      event.preventDefault();
      if (!event.repeat) void save(view);
    }
  });
}

function graphNode(error) {
  return (error.messageArgs || error.message_args || error.error_args)?.graph_node;
}

function errorText({error, conflict}) {
  const detail = localizeError(error), node = graphNode(error);
  const message = node ? t('err.graph.script', {node, err:detail}) : detail;
  return message + (conflict ? t('web.commands.conflict_suffix') : '');
}

function paintStatus(view, next = view.statusState) {
  view.statusState = next;
  if (!next || next.inline) view.status.textContent = '';
  else if (next.kind === 'error') view.status.textContent = errorText(next);
  else view.status.textContent = t(statusKeys[next.kind] || '');
}

function paintSaveError(view, error) {
  // Step and command timeouts share a key. Only the editor's own failure
  // is already displayed inline; server-side graph errors need the status line.
  const inline = view.editor.validationError === error;
  const key = error.messageKey || error.message_key || error.error_key;
  const graph = inline || Boolean(graphNode(error)) || /^err\.graph\./.test(key);
  if (!graph) view.desktop?.properties(true);
  paintStatus(view, {kind:'error', error, inline, graph, conflict:error.status === 409 || error.code === 'conflict'});
}

function formContent(view) {
  let timeout;
  try { timeout = timeoutSeconds(view.field('timeout').value, view.field('timeout_unit').value); }
  catch { timeout = {value: view.field('timeout').value, unit: view.field('timeout_unit').value}; }
  return {name: view.field('name').value.trim(), aliases: view.field('aliases').value.split('\n').map(value => value.trim()).filter(Boolean),
    description: view.field('description').value.trim(), allow_concurrent: view.field('allow_concurrent').checked,
    notify_on_completion: view.field('notify_on_completion').checked,
    timeout_seconds: timeout, graph: view.editor.comparison()};
}

function updateDirty(view) {
  if (!view.baseline) return;
  view.dirty = !matchesSavedContent(formContent(view), view.baseline);
  view.form.dataset.dirty = String(view.dirty);
  view.desktop?.badge(view.dirty);
  const state = view.statusState;
  if (!state || (state.inline && !view.editor.validationError) || ['modified', 'saved_done'].includes(state.kind)) {
    paintStatus(view, view.dirty ? {kind:'modified'} : view.selected ? {kind:'saved_done'} : null);
  }
}

function markSaved(view, saved, submitted) {
  const current = formContent(view);
  view.baseline = structuredClone({submitted:submitted ? commandContent(submitted) : current, saved:saved ? commandContent(saved) : current});
  view.dirty = !matchesSavedContent(current, view.baseline); view.form.dataset.dirty = String(view.dirty);
  view.desktop?.badge(view.dirty);
}

function edited(view) {
  view.edits++;
  updateDirty(view);
  if (view.desktop) paintFormTitle(view);
}

function stamp(view) {
  const current = view.catalog.commands.find(item => item.id === view.selected)?.revision;
  return JSON.stringify([view.generation, view.selected, current, view.objectRevision, view.edits, view.editing.revision]);
}

async function confirmCurrent(view, message) {
  const before = stamp(view);
  return await view.actions.confirm(message) && before === stamp(view) && !view.busy && view.editing.active && view.session()?.active;
}

async function canDiscard(view) {
  view.editor.finishEditing();
  updateDirty(view);
  if (!view.dirty && !view.data.uncertain) return true;
  return await confirmCurrent(view, t('web.commands.discard_confirm'));
}

function paintFormTitle(view) {
  const title = /** @type {HTMLElement} */ ($('#command-form-title'));
  title.textContent = view.desktop && view.selected ? view.field('name').value :
    view.selected ? t('web.commands.form_edit') : t('web.commands.form_new');
}

function populate(view, command = /** @type {any} */ ({})) {
  view.editing.begin();
  view.edits++;
  view.live?.invalidate();
  view.objectRevision = command.revision ?? '';
  view.selected = command.id ?? '';
  for (const name of ['name', 'description']) view.field(name).value = command[name] ?? '';
  view.field('aliases').value = (command.aliases ?? []).join('\n');
  view.field('allow_concurrent').checked=command.allow_concurrent===true;
  view.field('notify_on_completion').checked=command.notify_on_completion !== false;
  view.editor.load(command.graph);
  view.field('timeout').value=command.timeout_seconds ?? '';view.field('timeout_unit').value='1';
  /** @type {HTMLElement} */ ($('#command-delete')).hidden = !view.selected;
  paintFormTitle(view);
  markSaved(view); paint(view, true);
  view.desktop?.properties(!view.selected);
}

function lockForm(view) {
  const locked=view.busy||runBusy(view.runStates[view.selected]);
  if (view.lastLock === locked && !view.picker) { paintRunBar(view); return; }
  view.lastLock = locked;
  for (const control of view.form.querySelectorAll('button,input,textarea,select')) control.disabled = locked;
  view.editor.setLocked(locked, {allowBrowse: Boolean(view.picker) && !runBusy(view.runStates[view.selected])});
  view.desktop?.viewLock(view.busy);
  paintRunBar(view);
}

function paint(view, locate = false) {
  if (view.catalog.revision && view.count !== view.catalog.commands.length) {
    view.count = view.catalog.commands.length;
    view.desktop?.count(view.count);
  }
  view.directory.paint(view.catalog.commands, view.selected, view.runStates, view.busy, locate);
  lockForm(view);
}

function pageChanged(view) { paint(view); void refreshStates(view); }
// The selected command's run state and actions sit above its form. Painted
// after the form lock so running commands keep their log and stop actions.
function paintRunBar(view) {
  const run = view.runStates[view.selected], bar = /** @type {HTMLElement} */ ($('#command-run-bar'));
  bar.hidden = !view.selected || !run?.run_id;
  if (bar.hidden) return;
  const state = /** @type {HTMLElement} */ ($('#command-run-state'));
  state.textContent = summaryParts(run, t).join(' · ');
  state.dataset.state = runTone(run);
  /** @type {HTMLButtonElement} */ ($('#command-logs')).disabled = view.busy;
  const stopAll = /** @type {HTMLButtonElement} */ ($('#command-stop-all'));
  stopAll.hidden = !runBusy(run);
  stopAll.disabled = view.busy || !runStoppable(run);
}

async function runAction(view, action) {
  const run = view.runStates[view.selected], id = view.selected;
  if (!id || !run?.run_id) return;
  const control = /** @type {HTMLButtonElement} */ ($(action === 'logs' ? '#command-logs' : '#command-stop-all'));
  control.disabled = true;
  try { await view.data.run(action, {id, ...(action === 'stop-all' ? {run_ids:[...(run.active_run_ids ?? [])]} : {})}); }
  catch (error) { paintStatus(view, {kind:'error', error}); }
  finally { void refreshStates(view); }
}

function pausePolling(view) {
  clearTimeout(view.stateTimer);
  view.stateTimer = undefined;
  view.polling?.abort();
  view.polling = undefined;
}

async function refreshStates(view) {
  pausePolling(view);
  if (!view.visible || !view.editing.active || !view.session()?.active) return;
  const request = new AbortController(), scope = view.session(), version = view.generation;
  view.polling = request;
  try {
    const states = await view.data.runs(view.directory.ids(), request.signal);
    if (scope?.active && version === view.generation && view.polling === request) {
      view.runStates = states;
      paint(view);
    }
  } catch (error) {
    if (scope?.active && view.polling === request) paintStatus(view, {kind:'error', error});
  } finally {
    if (view.polling === request && view.visible && view.editing.active && scope?.active) {
      view.polling = undefined;
      view.stateTimer = setTimeout(() => refreshStates(view), 1000);
    }
  }
}

// A deep link can start a detail read just before the shell delivers changes
// queued on another tab. Keep them until the editor is ready to read summaries.
function flushDirectory(view) {
  if (!view.directoryStale || view.busy || view.loading || !view.visible || !view.editing.active || !view.session()?.active) return;
  void refreshDirectory(view);
}

// Domain updates refresh summaries but never advance the open object's
// baseline revision. Only loading or saving that object can do so.
async function refreshDirectory(view) {
  view.directoryStale = false;
  const scope = view.session(), version = view.generation;
  view.loading?.abort();
  const request = view.loading = new AbortController();
  try {
    const fresh = await view.data.list(request.signal);
    if (scope?.active && version === view.generation && view.loading === request) {
      view.catalog = fresh;
      pageChanged(view);
    }
  } catch (error) {
    if (scope?.active && view.loading === request) paintStatus(view, {kind:'error', error});
  } finally {
    if (view.loading === request) {
      view.loading = undefined;
      flushDirectory(view);
    }
  }
}

async function refresh(view, id = view.selected, {reload = true, manual = false} = {}) {
  const scope = view.session(), version = ++view.generation;
  view.directoryStale = !reload && (view.directoryStale || Boolean(view.loading));
  view.loading?.abort();
  pausePolling(view);
  const request = view.loading = new AbortController();
  setBusy(view, true);
  view.refreshButton.setAttribute('aria-busy', 'true');
  try {
    const fresh = reload ? await view.data.list(request.signal) : view.catalog;
    if (!scope?.active || version !== view.generation) return;
    const exists = id && fresh.commands.some(command => command.id === id);
    const detail = exists ? await view.data.get(id, fresh, request.signal) : undefined;
    if (!scope?.active || version !== view.generation) return;
    view.catalog = fresh;
    view.data.reset();
    populate(view, detail);
    paintStatus(view, id && !detail ? {kind: 'deleted_notice'} : null);
    await refreshStates(view);
  } catch (error) {
    if (scope?.active && version === view.generation) {
      if (view.editing.active) void refreshStates(view);
      if (manual) throw error;
      paintStatus(view, {kind:'error', error});
    }
  } finally {
    if (version === view.generation) {
      view.refreshButton.setAttribute('aria-busy', 'false');
      view.loading = undefined;
      setBusy(view, false);
    }
  }
}

async function open(view, id = '') {
  if (view.busy) return;
  if (view.editing.active && (!id || id === view.selected)) {
    if (id) view.editor.focus();
    return;
  }
  if (!view.desktop) {
    if (view.editing.active && !await canDiscard(view)) return;
    dialog('#local-commands');
  }
  paintStatus(view, {kind:'loading'});
  const known = view.editing.active && view.catalog.commands.some(item => item.id === id);
  await refresh(view, id, {reload: !known});
}

async function choose(view, id) {
  if (view.busy) return;
  if (view.desktop && id) { await view.desktop.navigate(id); return; }
  if (id && id === view.selected) { view.editor.focus(); return; }
  if (!await canDiscard(view) || view.busy || !view.editing.active) return;
  if (!id) {
    view.data.reset(); populate(view); paintStatus(view, null);
  } else {
    await refresh(view, id, {reload: false});
  }
}

function readForm(view) {
  return {
    id:view.selected, revision:view.objectRevision,
    name:view.field('name').value.trim(), aliases:view.field('aliases').value.split('\n').map(value=>value.trim()).filter(Boolean),
    description:view.field('description').value.trim(), allow_concurrent:view.field('allow_concurrent').checked,
    notify_on_completion:view.field('notify_on_completion').checked,
    timeout_seconds:timeoutSeconds(view.field('timeout').value,view.field('timeout_unit').value), graph:view.editor.read(),
  };
}

function setBusy(view, value) {
  view.busy = value;
  for (const control of view.panel.querySelectorAll('button,input,textarea,select')) control.disabled = value;
  view.lastLock = undefined;
  paint(view);
  if (!value) flushDirectory(view);
}

function publishSaved(view, saved, command) {
  view.selected = saved.id;
  view.objectRevision = saved.revision;
  const {graph, ...summary} = saved;
  const commands = view.catalog.commands.filter(item => item.id !== view.selected);
  view.catalog = {...view.catalog, commands: [...commands, summary]};
  /** @type {HTMLElement} */ ($('#command-delete')).hidden = false;
  markSaved(view, saved, command);
  paintFormTitle(view);
  paint(view, true);
  view.desktop?.properties(false);
}

async function savedDetail(view, result, command) {
  if (result.catalog) return result.catalog.commands.find(item => item.id === result.id);
  // The write receipt is authoritative even if an independent detail read
  // fails or observes a later edit. Never reset the graph to finish a save.
  try {
    const detail = await view.data.get(result.id, view.catalog);
    if (detail?.revision === result.revision) return detail;
  } catch { /* The command can already be edited at its new revision. */ }
  return {...command, id: result.id, revision: result.revision};
}

async function mutate(view, remove = false, external = '') {
  if (view.busy || !view.editing.active || !view.catalog.revision || runBusy(view.runStates[view.selected])) {
    if (external) throw Object.assign(new Error('busy'), {code:'busy'});
    return;
  }
  view.editor.finishEditing();
  if (remove && (!await confirmCurrent(view, t('web.commands.delete_confirm')) || runBusy(view.runStates[view.selected]))) return;
  const scope = view.session(), version = view.generation;
  let command;
  try {
    command = remove ? {id:view.selected, revision:view.objectRevision} : readForm(view);
  } catch (error) {
    paintSaveError(view, error);
    if (external) throw Object.assign(error, {code:'invalid_parameters'});
    return;
  }
  if (view.loading) view.directoryStale = true;
  view.loading?.abort();
  view.loading = undefined;
  view.submitting = true;
  setBusy(view, true); paintStatus(view, {kind:'saving'});
  try {
    const result = await view.data.write(command, remove, external, view.catalog);
    if (!scope?.active || version !== view.generation) return;
    if (result.catalog) view.catalog = result.catalog;
    if (remove) {
      view.catalog = {...view.catalog, commands:view.catalog.commands.filter(item => item.id !== view.selected)};
      populate(view);
    } else {
      const saved = await savedDetail(view, result, command);
      if (!scope?.active || version !== view.generation) return;
      publishSaved(view, saved, command);
    }
    paintStatus(view, {kind: remove ? 'deleted_done' : 'saved_done'});
    return 'saved';
  } catch (error) {
    if (scope?.active && version === view.generation) {
      paintSaveError(view, error);
    }
    if (external) throw Object.assign(error,{code:error.code || (error.status===409?'conflict':error.status===400?'invalid_parameters':'result_unknown')});
  } finally {
    if (version === view.generation) { view.submitting = false; setBusy(view, false); }
  }
}

async function browse(view, apply) {
  if (view.busy) return;
  const scope = view.session(), version = view.generation, id = view.selected, request = new AbortController();
  view.picker = request; setBusy(view, true); paintStatus(view, null);
  try {
    const result = await view.data.browse(request.signal);
    if (!scope?.active || version !== view.generation || view.picker !== request || request.signal.aborted ||
        !view.editing.active || id !== view.selected || runBusy(view.runStates[id])) return;
    if (result.path) { apply(result.path); updateDirty(view); }
  } catch (error) {
    if (scope?.active && version === view.generation && !request.signal.aborted) paintStatus(view, {kind: 'error', error, conflict: false});
  } finally {
    if (view.picker === request) view.picker = null;
    if (version === view.generation) setBusy(view, false);
  }
}

function relocalize(view) {
  paintFormTitle(view);
  view.editor.relocalize();
  paint(view);
  paintStatus(view);
}

function save(view, closing = false) {
  if (view.busy || !view.editing.active || runBusy(view.runStates[view.selected])) return false;
  const valid = closing && view.form.checkValidity ? view.form.checkValidity() : view.form.reportValidity?.();
  if (valid === false) {
    if (view.statusState?.inline && metadataValid(view)) return false;
    view.desktop?.properties(true);
    const messageKey = view.field('timeout').validity?.valid === false
      ? 'err.localcmd.invalid_timeout' : 'err.localcmd.invalid_name';
    paintStatus(view, {kind:'error', error:{messageKey}});
    return false;
  }
  return mutate(view).then(result => result === 'saved' && !view.dirty);
}

function closeState(view) {
  if (view.editing.active && !view.busy) { view.editor.finishEditing(); updateDirty(view); }
  return {
    revision: stamp(view), dirty: view.dirty,
    pending: view.submitting || view.data.uncertain || view.selection.pending,
    save: !view.busy && !runBusy(view.runStates[view.selected]) ? () => save(view, true) : undefined,
    async onSaveFailed() {
      const failure = view.statusState;
      await view.desktop.navigate();
      if (!failure?.graph) {
        view.desktop.properties(true);
        view.form.reportValidity?.();
      }
      return failure?.kind === 'error' ? errorText(failure) : t('web.settings.save_failed');
    },
  };
}

function setVisible(view, next) {
  view.visible = next;
  if (!view.visible) pausePolling(view);
  // The shell dispatches queued changes immediately after setVisible(true).
  else if (view.directoryStale) queueMicrotask(() => flushDirectory(view));
  else if (!view.loading) void refreshStates(view);
}

function end(view) {
  view.directoryStale = false;
  pausePolling(view);
  view.editing.end();
  view.live?.invalidate();
  view.editor.cancelInteraction();
  view.editor.exitFocus();
  view.selection.leave();
  view.data.reset();
  view.desktop?.badge(false);
}

function stop(view) {
  view.generation++;
  view.loading?.abort(); view.loading = undefined;
  view.picker?.abort(); view.picker = null;
  view.refreshButton.setAttribute('aria-busy', 'false');
  view.submitting = false;
  view.selection.stop();
  end(view); setBusy(view, false);
}

async function closeBrowser(view) {
  if (view.busy) return;
  view.editor.finishEditing();
  updateDirty(view);
  if ((!view.dirty && !view.data.uncertain) || await canDiscard(view)) {
    end(view);
    view.panel.close();
  }
}
