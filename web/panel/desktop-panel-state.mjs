import {TERMINAL_STATES} from "../sharedweb/workers-timeline-format.mjs";
import {isPanelMetaOnlyEntry} from "../sharedweb/workers-action-log.mjs";
import {hasSecretQuestions, interactionQuestions} from "../sharedassets/worker-interaction-model.mjs";

/**
 * @typedef {import("../../types/workers.d.ts").PanelActivity} PanelActivity
 * @typedef {import("../../types/workers.d.ts").PanelCommentary} PanelCommentary
 * @typedef {import("../../types/workers.d.ts").PanelDetailView} PanelDetailView
 * @typedef {import("../../types/workers.d.ts").PanelInteractionView} PanelInteractionView
 * @typedef {import("../../types/workers.d.ts").PanelWorkerEntry} PanelWorkerEntry
 * @typedef {import("../../types/workers.d.ts").PanelWorkerView} PanelWorkerView
 * @typedef {import("../../types/workers.d.ts").WorkerLogEntry} WorkerLogEntry
 * @typedef {import("../../types/workers.d.ts").WorkerTurnListItem} WorkerTurnListItem
 */

const HARNESS_DISPLAY_NAMES = Object.freeze({
  "antigravity": "AGY",
  "codex": "Codex",
  "claude-code": "Claude Code",
  "deepseek-harness": "DeepSeek",
});

/**
 * Maps a backend harness identifier to its concise user-facing label.
 * @param {string | null | undefined} harnessID
 * @returns {string}
 */
export function harnessDisplayName(harnessID) {
  if (!harnessID) return "";
  return HARNESS_DISPLAY_NAMES[harnessID] || harnessID;
}

/**
 * Generates a timestamped operation ID compatible with Asterhand's public
 * operation identity contract.
 * @param {() => number} [now]
 * @param {(buf: Uint8Array) => Uint8Array} [fillRandom]
 * @returns {string}
 */
export function createPanelOperationID(now = () => Date.now(), fillRandom = buf => crypto.getRandomValues(buf)) {
  const bytes = fillRandom(new Uint8Array(16));
  return String(now()) + "_" + Array.from(bytes, b => b.toString(16).padStart(2, "0")).join("");
}

/**
 * Pure directory state machine managing worker selection, first-dispatch
 * attribution, pagination depth, and unread markers.
 */
export function createDirectoryState() {
  /** @type {Map<string, PanelWorkerEntry>} */
  let workers = new Map();
  let selectedID = "";
  let nextCursor = "";
  let pages = 1;
  /** @type {{worker: string, turn: string} | null | undefined} */
  let initialDispatch;

  /**
   * Records an out-of-band dispatch notification from the host before the first
   * directory read finishes.
   * @param {{worker_id?: string, turn_id?: string} | null | undefined} data
   */
  function recordUpdate(data) {
    if (initialDispatch === undefined && data?.worker_id && data?.turn_id) {
      initialDispatch = {worker: data.worker_id, turn: data.turn_id};
    }
  }

  /**
   * Returns the target worker ID that multi-page refreshes should keep paging
   * to find before stopping.
   * @returns {string}
   */
  function targetWorkerID() {
    return selectedID || initialDispatch?.worker || "";
  }

  /**
   * Commits a full set of fetched directory pages and returns the updated
   * selection.
   * @param {PanelWorkerEntry[]} rows
   * @param {{nextCursor?: string, loadedPages?: number}} [meta]
   * @returns {string}
   */
  function applyRows(rows, {nextCursor: cursor = "", loadedPages = 1} = {}) {
    /** @type {Map<string, PanelWorkerEntry>} */
    const results = new Map();
    for (const row of rows || []) {
      results.set(row.worker.worker_id, {...row});
    }
    const first = initialDispatch;
    initialDispatch = null; // Never let a replay replace an already displayed selection.
    const preferred = first && results.get(first.worker)?.latest.turn_id === first.turn ? first.worker : "";
    const reading = selectedID || preferred;
    if (reading && results.has(reading)) {
      pages = Math.max(pages, loadedPages);
    }
    for (const [id, row] of results) {
      const old = workers.get(id);
      row.unread = Boolean(reading && reading !== id && (!old || old.unread ||
        old.latest.turn_id !== row.latest.turn_id || old.latest.state !== row.latest.state));
    }
    nextCursor = cursor || "";
    workers = results;
    return select(reading);
  }

  /**
   * Updates the active worker selection, falling back to the first available
   * worker if the requested ID is no longer present.
   * @param {string} id
   * @returns {string}
   */
  function select(id) {
    const next = id && workers.has(id) ? id : (workers.keys().next().value || "");
    selectedID = next;
    const entry = workers.get(next);
    if (entry) entry.unread = false;
    return selectedID;
  }

  function requestMorePages() {
    pages++;
    return pages;
  }

  function clear() {
    workers.clear();
    selectedID = "";
    nextCursor = "";
    pages = 1;
    initialDispatch = undefined;
  }

  return {
    recordUpdate,
    targetWorkerID,
    applyRows,
    select,
    requestMorePages,
    clear,
    selected: () => selectedID,
    current: () => workers.get(selectedID),
    entries: () => [...workers.values()],
    has: id => workers.has(id),
    nextCursor: () => nextCursor,
    pages: () => pages,
    hasActive: () => [...workers.values()].some(e => !TERMINAL_STATES.has(e.latest.state || "")),
  };
}

