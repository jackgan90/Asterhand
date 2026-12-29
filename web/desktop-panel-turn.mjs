import {node} from "./ui.mjs";
import {t} from "./i18n.mjs";
import {renderWorkerMarkdownBlock} from "./workers-markdown.mjs";
import {TERMINAL_STATES, formatDuration, formatLogTime, formatTurnTime, stateTone, turnStateLabel} from "./workers-timeline-format.mjs";
import {applyTextContinuation, createTextPageState, resolveTextPageNoticeKey} from "./workers-text-page.mjs";
import {createTurnStreamState, harnessDisplayName} from "./desktop-panel-state.mjs";

/**
 * @typedef {import("../types/workers.d.ts").PanelActivity} PanelActivity
 * @typedef {import("../types/workers.d.ts").PanelCommentary} PanelCommentary
 * @typedef {import("../types/workers.d.ts").PanelDetailView} PanelDetailView
 * @typedef {import("../types/workers.d.ts").PanelTurnView} PanelTurnView
 * @typedef {import("../types/workers.d.ts").WorkerLogEntry} WorkerLogEntry
 * @typedef {import("../types/workers.d.ts").WorkerTextPageState} WorkerTextPageState
 * @typedef {import("../types/workers.d.ts").WorkerTurnListItem} WorkerTurnListItem
 * @typedef {import("../types/workers.d.ts").WorkerVCSSnapshot} WorkerVCSSnapshot
 */

/**
 * @param {string} key
 * @param {string} className
 * @returns {HTMLDetailsElement}
 */
function disclosure(key, className) {
  const section = /** @type {HTMLDetailsElement} */ (node("details", null, className));
  const summary = node("summary", t(key));
  summary.dataset.i18n = key;
  section.append(summary);
  return section;
}

/**
 * @param {WorkerVCSSnapshot} snap
 * @param {string} key
 */
function snapshotBlock(snap, key) {
  const group = node("div");
  group.append(node("strong", t(key)));
  if (snap.vcs === "none") {
    group.append(node("p", t("web.workers.vcs_none")));
    return group;
  }
  const info = [snap.branch, snap.head_commit, t("web.workers.vcs_counts", {
    staged: String(snap.staged_count || 0),
    unstaged: String(snap.unstaged_count || 0),
    untracked: String(snap.untracked_count || 0),
  })].filter(Boolean);
  group.append(node("p", info.join(" · ")));
  if (key === "web.desktop_panel.before") {
    group.append(node("small", t(snap.dirty_baseline ? "web.workers.vcs_dirty_baseline" : "web.workers.vcs_clean_baseline")));
  }
  if (snap.changed_files?.length) group.append(node("pre", snap.changed_files.join("\n")));
  if (snap.changed_count_lower_bound || (snap.changed_count || 0) > (snap.changed_files?.length || 0)) {
    group.append(node("small", t("web.desktop_panel.truncated")));
  }
  return group;
}

/**
 * @param {HTMLElement} container
 * @param {PanelTurnView} turn
 */
function showWorktree(container, turn) {
  const before = turn.baseline_vcs, after = turn.after_vcs;
  container.hidden = !before && !after;
  container.replaceChildren();
  if (container.hidden) return;
  if (before) container.append(snapshotBlock(before, "web.desktop_panel.before"));
  if (after) container.append(snapshotBlock(after, "web.desktop_panel.after"));
  if (after?.external_changes_possible || before?.external_changes_possible) {
    container.append(node("small", t("web.workers.vcs_external_note")));
  }
}

/**
 * @param {string} turnID
 * @param {"prompt" | "answer"} part
 * @param {Record<string, any>} hooks
 */
