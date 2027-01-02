import test from "node:test";
import assert from "node:assert/strict";
import {createMCPAppTransport} from "../web/panel/desktop-panel-bridge-mcp.mjs";
import {desktopPanelElements, mountDesktopPanel} from "../web/panel/desktop-panel-app.mjs";
import {createPanelInput} from "../web/panel/desktop-panel-input.mjs";
import {setLocale, t} from "../web/sharedweb/i18n.mjs";
import {
  computeVisibleRequestIDs,
  createActionReconciler,
  createDirectoryState,
  createPanelOperationID,
  createPreviewSyncState,
  createTurnStreamState,
  harnessDisplayName,
  mergeTurnsHeadPage,
  mergeTurnsOlderPage,
  panelCanRespond,
  panelComposerState,
} from "../web/panel/desktop-panel-state.mjs";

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

test("createTurnStreamState filters Codex final_answer, reasoning, and synced answer_item_ids without false gap", () => {
  // Case 1: Live turn receives empty-phase candidate as commentary, then terminal detail syncs answer_item_ids.
  const live = createTurnStreamState();
  const page1 = live.applyLogPage({
    entries: [
      {seq: 1, kind: "reasoning", item_id: "r1", summary: "private reasoning"},
      {seq: 2, kind: "commentary", item_id: "m-empty", summary: "Final answer text"},
      {seq: 3, kind: "final_answer", item_id: "m-final", summary: "Explicit final summary"},
    ],
  });
  assert.deepEqual(page1.renderable.map(r => r.entry.item_id), ["m-empty"]);
  assert.equal(live.lastSeq, 3);
  const removed = live.syncAnswerItemIDs(["m-empty"]);
  assert.deepEqual(removed, ["m-empty"]);
  // Removing m-empty must also clear summaryItemIDs so markFinalGap does not false-positive.
  assert.equal(live.markFinalGap(), false);

  // Case 2: Reopened history syncs answer_item_ids before loading logs -> candidate skipped cleanly.
  const reopened = createTurnStreamState();
  reopened.syncAnswerItemIDs(["m-empty"]);
  const page2 = reopened.applyLogPage({
    entries: [
      {seq: 1, kind: "commentary", item_id: "c-keep", summary: "Working"},
      {seq: 2, kind: "commentary", item_id: "m-empty", summary: "Final answer text"},
      {seq: 3, kind: "reasoning", item_id: "r2", summary: "hidden"},
    ],
  });
  assert.deepEqual(page2.renderable.map(r => r.entry.item_id), ["c-keep"]);
  assert.equal(reopened.lastSeq, 3);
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

test("createMCPAppTransport closes panel on Antigravity disabled MCP App / permission_denied errors without false positives", async () => {
  function runCase(toolName, rpcError) {
    const listeners = [];
    let closedCount = 0;
    const fakeHost = {
      parent: {
        postMessage(msg) {
          if (msg.method === "tools/call") {
            queueMicrotask(() => {
              for (const fn of [...listeners]) {
                fn({source: fakeHost.parent, data: {jsonrpc: "2.0", id: msg.id, error: rpcError}});
              }
            });
          }
        },
      },
      addEventListener(type, fn) { if (type === "message") listeners.push(fn); },
      removeEventListener(type, fn) {
        const idx = listeners.indexOf(fn);
        if (idx >= 0) listeners.splice(idx, 1);
      },
    };
    const transport = createMCPAppTransport({
      getLocale: () => "en-US",
      lostMessage: () => "disconnected",
      onContext() {},
      onUpdate() {},
      onClose() { closedCount++; },
    }, /** @type {any} */ (fakeHost));
    const callPromise = toolName === "panel_read"
      ? transport.read({action: "workers"})
      : transport.write({action: "send", turn_id: "t1", operation_id: "op1", text: "hi"});
    return callPromise.then(
      () => { throw new Error("expected rejection"); },
      () => {
        transport.dispose();
        return closedCount;
      },
    );
  }

  // Antigravity gateway error when panel resource is dynamically disabled (on both read and write).
  const agDisabledErr = {
    code: -32000,
    message: '[permission_denied] permission_denied: mcp server "asterhand" has no enabled MCP App with resource "ui://asterhand/antigravity/panel-v1.html"',
  };
  assert.equal(await runCase("panel_read", agDisabledErr), 1);
  assert.equal(await runCase("panel_action", agDisabledErr), 1);

  // Explicit permission_denied code on panel_read also triggers close.
  assert.equal(await runCase("panel_read", {code: "permission_denied", message: "denied"}), 1);

  // Ordinary write-only forbidden error must NOT close the read-only panel.
  assert.equal(await runCase("panel_action", {code: "forbidden", message: "Write denied for this worker"}), 0);
});

test("mountDesktopPanel hides initial Refreshing state on thread_required error and restores empty state on recovery", async () => {
  const prevDoc = globalThis.document;
  const makeEl = (id = "", tag = "div") => {
    const attrs = new Map();
    const el = {
      id,
      tagName: tag.toUpperCase(),
      className: "",
      textContent: "",
      value: "",
      title: "",
      checked: false,
      hidden: false,
      disabled: false,
      readOnly: false,
      dataset: {},
      style: {
        _props: new Map(),
        colorScheme: "",
        setProperty(k, v) { this._props.set(k, v); },
        removeProperty(k) { this._props.delete(k); },
      },
      children: [],
      options: [],
      childElementCount: 0,
      scrollTop: 0,
      scrollHeight: 0,
      clientHeight: 100,
      append(...nodes) {
        for (const n of nodes) {
          if (typeof n === "string") this.textContent += n;
          else if (n) this.children.push(n);
        }
        this.childElementCount = this.children.length;
      },
      replaceChildren(...nodes) {
        this.children = [];
        this.append(...nodes);
      },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) ?? null; },
      addEventListener() {},
      removeEventListener() {},
      querySelectorAll() { return []; },
      remove() {},
    };
    return el;
  };
  const ids = [
    "brand-name", "project", "model", "worker", "meta", "stats", "state", "elapsed", "pending",
    "questions", "questions-secret", "questions-more", "question-items", "review-outcome",
    "notice", "message", "composer", "no-steer", "scroll", "empty", "filter", "turns", "fault",
    "workers", "draft", "attention", "send", "retry", "stop", "earlier", "others", "refresh",
    "dismiss", "latest",
  ];
  const byId = new Map(ids.map(id => [id, makeEl(id)]));
  byId.get("fault").hidden = true;
  byId.get("empty").textContent = "Refreshing...";
  const fakeDoc = {
    title: "",
    hidden: false,
    documentElement: makeEl("html", "html"),
    body: makeEl("body", "body"),
    getElementById: id => byId.get(id),
    createElement: tag => makeEl("", tag),
    querySelectorAll: () => [],
    addEventListener() {},
    removeEventListener() {},
  };
  const fakeWin = {
    navigator: {language: "en-US"},
    addEventListener() {},
    removeEventListener() {},
  };

  let failThread = true;
  let triggerClose = () => {};
  const fakeTransportFactory = ({onContext, onClose}) => {
    triggerClose = onClose;
    return {
      async connect() { onContext({locale: "en-US"}); },
      dispose() {},
      async read(args) {
        if (args.action === "workers") {
          if (failThread) {
            throw {code: "thread_required", message_key: "err.desktop_panel.thread_required"};
          }
          return {workers: [], host: {id: "antigravity", name: "Antigravity", review_available: false}};
        }
        return {};
      },
      async write() { return {}; },
      async review() { return {status: "pending"}; },
    };
  };

  try {
    globalThis.document = /** @type {any} */ (fakeDoc);
    const dom = desktopPanelElements(/** @type {any} */ (fakeDoc));
    const panel = mountDesktopPanel({
      dom,
      createTransport: fakeTransportFactory,
      doc: /** @type {any} */ (fakeDoc),
      win: /** @type {any} */ (fakeWin),
    });

    // Wait for initial refresh() to complete and hit thread_required.
    await new Promise(r => setTimeout(r, 20));
    assert.equal(dom.fault.hidden, false);
    assert.match(dom.fault.textContent, /originating local conversation/);
    assert.equal(dom.empty.hidden, true, "initial Refreshing placeholder must hide when initial load fails");

    // Once conversation gets an ID, refresh recovers to the normal empty state.
    failThread = false;
    dom.refresh.onclick();
    await new Promise(r => setTimeout(r, 20));
    assert.equal(dom.fault.hidden, true);
    assert.equal(dom.empty.hidden, false);
    assert.match(dom.empty.textContent, /Antigravity/);

    // Disabling the panel closes cleanly and shows localized off state.
    triggerClose();
    assert.equal(fakeDoc.body.children.length, 1);
    assert.match(fakeDoc.body.children[0].textContent, /disabled|no longer authorized/i);
    panel.close();
  } finally {
    globalThis.document = prevDoc;
  }
});

