import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import vm from 'node:vm';

import {
  createChatState,
  createConversationSelection,
  createSubmissionState,
  createHistoryState,
  createDraftState,
  createMediaState,
  createConnectionState,
} from '../internal/quickinput/assets/chat-state.mjs';
import {notificationView} from '../internal/quickinput/assets/notification.mjs';
import {workerActionView} from '../internal/quickinput/assets/worker-action.mjs';
import {commandPanel} from '../internal/quickinput/assets/command-ui.mjs';
import {harness, A, flush} from './chat-ui-fixture.mjs';

function makeEventTarget(id = '', tag = 'div') {
  const listeners = new Map();
  const attrs = new Map();
  const classes = new Set();
  const el = {
    id,
    tagName: tag.toUpperCase(),
    textContent: '',
    value: '',
    hidden: false,
    disabled: false,
    dataset: {},
    children: [],
    style: {removeProperty() {}},
    classList: {
      toggle(name, on) { if (on) classes.add(name); else classes.delete(name); },
      contains(name) { return classes.has(name); },
    },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? null; },
    removeAttribute(k) { attrs.delete(k); },
    addEventListener(ev, fn) {
      if (!listeners.has(ev)) listeners.set(ev, []);
      listeners.get(ev).push(fn);
    },
    removeEventListener(ev, fn) {
      if (!listeners.has(ev)) return;
      listeners.set(ev, listeners.get(ev).filter(item => item !== fn));
    },
    listenerCount(ev) {
      if (ev) return (listeners.get(ev) || []).length;
      let total = 0;
      for (const list of listeners.values()) total += list.length;
      return total;
    },
    dispatch(ev, payload = {}) {
      for (const fn of [...(listeners.get(ev) || [])]) fn(payload);
    },
    contains() { return false; },
    append(...kids) { this.children.push(...kids); },
    appendChild(child) { this.children.push(child); return child; },
    replaceChildren(...kids) { this.children = [...kids]; },
    querySelector() { return {getBoundingClientRect: () => ({height: 20})}; },
    querySelectorAll() { return []; },
    scrollIntoView() {},
    focus() {},
    scrollHeight: 100,
    getBoundingClientRect() { return {height: 100}; },
  };
  return el;
}

test('createChatState initializes all 6 lifecycle slices with isolated defaults', () => {
  const state = createChatState();
  const second = createChatState();

  assert.deepEqual(
    {
      selected: state.selection.selected,
      epoch: state.selection.epoch,
      destinationEpoch: state.selection.destinationEpoch,
      explicitTarget: state.selection.explicitTarget,
      quick: state.selection.quick,
      focusApproval: state.selection.focusApproval,
    },
    {selected: '', epoch: 0, destinationEpoch: 0, explicitTarget: false, quick: false, focusApproval: ''},
  );
  assert.deepEqual(
    {
      sending: state.submission.sending,
      sendingOperation: state.submission.sendingOperation,
      stoppingOperation: state.submission.stoppingOperation,
      createOperation: state.submission.createOperation,
      creatingRequest: state.submission.creatingRequest,
      nodeBusy: state.submission.nodeBusy,
      canSend: state.submission.canSend,
      executionMode: state.submission.executionMode,
      activityOffset: state.submission.activityOffset,
      activityOp: state.submission.activityOp,
    },
    {
      sending: false, sendingOperation: '', stoppingOperation: '', createOperation: '',
      creatingRequest: null, nodeBusy: false, canSend: true, executionMode: '',
      activityOffset: 0, activityOp: '',
    },
  );
  assert.deepEqual(
    {
      loaded: state.history.loaded,
      loadingVersion: state.history.loadingVersion,
      readingOlder: state.history.readingOlder,
      refreshNeeded: state.history.refreshNeeded,
      jumpLatest: state.history.jumpLatest,
      restoring: state.history.restoring,
      changedDuringRead: state.history.changedDuringRead,
      pendingPreview: state.history.pendingPreview,
      preview: state.history.preview,
    },
    {
      loaded: false, loadingVersion: -1, readingOlder: false, refreshNeeded: false,
      jumpLatest: false, restoring: false, changedDuringRead: -1, pendingPreview: '', preview: false,
    },
  );
  assert.deepEqual(
    {
      inNewDraft: state.draft.inNewDraft,
      expanded: state.draft.expanded,
      visible: state.draft.visible,
      ready: state.draft.ready,
      started: state.draft.started,
      turn: state.draft.turn,
      pending: state.draft.pending,
      lastStatus: state.draft.lastStatus,
    },
    {
      inNewDraft: false, expanded: false, visible: false, ready: false,
      started: false, turn: null, pending: null,
      lastStatus: {kind: 'key', key: 'quickinput.chat_hint'},
    },
  );
  assert.equal(state.media.operation, '');
  assert.deepEqual(
    {offline: state.connection.offline, denied: state.connection.denied, connecting: state.connection.connecting},
    {offline: false, denied: false, connecting: null},
  );

  // Standalone slice factories expose matching defaults and do not alias mutable objects.
  assert.notEqual(state.draft.lastStatus, second.draft.lastStatus);
  assert.equal(createConversationSelection().epoch, 0);
  assert.equal(createSubmissionState().canSend, true);
  assert.equal(createHistoryState().loadingVersion, -1);
  assert.equal(createDraftState().lastStatus.key, 'quickinput.chat_hint');
  assert.equal(createMediaState().operation, '');
  assert.equal(createConnectionState().connecting, null);
});

