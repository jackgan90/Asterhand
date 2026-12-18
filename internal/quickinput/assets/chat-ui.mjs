import {chatNavigation} from './chat-navigation.mjs';
import {chatUnread} from './chat-unread.mjs';
import {conversationDrafts} from './chat-drafts.mjs';
import {chatImages} from './chat-images.mjs';
import {backgroundResults} from './chat-results.mjs';
import {conversationClient} from './chat-client.mjs';
import {conversationAccess, participants, targetKey} from './chat-participants.mjs';
import {chatAttention} from './chat-attention.mjs';
import {chatRoleSync} from './chat-role-sync.mjs';
import {ChatWindow, awaitingReply, unsettled, newerTurn} from './chat-model.mjs';
import {messageRenderer} from './chat-renderer.mjs';
import {ChatOutbox} from './chat-outbox.mjs';
import {replyStatusView} from './chat-status.mjs';
import {operationQueue} from './chat-queue.mjs';
import {connectionView} from './chat-connection.mjs';
import {conversationHeaderState, fallbackTitlePreview} from './chat-history-view.mjs';
import {createHistoryList} from './chat-history-list.mjs';
import {createTitleRefresh} from './chat-title-refresh.mjs';
import {localizeError, onLocaleChange, t} from './i18n.mjs';