test("createPreviewSyncState handles incremental deltas, empty catch-up, zero-byte budget, resets, and strict legacy isolation", () => {
  const sync = createPreviewSyncState();

  // Legacy mode never emits preview_mode or preview_cursor, and ignores unexpected incremental fields.
  assert.deepEqual(sync.nextRequest(false), {});
  const leg = sync.apply({
    preview_id: "m1",
    preview: "legacy-chunk",
    preview_delta: true,
    preview_cursor: "1:12",
    preview_has_more: true,
    preview_truncated: true,
  }, false, false);
  assert.deepEqual(leg, {id: "m1", text: "legacy-chunk", cursor: "", hasMore: false, truncated: true});
  assert.deepEqual(sync.nextRequest(false), {});

  // Incremental mode starts without cursor and accumulates deltas across chunks.
  sync.reset();
  assert.deepEqual(sync.nextRequest(true), {preview_mode: "incremental"});
  const first = sync.apply({
    preview_id: "m2",
    preview: "你好",
    preview_delta: false,
    preview_cursor: "1:6",
    preview_has_more: true,
    preview_truncated: false,
  }, false, true);
  assert.deepEqual(first, {id: "m2", text: "你好", cursor: "1:6", hasMore: true, truncated: false});
  assert.deepEqual(sync.nextRequest(true), {preview_mode: "incremental", preview_cursor: "1:6"});

  // Zero-byte budget chunk preserves accumulated text, cursor, and hasMore.
  const zeroBudget = sync.apply({
    preview_id: "m2",
    preview: "",
    preview_delta: true,
    preview_cursor: "1:6",
    preview_has_more: true,
    preview_truncated: false,
  }, false, true);
  assert.deepEqual(zeroBudget, {id: "m2", text: "你好", cursor: "1:6", hasMore: true, truncated: false});

  // Continuation appends cleanly; caught-up empty delta preserves buffer.
  const second = sync.apply({
    preview_id: "m2",
    preview: "世界",
    preview_delta: true,
    preview_cursor: "1:12",
    preview_has_more: false,
    preview_truncated: false,
  }, false, true);
  assert.deepEqual(second, {id: "m2", text: "你好世界", cursor: "1:12", hasMore: false, truncated: false});
  const idle = sync.apply({
    preview_id: "m2",
    preview: "",
    preview_delta: true,
    preview_cursor: "1:12",
    preview_has_more: false,
    preview_truncated: false,
  }, false, true);
  assert.deepEqual(idle, {id: "m2", text: "你好世界", cursor: "1:12", hasMore: false, truncated: false});

  // Zero-byte initial reset on segment switch clears old text while retaining new cursor + hasMore.
  const switchZero = sync.apply({
    preview_id: "m2",
    preview: "",
    preview_delta: false,
    preview_cursor: "2:0",
    preview_has_more: true,
    preview_truncated: false,
  }, false, true);
  assert.deepEqual(switchZero, {id: "m2", text: "", cursor: "2:0", hasMore: true, truncated: false});

  // True 2 MiB end truncation flag propagates on terminal chunk.
  const capped = sync.apply({
    preview_id: "m2",
    preview: "tail",
    preview_delta: true,
    preview_cursor: "2:4",
    preview_has_more: false,
    preview_truncated: true,
  }, false, true);
  assert.deepEqual(capped, {id: "m2", text: "tail", cursor: "2:4", hasMore: false, truncated: true});

  // Confirmed commentary or cleared empty snapshot resets cleanly.
  assert.deepEqual(sync.apply({preview_id: "m2", preview: "tail"}, true, true), {
    id: "", text: "", cursor: "", hasMore: false, truncated: false,
  });
});