test('conversation switch and new draft transitions enforce exact cross-slice reset invariants', () => {
  const state = createChatState();
  state.showFromReuse();
  state.draft.expanded = true;
  state.draft.markReady();
  state.draft.turn = {id: 'turn-1', operation_id: 'op-1'};
  state.draft.pending = {operation_id: 'op-1', conversation_id: 'conv-old'};
  state.draft.inNewDraft = true;
  state.selection.quick = true;
  state.submission.stoppingOperation = 'stop-1';
  state.submission.syncActivityOp('op-1');
  state.submission.advanceActivityOffset(42);
  state.submission.executionMode = 'turbo';
  state.history.loaded = true;
  state.history.refreshNeeded = true;
  state.history.readingOlder = true;
  state.history.jumpLatest = true;
  state.history.pendingPreview = 'Draft title';
  state.media.trackOperation('op-1');
  state.connection.denied = true;

  // Selecting a conversation while idle enables restoring and bumps selection epoch by 1.
  const epoch1 = state.resetForConversationSwitch('conv-1', {userAction: true, approvalID: 'appr-1'});
  assert.equal(epoch1, 1);
  assert.equal(state.selection.selected, 'conv-1');
  assert.equal(state.selection.explicitTarget, true);
  assert.equal(state.selection.quick, false);
  assert.equal(state.selection.focusApproval, 'appr-1');
  assert.equal(state.selection.destinationEpoch, 0);
  assert.equal(state.connection.denied, false);
  assert.equal(state.submission.stoppingOperation, '');
  assert.equal(state.submission.activityOp, '');
  assert.equal(state.submission.activityOffset, 0);
  assert.equal(state.submission.executionMode, 'turbo');
  assert.equal(state.history.restoring, true);
  assert.equal(state.history.loaded, false);
  assert.equal(state.history.refreshNeeded, false);
  assert.equal(state.history.readingOlder, false);
  assert.equal(state.history.jumpLatest, true);
  assert.equal(state.history.pendingPreview, 'Draft title');
  assert.equal(state.draft.inNewDraft, false);
  assert.equal(state.draft.turn, null);
  assert.deepEqual(state.draft.pending, {operation_id: 'op-1', conversation_id: 'conv-old'});
  assert.equal(state.media.operation, '');

  // Selecting a newly created conversation mid-send keeps restoring=false and sendingOperation intact.
  state.submission.beginSend('send-op-2');
  const epoch2 = state.resetForConversationSwitch('conv-2', {userAction: false});
  assert.equal(epoch2, 2);
  assert.equal(state.history.restoring, false);
  assert.equal(state.submission.sending, true);
  assert.equal(state.submission.sendingOperation, 'send-op-2');
  assert.equal(state.selection.matchesTopic('conv-2', 2), true);
  assert.equal(state.selection.matchesTopic('conv-1', 2), false);
  state.submission.finishSend();
  assert.equal(state.submission.sending, false);
  assert.equal(state.submission.sendingOperation, '');

  // Entering a new draft clears conversation-scoped fields and preserves quick/panel readiness.
  state.selection.quick = true;
  state.submission.ensureCreateOperation(() => 'create-uuid');
  state.media.trackOperation('media-op-2');
  state.history.preview = true;
  state.history.pendingPreview = 'Unsent preview';
  state.draft.turn = {id: 'turn-2'};
  const epoch3 = state.resetForNewDraft();
  assert.equal(epoch3, 3);
  assert.equal(state.selection.selected, '');
  assert.equal(state.selection.quick, true);
  assert.equal(state.selection.focusApproval, '');
  assert.equal(state.submission.createOperation, '');
  assert.equal(state.history.pendingPreview, '');
  assert.equal(state.history.preview, false);
  assert.equal(state.history.loaded, false);
  assert.equal(state.draft.inNewDraft, true);
  assert.equal(state.draft.turn, null);
  assert.equal(state.draft.ready, true);
  assert.equal(state.draft.visible, true);
  assert.equal(state.media.operation, '');
});

