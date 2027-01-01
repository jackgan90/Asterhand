import {node, removeChildNode} from "./sharedweb/ui.mjs";
import {t} from "./sharedweb/i18n.mjs";
import {TERMINAL_STATES} from "./sharedweb/workers-timeline-format.mjs";
import {actionMergeKey, actionPresentationPhase, createActionItem, createActionLogModel, isActiveActionStatus, resolveActionPresentation} from "./sharedweb/workers-action-log.mjs";

/**
 * @typedef {import("../types/workers.d.ts").WorkerActionItem} WorkerActionItem
 * @typedef {import("../types/workers.d.ts").WorkerLogEntry} WorkerLogEntry
 */

export function readTurnLogs(api, id, afterSeq) {
  const cursor = afterSeq === undefined ? "" : `&after_seq=${afterSeq}`;
  return api(`/api/workers/logs?turn_id=${encodeURIComponent(id)}${cursor}`);
}

/**
 * Ensures `d.actionLog` exists and stays synchronized even when test fixtures
 * populate `d.logs` directly without going through `appendLogs`.
 * @param {any} d
 */
export function ensureActionLog(d) {
  if (!d.actionLog) {
    d.actionLog = createActionLogModel();
    d._syncedRawCount = 0;
  }
  const raw = Array.isArray(d.logs) ? d.logs : [];
  if (raw.length > (d._syncedRawCount || 0)) {
    const res = d.actionLog.ingest(raw.slice(d._syncedRawCount || 0));
    d._syncedRawCount = raw.length;
    if (res.changed) d.logRev = (d.logRev || 0) + 1;
  }
  return d.actionLog;
}

export function appendLogs(d, incoming, hasMoreLogs) {
  const model = ensureActionLog(d);
  const wasEmpty = model.size() === 0;
  const fresh = [];
  for (const entry of Array.isArray(incoming) ? incoming : []) {
    if ((entry.seq || 0) > d.lastSeq) {
      d.logs.push(entry);
      d.lastSeq = entry.seq;
      fresh.push(entry);
    }
  }
  d.logsHasMore = Boolean(hasMoreLogs);
  if (fresh.length) {
    const res = model.ingest(fresh);
    d._syncedRawCount = d.logs.length;
    if (res.changed) d.logRev = (d.logRev || 0) + 1;
  }
  if (wasEmpty && model.size() > 0) d.bodyRev++;
}

/** @param {WorkerActionItem | WorkerLogEntry} entry */
function asActionItem(entry) {
  if (entry && "firstSeq" in entry && "rawStatus" in entry) {
    return /** @type {WorkerActionItem} */ (entry);
  }
  const raw = /** @type {WorkerLogEntry} */ (entry || {seq: 0});
  return createActionItem(actionMergeKey(raw), raw);
}

/**
 * Updates a management/Web log row DOM node in place across all 4 harnesses.
 * @param {HTMLElement} row
 * @param {WorkerActionItem | WorkerLogEntry} entry
 * @param {{turnState?: string, hasMoreForward?: boolean, harnessID?: string}} [stateOpts]
 */
export function patchLogRow(row, entry, stateOpts = {}) {
  const action = asActionItem(entry);
  const pres = resolveActionPresentation(action, stateOpts);
  if (row.dataset.actionKey !== action.key) row.dataset.actionKey = action.key;
  if (pres.tone) {
    if (row.dataset.tone !== pres.tone) row.dataset.tone = pres.tone;
  } else if ("tone" in row.dataset) {
    delete row.dataset.tone;
  }

  const baseTag = action.phase && action.phase !== action.kind
    ? `${action.kind}/${action.phase}`
    : (action.kind || "");
  const tagParts = [baseTag];
  if (pres.statusLabel) tagParts.push(pres.statusLabel);
  if (pres.exitCode !== null) tagParts.push(t("web.workers.log_exit", {code: String(pres.exitCode)}));
  const tagText = tagParts.filter(Boolean).join(" · ");

  /** @type {any} */
  const host = row;
  if (!host._logTag || !host._logMsg) {
    const timeEl = node("span", pres.timeText, "worker-log-time");
    const tagEl = node("span", tagText, "worker-log-tag");
    const msgEl = node("span", pres.displaySummary, "worker-log-msg");
    host._logTime = timeEl;
    host._logTag = tagEl;
    host._logMsg = msgEl;
    if (pres.timeText) row.replaceChildren(timeEl, tagEl, msgEl);
    else row.replaceChildren(tagEl, msgEl);
    return row;
  }
  if (pres.timeText) {
    if (host._logTime.textContent !== pres.timeText) host._logTime.textContent = pres.timeText;
    if (!host._logTime.parentElement && !host._logTime.parentNode) {
      if (typeof row.insertBefore === "function") row.insertBefore(host._logTime, host._logTag);
      else row.replaceChildren(host._logTime, host._logTag, host._logMsg);
    }
  } else if (host._logTime.parentElement || host._logTime.parentNode) {
    host._logTime.remove();
  }
  if (host._logTag.textContent !== tagText) host._logTag.textContent = tagText;
  if (host._logMsg.textContent !== pres.displaySummary) host._logMsg.textContent = pres.displaySummary;
  return row;
}

