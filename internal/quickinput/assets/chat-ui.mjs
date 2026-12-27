import {chatNavigation} from './chat-navigation.mjs';
import {chatUnread} from './chat-unread.mjs';
import {conversationDrafts} from './chat-drafts.mjs';
import {chatImages} from './chat-images.mjs';
import {chatCapture} from './chat-capture.mjs';
import {backgroundResults} from './chat-results.mjs';
import {conversationClient} from './chat-client.mjs';
import {conversationAccess, participants, targetKey} from './chat-participants.mjs';
import {chatAttention} from './chat-attention.mjs';
import {chatRoleSync} from './chat-role-sync.mjs';
import {ChatWindow, unsettled, newerTurn} from './chat-model.mjs';
import {messageRenderer} from './chat-renderer.mjs';
import {ChatOutbox} from './chat-outbox.mjs';
import {replyStatusView} from './chat-status.mjs';
import {operationQueue} from './chat-queue.mjs';
import {connectionView, remoteReadRetry} from './chat-connection.mjs';
import {createHistoryCache} from './chat-history-cache.mjs';
import {createHistoryList} from './chat-history-list.mjs';
import {createTitleRefresh} from './chat-title-refresh.mjs';
import {installWindowLayout} from './window-layout.mjs';
import {createChatState} from './chat-state.mjs';
import {createChatViewport} from './chat-viewport.mjs';
import {createChatReconcile} from './chat-reconcile.mjs';
import {createChatSubmission} from './chat-submission.mjs';
import {localizeError, onLocaleChange, t} from './i18n.mjs';

/**
 * Mounts the quick-input persistent chat panel on top of the sealed host bridge.
 * @param {import('../../../types/chat.d.ts').ChatBridge} bridge
 * @param {import('../../../types/chat.d.ts').ChatEditorAdapter} editor
 * @returns {import('../../../types/chat.d.ts').ChatPanelHandle}
 */