test('destination switch, access denial, media consumption, and read-race helpers uphold invariants', () => {
  const state = createChatState();
  state.showFromReuse();
  state.draft.expanded = true;
  state.draft.markReady();
  state.draft.pending = {operation_id: 'op-a', conversation_id: 'conv-a'};
  state.submission.nodeBusy = true;
  state.submission.executionMode = 'turbo';
  state.submission.stoppingOperation = 'stop-a';
  state.submission.ensureCreateOperation(() => 'create-a');
  state.submission.syncActivityOp('op-a');
  state.submission.advanceActivityOffset(15);
  state.media.trackOperation('media-a');
  state.connection.connecting = Promise.resolve();
  state.connection.offline = true;

  // Destination switch bumps destinationEpoch and clears node-bound runtime state.
  const dest1 = state.resetForDestinationSwitch();
  assert.equal(dest1, 1);
  assert.equal(state.selection.matchesDestination(1), true);
  assert.equal(state.selection.matchesDestination(0), false);
  assert.equal(state.connection.connecting, null);
  assert.equal(state.draft.ready, false);
  assert.equal(state.draft.pending, null);
  assert.equal(state.draft.visible, true);
  assert.equal(state.draft.expanded, true);
  assert.equal(state.submission.nodeBusy, false);
  assert.equal(state.submission.executionMode, '');
  assert.equal(state.submission.stoppingOperation, '');
  assert.equal(state.submission.createOperation, '');
  assert.equal(state.submission.activityOp, '');
  assert.equal(state.submission.activityOffset, 0);
  assert.equal(state.media.operation, '');
  assert.equal(state.connection.markConnected(), true);
  assert.equal(state.connection.offline, false);

  // History read version & media operation helpers consume once.
  const epoch = state.resetForConversationSwitch('conv-b');
  state.history.beginRead(epoch);
  assert.equal(state.history.isReading(epoch), true);
  assert.equal(state.history.isIdle(), false);
  state.history.markChangedDuringRead(epoch);
  assert.equal(state.history.consumeChangedDuringRead(epoch), true);
  assert.equal(state.history.consumeChangedDuringRead(epoch), false);
  state.history.finishRead(epoch);
  assert.equal(state.history.isIdle(), true);

  state.media.trackOperation('media-b');
  assert.equal(state.media.consumeOperation('other'), false);
  assert.equal(state.media.consumeOperation('media-b'), true);
  assert.equal(state.media.consumeOperation('media-b'), false);

  // Access denial marks denied, bumps both epochs, and resets readiness/history/turn.
  state.draft.markReady();
  state.draft.turn = {id: 'turn-b'};
  state.history.loaded = true;
  state.history.preview = true;
  state.connection.connecting = Promise.resolve();
  state.media.trackOperation('media-c');
  state.resetForAccessDenied();
  assert.equal(state.connection.denied, true);
  assert.equal(state.connection.connecting, null);
  assert.equal(state.connection.offline, false);
  assert.equal(state.selection.destinationEpoch, 2);
  assert.equal(state.selection.epoch, epoch + 1);
  assert.equal(state.draft.ready, false);
  assert.equal(state.draft.turn, null);
  assert.equal(state.history.loaded, false);
  assert.equal(state.history.preview, false);
  assert.equal(state.media.operation, '');
});

