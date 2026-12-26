import {awaitingReply, unsettled, newerTurn} from './chat-model.mjs';
import {canReuseHistory} from './chat-history-cache.mjs';

/**
 * Coordinates history fetching, topic cache restoration, tool approval, and live turn polling.
 * @param {{
 *   state: import('../../../types/chat.d.ts').ChatState,
 *   client: any,
 *   windowState: import('./chat-model.mjs').ChatWindow,
 *   outbox: any,
 *   queue: any,
 *   results: any,
 *   people: any,
 *   navigation: any,
 *   unread: any,
 *   titles: any,
 *   attention: any,
 *   render: any,
 *   viewport: any,
 *   scroll: any,
 *   syncMeta: (meta: any) => void,
 *   syncOutbox: () => void,
 *   updateButtons: () => void,
 *   sayKey: (key: string, args?: Record<string, unknown>) => any,
 *   sayError: (err: any, fallbackKey?: string) => any,
 *   sayTurn: (suffixKey?: string) => any,
 *   safely: (action: () => any) => Promise<any>,
 *   cache: any,
 *   retryRead: any,
 *   isBusy: () => boolean,
 *   connection: any,
 * }} deps
 */
export function createChatReconcile({
  state, client, windowState, outbox, queue, results, people, navigation, unread,
  titles, attention, render, viewport, scroll, syncMeta, syncOutbox, updateButtons,
  sayKey, sayError, sayTurn, safely, cache, retryRead, isBusy, connection,
}) {
  let polling = false, timer = null, lateMedia, startupRetry;
  let stamp, checkingVersion = false;

  function saveTopic() {
    const id = state.selection.selected;
    const received = results.snapshot(id, state.selection.epoch);
    if (!id || state.connection.denied || (!stamp && !windowState.messages.length && !received?.items.length)) return;
    const stable = stamp?.stable && state.history.loaded && !state.history.readingOlder && !state.history.refreshNeeded &&
      !unsettled(state.draft.turn) && !windowState.pendingTools() && !outbox.pending(id) && !queue.awaitingReply(id);
    cache.save(people.current(), id, {
      stamp:stamp && {...stamp, stable}, page:windowState.snapshot(), results:received,
      readingOlder:state.history.readingOlder,
    });
  }

  function resetTopic() {
    stamp = undefined;
    checkingVersion = false;
    state.resetTopicView();
    windowState.clear();
  }

  function restoreTopic(entry) {
    resetTopic();
    const address = people.current(), id = state.selection.selected;
    const saved = cache.take(address, id);
    if (!saved || (client.remote && entry?.access_closed)) return;
    stamp = saved.stamp;
    if (stamp && (state.history.jumpLatest || entry?.unread || entry?.active || entry?.activity_seq > stamp.seq)) stamp.stable = false;
    state.history.preview = true;
    state.history.readingOlder = saved.readingOlder && !state.history.jumpLatest;
    windowState.restore(saved.page);
    results.restore(id, state.selection.epoch, saved.results);
    render.restoreGroups(navigation.groups(address, id));
  }

  function restoreReading() {
    if (!state.history.restoring || !state.draft.visible || !state.draft.expanded || state.selection.focusApproval) return;
    navigation.restorePosition(people.current(), state.selection.selected, scroll, state.history.jumpLatest);
    state.history.markRestored();
  }

  function canVerify(selection) {
    return state.history.preview && !state.selection.focusApproval && !state.draft.pending && !isBusy() &&
      (!state.draft.turn || state.draft.turn.operation_id === stamp?.operation) &&
      canReuseHistory(stamp, selection?.conversation, selection?.turn);
  }

  function openHistory(selection) {
    if (state.connection.denied || checkingVersion) return;
    // The reader can scroll while the network is slow. Decide at response
    // time whether replacing the current page would lose the reading anchor.
    if (!viewport.followsLatest() || !canVerify(selection)) return history(false, state.history.preview && !state.selection.focusApproval);
    const version = state.selection.epoch;
    checkingVersion = true;
    results.verifyNext(revision => {
      if (!checkingVersion || !state.selection.matchesEpoch(version)) return;
      checkingVersion = false;
      // A send may have started since select returned. Never replace the
      // new turn with the previously selected one.
      if (revision !== stamp.revision || !canVerify(selection)) {
        return changed(state.selection.selected);
      }
      state.history.preview = false;
      state.history.loaded = true;
      state.draft.turn = selection.turn ?? null;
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
    checkingVersion = false;
    clearPollTimer();
    clearTopicTimers();
  }

  function changed(id) {
    if (!id || state.selection.selected !== id || state.connection.denied) return;
    if (stamp) stamp.stable = false;
    state.history.loaded = false;
    if (!state.draft.visible || !state.draft.expanded || !state.draft.ready) return;
    if (state.history.isReading(state.selection.epoch)) {
      state.history.markChangedDuringRead(state.selection.epoch);
      return;
    }
    // Refresh permissions even when the operator is reading older pages.
    // A newly active turn also needs to start reconciliation immediately.
    void safely(() => history(false, !state.selection.focusApproval)).finally(schedule);
  }

  function applyActivitiesPage(page) {
    if (!page) return false;
    if (page.execution_mode) viewport.updateExecutionMode(page.execution_mode);
    state.submission.advanceActivityOffset(page.next);
    return windowState.mergeActivities(page.items ?? [], state.draft.turn?.id || '');
  }

  async function approveTool(approvalID, decision, operationID) {
    const id = state.selection.selected, version = state.selection.epoch;
    const opID = operationID || queue.state?.active?.operation_id || state.draft.turn?.operation_id || '';
    if (client.remote && (!opID || !['deny', 'allow_once'].includes(decision))) return;
    const response = await client.call('approve_tool', {
      conversation_id: id, approval_id: approvalID, decision, ...(opID ? {operation_id: opID} : {}),
    }).catch(err => { if (state.selection.matchesEpoch(version)) sayError(err); throw err; })
      .finally(() => { if (state.selection.matchesEpoch(version)) attention.refresh(); });
    if (!state.selection.matchesTopic(id, version)) return;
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
    const current = () => state.draft.visible && state.draft.expanded && state.selection.matchesEpoch(version) &&
      state.draft.turn?.id === completed.id && state.history.isIdle() && viewport.followsLatest();
    clearTimeout(lateMedia);
    lateMedia = setTimeout(async () => {
      if (!current()) return;
      try {
        const response = await client.call('history', {conversation_id: state.selection.selected});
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
    if (!state.selection.matchesTopic(id, version)) return;
    if (error.code === 'switched') {
      if (state.draft.visible && state.draft.expanded && !state.history.loaded) state.history.markChangedDuringRead(version);
      return;
    }
    const pending = error.messageKey === 'err.conv.runtime.starting_draft_kept' && error.response?.connection === 'connecting';
    const failed = startupFailed(error);
    connection.historyRecovery(pending ? 'pending' : failed ? 'failed' : '');
    if (!pending && !failed) {
      if (!older) {
        state.connection.offline = retryRead.schedule(error);
        updateButtons();
      }
      throw error;
    }
    // A reachable target recovering its database is not an offline peer.
    retryRead.reset();
    state.connection.offline = false;
    state.history.loaded = false;
    updateButtons();
    if (failed) {
      state.history.refreshNeeded = false;
      state.history.changedDuringRead = -1;
      throw error;
    }
    // Retry this read only, never a creation or the preceding submission.
    startupRetry = setTimeout(() => {
      if (state.draft.visible && state.draft.expanded && state.selection.matchesTopic(id, version)) void safely(() => history(older, preserve));
    }, 1500);
  }

  async function history(older = false, preserve = false) {
    if (!state.selection.selected || state.connection.denied) return;
    checkingVersion = false;
    const version = state.selection.epoch, id = state.selection.selected;
    if (state.history.isReading(version)) return;
    clearTimeout(startupRetry);
    state.history.beginRead(version);
    try {
      if (connection.retryConnect) {
        if (state.draft.lastStatus.kind === 'error' && startupFailed(state.draft.lastStatus.err)) sayTurn();
        await connection.retryConnect;
        if (!state.selection.matchesEpoch(version) || !state.draft.visible || !state.draft.expanded) return;
      }
      const response = await client.call('history', {conversation_id: id,
        ...(older ? {offset: windowState.next, cursor: windowState.cursor} : {})});
      if (!state.selection.matchesTopic(id, version)) return;
      connection.historyRecovery('');
      retryRead.reset();
      state.connection.offline = false;
      if (!older) results.seed(id, response.conversation_version);
      syncMeta(response.conversation);
      const incoming = response.turn ?? null;
      const latest = newerTurn(state.draft.turn, incoming);
      const stale = latest !== incoming;
      state.draft.turn = latest;
      if (preserve && !response.page?.reset && !viewport.followsLatest() && !state.selection.focusApproval) {
        state.history.preview = false;
        if (stamp) stamp.stable = false;
        state.history.loaded = false;
        sayTurn('quickinput.ui.jump_latest_hint');
        updateButtons();
        return;
      }
      // A newer completion may have arrived while this history read was pending.
      // Preserve its visible page and fetch fresh content once this read releases.
      if (stale && !older) {
        state.history.refreshNeeded = viewport.followsLatest();
        sayTurn(); viewport.paint();
        return;
      }
      state.history.loaded = response.conversation?.state !== 'creating';
      if (!state.history.loaded && state.history.preview) return;
      state.history.refreshNeeded = false;
      state.history.readingOlder = older && !response.page?.reset;
      state.history.preview = false;
      windowState.apply(response.page ?? {messages: []}, older, state.draft.turn);
      if (!older) {
        const conversation = response.conversation;
        stamp = {at:Date.now(), revision:response.conversation_version, seq:conversation?.activity_seq ?? 0,
          operation:state.draft.turn?.operation_id,
          stable:state.history.loaded && !conversation?.unread && !conversation?.role_archived &&
            !response.page?.reset && !windowState.pendingTools() && !windowState.messages.some(m => m.transient) &&
            (!state.draft.turn || state.draft.turn.run === 'completed' && state.draft.turn.persistence === 'saved')};
      } else if (stamp) stamp.stable = false;
      syncOutbox();
      if (!older && state.draft.turn?.run === 'completed' && state.media.consumeOperation(state.draft.turn.operation_id)) {
        if (response.capabilities?.image_output) checkLateImages(state.draft.turn, version);
      }
      if (response.page?.reset && !state.submission.sending) sayKey('quickinput.ui.history_reset');
      else sayTurn();
      if (state.history.restoring && !older) render.restoreGroups(navigation.groups(people.current(), id));
      viewport.paint(state.history.readingOlder);
      if (!older) {
        restoreReading();
        const seq = unread.viewed(response.conversation);
        results.confirm(id, version, seq);
      }
      updateButtons();
      titles.observeTurnTitleState(id, version, state.draft.turn);
      if (!older && response.page?.has_more) titles.requestBackfill(id, version);
    } catch (error) {
      historyError(error, id, version, older, preserve);
    } finally {
      state.history.finishRead(version);
      if (state.selection.matchesEpoch(version) && state.history.consumeChangedDuringRead(version)) {
        changed(state.selection.selected);
      } else if (state.selection.matchesEpoch(version) && state.history.refreshNeeded) schedule();
    }
  }

  function schedule() {
    clearPollTimer();
    results.activityChanged();
    if (!state.draft.visible || !state.draft.ready || !state.selection.selected) return;
    const pending = outbox.pending(state.selection.selected) || state.draft.pending?.conversation_id === state.selection.selected;
    const refresh = state.draft.expanded && (state.history.refreshNeeded || state.submission.nodeBusy);
    if (queue.waiting || refresh || unsettled(state.draft.turn) || pending || !state.history.preview && windowState.pendingTools()) {
      timer = setTimeout(poll, 500);
    }
  }

  async function poll() {
    if (polling || !state.draft.visible) return;
    polling = true;
    const id = state.selection.selected, version = state.selection.epoch;
    const previous = state.draft.turn;
    try {
      if (queue.enabled) {
        const creating = queue.creating(id);
        const before = queue.state.active?.operation_id;
        await queue.refresh();
        if (!state.selection.matchesTopic(id, version)) return;
        const queueChanged = queue.consumeHistoryChange(id);
        if (queueChanged) state.history.loaded = false;
        if (creating && !queue.creating(id) || !state.history.loaded && !queue.creating(id) || before && before !== queue.state.active?.operation_id) {
          state.history.loaded = false;
          if (!connection.recoveryFailed && state.draft.expanded && viewport.followsLatest()) void safely(() => history());
        }
        titles.observeQueue(id, version, outbox.entries.values());
        if (!queue.state.active || queue.state.active.conversation_id !== id) {
          const hadWaiting = awaitingReply(state.draft.turn) || unsettled(state.draft.turn) || queueChanged;
          if (!queue.waiting && hadWaiting) {
            const finished = state.draft.turn;
            if (state.draft.expanded && viewport.followsLatest()) void safely(() => history());
            else {
              state.history.loaded = false;
              state.draft.turn = null;
            }
            titles.observeTurnTitleState(id, version, finished, unsettled(finished));
          }
          if (!queue.waiting) state.draft.pending = null;
          // Queue activity on a different topic must not erase the current
          // topic's recovery failure and its instruction to refresh.
          if (!connection.recoveryFailed || queue.awaitingReply(id)) sayTurn();
          viewport.paint();
          return;
        }
        state.draft.turn = queue.state.active;
      }
      const identity = outbox.pending(id) ?? (state.draft.pending?.conversation_id === id ? state.draft.pending : null);
      const curOp = queue.enabled ? queue.state.active.operation_id : (identity ? identity.operation_id : '');
      state.submission.syncActivityOp(curOp);
      const response = await client.call('reconcile', {conversation_id: id,
        ...(curOp ? {operation_id: curOp} : {}),
        ...(state.submission.activityOffset > 0 ? {offset: state.submission.activityOffset} : {})});
      if (!state.selection.matchesTopic(id, version)) return;
      syncMeta(response.conversation);
      state.draft.turn = newerTurn(state.draft.turn, response.turn);
      const activitiesChanged = applyActivitiesPage(response.activities);
      const hasAwaiting = (response.activities?.items ?? []).some(item => item.state === 'awaiting_approval' && item.approval?.status === 'pending');
      sayTurn(!state.draft.expanded && hasAwaiting ? 'quickinput.approval.pending_hint' : '');
      const follow = state.draft.expanded && viewport.followsLatest();
      if (response.live) { windowState.live(response.live); }
      if ((response.live || activitiesChanged) && follow) { viewport.paint(); }
      if (state.history.refreshNeeded || state.draft.turn && (state.draft.turn.assistant_message_id !== previous?.assistant_message_id || !unsettled(state.draft.turn) && unsettled(previous) ||
          unsettled(state.draft.turn) && windowState.pendingTools())) {
        if (!state.draft.expanded) { state.history.loaded = false; state.history.refreshNeeded = true; }
        else if (follow) await history();
        else sayTurn('quickinput.ui.jump_latest_hint');
      }
      if (state.draft.turn && !unsettled(state.draft.turn)) {
        state.draft.pending = null;
        titles.observeTurnTitleState(id, version, state.draft.turn, unsettled(previous));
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
