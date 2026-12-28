import {node} from "./ui.mjs";
import {t} from "./i18n.mjs";
import {renderWorkerMarkdownBlock} from "./workers-markdown.mjs";
import {TERMINAL_STATES, formatDuration, formatLogTime, formatTurnTime, stateTone, turnStateLabel} from "./workers-timeline-format.mjs";

function disclosure(key, className) {
  const section = node("details", null, className);
  const summary = node("summary", t(key));
  summary.dataset.i18n = key;
  section.append(summary);
  return section;
}

function snapshotBlock(snap, key) {
  const group = node("div");
  group.append(node("strong", t(key)));
  if (snap.vcs === "none") {
    group.append(node("p", t("web.workers.vcs_none")));
    return group;
  }
  const info = [snap.branch, snap.head_commit, t("web.workers.vcs_counts", {
    staged: snap.staged_count, unstaged: snap.unstaged_count, untracked: snap.untracked_count,
  })].filter(Boolean);
  group.append(node("p", info.join(" · ")));
  if (key === "web.codex_panel.before") {
    group.append(node("small", t(snap.dirty_baseline ? "web.workers.vcs_dirty_baseline" : "web.workers.vcs_clean_baseline")));
  }
  if (snap.changed_files?.length) group.append(node("pre", snap.changed_files.join("\n")));
  if (snap.changed_count_lower_bound || snap.changed_count > (snap.changed_files?.length || 0)) {
    group.append(node("small", t("web.codex_panel.truncated")));
  }
  return group;
}

function showWorktree(container, turn) {
  const before = turn.baseline_vcs, after = turn.after_vcs;
  container.hidden = !before && !after;
  container.replaceChildren();
  if (container.hidden) return;
  if (before) container.append(snapshotBlock(before, "web.codex_panel.before"));
  if (after) container.append(snapshotBlock(after, "web.codex_panel.after"));
  if (after?.external_changes_possible || before?.external_changes_possible) {
    container.append(node("small", t("web.workers.vcs_external_note")));
  }
}

function panelText(turnID, part, hooks) {
  const prompt = part === "prompt";
  const section = prompt ? disclosure("web.workers.prompt_heading", "request") : node("section", null, "result");
  const label = node("h4"), body = node("div"), warning = node("p", null, "muted");
  const more = node("button");
  more.dataset.i18n = "web.workers.load_rest";
  more.textContent = t(more.dataset.i18n);
  more.hidden = true;
  if (!prompt) section.append(label);
  section.append(body, warning, more);
  section.hidden = true;
  let text = "", next = "", loading = false, loaded = false;
  async function load(follow = false) {
    if (loading || (loaded && !next)) return;
    loading = more.disabled = true;
    try {
      const page = await hooks.read({action: "result", part, turn_id: turnID, cursor: next});
      if (hooks.disposed()) return;
      const pinned = follow && hooks.scrolling.nearEnd();
      const hadText = Boolean(text);
      loaded = true;
      text += page.text || (!hadText ? page.partial_output : "") || "";
      next = page.expired || page.complete ? "" : (page.next_cursor || "");
      more.hidden = !next;
      const key = page.partial ? "web.workers.partial_heading" : "web.workers.answer_heading";
      label.dataset.i18n = key;
      label.textContent = t(key);
      if (text) body.replaceChildren(renderWorkerMarkdownBlock(text, "", hooks.copyOptions));
      const reason = page.expired ? (hadText ? "web.workers.continuation_expired" :
        prompt ? "web.workers.prompt_expired" : page.partial ? "web.workers.partial_expired" : "web.workers.result_expired")
        : page.result_truncated ? "web.codex_panel.truncated" : "";
      warning.hidden = !reason;
      if (reason) warning.textContent = t(reason);
      section.hidden = !text && !reason && !next;
      if (pinned) hooks.scrolling.jump();
    } finally {
      loading = more.disabled = false;
    }
  }
  more.onclick = () => load().catch(hooks.error);
  return {section, load};
}