function panelText(turnID, part, hooks) {
  const prompt = part === "prompt";
  const section = prompt ? disclosure("web.workers.prompt_heading", "request") : node("section", null, "result");
  const label = node("h4"), body = node("div"), warning = node("p", null, "muted");
  const more = /** @type {HTMLButtonElement} */ (node("button"));
  more.type = "button";
  more.dataset.i18n = "web.workers.load_rest";
  more.textContent = t(more.dataset.i18n);
  more.hidden = true;
  if (!prompt) section.append(label);
  section.append(body, warning, more);
  section.hidden = true;
  /** @type {WorkerTextPageState | null} */
  let page = null;
  let loading = false;

  function renderMeta() {
    if (!page) return;
    more.hidden = page.complete || !page.nextCursor;
    more.textContent = t("web.workers.load_rest");
    const key = page.partial ? "web.workers.partial_heading" : "web.workers.answer_heading";
    label.dataset.i18n = key;
    label.textContent = t(key);
    const reason = resolveTextPageNoticeKey(page, part, "web.desktop_panel.truncated");
    warning.hidden = !reason;
    if (reason) warning.textContent = t(reason);
    section.hidden = !page.text && !reason && more.hidden;
  }

  async function load(follow = false) {
    if (loading || (page && (page.complete || !page.nextCursor))) return;
    loading = more.disabled = true;
    try {
      const res = await hooks.read({action: "result", part, turn_id: turnID, cursor: page?.nextCursor || ""});
      if (hooks.disposed()) return;
      const pinned = follow && hooks.scrolling.nearEnd();
      if (!page) {
        page = createTextPageState(res);
        if (page && !page.text && page.partialOutput) {
          page.text = page.partialOutput;
          page.isFallbackPreview = true;
        }
      } else {
        applyTextContinuation(page, res);
      }
      if (page?.text) body.replaceChildren(renderWorkerMarkdownBlock(page.text, "", hooks.copyOptions));
      renderMeta();
      if (pinned) hooks.scrolling.jump();
    } finally {
      loading = more.disabled = false;
    }
  }
  more.onclick = () => { void load().catch(hooks.error); };
  return {section, load, relocalize: renderMeta};
}

/**
 * @param {WorkerLogEntry} entry
 * @param {PanelCommentary | undefined} commentary
 * @param {Record<string, any>} copyOptions
 */
function renderEvent(entry, commentary, copyOptions) {
  const row = node("div", null, "event");
  row.dataset.seq = String(entry.seq);
  const when = node("time", formatLogTime(entry.timestamp));
  if (entry.kind === "commentary") {
    row.classList.add("commentary");
    row.append(node("small", t("web.desktop_panel.commentary")), when,
      renderWorkerMarkdownBlock(commentary?.text || entry.summary || "", "", copyOptions));
    if (commentary?.truncated || (entry.truncated && !commentary)) {
      row.append(node("small", t("web.desktop_panel.truncated")));
    }
  } else {
    const state = entry.tool_status || "";
    row.dataset.tone = state === "failed" || entry.exit_code ? "error" : stateTone(state);
    const tag = node("code", entry.kind || "tool");
    if (state) tag.append(document.createTextNode(" · " + turnStateLabel(state)));
    if (typeof entry.exit_code === "number") {
      tag.append(document.createTextNode(" · " + t("web.desktop_panel.exit", {code: String(entry.exit_code)})));
    }
    row.append(tag, when, node("pre", entry.summary || ""));
  }
  return row;
}

/**
 * Log & commentary view for a single turn, backed by the pure stream reducer.
 * @param {string} turnID
 * @param {Record<string, any>} hooks
 */
