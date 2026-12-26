import {editorOperation} from './live-editors.mjs';
import {localizeError, t} from './i18n.mjs';
import {runKey, runBusy, runStoppable, runTone, timeoutSeconds, summaryParts} from './command-run.mjs';
import {$, node, dialog} from './ui.mjs';
import {graphEditor} from './graph-editor.mjs';
import {sameValue} from './graph-history.mjs';
import {graphContent} from './graph-model.mjs';
import {commandSelection} from './command-selection.mjs';

const runLabel = run => t(runKey(run));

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

export function localCommands({api, post, session, listen, guarded, actions, editors}) {
  const panel = /** @type {HTMLDialogElement | null} */ ($('#local-commands'));
  if (!panel) return {open: async () => {}, relocalize() {}, stop() {}};
  const form = /** @type {HTMLFormElement} */ ($('#command-form'));
  const list = /** @type {HTMLElement} */ ($('#registered-commands'));
  const status = /** @type {HTMLElement} */ ($('#commands-status'));
  const search = /** @type {HTMLInputElement} */ ($('#commands-search'));
  /** @type {{revision: string, commands: any[]}} */
  let catalog = {revision:'', commands:[]};
  let selected = '', dirty = false, busy = false, generation = 0;
  /** @type {AbortController | null} */
  let picker = null;
  /** @type {any} */
  let statusState = null;
  /** @type {Record<string, any>} */
  let runStates = {};
  /** @type {ReturnType<typeof setTimeout> | null} */
  let stateTimer = null;
  let stateLoading = false, managedAvailable=true;
  /** @type {any} */
  let baseline = null;
  const selection = commandSelection({post, confirm:actions.confirm, locked:()=>busy, lock:setBusy,
    active:()=>Boolean(session()?.active), beforeDelete:ids=>!ids.has(selected) || canDiscard(),
    deleted:ids=>{
      const removed = new Set(ids);
      catalog = {...catalog, commands:catalog.commands.filter(command=>!removed.has(command.id))};
      if (removed.has(selected)) populate(); else paint();
    },
    settled:async()=>{
      const version=generation, scope=session();
      try {
        const fresh=await api('/api/local-commands');
        if(version!==generation || !scope?.active)return;
        // Keep the old catalog token if the open draft's baseline changed elsewhere.
        const before=catalog.commands.find(command=>command.id===selected);
        const after=fresh.commands.find(command=>command.id===selected);
        if(!selected || before?.revision===after?.revision)catalog=fresh;
        paint();
      } catch(error) {if(version===generation && scope?.active)paintStatus({kind:'error',error});}
    },
  });
  const field = name => /** @type {any} */ (form.elements.namedItem(name));
  const editor = graphEditor({container:$('#command-graph-editor'),onChange:updateDirty,browse});
  const live=editors?.register({
    ownsInput:el=>form.contains(el),
    target:()=>panel.open && catalog.revision?{kind:'command',node_id:editors.nodeID,command_id:selected,
      baseline_revision:catalog.commands.find(c=>c.id===selected)?.revision||''}:null,
    busy:()=>busy||editor.changingGeometry||runBusy(runStates[selected]),
    read:()=>({name:field('name').value,aliases:field('aliases').value,description:field('description').value,
      allow_concurrent:field('allow_concurrent').checked,notify_on_completion:field('notify_on_completion').checked,
      timeout:field('timeout').value,timeout_unit:field('timeout_unit').value,graph:editor.rawSnapshot()}),
    apply:value=>{
      for(const name of ['name','aliases','description','timeout','timeout_unit'])field(name).value=value[name]??'';
      field('allow_concurrent').checked=Boolean(value.allow_concurrent);
      if (Object.hasOwn(value, 'notify_on_completion')) field('notify_on_completion').checked=value.notify_on_completion !== false;
      editor.replaceLiveGraph(value.graph);updateDirty();
    },
    commit:id=>mutate(false,id),
  });

  function paintStatus(next = statusState) {
    statusState = next;
    if (!next) {
      status.textContent = '';
      return;
    }

    if (next.kind === 'error') {
      const detail = localizeError(next.error), args = next.error?.messageArgs || next.error?.message_args;
      const message = args?.graph_node ? t('err.graph.script', {node:args.graph_node, err:detail}) : detail;
      status.textContent = message + (next.conflict ? t('web.commands.conflict_suffix') : '');
      return;
    }
    status.textContent = t(statusKeys[next.kind] || '');
  }

  function formContent() {
    let timeout;
    try { timeout = timeoutSeconds(field('timeout').value, field('timeout_unit').value); }
    catch { timeout = {value: field('timeout').value, unit: field('timeout_unit').value}; }
    return {name: field('name').value.trim(), aliases: field('aliases').value.split('\n').map(value => value.trim()).filter(Boolean),
      description: field('description').value.trim(), allow_concurrent: field('allow_concurrent').checked,
      notify_on_completion: field('notify_on_completion').checked,
      timeout_seconds: timeout, graph: editor.comparison()};
  }
  function updateDirty() {
    if (!baseline) return;
    dirty = !matchesSavedContent(formContent(), baseline);
    form.dataset.dirty = String(dirty);
    if (!statusState || ['modified', 'saved_done'].includes(statusState.kind)) paintStatus(dirty ? {kind:'modified'} : selected ? {kind:'saved_done'} : null);
  }
  function markSaved(saved, submitted) {
    const current = formContent();
    baseline = structuredClone({submitted:submitted ? commandContent(submitted) : current, saved:saved ? commandContent(saved) : current});
    dirty = !matchesSavedContent(current, baseline); form.dataset.dirty = String(dirty);
  }
  const canDiscard = () => { editor.finishEditing(); updateDirty(); return !dirty || actions.confirm(t('web.commands.discard_confirm')); };

  function paintFormTitle() {
    /** @type {HTMLElement} */ ($('#command-form-title')).textContent = selected ? t('web.commands.form_edit') : t('web.commands.form_new');
  }
  function populate(command = /** @type {any} */ ({})) {
    live?.invalidate();
    selected = command.id ?? '';
    for (const name of ['name', 'description']) field(name).value = command[name] ?? '';
    field('aliases').value = (command.aliases ?? []).join('\n');
    field('allow_concurrent').checked=command.allow_concurrent===true;
    field('notify_on_completion').checked=command.notify_on_completion !== false;
    editor.load(command.graph);
    field('timeout').value=command.timeout_seconds ?? '';field('timeout_unit').value='1';
    /** @type {HTMLElement} */ ($('#command-delete')).hidden = !selected;
    paintFormTitle();
    markSaved(); paint();
  }
  function lockForm(){
    const locked=busy||runBusy(runStates[selected]);
    for(const control of /** @type {NodeListOf<HTMLInputElement | HTMLButtonElement | HTMLTextAreaElement | HTMLSelectElement>} */ (form.querySelectorAll('button,input,textarea,select')))control.disabled=locked;
    editor.setLocked(locked, {allowBrowse: Boolean(picker) && !runBusy(runStates[selected])});
    paintRunBar();
  }
  function paint() {
    const term = search.value.trim().toLocaleLowerCase('en-US');
    const focused = /** @type {HTMLElement | null} */ (document.activeElement)?.dataset?.commandSelection;
    list.replaceChildren();
    selection.sync(catalog.commands);
    const commands = [...catalog.commands].sort((a, b) => a.name.localeCompare(b.name, 'en-US'));
    for (const command of commands) {
      if (![command.name, ...(command.aliases ?? [])].some(name => name.toLocaleLowerCase('en-US').includes(term))) continue;
      const button = node('button', null, 'registered-command'); button.type = 'button';
      button.setAttribute('aria-pressed', String(command.id === selected));
      const run = runStates[command.id], summary = summaryParts(run, t).join(' · ');
      const title = node('strong'), dot = node('span', null, 'run-dot');
      dot.dataset.state = runTone(run); dot.hidden = !dot.dataset.state;
      if (summary) { dot.title = summary; dot.setAttribute('aria-label', summary); }
      title.append(dot, node('span', command.name));
      button.append(title, node('span', command.description || (command.aliases ?? []).join(' / ')));
      button.addEventListener('click', () => {if (!busy && canDiscard()) {populate(command); paintStatus(null);}});
      button.disabled = busy;
      const row = node('div', null, 'registered-command-row'), checkbox = selection.checkbox(command);
      row.append(checkbox, button); list.append(row);
      if (focused === command.id) checkbox.focus({preventScroll:true});
    }
    if (!list.children.length) {
      list.append(node('p', catalog.commands.length ? t('web.commands.empty_no_match') : t('web.commands.empty_none')));
    }
    lockForm();
  }
  // The selected command's run state and actions sit above its form. Painted
  // after the form lock so running commands keep their log and stop actions.
  function paintRunBar() {
    const run = runStates[selected], bar = /** @type {HTMLElement} */ ($('#command-run-bar'));
    bar.hidden = !selected || !run?.run_id;
    if (bar.hidden) return;
    const state = /** @type {HTMLElement} */ ($('#command-run-state'));
    state.textContent = summaryParts(run, t).join(' · ');
    state.dataset.state = runTone(run);
    /** @type {HTMLButtonElement} */ ($('#command-logs')).disabled = busy;
    const stopAll = /** @type {HTMLButtonElement} */ ($('#command-stop-all'));
    stopAll.hidden = !runBusy(run);
    stopAll.disabled = busy || !runStoppable(run);
  }
  async function runAction(action) {
    const run = runStates[selected], id = selected;
    if (!id || !run?.run_id) return;
    const control = /** @type {HTMLButtonElement} */ ($(action === 'logs' ? '#command-logs' : '#command-stop-all'));
    control.disabled = true;
    try { await post('/api/local-commands/'+action, {id, ...(action === 'stop-all' ? {run_ids:[...(run.active_run_ids ?? [])]} : {})}); }
    catch (error) { paintStatus({kind:'error', error}); }
    finally { void refreshStates(); }
  }
  async function refreshStates(){
    clearTimeout(stateTimer ?? undefined);stateTimer=null;
    if(stateLoading||!panel?.open||!session()?.active)return;
    stateLoading=true;const scope=session(),version=generation;
    try{const result=await api('/api/local-commands/state');if(scope?.active&&version===generation){runStates=result.runs ?? {};managedAvailable=result.managed_available===true;paint();}}
    catch(error){if(scope?.active&&version===generation)paintStatus({kind:'error',error});}
    finally{stateLoading=false;if(scope?.active&&panel?.open)stateTimer=setTimeout(refreshStates,1000);}
  }
  async function refresh(id = selected) {
    const scope = session(), version = ++generation;
    setBusy(true);
    /** @type {HTMLElement} */ ($('#commands-refresh')).setAttribute('aria-busy', 'true');
    try {
      const result = await api('/api/local-commands');
      if (!scope?.active || version !== generation) return;
      catalog = result;
      const command = result.commands.find(value => value.id === id);
      populate(command);void refreshStates();
      paintStatus(id && !command ? {kind: 'deleted_notice'} : null);
    } finally {
      if (version === generation) {
        /** @type {HTMLElement} */ ($('#commands-refresh')).setAttribute('aria-busy', 'false');
        setBusy(false);
      }
    }
  }
  async function open(id = '') {
    if (busy || panel?.open && !canDiscard()) return;
    dialog('#local-commands');
    paintStatus({kind: 'loading'});
    try { await refresh(id); } catch (error) { paintStatus({kind: 'error', error, conflict: false}); }
  }
  function readForm() {
    return {
      id:selected, revision:catalog.commands.find(value => value.id === selected)?.revision ?? '',
      name:field('name').value.trim(), aliases:field('aliases').value.split('\n').map(value=>value.trim()).filter(Boolean),
      description:field('description').value.trim(), allow_concurrent:field('allow_concurrent').checked,
      notify_on_completion:field('notify_on_completion').checked,
      timeout_seconds:timeoutSeconds(field('timeout').value,field('timeout_unit').value), graph:editor.read(),
    };
  }
  function setBusy(value) {
    busy = value;
    for (const control of /** @type {NodeListOf<HTMLInputElement | HTMLButtonElement | HTMLTextAreaElement | HTMLSelectElement>} */ (panel?.querySelectorAll('button,input,textarea,select') ?? [])) control.disabled = value;
    lockForm();
    selection.paint();
  }
  async function mutate(remove = false, external = '') {
    if (busy || !catalog.revision || runBusy(runStates[selected])) {if(external)throw Object.assign(new Error('busy'),{code:'busy'});return;}
    if (remove && !actions.confirm(t('web.commands.delete_confirm'))) return;
    const scope = session(), version = generation;
    let command;try{if(!remove)command=readForm();}catch(error){paintStatus({kind:'error',error});if(external)throw Object.assign(error,{code:'invalid_parameters'});return;}
    setBusy(true); paintStatus({kind: 'saving'});
    try {
      let result;
      if (external && command) {
        const {id, revision, ...fields} = command;
        const saved = await editorOperation(post, id ? 'commands_patch' : 'commands_create', external,
          id ? {...fields,command_id:id,expected_revision:revision} : fields);
        result = {id:saved.command_id, catalog:await api('/api/local-commands')};
      } else {
        result = await post(remove ? '/api/local-commands/delete' : '/api/local-commands', remove ?
          {id:selected, revision:catalog.revision} : {revision:catalog.revision, command});
      }
      if (!scope?.active || version !== generation) return;
      catalog = remove ? result : result.catalog;
      if (remove) populate();
      else {
        selected = result.id;
        /** @type {HTMLElement} */ ($('#command-delete')).hidden = false;
        markSaved(catalog.commands.find(value => value.id === result.id), command); paintFormTitle(); paint();
      }
      paintStatus(remove ? {kind: 'deleted_done'} : {kind: 'saved_done'});
      return 'saved';
    } catch (error) {
      if (scope?.active && version === generation) paintStatus({kind: 'error', error, conflict: error.status === 409});
      if(external)throw Object.assign(error,{code:error.code || (error.status===409?'conflict':error.status===400?'invalid_parameters':'result_unknown')});
    } finally { if (version === generation) setBusy(false); }
  }
  async function browse(apply) {
    if (busy) return;
    const scope = session(), version = generation, id = selected, request = new AbortController();
    picker = request; setBusy(true); paintStatus(null);
    try {
      const result = await api('/api/local-commands/browse', {method:'POST', body:'{}', signal:request.signal});
      if (!scope?.active || version !== generation || picker !== request || request.signal.aborted || !panel?.open || id !== selected || runBusy(runStates[id])) return;
      if (result.path) { apply(result.path); updateDirty(); }
    } catch (error) {
      if (scope?.active && version === generation && !request.signal.aborted) paintStatus({kind: 'error', error, conflict: false});
    } finally {
      if (picker === request) picker = null;
      if (version === generation) setBusy(false);
    }
  }
  function relocalize() {
    paintFormTitle();
    editor.relocalize();
    paint();
    paintStatus();
  }
  listen($('#commands-open'), 'click', () => guarded(() => open()));
  listen($('#commands-refresh'), 'click', () => {if (!busy && canDiscard()) guarded(() => refresh());});
  listen($('#command-new'), 'click', () => {if (!busy && canDiscard()) {populate(); paintStatus(null);}});
  listen(form, 'input', updateDirty);
  listen(form, 'submit', event => {event.preventDefault(); void mutate();});
  listen($('#command-delete'), 'click', () => mutate(true));
  listen($('#commands-manage'), 'click', () => {selection.toggle(); paint();});
  listen($('#commands-select-all'), 'change', selection.selectAll);
  listen($('#commands-delete-selected'), 'click', () => void selection.submit());
  listen(search, 'input', paint);
  listen($('#command-logs'), 'click', () => runAction('logs'));
  listen($('#command-stop-all'), 'click', () => runAction('stop-all'));
  listen($('#commands-close'), 'click', () => {if (!busy && canDiscard()) panel.close();});
  listen(panel, 'cancel', event => {if (busy || !canDiscard()) event.preventDefault();});
  // Unfinished canvas gestures never outlive the dialog or the page session.
  listen(panel, 'close', () => {clearTimeout(stateTimer ?? undefined);stateTimer=null;live?.invalidate();editor.cancelInteraction();selection.leave();paint();});
  function stop() { clearTimeout(stateTimer ?? undefined);stateTimer=null;generation++; selection.stop(); /** @type {HTMLElement} */ ($('#commands-refresh')).setAttribute('aria-busy', 'false'); picker?.abort(); picker = null; editor.cancelInteraction(); setBusy(false); }
  return {open, relocalize, stop};
}