/**
 * Creates a single management/Web log row for a merged action or raw entry.
 * @param {WorkerActionItem | WorkerLogEntry} entry
 * @param {boolean | {turnState?: string, hasMoreForward?: boolean}} [opts]
 */
export function createLogRow(entry, opts = {}) {
  const stateOpts = typeof opts === "object" && opts ? opts : {};
  return patchLogRow(node("div", null, "worker-log-row"), entry, stateOpts);
}

export function isPinnedToBottom(el) {
  if (!el) return false;
  return (el.scrollHeight - el.scrollTop - el.clientHeight) <= 24;
}

function formatLogsHeading(d) {
  const count = ensureActionLog(d).size();
  const suffix = d.logsHasMore ? `${count}+` : String(count);
  return `${t("web.workers.logs_heading")} · ${suffix}`;
}

function makeLogMoreButton(id, d, loadMoreLogs) {
  const btn = node("button", t("web.workers.load_more_logs"), "secondary worker-load-more-logs");
  btn.type = "button";
  btn.disabled = Boolean(d.logsLoading);
  btn.addEventListener("click", () => loadMoreLogs(id));
  return btn;
}

function insertRowAt(box, row, refRow) {
  if (!refRow) { box.append(row); return; }
  if (typeof box.insertBefore === "function") { box.insertBefore(row, refRow); return; }
  const siblings = [...box.children].filter(el => el !== row);
  const idx = siblings.indexOf(refRow);
  if (idx < 0) { box.append(row); return; }
  siblings.splice(idx, 0, row);
  box.replaceChildren(...siblings);
}

/**
 * @param {string} id
 * @param {any} d
 * @param {any} trn
 * @param {(turnID: string) => void} loadMoreLogs
 * @param {any} [existingView]
 * @param {number} [localeRev]
 */
export function buildTurnLogs(id, d, trn, loadMoreLogs, existingView = null, localeRev = 0) {
  const turnState = trn?.state || d.turn?.state || "";
  const harnessID = trn?.harness_id || d.turn?.harness_id || "";
  if (existingView?.logsDetails) {
    existingView.logsDetails.open = d.logsOpen ?? !TERMINAL_STATES.has(turnState);
    syncLogsInPlace(id, existingView, d, loadMoreLogs, {turnState, harnessID, localeRev, force: true});
    return existingView;
  }

  const model = ensureActionLog(d);
  const items = model.items();
  const stateOpts = {turnState, hasMoreForward: Boolean(d.logsHasMore), harnessID};
  const logs = node("details", null, "worker-turn-logs");
  logs.open = d.logsOpen ?? !TERMINAL_STATES.has(turnState);
  logs.addEventListener("toggle", () => { d.logsOpen = logs.open; });
  const logSummary = node("summary", formatLogsHeading(d));
  logs.append(logSummary);
  let logEmpty = null;
  let logBox = null;
  /** @type {Map<string, HTMLElement>} */
  const logRowMap = new Map();
  /** @type {Map<string, number>} */
  const logItemRevs = new Map();
  if (!items.length) {
    logEmpty = node("p", t("web.workers.logs_empty"), "worker-meta-line");
    logs.append(logEmpty);
  } else {
    logBox = node("div", null, "worker-logs-box");
    for (const item of items) {
      const row = createLogRow(item, stateOpts);
      logRowMap.set(item.key, row);
      logItemRevs.set(item.key, item.rev);
      logBox.append(row);
    }
    logs.append(logBox);
  }
  let logMoreBtn = null;
  if (d.logsHasMore) {
    logMoreBtn = makeLogMoreButton(id, d, loadMoreLogs);
    logs.append(logMoreBtn);
  }
  return {
    logsDetails: logs,
    logEmpty,
    logBox,
    logSummary,
    logMoreBtn,
    logRowMap,
    logItemRevs,
    logCount: items.length,
    logRenderedRev: d.logRev || 0,
    logRenderedPhase: actionPresentationPhase(turnState, Boolean(d.logsHasMore)),
    logRenderedLocaleRev: localeRev,
  };
}

