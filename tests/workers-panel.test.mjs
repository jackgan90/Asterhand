import test from "node:test";
import assert from "node:assert/strict";

import {installFakeDOM} from "./workers-fixture.mjs";

test("switching to a newly created worker clears previous worker turn and logs", async t => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const wOld = {worker_id: "w_old", alias: "old-reviewer", harness_id: "codex", access_mode: "read_only", state: "idle", workspace_root: "F:\\projA", service_tier: "fast"};
  const wNew = {worker_id: "w_new", alias: "new-worker", harness_id: "codex", access_mode: "read_only", state: "idle", workspace_root: "F:\\projB"};
  const tOld = {turn_id: "turn_old", worker_id: "w_old", state: "completed", answer_available: true, service_tier: "standard"};

  let workerList = [wOld];
  const api = async (url) => {
    if (url.startsWith("/api/workers/list")) return {items: workerList};
    if (url.includes("worker_id=w_old")) return {worker: wOld, turns: [tOld]};
    if (url.includes("worker_id=w_new")) return {worker: wNew, turns: []};
    if (url.includes("turn_id=turn_old")) {
      return {
        turn: tOld,
        entries: [{seq: 1, timestamp: "2026-11-21T09:00:00Z", kind: "command", summary: "OLD_LOG_LINE"}],
        result: {text: "OLD_ANSWER_TEXT"},
      };
    }
    throw new Error("unexpected url " + url);
  };

  const panel = workersPanel({
    api,
    post: async () => ({}),
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  t.after(() => panel.stop());
  await panel.open();
  const detailEl = byId.get("workers-detail");
  assert.match(detailEl.textContent, /OLD_ANSWER_TEXT/);
  assert.match(detailEl.textContent, /OLD_LOG_LINE/);
  assert.match(detailEl.textContent, /codex · fast/);
  assert.match(detailEl.textContent, /standard/);

  // New worker created (0 turns yet) -> user switches to w_new.
  workerList = [wNew, wOld];
  await byId.get("workers-refresh").click();
  await new Promise(r => setTimeout(r, 10));
  const buttons = byId.get("workers-list").querySelectorAll(".worker-list-item");
  assert.equal(buttons.length, 2);
  buttons[0].click(); // w_new
  await new Promise(r => setTimeout(r, 20));

  assert.match(detailEl.textContent, /new-worker/);
  assert.doesNotMatch(detailEl.textContent, /OLD_ANSWER_TEXT/);
  assert.doesNotMatch(detailEl.textContent, /OLD_LOG_LINE/);
  assert.doesNotMatch(detailEl.textContent, /turn_old/);
  assert.doesNotMatch(detailEl.textContent, /standard/);
  assert.doesNotMatch(detailEl.textContent, /codex · fast/);
});

test("live polling appends log entries in-place without jumping scrollTop back to top", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const wRun = {worker_id: "w_run", alias: "live-worker", harness_id: "codex", access_mode: "read_only", state: "running", workspace_root: "F:\\projA"};
  const tRun = {turn_id: "turn_run", worker_id: "w_run", state: "running"};

  let pollPhase = 1;
  const api = async (url) => {
    if (url.startsWith("/api/workers/list")) return {items: [wRun]};
    if (url.includes("worker_id=w_run")) return {worker: wRun, turns: [tRun]};
    if (url.includes("turn_id=turn_run")) {
      if (pollPhase === 1) {
        return {
          turn: tRun,
          entries: Array.from({length: 10}, (_, i) => ({
            seq: i + 1,
            timestamp: "2026-11-21T09:00:00Z",
            kind: "command",
            summary: `step-${i + 1}`,
          })),
        };
      }
      // Incremental after_seq=10: appends step-11 and updates existing step-10 in place
      if (pollPhase === 2) {
        assert.match(url, /after_seq=10/);
        return {
          turn: tRun,
          entries: [{seq: 11, item_id: "cmd-11", timestamp: "2026-11-21T09:00:02Z", kind: "command", summary: "step-11", tool_status: "running"}],
        };
      }
      assert.match(url, /after_seq=11/);
      return {
        turn: tRun,
        entries: [{seq: 12, item_id: "cmd-11", timestamp: "2026-11-21T09:00:03Z", kind: "command", summary: "step-11", tool_status: "completed", exit_code: 0}],
      };
    }
    throw new Error("unexpected url " + url);
  };

  const panel = workersPanel({
    api,
    post: async () => ({}),
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  await panel.open();
  const detailEl = byId.get("workers-detail");
  const logBoxBefore = detailEl.querySelector(".worker-logs-box");
  assert.ok(logBoxBefore, "expected log box rendered");
  assert.equal(logBoxBefore.children.length, 10);

  // User manually scrolls down to read mid-log (not at bottom: scrollHeight=400, clientHeight=200, scrollTop=120).
  logBoxBefore.scrollTop = 120;

  // Next poll arrives with running entry 11.
  pollPhase = 2;
  byId.get("workers-refresh").click();
  await new Promise(r => setTimeout(r, 20));

  const logBoxAfter = detailEl.querySelector(".worker-logs-box");
  assert.equal(logBoxAfter, logBoxBefore, "log box DOM node should be preserved in-place");
  assert.equal(logBoxAfter.children.length, 11);
  assert.equal(logBoxAfter.scrollTop, 120, "manual scrollTop must not jump back to 0");
  const row11 = logBoxAfter.children[10];
  assert.equal(row11.dataset.tone, "warn");

  // Poll 3 completes cmd-11 with unchanged row count (11) -> updates same row DOM node & preserves manual scrollTop.
  pollPhase = 3;
  byId.get("workers-refresh").click();
  await new Promise(r => setTimeout(r, 20));
  assert.equal(detailEl.querySelector(".worker-logs-box"), logBoxBefore);
  assert.equal(logBoxAfter.children.length, 11, "same-item completion must not append a duplicate row");
  assert.equal(logBoxAfter.children[10], row11, "same-item completion must update the existing row DOM node in place");
  assert.equal(row11.dataset.tone, "ok");
  assert.equal(logBoxAfter.scrollTop, 120, "in-place update without row growth must keep manual scrollTop");

  // Wheel event at scroll boundary (or non-scrollable area) must be prevented so outer page never scrolls;
  // wheel event inside a scrollable pane that still has room must NOT be prevented.
  const dialog = byId.get("coding-workers");
  const wheelHandlers = dialog.listeners.get("wheel") || [];
  assert.equal(wheelHandlers.length, 1);

  let prevented = false;
  wheelHandlers[0]({target: logBoxAfter, deltaY: 60, deltaX: 0, preventDefault: () => { prevented = true; }});
  assert.equal(prevented, false, "scrollable log box with remaining room should scroll normally");

  logBoxAfter.scrollTop = 0;
  prevented = false;
  wheelHandlers[0]({target: logBoxAfter, deltaY: -60, deltaX: 0, preventDefault: () => { prevented = true; }});
  assert.equal(prevented, true, "wheel past top boundary must be intercepted to stop outer page scroll");

  prevented = false;
  wheelHandlers[0]({target: dialog, deltaY: 60, deltaX: 0, preventDefault: () => { prevented = true; }});
  assert.equal(prevented, true, "wheel on non-scrollable dialog chrome must be intercepted");

  panel.stop();
});

test("switching between existing workers updates detail atomically in one swap without rebuilding sidebar", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "proj-one", harness_id: "codex", access_mode: "read_only", state: "idle", workspace_root: "F:\\p1"};
  const w2 = {worker_id: "w2", alias: "proj-two", harness_id: "codex", access_mode: "read_only", state: "idle", workspace_root: "F:\\p2"};
  const t1 = {turn_id: "t1", worker_id: "w1", state: "completed", answer_available: true};
  const t2 = {turn_id: "t2", worker_id: "w2", state: "completed", answer_available: true};

  const api = async (url) => {
    if (url.startsWith("/api/workers/list")) return {items: [w1, w2]};
    if (url.includes("worker_id=w1")) return {worker: w1, turns: [t1]};
    if (url.includes("worker_id=w2")) return {worker: w2, turns: [t2]};
    if (url.includes("turn_id=t1")) return {turn: t1, entries: [{seq: 1, kind: "command", summary: "log-1"}], result: {text: "ans-1"}};
    if (url.includes("turn_id=t2")) return {turn: t2, entries: [{seq: 1, kind: "command", summary: "log-2"}], result: {text: "ans-2"}};
    throw new Error("unexpected url " + url);
  };

  const panel = workersPanel({
    api,
    post: async () => ({}),
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  await panel.open();
  const detailEl = byId.get("workers-detail");
  const listEl = byId.get("workers-list");
  let detailRebuilds = 0;
  let listRebuilds = 0;
  const origDetailReplace = detailEl.replaceChildren.bind(detailEl);
  const origListReplace = listEl.replaceChildren.bind(listEl);
  detailEl.replaceChildren = (...args) => { detailRebuilds++; return origDetailReplace(...args); };
  listEl.replaceChildren = (...args) => { listRebuilds++; return origListReplace(...args); };

  const buttons = listEl.querySelectorAll(".worker-list-item");
  buttons[1].click(); // switch w1 -> w2
  await new Promise(r => setTimeout(r, 20));

  assert.equal(listRebuilds, 0, "sidebar DOM must update selection in-place without rebuilding");
  assert.equal(detailRebuilds, 1, "detail pane must swap atomically in a single render with no empty intermediate frame");
  assert.equal(buttons[1].dataset.selected, "true");
  assert.equal(buttons[0].dataset.selected, undefined);
  assert.match(detailEl.textContent, /ans-2/);
  assert.doesNotMatch(detailEl.textContent, /ans-1/);
  panel.stop();
});

test("already-open empty Workers panel automatically discovers newly created worker via polling", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const scheduled = [];
  const origSetTimeout = globalThis.setTimeout;
  const origClearTimeout = globalThis.clearTimeout;
  globalThis.setTimeout = (fn, ms) => {
    const token = {fn, ms, cleared: false};
    scheduled.push(token);
    return token;
  };
  globalThis.clearTimeout = (token) => {
    if (token && typeof token === "object") token.cleared = true;
  };

  try {
    const wNew = {worker_id: "w_created_later", alias: "auto-found", harness_id: "codex", access_mode: "workspace_write", state: "idle", workspace_root: "F:\\proj"};
    let workerList = [];
    const api = async (url) => {
      if (url.startsWith("/api/workers/list")) return {items: workerList};
      if (url.includes("worker_id=w_created_later")) return {worker: wNew, turns: []};
      throw new Error("unexpected url " + url);
    };

    const panel = workersPanel({
      api,
      post: async () => ({}),
      listen: (t, e, cb) => t.addEventListener(e, cb),
      session: () => ({active: true}),
      notice: () => {},
    });

    await panel.open();
    const listEl = byId.get("workers-list");
    assert.equal(listEl.querySelectorAll(".worker-list-item").length, 0);
    assert.ok(scheduled.some(s => !s.cleared), "expected poll scheduled even when panel opens with 0 workers");

    // Caller agent creates a new worker while dialog remains open.
    workerList = [wNew];
    const nextPoll = scheduled.findLast(s => !s.cleared);
    nextPoll.fn();
    await new Promise(r => origSetTimeout(r, 20));

    assert.equal(listEl.querySelectorAll(".worker-list-item").length, 1);
    assert.match(listEl.textContent, /auto-found/);
    assert.match(byId.get("workers-detail").textContent, /auto-found/);
    panel.stop();
  } finally {
    globalThis.setTimeout = origSetTimeout;
    globalThis.clearTimeout = origClearTimeout;
  }
});

test("Workers panel preserves polling after transient selectWorker error and supports refreshIfOpen", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const scheduled = [];
  const origSetTimeout = globalThis.setTimeout;
  const origClearTimeout = globalThis.clearTimeout;
  globalThis.setTimeout = (fn, ms) => {
    const token = {fn, ms, cleared: false};
    scheduled.push(token);
    return token;
  };
  globalThis.clearTimeout = (token) => {
    if (token && typeof token === "object") token.cleared = true;
  };

  try {
    const w1 = {worker_id: "w1", alias: "alpha", harness_id: "codex", access_mode: "workspace_write", state: "idle", session_auto_approve: false, workspace_root: "F:\\proj"};
    let failGet = false;
    let getCalls = 0;
    const api = async (url) => {
      if (url.startsWith("/api/workers/list")) return {items: [w1], interactions: []};
      if (url.includes("worker_id=w1")) {
        getCalls++;
        if (failGet) throw new Error("transient network glitch");
        return {worker: w1, turns: []};
      }
      throw new Error("unexpected url " + url);
    };

    const panel = workersPanel({
      api,
      post: async () => ({}),
      listen: (t, e, cb) => t.addEventListener(e, cb),
      session: () => ({active: true}),
      notice: () => {},
    });

    await panel.open();
    assert.equal(getCalls, 1);

    // Simulate a transient poll error on /api/workers/get -> poll MUST still be rescheduled!
    failGet = true;
    const poll1 = scheduled.findLast(s => !s.cleared);
    assert.ok(poll1);
    poll1.fn();
    await new Promise(r => origSetTimeout(r, 20));
    assert.equal(getCalls, 2);

    const pollAfterErr = scheduled.findLast(s => !s.cleared);
    assert.ok(pollAfterErr && pollAfterErr !== poll1, "expected schedulePoll() to recover after selectWorker error");

    // Server updates session_auto_approve and SSE fires refreshIfOpen() -> detail immediately reflects badge.
    failGet = false;
    w1.session_auto_approve = true;
    await panel.refreshIfOpen();
    assert.equal(getCalls, 3);
    assert.match(byId.get("workers-detail").textContent, /免审|auto-approve/i);
    panel.stop();
  } finally {
    globalThis.setTimeout = origSetTimeout;
    globalThis.clearTimeout = origClearTimeout;
  }
});

