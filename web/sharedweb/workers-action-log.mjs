import {TERMINAL_STATES, formatLogTime, turnStateLabel} from "./workers-timeline-format.mjs";

/**
 * Shared turn-scoped action log merger and presentation helpers for both the
 * desktop collaboration side panel and the management / Web Workers view.
 * Zero DOM dependencies; complies with panel_bundle.go immutable ESM subset
 * and static i18n key guards.
 *
 * @typedef {import("../../types/workers.d.ts").WorkerLogEntry} WorkerLogEntry
 * @typedef {import("../../types/workers.d.ts").WorkerActionItem} WorkerActionItem
 * @typedef {import("../../types/workers.d.ts").WorkerActionPresentation} WorkerActionPresentation
 * @typedef {import("../../types/workers.d.ts").WorkerActionGroupSummary} WorkerActionGroupSummary
 */

const INTERACTION_KINDS = new Set([
  "waiting_approval",
  "waiting_input",
  "input_deferred",
  "input_escalated",
  "interaction_resolved",
]);

const TOOL_KINDS = new Set([
  "command",
  "edit",
  "mcp",
  "search",
  "tool",
  "read",
  "permission_denied",
]);

const SECONDARY_KINDS = new Set([
  "interaction_resolved",
  "input_deferred",
  "input_escalated",
  "permission_denied",
]);

const EXPLICIT_DURATION_RE = /\((?:[^()]+,\s*)?(?:\d+ms|\d+(?:\.\d+)?s|\d+m\d{2}s)\)\s*$/;

/**
 * Reports whether an entry is rendered inline as prose/steer in the side panel.
 * @param {WorkerLogEntry | null | undefined} entry
 * @returns {boolean}
 */
export function isPanelInlineEntry(entry) {
  if (!entry) return false;
  return entry.kind === "commentary" || entry.kind === "steer";
}

/**
 * Reports whether an entry is pure metadata omitted from side-panel action groups.
 * @param {WorkerLogEntry | null | undefined} entry
 * @returns {boolean}
 */
export function isPanelMetaOnlyEntry(entry) {
  if (!entry) return true;
  return entry.phase === "final_answer"
    || entry.kind === "final_answer"
    || entry.kind === "reasoning"
    || entry.kind === "approval_mode";
}

/**
 * Reports whether an entry belongs inside a collapsible side-panel action group.
 * @param {WorkerLogEntry | null | undefined} entry
 * @returns {boolean}
 */
export function isPanelActionEntry(entry) {
  return Boolean(entry) && !isPanelInlineEntry(entry) && !isPanelMetaOnlyEntry(entry);
}

/**
 * Computes a category-namespaced merge key for a raw worker log entry.
 * Only lifecycle-bearing categories (tools, auto-reviews, and human
 * interactions) merge by `item_id`; standalone prose/meta entries (such as
 * Claude multi-block `commentary` sharing a message ID) and unkeyed entries
 * keep their own `seq:<n>` key.
 * @param {WorkerLogEntry | null | undefined} entry
 * @returns {string}
 */
export function actionMergeKey(entry) {
  const seq = Number(entry?.seq) || 0;
  const rawID = typeof entry?.item_id === "string" ? entry.item_id.trim() : "";
  if (!rawID) return `seq:${seq}`;
  const kind = entry?.kind || "";
  if (kind === "approval_auto") return `review:${rawID}`;
  if (INTERACTION_KINDS.has(kind)) return `interaction:${rawID}`;
  if (TOOL_KINDS.has(kind)) return `tool:${rawID}`;
  return `seq:${seq}`;
}

/**
 * Infers normalized lifecycle status from a single raw log entry.
 * Legacy unkeyed interaction logs (no `item_id` and no `tool_status`) stay
 * neutral so resolved historical prompts never display as active or interrupted.
 * @param {WorkerLogEntry | null | undefined} entry
 * @returns {string}
 */
export function inferEntryRawStatus(entry) {
  if (!entry) return "";
  const kind = entry.kind || "";
  if (kind === "approval_denied" || kind === "permission_denied") return "failed";
  if (typeof entry.exit_code === "number" && entry.exit_code !== 0) return "failed";
  const st = typeof entry.tool_status === "string" ? entry.tool_status.trim() : "";
  if (st) return st;
  const hasID = typeof entry.item_id === "string" && entry.item_id.trim() !== "";
  if (!hasID) return "";
  if (kind === "waiting_approval" || kind === "waiting_input") return kind;
  if (kind === "input_deferred" || kind === "input_escalated") return "waiting_input";
  return "";
}

