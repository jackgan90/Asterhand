import test from "node:test";
import assert from "node:assert/strict";
import {
  computeVisibleRequestIDs,
  createActionReconciler,
  createDirectoryState,
  createPanelOperationID,
  createTurnStreamState,
  harnessDisplayName,
  mergeTurnsHeadPage,
  mergeTurnsOlderPage,
  panelCanRespond,
  panelComposerState,
} from "../web/desktop-panel-state.mjs";

const workerEntry = (id, turnID, state = "running", extra = {}) => ({
  worker: {
    worker_id: id,
    workspace_root: "F:/Asterhand",
    alias: id,
    harness_id: "antigravity",
    access_mode: "read_only",
    state: "idle",
    supports_steer: true,
    ...extra,
  },
  latest: {turn_id: turnID, turn_seq: 1, state},
});

test("createPanelOperationID produces valid timestamped hex IDs and harnessDisplayName maps known targets", () => {
  const id = createPanelOperationID(() => 1700000000000, buf => {
    buf.fill(0xab);
    return buf;
  });
  assert.equal(id, "1700000000000_" + "ab".repeat(16));
  assert.equal(harnessDisplayName("antigravity"), "AGY");
  assert.equal(harnessDisplayName("codex"), "Codex");
  assert.equal(harnessDisplayName("claude-code"), "Claude Code");
  assert.equal(harnessDisplayName("deepseek-harness"), "DeepSeek");
  assert.equal(harnessDisplayName("custom"), "custom");
  assert.equal(harnessDisplayName(""), "");
});

test("createDirectoryState resolves initial dispatch once, preserves selection across pagination, and tracks unread", () => {
  const dir = createDirectoryState();
  dir.recordUpdate({worker_id: "b", turn_id: "b2"});
  assert.equal(dir.targetWorkerID(), "b");

  // First load honors matching initial dispatch ("b") and marks "a" unread.
  const selected = dir.applyRows([workerEntry("a", "a2", "running"), workerEntry("b", "b2", "running")], {
    nextCursor: "b", loadedPages: 2,
  });
  assert.equal(selected, "b");
  assert.equal(dir.pages(), 2);
  assert.equal(dir.current()?.unread, false);
  assert.equal(dir.entries().find(e => e.worker.worker_id === "a")?.unread, true);
  assert.equal(dir.hasActive(), true);

  // Stale replay notification after initial selection must not override user choice.
  dir.select("a");
  assert.equal(dir.current()?.unread, false);
  dir.recordUpdate({worker_id: "b", turn_id: "b2"});
  const afterReplay = dir.applyRows([
    workerEntry("c", "c1", "completed"),
    workerEntry("a", "a2", "completed"),
    workerEntry("b", "b2", "completed"),
  ], {loadedPages: 3});
  assert.equal(afterReplay, "a");
  assert.equal(dir.pages(), 3);
  assert.equal(dir.entries().find(e => e.worker.worker_id === "c")?.unread, true);
  assert.equal(dir.hasActive(), false);
});