test("displays localized memory-disabled badge for read_only workers and omits it for default", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");
  const {setLocale} = await import("../web/sharedweb/i18n.mjs");

  const wDis = {worker_id: "w_dis", alias: "mem-off-reviewer", harness_id: "codex", access_mode: "read_only", memory_mode: "disabled", state: "idle", workspace_root: "F:\\proj"};
  const wDef = {worker_id: "w_def", alias: "mem-on-reviewer", harness_id: "codex", access_mode: "read_only", memory_mode: "default", state: "idle", workspace_root: "F:\\proj"};

  const api = async (url) => {
    if (url.startsWith("/api/workers/list")) return {items: [wDis, wDef]};
    if (url.includes("worker_id=w_dis")) return {worker: wDis, turns: []};
    if (url.includes("worker_id=w_def")) return {worker: wDef, turns: []};
    throw new Error("unexpected url " + url);
  };

  setLocale("zh-CN");
  const panel = workersPanel({
    api,
    post: async () => ({}),
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  await panel.open();
  const detailEl = byId.get("workers-detail");
  assert.match(detailEl.textContent, /无记忆/);

  setLocale("en-US");
  panel.relocalize();
  assert.match(detailEl.textContent, /Memory off/);

  const buttons = byId.get("workers-list").querySelectorAll(".worker-list-item");
  buttons[1].click();
  await new Promise(r => setTimeout(r, 20));
  assert.doesNotMatch(detailEl.textContent, /Memory off|无记忆/);

  setLocale("zh-CN");
  panel.stop();
});