function renderEvent(entry, commentary, copyOptions) {
  const row = node("div", null, "event");
  row.dataset.seq = entry.seq;
  const when = node("time", formatLogTime(entry.timestamp));
  if (entry.kind === "commentary") {
    row.classList.add("commentary");
    row.append(node("small", t("web.codex_panel.commentary")), when,
      renderWorkerMarkdownBlock(commentary?.text || entry.summary || "", "", copyOptions));
    if (commentary?.truncated || entry.truncated && !commentary) row.append(node("small", t("web.codex_panel.truncated")));
  } else {
    const state = entry.tool_status;
    row.dataset.tone = state === "failed" || entry.exit_code ? "error" : stateTone(state || "");
    const tag = node("code", entry.kind);
    if (state) tag.append(document.createTextNode(" · " + turnStateLabel(state)));
    if (typeof entry.exit_code === "number") tag.append(document.createTextNode(" · " + t("web.codex_panel.exit", {code: entry.exit_code})));
    row.append(tag, when, node("pre", entry.summary || ""));
  }
  return row;
}

// Use log sequence as the ordering key. A commentary item's id links its
// source text to the retained log summary, independently of either cursor.
function panelEvents(turnID, hooks) {
  const area = disclosure("web.workers.logs_heading", "events");
  const list = node("div"), more = node("button", t("web.codex_panel.more_logs"));
  more.dataset.i18n = "web.codex_panel.more_logs";
  more.hidden = true;
  const gap = node("p", t("web.codex_panel.gap"), "muted");
  gap.hidden = true;
  area.append(more, gap, list);
  const comments = new Map(), summaries = new Map();
  let before = 0, last = 0, commentSeq = 0, initialized = false;
  function merge(activity) {
    for (const item of activity?.commentaries || []) {
      if (item.seq > commentSeq + 1) gap.hidden = false;
      commentSeq = Math.max(commentSeq, item.seq);
      if (!item.item_id) continue;
      comments.set(item.item_id, item);
      const old = summaries.get(item.item_id);
      if (!old) continue;
      old.row.replaceWith(renderEvent(old.entry, item, hooks.copyOptions));
      summaries.delete(item.item_id);
    }
  }
  async function load(earlier = false, follow = false) {
    const tail = !initialized || earlier;
    const page = await hooks.read({action: "logs", turn_id: turnID,
      ...(tail ? {tail: true, before_seq: before} : {after_seq: last})});
    if (hooks.disposed()) return;
    const content = document.createDocumentFragment();
    for (const entry of page.entries || []) {
      if (earlier ? entry.seq >= before : entry.seq <= last) continue;
      last = Math.max(last, entry.seq);
      // ACP emits a short final-answer summary too. Advance the cursor but
      // show the authoritative paginated result just once, below the log.
      if (entry.kind === "item" && entry.phase === "final_answer") continue;
      const commentary = comments.get(entry.item_id);
      const row = renderEvent(entry, commentary, hooks.copyOptions);
      if (entry.kind === "commentary" && !commentary && entry.item_id) summaries.set(entry.item_id, {row, entry});
      content.append(row);
    }
    const pinned = follow && (tail || content.childElementCount) && hooks.scrolling.nearEnd();
    if (earlier) list.prepend(content);
    else list.append(content);
    if (tail) {
      before = page.earlier_before_seq || 0;
      more.hidden = !before;
    }
    initialized = true;
    if (pinned) hooks.scrolling.jump();
    return !tail && page.has_more;
  }
  more.onclick = async () => {
    more.disabled = true;
    try { await load(true); } catch (error) { hooks.error(error); } finally { more.disabled = false; }
  };
  // Commentary and logs have independent page budgets. Finish retained text
  // for a completed turn before stopping its refreshes.
  async function finish(latest, follow) {
    while (commentSeq < latest && !hooks.disposed()) {
      const seq = commentSeq;
      const page = await hooks.read({action: "detail", turn_id: turnID, after_commentary_seq: seq});
      if (hooks.disposed()) return;
      const pinned = follow && hooks.scrolling.nearEnd();
      merge(page.activity);
      if (pinned) hooks.scrolling.jump();
      if (seq === commentSeq) break;
    }
    if (summaries.size) gap.hidden = false;
  }
  return {area, load, merge, finish, get seq() { return commentSeq; },
    confirmed: id => comments.has(id) || summaries.has(id)};
}