/**
 * Monotonic status precedence: empty (0) < active (1) < completed (2) < failed (3).
 * @param {string} status
 * @returns {number}
 */
export function actionStatusRank(status) {
  if (!status) return 0;
  if (status === "running" || status === "waiting_approval" || status === "waiting_input") return 1;
  if (status === "failed") return 3;
  return 2;
}

/**
 * Reports whether a normalized status represents an in-flight action.
 * @param {string} status
 * @returns {boolean}
 */
export function isActiveActionStatus(status) {
  return status === "running" || status === "waiting_approval" || status === "waiting_input";
}

function isPrimaryKind(kind) {
  return Boolean(kind) && !SECONDARY_KINDS.has(kind);
}

function stripWaitingPrefix(text) {
  if (text.startsWith("Waiting for human approval: ")) return text.slice("Waiting for human approval: ".length).trim();
  if (text.startsWith("Waiting for input: ")) return text.slice("Waiting for input: ".length).trim();
  return text;
}

/** @param {WorkerActionItem} item */
function computeMergedSummary(item) {
  if (item.interactionBase || item.interactionResult || item.interactionProgress) {
    const isSecret = item.interactionBase === "Waiting for secret input"
      || item.interactionResult.includes("secret redacted");
    if (item.interactionResult) {
      if (isSecret) {
        if (item.interactionResult.includes("secret redacted")) return item.interactionResult;
        return item.interactionBase ? `${item.interactionBase} — ${item.interactionResult}` : item.interactionResult;
      }
      const subject = stripWaitingPrefix(item.interactionBase);
      if (subject && !item.interactionResult.includes(subject)) {
        return `${subject} — ${item.interactionResult}`;
      }
      return item.interactionResult;
    }
    if (item.interactionProgress) {
      if (isSecret) return item.interactionBase || item.interactionProgress;
      const subject = stripWaitingPrefix(item.interactionBase);
      if (subject && !item.interactionProgress.includes(subject)) {
        return `${subject} — ${item.interactionProgress}`;
      }
      return item.interactionProgress;
    }
    return item.interactionBase || item.baseSummary;
  }
  if (item.failureExplicit && item.failureSummary) {
    if (item.baseSummary && item.baseSummary !== item.failureSummary && !item.failureSummary.includes(item.baseSummary)) {
      return `${item.baseSummary} — ${item.failureSummary}`;
    }
    return item.failureSummary;
  }
  if (item.rawStatus === "failed") {
    return item.failureSummary || item.resultSummary || item.baseSummary;
  }
  if (item.rawStatus === "completed") {
    return item.resultSummary || item.baseSummary;
  }
  return item.baseSummary || item.resultSummary || item.failureSummary;
}

function exitCodePriority(code) {
  if (typeof code !== "number") return 0;
  return code !== 0 ? 2 : 1;
}

/**
 * Creates a fresh merged logical action item from a raw log entry.
 * @param {string} key
 * @param {WorkerLogEntry} entry
 * @returns {WorkerActionItem}
 */
