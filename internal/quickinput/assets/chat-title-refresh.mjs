import {awaitingReply, unsettled} from './chat-model.mjs';

const titleRefreshDelays = {
  generated: [1500, 3500, 5000],
  any: [300, 1200, 2500],
};
const titleRefreshFollowupMs = 2500;
const maxTitleRefreshAttempts = 24;

// The panel owns selection. A response for an earlier visit to the same
// conversation must not update the current visit.
export function createTitleRefresh({getSelection, isVisible, readConversation, updateConversationName, updateList}) {
  let selectedMeta = null;
  let titleRefreshTimer = null, titleRefreshAttempts = 0, titleRefreshTarget = '', titleRefreshInFlight = false;
  const localTitles = new Map();
  const localTitleOps = new Map();
  const trackedTurnOps = new Set();
  const awaitingTitleTargets = new Map();

  function isCurrent(id, version) {
    const {selected, selection} = getSelection();
    return id === selected && version === selection;
  }

  const titleRefreshSatisfied = target => target === 'any' ? Boolean(selectedMeta?.title) : selectedMeta?.title_source === 'generated';
  const trackTurnOp = opID => {
    if (!opID) return;
    if (trackedTurnOps.size >= 64) trackedTurnOps.delete(trackedTurnOps.values().next().value);
    trackedTurnOps.add(opID);
  };

  const clearTitleRefresh = () => {
    clearTimeout(titleRefreshTimer);
    titleRefreshTimer = null;
    titleRefreshAttempts = 0;
    titleRefreshTarget = '';
    titleRefreshInFlight = false;
  };

  function select(id, meta) {
    clearTitleRefresh();
    if (!id) {
      selectedMeta = null;
      return;
    }
    selectedMeta = meta?.id === id
      ? {...meta, title_pending: meta.title_pending === true}
      : {id, title: '', title_source: '', title_pending: false};
    if (selectedMeta.title_pending && selectedMeta.title_source !== 'generated') {
      awaitingTitleTargets.set(id, selectedMeta.title ? 'generated' : 'any');
    }
  }

  function preview(id, draftPreview, operation) {
    if (draftPreview && !selectedMeta?.title && !localTitles.has(id)) {
      localTitles.set(id, draftPreview);
      localTitleOps.set(id, operation);
    }
  }

  const clearRejectedLocalTitle = (convID, opID) => {
    if (!convID || !opID || localTitleOps.get(convID) !== opID) return;
    localTitles.delete(convID);
    localTitleOps.delete(convID);
    if (convID === getSelection().selected) updateConversationName();
  };

  const syncConversationMeta = conversation => {
    if (!conversation?.id) return;
    if (conversation.title) localTitles.delete(conversation.id);
    if (conversation.title_source === 'generated') {
      awaitingTitleTargets.delete(conversation.id);
    } else if (conversation.title && awaitingTitleTargets.get(conversation.id) === 'any' && !conversation.title_pending) {
      awaitingTitleTargets.delete(conversation.id);
    }
    const {selected, selection} = getSelection();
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
    updateList(conversation);
  };

  const scheduleTitleRefresh = (id, version, target = 'generated', continuing = false, forceFollowup = false) => {
    if (!isVisible() || !id || !isCurrent(id, version)) return;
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
      if (!isVisible() || !isCurrent(id, version) || titleRefreshTarget !== target || titleRefreshSatisfied(target)) {
        if (isCurrent(id, version) && titleRefreshTarget === target) clearTitleRefresh();
        return;
      }
      titleRefreshInFlight = true;
      let failed = false;
      let backendPending = false;
      try {
        const response = await readConversation(id);
        if (!isCurrent(id, version)) return;
        backendPending = response.conversation?.title_pending === true;
        syncConversationMeta(response.conversation);
      } catch {
        failed = true;
      } finally {
        if (isCurrent(id, version) && titleRefreshTarget === target) {
          titleRefreshInFlight = false;
        }
      }
      if (!isCurrent(id, version) || titleRefreshTarget !== target) return;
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
    if (!id || !isCurrent(id, version)) return;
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

  // A queued turn can start and finish between two polls.
  function observeQueue(id, version, entries) {
    for (const entry of entries) {
      if (entry.conversation !== id || entry.delivery !== 'accepted' || entry.run !== 'completed') continue;
      if (!trackedTurnOps.has(entry.operation)) continue;
      observeTurnTitleState(id, version, {
        conversation_id: id, operation_id: entry.operation, delivery: entry.delivery, run: entry.run,
      }, true);
    }
  }

  function requestBackfill(id, version) {
    if (selectedMeta?.title || awaitingTitleTargets.get(id) === 'generated') return;
    awaitingTitleTargets.set(id, 'any');
    scheduleTitleRefresh(id, version, 'any');
  }

  const resumePendingTitleRefresh = () => {
    const {selected, selection} = getSelection();
    if (!isVisible() || !selected) return;
    const target = awaitingTitleTargets.get(selected);
    if (!target || titleRefreshSatisfied(target)) {
      if (target) awaitingTitleTargets.delete(selected);
      return;
    }
    scheduleTitleRefresh(selected, selection, target);
  };

  return {
    get meta() { return selectedMeta; },
    localTitles, select, preview, requestBackfill,
    clearRejectedLocalTitle, syncConversationMeta, trackTurnOp,
    observeTurnTitleState, observeQueue, resumePendingTitleRefresh, clearTitleRefresh,
  };
}
