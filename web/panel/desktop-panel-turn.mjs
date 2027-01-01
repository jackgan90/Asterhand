import {node} from "../sharedweb/ui.mjs";
import {t} from "../sharedweb/i18n.mjs";
import {renderWorkerMarkdownBlock} from "../sharedweb/workers-markdown.mjs";
import {TERMINAL_STATES, formatDuration, formatLogTime, formatTurnTime, stateTone, turnStateLabel} from "../sharedweb/workers-timeline-format.mjs";
import {applyTextContinuation, createTextPageState, resolveTextPageNoticeKey} from "../sharedweb/workers-text-page.mjs";
import {createTurnStreamState, harnessDisplayName} from "./desktop-panel-state.mjs";
import {createAdaptiveTextStreamer, isToolGroupEntry, summarizeToolGroup} from "./desktop-panel-stream.mjs";
import {createPanelMarkdown} from "./desktop-panel-markdown.mjs";

/**
 * @typedef {import("../../types/workers.d.ts").PanelActivity} PanelActivity
 * @typedef {import("../../types/workers.d.ts").PanelCommentary} PanelCommentary
 * @typedef {import("../../types/workers.d.ts").PanelDetailView} PanelDetailView
 * @typedef {import("../../types/workers.d.ts").PanelTurnView} PanelTurnView
 * @typedef {import("../../types/workers.d.ts").WorkerLogEntry} WorkerLogEntry
 * @typedef {import("../../types/workers.d.ts").WorkerTextPageState} WorkerTextPageState
 * @typedef {import("../../types/workers.d.ts").WorkerTurnListItem} WorkerTurnListItem
 * @typedef {import("../../types/workers.d.ts").WorkerVCSSnapshot} WorkerVCSSnapshot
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
 * @param {(body: HTMLElement, text: string) => void} [onLoaded]
 */