export function createPanelTurn(item, hooks) {
  const id = item.turn_id, root = node("details", null, "turn");
  root.dataset.turn = id;
  const title = node("summary"), number = node("span", "#" + item.turn_seq), stamp = node("time");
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
  let detail;
  function update(summary) {
    item = summary;
    title.dataset.tone = stateTone(summary.state);
    stamp.textContent = [turnStateLabel(summary.state), formatDuration(summary.elapsed_seconds),
      formatTurnTime(summary.started_at)].join(" · ");
  }
  function renderActivity(turn, activity) {
    const text = TERMINAL_STATES.has(turn.state) || logs.confirmed(activity?.preview_id) ? "" : activity?.preview || "";
    const key = JSON.stringify([activity?.preview_id, activity?.preview_revision, text, turn.state, turn.progress]);
    if (previewKey === key) return;
    previewKey = key;
    live.hidden = !text && turn.state !== "running" && turn.state !== "prepared";
    live.replaceChildren();
    if (live.hidden) return;
    live.append(node("small", t(text ? "web.codex_panel.preview" : "web.codex_panel.waiting")));
    if (text) live.append(node("div", text));
    if (text && activity?.preview_truncated) live.append(node("small", t("web.codex_panel.truncated")));
  }
  async function refresh(follow = true) {
    if (!root.open || reading || done || hooks.disposed()) return;
    reading = true;
    try {
      const next = await hooks.read({action: "detail", turn_id: id, after_commentary_seq: logs.seq});
      if (hooks.disposed()) return;
      // Each response can arrive after the reader scrolled or clicked Latest.
      // Sample just before each synchronous change, never across a network wait.
      const pinned = follow && hooks.scrolling.nearEnd();
      const turn = next.turn;
      detail = next;
      const terminal = TERMINAL_STATES.has(turn.state);
      if (!opened) logs.area.open = !terminal;
      opened = true;
      update({...item, state: turn.state, elapsed_seconds: turn.elapsed_seconds ?? item.elapsed_seconds});
      hooks.onDetail(id, next);
      logs.merge(next.activity);
      issue.textContent = turn.state === "reconciliation_required" ? t("web.codex_panel.reconcile") :
        turn.error_message || turn.error_code || "";
      issue.hidden = !issue.textContent;
      const sig = JSON.stringify([turn.baseline_vcs, turn.after_vcs]);
      if (sig !== snapKey) {
        snapKey = sig;
        showWorktree(snapshots, turn);
        vcs.hidden = snapshots.hidden;
      }
      if (pinned) hooks.scrolling.jump();
      const [more] = await Promise.all([logs.load(false, follow), prompt.load(follow), terminal && answer.load(follow)]);
      if (hooks.disposed()) return;
      const atEnd = follow && root.open && hooks.scrolling.nearEnd();
      renderActivity(turn, next.activity);
      if (atEnd) hooks.scrolling.jump();
      if (terminal) await logs.finish(turn.latest_commentary_seq, follow);
      done = terminal && !more;
    } finally { reading = false; }
  }
  update(item);
  // Auto-completing the previous turn may push new output down. Manually
  // expanding history, on the other hand, should leave it in view.
  root.ontoggle = () => { if (root.open) void refresh(!root.nextElementSibling).catch(hooks.error); };
  return {root, refresh, update, get item() { return item; }, get detail() { return detail; }};
}
