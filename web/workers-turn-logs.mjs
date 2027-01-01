import {node, removeChildNode} from "./sharedweb/ui.mjs";
import {t} from "./sharedweb/i18n.mjs";
import {TERMINAL_STATES, formatLogTime, turnStateLabel} from "./sharedweb/workers-timeline-format.mjs";

export function readTurnLogs(api, id, afterSeq) {
  const cursor = afterSeq === undefined ? "" : `&after_seq=${afterSeq}`;
  return api(`/api/workers/logs?turn_id=${encodeURIComponent(id)}${cursor}`);
}

export function appendLogs(d, incoming, hasMoreLogs) {
  const wasEmpty = d.logs.length === 0;
  for (const entry of Array.isArray(incoming) ? incoming : []) {
    if ((entry.seq || 0) > d.lastSeq) {
      d.logs.push(entry);
      d.lastSeq = entry.seq;
    }
  }
  d.logsHasMore = Boolean(hasMoreLogs);
  if (wasEmpty && d.logs.length > 0) d.bodyRev++;
}

export function createLogRow(entry, showToolMeta = false) {
  const row = node("div", null, "worker-log-row");
  const ts = formatLogTime(entry.timestamp);
  let tag = entry.phase && entry.phase !== entry.kind ? `${entry.kind}/${entry.phase}` : (entry.kind || "");
  if (showToolMeta) {
    const parts = [tag];
    if (entry.tool_status) parts.push(turnStateLabel(entry.tool_status));
    if (Number.isInteger(entry.exit_code)) parts.push(t("web.workers.log_exit", {code: String(entry.exit_code)}));
    tag = parts.filter(Boolean).join(" · ");
  }
  if (ts) row.append(node("span", ts, "worker-log-time"));
  row.append(node("span", tag, "worker-log-tag"), node("span", entry.summary || "", "worker-log-msg"));
  return row;
}

export function isPinnedToBottom(el) {
  if (!el) return false;
  return (el.scrollHeight - el.scrollTop - el.clientHeight) <= 24;
}

function formatLogsHeading(d) {
  const suffix = d.logsHasMore ? `${d.logs.length}+` : String(d.logs.length);
  return `${t("web.workers.logs_heading")} · ${suffix}`;
}

function makeLogMoreButton(id, d, loadMoreLogs) {
  const btn = node("button", t("web.workers.load_more_logs"), "secondary worker-load-more-logs");
  btn.type = "button";
  btn.disabled = Boolean(d.logsLoading);
  btn.addEventListener("click", () => loadMoreLogs(id));
  return btn;
}

export function buildTurnLogs(id, d, trn, loadMoreLogs) {
  const logs = node("details", null, "worker-turn-logs");
  logs.open = d.logsOpen ?? !TERMINAL_STATES.has(trn.state);
  logs.addEventListener("toggle", () => { d.logsOpen = logs.open; });
  const logSummary = node("summary", formatLogsHeading(d));
  logs.append(logSummary);
  let logBox = null;
  const showToolMeta = (trn?.harness_id || d.turn?.harness_id) === "codex";
  if (!d.logs.length) {
    logs.append(node("p", t("web.workers.logs_empty"), "worker-meta-line"));
  } else {
    logBox = node("div", null, "worker-logs-box");
    for (const entry of d.logs) logBox.append(createLogRow(entry, showToolMeta));
    logs.append(logBox);
  }
  let logMoreBtn = null;
  if (d.logsHasMore) {
    logMoreBtn = makeLogMoreButton(id, d, loadMoreLogs);
    logs.append(logMoreBtn);
  }
  return {logsDetails: logs, logBox, logSummary, logMoreBtn};
}

export function syncLogsInPlace(id, v, d, loadMoreLogs) {
  if (v.logBox && d.logs.length > v.logCount) {
    const showToolMeta = d.turn?.harness_id === "codex";
    const pinned = isPinnedToBottom(v.logBox);
    const prevTop = v.logBox.scrollTop;
    for (let i = v.logCount; i < d.logs.length; i++) v.logBox.append(createLogRow(d.logs[i], showToolMeta));
    v.logCount = d.logs.length;
    if (pinned) v.logBox.scrollTop = v.logBox.scrollHeight;
    else v.logBox.scrollTop = prevTop;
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
      v.logMoreBtn.disabled = Boolean(d.logsLoading);
    }
  } else if (v.logMoreBtn) {
    removeChildNode(v.logsDetails, v.logMoreBtn);
    v.logMoreBtn = null;
  }
}
