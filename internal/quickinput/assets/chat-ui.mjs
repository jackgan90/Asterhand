import {conversationClient} from './chat-client.mjs';
import {ChatWindow, awaitingReply, unsettled, newerTurn} from './chat-model.mjs';
import {messageRenderer} from './chat-renderer.mjs';
import {ChatOutbox} from './chat-outbox.mjs';
import {replyStatusView} from './chat-status.mjs';
import {operationQueue} from './chat-queue.mjs';
import {connectionView} from './chat-connection.mjs';
import {conversationHeaderState, fallbackTitlePreview, renderConversationList} from './chat-history-view.mjs';
import {localizeError, onLocaleChange, t} from './i18n.mjs';

export function chatPanel(bridge, editor) {
  const query = id => document.getElementById(id);
  const panel = query('chat-panel'), scroll = query('chat-scroll'), status = query('chat-status');
  if (!panel) return {relocalize() {}, dispose() {}};
  const windowState = new ChatWindow();
  const outbox = new ChatOutbox();
  let sendingOperation = '';
  let connecting = null;
  const list = query('chat-conversations');
  const sendButton = query('chat-send'), stopButton = query('chat-stop'), olderButton = query('chat-older');
  let selected = '', turn = null, pending = null, expanded = false, visible = false, ready = false;
  let sending = false, polling = false, loading = false, timer = null, selection = 0, nodeBusy = false;
  let stoppingOperation = '';
  let createOperation = '', listOffset = 0, lastListState = null;
  let creatingRequest = null;
  let draftDecision = null, historyLoaded = false, historyLoading = -1, readingOlder = false, refreshHistory = false;
  let executionMode = '';
  let activityOffset = 0, activityOp = '';
  let lastStatus = {kind: 'key', key: 'quickinput.chat_hint'};
  let selectedMeta = null, pendingPreview = '', inNewDraft = false, canSend = true;
  let explicitTarget = false, listGeneration = 0, listOpen = false;
  let titleRefreshTimer = null, titleRefreshAttempts = 0, titleRefreshTarget = '', titleRefreshInFlight = false;
  const localTitles = new Map();
  const localTitleOps = new Map();
  const trackedTurnOps = new Set();
  const awaitingTitleTargets = new Map();
  const titleRefreshDelays = {
    generated: [1500, 3500, 5000],
    any: [300, 1200, 2500],
  };
  const titleRefreshFollowupMs = 2500;
  const maxTitleRefreshAttempts = 24;
  const titleRefreshSatisfied = target => target === 'any' ? Boolean(selectedMeta?.title) : selectedMeta?.title_source === 'generated';
  const trackTurnOp = opID => {
    if (!opID) return;
    if (trackedTurnOps.size >= 64) trackedTurnOps.delete(trackedTurnOps.values().next().value);
    trackedTurnOps.add(opID);
  };
  const updateConversationName = () => {
    const headerName = query('chat-conversation-name');
    if (!headerName) return;
    headerName.removeAttribute?.('data-i18n');
    const state = conversationHeaderState({
      selected,
      meta: selectedMeta,
      localTitle: selected ? localTitles.get(selected) || '' : '',
      pendingPreview,
      inNewDraft,
      ready,
    });
    headerName.textContent = state.text;
    if (state.tooltip) headerName.setAttribute?.('title', state.tooltip);
    else headerName.removeAttribute?.('title');
  };
  const clearTitleRefresh = () => {
    clearTimeout(titleRefreshTimer);
    titleRefreshTimer = null;
    titleRefreshAttempts = 0;
    titleRefreshTarget = '';
    titleRefreshInFlight = false;
  };
  const clearRejectedLocalTitle = (convID, opID) => {
    if (!convID || !opID || localTitleOps.get(convID) !== opID) return;
    localTitles.delete(convID);
    localTitleOps.delete(convID);
    if (convID === selected) updateConversationName();
  };
  const syncConversationMeta = conversation => {
    if (!conversation?.id) return;
    if (conversation.title) localTitles.delete(conversation.id);
    if (conversation.title_source === 'generated') {
      awaitingTitleTargets.delete(conversation.id);
    } else if (conversation.title && awaitingTitleTargets.get(conversation.id) === 'any' && !conversation.title_pending) {
      awaitingTitleTargets.delete(conversation.id);
    }
    if (conversation.id === selected) {
      selectedMeta = {
        ...selectedMeta,
        ...conversation,
        title: conversation.title || selectedMeta?.title || '',
        title_source: conversation.title_source || selectedMeta?.title_source || '',
        title_pending: conversation.title_pending === true,
      };
      updateConversationName();
      if (selectedMeta.title_source === 'generated' || (titleRefreshTarget && titleRefreshSatisfied(titleRefreshTarget))) {
        clearTitleRefresh();
      }
      if (selectedMeta.title_pending && selectedMeta.title_source !== 'generated') {
        const nextTarget = selectedMeta.title ? 'generated' : 'any';
        if (nextTarget === 'generated' || awaitingTitleTargets.get(selected) !== 'generated') {
          awaitingTitleTargets.set(selected, nextTarget);
        }
        if (!titleRefreshTimer && !titleRefreshInFlight) {
          scheduleTitleRefresh(selected, selection, awaitingTitleTargets.get(selected));
        }
      }
    }
    if (lastListState?.entries) {
      let updated = false;
      for (const entry of lastListState.entries) {
        if (entry.id !== conversation.id) continue;
        if (conversation.title && entry.title !== conversation.title) {
          entry.title = conversation.title;
          entry.title_source = conversation.title_source || entry.title_source;
          updated = true;
        }
      }
      if (updated && !list.hidden) renderList();
    }
  };
  const scheduleTitleRefresh = (id, version, target = 'generated', continuing = false, forceFollowup = false) => {
    if (!visible || !id || id !== selected || version !== selection) return;
    if (titleRefreshSatisfied(target)) return;
    if (!continuing) {
      if (target === 'generated' && titleRefreshTarget === 'any') clearTitleRefresh();
      else if (titleRefreshTarget) return;
    } else if (titleRefreshTarget !== target) {
      return;
    }
    const delays = titleRefreshDelays[target] ?? titleRefreshDelays.generated;
    const withinInitial = titleRefreshAttempts < delays.length;
    const canFollowup = forceFollowup && titleRefreshAttempts < maxTitleRefreshAttempts;
    if (titleRefreshTimer || titleRefreshInFlight || (!withinInitial && !canFollowup)) {
      if (!titleRefreshTimer && !titleRefreshInFlight && !withinInitial && !canFollowup) {
        awaitingTitleTargets.delete(id);
        clearTitleRefresh();
      }
      return;
    }
    titleRefreshTarget = target;
    const delay = withinInitial ? delays[titleRefreshAttempts] : titleRefreshFollowupMs;
    titleRefreshAttempts++;
    titleRefreshTimer = setTimeout(async () => {
      titleRefreshTimer = null;
      if (!visible || id !== selected || version !== selection || titleRefreshTarget !== target || titleRefreshSatisfied(target)) {
        if (id === selected && version === selection && titleRefreshTarget === target) clearTitleRefresh();
        return;
      }
      titleRefreshInFlight = true;
      let failed = false;
      let backendPending = false;
      try {
        const response = await client.call('select', {conversation_id: id});
        if (id !== selected || version !== selection) return;
        backendPending = response.conversation?.title_pending === true;
        syncConversationMeta(response.conversation);
      } catch {
        failed = true;
      } finally {
        if (id === selected && version === selection && titleRefreshTarget === target) {
          titleRefreshInFlight = false;
        }
      }
      if (id !== selected || version !== selection || titleRefreshTarget !== target) return;
      if (failed || titleRefreshSatisfied(target)) {
        awaitingTitleTargets.delete(id);
        clearTitleRefresh();
        return;
      }
      if (titleRefreshAttempts >= delays.length && !backendPending) {
        awaitingTitleTargets.delete(id);
        clearTitleRefresh();
        return;
      }
      scheduleTitleRefresh(id, version, target, true, backendPending);
    }, delay);
  };
  const observeTurnTitleState = (id, version, observedTurn, wasActive = false) => {
    if (!id || id !== selected || version !== selection) return;
    if (selectedMeta?.title_source === 'generated') {
      awaitingTitleTargets.delete(id);
      return;
    }
    if (observedTurn?.conversation_id === id && observedTurn?.operation_id &&
        (awaitingReply(observedTurn) || unsettled(observedTurn))) {
      trackTurnOp(observedTurn.operation_id);
    }
    if (observedTurn?.conversation_id === id && observedTurn?.delivery === 'accepted' && observedTurn?.run === 'completed' &&
        (wasActive || trackedTurnOps.has(observedTurn.operation_id) || awaitingTitleTargets.get(id) === 'generated')) {
      if (observedTurn.operation_id) trackedTurnOps.delete(observedTurn.operation_id);
      awaitingTitleTargets.set(id, 'generated');
      scheduleTitleRefresh(id, version, 'generated');
    }
  };
  const resumePendingTitleRefresh = () => {
    if (!visible || !selected) return;
    const target = awaitingTitleTargets.get(selected);
    if (!target || titleRefreshSatisfied(target)) {
      if (target) awaitingTitleTargets.delete(selected);
      return;
    }
    scheduleTitleRefresh(selected, selection, target);
  };
  const updateExecutionMode = mode => {
    if (!mode) return;
    executionMode = mode;
    const badge = query('chat-turbo-badge');
    if (badge) badge.hidden = executionMode !== 'turbo';
  };
  const cleanup = [];
  const listen = (node, name, fn) => { node.addEventListener(name, fn); cleanup.push(() => node.removeEventListener(name, fn)); };
  const statusView = replyStatusView(status);
  statusView.message(t('quickinput.chat_hint'), false, true);
  const sayKey = (key, args) => {
    lastStatus = {kind: 'key', key, args};
    return statusView.message(t(key, args), false, key === 'quickinput.chat_hint');
  };
  const sayError = (err, fallbackKey = '') => {
    lastStatus = {kind: 'error', err, fallbackKey};
    return statusView.message(localizeError(err, fallbackKey));
  };
  const sayTurn = (suffixKey = '') => {
    const suffix = suffixKey ? t(suffixKey) : '';
    if (queue.enabled) {
      if (queue.state.active?.conversation_id === selected) {
        if (stoppingOperation === queue.state.active.operation_id) return sayKey('quickinput.ui.stopping');
        lastStatus = {kind: 'turn', suffixKey};
        return statusView.turn(queue.state.active, suffix);
      }
      if (queue.awaitingReply(selected)) {
        lastStatus = {kind: 'turn', suffixKey};
        return statusView.turn(null, suffix, true);
      }
      const failed = queue.failure(selected);
      if (failed?.turn) {
        lastStatus = {kind: 'turn', suffixKey};
        return statusView.turn(newerTurn(turn, failed.turn), suffix);
      }
      if (failed && !turn) return sayError(failed.error, 'quickinput.ui.prepare_failed');
    }
    lastStatus = {kind: 'turn', suffixKey};
    statusView.turn(turn, suffix, sending && turn?.operation_id !== sendingOperation);
  };
  const updateButtons = () => {
    sendButton.disabled = !ready || sending || (!queue.enabled && (nodeBusy || unsettled(turn) || Boolean(outbox.pending(selected)))) || Boolean(draftDecision);
    const active = queue.enabled ? queue.state.active : turn;
    stopButton.hidden = active?.conversation_id !== selected || active?.delivery !== 'accepted' || !unsettled(active);
    stopButton.disabled = Boolean(stoppingOperation);
    olderButton.hidden = !windowState.hasMore;
  };

  function envelope(value) {
    if (value.clear_sequence !== undefined) editor.clearIfRevision(value.clear_sequence);
    const response = value.response ?? {};
    queue.observe(response.queue);
    if (response.queue?.active?.operation_id) trackTurnOp(response.queue.active.operation_id);
    for (const item of response.queue?.entries ?? []) {
      if (item.kind === 'send' && item.operation_id) trackTurnOp(item.operation_id);
    }
    const stale = turn && (response.turn?.conversation_id === selected || response.conversation?.id === selected) &&
      newerTurn(turn, response.turn) !== response.turn;
    if (!stale) {
      pending = value.pending ?? null;
      nodeBusy = response.busy === true;
    }
    outbox.observe(response.turn);
    if (response.turn?.delivery === 'rejected') {
      editor.restoreSubmission(response.turn.operation_id);
      clearRejectedLocalTitle(response.turn.conversation_id, response.turn.operation_id);
    }
    if (response.queue_item?.turn?.delivery === 'rejected' || response.queue_item?.state === 'failed') {
      const failedTurn = response.queue_item.turn;
      clearRejectedLocalTitle(failedTurn?.conversation_id || response.queue_item.conversation_id, failedTurn?.operation_id || response.queue_item.operation_id);
    }
    for (const failure of response.queue?.failures ?? []) {
      if (failure.kind === 'send' && (failure.state === 'failed' || failure.turn?.delivery === 'rejected')) {
        clearRejectedLocalTitle(failure.conversation_id || failure.turn?.conversation_id, failure.operation_id || failure.turn?.operation_id);
      }
    }
    if (response.execution_mode) updateExecutionMode(response.execution_mode);
    if (response.target?.node_id) ready = true;
    connection.visible(visible && expanded && ready);
    updateButtons();
    paint();
  }
  const client = conversationClient(bridge, editor, envelope);
  const queue = operationQueue(client, outbox);
  const connection = connectionView(query('chat-connection'), client);
  function applyActivitiesPage(page) {
    if (!page) return false;
    if (page.execution_mode) updateExecutionMode(page.execution_mode);
    if (typeof page.next === 'number' && page.next > activityOffset) {
      activityOffset = page.next;
    }
    return windowState.mergeActivities(page.items ?? [], turn?.id || '');
  }
  async function approveTool(approvalID, decision) {
    const id = selected, version = selection;
    const response = await client.call('approve_tool', {
      conversation_id: id,
      approval_id: approvalID,
      decision,
      ...(turn?.operation_id ? {operation_id: turn.operation_id} : {}),
    });
    if (id !== selected || version !== selection) return;
    if (response.execution_mode) updateExecutionMode(response.execution_mode);
    applyActivitiesPage(response.activities);
    paint();
    updateButtons();
    schedule();
  }
  const render = messageRenderer(query('chat-messages'), {copy, expand: expandMessage, approve: (approvalID, decision) => approveTool(approvalID, decision)});

  const atBottom = () => scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight < 48;
  const followsLatest = () => !readingOlder && atBottom();

  function paint(older = false) {
    if (!visible || !expanded) return;
    const top = scroll.scrollTop, follow = !older && followsLatest();
    const edge = scroll.getBoundingClientRect().top;
    const nodes = [...query('chat-messages').children];
    const anchor = nodes.find(node => node.getBoundingClientRect().bottom > edge);
    const offset = anchor?.getBoundingClientRect().top - edge;
    outbox.reconcile(windowState.messages, selected);
    windowState.reserve(outbox.reservedBytes);
    render(outbox.merge(windowState.messages, selected));
    const retained = anchor && [...query('chat-messages').children].find(node => node.dataset.messageId === anchor.dataset.messageId);
    if (follow) scroll.scrollTop = scroll.scrollHeight;
    else if (retained) scroll.scrollTop = top + retained.getBoundingClientRect().top - edge - offset;
    else scroll.scrollTop = top;
    updateButtons();
  }

  function setExpanded(value) {
    expanded = value;
    panel.hidden = !value;
    query('chat-expand').textContent = t(value ? 'quickinput.collapse' : 'quickinput.expand');
    query('chat-expand').setAttribute('aria-expanded', String(value));
    editor.setExpanded(value);
    connection.visible(visible && expanded && ready);
    if (!value) closeList();
    if (value) { paint(); if (selected && !historyLoaded) void safely(() => history()); }
    schedule();
  }

  function connect() {
    if (!connecting) connecting = connectOnce().finally(() => { connecting = null; });
    return connecting;
  }

  async function connectOnce() {
    loading = true;
    if (sending) sayTurn(); else sayKey('quickinput.ui.connecting');
    try {
      const hello = await client.call('hello');
      ready = true;
      canSend = hello.can_send !== false;
      const conversations = await client.call('list');
      if (queue.enabled) {
        const intent = hello.envelope.pending;
        if (intent) {
          trackTurnOp(intent.operation_id);
          try { outbox.queued((await client.call('queue_item', intent)).queue_item); }
          catch (error) { if (error.code !== 'not_found') throw error; }
        }
        await queue.refresh();
      }
      const explicitPending = hello.envelope.pending?.conversation_id || '';
      const explicitSelected = hello.envelope.selected || '';
      const cleared = hello.envelope.selection_cleared === true;
      const draftText = editor.snapshot()?.text || '';
      const firstEntry = conversations.conversations?.[0];
      if (explicitTarget) {
        if (!selected && inNewDraft) {
          void safely(() => client.call('select', {conversation_id: ''}));
        } else if (selected && expanded) {
          await history();
        }
      } else {
        const restored = explicitSelected || (cleared ? '' : (explicitPending || (!draftText ? firstEntry?.id : '')));
        if (restored && restored !== selected) {
          const matched = (conversations.conversations ?? []).find(item => item.id === restored) ?? null;
          await select(restored, matched, false);
        } else if (selected && expanded) {
          await history();
        } else if (!restored && !selected) {
          inNewDraft = true;
          updateConversationName();
          if (sending) sayTurn();
          else sayKey(canSend ? 'quickinput.ui.start_new_hint' : 'quickinput.ui.configure_model_hint');
        } else if (sending) {
          sayTurn();
        } else {
          sayKey(canSend ? 'quickinput.ui.start_new_hint' : 'quickinput.ui.configure_model_hint');
        }
      }
      resumePendingTitleRefresh();
    } catch (error) { if (!ready) connection.unavailable(); sayError(error); }
    finally { loading = false; updateButtons(); schedule(); }
  }

  function closeList() {
    listOpen = false;
    listGeneration++;
    list.hidden = true;
    query('chat-history')?.setAttribute?.('aria-expanded', 'false');
  }

  function enterNewDraft(notifyHost = true) {
    explicitTarget = true;
    selection++;
    selected = '';
    selectedMeta = null;
    pendingPreview = '';
    inNewDraft = true;
    createOperation = '';
    clearTitleRefresh();
    turn = null;
    activityOffset = 0;
    activityOp = '';
    historyLoaded = false;
    refreshHistory = false;
    readingOlder = false;
    windowState.clear();
    closeList();
    updateConversationName();
    paint();
    updateButtons();
    sayKey(canSend ? 'quickinput.ui.start_new_hint' : 'quickinput.ui.configure_model_hint');
    if (notifyHost && ready) void safely(() => client.call('select', {conversation_id: ''}));
    schedule();
  }

  async function select(id, meta = null, userAction = true) {
    if (userAction) explicitTarget = true;
    selection++;
    selected = id;
    inNewDraft = false;
    selectedMeta = meta?.id === id ? {...meta, title_pending: meta.title_pending === true} : {id, title: '', title_source: '', title_pending: false};
    clearTitleRefresh();
    if (selectedMeta.title_pending && selectedMeta.title_source !== 'generated') {
      awaitingTitleTargets.set(id, selectedMeta.title ? 'generated' : 'any');
    }
    const version = selection;
    if (sendingOperation) outbox.bind(sendingOperation, id);
    turn = null;
    activityOffset = 0;
    activityOp = '';
    historyLoaded = false;
    refreshHistory = false;
    readingOlder = false;
    windowState.clear();
    closeList();
    updateConversationName();
    paint();
    if (queue.enabled) sayTurn();
    void safely(async () => {
      const response = await client.call('select', {conversation_id: id});
      syncConversationMeta(response.conversation);
    });
    if (expanded && !queue.creating(id)) {
      if (queue.enabled) void safely(() => history()); else await history();
    }
    if (selected === id && selection === version) resumePendingTitleRefresh();
    schedule();
  }

  async function history(older = false) {
    if (!selected) return;
    const version = selection, id = selected;
    if (historyLoading !== -1) {
      if (historyLoading !== version) refreshHistory = true;
      return;
    }
    historyLoading = version;
    try {
      const response = await client.call('history', {conversation_id: id,
        ...(older ? {offset: windowState.next, cursor: windowState.cursor} : {})});
      if (version !== selection || id !== selected) return;
      syncConversationMeta(response.conversation);
      const incoming = response.turn ?? null;
      const latest = newerTurn(turn, incoming);
      const stale = latest !== incoming;
      turn = latest;
      // A newer completion may have arrived while this history read was pending.
      // Preserve its visible page and fetch fresh content once this read releases.
      if (stale && !older) {
        refreshHistory = followsLatest();
        sayTurn(); paint();
        return;
      }
      historyLoaded = response.conversation?.state !== 'creating';
      refreshHistory = false;
      readingOlder = older && !response.page?.reset;
      windowState.apply(response.page ?? {messages: []}, older);
      if (response.page?.reset && !sending) sayKey('quickinput.ui.history_reset');
      else sayTurn();
      paint(readingOlder);
      updateButtons();
      observeTurnTitleState(id, version, turn);
      if (!older && !selectedMeta?.title && response.page?.has_more && awaitingTitleTargets.get(id) !== 'generated') {
        awaitingTitleTargets.set(id, 'any');
        scheduleTitleRefresh(id, version, 'any');
      }
    } finally {
      if (historyLoading === version) historyLoading = -1;
      if (refreshHistory) schedule();
    }
  }

  async function create(expectedSelection) {
    if (creatingRequest) return creatingRequest;
    creatingRequest = createOnce(expectedSelection).finally(() => { creatingRequest = null; });
    return creatingRequest;
  }

  async function createOnce(expectedSelection) {
    createOperation ||= crypto.randomUUID();
    const response = await client.call(queue.enabled ? 'prepare' : 'create', {operation_id: createOperation});
    if (!queue.enabled && response.conversation?.state !== 'ready') {
      throw Object.assign(new Error(t('quickinput.ui.creating_check')), {messageKey: 'quickinput.ui.creating_check'});
    }
    createOperation = '';
    if (typeof expectedSelection === 'number' && selection !== expectedSelection) throw editorConflict();
    await select(response.conversation.id, response.conversation);
    return response.conversation.id;
  }

  const editorConflict = () => Object.assign(new Error('Conversation changed'), {code:'conflict'});
  async function submit(externalID, expectedConversation) {
    const external = typeof externalID === 'string';
    const expectedSelection = selection;
    if (external && creatingRequest) throw Object.assign(new Error('Creating conversation'), {code:'busy'});
    if (external && expectedConversation !== selected) throw editorConflict();
    if (!external && editor.commandSubmit?.()) return;
    const snapshot = editor.snapshot();
    if (!snapshot || !snapshot.text.trim() || sending || (!queue.enabled && (nodeBusy || unsettled(turn) || outbox.pending(selected))) || draftDecision) return;
    const operation = external ? externalID : crypto.randomUUID();
    if (!editor.stageSubmission(operation, snapshot)) return;
    sendingOperation = operation;
    sending = true;
    let dispatched = false;
    if (!outbox.begin(operation, selected, snapshot.text)) {
      editor.restoreSubmission(operation);
      sendingOperation = ''; sending = false;
      sayKey('quickinput.ui.pending_queue_full');
      updateButtons(); return;
    }
    const draftPreview = (!selected || !selectedMeta?.title) ? fallbackTitlePreview(snapshot.text) : '';
    let targetConvID = selected;
    if (draftPreview && !selected) {
      pendingPreview = draftPreview;
      updateConversationName();
    }
    readingOlder = false;
    updateButtons();
    setExpanded(true);
    paint();
    scroll.scrollTop = scroll.scrollHeight;
    sayTurn();
    try {
      if (!ready) await connect();
      if (external) {
        if (selection !== expectedSelection || selected !== expectedConversation) throw editorConflict();
        if (creatingRequest) throw Object.assign(new Error('Creating conversation'), {code:'busy'});
        if (!selected) {
          const created = await create(expectedSelection);
          if (selected !== created || selection !== expectedSelection + 1) throw editorConflict();
        }
      } else {
        if (creatingRequest) await creatingRequest;
        if (!selected) await create();
      }
      const id = selected, version = selection;
      targetConvID = id;
      if (draftPreview && !selectedMeta?.title && !localTitles.has(id)) {
        localTitles.set(id, draftPreview);
        localTitleOps.set(id, operation);
      }
      pendingPreview = '';
      updateConversationName();
      outbox.bind(operation, id);
      pending = {operation_id: operation, conversation_id: id};
      dispatched = true;
      outbox.dispatched(operation);
      trackTurnOp(operation);
      const response = await client.call(queue.enabled ? 'enqueue' : 'submit', {conversation_id: id, operation_id: operation,
        text: snapshot.text, draft_revision: snapshot.revision});
      outbox.observe(response.turn);
      if (selected === id && selection === version) {
        turn = newerTurn(turn, response.turn);
        sayTurn();
        paint();
        if (!queue.enabled) await history();
        observeTurnTitleState(id, version, turn, true);
      }
      return response.turn?.delivery==='accepted'?'accepted':'queued';
    } catch (error) {
      pendingPreview = '';
      outbox.observe(error.response?.turn);
      const rejected=outbox.fail(operation, dispatched, error)==='rejected';
      if (rejected) {
        editor.restoreSubmission(operation);
        clearRejectedLocalTitle(targetConvID, operation);
      }
      updateConversationName();
      if (error.response?.turn?.conversation_id === selected) turn = newerTurn(turn, error.response.turn);
      sayError(error);
      paint();
      if (external) {
        if (!dispatched && (error.code === 'busy' || error.code === 'conflict')) throw error;
        throw Object.assign(error, {code:rejected ? 'operation_failed' : 'result_unknown'});
      }
    } finally { sendingOperation = ''; sending = false; updateButtons(); schedule(); }
  }

  function schedule() {
    clearTimeout(timer);
    timer = null;
    if (visible && selected && (queue.waiting || expanded && (refreshHistory || nodeBusy) || unsettled(turn) || outbox.pending(selected) || pending?.conversation_id === selected || windowState.pendingTools())) {
      timer = setTimeout(poll, 500);
    }
  }

  async function poll() {
    if (polling || !visible) return;
    polling = true;
    const id = selected, version = selection;
    const previous = turn;
    try {
      if (queue.enabled) {
        const creating = queue.creating(id);
        const before = queue.state.active?.operation_id;
        await queue.refresh();
        if (id !== selected || version !== selection) return;
        const queueChanged = queue.consumeHistoryChange(id);
        if (queueChanged) historyLoaded = false;
        if (creating && !queue.creating(id) || !historyLoaded && !queue.creating(id) || before && before !== queue.state.active?.operation_id) {
          historyLoaded = false;
          if (expanded && followsLatest()) void safely(() => history());
        }
        for (const entry of outbox.entries.values()) {
          if (entry.conversation === id && entry.delivery === 'accepted' && entry.run === 'completed' && trackedTurnOps.has(entry.operation)) {
            observeTurnTitleState(id, version, {conversation_id: id, operation_id: entry.operation, delivery: entry.delivery, run: entry.run}, true);
          }
        }
        if (!queue.state.active || queue.state.active.conversation_id !== id) {
          const hadWaiting = awaitingReply(turn) || unsettled(turn) || queueChanged;
          if (!queue.waiting && hadWaiting) {
            const finished = turn;
            if (expanded && followsLatest()) void safely(() => history());
            else {
              historyLoaded = false;
              turn = null;
            }
            observeTurnTitleState(id, version, finished, unsettled(finished));
          }
          if (!queue.waiting) pending = null;
          sayTurn(); paint(); return;
        }
        turn = queue.state.active;
      }
      const identity = outbox.pending(id) ?? (pending?.conversation_id === id ? pending : null);
      const curOp = queue.enabled ? queue.state.active.operation_id : (identity ? identity.operation_id : '');
      if (curOp !== activityOp) {
        activityOp = curOp;
        activityOffset = 0;
      }
      const response = await client.call('reconcile', {conversation_id: id,
        ...(curOp ? {operation_id: curOp} : {}),
        ...(activityOffset > 0 ? {offset: activityOffset} : {})});
      if (id !== selected || version !== selection) return;
      syncConversationMeta(response.conversation);
      turn = newerTurn(turn, response.turn);
      const activitiesChanged = applyActivitiesPage(response.activities);
      const hasAwaiting = (response.activities?.items ?? []).some(item => item.state === 'awaiting_approval' && item.approval?.status === 'pending');
      sayTurn(!expanded && hasAwaiting ? 'quickinput.approval.pending_hint' : '');
      const follow = expanded && followsLatest();
      if (response.live) { windowState.live(response.live); }
      if ((response.live || activitiesChanged) && follow) { paint(); }
      if (refreshHistory || turn && (turn.assistant_message_id !== previous?.assistant_message_id || !unsettled(turn) && unsettled(previous) ||
          unsettled(turn) && windowState.pendingTools())) {
        if (!expanded) { historyLoaded = false; refreshHistory = true; }
        else if (follow) await history();
        else sayTurn('quickinput.ui.jump_latest_hint');
      }
      if (turn && !unsettled(turn)) {
        pending = null;
        observeTurnTitleState(id, version, turn, unsettled(previous));
      }
    } catch (error) { sayError(error); }
    finally { polling = false; updateButtons(); schedule(); }
  }

  function renderList() {
    renderConversationList(list, lastListState, {
      selected,
      localTitles,
      activeDelivery: queue.state?.active?.delivery || '',
      onSelect: entry => requestSwitch(() => select(entry.id, entry)),
      onClose: closeList,
      onMore: () => safely(() => showList(true)),
    });
  }

  async function showList(more = false) {
    if (!more) listOpen = true;
    const gen = ++listGeneration;
    setExpanded(true);
    if (!more) listOffset = 0;
    const response = await client.call('list', {offset: listOffset});
    if (gen !== listGeneration || !listOpen || !visible) return;
    const entries = response.conversations ?? [];
    listOffset += entries.length;
    lastListState = {entries, activeConversation: response.active_conversation, hasMore: entries.length === 50};
    renderList();
    list.hidden = false;
    query('chat-history')?.setAttribute?.('aria-expanded', 'true');
  }

  async function expandMessage(messageID, restart = false) {
    const id = selected, version = selection;
    const budget = windowState.makeRoom(messageID, 1024 * 1024);
    const encoder = new TextEncoder();
    const start = restart ? 0 : windowState.fragmentNext(messageID);
    let text = '', offset = start, more = true, bytes = 0;
    sayKey('quickinput.ui.reading_full');
    try {
      while (more && version === selection) {
        const response = await client.call('message', {conversation_id: id, message_id: messageID, offset});
        if (version !== selection) return;
        const fragment = response.fragment;
        const size = encoder.encode(fragment.text).length;
        if (bytes + size > budget) break;
        text += fragment.text;
        bytes += size;
        more = fragment.has_more;
        if (more && fragment.next_offset <= offset) {
          throw Object.assign(new Error(t('quickinput.ui.fragment_stalled')), {messageKey: 'quickinput.ui.fragment_stalled'});
        }
        offset = fragment.next_offset;
      }
      windowState.replace(messageID, text, more, start, more ? offset : 0);
      paint();
      if (more) sayKey('quickinput.ui.fragment_window_cap');
      else sayTurn();
    } catch (error) { sayError(error); }
  }

  function copy(text) {
    const payload = {text};
    if (new TextEncoder().encode(text).length > 64 * 1024 || new TextEncoder().encode(JSON.stringify(payload)).length > 120 * 1024) {
      sayKey('quickinput.ui.copy_limit');
      return;
    }
    editor.post('copy', payload);
  }

  async function safely(action) { try { await action(); } catch (error) { sayError(error); } }
  function requestSwitch(action) {
    if (sending) { sayKey('quickinput.ui.sending_wait_switch'); return; }
    const snapshot = editor.snapshot();
    if (!snapshot) { sayKey('quickinput.ui.ime_wait_switch'); return; }
    if (!snapshot.text) { void safely(action); return; }
    draftDecision = {action, revision: snapshot.revision};
    query('chat-draft-decision').hidden = false;
    query('chat-draft-cancel').focus();
    updateButtons();
  }
  function dismissDecision() {
    draftDecision = null;
    query('chat-draft-decision').hidden = true;
    updateButtons();
  }
  listen(query('chat-draft-cancel'), 'click', dismissDecision);
  listen(query('chat-draft-discard'), 'click', () => {
    const decision = draftDecision, snapshot = editor.snapshot();
    dismissDecision();
    if (!decision) return;
    if (!snapshot || snapshot.revision !== decision.revision || !editor.clearIfRevision(decision.revision)) {
      sayKey('quickinput.ui.draft_changed_reselect'); return;
    }
    void safely(decision.action);
  });
  listen(sendButton, 'click', submit);
  listen(query('chat-expand'), 'click', () => setExpanded(!expanded));
  listen(query('chat-history'), 'click', () => {
    if (listOpen || (expanded && !list.hidden)) {
      closeList();
      return;
    }
    listOpen = true;
    void safely(() => ready ? showList() : connect().then(() => listOpen && showList()));
  });
  listen(query('chat-new'), 'click', () => {
    if (!selected) {
      explicitTarget = true;
      if (!inNewDraft) {
        setExpanded(true);
        enterNewDraft(true);
      } else {
        setExpanded(true);
        closeList();
      }
      return;
    }
    requestSwitch(async () => {
      setExpanded(true);
      if (!ready) await connect();
      enterNewDraft(true);
    });
  });
  listen(query('chat-refresh'), 'click', () => { connection.refresh(); return safely(() => ready && selected ? history().then(schedule) : connect()); });
  listen(query('chat-latest'), 'click', () => safely(async () => { await history(); scroll.scrollTop = scroll.scrollHeight; schedule(); }));
  listen(olderButton, 'click', () => safely(() => history(true)));
  listen(stopButton, 'click', () => safely(async () => {
    const active = queue.enabled ? queue.state.active : turn;
    if (stoppingOperation || active?.conversation_id !== selected || active?.delivery !== 'accepted' || !unsettled(active)) return;
    const id = selected, version = selection;
    stoppingOperation = active.operation_id;
    sayKey('quickinput.ui.stopping'); updateButtons();
    try {
      const response = await client.call('cancel', {conversation_id: id, operation_id: active.operation_id});
      if (id === selected && version === selection) turn = newerTurn(turn, response.turn);
    } finally {
      stoppingOperation = ''; sayTurn(); updateButtons(); schedule();
    }
  }));
  function relocalize() {
    query('chat-expand').textContent = t(expanded ? 'quickinput.collapse' : 'quickinput.expand');
    updateConversationName();
    const turboBadge = query('chat-turbo-badge');
    if (turboBadge) {
      turboBadge.textContent = t('quickinput.turbo_badge');
      turboBadge.title = t('quickinput.turbo_badge_hint');
    }
    connection.relocalize();
    render.relocalize();
    if (!list.hidden && lastListState) renderList();
    if (lastStatus?.kind === 'key') sayKey(lastStatus.key, lastStatus.args);
    else if (lastStatus?.kind === 'error') sayError(lastStatus.err, lastStatus.fallbackKey);
    else sayTurn(lastStatus?.suffixKey || '');
  }
  const unsubscribeLocale = onLocaleChange(relocalize);
  editor.onSubmit(submit);
  const unsubscribe = bridge.subscribe(message => {
    if (message.kind === 'focus' || message.kind === 'visibility' && message.visible) {
      visible = true;
      statusView.visible(true);
      render.visible?.(true);
      connection.visible(expanded && ready);
      if (!ready) void connect(); else { paint(); schedule(); resumePendingTitleRefresh(); }
    } else if (message.kind === 'visibility' && !message.visible) {
      visible = false;
      statusView.visible(false);
      render.visible?.(false);
      connection.visible(false);
      clearTimeout(timer);
      timer = null;
      clearTitleRefresh();
    }
  });
  updateButtons();
  function dispose() { clearTimeout(timer); clearTitleRefresh(); unsubscribeLocale(); connection.dispose(); statusView.dispose(); render.dispose(); unsubscribe(); client.dispose(); cleanup.forEach(remove => remove()); }
  listen(window, 'pagehide', dispose);
  return {relocalize, dispose,
    liveTarget:()=>({conversation_id:selected,selection,ready:ready&&!sending&&!creatingRequest&&!draftDecision&&!outbox.pending(selected)}),
    submitLive:async (id, conversation)=>{const state=await submit(id,conversation);if(!state)throw Object.assign(new Error('busy'),{code:'busy'});return state;},
  };
}