export function createActionItem(key, entry) {
  const seq = Number(entry.seq) || 0;
  const kind = entry.kind || "";
  const primary = isPrimaryKind(kind);
  const rawStatus = inferEntryRawStatus(entry);
  const rank = actionStatusRank(rawStatus);
  const text = typeof entry.summary === "string" ? entry.summary.trim() : "";
  const explicitFail = kind === "permission_denied" || kind === "approval_denied";
  const isInteraction = INTERACTION_KINDS.has(kind);
  const ts = entry.timestamp || "";
  /** @type {WorkerActionItem} */
  const item = {
    key,
    itemID: typeof entry.item_id === "string" ? entry.item_id.trim() : "",
    firstSeq: seq,
    lastSeq: seq,
    kind,
    kindSeq: kind ? seq : Infinity,
    kindPrimary: Boolean(kind && primary),
    phase: primary ? (entry.phase || "") : "",
    phaseSeq: (primary && entry.phase) ? seq : Infinity,
    rawStatus,
    statusSeq: rawStatus ? seq : 0,
    exitCode: typeof entry.exit_code === "number" ? entry.exit_code : null,
    exitCodeSeq: typeof entry.exit_code === "number" ? seq : 0,
    startedAt: ts,
    startedAtSeq: ts ? seq : Infinity,
    updatedAt: ts,
    updatedAtSeq: ts ? seq : 0,
    baseSummary: text,
    baseSummarySeq: text ? seq : Infinity,
    baseSummaryPrimary: Boolean(text && primary),
    startSummary: (rank === 1 && primary && text) ? text : "",
    startSummarySeq: (rank === 1 && primary && text) ? seq : Infinity,
    resultSummary: (rank >= 2 && text && !SECONDARY_KINDS.has(kind)) ? text : "",
    resultSeq: (rank >= 2 && text && !SECONDARY_KINDS.has(kind)) ? seq : 0,
    failureSummary: (!isInteraction && (explicitFail || rawStatus === "failed") && text) ? text : "",
    failureSeq: (!isInteraction && (explicitFail || rawStatus === "failed") && text) ? seq : 0,
    failureExplicit: Boolean(!isInteraction && explicitFail && text),
    interactionBase: (kind === "waiting_approval" || kind === "waiting_input") ? text : "",
    interactionBaseSeq: ((kind === "waiting_approval" || kind === "waiting_input") && text) ? seq : Infinity,
    interactionProgress: (kind === "input_deferred" || kind === "input_escalated") ? text : "",
    interactionProgressSeq: ((kind === "input_deferred" || kind === "input_escalated") && text) ? seq : 0,
    interactionResult: kind === "interaction_resolved" ? text : "",
    interactionResultSeq: (kind === "interaction_resolved" && text) ? seq : 0,
    truncated: Boolean(entry.truncated),
    summary: "",
    rev: 1,
    seenSeqs: new Set([seq]),
  };
  item.summary = computeMergedSummary(item);
  return item;
}

/**
 * Idempotently merges a raw log entry into an existing logical action item.
 * Every field uses a deterministic priority + seq merge rule so forward,
 * reverse, chunked, and duplicate delivery produce identical results.
 * @param {WorkerActionItem} item
 * @param {WorkerLogEntry} entry
 * @returns {{changed: boolean, movedEarlier: boolean}}
 */