/**
 * Merges a newly fetched head page (newest-first) into the currently loaded
 * timeline turns. When a panel resumes after missing more than a full page
 * (no overlap with existing rows), resets to the new head page so no silent
 * gap is introduced and "Load older" remains accurate.
 * @param {{
 *   existing: WorkerTurnListItem[],
 *   incoming: WorkerTurnListItem[],
 *   incomingHasMore: boolean,
 *   existingHasMore: boolean,
 *   earliest: string,
 * }} params
 */
export function mergeTurnsHeadPage({existing, incoming, incomingHasMore, existingHasMore, earliest}) {
  const head = Array.isArray(incoming) ? incoming : [];
  if (!existing.length) {
    return {
      reset: false,
      items: [...head],
      hasMore: Boolean(incomingHasMore) && head.length > 0,
      earliest: head.at(-1)?.turn_id || "",
    };
  }
  if (!head.length) {
    return {reset: true, items: [], hasMore: false, earliest: ""};
  }
  const headIDs = new Set(head.map(item => item.turn_id));
  const hasOverlap = existing.some(item => headIDs.has(item.turn_id));
  if (!hasOverlap) {
    return {
      reset: true,
      items: [...head],
      hasMore: Boolean(incomingHasMore),
      earliest: head.at(-1)?.turn_id || "",
    };
  }
  const tail = existing.filter(item => !headIDs.has(item.turn_id));
  const items = [...head, ...tail];
  return {
    reset: false,
    items,
    hasMore: tail.length > 0 ? Boolean(existingHasMore) : Boolean(incomingHasMore),
    earliest: tail.length > 0 ? (earliest || items.at(-1)?.turn_id || "") : (head.at(-1)?.turn_id || ""),
  };
}

/**
 * Appends an older page (newest-first) onto an existing turn list.
 * @param {{existing: WorkerTurnListItem[], incoming: WorkerTurnListItem[], incomingHasMore: boolean}} params
 */
export function mergeTurnsOlderPage({existing, incoming, incomingHasMore}) {
  const page = Array.isArray(incoming) ? incoming : [];
  const seen = new Set(existing.map(item => item.turn_id));
  const appended = page.filter(item => !seen.has(item.turn_id));
  const items = [...existing, ...appended];
  return {
    items,
    appended,
    hasMore: Boolean(incomingHasMore),
    earliest: page.at(-1)?.turn_id || items.at(-1)?.turn_id || "",
  };
}

/**
 * Pure per-turn log & commentary stream reducer. Tracks forward/backward log
 * sequence cursors, commentary sequence gaps, item_id-based commentary upgrades,
 * and live preview suppression once confirmed.
 */