test("createActionReconciler returns tool_boundary message key for Claude steer and createTurnStreamState guards scroll handoff", () => {
  const rec = createActionReconciler();
  rec.begin("w-cl", {action: "steer", turn_id: "t1", operation_id: "op1"});
  const tb = rec.finish("w-cl", {result: {status: "completed", delivery_mode: "tool_boundary"}});
  assert.deepEqual(tb, {resolved: true, clearDraftTurnID: "t1", messageKey: "web.desktop_panel.submitted_tool_boundary"});

  rec.begin("w-cx", {action: "steer", turn_id: "t2", operation_id: "op2"});
  const rpc = rec.finish("w-cx", {result: {status: "completed", delivery_mode: "rpc"}});
  assert.deepEqual(rpc, {resolved: true, clearDraftTurnID: "t2", messageKey: "web.desktop_panel.submitted"});

  rec.begin("w-cl", {action: "cancel", turn_id: "t1", operation_id: "op3"});
  const stop = rec.finish("w-cl", {result: {status: "completed"}});
  assert.deepEqual(stop, {resolved: true, clearDraftTurnID: "", messageKey: "web.desktop_panel.stopped"});

  const stream = createTurnStreamState();
  stream.mergeActivity({
    commentaries: [
      {seq: 1, item_id: "c-pre", text: "pre-tool"},
      {seq: 2, item_id: "a-0", text: "part 1"},
      {seq: 3, item_id: "a-1", text: "part 2"},
    ],
  });
  stream.applyLogPage({entries: [{seq: 10, kind: "commentary", item_id: "c-summary", summary: "summary-only"}]});
  assert.equal(stream.isConfirmedNonAnswerCommentary("c-pre"), true);
  assert.equal(stream.isConfirmedNonAnswerCommentary("c-summary"), true);
  assert.equal(stream.isConfirmedNonAnswerCommentary("a-0"), true);
  assert.equal(stream.isConfirmedNonAnswerCommentary("unseen"), false);

  stream.syncAnswerItemIDs(["a-0", "a-1"]);
  assert.equal(stream.isConfirmedNonAnswerCommentary("c-pre"), true);
  assert.equal(stream.isConfirmedNonAnswerCommentary("c-summary"), true);
  assert.equal(stream.isConfirmedNonAnswerCommentary("a-0"), false);
  assert.equal(stream.isConfirmedNonAnswerCommentary("a-1"), false);
  assert.equal(stream.isLaterMultiBlockAnswer("a-0"), false);
  assert.equal(stream.isLaterMultiBlockAnswer("a-1"), true);
  assert.equal(stream.isLaterMultiBlockAnswer("c-pre"), false);
});