export function chatPanel(bridge, editor) {
  /** @param {string} id */
  const query = id => document.getElementById(id);
  const panelEl = query('chat-panel'), scroll = query('chat-scroll'), status = query('chat-status');
  if (!panelEl) return {relocalize() {}, dispose() {}};
  const panel = panelEl;
  const windowState = new ChatWindow();
  const cache = createHistoryCache();
  const outbox = new ChatOutbox();
  const list = query('chat-conversations');
  const sendButton = /** @type {HTMLButtonElement | null} */ (query('chat-send'));
  const stopButton = /** @type {HTMLButtonElement | null} */ (query('chat-stop'));
  const olderButton = /** @type {HTMLButtonElement | null} */ (query('chat-older'));
  const state = createChatState();

  const cleanup = [];
  cleanup.push(cache.clear);
  const listen = (node, name, fn) => { node.addEventListener(name, fn); cleanup.push(() => node.removeEventListener(name, fn)); };
  const statusView = replyStatusView(status);
  statusView.message(t('quickinput.chat_hint'), false, true);
  const sayKey = (key, args) => {
    state.draft.setStatusKey(key, args);
    return statusView.message(t(key, args), false, key === 'quickinput.chat_hint' || key === 'quickinput.ui.start_new_hint');
  };
  const sayError = (err, fallbackKey = '') => {
    if (err?.code === 'switched') return;
    state.draft.setStatusError(err, fallbackKey);
    return statusView.message(localizeError(err, fallbackKey));
  };
  const sayTurn = (suffixKey = '') => {
    const suffix = suffixKey ? t(suffixKey) : '';
    const selectedID = state.selection.selected;
    if (queue.enabled) {
      if (queue.state.active?.conversation_id === selectedID) {
        if (state.submission.stoppingOperation === queue.state.active.operation_id) return sayKey('quickinput.ui.stopping');
        state.draft.setStatusTurn(suffixKey);
        return statusView.turn(queue.state.active, suffix);
      }
      if (queue.awaitingReply(selectedID)) {
        state.draft.setStatusTurn(suffixKey);
        return statusView.turn(null, suffix, true);
      }
      const failed = queue.failure(selectedID);
      if (failed?.turn) {
        state.draft.setStatusTurn(suffixKey);
        return statusView.turn(newerTurn(state.draft.turn, failed.turn), suffix);
      }
      if (failed && !state.draft.turn) return sayError(failed.error, 'quickinput.ui.prepare_failed');
    }
    state.draft.setStatusTurn(suffixKey);
    // An existing topic has no idle prompt until its turn is known. Showing
    // the keyboard hint here would flash it between two completed turns.
    if (selectedID && !state.history.loaded && !state.draft.turn && !state.submission.sending && !suffix) {
      return statusView.message('', false, true);
    }
    statusView.turn(state.draft.turn, suffix, state.submission.sending && state.draft.turn?.operation_id !== state.submission.sendingOperation);
  };
  const canSubmit = (asText = false) => state.draft.ready && !access.locked() && !state.submission.sending && !images?.busy && (asText || !navigation.picking) &&
    (queue.enabled || (!state.submission.nodeBusy && !unsettled(state.draft.turn) && !outbox.pending(state.selection.selected)));
  const otherSender = active => client.remote && active?.author_node_id && active.author_node_id !== client.local;
  const updateButtons = () => {
    statusView.offline(state.history.preview && state.connection.offline);
    if (sendButton) sendButton.disabled = !canSubmit();
    const roleAsText = /** @type {HTMLButtonElement | null} */ (query('chat-role-as-text'));
    if (roleAsText) roleAsText.disabled = !canSubmit(true);
    const inputEl = /** @type {HTMLTextAreaElement | null} */ (query('input'));
    if (inputEl) inputEl.readOnly = access.locked() || Boolean(images?.appending);
    const mediaDisabled = access.locked() || Boolean(images?.busy || (images?.items.length ?? 0) >= 4);
    for (const id of ['image-add', 'file-add']) {
      const btn = /** @type {HTMLButtonElement | null} */ (query(id));
      if (btn) btn.disabled = mediaDisabled;
    }
    const generateBtn = /** @type {HTMLButtonElement | null} */ (query('image-generate'));
    if (generateBtn) generateBtn.disabled = mediaDisabled;
    const active = queue.enabled ? queue.state.active : state.draft.turn;
    images?.syncLocked?.();
    if (stopButton) {
      stopButton.hidden = active?.conversation_id !== state.selection.selected || active?.delivery !== 'accepted' || !unsettled(active);
      stopButton.disabled = Boolean(state.submission.stoppingOperation || otherSender(active));
    }
    if (olderButton) {
      olderButton.hidden = !windowState.hasMore;
      olderButton.disabled = !state.draft.ready || state.history.preview;
    }
  };
  const idleDraftHintKey = () => (access.archived ? 'quickinput.people.role_archived' : state.submission.canSend ? 'quickinput.ui.start_new_hint' : 'quickinput.ui.configure_model_hint');

  let viewport, reconcile, submission;
  const client = conversationClient(bridge, editor, value => submission.envelope(value), value => submission.receipt(value), invalidate);
  const draftsByNode = new Map();
  let directoryTimer = null;
  let disposed = false;
  const people = participants(client);
  const retryRead = remoteReadRetry(
    () => client.remote && state.draft.visible && state.draft.expanded && state.selection.selected && !state.connection.denied,
    () => state.draft.ready ? void safely(() => reconcile.openHistory()) : void connect()
  );
  cleanup.push(retryRead.reset);

  function invalidate(address, id, error) {
    if (!address?.node_id || address.node_id === client.local) return;
    cache.forget(address, id);
    historyList.forget(address, id);
    navigation.forget(address, id);
    if (error && !id && !address.role_id) {
      if (error.code === 'forbidden' && error.message_key === 'err.peer.chat_denied') people.markNodeForbidden?.(address.node_id);
      unread.forget(address.node_id);
      historyList.syncReachability?.();
    }
    if (address.node_id !== client.node || address.role_id && !people.same(address) ||
        !state.selection.selected || id && id !== state.selection.selected || state.connection.denied) return;
    state.resetForAccessDenied();
    leaveTopic();
    queue.reset();
    results.clear();
    reconcile.resetTopic();
    reconcile.clearPollTimer();
    connection.visible(false);
    connection.unavailable();
    attention.pause();
    images?.switchTarget();
    render([]);
    if (error) sayError(error);
    else sayKey('quickinput.people.closed');
    updateButtons();
  }
  function refreshDirectory() {
    if (client.node) void client.call('nodes').then(fillNodes).catch(() => {});
  }
  const access = conversationAccess(people, client, query, refreshDirectory, res => { if (res.can_send !== undefined) state.submission.canSend = res.can_send !== false; fillNodes(res); });
  const roleSync = chatRoleSync(query('chat-role-sync'), client);
  /**
   * @param {any} [data]
   */
  function fillNodes(data) {
    const isFullLocalDir = Boolean(data && (data.localDirectory || (!client.remote && Array.isArray(data.nodes))));
    const isLocalResp = Boolean(data && (data.localDirectory || (!Array.isArray(data) && !client.remote)));
    const changedMembers = isFullLocalDir && data.nodes?.length ? cache.changedMembers(data.nodes) : [];
    if (changedMembers.length) {
      client.invalidateDirectory();
      unread.membersChanged(changedMembers);
    }
    for (const node_id of changedMembers) invalidate({node_id});
    people.populate(Array.isArray(data) ? data : data?.nodes, isFullLocalDir ? (data.history_targets ?? []) : undefined);
    navigation.reconcileLocalTarget(isLocalResp ? (data.last_local_role_id || '') : '', isFullLocalDir);
    roleSync.update(isLocalResp ? (data.role_sync_alerts ?? []) : undefined);
    historyList.directoryChanged(changedMembers.length > 0);
    access.syncDirectory?.(data, isFullLocalDir); access.show(); updateButtons(); navigation.update(); unread.visible();
    if (!state.selection.selected) {
      if (access.archived) sayKey('quickinput.people.role_archived');
      else if (state.draft.lastStatus?.kind === 'key' && state.draft.lastStatus.key === 'quickinput.people.role_archived') sayKey('quickinput.chat_hint');
    }
  }
  const queue = operationQueue(client, outbox);
  const isBusy = () => Boolean(state.submission.sending || state.submission.nodeBusy || unsettled(state.draft.turn) || outbox.pending(state.selection.selected) || queue.waiting);
  const results = backgroundResults(client, () => viewport.paint(state.history.readingOlder), isBusy, id => reconcile.changed(id), (id, version, seq) => unread.results(id, version, seq));
  cleanup.push(results.clear);
  const connection = connectionView(query('chat-connection'), client, isBusy);

  const titles = createTitleRefresh({
    getSelection: () => ({selected: state.selection.selected, selection: state.selection.epoch}),
    isVisible: () => state.draft.visible,
    readConversation: id => client.call('select', {conversation_id: id}),
    updateConversationName: () => viewport.updateConversationName(),
    updateList: conversation => historyList.updateTitle(conversation),
  });
  const images = chatImages(client, {cache, conversation: () => state.selection.selected, sending: () => state.submission.sending, locked: access.locked, show: () => setExpanded(true),
    viewAction: (op, file, source) => capture.viewAction?.(op, file, source),
    report: error => sayError(error), changed: updateButtons, connect: () => state.draft.ready ? Promise.resolve() : connect()});
  const drafts = conversationDrafts({editor, images});
  const historyList = createHistoryList({
    list, button: query('chat-history'), client, people, listen, setExpanded, safely, cache,
    isVisible: () => state.draft.visible,
    getView: () => ({selected: state.selection.selected, localTitles: titles.localTitles, activeDelivery: queue.state?.active?.delivery || ''}),
    drafts, onSelect: entry => openAddress(entry.address, entry.id ? entry : null, '', {quick: entry.quick, expand: true, latest: entry.unread}),
    onReveal: confirmVisible, preserveReading: (...args) => viewport.preserveReading(...args),
  });
  const navigation = chatNavigation({query, listen, editor, client, people, historyList, openAddress, setExpanded, connect, updateButtons, refreshDirectory, isArchived: () => access.archived,
    preserveReading: (...args) => viewport.preserveReading(...args), submit: (...args) => submission.submit(...args),
    view: () => ({expanded: state.draft.expanded, ready: state.draft.ready, started: state.draft.started, quick: state.selection.quick, id: state.selection.selected, hasPendingOrImages: Boolean(state.submission.sending || state.submission.creatingRequest || state.draft.pending || outbox.pending('') || images?.items?.length || images?.busy)})});
  const capture = chatCapture({query, listen, bridge, editor, images, client, state, people, access, navigation, openAddress, connect,
    pending: () => outbox.pending(state.selection.selected), title: () => titles.meta?.title || titles.localTitles.get(state.selection.selected),
    report: sayKey});
  cleanup.push(capture.dispose);
  const unread = chatUnread({client, people, button: query('chat-unread'), listen, historyList, refreshDirectory, changed: id => reconcile.changed(id), openAddress,
    current: () => ({id: state.selection.selected, selection: state.selection.epoch, visible: state.draft.visible, reading: state.draft.visible && state.draft.expanded && !historyList.covering && viewport.followsLatest()})});
  cleanup.push(unread.pause);
  const attention = chatAttention({client, bridge, jump, changed: id => reconcile.changed(id), onItems: historyList.approvals, approve: (...args) => reconcile.approveTool(...args), nodeName: people.nodeName, assistant: people.assistant,
    expand: () => setExpanded(true), refreshInbox: all => { historyList.refresh(people.current()); unread.visible(); if (all) refreshDirectory(); }});
  cleanup.push(attention.dispose);

  const render = messageRenderer(query('chat-messages'), {
    author: access.author, imageView: images?.imageView,
    copy: text => viewport.copy(text),
    expand: (id, restart) => viewport.expandMessage(id, restart),
    approve: (approvalID, decision) => reconcile.approveTool(approvalID, decision),
  });

  function syncSubscriptions() {
    if (!state.draft.visible || !client.local || state.connection.denied) return;
    attention.show(state.draft.expanded ? state.selection.selected : '', client.generation);
    if (state.draft.expanded) results.show(state.selection.selected, state.selection.epoch, state.draft.ready);
    else results.pause();
  }

  // Receipts and history can arrive in either order. Release matching previews
  // before reserving space for the remaining unsent bodies.
  function syncOutbox() {
    if (!windowState.restored) outbox.reconcile(windowState.messages, state.selection.selected);
    windowState.reserve(outbox.reservedBytes);
  }

  viewport = createChatViewport({
    query, scroll, state, windowState, outbox, results, client, editor,
    titles, render, updateButtons, sayKey, sayError, sayTurn,
  });
  const disposeLayout = installWindowLayout({query, listen, editor, bridge, viewport, state, scroll});
  if (disposeLayout) cleanup.push(disposeLayout);
  reconcile = createChatReconcile({
    state, client, windowState, outbox, queue, results, people, navigation, unread,
    titles, attention, render, viewport, scroll, syncMeta, syncOutbox, updateButtons,
    sayKey, sayError, sayTurn, safely, cache, retryRead, isBusy, connection,
  });
  submission = createChatSubmission({
    state, client, editor, outbox, queue, people, access, images, drafts, titles,
    historyList, connection, viewport, reconcile, scroll, select, setExpanded,
    syncOutbox, updateButtons, canSubmit, otherSender, sayKey, sayError, sayTurn,
  });

  function jump({conversation_id: id, approval_id, source_node_id, target}) {
    if (!id || !client.local) return false;
    const address = {node_id: target?.node_id || client.local, role_id: target?.role_id || 'default'};
    // Remote cards live in the dedicated approvals panel, not in messages.
    if (address.node_id !== client.local) approval_id = '';
    setExpanded(true);
    if (state.selection.selected === id && people.same(address)) {
      state.selection.focusApproval = approval_id;
      historyList.close();
      state.history.readingOlder = false;
      if (scroll) scroll.scrollTop = scroll.scrollHeight;
      viewport.paint(); reconcile.changed(id);
      return true;
    }
    return openAddress(address, {id, shared: Boolean(source_node_id), source_node_id}, approval_id);
  }

  function confirmVisible() {
    if (state.draft.ready && state.selection.selected && state.history.loaded) results.confirm(state.selection.selected, state.selection.epoch, unread.readySequence());
  }
  if (scroll) listen(scroll, 'scroll', confirmVisible);

  /** @param {boolean} value */
  function setExpanded(value) {
    state.draft.expanded = value;
    syncSubscriptions();
    panel.hidden = !value;
    navigation.update();
    query('chat-expand')?.setAttribute('aria-expanded', String(value));
    editor.setExpanded(value);
    connection.visible(state.draft.visible && state.draft.expanded && state.draft.ready);
    historyList.workspace(value);
    if (value) {
      viewport.paint();
      if (state.history.preview) reconcile.restoreReading();
      if (state.draft.ready && state.selection.selected && !state.history.loaded && !state.history.preview) void safely(() => reconcile.openHistory());
    } else retryRead.reset();
    reconcile.schedule();
  }

  function connect() {
    const version = state.selection.destinationEpoch;
    if (!state.connection.connecting) {
      state.connection.connecting = connectOnce(version).finally(() => {
        if (state.selection.matchesDestination(version)) state.connection.clearConnecting();
      });
    }
    return state.connection.connecting;
  }

  function applyInitialFallbackStatus(restored) {
    if (!restored && !state.selection.selected) {
      state.draft.inNewDraft = true;
      viewport.updateConversationName();
      if (state.submission.sending) sayTurn();
      else sayKey(idleDraftHintKey());
    } else if (state.submission.sending || state.selection.selected) {
      sayTurn();
    } else {
      sayKey(idleDraftHintKey());
    }
  }

  async function connectOnce(version) {
    let selection;
    if (state.submission.sending) sayTurn();
    try {
      let hello = await client.call('hello');
      if (!state.selection.matchesDestination(version)) return;
      if (hello.restoreTarget) {
        fillNodes({...hello, localDirectory: true});
        syncSubscriptions();
        hello = await client.call('hello');
        if (!state.selection.matchesDestination(version)) return;
      }
      fillNodes(hello);
      if (!state.draft.started) {
        const id = hello.envelope.selection_cleared ? '' : hello.envelope.selected || hello.envelope.pending?.conversation_id || '';
        state.selection.quick = !state.draft.expanded && !id;
        drafts.start({address: people.current(), id, quick: state.selection.quick});
      }
      state.submission.canSend = hello.can_send !== false;
      images?.restore(hello.draft_images, hello.draft_quality, hello.generation_enabled, hello.capabilities);
      images?.submitted(hello.envelope.clear_image_ids);
      const conversations = state.selection.explicitTarget && state.selection.selected ? null : await client.call('list');
      if (!state.selection.matchesDestination(version)) return;
      if (queue.enabled) {
        for (const receipt of hello.envelope.pending_images ?? []) outbox.holdImages(receipt);
        const intent = hello.envelope.pending;
        if (intent) {
          titles.trackTurnOp(intent.operation_id);
          try {
            const receipt = await client.call('queue_item', {conversation_id: intent.conversation_id, operation_id: intent.operation_id});
            if (!state.selection.matchesDestination(version)) return;
            if (receipt.queue_item) outbox.queued(receipt.queue_item);
          } catch (error) { if (error.code !== 'not_found') throw error; }
        }
        await queue.refresh();
        if (!state.selection.matchesDestination(version)) return;
      }
      const explicitPending = hello.envelope.pending?.conversation_id || '';
      const explicitSelected = hello.envelope.selected || '';
      const cleared = hello.envelope.selection_cleared === true;
      if (state.selection.explicitTarget) {
        if (!state.selection.selected && state.draft.inNewDraft) {
          void safely(() => client.call('select', {conversation_id: ''}));
          sayKey(idleDraftHintKey());
        } else if (state.selection.selected) {
          selection = await client.call('select', {conversation_id: state.selection.selected});
          if (!state.selection.matchesDestination(version)) return;
          syncMeta(selection.conversation);
        }
      } else {
        // Recent activity may be a remote user's request. Only an explicit
        // host selection or our pending operation can resume a conversation.
        const restored = cleared ? '' : (explicitSelected || explicitPending);
        if (restored && restored !== state.selection.selected) {
          const matched = (conversations?.conversations ?? []).find(item => item.id === restored) ?? null;
          await select(restored, matched, false);
        } else {
          applyInitialFallbackStatus(restored);
        }
      }
      if (!state.selection.matchesDestination(version)) return;
      state.draft.markReady();
      if (state.connection.markConnected()) images?.retryFailedThumbnails();
      if (client.remote && people.markNodeOnline?.(client.node)) historyList.refresh({node_id: client.node, role_id: ''});
      retryRead.reset();
      syncSubscriptions();
      navigation.ready();
      if (!state.selection.matchesDestination(version)) return;
      connection.visible(state.draft.visible && state.draft.expanded);
      if (selection) sayTurn();
      viewport.updateConversationName();
      viewport.paint();
      // History can wait for a cold runtime. It does not decide whether
      // we have a destination, may send or should poll connection status.
      if (state.draft.visible && state.draft.expanded && state.selection.selected && !queue.creating(state.selection.selected)) void safely(() => reconcile.openHistory(selection));
      titles.resumePendingTitleRefresh();
    } catch (error) {
      if (!state.selection.matchesDestination(version)) return;
      if (error.code === 'switched') {
        // A hide/show can race the rejection of a suspended retry. The
        // focus handler may still be sharing this very connect promise.
        if (state.draft.visible && !state.draft.ready) return connectOnce(version);
        return;
      }
      if (!state.draft.ready) connection.unavailable();
      state.connection.offline = retryRead.schedule(error);
      if (client.remote && ['unavailable', 'unknown'].includes(error.code)) {
        people.markNodeOffline?.(client.node);
        historyList.syncReachability?.();
      }
      if (state.draft.visible && client.local) {
        syncSubscriptions();
        if (!state.draft.started && client.node) {
          drafts.start({address: people.current(), id: state.selection.selected, quick: state.selection.quick});
          state.draft.started = true;
          navigation.ready();
        }
      }
      sayError(error);
    } finally {
      if (state.selection.matchesDestination(version)) { updateButtons(); reconcile.schedule(); }
    }
  }

  function leaveTopic() {
    retryRead.reset();
    client.leaveTopic();
    reconcile.clearTopicTimers();
  }

  function enterNewDraft(notifyHost = true) {
    leaveTopic();
    state.resetForNewDraft();
    access.reset(null);
    navigation.update();
    titles.select('');
    reconcile.resetTopic();
    historyList.close();
    viewport.updateConversationName();
    syncSubscriptions();
    viewport.paint();
    updateButtons();
    sayKey(idleDraftHintKey());
    if (notifyHost && state.draft.ready) void safely(() => client.call('select', {conversation_id: ''}));
    reconcile.schedule();
  }

  function syncMeta(meta) {
    if (!meta || meta.id !== state.selection.selected) return;
    access.sync(meta);
    navigation.remember(people.current(), titles.meta?.title ? {...meta, title: titles.meta.title} : meta);
    titles.syncConversationMeta(meta);
    updateButtons();
  }

  /**
   * @param {string} id
   * @param {import('../../../types/chat.d.ts').ConversationMeta | null} [meta=null]
   * @param {boolean} [userAction=true]
   * @param {string} [approvalID='']
   * @param {boolean} [defer=false]
   */
  async function select(id, meta = null, userAction = true, approvalID = '', defer = false) {
    leaveTopic();
    const version = state.resetForConversationSwitch(id, {userAction, approvalID});
    navigation.remember(people.current(), meta || {id});
    access.reset(meta || {id}, !meta || Boolean(approvalID) || Boolean(state.history.jumpLatest) || !userAction);
    navigation.update();
    titles.select(id, meta);
    if (state.submission.sendingOperation) outbox.bind(state.submission.sendingOperation, id);
    reconcile.restoreTopic(meta);
    historyList.close();
    viewport.updateConversationName();
    sayTurn();
    if (defer) return;
    syncSubscriptions();
    viewport.paint();
    void safely(async () => {
      const response = await client.call('select', {conversation_id: id});
      if (state.selection.matchesTopic(id, version)) syncMeta(response.conversation);
    });
    if (state.draft.ready && state.draft.expanded && !queue.creating(id)) {
      if (queue.enabled) void safely(() => reconcile.history()); else await reconcile.history();
    }
    if (state.selection.matchesTopic(id, version)) titles.resumePendingTitleRefresh();
    reconcile.schedule();
  }

  async function safely(action) { try { return await action(); } catch (error) { sayError(error); } }

  /**
   * @param {import('../../../types/chat.d.ts').TargetAddress} address
   * @param {import('../../../types/chat.d.ts').ConversationMeta | null} [entry=null]
   * @param {string} [approvalID='']
   * @param {{quick?: boolean, expand?: boolean, latest?: boolean, rememberLocalRole?: boolean, wait?: boolean}} [options={}]
   */
  function openAddress(address, entry = null, approvalID = '', options = {}) {
    if (state.submission.sending || state.submission.creatingRequest) { sayKey('quickinput.ui.sending_wait_switch'); return false; }
    const snapshot = editor.snapshot();
    if (!snapshot) { sayKey('quickinput.ui.ime_wait_switch'); return false; }
    if (images?.busy) { sayKey('quickinput.node.busy'); return false; }
    const beforeMention = navigation.close();
    const from = {address: people.current(), id: state.selection.selected, quick: state.selection.quick};
    const to = {address, id: entry?.id || '', quick: Boolean(options.quick)};
    navigation.savePosition(from.address, state.selection.selected, scroll, render.expandedGroups());
    reconcile.saveTopic();
    const switched = safely(async () => {
      const change = !people.same(address) || !state.draft.ready, expand = options.expand ?? !to.quick;
      if (!expand) setExpanded(false);
      if (change) switchTarget(address, Boolean(options.rememberLocalRole));
      else if (options.rememberLocalRole && address.node_id === client.local) void client.rememberLocalRole(address.role_id);
      else if (!entry && client.remote) access.probeRemote();
      drafts.switchTo(from, to, snapshot, beforeMention);
      state.selection.quick = to.quick;
      state.history.jumpLatest = Boolean(options.latest || approvalID);
      // Install the next id and reset join state before painting either pane.
      if (entry) void select(entry.id, entry, true, approvalID, true);
      else {
        if (!state.selection.quick) navigation.rememberDraft(address);
        enterNewDraft(!change);
      }
      setExpanded(expand);
      if (change) await connect();
      else if (entry) {
        const version = state.selection.epoch;
        let response;
        try {
          response = await client.call('select', {conversation_id: entry.id});
        } catch (error) {
          if (!state.selection.matchesEpoch(version)) return;
          if (state.history.preview) {
            state.connection.offline = retryRead.schedule(error);
            updateButtons();
          }
          throw error;
        }
        if (!state.selection.matchesEpoch(version)) return;
        syncMeta(response.conversation);
        if (state.history.preview && state.draft.visible && state.draft.expanded) await reconcile.openHistory(response);
      }
      return state.draft.ready && people.same(address) && state.selection.selected === to.id && state.selection.quick === to.quick;
    });
    return options.wait ? switched : true;
  }

  function switchTarget(address, rememberLocalRole = false) {
    state.resetForDestinationSwitch();
    reconcile.clearPollTimer();
    attention.pause();
    results.clear();
    connection.visible(false);
    connection.switching();
    titles.clearTitleRefresh();
    draftsByNode.set(targetKey(people.current()), outbox.entries);
    outbox.entries = draftsByNode.get(targetKey(address)) ?? new Map();
    client.choose(address.node_id, address.role_id, rememberLocalRole);
    fillNodes();
    queue.reset();
    const turboBadge = query('chat-turbo-badge');
    if (turboBadge) turboBadge.hidden = true;
    images?.switchTarget();
    render([]);
  }

  const joinButton = query('chat-join');
  if (joinButton) listen(joinButton, 'click', () => {
    if (!state.draft.ready || state.submission.sending || joinButton.hidden) return;
    viewport.preserveReading(() => {
      access.join();
      updateButtons();
    });
    query('input')?.focus({preventScroll: true});
  });
  if (sendButton) listen(sendButton, 'click', () => submission.submit());
  const refreshButton = query('chat-refresh');
  if (refreshButton) listen(refreshButton, 'click', () => {
    retryRead.reset();
    state.connection.clearDenied();
    connection.refresh();
    images?.retryFailedThumbnails();
    return safely(() => state.draft.ready && state.selection.selected ? reconcile.history().then(reconcile.schedule) : connect());
  });
  const latestButton = query('chat-latest');
  if (latestButton) listen(latestButton, 'click', () => safely(async () => {
    if (state.connection.denied) return;
    const version = state.selection.epoch;
    state.history.readingOlder = false;
    if (scroll) scroll.scrollTop = scroll.scrollHeight;
    if (state.draft.ready) await reconcile.history();
    else await connect();
    if (!state.selection.matchesEpoch(version)) return;
    if (scroll) scroll.scrollTop = scroll.scrollHeight;
    confirmVisible();
    reconcile.schedule();
  }));
  if (olderButton) listen(olderButton, 'click', () => safely(() => reconcile.history(true)));
  if (stopButton) listen(stopButton, 'click', () => safely(() => submission.cancelActive()));

  function relocalize() {
    navigation.update();
    unread.render();
    viewport.updateConversationName();
    viewport.relocalizeTurboBadge();
    fillNodes();
    connection.relocalize();
    render.relocalize(); images?.paint();
    viewport.paint(state.history.readingOlder);
    historyList.relocalize();
    const last = state.draft.lastStatus;
    if (last?.kind === 'key') sayKey(last.key, last.args);
    else if (last?.kind === 'error') sayError(last.err, last.fallbackKey);
    else sayTurn(last?.suffixKey || '');
  }
  const unsubscribeLocale = onLocaleChange(relocalize);
  editor.onSubmit((...args) => submission.submit(...args));
  const unsubscribe = bridge.subscribe(message => {
    if (message.kind === 'quick_input' || message.kind === 'open_workspace') navigation.activate(message);
    if (message.kind === 'open_inbox') unread.open();
    if (message.kind === 'chat_changed' && !message.conversation_id && state.draft.visible && client.node) {
      clearTimeout(directoryTimer);
      directoryTimer = setTimeout(() => { directoryTimer = null; if (!disposed && state.draft.visible) refreshDirectory(); }, 100);
    }
    if (message.kind === 'focus' || message.kind === 'visibility' && message.visible) {
      state.showFromReuse();
      client.resume();
      statusView.visible(true);
      render.visible?.(true);
      connection.visible(state.draft.expanded && state.draft.ready);
      syncSubscriptions();
      // Give the reader a slot before the directory fan-out. An offline
      // selection must still leave the sidebar available to switch away.
      if (!state.draft.ready) {
        if (!state.connection.denied) void connect();
      } else if (state.draft.expanded && state.selection.selected && !state.history.loaded && !queue.creating(state.selection.selected)) {
        void safely(() => reconcile.openHistory());
      }
      if (client.local && state.draft.started) {
        historyList.workspace(state.draft.expanded);
        unread.visible();
        refreshDirectory();
        if (state.draft.ready && !state.selection.selected && client.remote) access.probeRemote();
        viewport.paint();
        if (state.history.preview) reconcile.restoreReading();
        reconcile.schedule();
        titles.resumePendingTitleRefresh();
      }
    } else if (message.kind === 'visibility' && !message.visible) {
      clearTimeout(directoryTimer);
      directoryTimer = null;
      state.hideForReuse();
      retryRead.reset();
      if (!message.capture) client.pause();
      attention.pause();
      if (!message.capture) access.leave();
      updateButtons();
      historyList.suspend();
      unread.pause();
      if (!message.capture) navigation.suspend();
      results.pause();
      statusView.visible(false);
      render.visible?.(false);
      connection.visible(false);
      reconcile.clearPollTimer();
      titles.clearTitleRefresh();
    }
  });
  updateButtons();
  function dispose() {
    if (disposed) return;
    disposed = true;
    clearTimeout(directoryTimer);
    directoryTimer = null;
    state.dispose();
    historyList.suspend();
    reconcile.dispose();
    titles.clearTitleRefresh();
    unsubscribeLocale();
    connection.dispose();
    statusView.dispose();
    render.dispose();
    images?.dispose();
    unsubscribe();
    client.dispose();
    cleanup.forEach(remove => remove());
  }
  listen(window, 'pagehide', dispose);
  return {
    relocalize, dispose,
    liveTarget: () => {
      const imagesBusy = Boolean(images?.busy || images?.items.length || capture.choosing);
      return {
        remote: client.remote, role_id: client.role, conversation_id: state.selection.selected, selection: state.selection.epoch, imagesBusy, imageRevision: images?.revision ?? 0,
        restricted: access.shared || access.locked(),
        ready: !access.shared && !access.locked() && state.draft.ready && !imagesBusy && !state.submission.sending && !state.submission.creatingRequest && !navigation.picking && !outbox.pending(state.selection.selected),
      };
    },
    async submitLive(id, conversation) {
      if (access.shared || access.locked()) throw Object.assign(new Error('busy'), {code: 'busy'});
      const result = await submission.submit(id, conversation);
      if (!result) throw Object.assign(new Error('busy'), {code: 'busy'});
      return result;
    },
  };
}