function panelText(turnID, part, hooks, onLoaded) {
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
      if (page) onLoaded?.(body, page.text);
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
 * Collapsible container for a consecutive run of non-commentary tool-call log
 * entries. Collapsed by default; preserves open state across incremental polls
 * and runtime locale switches.
 */
function createToolGroup() {
  const details = /** @type {HTMLDetailsElement} */ (node("details", null, "tool-group"));
  const summary = node("summary", null, "tool-group-summary");
  const caret = node("span", null, "tool-group-caret");
  caret.setAttribute("aria-hidden", "true");
  const label = node("span", null, "tool-group-label");
  summary.append(caret, label);
  const body = node("div", null, "tool-group-body");
  details.append(summary, body);
  /** @type {Array<{row: HTMLElement, entry: WorkerLogEntry}>} */
  const items = [];

  function syncTooltip() {
    summary.title = t(details.open ? "web.desktop_panel.tool_group_collapse" : "web.desktop_panel.tool_group_expand");
  }

  /** @param {boolean} terminal */
  function refresh(terminal) {
    const meta = summarizeToolGroup(items.map(x => x.entry), {terminal});
    if (meta.tone) details.dataset.tone = meta.tone;
    else delete details.dataset.tone;
    const text = t(meta.key, meta.args);
    if (label.textContent !== text) label.textContent = text;
    syncTooltip();
  }

  /**
   * @param {HTMLElement} row
   * @param {WorkerLogEntry} entry
   */
  function appendItem(row, entry) {
    items.push({row, entry});
    body.append(row);
  }

  /** @param {Array<{row: HTMLElement, entry: WorkerLogEntry}>} incoming */
  function prependItems(incoming) {
    if (!incoming.length) return;
    const frag = document.createDocumentFragment();
    for (const item of incoming) frag.append(item.row);
    body.prepend(frag);
    items.unshift(...incoming);
  }

  /**
   * @param {(entry: WorkerLogEntry) => HTMLElement} renderRow
   * @param {boolean} terminal
   */
  function relocalize(renderRow, terminal) {
    for (const item of items) {
      const next = renderRow(item.entry);
      item.row.replaceWith(next);
      item.row = next;
    }
    refresh(terminal);
  }

  details.ontoggle = syncTooltip;
  syncTooltip();
  return {details, body, items, appendItem, prependItems, refresh, relocalize};
}

/**
 * Merges consecutive tool-call groups after an inline row between them is pruned.
 * @param {Array<{kind: "row", row: HTMLElement, entry: WorkerLogEntry, commentary?: PanelCommentary} | {kind: "group", group: ReturnType<typeof createToolGroup>}>} blocks
 * @param {boolean} terminal
 */
function mergeAdjacentToolGroups(blocks, terminal) {
  for (let i = 1; i < blocks.length; ) {
    const prev = blocks[i - 1], curr = blocks[i];
    if (prev.kind === "group" && curr.kind === "group") {
      if (curr.group.details.open) prev.group.details.open = true;
      for (const item of curr.group.items) prev.group.appendItem(item.row, item.entry);
      curr.group.details.remove();
      blocks.splice(i, 1);
      prev.group.refresh(terminal);
    } else {
      i++;
    }
  }
}

/**
 * Appends new log entries into the ordered timeline block list, coalescing
 * consecutive tool calls into collapsible groups.
 * @param {HTMLElement} list
 * @param {Array<{kind: "row", row: HTMLElement, entry: WorkerLogEntry, commentary?: PanelCommentary} | {kind: "group", group: ReturnType<typeof createToolGroup>}>} blocks
 * @param {Map<string, {row: HTMLElement, entry: WorkerLogEntry}>} summaryRows
 * @param {Array<{entry: WorkerLogEntry, commentary: PanelCommentary | undefined}>} entries
 * @param {(entry: WorkerLogEntry, commentary?: PanelCommentary) => HTMLElement} makeRow
 * @param {boolean} terminal
 */
function appendEventBlocks(list, blocks, summaryRows, entries, makeRow, terminal) {
  /** @type {Set<ReturnType<typeof createToolGroup>>} */
  const dirty = new Set();
  const frag = document.createDocumentFragment();
  for (const {entry, commentary} of entries) {
    const row = makeRow(entry, commentary);
    if (isToolGroupEntry(entry)) {
      const last = blocks.at(-1);
      if (last && last.kind === "group") {
        last.group.appendItem(row, entry);
        dirty.add(last.group);
      } else {
        const group = createToolGroup();
        group.appendItem(row, entry);
        blocks.push({kind: "group", group});
        frag.append(group.details);
        dirty.add(group);
      }
    } else {
      if (entry.kind === "commentary" && !commentary && entry.item_id) {
        summaryRows.set(entry.item_id, {row, entry});
      }
      blocks.push({kind: "row", row, entry, commentary});
      frag.append(row);
    }
  }
  for (const group of dirty) group.refresh(terminal);
  if (frag.childElementCount) list.append(frag);
}

/**
 * Prepends older log entries before existing timeline blocks, merging across
 * the boundary when both sides are tool groups.
 * @param {HTMLElement} list
 * @param {Array<{kind: "row", row: HTMLElement, entry: WorkerLogEntry, commentary?: PanelCommentary} | {kind: "group", group: ReturnType<typeof createToolGroup>}>} blocks
 * @param {Map<string, {row: HTMLElement, entry: WorkerLogEntry}>} summaryRows
 * @param {Array<{entry: WorkerLogEntry, commentary: PanelCommentary | undefined}>} entries
 * @param {(entry: WorkerLogEntry, commentary?: PanelCommentary) => HTMLElement} makeRow
 * @param {boolean} terminal
 */
function prependEventBlocks(list, blocks, summaryRows, entries, makeRow, terminal) {
  /** @type {typeof blocks} */
  const incoming = [];
  for (const {entry, commentary} of entries) {
    const row = makeRow(entry, commentary);
    if (isToolGroupEntry(entry)) {
      const last = incoming.at(-1);
      if (last && last.kind === "group") last.group.appendItem(row, entry);
      else {
        const group = createToolGroup();
        group.appendItem(row, entry);
        incoming.push({kind: "group", group});
      }
    } else {
      if (entry.kind === "commentary" && !commentary && entry.item_id) {
        summaryRows.set(entry.item_id, {row, entry});
      }
      incoming.push({kind: "row", row, entry, commentary});
    }
  }
  const lastIncoming = incoming.at(-1);
  const firstExisting = blocks[0];
  if (lastIncoming?.kind === "group" && firstExisting?.kind === "group") {
    firstExisting.group.prependItems(lastIncoming.group.items);
    firstExisting.group.refresh(terminal);
    incoming.pop();
  }
  if (!incoming.length) return;
  const frag = document.createDocumentFragment();
  for (const block of incoming) {
    if (block.kind === "group") {
      block.group.refresh(terminal);
      frag.append(block.group.details);
    } else {
      frag.append(block.row);
    }
  }
  list.prepend(frag);
  blocks.unshift(...incoming);
}

/**
 * Log & commentary view for a single turn, backed by the pure stream reducer.
 * Keeps `commentary` and `steer` inline while folding consecutive tool calls
 * behind a default-collapsed disclosure row.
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
  /** @type {Array<{kind: "row", row: HTMLElement, entry: WorkerLogEntry, commentary?: PanelCommentary} | {kind: "group", group: ReturnType<typeof createToolGroup>}>} */
  const blocks = [];
  let terminal = false;
  const makeRow = (entry, commentary) => renderEvent(entry, commentary, hooks.copyOptions);

  /** @param {string[] | null | undefined} ids */
  function syncAnswerItemIDs(ids) {
    const added = stream.syncAnswerItemIDs(ids);
    if (!added.length) return;
    const drop = new Set(added);
    for (const id of drop) summaryRows.delete(id);
    let removed = false;
    for (let i = blocks.length - 1; i >= 0; i--) {
      const block = blocks[i];
      if (block.kind === "row" && block.entry.item_id && drop.has(block.entry.item_id)) {
        block.row.remove();
        blocks.splice(i, 1);
        removed = true;
      }
    }
    if (removed) mergeAdjacentToolGroups(blocks, terminal);
  }

  /** @param {PanelActivity | null | undefined} activity */
  function merge(activity) {
    const {updated, hasGap} = stream.mergeActivity(activity);
    if (hasGap) gap.hidden = false;
    for (const {itemID, commentary} of updated) {
      const old = summaryRows.get(itemID);
      if (!old) continue;
      const replacement = makeRow(old.entry, commentary);
      old.row.replaceWith(replacement);
      const slot = blocks.find(b => b.kind === "row" && b.row === old.row);
      if (slot && slot.kind === "row") { slot.row = replacement; slot.commentary = commentary; }
      summaryRows.delete(itemID);
    }
  }

  async function load(earlier = false, follow = false) {
    const page = await hooks.read({action: "logs", turn_id: turnID, ...stream.nextLogRequest(earlier)});
    if (hooks.disposed()) return false;
    const applied = stream.applyLogPage(page, {earlier});
    const pinned = follow && (applied.tail || applied.renderable.length > 0) && hooks.scrolling.nearEnd();
    if (earlier) prependEventBlocks(list, blocks, summaryRows, applied.renderable, makeRow, terminal);
    else appendEventBlocks(list, blocks, summaryRows, applied.renderable, makeRow, terminal);
    if (applied.tail) more.hidden = !applied.earlierBeforeSeq;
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

  function setTerminal(nextTerminal) {
    const flag = Boolean(nextTerminal);
    if (terminal === flag) return;
    terminal = flag;
    for (const block of blocks) if (block.kind === "group") block.group.refresh(terminal);
  }

  function relocalize() {
    for (const block of blocks) {
      if (block.kind === "group") { block.group.relocalize(entry => makeRow(entry), terminal); continue; }
      const next = makeRow(block.entry, block.commentary);
      block.row.replaceWith(next);
      if (block.entry.item_id && summaryRows.has(block.entry.item_id)) {
        summaryRows.set(block.entry.item_id, {row: next, entry: block.entry});
      }
      block.row = next;
    }
  }

  return {
    area, syncAnswerItemIDs, load, merge, finish, setTerminal, relocalize,
    get seq() { return stream.commentSeq; },
    confirmed: (state, id) => stream.isPreviewConfirmed(state, id),
  };
}

/**
 * Persistent live-activity status and adaptive streaming preview view.
 * Updates labels in place so CSS dot animations never reset on polls.
 * @param {Record<string, any>} hooks
 */
function panelLiveView(hooks) {
  const win = hooks.win || window;
  const root = node("div", null, "live");
  const head = node("small", null, "live-head");
  const label = node("span");
  const dots = node("span", null, "live-dots");
  dots.setAttribute("aria-hidden", "true");
  for (let i = 0; i < 3; i++) dots.append(node("span", "."));
  head.append(label, dots);
  const body = node("div", null, "live-body md-body worker-rich-block");
  const markdown = createPanelMarkdown(body, hooks.copyOptions);
  const truncated = node("small", t("web.desktop_panel.truncated"));
  truncated.dataset.i18n = "web.desktop_panel.truncated";
  root.append(head, body, truncated);
  root.hidden = body.hidden = truncated.hidden = true;

  let lastHasText = false, lastHarness = "", lastTruncated = false, streaming = false;
  let settingTarget = false;
  const streamer = createAdaptiveTextStreamer({
    now: () => (typeof win.performance?.now === "function" ? win.performance.now() : Date.now()),
    requestFrame: typeof win.requestAnimationFrame === "function" ? cb => win.requestAnimationFrame(cb) : null,
    cancelFrame: typeof win.cancelAnimationFrame === "function" ? id => win.cancelAnimationFrame(id) : null,
    prefersReducedMotion: () => Boolean(win.matchMedia?.("(prefers-reduced-motion: reduce)")?.matches),
    onRender(visibleText, done) {
      // Synchronous updates already use the position sampled before refresh.
      // Sampling a half-cleared segment here would spuriously resume following.
      const pinned = !settingTarget && hooks.scrolling.nearEnd();
      markdown.reveal(visibleText.length);
      truncated.hidden = !(done && lastTruncated);
      if (done) streaming = false;
      if (pinned) hooks.scrolling.jump();
    },
  });

  function setTarget(text, id, options = {}) {
    settingTarget = true;
    try { return streamer.setTarget(text, id, options); }
    finally { settingTarget = false; }
  }

  function updateHeading() {
    const text = lastHasText
      ? t("web.desktop_panel.preview")
      : (lastHarness ? t("web.desktop_panel.waiting", {harness: lastHarness}) : t("web.desktop_panel.waiting_generic"));
    if (label.textContent !== text) label.textContent = text;
    const truncText = t("web.desktop_panel.truncated");
    if (truncated.textContent !== truncText) truncated.textContent = truncText;
  }

  function clear() {
    streaming = lastHasText = lastTruncated = false;
    root.hidden = body.hidden = truncated.hidden = true;
    markdown.prepare("", "", false);
    setTarget("", "");
  }

  /**
   * @param {PanelTurnView} turn
   * @param {PanelActivity | null | undefined} activity
   * @param {boolean} confirmed
   */
  function render(turn, activity, confirmed) {
    const text = confirmed ? "" : (activity?.preview || "");
    const harness = harnessDisplayName(turn.harness_id || hooks.harnessID?.());
    const active = turn.state === "running" || turn.state === "prepared";
    if (!text && !active) return clear();
    root.hidden = false;
    lastHasText = Boolean(text);
    lastHarness = harness;
    lastTruncated = Boolean(text && activity?.preview_truncated);
    const id = activity?.preview_id || "";
    const next = markdown.prepare(text, id, lastTruncated);
    updateHeading();
    const res = setTarget(next.text, id, next);
    streaming = Boolean(text && (res.grew || res.active || next.pending));
    if (!text) {
      body.hidden = truncated.hidden = true;
    } else if (!res.active) {
      truncated.hidden = !lastTruncated;
    }
  }

  return {
    root,
    render,
    finish(result, text) { markdown.transferScroll(result, text); clear(); },
    relocalize() { updateHeading(); markdown.relocalize(); },
    setVisible: next => streamer.setVisible(next),
    snap: () => streamer.snap(),
    dispose: () => streamer.dispose(),
    get streaming() { return streaming || streamer.isAnimating(); },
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
  const logs = panelEvents(id, hooks), liveView = panelLiveView(hooks), issue = node("p", null, "issue");
  // Retire the preview with the answer, even if log pagination stalls or fails.
  const prompt = panelText(id, "prompt", hooks), answer = panelText(id, "answer", hooks, liveView.finish);
  const vcs = disclosure("web.workers.vcs_heading", "vcs"), snapshots = node("div");
  vcs.append(snapshots);
  issue.hidden = vcs.hidden = true;
  root.append(title, prompt.section, logs.area, liveView.root, answer.section, issue, vcs);

  let reading = false, done = false, opened = false, snapKey = "";
  /** @type {PanelDetailView | undefined} */
  let detail;

  /** @param {WorkerTurnListItem} summary */
  function update(summary) {
    item = summary;
    title.dataset.tone = stateTone(summary.state || "");
    stamp.textContent = [
      turnStateLabel(summary.state || ""),
      summary.service_tier,
      formatDuration(summary.elapsed_seconds),
      formatTurnTime(summary.started_at),
    ].filter(Boolean).join(" · ");
    if (!summary.prompt_preview) {
      preview.textContent = t("web.workers.turn_no_prompt_preview");
      preview.title = preview.textContent || "";
    }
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
      update({...item, state: turn.state, service_tier: turn.service_tier ?? item.service_tier, elapsed_seconds: turn.elapsed_seconds ?? item.elapsed_seconds});
      hooks.onDetail(id, next);
      logs.setTerminal(terminal);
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
      liveView.render(turn, next.activity, logs.confirmed(turn.state, next.activity?.preview_id));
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
      liveView.relocalize();
    }
  }

  update(item);
  root.ontoggle = () => {
    if (root.open) void refresh(!root.nextElementSibling).catch(hooks.error);
    else liveView.snap();
  };
  return {
    root,
    refresh,
    update,
    relocalize,
    setVisible: next => liveView.setVisible(next),
    dispose: () => liveView.dispose(),
    get streaming() { return liveView.streaming; },
    get done() { return done; },
    get item() { return item; },
    get detail() { return detail; },
  };
}