function panelEvents(turnID, hooks) {
  const stream = createTurnStreamState();
  const area = disclosure("web.workers.logs_heading", "events");
  const list = node("div");
  const more = /** @type {HTMLButtonElement} */ (node("button", t("web.desktop_panel.more_logs")));
  more.type = "button";
  more.dataset.i18n = "web.desktop_panel.more_logs";
  more.hidden = true;
  const gap = node("p", t("web.desktop_panel.gap"), "muted");
  gap.dataset.i18n = "web.desktop_panel.gap";
  gap.hidden = true;
  area.append(more, gap, list);

  /** @type {Map<string, {row: HTMLElement, entry: WorkerLogEntry}>} */
  const summaryRows = new Map();
  /** @type {Array<{row: HTMLElement, entry: WorkerLogEntry, commentary?: PanelCommentary}>} */
  const renderedRows = [];

  /** @param {string[] | null | undefined} ids */
  function syncAnswerItemIDs(ids) {
    const added = stream.syncAnswerItemIDs(ids);
    if (!added.length) return;
    const drop = new Set(added);
    for (const id of drop) summaryRows.delete(id);
    for (let i = renderedRows.length - 1; i >= 0; i--) {
      const itemID = renderedRows[i].entry.item_id;
      if (itemID && drop.has(itemID)) {
        renderedRows[i].row.remove();
        renderedRows.splice(i, 1);
      }
    }
  }

  /** @param {PanelActivity | null | undefined} activity */
  function merge(activity) {
    const {updated, hasGap} = stream.mergeActivity(activity);
    if (hasGap) gap.hidden = false;
    for (const {itemID, commentary} of updated) {
      const old = summaryRows.get(itemID);
      if (!old) continue;
      const replacement = renderEvent(old.entry, commentary, hooks.copyOptions);
      old.row.replaceWith(replacement);
      const slot = renderedRows.find(r => r.row === old.row);
      if (slot) {
        slot.row = replacement;
        slot.commentary = commentary;
      }
      summaryRows.delete(itemID);
    }
  }

  async function load(earlier = false, follow = false) {
    const req = stream.nextLogRequest(earlier);
    const page = await hooks.read({action: "logs", turn_id: turnID, ...req});
    if (hooks.disposed()) return false;
    const applied = stream.applyLogPage(page, {earlier});
    const content = document.createDocumentFragment();
    for (const {entry, commentary} of applied.renderable) {
      const row = renderEvent(entry, commentary, hooks.copyOptions);
      if (entry.kind === "commentary" && !commentary && entry.item_id) {
        summaryRows.set(entry.item_id, {row, entry});
      }
      renderedRows.push({row, entry, commentary});
      content.append(row);
    }
    const pinned = follow && (applied.tail || content.childElementCount > 0) && hooks.scrolling.nearEnd();
    if (earlier) list.prepend(content);
    else list.append(content);
    if (applied.tail) {
      more.hidden = !applied.earlierBeforeSeq;
    }
    if (pinned) hooks.scrolling.jump();
    return applied.hasMoreForward;
  }

  more.onclick = async () => {
    more.disabled = true;
    try { await load(true); } catch (error) { hooks.error(error); } finally { more.disabled = false; }
  };

  async function finish(latest, follow) {
    while (stream.commentSeq < (latest || 0) && !hooks.disposed()) {
      const seq = stream.commentSeq;
      const page = await hooks.read({action: "detail", turn_id: turnID, after_commentary_seq: seq});
      if (hooks.disposed()) return;
      const pinned = follow && hooks.scrolling.nearEnd();
      merge(page.activity);
      if (pinned) hooks.scrolling.jump();
      if (seq === stream.commentSeq) break;
    }
    if (stream.markFinalGap()) gap.hidden = false;
  }

  function relocalize() {
    for (const item of renderedRows) {
      const next = renderEvent(item.entry, item.commentary, hooks.copyOptions);
      item.row.replaceWith(next);
      if (item.entry.item_id && summaryRows.has(item.entry.item_id)) {
        summaryRows.set(item.entry.item_id, {row: next, entry: item.entry});
      }
      item.row = next;
    }
  }

  return {
    area,
    syncAnswerItemIDs,
    load,
    merge,
    finish,
    relocalize,
    get seq() { return stream.commentSeq; },
    confirmed: (state, id) => stream.isPreviewConfirmed(state, id),
  };
}

/**
 * Creates a single expandable turn row in the desktop panel timeline.
 * @param {WorkerTurnListItem} item
 * @param {Record<string, any>} hooks
 */