export function mergeEntryIntoAction(item, entry) {
  const seq = Number(entry.seq) || 0;
  if (item.seenSeqs.has(seq)) return {changed: false, movedEarlier: false};
  item.seenSeqs.add(seq);

  const kind = entry.kind || "";
  const primary = isPrimaryKind(kind);
  const text = typeof entry.summary === "string" ? entry.summary.trim() : "";
  const incomingStatus = inferEntryRawStatus(entry);
  const curRank = actionStatusRank(item.rawStatus);
  const nextRank = actionStatusRank(incomingStatus);
  const movedEarlier = seq < item.firstSeq;
  const ts = entry.timestamp || "";

  if (movedEarlier) item.firstSeq = seq;
  if (seq > item.lastSeq) item.lastSeq = seq;

  if (ts && (!item.startedAt || seq < item.startedAtSeq)) {
    item.startedAt = ts;
    item.startedAtSeq = seq;
  }
  if (ts && (!item.updatedAt || seq >= item.updatedAtSeq)) {
    item.updatedAt = ts;
    item.updatedAtSeq = seq;
  }
  if (kind) {
    if ((primary && !item.kindPrimary) || (primary === item.kindPrimary && (!item.kind || seq < item.kindSeq))) {
      item.kind = kind;
      item.kindSeq = seq;
      item.kindPrimary = primary;
    }
  }
  if (primary && entry.phase && (!item.phase || seq < item.phaseSeq)) {
    item.phase = entry.phase;
    item.phaseSeq = seq;
  }
  if (text) {
    if ((primary && !item.baseSummaryPrimary) || (primary === item.baseSummaryPrimary && (!item.baseSummary || seq < item.baseSummarySeq))) {
      item.baseSummary = text;
      item.baseSummarySeq = seq;
      item.baseSummaryPrimary = primary;
    }
  }
  if (nextRank === 1 && primary && text && (!item.startSummary || seq < item.startSummarySeq)) {
    item.startSummary = text;
    item.startSummarySeq = seq;
  }

  if (nextRank > curRank || (nextRank === curRank && incomingStatus && seq >= item.statusSeq)) {
    item.rawStatus = incomingStatus;
    item.statusSeq = seq;
  }
  if (typeof entry.exit_code === "number") {
    const curPrio = exitCodePriority(item.exitCode);
    const nextPrio = exitCodePriority(entry.exit_code);
    if (nextPrio > curPrio || (nextPrio === curPrio && seq >= item.exitCodeSeq)) {
      item.exitCode = entry.exit_code;
      item.exitCodeSeq = seq;
    }
  }

  if (kind === "waiting_approval" || kind === "waiting_input") {
    if (text && (!item.interactionBase || seq < item.interactionBaseSeq)) {
      item.interactionBase = text;
      item.interactionBaseSeq = seq;
    }
  } else if (kind === "input_deferred" || kind === "input_escalated") {
    if (text && (!item.interactionProgress || seq >= item.interactionProgressSeq)) {
      item.interactionProgress = text;
      item.interactionProgressSeq = seq;
    }
  } else if (kind === "interaction_resolved") {
    if (text && (!item.interactionResult || seq >= item.interactionResultSeq)) {
      item.interactionResult = text;
      item.interactionResultSeq = seq;
    }
  } else if (text) {
    const curFailPrio = item.failureExplicit ? 2 : (item.failureSummary ? 1 : 0);
    const nextFailPrio = (kind === "permission_denied" || kind === "approval_denied")
      ? 2
      : (incomingStatus === "failed" ? 1 : 0);
    if (nextFailPrio > 0 && (nextFailPrio > curFailPrio || (nextFailPrio === curFailPrio && seq >= item.failureSeq))) {
      item.failureSummary = text;
      item.failureSeq = seq;
      item.failureExplicit = nextFailPrio === 2;
    }
  }
  if (nextRank >= 2 && text && !SECONDARY_KINDS.has(kind) && (!item.resultSummary || seq >= item.resultSeq)) {
    item.resultSummary = text;
    item.resultSeq = seq;
  }
  if (entry.truncated) item.truncated = true;
  item.summary = computeMergedSummary(item);
  item.rev++;
  return {changed: true, movedEarlier};
}

/**
 * Strips legacy ACP duplicated status/exit suffixes only for keyed tool actions
 * whose start summary did not already end with the same literal suffix.
 * @param {string} summary
 * @param {string} effectiveStatus
 * @param {number | null} exitCode
 * @param {{eligible?: boolean, startSummary?: string}} [options]
 * @returns {string}
 */
export function stripLegacyACPSuffix(summary, effectiveStatus, exitCode, {eligible = true, startSummary = ""} = {}) {
  let out = summary || "";
  if (!out || !eligible) return out;
  if (typeof exitCode === "number") {
    const exitSuffix = ` (exit ${exitCode})`;
    if (out.endsWith(exitSuffix) && (!startSummary || !startSummary.endsWith(exitSuffix))) {
      out = out.slice(0, -exitSuffix.length).trimEnd();
    }
  }
  if (effectiveStatus === "completed") {
    const doneSuffix = " (completed)";
    if (out.endsWith(doneSuffix) && (!startSummary || !startSummary.endsWith(doneSuffix))) {
      out = out.slice(0, -doneSuffix.length).trimEnd();
    }
  }
  return out;
}

/**
 * Formats compact elapsed duration from ISO timestamps when >= 1ms.
 * @param {string} startedAt
 * @param {string} updatedAt
 * @returns {string}
 */
export function formatActionElapsed(startedAt, updatedAt) {
  if (!startedAt || !updatedAt || startedAt === updatedAt) return "";
  const startMs = Date.parse(startedAt);
  const endMs = Date.parse(updatedAt);
  if (!Number.isFinite(startMs) || !Number.isFinite(endMs)) return "";
  const diff = endMs - startMs;
  if (diff < 1 || diff >= 86400000) return "";
  if (diff < 1000) return `${Math.round(diff)}ms`;
  if (diff < 60000) {
    const sec = (diff / 1000).toFixed(1).replace(/\.0$/, "");
    return `${sec}s`;
  }
  const totalSec = Math.floor(diff / 1000);
  const mins = Math.floor(totalSec / 60);
  const secs = String(totalSec % 60).padStart(2, "0");
  return `${mins}m${secs}s`;
}