test("createPanelInput relocalizes tool_boundary steer notice in place and clears activeMessageKey on raw text or turn change", async () => {
  const prevDoc = globalThis.document;
  const makeEl = (tag = "div") => ({
    tagName: tag.toUpperCase(),
    textContent: "",
    value: "",
    placeholder: "",
    hidden: false,
    disabled: false,
    readOnly: false,
    dataset: {},
    children: [],
    setAttribute() {},
    addEventListener() {},
    replaceChildren(...nodes) { this.children = [...nodes]; },
    append(...nodes) { this.children.push(...nodes); },
  });
  const dom = {
    notice: makeEl("div"),
    message: makeEl("output"),
    retry: makeEl("button"),
    dismiss: makeEl("button"),
    composer: makeEl("section"),
    noSteer: makeEl("p"),
    draft: makeEl("textarea"),
    stop: makeEl("button"),
    send: makeEl("button"),
    questions: makeEl("section"),
    questionsSecret: makeEl("p"),
    questionsMore: makeEl("p"),
    questionItems: makeEl("div"),
    reviewOutcome: makeEl("output"),
    pending: makeEl("span"),
  };
  globalThis.document = /** @type {any} */ ({createElement: tag => makeEl(tag)});
  try {
    setLocale("zh-CN");
    const input = createPanelInput(dom, {
      transport: {
        connect: async () => {},
        dispose() {},
        read: async () => ({}),
        write: async () => ({status: "completed", delivery_mode: "tool_boundary"}),
        review: async () => ({status: "pending"}),
      },
      refresh() {},
      visible: () => true,
      disposed: () => false,
      getHost: () => ({id: "codex", name: "Codex", review_available: true}),
    });
    const worker = {worker_id: "w1", harness_id: "claude-code", state: "running", supports_steer: true, workspace_root: "F:/Asterhand", access_mode: "read_only"};
    const turn = {turn_id: "t1", turn_seq: 1, state: "running"};
    input.update(turn, {turn: {...turn, worker_id: "w1", harness_id: "claude-code"}, interactions: []}, worker);
    dom.draft.value = "focus on tests";
    dom.draft.oninput();
    dom.send.onclick();
    await new Promise(r => setImmediate(r));
    assert.equal(dom.notice.hidden, false);
    assert.equal(dom.message.textContent, t("web.desktop_panel.submitted_tool_boundary"));
    assert.match(dom.message.textContent, /工具边界/);

    // Idle renders under the same locale must not rewrite dom.message.textContent (aria-live="polite").
    let textWrites = 0;
    let storedText = dom.message.textContent;
    Object.defineProperty(dom.message, "textContent", {
      get() { return storedText; },
      set(v) { textWrites++; storedText = String(v); },
      configurable: true,
    });
    for (let i = 0; i < 5; i++) input.render();
    assert.equal(textWrites, 0, "idle render must not rewrite identical notice textContent");

    // Runtime locale switch re-localizes the completed notice in place (exactly 1 write).
    setLocale("en-US");
    input.render();
    assert.equal(textWrites, 1);
    assert.equal(dom.message.textContent, t("web.desktop_panel.submitted_tool_boundary"));
    assert.match(dom.message.textContent, /tool boundary/i);

    // Raw text notice clears activeMessageKey so subsequent render() does not clobber it.
    input.message("Copied table");
    setLocale("zh-CN");
    input.render();
    assert.equal(dom.message.textContent, "Copied table");

    // Switching turn clears notice and activeMessageKey cleanly.
    input.update({turn_id: "t2", turn_seq: 2, state: "completed"}, {turn: {turn_id: "t2", worker_id: "w1", harness_id: "claude-code", state: "completed"}, interactions: []}, {...worker, state: "idle"});
    assert.equal(dom.notice.hidden, true);
    assert.equal(dom.message.textContent, "");
  } finally {
    setLocale("en-US");
    globalThis.document = prevDoc;
  }
});

