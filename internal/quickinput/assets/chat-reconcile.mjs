import {awaitingReply, unsettled, newerTurn} from './chat-model.mjs';
import {canReuseHistory} from './chat-history-cache.mjs';

export function createChatReconcile({
  state, client, windowState, outbox, queue, results, people, navigation, unread,
  titles, attention, render, viewport, scroll, syncMeta, syncOutbox, updateButtons,
  sayKey, sayError, sayTurn, safely, cache, retryRead, isBusy, connection,
}) {
  let polling = false, timer = null, lateMedia, startupRetry;
  let stamp, checkingVersion = false;

  function saveTopic() {
    const id = state.selected;
    const received = results.snapshot(id, state.selection);
    if (!id || state.denied || (!stamp && !windowState.messages.length && !received?.items.length)) return;
    const stable = stamp?.stable && state.historyLoaded && !state.readingOlder && !state.refreshHistory &&
      !unsettled(state.turn) && !windowState.pendingTools() && !outbox.pending(id) && !queue.awaitingReply(id);
    cache.save(people.current(), id, {
      stamp:stamp && {...stamp, stable}, page:windowState.snapshot(), results:received,
      readingOlder:state.readingOlder,
    });
  }

  function resetTopic() {
    stamp = undefined;
    checkingVersion = false;
    state.preview = false;
    state.offline = false;
    windowState.clear();
  }

  function restoreTopic(entry) {
    resetTopic();
    const address = people.current(), id = state.selected;
    const saved = cache.take(address, id);
    if (!saved || (client.remote && entry?.access_closed)) return;
    stamp = saved.stamp;
    if (stamp && (state.jumpLatest || entry?.unread || entry?.active || entry?.activity_seq > stamp.seq)) stamp.stable = false;
    state.preview = true;
    state.readingOlder = saved.readingOlder && !state.jumpLatest;
    windowState.restore(saved.page);
    results.restore(id, state.selection, saved.results);
    render.restoreGroups(navigation.groups(address, id));
  }

  function restoreReading() {
    if (!state.restoring || !state.visible || !state.expanded || state.focusApproval) return;
    navigation.restorePosition(people.current(), state.selected, scroll, state.jumpLatest);
    state.restoring = state.jumpLatest = false;
  }

  function canVerify(selection) {
    return state.preview && !state.focusApproval && !state.pending && !isBusy() &&
      (!state.turn || state.turn.operation_id === stamp?.operation) &&
      canReuseHistory(stamp, selection?.conversation, selection?.turn);
  }

  function openHistory(selection) {
    if (state.denied || checkingVersion) return;
    // The reader can scroll while the network is slow. Decide at response
    // time whether replacing the current page would lose the reading anchor.
    if (!viewport.followsLatest() || !canVerify(selection)) return history(false, state.preview && !state.focusApproval);
    const version = state.selection;
    checkingVersion = true;
    results.verifyNext(revision => {
      if (!checkingVersion || state.selection !== version) return;
      checkingVersion = false;
      // A send may have started since select returned. Never replace the
      // new turn with the previously selected one.
      if (revision !== stamp.revision || !canVerify(selection)) {
        return changed(state.selected);
      }
      state.preview = false;
      state.historyLoaded = true;
      state.turn = selection.turn ?? null;
      sayTurn();
      updateButtons();
    });
  }

  function clearTopicTimers() {
    clearTimeout(startupRetry);
    connection.historyRecovery('');
    clearTimeout(lateMedia);
  }

  function clearPollTimer() {
    clearTimeout(timer);
    timer = null;
  }

  function dispose() {
    clearPollTimer();
    clearTopicTimers();
  }

  function changed(id) {
    if (!id || state.selected !== id || state.denied) return;
    if (stamp) stamp.stable = false;
    state.historyLoaded = false;
    if (!state.visible || !state.expanded || !state.ready) return;
    if (state.historyLoading === state.selection) {
      state.changedDuringRead = state.selection;
      return;
    }
    // Refresh permissions even when the operator is reading older pages.
    // A newly active turn also needs to start reconciliation immediately.
    void safely(() => history(false, !state.focusApproval)).finally(schedule);
  }

  function applyActivitiesPage(page) {
    if (!page) return false;
    if (page.execution_mode) viewport.updateExecutionMode(page.execution_mode);
    if (typeof page.next === 'number' && page.next > state.activityOffset) {
      state.activityOffset = page.next;
    }
    return windowState.mergeActivities(page.items ?? [], state.turn?.id || '');
  }

  async function approveTool(approvalID, decision, operationID) {
    const id = state.selected, version = state.selection;
    const opID = operationID || queue.state?.active?.operation_id || state.turn?.operation_id || '';
    if (client.remote && (!opID || !['deny', 'allow_once'].includes(decision))) return;
    const response = await client.call('approve_tool', {
      conversation_id: id, approval_id: approvalID, decision, ...(opID ? {operation_id: opID} : {}),
    }).catch(err => { if (version === state.selection) sayError(err); throw err; })
      .finally(() => { if (version === state.selection) attention.refresh(); });
    if (id !== state.selected || version !== state.selection) return;
    if (response.execution_mode) viewport.updateExecutionMode(response.execution_mode);
    applyActivitiesPage(response.activities);
    viewport.paint();
    updateButtons();
    schedule();
  }

  // A newly finished reply can acquire its media after the first history read.
  // An already settled conversation needs no retry when the user opens it.
  function checkLateImages(completed, version) {
    const belongs = m => m.role === 'assistant' &&
      (m.turn_id === completed.id || m.id === completed.assistant_message_id) &&
      m.blocks.some(b => b.type === 'image');
    if (windowState.messages.some(belongs)) return;
    // Leaving now cancels the delayed read. The next visit must check for
    // attachments even when the conversation version has not advanced.
    if (stamp) stamp.stable = false;
    const current = () => state.visible && state.expanded && version === state.selection &&
      state.turn?.id === completed.id && state.historyLoading === -1 && viewport.followsLatest();
    clearTimeout(lateMedia);
    lateMedia = setTimeout(async () => {
      if (!current()) return;
      try {
        const response = await client.call('history', {conversation_id: state.selected});
        if (!current() || response.turn?.id !== completed.id || response.page?.reset) return;
        const replies = (response.page?.messages ?? []).filter(belongs);
        if (windowState.mergeReplyImages(replies)) viewport.paint();
      } catch { /* A best-effort media check must not replace the visible reply or status. */ }
    }, 1400);
  }

  function startupFailed(error) {
    return ['err.conv.runtime.recovery_failed', 'err.conv.runtime.startup_failed'].includes(error?.messageKey);
  }

  function historyError(error, id, version, older, preserve) {
    if (version !== state.selection || id !== state.selected) return;
    if (error.code === 'switched') {
      if (state.visible && state.expanded && !state.historyLoaded) state.changedDuringRead = version;
      return;
    }
    const pending = error.messageKey === 'err.conv.runtime.starting_draft_kept' && error.response?.connection === 'connecting';
    const failed = startupFailed(error);
    connection.historyRecovery(pending ? 'pending' : failed ? 'failed' : '');
    if (!pending && !failed) {
      if (!older) {
        state.offline = retryRead.schedule(error);
        updateButtons();
      }
      throw error;
    }
    // A reachable target recovering its database is not an offline peer.
    retryRead.reset();
    state.offline = state.historyLoaded = false;
    updateButtons();
    if (failed) {
      state.refreshHistory = false;
      state.changedDuringRead = -1;
      throw error;
    }
    // Retry this read only, never a creation or the preceding submission.
    startupRetry = setTimeout(() => {
      if (state.visible && state.expanded && version === state.selection && id === state.selected) void safely(() => history(older, preserve));
    }, 1500);
  }

  async function history(older = false, preserve = false) {
    if (!state.selected || state.denied) return;
    checkingVersion = false;
    const version = state.selection, id = state.selected;
    if (state.historyLoading === version) return;
    clearTimeout(startupRetry);
    state.historyLoading = version;
    try {
      if (connection.retryConnect) {
        if (startupFailed(state.lastStatus.err)) sayTurn();
        await connection.retryConnect;
        if (version !== state.selection || !state.visible || !state.expanded) return;
      }
      const response = await client.call('history', {conversation_id: id,
        ...(older ? {offset: windowState.next, cursor: windowState.cursor} : {})});
      if (version !== state.selection || id !== state.selected) return;
      connection.historyRecovery('');
      retryRead.reset();
      state.offline = false;
      if (!older) results.seed(id, response.conversation_version);
      syncMeta(response.conversation);
      const incoming = response.turn ?? null;
      const latest = newerTurn(state.turn, incoming);
      const stale = latest !== incoming;
      state.turn = latest;
      if (preserve && !response.page?.reset && !viewport.followsLatest() && !state.focusApproval) {
        state.preview = false;
        if (stamp) stamp.stable = false;
        state.historyLoaded = false;
        sayTurn('quickinput.ui.jump_latest_hint');
        updateButtons();
        return;
      }
      // A newer completion may have arrived while this history read was pending.
      // Preserve its visible page and fetch fresh content once this read releases.
      if (stale && !older) {
        state.refreshHistory = viewport.followsLatest();
        sayTurn(); viewport.paint();
        return;
      }
      state.historyLoaded = response.conversation?.state !== 'creating';
      if (!state.historyLoaded && state.preview) return;
      state.refreshHistory = false;
      state.readingOlder = older && !response.page?.reset;
      state.preview = false;
      windowState.apply(response.page ?? {messages: []}, older, state.turn);
      if (!older) {
        const conversation = response.conversation;
        stamp = {at:Date.now(), revision:response.conversation_version, seq:conversation?.activity_seq ?? 0,
          operation:state.turn?.operation_id,
          stable:state.historyLoaded && !conversation?.unread && !conversation?.role_archived &&
            !response.page?.reset && !windowState.pendingTools() && !windowState.messages.some(m => m.transient) &&
            (!state.turn || state.turn.run === 'completed' && state.turn.persistence === 'saved')};
      } else if (stamp) stamp.stable = false;
      syncOutbox();
      if (!older && state.turn?.run === 'completed' && state.mediaOperation && state.mediaOperation === state.turn.operation_id) {
        state.mediaOperation = '';
        if (response.capabilities?.image_output) checkLateImages(state.turn, version);
      }
      if (response.page?.reset && !state.sending) sayKey('quickinput.ui.history_reset');
      else sayTurn();
      if (state.restoring && !older) render.restoreGroups(navigation.groups(people.current(), id));
      viewport.paint(state.readingOlder);
      if (!older) {
        restoreReading();
        const seq = unread.viewed(response.conversation);
        results.confirm(id, version, seq);
      }
      updateButtons();
      titles.observeTurnTitleState(id, version, state.turn);
      if (!older && response.page?.has_more) titles.requestBackfill(id, version);
    } catch (error) {
      historyError(error, id, version, older, preserve);
    } finally {
      if (state.historyLoading === version) state.historyLoading = -1;
      if (version === state.selection && state.changedDuringRead === state.selection) {
        state.changedDuringRead = -1;
        changed(state.selected);
      } else if (version === state.selection && state.refreshHistory) schedule();
    }
  }

  function schedule() {
    clearPollTimer();
    results.activityChanged();
    if (!state.visible || !state.ready || !state.selected) return;
    const pending = outbox.pending(state.selected) || state.pending?.conversation_id === state.selected;
    const refresh = state.expanded && (state.refreshHistory || state.nodeBusy);
    if (queue.waiting || refresh || unsettled(state.turn) || pending || !state.preview && windowState.pendingTools()) {
      timer = setTimeout(poll, 500);
    }
  }

  async function poll() {
    if (polling || !state.visible) return;
    polling = true;
    const id = state.selected, version = state.selection;
    const previous = state.turn;
    try {
      if (queue.enabled) {
        const creating = queue.creating(id);
        const before = queue.state.active?.operation_id;
        await queue.refresh();
        if (id !== state.selected || version !== state.selection) return;
        const queueChanged = queue.consumeHistoryChange(id);
        if (queueChanged) state.historyLoaded = false;
        if (creating && !queue.creating(id) || !state.historyLoaded && !queue.creating(id) || before && before !== queue.state.active?.operation_id) {
          state.historyLoaded = false;
          if (!connection.recoveryFailed && state.expanded && viewport.followsLatest()) void safely(() => history());
        }
        titles.observeQueue(id, version, outbox.entries.values());
        if (!queue.state.active || queue.state.active.conversation_id !== id) {
          const hadWaiting = awaitingReply(state.turn) || unsettled(state.turn) || queueChanged;
          if (!queue.waiting && hadWaiting) {
            const finished = state.turn;
            if (state.expanded && viewport.followsLatest()) void safely(() => history());
            else {
              state.historyLoaded = false;
              state.turn = null;
            }
            titles.observeTurnTitleState(id, version, finished, unsettled(finished));
          }
          if (!queue.waiting) state.pending = null;
          // Queue activity on a different topic must not erase the current
          // topic's recovery failure and its instruction to refresh.
          if (!connection.recoveryFailed || queue.awaitingReply(id)) sayTurn();
          viewport.paint();
          return;
        }
        state.turn = queue.state.active;
      }
      const identity = outbox.pending(id) ?? (state.pending?.conversation_id === id ? state.pending : null);
      const curOp = queue.enabled ? queue.state.active.operation_id : (identity ? identity.operation_id : '');
      if (curOp !== state.activityOp) {
        state.activityOp = curOp;
        state.activityOffset = 0;
      }
      const response = await client.call('reconcile', {conversation_id: id,
        ...(curOp ? {operation_id: curOp} : {}),
        ...(state.activityOffset > 0 ? {offset: state.activityOffset} : {})});
      if (id !== state.selected || version !== state.selection) return;
      syncMeta(response.conversation);
      state.turn = newerTurn(state.turn, response.turn);
      const activitiesChanged = applyActivitiesPage(response.activities);
      const hasAwaiting = (response.activities?.items ?? []).some(item => item.state === 'awaiting_approval' && item.approval?.status === 'pending');
      sayTurn(!state.expanded && hasAwaiting ? 'quickinput.approval.pending_hint' : '');
      const follow = state.expanded && viewport.followsLatest();
      if (response.live) { windowState.live(response.live); }
      if ((response.live || activitiesChanged) && follow) { viewport.paint(); }
      if (state.refreshHistory || state.turn && (state.turn.assistant_message_id !== previous?.assistant_message_id || !unsettled(state.turn) && unsettled(previous) ||
          unsettled(state.turn) && windowState.pendingTools())) {
        if (!state.expanded) { state.historyLoaded = false; state.refreshHistory = true; }
        else if (follow) await history();
        else sayTurn('quickinput.ui.jump_latest_hint');
      }
      if (state.turn && !unsettled(state.turn)) {
        state.pending = null;
        titles.observeTurnTitleState(id, version, state.turn, unsettled(previous));
      }
    } catch (error) { sayError(error); }
    finally { polling = false; updateButtons(); schedule(); }
  }

  return {
    saveTopic, restoreTopic, resetTopic, restoreReading, openHistory,
    changed,
    applyActivitiesPage,
    approveTool,
    history,
    schedule,
    clearTopicTimers,
    clearPollTimer,
    dispose,
  };
}