export function syncLogsInPlace(id, v, d, loadMoreLogs, opts = {}) {
  const model = ensureActionLog(d);
  const turnState = opts.turnState ?? d.turn?.state ?? "";
  const harnessID = opts.harnessID ?? d.turn?.harness_id ?? "";
  const hasMoreForward = Boolean(d.logsHasMore);
  const localeRev = opts.localeRev ?? v.logRenderedLocaleRev ?? 0;
  const nextPhase = actionPresentationPhase(turnState, hasMoreForward);
  const localeChanged = Boolean(opts.force) || localeRev !== v.logRenderedLocaleRev;
  const phaseChanged = nextPhase !== v.logRenderedPhase;
  const nextRev = d.logRev || 0;
  const rowsChanged = localeChanged
    || phaseChanged
    || nextRev !== v.logRenderedRev
    || model.size() !== (v.logCount || 0);
  const stateOpts = {turnState, hasMoreForward, harnessID};

  if (rowsChanged) {
    const items = model.items();
    if (items.length && !v.logBox && v.logsDetails) {
      if (v.logEmpty) {
        removeChildNode(v.logsDetails, v.logEmpty);
        v.logEmpty = null;
      }
      v.logBox = node("div", null, "worker-logs-box");
      if (v.logMoreBtn) insertRowAt(v.logsDetails, v.logBox, v.logMoreBtn);
      else v.logsDetails.append(v.logBox);
    } else if (!items.length && v.logEmpty && localeChanged) {
      v.logEmpty.textContent = t("web.workers.logs_empty");
    }

    if (v.logBox && items.length) {
      if (!v.logRowMap) v.logRowMap = new Map();
      if (!v.logItemRevs) v.logItemRevs = new Map();
      const pinned = isPinnedToBottom(v.logBox);
      const prevTop = v.logBox.scrollTop;
      let domMutated = false;

      for (let i = 0; i < items.length; i++) {
        const item = items[i];
        let row = v.logRowMap.get(item.key);
        if (!row) {
          row = createLogRow(item, stateOpts);
          v.logRowMap.set(item.key, row);
          v.logItemRevs.set(item.key, item.rev);
          const refRow = v.logBox.children[i] || null;
          insertRowAt(v.logBox, row, refRow);
          domMutated = true;
        } else {
          const needPatch = localeChanged
            || v.logItemRevs.get(item.key) !== item.rev
            || (phaseChanged && isActiveActionStatus(item.rawStatus));
          if (needPatch) {
            patchLogRow(row, item, stateOpts);
            v.logItemRevs.set(item.key, item.rev);
            domMutated = true;
          }
          if (v.logBox.children[i] !== row) {
            const refRow = v.logBox.children[i] || null;
            insertRowAt(v.logBox, row, refRow);
            domMutated = true;
          }
        }
      }
      v.logCount = items.length;
      if (domMutated) {
        if (pinned) v.logBox.scrollTop = v.logBox.scrollHeight;
        else v.logBox.scrollTop = prevTop;
      }
    }
    v.logRenderedRev = nextRev;
    v.logRenderedPhase = nextPhase;
    v.logRenderedLocaleRev = localeRev;
  }

  if (v.logSummary) {
    const heading = formatLogsHeading(d);
    if (v.logSummary.textContent !== heading) v.logSummary.textContent = heading;
  }
  if (d.logsHasMore) {
    if (!v.logMoreBtn && v.logsDetails) {
      v.logMoreBtn = makeLogMoreButton(id, d, loadMoreLogs);
      v.logsDetails.append(v.logMoreBtn);
    } else if (v.logMoreBtn) {
      const label = t("web.workers.load_more_logs");
      if (v.logMoreBtn.textContent !== label) v.logMoreBtn.textContent = label;
      v.logMoreBtn.disabled = Boolean(d.logsLoading);
    }
  } else if (v.logMoreBtn) {
    removeChildNode(v.logsDetails, v.logMoreBtn);
    v.logMoreBtn = null;
  }
}