/**
 * Effective presentation phase derived from `(turnState, hasMoreForward)`.
 * Only transitions across these phases can change rendered action status.
 * @param {string} [turnState]
 * @param {boolean} [hasMoreForward]
 * @returns {"active" | "settled_completed" | "settled_other"}
 */
export function actionPresentationPhase(turnState = "", hasMoreForward = false) {
  if (!TERMINAL_STATES.has(turnState) || hasMoreForward) return "active";
  return turnState === "completed" ? "settled_completed" : "settled_other";
}

function isLegacyACPHarness(harnessID) {
  const id = typeof harnessID === "string" ? harnessID.trim() : "";
  if (!id) return true;
  return id === "antigravity" || id === "deepseek-harness";
}

/**
 * Pure presentation derivation for a merged action item. Never mutates
 * `action.rawStatus`; applies orphaned-running cleanup only when the turn is in
 * `TERMINAL_STATES` and all forward log pages have been drained.
 * @param {WorkerActionItem} action
 * @param {{turnState?: string, hasMoreForward?: boolean, harnessID?: string}} [options]
 * @returns {WorkerActionPresentation}
 */
export function resolveActionPresentation(action, {turnState = "", hasMoreForward = false, harnessID = ""} = {}) {
  const phase = actionPresentationPhase(turnState, hasMoreForward);
  let effectiveStatus = action.rawStatus || "";
  if (isActiveActionStatus(effectiveStatus) && phase !== "active") {
    effectiveStatus = phase === "settled_completed" ? "" : "interrupted";
  }

  let tone = "";
  if (effectiveStatus === "failed") tone = "error";
  else if (effectiveStatus === "completed") tone = "ok";
  else if (effectiveStatus === "running" || effectiveStatus === "waiting_approval"
    || effectiveStatus === "waiting_input" || effectiveStatus === "interrupted") {
    tone = "warn";
  }

  const eligibleLegacyACP = Boolean(action.itemID) && TOOL_KINDS.has(action.kind) && isLegacyACPHarness(harnessID);
  let displaySummary = stripLegacyACPSuffix(action.summary || "", effectiveStatus, action.exitCode, {
    eligible: eligibleLegacyACP,
    startSummary: action.startSummary || "",
  });
  const isFinal = effectiveStatus === "completed" || effectiveStatus === "failed";
  if (isFinal && displaySummary && !EXPLICIT_DURATION_RE.test(displaySummary)) {
    const elapsed = formatActionElapsed(action.startedAt, action.updatedAt);
    if (elapsed) displaySummary = `${displaySummary} (${elapsed})`;
  }

  return {
    effectiveStatus,
    statusLabel: effectiveStatus ? turnStateLabel(effectiveStatus) : "",
    tone,
    exitCode: typeof action.exitCode === "number" ? action.exitCode : null,
    timeText: formatLogTime(action.startedAt || action.updatedAt),
    displaySummary,
  };
}

/**
 * Maps an active logical action to its static localized current-activity key.
 * @param {WorkerActionItem} action
 * @param {string} effectiveStatus
 * @returns {string}
 */
function resolveActivityKey(action, effectiveStatus) {
  if (effectiveStatus === "waiting_approval" || action.kind === "waiting_approval") {
    return "web.desktop_panel.action_activity_waiting_approval";
  }
  if (effectiveStatus === "waiting_input" || action.kind === "waiting_input") {
    return "web.desktop_panel.action_activity_waiting_input";
  }
  switch (action.kind) {
    case "command": return "web.desktop_panel.action_activity_command";
    case "edit": return "web.desktop_panel.action_activity_edit";
    case "search": return "web.desktop_panel.action_activity_search";
    case "mcp": return "web.desktop_panel.action_activity_mcp";
    case "approval_auto": return "web.desktop_panel.action_activity_approval_auto";
    case "plan": return "web.desktop_panel.action_activity_plan";
    default: return "web.desktop_panel.action_activity_tool";
  }
}

/**
 * Summarizes a list of already-merged logical actions for a side-panel group.
 * Count strictly equals `actions.length`; running state prioritizes the active
 * action with the highest `lastSeq` so reverse pagination never alters it.
 * @param {WorkerActionItem[]} actions
 * @param {{turnState?: string, hasMoreForward?: boolean}} [options]
 * @returns {WorkerActionGroupSummary}
 */