test("mergeTurnsHeadPage preserves overlap tail and resets cleanly when panel missed over one page", () => {
  const turn = n => ({turn_id: `t${n}`, turn_seq: n, state: "completed"});
  const initial = mergeTurnsHeadPage({
    existing: [],
    incoming: [turn(4), turn(3)],
    incomingHasMore: true,
    existingHasMore: false,
    earliest: "",
  });
  assert.equal(initial.reset, false);
  assert.deepEqual(initial.items.map(t => t.turn_id), ["t4", "t3"]);
  assert.equal(initial.earliest, "t3");
  assert.equal(initial.hasMore, true);

  // Load older page (t2, t1).
  const older = mergeTurnsOlderPage({
    existing: initial.items,
    incoming: [turn(2), turn(1)],
    incomingHasMore: false,
  });
  assert.deepEqual(older.items.map(t => t.turn_id), ["t4", "t3", "t2", "t1"]);
  assert.equal(older.earliest, "t1");
  assert.equal(older.hasMore, false);

  // New head overlaps with t4 -> keeps t2/t1 tail and preserves existingHasMore=false.
  const overlapping = mergeTurnsHeadPage({
    existing: older.items,
    incoming: [turn(5), turn(4)],
    incomingHasMore: true,
    existingHasMore: older.hasMore,
    earliest: older.earliest,
  });
  assert.equal(overlapping.reset, false);
  assert.deepEqual(overlapping.items.map(t => t.turn_id), ["t5", "t4", "t3", "t2", "t1"]);
  assert.equal(overlapping.earliest, "t1");
  assert.equal(overlapping.hasMore, false);

  // Panel hidden while turns t6..t24 occurred: new head [t24, t23] has zero overlap!
  // Must reset to the fresh head page so no silent hole appears and "Load older" works.
  const gapReset = mergeTurnsHeadPage({
    existing: overlapping.items,
    incoming: [turn(24), turn(23)],
    incomingHasMore: true,
    existingHasMore: false,
    earliest: "t1",
  });
  assert.equal(gapReset.reset, true);
  assert.deepEqual(gapReset.items.map(t => t.turn_id), ["t24", "t23"]);
  assert.equal(gapReset.earliest, "t23");
  assert.equal(gapReset.hasMore, true);
});

test("createTurnStreamState links commentaries by item_id, filters final_answer, and flags gaps", () => {
  const stream = createTurnStreamState();
  assert.deepEqual(stream.nextLogRequest(false), {tail: true, before_seq: 0});

  // Tail page arrives before commentary text for item c1.
  const first = stream.applyLogPage({
    earlier_before_seq: 2,
    entries: [
      {seq: 2, kind: "commentary", item_id: "c1", summary: "short summary"},
      {seq: 3, kind: "command", summary: "go test", tool_status: "completed", exit_code: 0},
      {seq: 4, kind: "item", phase: "final_answer", summary: "ignored duplicate final"},
    ],
  });
  assert.equal(first.tail, true);
  assert.equal(first.earlierBeforeSeq, 2);
  assert.equal(first.renderable.length, 2);
  assert.equal(stream.lastSeq, 4);
  assert.equal(stream.isPreviewConfirmed("running", "c1"), true);
  assert.equal(stream.isPreviewConfirmed("running", "c2"), false);

  // Commentary seq 2 arrives (skipping seq 1 -> gap flagged) and upgrades c1 summary in place.
  const merged = stream.mergeActivity({
    commentaries: [{seq: 2, item_id: "c1", text: "Full **commentary** text"}],
  });
  assert.equal(merged.hasGap, true);
  assert.equal(merged.updated.length, 1);
  assert.equal(merged.updated[0].itemID, "c1");
  assert.equal(stream.commentSeq, 2);

  // Forward poll respects has_more.
  assert.deepEqual(stream.nextLogRequest(false), {after_seq: 4});
  const forward = stream.applyLogPage({
    has_more: true,
    entries: [{seq: 5, kind: "tool", summary: "read file"}],
  });
  assert.equal(forward.tail, false);
  assert.equal(forward.hasMoreForward, true);
  assert.equal(stream.isPreviewConfirmed("completed", "c2"), true);
});

