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
import {createChatViewport} from './chat-viewport.mjs';
import {createChatReconcile} from './chat-reconcile.mjs';
import {createChatSubmission} from './chat-submission.mjs';
import {localizeError, onLocaleChange, t} from './i18n.mjs';

export function chatPanel(bridge, editor) {
  const query = id => document.getElementById(id);
  const panel = query('chat-panel'), scroll = query('chat-scroll'), status = query('chat-status');
  if (!panel) return {relocalize() {}, dispose() {}};
  const windowState = new ChatWindow();
  const cache = createHistoryCache();
  const outbox = new ChatOutbox();
  const list = query('chat-conversations');
  const sendButton = query('chat-send'), stopButton = query('chat-stop'), olderButton = query('chat-older');
  let connecting = null;
  const state = {
    selected: '', turn: null, pending: null, expanded: false, visible: false, ready: false,
    sending: false, sendingOperation: '', stoppingOperation: '', createOperation: '', creatingRequest: null,
    selection: 0, destination: 0, nodeBusy: false, started: false, quick: false, restoring: false,
    jumpLatest: false, historyLoaded: false, historyLoading: -1, readingOlder: false, refreshHistory: false,
    preview: false, offline: false, denied: false,
    executionMode: '', activityOffset: 0, activityOp: '',
    lastStatus: {kind: 'key', key: 'quickinput.chat_hint'},
    pendingPreview: '', inNewDraft: false, canSend: true, explicitTarget: false,
    focusApproval: '', changedDuringRead: -1, mediaOperation: '',
  };

  const cleanup = [];
  cleanup.push(cache.clear);
  const listen = (node, name, fn) => { node.addEventListener(name, fn); cleanup.push(() => node.removeEventListener(name, fn)); };
  const statusView = replyStatusView(status);
  statusView.message(t('quickinput.chat_hint'), false, true);
  const sayKey = (key, args) => {
    state.lastStatus = {kind: 'key', key, args};
    return statusView.message(t(key, args), false, key === 'quickinput.chat_hint' || key === 'quickinput.ui.start_new_hint');
  };
  const sayError = (err, fallbackKey = '') => {
    if (err?.code === 'switched') return;
    state.lastStatus = {kind: 'error', err, fallbackKey};
    return statusView.message(localizeError(err, fallbackKey));
  };
  const sayTurn = (suffixKey = '') => {
    const suffix = suffixKey ? t(suffixKey) : '';
    if (queue.enabled) {
      if (queue.state.active?.conversation_id === state.selected) {
        if (state.stoppingOperation === queue.state.active.operation_id) return sayKey('quickinput.ui.stopping');
        state.lastStatus = {kind: 'turn', suffixKey};
        return statusView.turn(queue.state.active, suffix);
      }
      if (queue.awaitingReply(state.selected)) {
        state.lastStatus = {kind: 'turn', suffixKey};
        return statusView.turn(null, suffix, true);
      }
      const failed = queue.failure(state.selected);
      if (failed?.turn) {
        state.lastStatus = {kind: 'turn', suffixKey};
        return statusView.turn(newerTurn(state.turn, failed.turn), suffix);
      }
      if (failed && !state.turn) return sayError(failed.error, 'quickinput.ui.prepare_failed');
    }
    state.lastStatus = {kind: 'turn', suffixKey};
    // An existing topic has no idle prompt until its turn is known. Showing
    // the keyboard hint here would flash it between two completed turns.
    if (state.selected && !state.historyLoaded && !state.turn && !state.sending && !suffix) {
      return statusView.message('', false, true);
    }
    statusView.turn(state.turn, suffix, state.sending && state.turn?.operation_id !== state.sendingOperation);
  };
  const canSubmit = (asText = false) => state.ready && !access.locked() && !state.sending && !images?.busy && (asText || !navigation.picking) &&
    (queue.enabled || (!state.nodeBusy && !unsettled(state.turn) && !outbox.pending(state.selected)));
  const otherSender = active => client.remote && active?.author_node_id && active.author_node_id !== client.local;
  const updateButtons = () => {
    statusView.offline(state.preview && state.offline);
    sendButton.disabled = !canSubmit();
    if (query('chat-role-as-text')) query('chat-role-as-text').disabled = !canSubmit(true);
    if (query('input')) query('input').readOnly = access.locked() || Boolean(images?.appending);
    for (const id of ['image-add','file-add']) {
      if (query(id)) query(id).disabled = access.locked() || Boolean(images?.busy || images?.items.length >= 4);
    }
    if (query('image-generate')) query('image-generate').disabled = access.locked() || Boolean(images?.busy || images?.items.length >= 4);
    const active = queue.enabled ? queue.state.active : state.turn;
    images?.syncLocked?.(); stopButton.hidden = active?.conversation_id !== state.selected || active?.delivery !== 'accepted' || !unsettled(active);
    stopButton.disabled = Boolean(state.stoppingOperation || otherSender(active));
    olderButton.hidden = !windowState.hasMore;
    olderButton.disabled = !state.ready || state.preview;
  };
  const idleDraftHintKey = () => (access.archived ? 'quickinput.people.role_archived' : state.canSend ? 'quickinput.ui.start_new_hint' : 'quickinput.ui.configure_model_hint');

  let viewport, reconcile, submission;
  const client = conversationClient(bridge, editor, value => submission.envelope(value), value => submission.receipt(value), invalidate);
  const draftsByNode = new Map();
  let directoryTimer;
  const people = participants(client);
  const retryRead = remoteReadRetry(
    () => client.remote && state.visible && state.expanded && state.selected && !state.denied,
    () => state.ready ? void safely(() => reconcile.openHistory()) : void connect()
  );
  cleanup.push(retryRead.reset);

  function invalidate(address, id, error) {
    if (!address?.node_id || address.node_id === client.local) return;
    cache.forget(address, id);
    historyList.forget(address, id);
    navigation.forget(address, id);
    if (error && !id && !address.role_id) unread.forget(address.node_id);
    if (address.node_id !== client.node || address.role_id && !people.same(address) ||
        !state.selected || id && id !== state.selected || state.denied) return;
    state.denied = true;
    state.destination++;
    connecting = null;
    leaveTopic();
    state.ready = state.historyLoaded = false;
    state.turn = null;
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
  const access = conversationAccess(people, client, query, refreshDirectory, res => { if (res.can_send !== undefined) state.canSend = res.can_send !== false; fillNodes(res); });
  const roleSync = chatRoleSync(query('chat-role-sync'), client);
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
    if (!state.selected) { if (access.archived) sayKey('quickinput.people.role_archived'); else if (state.lastStatus?.key === 'quickinput.people.role_archived') sayKey('quickinput.chat_hint'); }
  }
  const queue = operationQueue(client, outbox);
  const isBusy = () => Boolean(state.sending || state.nodeBusy || unsettled(state.turn) || outbox.pending(state.selected) || queue.waiting);
  const results = backgroundResults(client, () => viewport.paint(state.readingOlder), isBusy, id => reconcile.changed(id), (id, version, seq) => unread.results(id, version, seq));
  cleanup.push(results.clear);
  const connection = connectionView(query('chat-connection'), client, isBusy);

  const titles = createTitleRefresh({
    getSelection: () => ({selected: state.selected, selection: state.selection}),
    isVisible: () => state.visible,
    readConversation: id => client.call('select', {conversation_id: id}),
    updateConversationName: () => viewport.updateConversationName(),
    updateList: conversation => historyList.updateTitle(conversation),
  });
  const images = chatImages(client, {cache, conversation: () => state.selected, sending: () => state.sending, locked: access.locked, show: () => setExpanded(true),
    viewAction: (...args) => capture.viewAction(...args),
    report: error => sayError(error), changed: updateButtons, connect: () => state.ready ? Promise.resolve() : connect()});
  const drafts = conversationDrafts({editor, images});
  const historyList = createHistoryList({
    list, button: query('chat-history'), client, people, listen, setExpanded, safely, cache,
    isVisible: () => state.visible,
    getView: () => ({selected: state.selected, localTitles: titles.localTitles, activeDelivery: queue.state?.active?.delivery || ''}),
    drafts, onSelect: entry => openAddress(entry.address, entry.id ? entry : null, '', {quick: entry.quick, expand: true, latest: entry.unread}),
    onReveal: confirmVisible, preserveReading: (...args) => viewport.preserveReading(...args),
  });
  const navigation = chatNavigation({query, listen, editor, client, people, historyList, openAddress, setExpanded, connect, updateButtons, refreshDirectory, isArchived: () => access.archived,
    preserveReading: (...args) => viewport.preserveReading(...args), submit: (...args) => submission.submit(...args),
    view: () => ({expanded: state.expanded, ready: state.ready, started: state.started, quick: state.quick, id: state.selected, hasPendingOrImages: Boolean(state.sending || state.creatingRequest || state.pending || outbox.pending('') || images?.items?.length || images?.busy)})});
  const capture = chatCapture({query, listen, bridge, editor, images, client, state, people, access, navigation, openAddress, connect,
    pending: () => outbox.pending(state.selected), title: () => titles.meta?.title || titles.localTitles.get(state.selected),
    report: sayKey});
  cleanup.push(capture.dispose);
  const unread = chatUnread({client, people, button: query('chat-unread'), listen, historyList, changed: id => reconcile.changed(id), openAddress,
    current: () => ({id: state.selected, selection: state.selection, visible: state.visible, reading: state.visible && state.expanded && !historyList.covering && viewport.followsLatest()})});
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
    if (!state.visible || !client.local || state.denied) return;
    attention.show(state.expanded ? state.selected : '', client.generation);
    if (state.expanded) results.show(state.selected, state.selection, state.ready);
    else results.pause();
  }

  // Receipts and history can arrive in either order. Release matching previews
  // before reserving space for the remaining unsent bodies.
  function syncOutbox() {
    if (!windowState.restored) outbox.reconcile(windowState.messages, state.selected);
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
    if (state.selected === id && people.same(address)) {
      state.focusApproval = approval_id;
      historyList.close();
      state.readingOlder = false;
      scroll.scrollTop = scroll.scrollHeight;
      viewport.paint(); reconcile.changed(id);
      return true;
    }
    return openAddress(address, {id, shared: Boolean(source_node_id), source_node_id}, approval_id);
  }

  function confirmVisible() {
    if (state.ready && state.selected && state.historyLoaded) results.confirm(state.selected, state.selection, unread.readySequence());
  }
  listen(scroll, 'scroll', confirmVisible);

  function setExpanded(value) {
    state.expanded = value;
    syncSubscriptions();
    panel.hidden = !value;
    navigation.update();
    query('chat-expand').setAttribute('aria-expanded', String(value));
    editor.setExpanded(value);
    connection.visible(state.visible && state.expanded && state.ready);
    historyList.workspace(value);
    if (value) {
      viewport.paint();
      if (state.preview) reconcile.restoreReading();
      if (state.ready && state.selected && !state.historyLoaded && !state.preview) void safely(() => reconcile.openHistory());
    } else retryRead.reset();
    reconcile.schedule();
  }

  function connect() {
    const version = state.destination;
    if (!connecting) connecting = connectOnce(version).finally(() => {
      if (state.destination === version) connecting = null;
    });
    return connecting;
  }

  function applyInitialFallbackStatus(restored) {
    if (!restored && !state.selected) {
      state.inNewDraft = true;
      viewport.updateConversationName();
      if (state.sending) sayTurn();
      else sayKey(idleDraftHintKey());
    } else if (state.sending || state.selected) {
      sayTurn();
    } else {
      sayKey(idleDraftHintKey());
    }
  }

  async function connectOnce(version) {
    let selection;
    if (state.sending) sayTurn();
    try {
      let hello = await client.call('hello');
      if (state.destination !== version) return;
      if (hello.restoreTarget) {
        fillNodes({...hello, localDirectory: true});
        syncSubscriptions();
        hello = await client.call('hello');
        if (state.destination !== version) return;
      }
      fillNodes(hello);
      if (!state.started) {
        const id = hello.envelope.selection_cleared ? '' : hello.envelope.selected || hello.envelope.pending?.conversation_id || '';
        state.quick = !state.expanded && !id;
        drafts.start({address: people.current(), id, quick: state.quick});
      }
      state.canSend = hello.can_send !== false;
      images?.restore(hello.draft_images, hello.draft_quality, hello.generation_enabled, hello.capabilities);
      images?.submitted(hello.envelope.clear_image_ids);
      const conversations = state.explicitTarget && state.selected ? null : await client.call('list');
      if (state.destination !== version) return;
      if (queue.enabled) {
        for (const receipt of hello.envelope.pending_images ?? []) outbox.holdImages(receipt);
        const intent = hello.envelope.pending;
        if (intent) {
          titles.trackTurnOp(intent.operation_id);
          try {
            const receipt = await client.call('queue_item', {conversation_id: intent.conversation_id, operation_id: intent.operation_id});
            if (state.destination !== version) return;
            if (receipt.queue_item) outbox.queued(receipt.queue_item);
          } catch (error) { if (error.code !== 'not_found') throw error; }
        }
        await queue.refresh();
        if (state.destination !== version) return;
      }
      const explicitPending = hello.envelope.pending?.conversation_id || '';
      const explicitSelected = hello.envelope.selected || '';
      const cleared = hello.envelope.selection_cleared === true;
      if (state.explicitTarget) {
        if (!state.selected && state.inNewDraft) {
          void safely(() => client.call('select', {conversation_id: ''}));
          sayKey(idleDraftHintKey());
        } else if (state.selected) {
          selection = await client.call('select', {conversation_id: state.selected});
          if (state.destination !== version) return;
          syncMeta(selection.conversation);
        }
      } else {
        // Recent activity may be a remote user's request. Only an explicit
        // host selection or our pending operation can resume a conversation.
        const restored = cleared ? '' : (explicitSelected || explicitPending);
        if (restored && restored !== state.selected) {
          const matched = (conversations?.conversations ?? []).find(item => item.id === restored) ?? null;
          await select(restored, matched, false);
        } else {
          applyInitialFallbackStatus(restored);
        }
      }
      if (state.destination !== version) return;
      state.ready = state.started = true;
      if (state.offline) images?.retryFailedThumbnails();
      state.offline = false;
      retryRead.reset();
      syncSubscriptions();
      navigation.ready();
      if (state.destination !== version) return;
      connection.visible(state.visible && state.expanded);
      if (selection) sayTurn();
      viewport.updateConversationName();
      viewport.paint();
      // History can wait for a cold runtime. It does not decide whether
      // we have a destination, may send or should poll connection status.
      if (state.visible && state.expanded && state.selected && !queue.creating(state.selected)) void safely(() => reconcile.openHistory(selection));
      titles.resumePendingTitleRefresh();
    } catch (error) {
      if (state.destination !== version) return;
      if (error.code === 'switched') {
        // A hide/show can race the rejection of a suspended retry. The
        // focus handler may still be sharing this very connect promise.
        if (state.visible && !state.ready) return connectOnce(version);
        return;
      }
      if (!state.ready) connection.unavailable();
      state.offline = retryRead.schedule(error);
      if (state.visible && client.local) {
        syncSubscriptions();
        if (!state.started && client.node) {
          drafts.start({address: people.current(), id: state.selected, quick: state.quick});
          state.started = true;
          navigation.ready();
        }
      }
      sayError(error);
    } finally {
      if (state.destination === version) { updateButtons(); reconcile.schedule(); }
    }
  }

  function leaveTopic() {
    retryRead.reset();
    client.leaveTopic();
    reconcile.clearTopicTimers();
    state.selection++;
  }

  function enterNewDraft(notifyHost = true) {
    state.denied = false;
    state.explicitTarget = true;
    leaveTopic();
    state.stoppingOperation = '';
    state.selected = '';
    state.focusApproval = '';
    access.reset(null);
    navigation.update();
    state.pendingPreview = '';
    state.inNewDraft = true;
    state.createOperation = '';
    titles.select('');
    state.turn = null;
    state.mediaOperation = '';
    state.activityOffset = 0;
    state.activityOp = '';
    state.historyLoaded = false;
    state.refreshHistory = false;
    state.readingOlder = false;
    reconcile.resetTopic();
    historyList.close();
    viewport.updateConversationName();
    syncSubscriptions();
    viewport.paint();
    updateButtons();
    sayKey(idleDraftHintKey());
    if (notifyHost && state.ready) void safely(() => client.call('select', {conversation_id: ''}));
    reconcile.schedule();
  }

  function syncMeta(meta) {
    if (!meta || meta.id !== state.selected) return;
    access.sync(meta);
    navigation.remember(people.current(), titles.meta?.title ? {...meta, title: titles.meta.title} : meta);
    titles.syncConversationMeta(meta);
    updateButtons();
  }

  async function select(id, meta = null, userAction = true, approvalID = '', defer = false) {
    state.denied = false;
    if (userAction) state.explicitTarget = true;
    leaveTopic();
    state.stoppingOperation = '';
    state.selected = id;
    state.quick = false;
    state.restoring = !state.sendingOperation;
    navigation.remember(people.current(), meta || {id});
    state.focusApproval = approvalID;
    access.reset(meta || {id}, !meta || Boolean(approvalID) || Boolean(state.jumpLatest) || !userAction);
    state.inNewDraft = false;
    navigation.update();
    titles.select(id, meta);
    const version = state.selection;
    if (state.sendingOperation) outbox.bind(state.sendingOperation, id);
    state.turn = null;
    state.mediaOperation = '';
    state.activityOffset = 0;
    state.activityOp = '';
    state.historyLoaded = false;
    state.refreshHistory = false;
    state.readingOlder = false;
    reconcile.restoreTopic(meta);
    historyList.close();
    viewport.updateConversationName();
    sayTurn();
    if (defer) return;
    syncSubscriptions();
    viewport.paint();
    void safely(async () => {
      const response = await client.call('select', {conversation_id: id});
      if (state.selected === id && version === state.selection) syncMeta(response.conversation);
    });
    if (state.ready && state.expanded && !queue.creating(id)) {
      if (queue.enabled) void safely(() => reconcile.history()); else await reconcile.history();
    }
    if (state.selected === id && state.selection === version) titles.resumePendingTitleRefresh();
    reconcile.schedule();
  }

  async function safely(action) { try { return await action(); } catch (error) { sayError(error); } }

  function openAddress(address, entry = null, approvalID = '', options = {}) {
    if (state.sending || state.creatingRequest) { sayKey('quickinput.ui.sending_wait_switch'); return false; }
    const snapshot = editor.snapshot();
    if (!snapshot) { sayKey('quickinput.ui.ime_wait_switch'); return false; }
    if (images?.busy) { sayKey('quickinput.node.busy'); return false; }
    const beforeMention = navigation.close();
    const from = {address: people.current(), id: state.selected, quick: state.quick};
    const to = {address, id: entry?.id || '', quick: Boolean(options.quick)};
    navigation.savePosition(from.address, state.selected, scroll, render.expandedGroups());
    reconcile.saveTopic();
    const switched = safely(async () => {
      const change = !people.same(address) || !state.ready, expand = options.expand ?? !to.quick;
      if (!expand) setExpanded(false);
      if (change) switchTarget(address, Boolean(options.rememberLocalRole));
      else if (options.rememberLocalRole && address.node_id === client.local) void client.rememberLocalRole(address.role_id);
      else if (!entry && client.remote) access.probeRemote();
      drafts.switchTo(from, to, snapshot, beforeMention);
      state.quick = to.quick;
      state.jumpLatest = Boolean(options.latest || approvalID);
      // Install the next id and reset join state before painting either pane.
      if (entry) void select(entry.id, entry, true, approvalID, true);
      else {
        if (!state.quick) navigation.rememberDraft(address);
        enterNewDraft(!change);
      }
      setExpanded(expand);
      if (change) await connect();
      else if (entry) {
        const version = state.selection;
        let response;
        try {
          response = await client.call('select', {conversation_id: entry.id});
        } catch (error) {
          if (state.selection !== version) return;
          if (state.preview) {
            state.offline = retryRead.schedule(error);
            updateButtons();
          }
          throw error;
        }
        if (state.selection !== version) return;
        syncMeta(response.conversation);
        if (state.preview && state.visible && state.expanded) await reconcile.openHistory(response);
      }
      return state.ready && people.same(address) && state.selected === to.id && state.quick === to.quick;
    });
    return options.wait ? switched : true;
  }

  function switchTarget(address, rememberLocalRole = false) {
    state.destination++;
    connecting = null;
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
    state.pending = null;
    state.ready = state.nodeBusy = false;
    if (query('chat-turbo-badge')) query('chat-turbo-badge').hidden = true;
    images?.switchTarget();
    render([]);
  }

  if (query('chat-join')) listen(query('chat-join'), 'click', () => {
    if (!state.ready || state.sending || query('chat-join').hidden) return;
    viewport.preserveReading(() => {
      access.join();
      updateButtons();
    });
    query('input')?.focus({preventScroll: true});
  });
  listen(sendButton, 'click', () => submission.submit());
  listen(query('chat-refresh'), 'click', () => {
    retryRead.reset();
    state.denied = false;
    connection.refresh();
    images?.retryFailedThumbnails();
    return safely(() => state.ready && state.selected ? reconcile.history().then(reconcile.schedule) : connect());
  });
  listen(query('chat-latest'), 'click', () => safely(async () => {
    if (state.denied) return;
    const version = state.selection;
    state.readingOlder = false;
    scroll.scrollTop = scroll.scrollHeight;
    if (state.ready) await reconcile.history();
    else await connect();
    if (version !== state.selection) return;
    scroll.scrollTop = scroll.scrollHeight;
    confirmVisible();
    reconcile.schedule();
  }));
  listen(olderButton, 'click', () => safely(() => reconcile.history(true)));
  listen(stopButton, 'click', () => safely(() => submission.cancelActive()));

  function relocalize() {
    navigation.update();
    unread.render();
    viewport.updateConversationName();
    viewport.relocalizeTurboBadge();
    fillNodes();
    connection.relocalize();
    render.relocalize(); images?.paint();
    viewport.paint(state.readingOlder);
    historyList.relocalize();
    if (state.lastStatus?.kind === 'key') sayKey(state.lastStatus.key, state.lastStatus.args);
    else if (state.lastStatus?.kind === 'error') sayError(state.lastStatus.err, state.lastStatus.fallbackKey);
    else sayTurn(state.lastStatus?.suffixKey || '');
  }
  const unsubscribeLocale = onLocaleChange(relocalize);
  editor.onSubmit((...args) => submission.submit(...args));
  const unsubscribe = bridge.subscribe(message => {
    if (message.kind === 'quick_input' || message.kind === 'open_workspace') navigation.activate(message);
    if (message.kind === 'open_inbox') unread.open();
    if (message.kind === 'chat_changed' && !message.conversation_id && state.visible && client.node) {
      clearTimeout(directoryTimer);
      directoryTimer = setTimeout(() => { if (state.visible) refreshDirectory(); }, 100);
    }
    if (message.kind === 'focus' || message.kind === 'visibility' && message.visible) {
      state.visible = true;
      client.resume();
      statusView.visible(true);
      render.visible?.(true);
      connection.visible(state.expanded && state.ready);
      syncSubscriptions();
      // Give the reader a slot before the directory fan-out. An offline
      // selection must still leave the sidebar available to switch away.
      if (!state.ready) {
        if (!state.denied) void connect();
      } else if (state.expanded && state.selected && !state.historyLoaded && !queue.creating(state.selected)) {
        void safely(() => reconcile.openHistory());
      }
      if (client.local && state.started) {
        historyList.workspace(state.expanded);
        unread.visible();
        refreshDirectory();
        if (state.ready && !state.selected && client.remote) access.probeRemote();
        viewport.paint();
        if (state.preview) reconcile.restoreReading();
        reconcile.schedule();
        titles.resumePendingTitleRefresh();
      }
    } else if (message.kind === 'visibility' && !message.visible) {
      clearTimeout(directoryTimer);
      state.visible = false;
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
  function dispose() { clearTimeout(directoryTimer); state.visible = false; state.destination++; reconcile.dispose(); titles.clearTitleRefresh(); unsubscribeLocale(); connection.dispose(); statusView.dispose(); render.dispose(); images?.dispose(); unsubscribe(); client.dispose(); cleanup.forEach(remove => remove()); }
  listen(window, 'pagehide', dispose);
  return {
    relocalize, dispose,
    liveTarget: () => {
      const imagesBusy = Boolean(images?.busy || images?.items.length || capture.choosing);
      return {
        remote: client.remote, role_id: client.role, conversation_id: state.selected, selection: state.selection, imagesBusy, imageRevision: images?.revision ?? 0,
        restricted: access.shared || access.locked(),
        ready: !access.shared && !access.locked() && state.ready && !imagesBusy && !state.sending && !state.creatingRequest && !navigation.picking && !outbox.pending(state.selected),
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