test('chat state hideForReuse preserves reusable state while dispose tears down transient lifecycle state', () => {
  const state = createChatState();
  state.showFromReuse();
  state.draft.expanded = true;
  state.draft.markReady();
  state.resetForConversationSwitch('conv-live');
  state.draft.turn = {id: 'turn-live'};
  state.draft.pending = {operation_id: 'op-live', conversation_id: 'conv-live'};
  state.history.loaded = true;
  state.history.readingOlder = true;
  state.media.trackOperation('media-live');
  const pendingConnect = Promise.resolve();
  state.connection.connecting = pendingConnect;

  // Hide-and-reuse only clears visible; all live conversation state stays intact.
  state.hideForReuse();
  assert.equal(state.draft.visible, false);
  assert.equal(state.draft.expanded, true);
  assert.equal(state.draft.ready, true);
  assert.equal(state.draft.started, true);
  assert.equal(state.selection.selected, 'conv-live');
  assert.equal(state.selection.epoch, 1);
  assert.equal(state.selection.destinationEpoch, 0);
  assert.equal(state.history.loaded, true);
  assert.equal(state.history.readingOlder, true);
  assert.equal(state.media.operation, 'media-live');
  assert.equal(state.connection.connecting, pendingConnect);

  state.showFromReuse();
  assert.equal(state.draft.visible, true);

  // Dispose invalidates epochs and resets transient state permanently.
  state.submission.beginSend('send-live');
  state.submission.creatingRequest = Promise.resolve('conv-live');
  state.history.beginRead(1);
  state.history.pendingPreview = 'Preview';
  state.dispose();
  assert.equal(state.draft.visible, false);
  assert.equal(state.draft.ready, false);
  assert.equal(state.draft.turn, null);
  assert.equal(state.draft.pending, null);
  assert.equal(state.selection.destinationEpoch, 1);
  assert.equal(state.selection.epoch, 2);
  assert.equal(state.connection.connecting, null);
  assert.equal(state.connection.offline, false);
  assert.equal(state.submission.sending, false);
  assert.equal(state.submission.sendingOperation, '');
  assert.equal(state.submission.creatingRequest, null);
  assert.equal(state.history.loaded, false);
  assert.equal(state.history.loadingVersion, -1);
  assert.equal(state.history.pendingPreview, '');
  assert.equal(state.media.operation, '');
});

test('chatPanel preserves hide-and-reuse on visibility=false and disposes cleanly on pagehide', async () => {
  const h = harness();
  try {
    await h.open();
    const beforeHide = h.panel.liveTarget();
    assert.equal(beforeHide.conversation_id, A);
    const listsBeforeHide = h.requests.filter(r => r.action === 'list').length;
    const historiesBeforeHide = h.requests.filter(r => r.action === 'history').length;

    // Hide pauses polling without destroying live state or re-initializing on show.
    h.bridge.emit({kind: 'visibility', visible: false});
    await assert.rejects(h.tick(), /expected scheduled reconciliation/);
    h.bridge.emit({kind: 'visibility', visible: true});
    await flush();
    const afterShow = h.panel.liveTarget();
    assert.equal(afterShow.conversation_id, A);
    assert.equal(afterShow.selection, beforeHide.selection);
    assert.equal(afterShow.ready, true);
    assert.equal(h.requests.filter(r => r.action === 'list').length, listsBeforeHide);
    assert.equal(h.requests.filter(r => r.action === 'history').length, historiesBeforeHide);
    await h.tick();

    // pagehide permanently disposes timers, listeners, epochs, and readiness; a second dispose is a no-op.
    const requestCountBeforeUnload = h.requests.length;
    await window.fire('pagehide');
    await assert.rejects(h.tick(), /expected scheduled reconciliation/);
    assert.equal(h.panel.liveTarget().ready, false);
    assert.ok(h.panel.liveTarget().selection > beforeHide.selection);
    h.bridge.emit({kind: 'focus'});
    await flush();
    assert.equal(h.requests.length, requestCountBeforeUnload);
    assert.doesNotThrow(() => h.panel.dispose());
  } finally { h.close(); }
});