test("createActionReconciler isolates lost responses per worker and clears drafts only on completion", () => {
  const rec = createActionReconciler();
  const req = {action: "steer", turn_id: "t1", operation_id: "op1", text: "focus"};
  rec.begin("w1", req);
  assert.equal(rec.isLocked("w1"), true);
  assert.equal(rec.isLocked("w2"), false);

  // Transient unknown error keeps worker locked for reconciliation.
  const unknown = rec.finish("w1", {error: {code: "result_unknown"}});
  assert.equal(unknown.resolved, false);
  assert.equal(rec.isLocked("w1"), true);

  // Checking receipt returning operation_not_found allows explicit dismiss.
  rec.begin("w1", req);
  rec.finish("w1", {error: {code: "operation_not_found"}, checking: true});
  assert.equal(rec.forWorker("w1")?.missing, true);
  assert.equal(rec.dismiss("w1"), true);
  assert.equal(rec.isLocked("w1"), false);

  // Successful completion resolves and returns turn_id for draft clearing.
  rec.begin("w1", req);
  const done = rec.finish("w1", {result: {status: "completed"}});
  assert.equal(done.resolved, true);
  assert.equal(done.clearDraftTurnID, "t1");
  assert.equal(done.messageKey, "web.desktop_panel.stopped" === done.messageKey ? "bad" : "web.desktop_panel.submitted");
  assert.equal(rec.isLocked("w1"), false);
});

test("panelCanRespond and computeVisibleRequestIDs enforce host AND target approval support", () => {
  const approvalSupported = {turn_id: "t1", request_id: "a1", kind: "approval", can_review: true};
  const approvalUnsupported = {turn_id: "t1", request_id: "a2", kind: "approval", can_review: false};
  const question = {turn_id: "t1", request_id: "q1", kind: "input", questions: [{id: "f", question: "File?"}]};
  const secretQuestion = {turn_id: "t1", request_id: "q2", kind: "input", questions: [{id: "s", is_secret: true}]};

  // Host supports forms: supported approval ok, unsupported target approval NOT ok.
  assert.equal(panelCanRespond(approvalSupported, "t1", true), true);
  assert.equal(panelCanRespond(approvalUnsupported, "t1", true), false);
  assert.equal(panelCanRespond(approvalSupported, "t1", false), false);
  assert.equal(panelCanRespond(question, "t1", false), true);
  assert.equal(panelCanRespond(secretQuestion, "t1", true), false);

  const detail = {
    turn: {turn_id: "t1", worker_id: "w1", state: "waiting_approval"},
    activity: {},
    interactions: [approvalSupported, approvalUnsupported, question, secretQuestion],
  };
  const ids = computeVisibleRequestIDs({
    detail,
    turnID: "t1",
    visible: true,
    locked: false,
    hostReviewAvailable: true,
    isShowing: () => true,
  });
  assert.deepEqual(ids, ["a1", "q1"]);

  // Hidden panel never reports visible requests.
  assert.deepEqual(computeVisibleRequestIDs({
    detail,
    turnID: "t1",
    visible: false,
    locked: false,
    hostReviewAvailable: true,
    isShowing: () => true,
  }), []);
});

test("panelComposerState disables mid-turn steering and shows guidance when worker.supports_steer is false", () => {
  const runningTarget = {turn_id: "t1", worker_id: "w1", state: "running"};
  const deepseekWorker = {
    worker_id: "w1", workspace_root: "F:/Asterhand", harness_id: "deepseek-harness",
    access_mode: "read_only", state: "running", supports_steer: false,
  };
  const noSteer = panelComposerState({target: runningTarget, worker: deepseekWorker, draft: null, locked: false, busy: false});
  assert.equal(noSteer.hidden, false);
  assert.equal(noSteer.canStop, true);
  assert.equal(noSteer.canEdit, false);
  assert.equal(noSteer.showNoSteerHint, true);

  // Once completed, follow-up send works even when supports_steer is false.
  const doneTarget = {turn_id: "t1", worker_id: "w1", state: "completed"};
  const followup = panelComposerState({target: doneTarget, worker: deepseekWorker, draft: null, locked: false, busy: false});
  assert.equal(followup.hidden, false);
  assert.equal(followup.canStop, false);
  assert.equal(followup.canEdit, true);
  assert.equal(followup.showNoSteerHint, false);
  assert.equal(followup.placeholderKey, "web.desktop_panel.next");
  assert.equal(followup.submitKey, "web.desktop_panel.ask");
});
