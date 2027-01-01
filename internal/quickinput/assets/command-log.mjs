import {webview2Bridge} from './webview2-bridge.mjs';
import {commandClient} from './command-client.mjs';
import {applyI18n, setLocale, t, localizeError, formatDateTime} from './i18n.mjs';
import {runStoppable, runLabel, reasonLabel} from './command-run.mjs';
import {nodeName, nodeLabel, nodeState} from './log-node.mjs';
import {logGraphView} from './log-graph.mjs';
import {logPane} from './log-pane.mjs';
import {logReadQueue} from './log-reader.mjs';

const bridge = webview2Bridge(), byID = id => /** @type {HTMLElement} */ (document.getElementById(id));
const stop = /** @type {HTMLButtonElement | null} */ (byID('log-stop'));
const encoding = /** @type {HTMLSelectElement | null} */ (byID('log-encoding'));
let epoch = '', commandID = '', record = null, stopping = false, refreshing = false;
/** @type {{runs: any[], latest_run_id?: string, round_id?: string, cleanup_pending?: boolean}} */
let runs = {runs: []};
let timer = null, visible = true, disposed = false, error = null, selectionVersion = 0;
const post = (kind, fields = {}) => bridge.send({version: 1, kind, generation: epoch, ...fields});
const client = commandClient(bridge, post), read = logReadQueue(client.call);
const graphView = logGraphView({byID, changed: () => void refresh(), createPane: (nodeID, next) =>
  logPane({read, commandID, record: next, nodeID, encoding: encoding?.value ?? '', stop: stopRun})});

// Window actions stay on the log surface's own versioned, generation-bound bridge.
const root = document.documentElement;
const titlebar = byID('log-titlebar'), controls = byID('log-controls');
const minimize = byID('log-minimize'), maximize = byID('log-maximize'), close = byID('log-close');
const grips = byID('log-resize-grips');

/** @param {import('../../../types/window-state.d.ts').WindowAction} action */
function windowAction(action) {
  if (epoch && !disposed) post('window_action', {action});
}

function renderWindowLabels() {
  const maximized = root.dataset.maximized === 'true';
  function label(button, text) {
    button.title = text;
    button.setAttribute('aria-label', text);
  }
  label(minimize, t('common.window.minimize'));
  label(maximize, maximized ? t('common.window.restore') : t('common.window.maximize'));
  label(close, t('common.window.close'));
}

function windowState(state) {
  const maximized = state === 'maximized';
  root.dataset.maximized = String(maximized);
  grips.hidden = maximized;
  renderWindowLabels();
}

/** @param {import('../../../types/ipc.d.ts').CommandLogHostMessage} message */
function configureWindow({platform, chrome, window_state}) {
  const native = chrome?.controls_position === 'native-left';
  root.dataset.platform = platform || 'windows';
  root.dataset.controlsPosition = native ? 'native-left' : 'right';
  controls.hidden = native;
  if (native) root.style.setProperty('--titlebar-inset-left', Math.max(76, chrome.titlebar_inset_left || 0) + 'px');
  windowState(window_state);
}

minimize.onclick = () => windowAction('minimize');
maximize.onclick = () => windowAction('maximize_toggle');
close.onclick = () => windowAction('close');
const draggable = event => event.button === 0 && !event.target.closest('button, details, .desktop-controls');
titlebar.ondblclick = event => {
  if (draggable(event)) windowAction('maximize_toggle');
};
titlebar.onmousedown = event => {
  // WebView2 forwards the CSS drag region to the Windows non-client handler.
  if (root.dataset.platform !== 'windows' && draggable(event)) windowAction('start_drag');
};

// The header shows name, status and duration; times move to the tooltip and
// exit details appear only when the run did not succeed.
function renderMetadata() {
  const nameEl = byID('log-name');
  const name = record?.command?.name || t('brand.log_window_title');
  if (nameEl && nameEl.textContent !== name) nameEl.textContent = name;
  const state = byID('log-state');
  if (state) {
    const label = runLabel(record);
    if (state.textContent !== label) state.textContent = label;
    state.dataset.state = record ? nodeState(record) : '';
  }
  const elapsedEl = byID('log-elapsed');
  const elapsed = record ? t('common.command.elapsed', {seconds: record.elapsed_seconds.toFixed(1)}) : '';
  if (elapsedEl && elapsedEl.textContent !== elapsed) elapsedEl.textContent = elapsed;
  const stoppable = runs.runs.some(runStoppable);
  if (stop) {
    const hidden = !stoppable && !stopping, disabled = stopping || !stoppable;
    if (stop.hidden !== hidden) stop.hidden = hidden;
    if (stop.disabled !== disabled) stop.disabled = disabled;
  }
  const times = [];
  if (record?.started_at) times.push(t('common.command.started', {time: formatDateTime(record.started_at)}));
  if (record?.ended_at) times.push(t('common.command.ended', {time: formatDateTime(record.ended_at)}));
  if (record?.command?.timeout_seconds) times.push(t('common.command.timeout_value', {seconds: record.command.timeout_seconds}));
  const tooltip = [name, ...times].join('\n');
  if (nameEl && nameEl.title !== tooltip) nameEl.title = tooltip;
  const failed = record?.phase === 'finished' && record.result && record.result !== 'succeeded';
  const failedNode = record?.nodes?.find(node => node.node_id === record.failed_node_id);
  const warnings = [error && localizeError(error),
    failed && reasonLabel(record),
    failed && record.exit?.code !== undefined && record.exit.code !== 0 && t('common.command.exit_code', {code: record.exit.code}),
    failedNode && t('common.graph.failed_detail', {name: nodeName(failedNode), reason: reasonLabel(failedNode) || nodeLabel(failedNode)}),
    record?.log_complete === false && t('common.command.log_incomplete'),
    record?.storage_error && t('common.command.storage_error'), (record?.cleanup_pending || runs.cleanup_pending) && t('common.command.cleanup_pending')].filter(Boolean);
  const warningEl = byID('log-warning');
  if (warningEl) {
    warningEl.textContent = warnings.join(' · ');
    warningEl.hidden = !warnings.length;
  }
}