test('notificationView preserves hide-and-reuse on visibility=false and cleans up listeners and frames on pagehide', () => {
  const elements = new Map([
    ['notification', makeEventTarget('notification', 'main')],
    ['notification-open', makeEventTarget('notification-open', 'button')],
    ['notification-close', makeEventTarget('notification-close', 'button')],
    ['notification-name', makeEventTarget('notification-name', 'strong')],
    ['notification-result', makeEventTarget('notification-result', 'span')],
    ['notification-detail', makeEventTarget('notification-detail', 'span')],
    ['notification-error', makeEventTarget('notification-error', 'p')],
  ]);
  const doc = {documentElement: makeEventTarget('html', 'html'), getElementById: id => elements.get(id)};
  const win = makeEventTarget('window', 'window');
  const sent = [];
  const frames = [];
  const cancelledFrames = [];
  let unsubscribed = false;
  let receive = null;
  const bridge = {
    send: msg => sent.push(msg),
    subscribe: fn => { receive = fn; return () => { unsubscribed = true; receive = null; }; },
  };
  const card = {id: 7, run_id: 'run-7', name: 'build', result: 'succeeded', elapsed_seconds: 1.2, started_at: '2026-11-14T00:00:00Z'};

  notificationView({
    bridge,
    document: doc,
    window: win,
    frame: fn => frames.push(fn),
    cancelFrame: id => cancelledFrames.push(id),
  });
  receive({kind: 'init', generation: 'g1', theme: 'star', locale: 'en-US'});
  receive({kind: 'notification', card, layout: 1, theme: 'star', locale: 'en-US'});
  while (frames.length) frames.shift()();
  assert.equal(sent.at(-1).kind, 'rendered');

  // Hide-and-reuse: visibility=false only pauses hover state and keeps view reusable.
  elements.get('notification').dispatch('pointerenter');
  assert.equal(sent.at(-1).paused, true);
  receive({kind: 'visibility', visible: false});
  assert.equal(sent.at(-1).paused, false);
  assert.equal(unsubscribed, false);
  receive({kind: 'notification', card: {...card, id: 8}, layout: 2, theme: 'star', locale: 'en-US'});
  assert.equal(frames.length, 1);

  // pagehide cancels pending frame, unsubscribes bridge, and removes all DOM listeners.
  const sentBeforeUnload = sent.length;
  win.dispatch('pagehide');
  assert.equal(unsubscribed, true);
  assert.equal(cancelledFrames.length, 1);
  assert.equal(elements.get('notification').listenerCount(), 0);
  assert.equal(elements.get('notification-open').listenerCount(), 0);
  assert.equal(elements.get('notification-close').listenerCount(), 0);
  assert.equal(win.listenerCount('pagehide'), 0);

  // Even if a queued frame callback somehow invokes later, it emits nothing after pagehide.
  while (frames.length) frames.shift()();
  assert.equal(sent.length, sentBeforeUnload);
});