export function createPanelTurn(item, hooks) {
  const id = item.turn_id;
  const root = /** @type {HTMLDetailsElement} */ (node("details", null, "turn"));
  root.dataset.turn = id;
  const title = node("summary"), number = node("span", "#" + (item.turn_seq || "")), stamp = node("time");
  const preview = node("span", item.prompt_preview || t("web.workers.turn_no_prompt_preview"));
  preview.title = preview.textContent || "";
  title.append(number, preview, stamp);
  const prompt = panelText(id, "prompt", hooks), answer = panelText(id, "answer", hooks);
  const logs = panelEvents(id, hooks), live = node("div", null, "live"), issue = node("p", null, "issue");
  const vcs = disclosure("web.workers.vcs_heading", "vcs"), snapshots = node("div");
  vcs.append(snapshots);
  live.hidden = issue.hidden = vcs.hidden = true;
  root.append(title, prompt.section, logs.area, live, answer.section, issue, vcs);

  let reading = false, done = false, opened = false, snapKey = "", previewKey = "";
  /** @type {PanelDetailView | undefined} */
  let detail;

  /** @param {WorkerTurnListItem} summary */
  function update(summary) {
    item = summary;
    title.dataset.tone = stateTone(summary.state || "");
    stamp.textContent = [
      turnStateLabel(summary.state || ""),
      formatDuration(summary.elapsed_seconds),
      formatTurnTime(summary.started_at),
    ].join(" · ");
    if (!summary.prompt_preview) {
      preview.textContent = t("web.workers.turn_no_prompt_preview");
      preview.title = preview.textContent || "";
    }
  }

  /**
   * @param {PanelTurnView} turn
   * @param {PanelActivity | null | undefined} activity
   * @param {boolean} [force]
   */
  function renderActivity(turn, activity, force = false) {
    const text = logs.confirmed(turn.state, activity?.preview_id) ? "" : (activity?.preview || "");
    const harness = harnessDisplayName(turn.harness_id || hooks.harnessID?.());
    const key = JSON.stringify([activity?.preview_id, activity?.preview_revision, text, turn.state, turn.progress, harness]);
    if (!force && previewKey === key) return;
    previewKey = key;
    live.hidden = !text && turn.state !== "running" && turn.state !== "prepared";
    live.replaceChildren();
    if (live.hidden) return;
    const heading = text
      ? t("web.desktop_panel.preview")
      : (harness ? t("web.desktop_panel.waiting", {harness}) : t("web.desktop_panel.waiting_generic"));
    live.append(node("small", heading));
    if (text) live.append(node("div", text));
    if (text && activity?.preview_truncated) live.append(node("small", t("web.desktop_panel.truncated")));
  }

  function renderIssue(turn) {
    issue.textContent = turn.state === "reconciliation_required"
      ? t("web.desktop_panel.reconcile")
      : (turn.error_message || turn.error_code || "");
    issue.hidden = !issue.textContent;
  }

  async function refresh(follow = true) {
    if (!root.open || reading || done || hooks.disposed()) return;
    reading = true;
    try {
      const next = await hooks.read({action: "detail", turn_id: id, after_commentary_seq: logs.seq});
      if (hooks.disposed()) return;
      // Sample scroll position immediately before each synchronous DOM mutation.
      const pinned = follow && hooks.scrolling.nearEnd();
      const turn = next.turn;
      detail = next;
      const terminal = TERMINAL_STATES.has(turn.state);
      if (!opened) logs.area.open = !terminal;
      opened = true;
      update({...item, state: turn.state, elapsed_seconds: turn.elapsed_seconds ?? item.elapsed_seconds});
      hooks.onDetail(id, next);
      logs.syncAnswerItemIDs(turn.answer_item_ids);
      logs.merge(next.activity);
      renderIssue(turn);
      const sig = JSON.stringify([turn.baseline_vcs, turn.after_vcs]);
      if (sig !== snapKey) {
        snapKey = sig;
        showWorktree(snapshots, turn);
        vcs.hidden = snapshots.hidden;
      }
      if (pinned) hooks.scrolling.jump();
      let [more] = await Promise.all([logs.load(false, follow), prompt.load(follow), terminal && answer.load(follow)]);
      if (hooks.disposed()) return;
      // Drain remaining forward log pages on terminal turns so rapid follow-ups
      // do not strand trailing logs in a previous turn.
      if (terminal) {
        for (let extra = 0; more && extra < 20 && root.open && !hooks.disposed(); extra++) {
          more = await logs.load(false, follow);
        }
        if (hooks.disposed()) return;
      }
      const atEnd = follow && root.open && hooks.scrolling.nearEnd();
      renderActivity(turn, next.activity);
      if (atEnd) hooks.scrolling.jump();
      if (terminal && root.open) await logs.finish(turn.latest_commentary_seq, follow);
      done = terminal && root.open && !more;
    } finally {
      reading = false;
    }
  }

  function relocalize() {
    update(item);
    prompt.relocalize();
    answer.relocalize();
    logs.relocalize();
    if (detail?.turn) {
      renderIssue(detail.turn);
      showWorktree(snapshots, detail.turn);
      vcs.hidden = snapshots.hidden;
      renderActivity(detail.turn, detail.activity, true);
    }
  }

  update(item);
  root.ontoggle = () => { if (root.open) void refresh(!root.nextElementSibling).catch(hooks.error); };
  return {
    root,
    refresh,
    update,
    relocalize,
    get done() { return done; },
    get item() { return item; },
    get detail() { return detail; },
  };
}