export function createTurnStreamState() {
  /** @type {Map<string, PanelCommentary>} */
  const comments = new Map();
  /** @type {Set<string>} */
  const summaryItemIDs = new Set();
  /** @type {Set<string>} */
  const answerItemIDs = new Set();
  /** @type {string[]} */
  const answerItemOrder = [];
  let beforeSeq = 0;
  let lastSeq = 0;
  let commentSeq = 0;
  let initialized = false;
  let hasGap = false;

  /**
   * Registers authoritative answer/partial item IDs selected by the backend so
   * they are excluded from the log stream and any previously rendered candidate
   * rows can be pruned when a live turn finishes without causing false gaps.
   * @param {string[] | null | undefined} ids
   * @returns {string[]}
   */
  function syncAnswerItemIDs(ids) {
    /** @type {string[]} */
    const added = [];
    for (const raw of Array.isArray(ids) ? ids : []) {
      const id = String(raw || "");
      if (!id || answerItemIDs.has(id)) continue;
      answerItemIDs.add(id);
      answerItemOrder.push(id);
      summaryItemIDs.delete(id);
      added.push(id);
    }
    return added;
  }

  /**
   * Merges incoming commentaries from a detail activity snapshot.
   * @param {PanelActivity | null | undefined} activity
   * @returns {{updated: Array<{itemID: string, commentary: PanelCommentary}>, hasGap: boolean}}
   */
  function mergeActivity(activity) {
    /** @type {Array<{itemID: string, commentary: PanelCommentary}>} */
    const updated = [];
    for (const item of activity?.commentaries || []) {
      if (item.seq > commentSeq + 1) hasGap = true;
      commentSeq = Math.max(commentSeq, item.seq);
      if (!item.item_id) continue;
      comments.set(item.item_id, item);
      if (summaryItemIDs.has(item.item_id)) {
        summaryItemIDs.delete(item.item_id);
        updated.push({itemID: item.item_id, commentary: item});
      }
    }
    return {updated, hasGap};
  }

  /**
   * Builds the next logs request parameters for initial tail, older page, or
   * incremental forward poll.
   * @param {boolean} earlier
   */
  function nextLogRequest(earlier) {
    const tail = !initialized || earlier;
    return tail ? {tail: true, before_seq: beforeSeq} : {after_seq: lastSeq};
  }

  /**
   * Reduces a logs response page into newly renderable entries.
   * @param {{entries?: WorkerLogEntry[], earlier_before_seq?: number, has_more?: boolean}} page
   * @param {{earlier?: boolean}} [options]
   */
  function applyLogPage(page, {earlier = false} = {}) {
    const tail = !initialized || earlier;
    /** @type {Array<{entry: WorkerLogEntry, commentary: PanelCommentary | undefined}>} */
    const renderable = [];
    for (const entry of page?.entries || []) {
      if (earlier ? entry.seq >= beforeSeq : entry.seq <= lastSeq) continue;
      lastSeq = Math.max(lastSeq, entry.seq);
      // Skip final-answer summaries (shown once in the authoritative result
      // section below), internal reasoning traces, and pure approval_mode metadata.
      if (isPanelMetaOnlyEntry(entry)) continue;
      if (entry.item_id && answerItemIDs.has(entry.item_id)) continue;
      const commentary = entry.item_id ? comments.get(entry.item_id) : undefined;
      if (entry.kind === "commentary" && !commentary && entry.item_id) {
        summaryItemIDs.add(entry.item_id);
      }
      renderable.push({entry, commentary});
    }
    if (tail) {
      beforeSeq = page?.earlier_before_seq || 0;
    }
    initialized = true;
    return {
      tail,
      renderable,
      earlierBeforeSeq: beforeSeq,
      hasMoreForward: !tail && Boolean(page?.has_more),
    };
  }

  function markFinalGap() {
    if (summaryItemIDs.size > 0) hasGap = true;
    return hasGap;
  }

  /**
   * Reports whether a live preview segment has already been replaced by a
   * confirmed commentary or terminal turn state.
   * @param {string} turnState
   * @param {string | undefined} previewID
   */
  function isPreviewConfirmed(turnState, previewID) {
    if (TERMINAL_STATES.has(turnState)) return true;
    if (!previewID) return false;
    return comments.has(previewID) || summaryItemIDs.has(previewID);
  }

  /**
   * Reports whether a preview item ID belongs to a commentary that was NOT
   * selected into the authoritative final/partial answer.
   * @param {string | undefined} previewID
   */
  function isConfirmedNonAnswerCommentary(previewID) {
    if (!previewID || answerItemIDs.has(previewID)) return false;
    return comments.has(previewID) || summaryItemIDs.has(previewID);
  }

  /**
   * Reports whether a preview item ID is a non-first segment of a multi-block
   * joined final answer whose horizontal scroll must not bleed onto block 0.
   * @param {string | undefined} previewID
   */
  function isLaterMultiBlockAnswer(previewID) {
    if (!previewID || answerItemOrder.length <= 1) return false;
    return answerItemOrder.indexOf(previewID) > 0;
  }

  return {
    syncAnswerItemIDs,
    mergeActivity,
    nextLogRequest,
    applyLogPage,
    markFinalGap,
    isPreviewConfirmed,
    isConfirmedNonAnswerCommentary,
    isLaterMultiBlockAnswer,
    get commentSeq() { return commentSeq; },
    get beforeSeq() { return beforeSeq; },
    get lastSeq() { return lastSeq; },
    get hasGap() { return hasGap; },
  };
}