test('workerActionView preserves reuse across empty queue and clears timers, secrets, and listeners on pagehide', () => {
  const ids = [
    'action-root', 'action-collapsed', 'action-collapsed-text', 'action-expand-btn',
    'action-card', 'action-kind-badge', 'action-source', 'action-pager', 'action-prev',
    'action-counter', 'action-next', 'action-collapse-btn', 'action-queue-summary',
    'action-approval-body', 'action-tool-pill', 'action-risk-pill', 'action-project',
    'action-summary', 'action-cmd-wrap', 'action-cmd', 'action-cmd-toggle', 'action-paths',
    'action-reason', 'btn-allow-once', 'btn-allow-session', 'btn-deny', 'btn-cancel-approval',
    'action-input-body', 'action-input-project', 'action-input-note', 'action-questions', 'action-answer-input',
    'btn-send-answer', 'btn-cancel-input',
  ];
  const map = new Map(ids.map(id => [id, makeEventTarget(id)]));
  const doc = {
    documentElement: makeEventTarget('html', 'html'),
    getElementById: id => map.get(id),
    createElement: tag => makeEventTarget('', tag),
    querySelectorAll: () => [],
  };
  const win = makeEventTarget('window', 'window');
  const sent = [];
  const activeTimers = new Set();
  const frames = [];
  let timerSeq = 0;
  let unsubscribed = false;
  let receive = null;
  const bridge = {
    send: msg => sent.push(msg),
    subscribe: fn => { receive = fn; return () => { unsubscribed = true; receive = null; }; },
  };
  const schedule = fn => {
    const token = {id: ++timerSeq, fn};
    activeTimers.add(token);
    return token;
  };
  const cancelSchedule = token => activeTimers.delete(token);

  workerActionView({
    bridge,
    document: doc,
    window: win,
    frame: fn => frames.push(fn),
    schedule,
    cancelSchedule,
  });
  receive({kind: 'init', generation: 'g1', theme: 'star', locale: 'en-US'});

  // Empty queue (hide-and-reuse) keeps bridge and listeners intact for the next interaction.
  receive({kind: 'worker_actions', items: [], layout: 1, theme: 'star', locale: 'en-US'});
  assert.equal(unsubscribed, false);
  assert.ok(map.get('btn-allow-once').listenerCount('click') === 1);

  // Push secret question + switch-guard item so timers and secret inputs are both armed.
  const secretItem = {
    request_id: 'wir_sec',
    kind: 'input',
    worker_alias: 'w1',
    harness_id: 'codex',
    workspace_root: 'F:\\proj',
    summary: 'Enter token',
    questions: [{id: 'tok', question: 'Enter token', is_secret: true}],
  };
  receive({kind: 'worker_actions', items: [secretItem], layout: 2, theme: 'star', locale: 'en-US'});
  const secInput = map.get('action-questions').children[0].children.find(c => c.tagName === 'INPUT');
  secInput.value = 'super-secret-value';
  map.get('action-collapse-btn').dispatch('click');
  assert.ok(activeTimers.size > 0);

  // pagehide wipes secret DOM values, clears timers, unsubscribes bridge, and removes listeners.
  const sentBeforeUnload = sent.length;
  win.dispatch('pagehide');
  assert.equal(secInput.value, '');
  assert.equal(activeTimers.size, 0);
  assert.equal(unsubscribed, true);
  assert.equal(map.get('btn-allow-once').listenerCount(), 0);
  assert.equal(map.get('action-answer-input').listenerCount(), 0);
  assert.equal(win.listenerCount('pagehide'), 0);

  while (frames.length) frames.shift()();
  assert.equal(sent.length, sentBeforeUnload);
});

test('commandPanel preserves hide-and-reuse on setVisible(false) and cleans up on pagehide', () => {
  const cmdElements = new Map([
    ['command-panel', makeEventTarget('command-panel')],
    ['command-list', makeEventTarget('command-list')],
    ['command-message', makeEventTarget('command-message')],
    ['command-run', makeEventTarget('command-run', 'button')],
    ['command-empty', makeEventTarget('command-empty')],
    ['chat-send', makeEventTarget('chat-send', 'button')],
    ['open-home', makeEventTarget('open-home', 'button')],
    ['command-as-text', makeEventTarget('command-as-text', 'button')],
  ]);
  const cmdInput = makeEventTarget('input', 'textarea');
  cmdInput.value = '/';
  const prevDoc = globalThis.document;
  const prevWin = globalThis.window;
  const cmdWin = makeEventTarget('window', 'window');
  globalThis.document = {getElementById: id => cmdElements.get(id), createElement: tag => makeEventTarget('', tag)};
  globalThis.window = cmdWin;
  let cmdUnsubCount = 0;
  let cmdReceive = null;
  const cmdBridge = {
    subscribe: fn => { cmdReceive = fn; return () => { cmdUnsubCount++; cmdReceive = null; }; },
  };
  try {
    const panel = commandPanel(cmdBridge, {
      input: cmdInput,
      post() {},
      changed() {},
      sendText() {},
      homeError() {},
    });
    cmdReceive({kind: 'init'});
    panel.setVisible(false);
    assert.equal(cmdUnsubCount, 0);
    assert.equal(cmdInput.listenerCount('input'), 1);

    cmdWin.dispatch('pagehide');
    assert.equal(cmdUnsubCount, 2); // panel + commandClient both unsubscribed
    assert.equal(cmdInput.listenerCount(), 0);
    assert.equal(cmdWin.listenerCount('pagehide'), 0);
    assert.doesNotThrow(() => panel.dispose());
    assert.equal(cmdUnsubCount, 2);
  } finally {
    globalThis.document = prevDoc;
    globalThis.window = prevWin;
  }
});