function scheduleRefresh() {
  clearTimeout(timer);
  timer = !disposed && epoch && visible ? setTimeout(refresh, 500) : null;
}

async function refresh() {
  clearTimeout(timer);
  timer = null;
  if (disposed || !epoch || !visible) return;
  if (refreshing) { scheduleRefresh(); return; }
  refreshing = true;
  const generation = epoch, id = commandID, selectedVersion = selectionVersion;
  try {
    const response = await client.call('runs', {command_id: id});
    if (disposed || epoch !== generation || commandID !== id || selectedVersion !== selectionVersion) return;
    const next = response.runs || {runs: []}, records = new Map();
    const ids = new Set(graphView.required(next));
    if (next.latest_run_id) ids.add(next.latest_run_id);
    for (const runID of ids) {
      const detail = await client.call('status', {command_id: id, run_id: runID});
      if (disposed || epoch !== generation || commandID !== id || selectedVersion !== selectionVersion) return;
      if (detail.run) records.set(runID, detail.run);
    }
    // A notification can address a retained run outside the current round.
    // Include only explicitly inspected/fixed history, keeping the list bounded.
    for (const [runID, detail] of records) if (!next.runs.some(run => run.run_id === runID)) next.runs.push(detail);
    runs = next; record = records.get(graphView.inspected || next.latest_run_id) || null;
    error = record ? null : {messageKey: 'err.localcmd.no_run'};
    renderMetadata();
    graphView.metadata(next, records);
    graphView.refresh();
  } catch (err) {
    if (!disposed && epoch === generation && commandID === id) { error = err; renderMetadata(); }
  } finally {
    refreshing = false;
    scheduleRefresh();
  }
}

if (encoding) encoding.onchange = () => graphView.setEncoding(encoding.value);
const menu = /** @type {HTMLDetailsElement | null} */ (byID('log-menu'));
const onPointerDown = event => { if (menu?.open && !menu.contains(event.target)) menu.open = false; };
const onMenuKeyDown = event => { if (event.key === 'Escape' && menu) menu.open = false; };
document.addEventListener?.('pointerdown', onPointerDown);
menu?.addEventListener('keydown', onMenuKeyDown);
async function stopRun(runID) {
  await client.call('stop', {command_id: commandID, run_id: runID});
  void refresh();
}
if (stop) stop.onclick = async () => {
  const ids = runs.runs.filter(runStoppable).map(run => run.run_id);
  if (stopping || !ids.length) return;
  stopping = true;
  renderMetadata();
  try {
    await client.call('stop_all', {command_id: commandID, run_ids: ids});
    error = null;
  } catch (err) { error = err; }
  finally { stopping = false; renderMetadata(); void refresh(); }
};

const unsubscribe = bridge.subscribe(message => {
  if (disposed) return;
  if (message.kind === 'init') {
    if (commandID !== message.command_id || epoch !== message.generation) { record = null; runs = {runs: []}; graphView.metadata(null); }
    epoch = message.generation; commandID = message.command_id; setLocale(message.locale);
    configureWindow(message);
    const targetRun = message.run_id || ''; selectionVersion++;
    if (targetRun) graphView.target(targetRun);
    root.dataset.theme = message.theme; applyI18n(); post('initialized'); void refresh();
  }
  if (message.kind === 'select_run') {
    selectionVersion++; graphView.target(message.run_id); void refresh();
  }
  if (message.kind === 'window_state' && (!message.generation || message.generation === epoch)) windowState(message.window_state);
  if (message.kind === 'theme') root.dataset.theme = message.theme;
  if (message.kind === 'locale') {
    setLocale(message.locale); applyI18n(); renderWindowLabels(); renderMetadata(); graphView.relocalize();
  }
  if (message.kind === 'visibility') {
    visible = message.visible; graphView.setVisible(visible);
    if (visible) void refresh(); else { clearTimeout(timer); timer = null; }
  }
});
function dispose() {
  if (disposed) return;
  disposed = true;
  visible = false;
  clearTimeout(timer);
  timer = null;
  unsubscribe?.();
  client.dispose?.();
  graphView.dispose?.();
  document.removeEventListener?.('pointerdown', onPointerDown);
  menu?.removeEventListener?.('keydown', onMenuKeyDown);
  if (encoding) encoding.onchange = null;
  if (stop) stop.onclick = null;
  minimize.onclick = maximize.onclick = close.onclick = null;
  titlebar.onmousedown = titlebar.ondblclick = null;
  globalThis.window?.removeEventListener?.('pagehide', dispose);
}
globalThis.window?.addEventListener?.('pagehide', dispose, {once: true});
post('ready');