/**
 * Pure per-turn live preview buffer & cursor reducer.
 * Supports negotiated incremental sync (segment-versioned UTF-8 byte cursors)
 * as well as strict legacy snapshot fallback when negotiation is absent.
 */
export function createPreviewSyncState() {
  let id = "";
  let text = "";
  let cursor = "";
  let hasMore = false;
  let truncated = false;

  function reset() {
    id = "";
    text = "";
    cursor = "";
    hasMore = false;
    truncated = false;
  }

  /** @param {boolean} incremental */
  function nextRequest(incremental) {
    if (!incremental) return {};
    return cursor
      ? {preview_mode: "incremental", preview_cursor: cursor}
      : {preview_mode: "incremental"};
  }

  /**
   * @param {PanelActivity | null | undefined} activity
   * @param {boolean} [confirmed]
   * @param {boolean} [incremental]
   */
  function apply(activity, confirmed = false, incremental = false) {
    if (confirmed || !activity) {
      reset();
      return snapshot();
    }
    const nextID = activity.preview_id || "";
    const chunk = activity.preview || "";
    const nextTruncated = Boolean(activity.preview_truncated);

    if (!incremental) {
      // Strict legacy snapshot mode: ignore any incremental fields so
      // mismatched host/node pairs never hide truncation or spin catch-up.
      if (!chunk && !nextID) {
        reset();
        return snapshot();
      }
      id = nextID;
      text = chunk;
      cursor = "";
      hasMore = false;
      truncated = nextTruncated;
      return snapshot();
    }

    const isDelta = Boolean(activity.preview_delta);
    const nextCursor = typeof activity.preview_cursor === "string" ? activity.preview_cursor : "";
    const nextHasMore = Boolean(activity.preview_has_more);

    if (!isDelta) {
      if (!chunk && !nextID && !nextCursor && !nextHasMore) {
        reset();
        return snapshot();
      }
      id = nextID;
      text = chunk;
      cursor = nextCursor;
      hasMore = nextHasMore;
      truncated = nextTruncated;
      return snapshot();
    }

    if (nextID) id = nextID;
    if (chunk) text += chunk;
    if (nextCursor) cursor = nextCursor;
    hasMore = nextHasMore;
    truncated = nextTruncated;
    return snapshot();
  }

  function snapshot() {
    return {id, text, cursor, hasMore, truncated};
  }

  return {
    nextRequest,
    apply,
    reset,
    snapshot,
    get id() { return id; },
    get text() { return text; },
    get cursor() { return cursor; },
    get hasMore() { return hasMore; },
    get truncated() { return truncated; },
  };
}

/**
 * Pure per-worker pending-action reconciler. Keeps lost-response operations
 * locked per worker so reconciliation checks the original operation ID.
 */