test("createPanelInput updates tool_boundary notice and clears running steer/stop notices on terminal state while keeping follow-up sent", async () => {
  const prevDoc = globalThis.document;
  const makeEl = (tag = "div") => ({
    tagName: tag.toUpperCase(),
    textContent: "",
    value: "",
    placeholder: "",
    hidden: false,
    disabled: false,
    readOnly: false,
    dataset: {},
    children: [],
    setAttribute() {},
    addEventListener() {},
    replaceChildren(...nodes) { this.children = [...nodes]; },
    append(...nodes) { this.children.push(...nodes); },
  });
  const dom = {
    notice: makeEl("div"), message: makeEl("output"), retry: makeEl("button"), dismiss: makeEl("button"),
    composer: makeEl("section"), noSteer: makeEl("p"), draft: makeEl("textarea"), stop: makeEl("button"),
    send: makeEl("button"), questions: makeEl("section"), questionsSecret: makeEl("p"),
    questionsMore: makeEl("p"), questionItems: makeEl("div"), reviewOutcome: makeEl("output"), pending: makeEl("span"),
  };
  globalThis.document = /** @type {any} */ ({createElement: tag => makeEl(tag)});
  let writeResult = {status: "completed", delivery_mode: "tool_boundary"};
  try {
    setLocale("en-US");
    const input = createPanelInput(dom, {
      transport: {
        connect: async () => {},
        dispose() {},
        read: async () => ({}),
        write: async () => writeResult,
        review: async () => ({status: "pending"}),
      },
      refresh() {},
      visible: () => true,
      disposed: () => false,
      getHost: () => ({id: "codex", name: "Codex", review_available: true}),
    });
    const worker = {worker_id: "w1", harness_id: "claude-code", state: "running", supports_steer: true, workspace_root: "F:/Asterhand", access_mode: "read_only"};
    const runningTurn = {turn_id: "t1", turn_seq: 1, state: "running"};
    input.update(runningTurn, {turn: {...runningTurn, worker_id: "w1", harness_id: "claude-code"}, interactions: []}, worker);
    dom.draft.value = "steer claude";
    dom.draft.oninput();
    dom.send.onclick();
    await new Promise(r => setImmediate(r));
    assert.equal(dom.message.textContent, t("web.desktop_panel.submitted_tool_boundary"));

    // Transition through waiting_approval -> completed updates notice to ended wording and relocalizes cleanly.
    input.update({turn_id: "t1", turn_seq: 1, state: "waiting_approval"}, {turn: {turn_id: "t1", worker_id: "w1", harness_id: "claude-code", state: "waiting_approval"}, interactions: []}, worker);
    assert.equal(dom.message.textContent, t("web.desktop_panel.submitted_tool_boundary"));
    const doneTurn = {turn_id: "t1", turn_seq: 1, state: "completed"};
    input.update(doneTurn, {turn: {...doneTurn, worker_id: "w1", harness_id: "claude-code"}, interactions: []}, {...worker, state: "idle"});
    assert.equal(dom.message.textContent, t("web.desktop_panel.submitted_tool_boundary_ended"));
    assert.doesNotMatch(dom.message.textContent, /Queued for the next tool boundary/i);
    setLocale("zh-CN");
    input.render();
    assert.equal(dom.message.textContent, t("web.desktop_panel.submitted_tool_boundary_ended"));

    // Follow-up send on an already completed turn keeps "submitted" until the next turn arrives.
    writeResult = {status: "completed"};
    dom.draft.value = "follow up";
    dom.draft.oninput();
    dom.send.onclick();
    await new Promise(r => setImmediate(r));
    assert.equal(dom.message.textContent, t("web.desktop_panel.submitted"));
    input.update(doneTurn, {turn: {...doneTurn, worker_id: "w1", harness_id: "claude-code"}, interactions: []}, {...worker, state: "idle"});
    assert.equal(dom.message.textContent, t("web.desktop_panel.submitted"));

    // Running Codex steer ("submitted") clears when turn reaches terminal state.
    const t2Run = {turn_id: "t2", turn_seq: 2, state: "running"};
    input.update(t2Run, {turn: {...t2Run, worker_id: "w1", harness_id: "codex"}, interactions: []}, {...worker, harness_id: "codex"});
    dom.draft.value = "steer codex";
    dom.draft.oninput();
    dom.send.onclick();
    await new Promise(r => setImmediate(r));
    assert.equal(dom.message.textContent, t("web.desktop_panel.submitted"));
    input.update({turn_id: "t2", turn_seq: 2, state: "completed"}, {turn: {turn_id: "t2", worker_id: "w1", harness_id: "codex", state: "completed"}, interactions: []}, {...worker, harness_id: "codex", state: "idle"});
    assert.equal(dom.notice.hidden, true);
    assert.equal(dom.message.textContent, "");
  } finally {
    setLocale("en-US");
    globalThis.document = prevDoc;
  }
});