export function chatPanel(bridge, editor) {
  const query = id => document.getElementById(id);
  const panel = query('chat-panel'), scroll = query('chat-scroll'), status = query('chat-status');
  if (!panel) return {relocalize() {}, dispose() {}};
  const windowState = new ChatWindow();
  const outbox = new ChatOutbox();
  let sendingOperation = '';
  let connecting = null, destination = 0;
  const list = query('chat-conversations');
  const sendButton = query('chat-send'), stopButton = query('chat-stop'), olderButton = query('chat-older');
  let selected = '', turn = null, pending = null, expanded = false, visible = false, ready = false;
  let sending = false, polling = false, timer = null, selection = 0, nodeBusy = false;
  let stoppingOperation = '';
  let createOperation = '';
  let creatingRequest = null;
  let started = false, quick = false, restoring = false, jumpLatest = false;
  let historyLoaded = false, historyLoading = -1, readingOlder = false, refreshHistory = false;
  let executionMode = '';
  let activityOffset = 0, activityOp = '';
  let lastStatus = {kind: 'key', key: 'quickinput.chat_hint'};
  let pendingPreview = '', inNewDraft = false, canSend = true;
  let explicitTarget = false, focusApproval = '', changedDuringRead = -1;
  let lateMedia, startupRetry, mediaOperation = '';

  function updateConversationName() {
    const headerName = query('chat-conversation-name');
    if (!headerName) return;
    headerName.removeAttribute?.('data-i18n');
    const state = conversationHeaderState({
      selected,
      meta: titles.meta,
      localTitle: selected ? titles.localTitles.get(selected) || '' : '',
      pendingPreview,
      inNewDraft,
      ready,
    });
    headerName.textContent = state.text;
    if (state.tooltip) headerName.setAttribute?.('title', state.tooltip);
    else headerName.removeAttribute?.('title');
  }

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
    return statusView.message(t(key, args), false, key === 'quickinput.chat_hint' || key === 'quickinput.ui.start_new_hint');
  };
  const sayError = (err, fallbackKey = '') => {
    if (err?.code === 'switched') return;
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
  const canSubmit = (asText = false) => ready && !access.locked() && !sending && !images?.busy && (asText || !navigation.picking) &&
    (queue.enabled || (!nodeBusy && !unsettled(turn) && !outbox.pending(selected)));
  const otherSender = active => client.remote && active?.author_node_id && active.author_node_id !== client.local;
  const updateButtons = () => {
    sendButton.disabled = !canSubmit();
    if (query('chat-role-as-text')) query('chat-role-as-text').disabled = !canSubmit(true);
    if (query('input')) query('input').readOnly = access.locked();
    if (query('image-add')) query('image-add').disabled = access.locked();
    if (query('image-generate')) query('image-generate').disabled = access.locked() || Boolean(images?.busy || images?.items.length >= 4);
    const active = queue.enabled ? queue.state.active : turn;
    images?.syncLocked?.(); stopButton.hidden = active?.conversation_id !== selected || active?.delivery !== 'accepted' || !unsettled(active);
    stopButton.disabled = Boolean(stoppingOperation || otherSender(active));
    olderButton.hidden = !windowState.hasMore;
  };

  function receipt(value) {
    drafts.receipt(value.clear_image_ids);
    if (value.clear_sequence !== undefined) editor.clearIfRevision(value.clear_sequence);
    images?.submitted(value.clear_image_ids);
  }

  function envelope(value) {
    const response = value.response ?? {};
    queue.observe(response.queue);
    if (response.queue_item?.images?.length) outbox.queued(response.queue_item);
    const observed = response.turn ?? response.queue?.active;
    if (observed?.conversation_id === selected && (awaitingReply(observed) || unsettled(observed))) {
      mediaOperation = observed.operation_id;
    }
    if (response.queue?.active?.operation_id) titles.trackTurnOp(response.queue.active.operation_id);
    for (const item of response.queue?.entries ?? []) {
      if (item.kind === 'send' && item.operation_id) titles.trackTurnOp(item.operation_id);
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
      titles.clearRejectedLocalTitle(response.turn.conversation_id, response.turn.operation_id);
    }
    if (response.queue_item?.turn?.delivery === 'rejected' || response.queue_item?.state === 'failed') {
      const failedTurn = response.queue_item.turn;
      titles.clearRejectedLocalTitle(failedTurn?.conversation_id || response.queue_item.conversation_id, failedTurn?.operation_id || response.queue_item.operation_id);
    }
    for (const failure of response.queue?.failures ?? []) {
      if (failure.kind === 'send' && (failure.state === 'failed' || failure.turn?.delivery === 'rejected')) {
        titles.clearRejectedLocalTitle(failure.conversation_id || failure.turn?.conversation_id, failure.operation_id || failure.turn?.operation_id);
      }
    }
    if (response.execution_mode) updateExecutionMode(response.execution_mode);
    connection.visible(visible && expanded && ready);
    updateButtons();
    paint();
  }
  const client = conversationClient(bridge, editor, envelope, receipt);
  const draftsByNode = new Map();
  const people = participants(client);
  const access = conversationAccess(people, client, query, () => { if (client.node) void client.call('nodes').then(fillNodes).catch(() => {}); }, res => { if (res.can_send !== undefined) canSend = res.can_send !== false; fillNodes(res); });
  const roleSync = chatRoleSync(query('chat-role-sync'), client);
  function fillNodes(data) {
    const isFullLocalDir = Boolean(data && (data.localDirectory || (!client.remote && Array.isArray(data.nodes))));
    const isLocalResp = Boolean(data && (data.localDirectory || (!Array.isArray(data) && !client.remote)));
    people.populate(Array.isArray(data) ? data : data?.nodes, isFullLocalDir ? (data.history_targets ?? []) : undefined);
    navigation.reconcileLocalTarget(isLocalResp ? (data.last_local_role_id || '') : '', isFullLocalDir);
    roleSync.update(isLocalResp ? (data.role_sync_alerts ?? []) : undefined);
    historyList.directoryChanged();
    access.syncDirectory?.(data, isFullLocalDir); access.show(); updateButtons(); navigation.update(); unread.visible();
    if (!selected) { if (access.archived) sayKey('quickinput.people.role_archived'); else if (lastStatus?.key === 'quickinput.people.role_archived') sayKey('quickinput.chat_hint'); }
  }
  const queue = operationQueue(client, outbox);
  const isBusy = () => Boolean(sending || nodeBusy || unsettled(turn) || outbox.pending(selected) || queue.waiting);
  const results = backgroundResults(client, () => paint(readingOlder), isBusy, changed, (id, version, seq) => unread.results(id,version,seq));
  cleanup.push(results.clear);
  const connection = connectionView(query('chat-connection'), client, isBusy);

  const titles = createTitleRefresh({
    getSelection: () => ({selected, selection}),
    isVisible: () => visible,
    readConversation: id => client.call('select', {conversation_id: id}),
    updateConversationName,
    updateList: conversation => historyList.updateTitle(conversation),
  });
  const images = chatImages(client, {conversation:()=>selected,sending:()=>sending,locked:access.locked,show:()=>setExpanded(true),
    report:error=>sayError(error),changed:updateButtons,connect:()=>ready ? Promise.resolve() : connect()});
  const drafts = conversationDrafts({editor,images});
  const historyList = createHistoryList({
    list, button: query('chat-history'), client, people, listen, setExpanded, safely,
    isVisible: () => visible,
    getView: () => ({selected, localTitles: titles.localTitles, activeDelivery: queue.state?.active?.delivery || ''}),
    drafts, onSelect: entry => openAddress(entry.address, entry.id ? entry : null, '', {quick:entry.quick, expand:true, latest:entry.unread}),
    onReveal:confirmVisible, preserveReading,
  });
  const navigation = chatNavigation({query, listen, editor, client, people, historyList, openAddress, setExpanded, connect, updateButtons, isArchived: () => access.archived,
    preserveReading, submit, view:() => ({expanded,ready,started,quick,id:selected,hasPendingOrImages:Boolean(sending||creatingRequest||pending||outbox.pending('')||images?.items?.length||images?.busy)})});
  const unread = chatUnread({client, people, button:query('chat-unread'), listen, historyList, changed, openAddress,
    current:() => ({id:selected,selection,visible,reading:visible && expanded && !historyList.covering && followsLatest()})});
  cleanup.push(unread.pause);
  const attention = chatAttention({client, bridge, jump, changed, onItems:historyList.approvals, approve:approveTool, nodeName:people.nodeName, assistant:people.assistant,
    expand:() => setExpanded(true), refreshInbox: all => {historyList.refresh(people.current());unread.visible();if(all&&client.node&&!client.remote)void client.call('nodes').then(fillNodes).catch(()=>{});}});
  cleanup.push(attention.dispose);

  function changed(id) {
    if (!id || selected !== id) return;
    historyLoaded = false;
    if (!visible || !expanded || !ready) return;
    if (historyLoading === selection) {
      changedDuringRead = selection;
      return;
    }
    // Refresh permissions even when the operator is reading older pages.
    // A newly active turn also needs to start reconciliation immediately.
    void safely(() => history(false, !followsLatest() && !focusApproval)).finally(schedule);
  }
  function jump({conversation_id:id, approval_id, source_node_id, target}) {
    if (!id || !client.local) return false;
    const address = {node_id:target?.node_id || client.local, role_id:target?.role_id || 'default'};
    // Remote cards live in the dedicated approvals panel, not in messages.
    if (address.node_id !== client.local) approval_id = '';
    setExpanded(true);
    if (selected === id && people.same(address)) {
      focusApproval = approval_id;
      historyList.close();
      readingOlder = false;
      scroll.scrollTop = scroll.scrollHeight;
      paint(); changed(id);
      return true;
    }
    return openAddress(address, {id, shared:Boolean(source_node_id), source_node_id}, approval_id);
  }

  function applyActivitiesPage(page) {
    if (!page) return false;
    if (page.execution_mode) updateExecutionMode(page.execution_mode);
    if (typeof page.next === 'number' && page.next > activityOffset) {
      activityOffset = page.next;
    }
    return windowState.mergeActivities(page.items ?? [], turn?.id || '');
  }
  async function approveTool(approvalID, decision, operationID) {
    const id = selected, version = selection;
    const opID = operationID || queue.state?.active?.operation_id || turn?.operation_id || '';
    if (client.remote && (!opID || !['deny','allow_once'].includes(decision))) return;
    const response = await client.call('approve_tool', {
      conversation_id: id, approval_id: approvalID, decision, ...(opID ? {operation_id:opID} : {}),
    }).catch(err => { if (version === selection) sayError(err); throw err; })
      .finally(() => { if (version === selection) attention.refresh(); });
    if (id !== selected || version !== selection) return;
    if (response.execution_mode) updateExecutionMode(response.execution_mode);
    applyActivitiesPage(response.activities);
    paint();
    updateButtons();
    schedule();
  }
  const render = messageRenderer(query('chat-messages'), {author:access.author,imageView:images?.imageView,copy, expand: expandMessage, approve: (approvalID, decision) => approveTool(approvalID, decision)});

  const atBottom = () => scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight < 48;
  const followsLatest = () => !readingOlder && atBottom();

  function confirmVisible() {
    if (ready && selected && historyLoaded) results.confirm(selected,selection,unread.readySequence());
  }
  listen(scroll,'scroll',confirmVisible);
  function preserveReading(update, older = false) {
    const top = scroll.scrollTop, follow = !older && followsLatest();
    if (follow) {update(); scroll.scrollTop = scroll.scrollHeight; return;}
    const edge = scroll.getBoundingClientRect().top;
    const nodes = [...query('chat-messages').children];
    const anchor = nodes.find(node => node.getBoundingClientRect().bottom > edge);
    const offset = anchor?.getBoundingClientRect().top - edge;
    update();
    const retained = anchor && [...query('chat-messages').children].find(node => node.dataset.messageId === anchor.dataset.messageId);
    if (retained) scroll.scrollTop += retained.getBoundingClientRect().top - scroll.getBoundingClientRect().top - offset;
    else scroll.scrollTop = top;
  }
  function paint(older = false) {
    if (!visible) return;
    if (client.local) attention.show(expanded ? selected : '', client.generation);
    if (!expanded) return;
    results.show(ready ? selected : '', selection);
    preserveReading(() => {
      outbox.reconcile(windowState.messages, selected);
      windowState.reserve(outbox.reservedBytes);
      render(results.merge(outbox.merge(windowState.messages, selected), readingOlder));
    }, older);
    if (focusApproval) {
      const cards = query('chat-messages').querySelectorAll?.('[data-approval-id]') ?? [];
      const card = Array.from(cards).find(el => el.dataset.approvalId === focusApproval);
      if (card) {
        focusApproval = '';
        card.scrollIntoView({block:'center'});
        card.focus({preventScroll:true});
      }
    }
    updateButtons();
  }

  function setExpanded(value) {
    expanded = value;
    if (!value) results.pause();
    if (visible && client.local) attention.show(value ? selected : '', client.generation);
    panel.hidden = !value;
    navigation.update();
    query('chat-expand').setAttribute('aria-expanded', String(value));
    editor.setExpanded(value);
    connection.visible(visible && expanded && ready);
    historyList.workspace(value);
    if (value) { paint(); if (ready && selected && !historyLoaded) void safely(() => history()); }
    schedule();
  }

  function connect() {
    const version = destination;
    if (!connecting) connecting = connectOnce(version).finally(() => {
      if (destination === version) connecting = null;
    });
    return connecting;
  }

  async function connectOnce(version) {
    if (sending) sayTurn(); else sayKey('quickinput.ui.connecting');
    try {
      let hello = await client.call('hello');
      if (destination !== version) return;
      if (hello.restoreTarget) {
        fillNodes({...hello, localDirectory: true});
        if (expanded && visible && client.local) attention.show(selected, client.generation);
        hello = await client.call('hello');
        if (destination !== version) return;
      }
      fillNodes(hello);
      if (!started) {
        const id = hello.envelope.selection_cleared ? '' : hello.envelope.selected || hello.envelope.pending?.conversation_id || '';
        quick = !expanded && !id;
        drafts.start({address:people.current(),id,quick});
      }
      canSend = hello.can_send !== false;
      images?.restore(hello.draft_images,hello.draft_quality,hello.generation_enabled,hello.capabilities);
      images?.submitted(hello.envelope.clear_image_ids);
      const conversations = await client.call('list');
      if (destination !== version) return;
      if (queue.enabled) {
        for (const receipt of hello.envelope.pending_images ?? []) outbox.holdImages(receipt);
        const intent = hello.envelope.pending;
        if (intent) {
          titles.trackTurnOp(intent.operation_id);
          try {
            const receipt = await client.call('queue_item', {conversation_id:intent.conversation_id, operation_id:intent.operation_id});
            if (destination !== version) return;
            if (receipt.queue_item) outbox.queued(receipt.queue_item);
          }
          catch (error) { if (error.code !== 'not_found') throw error; }
        }
        await queue.refresh();
        if (destination !== version) return;
      }
      const explicitPending = hello.envelope.pending?.conversation_id || '';
      const explicitSelected = hello.envelope.selected || '';
      const cleared = hello.envelope.selection_cleared === true;
      if (explicitTarget) {
        if (!selected && inNewDraft) {
          void safely(() => client.call('select', {conversation_id: ''}));
          sayKey(access.archived ? 'quickinput.people.role_archived' : canSend ? 'quickinput.ui.start_new_hint' : 'quickinput.ui.configure_model_hint');
        } else if (selected) {
          const response = await client.call('select', {conversation_id:selected});
          if (destination !== version) return;
          syncMeta(response.conversation);
        }
      } else {
        // Recent activity may be a remote user's request. Only an explicit
        // host selection or our pending operation can resume a conversation.
        const restored = cleared ? '' : (explicitSelected || explicitPending);
        if (restored && restored !== selected) {
          const matched = (conversations.conversations ?? []).find(item => item.id === restored) ?? null;
          await select(restored, matched, false);
        } else if (!restored && !selected) {
          inNewDraft = true;
          updateConversationName();
          if (sending) sayTurn();
          else sayKey(access.archived ? 'quickinput.people.role_archived' : canSend ? 'quickinput.ui.start_new_hint' : 'quickinput.ui.configure_model_hint');
        } else if (sending || selected) {
          sayTurn();
        } else {
          sayKey(access.archived ? 'quickinput.people.role_archived' : canSend ? 'quickinput.ui.start_new_hint' : 'quickinput.ui.configure_model_hint');
        }
      }
      if (destination !== version) return;
      ready = started = true;
      navigation.ready();
      if (destination !== version) return;
      connection.visible(visible && expanded);
      if (selected && lastStatus.key === 'quickinput.ui.connecting') sayTurn();
      updateConversationName();
      paint();
      // History can wait for a cold runtime. It does not decide whether
      // we have a destination, may send or should poll connection status.
      if (visible && expanded && selected && !queue.creating(selected)) void safely(() => history());
      titles.resumePendingTitleRefresh();
    } catch (error) {
      if (destination !== version) return;
      if (error.code === 'switched') {
        // A hide/show can race the rejection of a suspended retry. The
        // focus handler may still be sharing this very connect promise.
        if (visible && !ready) return connectOnce(version);
        return;
      }
      if (!ready) connection.unavailable();
      if (visible && client.local) {
        attention.show(expanded ? selected : '', client.generation);
        if (!started && client.node) {
          drafts.start({address:people.current(),id:selected,quick});
          started = true;
          navigation.ready();
        }
      }
      sayError(error);
    } finally {
      if (destination === version) { updateButtons(); schedule(); }
    }
  }

  function leaveTopic() {
    client.leaveTopic();
    clearTimeout(startupRetry);
    clearTimeout(lateMedia);
    selection++;
  }

  function enterNewDraft(notifyHost = true) {
    explicitTarget = true;
    leaveTopic();
    stoppingOperation = '';
    selected = '';
    focusApproval = '';
    access.reset(null);
    navigation.update();
    pendingPreview = '';
    inNewDraft = true;
    createOperation = '';
    titles.select('');
    turn = null;
    mediaOperation = '';
    activityOffset = 0;
    activityOp = '';
    historyLoaded = false;
    refreshHistory = false;
    readingOlder = false;
    windowState.clear();
    historyList.close();
    updateConversationName();
    paint();
    updateButtons();
    sayKey(access.archived ? 'quickinput.people.role_archived' : canSend ? 'quickinput.ui.start_new_hint' : 'quickinput.ui.configure_model_hint');
    if (notifyHost && ready) void safely(() => client.call('select', {conversation_id: ''}));
    schedule();
  }

  function syncMeta(meta) {
    if (!meta || meta.id !== selected) return;
    access.sync(meta);
    navigation.remember(people.current(), titles.meta?.title ? {...meta,title:titles.meta.title} : meta);
    titles.syncConversationMeta(meta);
    updateButtons();
  }

  async function select(id, meta = null, userAction = true, approvalID = '', defer = false) {
    if (userAction) explicitTarget = true;
    leaveTopic();
    stoppingOperation = '';
    selected = id;
    quick = false;
    restoring = !sendingOperation;
    navigation.remember(people.current(), meta || {id});
    focusApproval = approvalID;
    access.reset(meta || {id}, !meta || Boolean(approvalID) || Boolean(jumpLatest) || !userAction);
    inNewDraft = false;
    navigation.update();
    titles.select(id, meta);
    const version = selection;
    if (sendingOperation) outbox.bind(sendingOperation, id);
    turn = null;
    mediaOperation = '';
    activityOffset = 0;
    activityOp = '';
    historyLoaded = false;
    refreshHistory = false;
    readingOlder = false;
    windowState.clear();
    historyList.close();
    updateConversationName();
    paint();
    if (defer) return;
    if (queue.enabled) sayTurn();
    void safely(async () => {
      const response = await client.call('select', {conversation_id: id});
      if (selected === id && version === selection) syncMeta(response.conversation);
    });
    if (ready && expanded && !queue.creating(id)) {
      if (queue.enabled) void safely(() => history()); else await history();
    }
    if (selected === id && selection === version) titles.resumePendingTitleRefresh();
    schedule();
  }

  // A newly finished reply can acquire its media after the first history read.
  // An already settled conversation needs no retry when the user opens it.
  function checkLateImages(completed, version) {
    const belongs = m => m.role === 'assistant' &&
      (m.turn_id === completed.id || m.id === completed.assistant_message_id) &&
      m.blocks.some(b => b.type === 'image');
    if (windowState.messages.some(belongs)) return;
    const current = () => visible && expanded && version === selection &&
      turn?.id === completed.id && historyLoading === -1 && followsLatest();
    clearTimeout(lateMedia);
    lateMedia = setTimeout(async () => {
      if (!current()) return;
      try {
        const response = await client.call('history', {conversation_id:selected});
        if (!current() || response.turn?.id !== completed.id || response.page?.reset) return;
        const replies = (response.page?.messages ?? []).filter(belongs);
        if (windowState.mergeReplyImages(replies)) paint();
      } catch { /* A best-effort media check must not replace the visible reply or status. */ }
    }, 1400);
  }

  async function history(older = false, preserve = false) {
    if (!selected) return;
    const version = selection, id = selected;
    if (historyLoading === version) return;
    historyLoading = version;
    try {
      const response = await client.call('history', {conversation_id: id,
        ...(older ? {offset: windowState.next, cursor: windowState.cursor} : {})});
      if (version !== selection || id !== selected) return;
      if (!older) results.seed(id, response.conversation_version);
      syncMeta(response.conversation);
      const incoming = response.turn ?? null;
      const latest = newerTurn(turn, incoming);
      const stale = latest !== incoming;
      turn = latest;
      if (preserve && !followsLatest() && !focusApproval) {
        sayTurn('quickinput.ui.jump_latest_hint');
        updateButtons();
        return;
      }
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
      windowState.apply(response.page ?? {messages: []}, older, turn);
      if (!older && turn?.run === 'completed' && mediaOperation && mediaOperation === turn.operation_id) {
        mediaOperation = '';
        if (response.capabilities?.image_output) checkLateImages(turn, version);
      }
      if (response.page?.reset && !sending) sayKey('quickinput.ui.history_reset');
      else sayTurn();
      if (restoring && !older) render.restoreGroups(navigation.groups(people.current(),id));
      paint(readingOlder);
      if (restoring && expanded && !older && !focusApproval) {
        navigation.restorePosition(people.current(),id,scroll,jumpLatest);
        restoring = jumpLatest = false;
      }
      if (!older) {
        const seq = unread.viewed(response.conversation);
        results.confirm(id,version,seq);
      }
      updateButtons();
      titles.observeTurnTitleState(id, version, turn);
      if (!older && response.page?.has_more) titles.requestBackfill(id, version);
      clearTimeout(startupRetry);
    } catch (error) {
      if (version !== selection || id !== selected) return;
      if (error.code === 'switched') {
        if (visible && expanded && !historyLoaded) changedDuringRead = version;
        return;
      }
      if (error.messageKey !== 'err.conv.runtime.starting_draft_kept' || error.response?.connection !== 'connecting') throw error;
      // Startup is distinct from going offline. Retry this read only, never
      // create a new conversation or replay the preceding submission.
      historyLoaded = false;
      clearTimeout(startupRetry);
      startupRetry = setTimeout(() => {
        if (visible && expanded && version === selection && id === selected) void safely(() => history(older));
      }, 1500);
    } finally {
      if (historyLoading === version) historyLoading = -1;
      if (version === selection && changedDuringRead === selection) {
        changedDuringRead = -1;
        changed(selected);
      } else if (version === selection && refreshHistory) schedule();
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
    await drafts.claim(people.current(),response.conversation.id,quick);
    await select(response.conversation.id, response.conversation);
    return response.conversation.id;
  }

  const editorConflict = () => Object.assign(new Error('Conversation changed'), {code:'conflict'});
  async function submit(externalID, expectedConversation) {
    const external = typeof externalID === 'string';
    const expectedSelection = selection;
    if (external && creatingRequest) throw Object.assign(new Error('Creating conversation'), {code:'busy'});
    if (external && expectedConversation !== selected) throw editorConflict();
    if (access.locked() || external && access.shared) return;
    if (!external && !images?.items.length && editor.commandSubmit?.()) return;
    if (!canSubmit()) return;
    const attachments = (images?.items ?? []).filter(image => !outbox.heldImage(image.id));
    const imageRevision = images?.revision;
    const snapshot = editor.snapshot({imageEdit:attachments.length > 0});
    const quality = attachments.length ? images.quality : '';
    if (external && (images?.busy || attachments.length)) throw editorConflict();
    if (!snapshot || (!snapshot.text.trim() && !attachments.length)) {
      if (images?.items.length) sayKey('err.quickinput.chat_reconcile_first');
      return;
    }
    const operation = external ? externalID : crypto.randomUUID();
    sendingOperation = operation;
    sending = true;
    let dispatched = false;
    const draftPreview = (!selected || !titles.meta?.title) ? fallbackTitlePreview(snapshot.text || attachments[0]?.name || '') : '';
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
      if (client.remote && (!ready || !queue.enabled)) {
        throw Object.assign(new Error(t('quickinput.node.offline')), {notDispatched:true, messageKey:'quickinput.node.offline'});
      }
      if (attachments.length && queue.enabled) await images.checkTarget();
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
      // Preparation may outlive a keystroke or paste. Never stage the edited
      // draft, and never publish an unsent bubble on a failed preflight.
      if (access.locked() || external && access.shared || images?.busy || images?.revision !== imageRevision || !editor.stageSubmission(operation, snapshot)) {
        if (external) throw editorConflict();
        sayKey('quickinput.ui.draft_changed_reselect');
        return;
      }
      if (!outbox.begin(operation, id, snapshot.text, attachments, true)) {
        editor.restoreSubmission(operation);
        sayKey('quickinput.ui.pending_queue_full');
        return;
      }
      titles.preview(id, draftPreview, operation);
      pendingPreview = '';
      updateConversationName();
      paint();
      scroll.scrollTop = scroll.scrollHeight;
      pending = {operation_id: operation, conversation_id: id};
      dispatched = true;
      outbox.dispatched(operation);
      titles.trackTurnOp(operation);
      const response = await client.call(queue.enabled ? 'enqueue' : 'submit', {conversation_id: id, operation_id: operation,
        text: snapshot.text, draft_revision: snapshot.revision,
        ...(external ? {automation:true} : access.submission()),
        ...(attachments.length ? {image_ids:attachments.map(image=>image.id),quality} : {})});
      outbox.observe(response.turn);
      historyList.refresh(people.current());
      if (selected === id && selection === version) {
        turn = newerTurn(turn, response.turn);
        sayTurn();
        paint();
        if (!queue.enabled) await history();
        titles.observeTurnTitleState(id, version, turn, true);
      }
      return response.turn?.delivery==='accepted'?'accepted':'queued';
    } catch (error) {
      pendingPreview = '';
      outbox.observe(error.response?.turn);
      const rejected=outbox.fail(operation, dispatched, error)==='rejected';
      if (rejected) {
        editor.restoreSubmission(operation);
        titles.clearRejectedLocalTitle(targetConvID, operation);
      }
      updateConversationName();
      if (error.response?.turn?.conversation_id === selected) turn = newerTurn(turn, error.response.turn);
      sayError(error);
      paint();
      if (external) {
        if (!dispatched && (error.code === 'busy' || error.code === 'conflict')) throw error;
        throw Object.assign(error, {code:rejected ? 'operation_failed' : 'result_unknown'});
      }
    } finally { pendingPreview = ''; sendingOperation = ''; sending = false; updateButtons(); schedule(); }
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
        titles.observeQueue(id, version, outbox.entries.values());
        if (!queue.state.active || queue.state.active.conversation_id !== id) {
          const hadWaiting = awaitingReply(turn) || unsettled(turn) || queueChanged;
          if (!queue.waiting && hadWaiting) {
            const finished = turn;
            if (expanded && followsLatest()) void safely(() => history());
            else {
              historyLoaded = false;
              turn = null;
            }
            titles.observeTurnTitleState(id, version, finished, unsettled(finished));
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
      syncMeta(response.conversation);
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
        titles.observeTurnTitleState(id, version, turn, unsettled(previous));
      }
    } catch (error) { sayError(error); }
    finally { polling = false; updateButtons(); schedule(); }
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
  function openAddress(address, entry = null, approvalID = '', options = {}) {
    if (sending || creatingRequest) { sayKey('quickinput.ui.sending_wait_switch'); return false; }
    const snapshot = editor.snapshot();
    if (!snapshot) { sayKey('quickinput.ui.ime_wait_switch'); return false; }
    if (images?.busy) {sayKey('quickinput.node.busy'); return false;}
    const beforeMention = navigation.close();
    const from = {address:people.current(),id:selected,quick};
    const to = {address,id:entry?.id || '',quick:Boolean(options.quick)};
    navigation.savePosition(from.address,selected,scroll,render.expandedGroups());
    void safely(async () => {
      const change = !people.same(address) || !ready, expand = options.expand ?? !to.quick;
      if (!expand) setExpanded(false);
      if (change) switchTarget(address, Boolean(options.rememberLocalRole)); else if (options.rememberLocalRole && address.node_id === client.local) void client.rememberLocalRole(address.role_id); else if (!entry && client.remote) access.probeRemote();
      drafts.switchTo(from,to,snapshot,beforeMention);
      quick = to.quick;
      jumpLatest = Boolean(options.latest || approvalID);
      // Install the next id and reset join state before painting either pane.
      if (entry) void select(entry.id, entry, true, approvalID, true);
      else {
        if (!quick) navigation.rememberDraft(address);
        enterNewDraft(!change);
      }
      setExpanded(expand);
      if (change) await connect();
      else if (entry) {
        const version = selection;
        const response = await client.call('select', {conversation_id:entry.id});
        if (selection === version) syncMeta(response.conversation);
      }
    });
    return true;
  }

  function switchTarget(address, rememberLocalRole = false) {
    destination++;
    connecting = null;
    clearTimeout(timer);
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
    pending = null;
    ready = nodeBusy = false;
    if (query('chat-turbo-badge')) query('chat-turbo-badge').hidden = true;
    images?.switchTarget();
    render([]);
  }
  if (query('chat-join')) listen(query('chat-join'), 'click', () => {
    if (!ready || sending || query('chat-join').hidden) return;
    preserveReading(() => {
      access.join();
      updateButtons();
    });
    query('input')?.focus({preventScroll:true});
  });
  listen(sendButton, 'click', submit);
  listen(query('chat-refresh'), 'click', () => {
    connection.refresh();
    images?.retryFailedThumbnails();
    return safely(() => ready && selected ? history().then(schedule) : connect());
  });
  listen(query('chat-latest'), 'click', () => safely(async () => { await history(); scroll.scrollTop = scroll.scrollHeight; confirmVisible(); schedule(); }));
  listen(olderButton, 'click', () => safely(() => history(true)));
  listen(stopButton, 'click', () => safely(async () => {
    const active = queue.enabled ? queue.state.active : turn;
    if (stoppingOperation || otherSender(active) || active?.conversation_id !== selected || active?.delivery !== 'accepted' || !unsettled(active)) return;
    const id = selected, version = selection;
    stoppingOperation = active.operation_id;
    sayKey('quickinput.ui.stopping'); updateButtons();
    try {
      const response = await client.call('cancel', {conversation_id: id, operation_id: active.operation_id});
      if (id === selected && version === selection) turn = newerTurn(turn, response.turn);
    } catch (error) {
      if (version === selection) throw error;
    } finally {
      if (version === selection) {
        stoppingOperation = ''; sayTurn(); updateButtons(); schedule();
      }
    }
  }));
  function relocalize() {
    navigation.update();
    unread.render();
    updateConversationName();
    const turboBadge = query('chat-turbo-badge');
    if (turboBadge) {
      turboBadge.textContent = t('quickinput.turbo_badge');
      turboBadge.title = t('quickinput.turbo_badge_hint');
    }
    fillNodes();
    connection.relocalize();
    render.relocalize(); images?.paint();
    paint(readingOlder);
    historyList.relocalize();
    if (lastStatus?.kind === 'key') sayKey(lastStatus.key, lastStatus.args);
    else if (lastStatus?.kind === 'error') sayError(lastStatus.err, lastStatus.fallbackKey);
    else sayTurn(lastStatus?.suffixKey || '');
  }
  const unsubscribeLocale = onLocaleChange(relocalize);
  editor.onSubmit(submit);
  const unsubscribe = bridge.subscribe(message => {
    if (message.kind === 'quick_input' || message.kind === 'open_workspace') navigation.activate(message);
    if (message.kind === 'open_inbox') unread.open();
    if (message.kind === 'focus' || message.kind === 'visibility' && message.visible) {
      visible = true;
      client.resume();
      statusView.visible(true);
      render.visible?.(true);
      connection.visible(expanded && ready);
      if (!ready) void connect(); else {
        historyList.workspace(expanded);
        unread.visible();
        if (client.node) { void client.call('nodes').then(fillNodes).catch(() => {}); if (!selected && client.remote) access.probeRemote(); }
        if (expanded && selected && !historyLoaded && !queue.creating(selected)) void safely(() => history());
        paint(); schedule(); titles.resumePendingTitleRefresh();
      }
    } else if (message.kind === 'visibility' && !message.visible) {
      visible = false;
      client.pause();
      attention.pause();
      access.leave();
      updateButtons();
      historyList.workspace(false);
      unread.pause();
      navigation.suspend();
      results.pause();
      statusView.visible(false);
      render.visible?.(false);
      connection.visible(false);
      clearTimeout(timer);
      timer = null;
      titles.clearTitleRefresh();
    }
  });
  updateButtons();
  function dispose() { visible = false; destination++; clearTimeout(timer); clearTimeout(startupRetry); clearTimeout(lateMedia); titles.clearTitleRefresh(); unsubscribeLocale(); connection.dispose(); statusView.dispose(); render.dispose(); images?.dispose(); unsubscribe(); client.dispose(); cleanup.forEach(remove => remove()); }
  listen(window, 'pagehide', dispose);
  return {relocalize, dispose,
    liveTarget:()=>{
      const imagesBusy=Boolean(images?.busy || images?.items.length);
      return {remote:client.remote,role_id:client.role,conversation_id:selected,selection,imagesBusy,imageRevision:images?.revision ?? 0,
        restricted:access.shared || access.locked(),
        ready:!access.shared&&!access.locked()&&ready&&!imagesBusy&&!sending&&!creatingRequest&&!navigation.picking&&!outbox.pending(selected)};
    },
    async submitLive(id, conversation) {
      if (access.shared || access.locked()) throw Object.assign(new Error('busy'), {code:'busy'});
      const state = await submit(id, conversation);
      if (!state) throw Object.assign(new Error('busy'), {code:'busy'});
      return state;
    },
  };
}