export function createActionReconciler() {
  /** @type {Map<string, {request: Record<string, any>, sending: boolean, missing: boolean}>} */
  const pending = new Map();

  /**
   * @param {string} workerID
   * @param {Record<string, any>} request
   */
  function begin(workerID, request) {
    const existing = pending.get(workerID);
    const record = existing || {request, sending: false, missing: false};
    record.sending = true;
    pending.set(workerID, record);
    return record;
  }

  /**
   * @param {string} workerID
   * @param {{result?: {status?: string, delivery_mode?: string}, error?: {code?: string, message?: string}, checking?: boolean}} outcome
   * @returns {{resolved: boolean, clearDraftTurnID: string, messageKey: string, error?: any}}
   */
  function finish(workerID, {result, error, checking = false}) {
    const record = pending.get(workerID);
    if (!record) return {resolved: false, clearDraftTurnID: "", messageKey: ""};
    record.sending = false;
    if (error) {
      if (checking) {
        record.missing = error.code === "operation_not_found" || error.code === "operation_expired";
        return {resolved: false, clearDraftTurnID: "", messageKey: ""};
      }
      if (typeof error.code === "string" && !["result_unknown", "disconnected", "wait_timeout"].includes(error.code)) {
        pending.delete(workerID);
        return {resolved: true, clearDraftTurnID: "", messageKey: "web.desktop_panel.rejected", error};
      }
      return {resolved: false, clearDraftTurnID: "", messageKey: ""};
    }
    if (result?.status === "completed") {
      pending.delete(workerID);
      const action = record.request.action;
      const clearDraftTurnID = action === "steer" || action === "send" ? String(record.request.turn_id || "") : "";
      const messageKey = action === "cancel"
        ? "web.desktop_panel.stopped"
        : (action === "steer" && result.delivery_mode === "tool_boundary"
          ? "web.desktop_panel.submitted_tool_boundary"
          : "web.desktop_panel.submitted");
      return {resolved: true, clearDraftTurnID, messageKey};
    }
    if (result?.status === "rejected") {
      pending.delete(workerID);
      return {resolved: true, clearDraftTurnID: "", messageKey: "web.desktop_panel.rejected"};
    }
    return {resolved: false, clearDraftTurnID: "", messageKey: ""};
  }

  /** @param {string} workerID */
  function dismiss(workerID) {
    const record = pending.get(workerID);
    if (!record?.missing || record.sending) return false;
    pending.delete(workerID);
    return true;
  }

  return {
    begin,
    finish,
    dismiss,
    forWorker: workerID => (workerID ? pending.get(workerID) : undefined),
    isLocked: workerID => Boolean(workerID && pending.get(workerID)),
    clear: () => pending.clear(),
  };
}

/**
 * Reports whether an interaction has a usable control in this panel.
 * Approvals require BOTH host form support and target worker `can_review`.
 * @param {PanelInteractionView | null | undefined} item
 * @param {string | null | undefined} turnID
 * @param {boolean} hostReviewAvailable
 * @returns {boolean}
 */
export function panelCanRespond(item, turnID, hostReviewAvailable) {
  if (!item?.turn_id || item.turn_id !== turnID || !item.request_id ||
      item.details_truncated || hasSecretQuestions(interactionQuestions(item))) {
    return false;
  }
  if (item.kind === "input") return true;
  return item.kind === "approval" && Boolean(hostReviewAvailable) && item.can_review === true;
}

/**
 * Computes actionable request IDs currently displayed to the user for popup
 * deferral reporting.
 * @param {{
 *   detail: PanelDetailView | null | undefined,
 *   turnID: string,
 *   visible: boolean,
 *   locked: boolean,
 *   hostReviewAvailable: boolean,
 *   isShowing: (item: PanelInteractionView) => boolean,
 * }} params
 * @returns {string[]}
 */
export function computeVisibleRequestIDs({detail, turnID, visible, locked, hostReviewAvailable, isShowing}) {
  if (!visible || !detail || turnID !== detail.turn.turn_id) return [];
  return (detail.interactions || [])
    .filter(item => !(locked && item.kind === "input") && panelCanRespond(item, turnID, hostReviewAvailable) && isShowing(item))
    .map(item => item.request_id);
}

/**
 * Computes composer control visibility and keys from the current turn and
 * worker capabilities (including supports_steer).
 * @param {{
 *   target: (WorkerTurnListItem & {worker_id: string, archived?: boolean, harness_id?: string}) | null | undefined,
 *   worker: PanelWorkerView | null | undefined,
 *   draft: {value: string, steer: boolean} | null | undefined,
 *   locked: boolean,
 *   busy: boolean,
 * }} params
 */
export function panelComposerState({target, worker, draft, locked, busy}) {
  const state = target?.state || "";
  const followup = TERMINAL_STATES.has(state);
  const running = state === "running";
  const supportsSteer = worker?.supports_steer !== false;
  const hidden = !target || Boolean(target.archived) || busy || state === "reconciliation_required";
  const canSteer = running && supportsSteer;
  const canEdit = canSteer || followup;
  const showNoSteerHint = !hidden && running && !supportsSteer;
  const lateSteerDraft = followup && Boolean(draft?.steer);
  return {
    hidden,
    canStop: !followup,
    canEdit,
    canSteer,
    followup,
    showNoSteerHint,
    lateSteerDraft,
    stopDisabled: locked,
    placeholderKey: canSteer ? "web.desktop_panel.text" : "web.desktop_panel.next",
    submitKey: lateSteerDraft ? "web.desktop_panel.followup" : (canSteer ? "web.desktop_panel.steer" : "web.desktop_panel.ask"),
  };
}
