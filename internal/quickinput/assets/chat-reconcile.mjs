import {awaitingReply, unsettled, newerTurn} from './chat-model.mjs';

export function createChatReconcile({
  state, client, windowState, outbox, queue, results, people, navigation, unread,
  titles, attention, render, viewport, scroll, syncMeta, updateButtons,
  sayKey, sayError, sayTurn, safely,
}) {
  let polling = false, timer = null, lateMedia, startupRetry;

  function clearTopicTimers() {
    clearTimeout(startupRetry);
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
    if (!id || state.selected !== id) return;
    state.historyLoaded = false;
    if (!state.visible || !state.expanded || !state.ready) return;
    if (state.historyLoading === state.selection) {
      state.changedDuringRead = state.selection;
      return;
    }
    // Refresh permissions even when the operator is reading older pages.
    // A newly active turn also needs to start reconciliation immediately.
    void safely(() => history(false, !viewport.followsLatest() && !state.focusApproval)).finally(schedule);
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

  async function history(older = false, preserve = false) {
    if (!state.selected) return;
    const version = state.selection, id = state.selected;
    if (state.historyLoading === version) return;
    state.historyLoading = version;
    try {
      const response = await client.call('history', {conversation_id: id,
        ...(older ? {offset: windowState.next, cursor: windowState.cursor} : {})});
      if (version !== state.selection || id !== state.selected) return;
      if (!older) results.seed(id, response.conversation_version);
      syncMeta(response.conversation);
      const incoming = response.turn ?? null;
      const latest = newerTurn(state.turn, incoming);
      const stale = latest !== incoming;
      state.turn = latest;
      if (preserve && !viewport.followsLatest() && !state.focusApproval) {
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
      state.refreshHistory = false;
      state.readingOlder = older && !response.page?.reset;
      windowState.apply(response.page ?? {messages: []}, older, state.turn);
      if (!older && state.turn?.run === 'completed' && state.mediaOperation && state.mediaOperation === state.turn.operation_id) {
        state.mediaOperation = '';
        if (response.capabilities?.image_output) checkLateImages(state.turn, version);
      }
      if (response.page?.reset && !state.sending) sayKey('quickinput.ui.history_reset');
      else sayTurn();
      if (state.restoring && !older) render.restoreGroups(navigation.groups(people.current(), id));
      viewport.paint(state.readingOlder);
      if (state.restoring && state.expanded && !older && !state.focusApproval) {
        navigation.restorePosition(people.current(), id, scroll, state.jumpLatest);
        state.restoring = state.jumpLatest = false;
      }
      if (!older) {
        const seq = unread.viewed(response.conversation);
        results.confirm(id, version, seq);
      }
      updateButtons();
      titles.observeTurnTitleState(id, version, state.turn);
      if (!older && response.page?.has_more) titles.requestBackfill(id, version);
      clearTimeout(startupRetry);
    } catch (error) {
      if (version !== state.selection || id !== state.selected) return;
      if (error.code === 'switched') {
        if (state.visible && state.expanded && !state.historyLoaded) state.changedDuringRead = version;
        return;
      }
      if (error.messageKey !== 'err.conv.runtime.starting_draft_kept' || error.response?.connection !== 'connecting') throw error;
      // Startup is distinct from going offline. Retry this read only, never
      // create a new conversation or replay the preceding submission.
      state.historyLoaded = false;
      clearTimeout(startupRetry);
      startupRetry = setTimeout(() => {
        if (state.visible && state.expanded && version === state.selection && id === state.selected) void safely(() => history(older));
      }, 1500);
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
    if (state.visible && state.selected && (queue.waiting || state.expanded && (state.refreshHistory || state.nodeBusy) || unsettled(state.turn) || outbox.pending(state.selected) || state.pending?.conversation_id === state.selected || windowState.pendingTools())) {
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
          if (state.expanded && viewport.followsLatest()) void safely(() => history());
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
          sayTurn(); viewport.paint(); return;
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
