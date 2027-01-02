import {node} from "../sharedweb/ui.mjs";
import {t} from "../sharedweb/i18n.mjs";
import {renderWorkerMarkdownBlock} from "../sharedweb/workers-markdown.mjs";
import {TERMINAL_STATES, formatDuration, formatTurnTime, stateTone, turnStateLabel} from "../sharedweb/workers-timeline-format.mjs";
import {applyTextContinuation, createTextPageState, resolveTextPageNoticeKey} from "../sharedweb/workers-text-page.mjs";
import {createPreviewSyncState, createTurnStreamState, harnessDisplayName} from "./desktop-panel-state.mjs";
import {createAdaptiveTextStreamer} from "./desktop-panel-stream.mjs";
import {actionPresentationPhase} from "../sharedweb/workers-action-log.mjs";
import {createTimelineBlockManager, renderInlineEvent} from "./desktop-panel-events.mjs";
import {applyScrollHandoff, captureHorizontalScroll, createPanelMarkdown, restoreHorizontalScroll} from "./desktop-panel-markdown.mjs";

const MAX_PREVIEW_CATCHUP_STEPS = 8;

/**
 * @typedef {import("../../types/workers.d.ts").PanelActivity} PanelActivity
 * @typedef {import("../../types/workers.d.ts").PanelCommentary} PanelCommentary
 * @typedef {import("../../types/workers.d.ts").PanelDetailView} PanelDetailView
 * @typedef {import("../../types/workers.d.ts").PanelTurnView} PanelTurnView
 * @typedef {import("../../types/workers.d.ts").WorkerActionItem} WorkerActionItem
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
 * @param {(body: HTMLElement, page: WorkerTextPageState, claimed: Set<string>) => void} [onLoaded]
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
      const preservedScroll = !prompt && page ? captureHorizontalScroll(body) : [];
      if (!page) {
        page = createTextPageState(res);
        if (page && !page.text && page.partialOutput) {
          page.text = page.partialOutput;
          page.isFallbackPreview = true;
        }
      } else {
        applyTextContinuation(page, res);
      }
      /** @type {Set<string>} */
      const claimed = new Set();
      if (page?.text) {
        body.replaceChildren(renderWorkerMarkdownBlock(page.text, "", hooks.copyOptions));
        if (preservedScroll.length) restoreHorizontalScroll(body, preservedScroll, claimed, {allowPrefixGrowth: true});
      }
      renderMeta();
      if (page) onLoaded?.(body, page, claimed);
      if (pinned) hooks.scrolling.jump();
    } finally {
      loading = more.disabled = false;
    }
  }
  more.onclick = () => { void load().catch(hooks.error); };
  return {section, load, relocalize: renderMeta};
}

/**
 * Log & commentary view for a single turn, backed by the pure stream reducer.
 * Keeps `commentary` and `steer` inline while folding consecutive logical
 * actions behind a default-collapsed "Actions" disclosure row.
 * @param {string} turnID
 * @param {Record<string, any>} hooks
 * @param {() => string} [getHarnessID]
 */