export function summarizeActionGroup(actions, {turnState = "", hasMoreForward = false} = {}) {
  const list = Array.isArray(actions) ? actions : [];
  let activeCount = 0;
  let failed = 0;
  /** @type {WorkerActionItem | null} */
  let latestActive = null;
  let latestActiveStatus = "";

  for (const action of list) {
    if (!action) continue;
    const pres = resolveActionPresentation(action, {turnState, hasMoreForward});
    if (isActiveActionStatus(pres.effectiveStatus)) {
      activeCount++;
      if (!latestActive || action.lastSeq >= latestActive.lastSeq) {
        latestActive = action;
        latestActiveStatus = pres.effectiveStatus;
      }
    } else if (pres.effectiveStatus === "failed") {
      failed++;
    }
  }

  const count = list.length;
  if (activeCount > 0 && latestActive) {
    const activityKey = resolveActivityKey(latestActive, latestActiveStatus);
    if (activeCount > 1) {
      return {
        count,
        active: activeCount,
        failed,
        tone: "running",
        key: "web.desktop_panel.action_group_running_multi",
        activityKey,
        args: {count: String(count), active: String(activeCount)},
      };
    }
    return {
      count,
      active: activeCount,
      failed,
      tone: "running",
      key: count === 1 ? "web.desktop_panel.action_group_running_one" : "web.desktop_panel.action_group_running",
      activityKey,
      args: {count: String(count)},
    };
  }
  if (failed > 0) {
    return {
      count,
      active: 0,
      failed,
      tone: "error",
      key: count === 1 ? "web.desktop_panel.action_group_failed_one" : "web.desktop_panel.action_group_failed",
      activityKey: "",
      args: {count: String(count), failed: String(failed)},
    };
  }
  return {
    count,
    active: 0,
    failed: 0,
    tone: "",
    key: count === 1 ? "web.desktop_panel.action_group_one" : "web.desktop_panel.action_group",
    activityKey: "",
    args: {count: String(count)},
  };
}

/**
 * Turn-scoped action log store maintaining ordered merged items by `firstSeq`.
 * Used directly by the management/Web log view and as building block for tests.
 */
export function createActionLogModel() {
  /** @type {Map<string, WorkerActionItem>} */
  const byKey = new Map();
  /** @type {WorkerActionItem[]} */
  const ordered = [];
  let rev = 0;

  function insertOrdered(item) {
    let idx = ordered.length;
    while (idx > 0 && ordered[idx - 1].firstSeq > item.firstSeq) idx--;
    ordered.splice(idx, 0, item);
  }

  function reposition(item) {
    const oldIdx = ordered.indexOf(item);
    if (oldIdx < 0) return false;
    let targetIdx = oldIdx;
    while (targetIdx > 0 && ordered[targetIdx - 1].firstSeq > item.firstSeq) targetIdx--;
    if (targetIdx === oldIdx) return false;
    ordered.splice(oldIdx, 1);
    ordered.splice(targetIdx, 0, item);
    return true;
  }

  /**
   * @param {WorkerLogEntry[] | null | undefined} entries
   * @returns {{addedKeys: string[], updatedKeys: string[], movedKeys: string[], changed: boolean}}
   */
  function ingest(entries) {
    /** @type {string[]} */
    const addedKeys = [];
    /** @type {Set<string>} */
    const updatedSet = new Set();
    /** @type {Set<string>} */
    const movedSet = new Set();
    let changed = false;

    for (const entry of Array.isArray(entries) ? entries : []) {
      if (!entry) continue;
      const key = actionMergeKey(entry);
      const existing = byKey.get(key);
      if (!existing) {
        const item = createActionItem(key, entry);
        byKey.set(key, item);
        insertOrdered(item);
        addedKeys.push(key);
        changed = true;
      } else {
        const res = mergeEntryIntoAction(existing, entry);
        if (res.changed) {
          changed = true;
          updatedSet.add(key);
          if (res.movedEarlier && reposition(existing)) movedSet.add(key);
        }
      }
    }
    if (changed) rev++;
    return {
      addedKeys,
      updatedKeys: [...updatedSet],
      movedKeys: [...movedSet],
      changed,
    };
  }

  return {
    ingest,
    items: () => ordered,
    get: key => byKey.get(key),
    size: () => ordered.length,
    get rev() { return rev; },
  };
}