test('command-log preserves hide-and-reuse on visibility=false and cleans up timers and listeners on pagehide', async () => {
  const elements = new Map();
  const get = id => {
    if (!elements.has(id)) elements.set(id, makeEventTarget(id));
    return elements.get(id);
  };
  const doc = {
    getElementById: get,
    createElement: tag => makeEventTarget('', tag),
    documentElement: makeEventTarget('html', 'html'),
    _listeners: new Map(),
    addEventListener(ev, fn) {
      if (!this._listeners.has(ev)) this._listeners.set(ev, []);
      this._listeners.get(ev).push(fn);
    },
    removeEventListener(ev, fn) {
      this._listeners.set(ev, (this._listeners.get(ev) || []).filter(item => item !== fn));
    },
  };
  const logWin = makeEventTarget('window', 'window');
  const timers = new Map();
  let seq = 0, unsubscribed = false, clientDisposed = false, graphDisposed = false, receive = null;
  const record = {run_id: 'run-1', phase: 'running', elapsed_seconds: 0, command: {name: 'test'}};
  const context = vm.createContext({
    document: doc,
    window: logWin,
    globalThis: null,
    applyI18n() {}, setLocale() {}, t: key => key, localizeError: () => '', formatDateTime: () => '',
    runStoppable: () => true, runLabel: () => '', reasonLabel: () => '', nodeName: () => '', nodeLabel: () => '', nodeState: () => '',
    logReadQueue: () => () => new Promise(() => {}),
    logPane: () => ({}),
    logGraphView: () => ({
      required: () => [record.run_id],
      metadata() {},
      refresh() {},
      setVisible() {},
      setEncoding() {},
      relocalize() {},
      target() {},
      dispose() { graphDisposed = true; },
    }),
    webview2Bridge: () => ({
      send() {},
      subscribe(fn) { receive = fn; return () => { unsubscribed = true; receive = null; }; },
    }),
    commandClient: () => ({
      call: async action => action === 'runs'
        ? {runs: {round_id: 'r1', latest_run_id: record.run_id, runs: [record]}}
        : {run: record},
      dispose() { clientDisposed = true; },
    }),
    setTimeout: fn => { timers.set(++seq, fn); return seq; },
    clearTimeout: id => timers.delete(id),
  });
  context.globalThis = context;
  const code = (await fs.readFile(new URL('../internal/quickinput/assets/command-log.mjs', import.meta.url), 'utf8')).replace(/^import .*;$/gm, '');
  vm.runInContext(code, context);

  receive({kind: 'init', generation: 'g1', command_id: 'cmd-1', locale: 'en-US', theme: 'star'});
  await flush();
  assert.equal(timers.size, 1);

  // Hide pauses timer without disposing; show resumes polling.
  receive({kind: 'visibility', visible: false});
  assert.equal(timers.size, 0);
  assert.equal(unsubscribed, false);
  assert.equal(clientDisposed, false);
  receive({kind: 'visibility', visible: true});
  await flush();
  assert.equal(timers.size, 1);

  // pagehide clears timer, disposes client & graphView, and removes listeners.
  logWin.dispatch('pagehide');
  assert.equal(timers.size, 0);
  assert.equal(unsubscribed, true);
  assert.equal(clientDisposed, true);
  assert.equal(graphDisposed, true);
  assert.equal((doc._listeners.get('pointerdown') || []).length, 0);
  assert.equal(get('log-menu').listenerCount('keydown'), 0);
  assert.equal(get('log-encoding').onchange, null);
  assert.equal(get('log-stop').onclick, null);
});