function panelEvents(turnID, hooks, getHarnessID = () => "") {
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
  let turnState = "";
  let hasMoreForward = false;
  let renderedPhase = actionPresentationPhase(turnState, hasMoreForward);
  const stateOpts = () => ({turnState, hasMoreForward, harnessID: getHarnessID() || ""});
  const makeInlineRow = (entry, commentary) => renderInlineEvent(entry, commentary, hooks.copyOptions);
  const timeline = createTimelineBlockManager(list, summaryRows, makeInlineRow);

  /** @param {string[] | null | undefined} ids */
  function syncAnswerItemIDs(ids) {
    const added = stream.syncAnswerItemIDs(ids);
    if (!added.length) return;
    const drop = new Set(added);
    for (const id of drop) summaryRows.delete(id);
    timeline.removeAnswerItems(drop, stateOpts());
  }

  /** @param {PanelActivity | null | undefined} activity */
  function merge(activity) {
    const {updated, hasGap} = stream.mergeActivity(activity);
    if (hasGap) gap.hidden = false;
    for (const {itemID, commentary} of updated) {
      const old = summaryRows.get(itemID);
      if (!old) continue;
      const replacement = makeInlineRow(old.entry, commentary);
      old.row.replaceWith(replacement);
      const slot = timeline.blocks.find(b => b.kind === "row" && b.row === old.row);
      if (slot && slot.kind === "row") { slot.row = replacement; slot.commentary = commentary; }
      summaryRows.delete(itemID);
    }
  }

  async function load(earlier = false, follow = false) {
    const page = await hooks.read({action: "logs", turn_id: turnID, ...stream.nextLogRequest(earlier)});
    if (hooks.disposed()) return false;
    const applied = stream.applyLogPage(page, {earlier});
    const pinned = follow && (applied.tail || applied.renderable.length > 0) && hooks.scrolling.nearEnd();
    const mutated = timeline.applyEntries(applied.renderable, stateOpts());
    if (applied.tail) more.hidden = !applied.earlierBeforeSeq;
    if (pinned && (applied.tail || mutated)) hooks.scrolling.jump();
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

  /**
   * @param {string} nextTurnState
   * @param {boolean} [nextHasMoreForward]
   */
  function setTurnState(nextTurnState, nextHasMoreForward = hasMoreForward) {
    const nextState = String(nextTurnState || "");
    const nextMore = Boolean(nextHasMoreForward);
    const nextPhase = actionPresentationPhase(nextState, nextMore);
    turnState = nextState;
    hasMoreForward = nextMore;
    if (nextPhase === renderedPhase) return;
    renderedPhase = nextPhase;
    timeline.refreshAll(stateOpts(), false);
  }

  function relocalize() {
    timeline.refreshAll(stateOpts(), true);
  }

  return {
    area, syncAnswerItemIDs, load, merge, finish, setTurnState, relocalize,
    get seq() { return stream.commentSeq; },
    confirmed: (state, id) => stream.isPreviewConfirmed(state, id),
    isConfirmedNonAnswerCommentary: id => stream.isConfirmedNonAnswerCommentary(id),
    isLaterMultiBlockAnswer: id => stream.isLaterMultiBlockAnswer(id),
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

  let lastHasText = false, lastID = "", lastHarness = "", lastTruncated = false, hasMore = false, streaming = false;
  let settingTarget = false;
  /** @type {{id: string, raw: string, items: Array<{selector: string, index: number, scrollLeft: number, snippet: string}>} | null} */
  let pendingHandoff = null;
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

  function clear(preserveHandoff = false) {
    if (!preserveHandoff) pendingHandoff = null;
    streaming = hasMore = lastHasText = lastTruncated = false;
    lastID = "";
    root.hidden = body.hidden = truncated.hidden = true;
    markdown.prepare("", "", false);
    setTarget("", "");
  }

  /**
   * @param {PanelTurnView} turn
   * @param {{id: string, text: string, hasMore: boolean, truncated: boolean} | null | undefined} previewState
   * @param {boolean} [discardHandoff]
   */
  function render(turn, previewState, discardHandoff = false) {
    const text = previewState?.text || "";
    const harness = harnessDisplayName(turn.harness_id || hooks.harnessID?.());
    const active = turn.state === "running" || turn.state === "prepared";
    const nonTerminal = !TERMINAL_STATES.has(turn.state || "");
    hasMore = Boolean(nonTerminal && previewState?.hasMore);
    if (discardHandoff) pendingHandoff = null;
    if (!text) {
      // Preserve a bounded scroll handoff if the server cleared the live preview
      // right before committing TurnCompleted (e.g. ACP final_answer -> VCS snapshot).
      if (!discardHandoff && lastHasText) {
        const snap = markdown.captureScrollHandoff();
        if (snap) pendingHandoff = {...snap, id: lastID};
      }
      if (!active) {
        const keepHasMore = hasMore;
        clear(Boolean(pendingHandoff));
        hasMore = keepHasMore;
        return;
      }
      root.hidden = false;
      lastHasText = lastTruncated = false;
      lastID = "";
      lastHarness = harness;
      markdown.prepare("", "", false);
      updateHeading();
      setTarget("", "");
      streaming = false;
      body.hidden = truncated.hidden = true;
      return;
    }
    pendingHandoff = null;
    root.hidden = false;
    lastHasText = true;
    lastHarness = harness;
    lastTruncated = Boolean(!hasMore && previewState?.truncated);
    const id = previewState?.id || "";
    lastID = id;
    const next = markdown.prepare(text, id, lastTruncated);
    updateHeading();
    const res = setTarget(next.text, id, next);
    streaming = Boolean(res.grew || res.active || next.pending);
    if (!res.active) {
      truncated.hidden = !lastTruncated;
    }
  }

  return {
    root,
    render,
    finish() {
      const liveSnap = markdown.captureScrollHandoff();
      const handoff = liveSnap ? {...liveSnap, id: lastID} : pendingHandoff;
      clear(false);
      return handoff;
    },
    relocalize() { updateHeading(); markdown.relocalize(); },
    setVisible: next => streamer.setVisible(next),
    snap: () => streamer.snap(),
    dispose() { pendingHandoff = null; streamer.dispose(); },
    get streaming() { return streaming || streamer.isAnimating() || hasMore; },
  };
}

/**
 * Runs up to MAX_PREVIEW_CATCHUP_STEPS incremental detail reads within a
 * single refresh pass when the server signals preview_has_more, coalescing
 * rendering until the batch settles, loses forward progress, hides, fails, or ends.
 */
async function catchUpIncrementalPreview({
  id, turn, previewState, prevCursor, deliveredChunk, follow,
  hooks, logs, previewSync, canContinue, applyFrame,
}) {
  let currentTurn = turn;
  let state = previewState;
  let lastCursor = prevCursor;
  let hadChunk = deliveredChunk;
  let sawCommentary = false;
  for (let step = 0; step < MAX_PREVIEW_CATCHUP_STEPS; step++) {
    if (TERMINAL_STATES.has(currentTurn.state) || !canContinue() || !state.hasMore || !hadChunk ||
        !state.cursor || state.cursor === lastCursor) {
      break;
    }
    const reqCursor = state.cursor;
    let next;
    try {
      next = await hooks.read({
        action: "detail",
        turn_id: id,
        after_commentary_seq: logs.seq,
        ...previewSync.nextRequest(true),
      });
    } catch (error) {
      return {turn: currentTurn, previewState: state, sawCommentary, becameTerminal: false, error};
    }
    if (!canContinue()) break;
    currentTurn = next.turn;
    applyFrame(next, follow);
    if (next.activity?.commentaries?.length) sawCommentary = true;
    if (TERMINAL_STATES.has(currentTurn.state)) {
      return {turn: currentTurn, previewState: state, sawCommentary, becameTerminal: true, error: null};
    }
    lastCursor = reqCursor;
    hadChunk = Boolean(next.activity?.preview);
    state = previewSync.apply(next.activity, logs.confirmed(currentTurn.state, next.activity?.preview_id), true);
  }
  return {turn: currentTurn, previewState: state, sawCommentary, becameTerminal: false, error: null};
}

/**
 * Coordinates preview-to-answer horizontal scroll handoff across paginated
 * result loads, retiring the live preview on first answer load.
 */
function createAnswerScrollHandoff(liveView, previewSync, shouldDiscardHandoff) {
  let captured = false;
  /** @type {{raw: string, items: Array<{selector: string, index: number, scrollLeft: number, snippet: string}>} | null} */
  let handoff = null;
  return {
    get captured() { return captured; },
    onLoaded(body, page, claimed) {
      if (!captured) {
        captured = true;
        const cand = liveView.finish();
        previewSync.reset();
        handoff = cand && !(cand.id && shouldDiscardHandoff(cand.id)) ? cand : null;
      }
      if (handoff) {
        handoff = applyScrollHandoff(handoff, body, page.text, {
          complete: page.complete,
          expired: page.expired,
          claimed,
        });
      }
    },
  };
}

/**
 * Drains remaining forward log pages and finalizes a terminal turn row.
 */
async function finalizeTerminalTurn({turn, more, follow, root, hooks, logs, previewSync, liveView}) {
  for (let extra = 0; more && extra < 20 && root.open && !hooks.disposed(); extra++) {
    more = await logs.load(false, follow);
  }
  if (hooks.disposed()) return false;
  const atEndBeforeFinalize = follow && root.open && hooks.scrolling.nearEnd();
  logs.setTurnState(turn.state, more);
  previewSync.reset();
  liveView.render(turn, previewSync.snapshot(), true);
  if (atEndBeforeFinalize) hooks.scrolling.jump();
  if (root.open) await logs.finish(turn.latest_commentary_seq, follow);
  return root.open && !more;
}

/**
 * Executes one refresh cycle for an expanded turn: initial detail read,
 * log/prompt/answer loading, bounded incremental preview catch-up, and
 * error-resilient rendering of any already-committed preview chunks.
 */
async function runPanelTurnRefresh({
  id, follow, root, hooks, logs, prompt, answer, previewSync, liveView, handoff,
  isVisible, applyDetailFrame, onDone,
}) {
  const incremental = Boolean(hooks.supportsIncrementalPreview?.());
  const prevCursor = previewSync.cursor;
  const next = await hooks.read({
    action: "detail", turn_id: id, after_commentary_seq: logs.seq, ...previewSync.nextRequest(incremental),
  });
  if (hooks.disposed()) return;
  const terminal = applyDetailFrame(next, follow);
  let [more] = await Promise.all([logs.load(false, follow), prompt.load(follow), terminal && answer.load(follow)]);
  if (hooks.disposed()) return;
  if (terminal) {
    onDone(await finalizeTerminalTurn({turn: next.turn, more, follow, root, hooks, logs, previewSync, liveView}));
    return;
  }
  let currentTurn = next.turn;
  let confirmed = logs.confirmed(currentTurn.state, next.activity?.preview_id);
  let previewState = previewSync.apply(next.activity, confirmed, incremental);
  let catchUpError = null;
  if (incremental && previewState.hasMore && root.open && isVisible()) {
    const caught = await catchUpIncrementalPreview({
      id, turn: currentTurn, previewState, prevCursor, deliveredChunk: Boolean(next.activity?.preview), follow,
      hooks, logs, previewSync, applyFrame: applyDetailFrame,
      canContinue: () => root.open && isVisible() && !hooks.disposed() && Boolean(hooks.supportsIncrementalPreview?.()),
    });
    if (hooks.disposed()) return;
    currentTurn = caught.turn;
    previewState = caught.previewState;
    catchUpError = caught.error;
    if (caught.becameTerminal) {
      const [termMore] = await Promise.all([logs.load(false, follow), answer.load(follow)]);
      if (hooks.disposed()) return;
      onDone(await finalizeTerminalTurn({turn: currentTurn, more: termMore, follow, root, hooks, logs, previewSync, liveView}));
      return;
    }
    if (caught.sawCommentary && !catchUpError && root.open && isVisible()) {
      try {
        more = await logs.load(false, follow);
        if (hooks.disposed()) return;
        confirmed = logs.confirmed(currentTurn.state, previewState.id);
        if (confirmed) previewState = previewSync.apply(null, true, incremental);
      } catch (error) {
        catchUpError = error;
      }
    }
  }
  if (!handoff.captured) {
    const atEndBeforeFinalize = follow && root.open && hooks.scrolling.nearEnd();
    logs.setTurnState(currentTurn.state, more);
    liveView.render(currentTurn, previewState, false);
    if (atEndBeforeFinalize) hooks.scrolling.jump();
  }
  if (catchUpError) throw catchUpError;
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
  const logs = panelEvents(id, hooks, () => detail?.turn?.harness_id || hooks.harnessID?.() || "");
  const liveView = panelLiveView(hooks), issue = node("p", null, "issue");
  const previewSync = createPreviewSyncState();
  const handoff = createAnswerScrollHandoff(
    liveView,
    previewSync,
    segID => logs.isConfirmedNonAnswerCommentary(segID) || logs.isLaterMultiBlockAnswer(segID),
  );
  // Retire the preview with the answer, even if log pagination stalls or fails.
  const prompt = panelText(id, "prompt", hooks);
  const answer = panelText(id, "answer", hooks, handoff.onLoaded);
  const vcs = disclosure("web.workers.vcs_heading", "vcs"), snapshots = node("div");
  vcs.append(snapshots);
  issue.hidden = vcs.hidden = true;
  root.append(title, prompt.section, logs.area, liveView.root, answer.section, issue, vcs);

  let reading = false, done = false, opened = false, isVisible = true, snapKey = "";
  /** @type {PanelDetailView | undefined} */
  let detail;

  /** @param {WorkerTurnListItem} summary */
  function update(summary) {
    item = summary;
    title.dataset.tone = stateTone(summary.state || "");
    stamp.textContent = [
      turnStateLabel(summary.state || ""), summary.service_tier,
      formatDuration(summary.elapsed_seconds), formatTurnTime(summary.started_at),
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

  function applyDetailFrame(next, follow) {
    const pinned = follow && hooks.scrolling.nearEnd();
    const turn = next.turn;
    detail = next;
    const terminal = TERMINAL_STATES.has(turn.state);
    if (!opened) logs.area.open = !terminal;
    opened = true;
    update({...item, state: turn.state, service_tier: turn.service_tier ?? item.service_tier, elapsed_seconds: turn.elapsed_seconds ?? item.elapsed_seconds});
    hooks.onDetail(id, next);
    logs.setTurnState(turn.state, true);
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
    return terminal;
  }

  async function refresh(follow = true) {
    if (!root.open || reading || done || hooks.disposed()) return;
    reading = true;
    try {
      await runPanelTurnRefresh({
        id, follow, root, hooks, logs, prompt, answer, previewSync, liveView, handoff,
        isVisible: () => isVisible, applyDetailFrame, onDone: nextDone => { done = nextDone; },
      });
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
    root, refresh, update, relocalize,
    setVisible(next) { isVisible = Boolean(next); liveView.setVisible(isVisible); },
    dispose: () => liveView.dispose(),
    get streaming() { return liveView.streaming; },
    get done() { return done; },
    get item() { return item; },
    get detail() { return detail; },
  };
}