test("createPanelInput clears or promotes notices when terminal poll beats cancel/steer receipt while preserving follow-up sent", async () => {
  const prevDoc = globalThis.document;
  const makeEl = (tag = "div") => ({
    tagName: tag.toUpperCase(),
    textContent: "",
    value: "",
    placeholder: "",
    hidden: false,
    disabled: false,
    readOnly: false,
    dataset: {},
    children: [],
    setAttribute() {},
    addEventListener() {},
    replaceChildren(...nodes) { this.children = [...nodes]; },
    append(...nodes) { this.children.push(...nodes); },
  });
  const dom = {
    notice: makeEl("div"), message: makeEl("output"), retry: makeEl("button"), dismiss: makeEl("button"),
    composer: makeEl("section"), noSteer: makeEl("p"), draft: makeEl("textarea"), stop: makeEl("button"),
    send: makeEl("button"), questions: makeEl("section"), questionsSecret: makeEl("p"),
    questionsMore: makeEl("p"), questionItems: makeEl("div"), reviewOutcome: makeEl("output"), pending: makeEl("span"),
  };
  globalThis.document = /** @type {any} */ ({createElement: tag => makeEl(tag)});
  /** @type {((value: any) => void) | null} */
  let resolveWrite = null;
  try {
    setLocale("en-US");
    const input = createPanelInput(dom, {
      transport: {
        connect: async () => {},
        dispose() {},
        read: async () => ({}),
        write: () => new Promise(resolve => { resolveWrite = resolve; }),
        review: async () => ({status: "pending"}),
      },
      refresh() {},
      visible: () => true,
      disposed: () => false,
      getHost: () => ({id: "codex", name: "Codex", review_available: true}),
    });

    // 1. Cancel in-flight -> poll reports cancelled while locked -> cancel receipt resolves late.
    const codexWorker = {worker_id: "w1", harness_id: "codex", state: "running", supports_steer: true, workspace_root: "F:/Asterhand", access_mode: "read_only"};
    const t1Run = {turn_id: "t1", turn_seq: 1, state: "running"};
    input.update(t1Run, {turn: {...t1Run, worker_id: "w1", harness_id: "codex"}, interactions: []}, codexWorker);
    dom.stop.onclick();
    assert.equal(dom.message.textContent, t("web.desktop_panel.sending"));
    const t1Cancelled = {turn_id: "t1", turn_seq: 1, state: "cancelled"};
    input.update(t1Cancelled, {turn: {...t1Cancelled, worker_id: "w1", harness_id: "codex"}, interactions: []}, {...codexWorker, state: "idle"});
    assert.equal(dom.message.textContent, t("web.desktop_panel.sending"));
    resolveWrite?.({status: "completed"});
    await new Promise(r => setImmediate(r));
    assert.equal(dom.notice.hidden, true);
    assert.equal(dom.message.textContent, "");
    input.update(t1Cancelled, {turn: {...t1Cancelled, worker_id: "w1", harness_id: "codex"}, interactions: []}, {...codexWorker, state: "idle"});
    assert.equal(dom.notice.hidden, true);
    assert.equal(dom.message.textContent, "");

    // 2. Codex steer in-flight -> poll reports completed while locked -> steer receipt resolves late.
    const t2Run = {turn_id: "t2", turn_seq: 2, state: "running"};
    input.update(t2Run, {turn: {...t2Run, worker_id: "w1", harness_id: "codex"}, interactions: []}, codexWorker);
    dom.draft.value = "late codex steer";
    dom.draft.oninput();
    dom.send.onclick();
    assert.equal(dom.message.textContent, t("web.desktop_panel.sending"));
    const t2Done = {turn_id: "t2", turn_seq: 2, state: "completed"};
    input.update(t2Done, {turn: {...t2Done, worker_id: "w1", harness_id: "codex"}, interactions: []}, {...codexWorker, state: "idle"});
    resolveWrite?.({status: "completed", delivery_mode: "rpc"});
    await new Promise(r => setImmediate(r));
    assert.equal(dom.notice.hidden, true);
    assert.equal(dom.message.textContent, "");

    // 3. Claude tool_boundary steer in-flight -> poll reports completed while locked -> receipt resolves directly to ended wording without intermediate flash.
    const claudeWorker = {worker_id: "w2", harness_id: "claude-code", state: "running", supports_steer: true, workspace_root: "F:/Asterhand", access_mode: "read_only"};
    const t3Run = {turn_id: "t3", turn_seq: 1, state: "running"};
    input.update(t3Run, {turn: {...t3Run, worker_id: "w2", harness_id: "claude-code"}, interactions: []}, claudeWorker);
    dom.draft.value = "late claude steer";
    dom.draft.oninput();
    dom.send.onclick();
    const t3Done = {turn_id: "t3", turn_seq: 1, state: "completed"};
    input.update(t3Done, {turn: {...t3Done, worker_id: "w2", harness_id: "claude-code"}, interactions: []}, {...claudeWorker, state: "idle"});
    /** @type {string[]} */
    const writes = [];
    let stored = dom.message.textContent;
    Object.defineProperty(dom.message, "textContent", {
      get() { return stored; },
      set(v) { writes.push(String(v)); stored = String(v); },
      configurable: true,
    });
    resolveWrite?.({status: "completed", delivery_mode: "tool_boundary"});
    await new Promise(r => setImmediate(r));
    assert.deepEqual(writes, [t("web.desktop_panel.submitted_tool_boundary_ended")]);
    assert.equal(dom.notice.hidden, false);

    // 4. Follow-up send on already-completed turn keeps "submitted" until the next turn arrives.
    dom.draft.value = "follow-up on t3";
    dom.draft.oninput();
    dom.send.onclick();
    resolveWrite?.({status: "completed"});
    await new Promise(r => setImmediate(r));
    assert.equal(dom.notice.hidden, false);
    assert.equal(dom.message.textContent, t("web.desktop_panel.submitted"));
    input.update(t3Done, {turn: {...t3Done, worker_id: "w2", harness_id: "claude-code"}, interactions: []}, {...claudeWorker, state: "idle"});
    assert.equal(dom.message.textContent, t("web.desktop_panel.submitted"));
  } finally {
    setLocale("en-US");
    globalThis.document = prevDoc;
  }
});
