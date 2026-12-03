import test from "node:test";
import assert from "node:assert/strict";

class FakeElement {
  constructor(tag, id = "") {
    this.tagName = tag.toUpperCase();
    this.id = id;
    this.className = "";
    this.dataset = {};
    this.children = [];
    this.listeners = new Map();
    this._text = "";
    this.open = false;
    this.disabled = false;
    this.checked = false;
    this.title = "";
    this.scrollTop = 0;
    this.scrollHeight = 0;
    this.clientHeight = 200;
    this.attrs = new Map();
  }
  setAttribute(k, v) {
    this.attrs.set(k, String(v));
  }
  getAttribute(k) {
    return this.attrs.get(k) ?? null;
  }
  get textContent() {
    if (this.children.length === 0) return this._text;
    return this._text + this.children.map(c => c.textContent).join("");
  }
  set textContent(v) {
    this._text = String(v ?? "");
    this.children = [];
  }
  append(...nodes) {
    for (const n of nodes) {
      if (typeof n === "string") {
        this._text += n;
      } else if (n) {
        n.parentElement = this;
        this.children.push(n);
      }
    }
    this.scrollHeight = Math.max(this.scrollHeight, this.children.length * 40);
  }
  replaceChildren(...nodes) {
    this._text = "";
    this.children = [];
    this.scrollTop = 0;
    this.scrollHeight = 0;
    this.append(...nodes);
  }
  addEventListener(type, fn) {
    if (!this.listeners.has(type)) this.listeners.set(type, []);
    this.listeners.get(type).push(fn);
  }
  removeEventListener(type, fn) {
    const arr = this.listeners.get(type);
    if (!arr) return;
    const i = arr.indexOf(fn);
    if (i >= 0) arr.splice(i, 1);
  }
  click() {
    for (const fn of this.listeners.get("click") || []) fn({target: this});
  }
  showModal() {
    this.open = true;
  }
  close() {
    this.open = false;
    for (const fn of this.listeners.get("close") || []) fn({target: this});
  }
  querySelector(selector) {
    const cls = selector.startsWith(".") ? selector.slice(1) : "";
    const walk = (el) => {
      for (const c of el.children) {
        if (cls && c.className.split(/\s+/).includes(cls)) return c;
        const found = walk(c);
        if (found) return found;
      }
      return null;
    };
    return walk(this);
  }
  querySelectorAll(selector) {
    const cls = selector.startsWith(".") ? selector.slice(1) : "";
    const tag = cls ? "" : selector.toUpperCase();
    const out = [];
    const walk = (el) => {
      for (const c of el.children) {
        if (cls && c.className.split(/\s+/).includes(cls)) out.push(c);
        else if (tag && c.tagName === tag) out.push(c);
        walk(c);
      }
    };
    walk(this);
    return out;
  }
}

function installFakeDOM() {
  const byId = new Map();
  for (const [id, tag] of [
    ["coding-workers", "dialog"],
    ["workers-open", "button"],
    ["workers-refresh", "button"],
    ["workers-include-closed", "input"],
    ["workers-status", "div"],
    ["workers-interactions", "section"],
    ["workers-list", "aside"],
    ["workers-detail", "section"],
  ]) {
    byId.set(id, new FakeElement(tag, id));
  }
  globalThis.document = {
    documentElement: {lang: "zh-CN"},
    createElement: tag => new FakeElement(tag),
    querySelector: sel => sel.startsWith("#") ? (byId.get(sel.slice(1)) || null) : null,
  };
  return byId;
}

test("switching to a newly created worker clears previous worker turn and logs", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const wOld = {worker_id: "w_old", alias: "old-reviewer", harness_id: "codex", access_mode: "read_only", state: "idle", workspace_root: "F:\\projA"};
  const wNew = {worker_id: "w_new", alias: "new-worker", harness_id: "codex", access_mode: "read_only", state: "idle", workspace_root: "F:\\projB"};
  const tOld = {turn_id: "turn_old", worker_id: "w_old", state: "completed", answer_available: true};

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

  await panel.open();
  const detailEl = byId.get("workers-detail");
  assert.match(detailEl.textContent, /OLD_ANSWER_TEXT/);
  assert.match(detailEl.textContent, /OLD_LOG_LINE/);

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
  panel.stop();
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
      // Incremental after_seq=10
      assert.match(url, /after_seq=10/);
      return {
        turn: tRun,
        entries: [{seq: 11, timestamp: "2026-11-21T09:00:02Z", kind: "command", summary: "step-11"}],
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

  // Next poll arrives with entry 11.
  pollPhase = 2;
  byId.get("workers-refresh").click();
  await new Promise(r => setTimeout(r, 20));

  const logBoxAfter = detailEl.querySelector(".worker-logs-box");
  assert.equal(logBoxAfter, logBoxBefore, "log box DOM node should be preserved in-place");
  assert.equal(logBoxAfter.children.length, 11);
  assert.equal(logBoxAfter.scrollTop, 120, "manual scrollTop must not jump back to 0");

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

test("Workers panel ticks pending input countdown in place every second without replacing answer textarea", async () => {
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
    let nowMs = Date.parse("2026-11-23T15:00:00.000Z");
    const escalateAt = "2026-11-23T15:00:15.000Z";
    const w1 = {worker_id: "w1", alias: "codex-1", harness_id: "codex", access_mode: "workspace_write", state: "running", workspace_root: "F:\\proj"};
    const pendingInput = {
      request_id: "wir_q1",
      kind: "input",
      worker_id: "w1",
      worker_alias: "codex-1",
      harness_id: "codex",
      workspace_root: "F:\\proj",
      summary: "Pick format",
      questions: [{id: "q1", question: "Pick format"}],
      visible_to_human: false,
      claimed_by_caller: true,
      escalate_at: escalateAt,
      escalation_note: "Checking config.json",
    };

    const panel = workersPanel({
      api: async (url) => {
        if (url.startsWith("/api/workers/list")) return {items: [w1], interactions: [pendingInput]};
        if (url.includes("worker_id=w1")) return {worker: w1, turns: []};
        throw new Error("unexpected url " + url);
      },
      post: async () => ({}),
      listen: (t, e, cb) => t.addEventListener(e, cb),
      session: () => ({active: true}),
      notice: () => {},
      now: () => nowMs,
    });

    await panel.open();
    const intEl = byId.get("workers-interactions");
    assert.match(intEl.textContent, /15s/);
    const taBefore = intEl.querySelectorAll(".workers-int-input")[0];
    assert.ok(taBefore, "expected answer textarea rendered");

    // Advance 1s and fire the 1000ms countdown tick -> badge updates in place without replacing textarea.
    const tick1 = scheduled.find(t => !t.cleared && t.ms === 1000);
    assert.ok(tick1, "expected 1000ms countdown timer scheduled");
    nowMs += 1000;
    tick1.cleared = true;
    tick1.fn();

    assert.match(intEl.textContent, /14s/);
    assert.doesNotMatch(intEl.textContent, /15s/);
    assert.equal(intEl.querySelectorAll(".workers-int-input")[0], taBefore, "textarea DOM ref must stay intact across countdown ticks");

    // Advance another 3s and fire next tick -> shows 11s.
    const tick2 = scheduled.findLast(t => !t.cleared && t.ms === 1000);
    assert.ok(tick2);
    nowMs += 3000;
    tick2.cleared = true;
    tick2.fn();
    assert.match(intEl.textContent, /11s/);

    panel.stop();
    assert.equal(scheduled.filter(t => !t.cleared && t.ms === 1000).length, 0, "stop() must clear countdown timer");
  } finally {
    globalThis.setTimeout = origSetTimeout;
    globalThis.clearTimeout = origClearTimeout;
  }
});

test("Workers panel preserves 400ms anti-misclick guard across refresh and schedulePoll after deciding card 1", async () => {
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
    let nowMs = 10_000;
    const w1 = {worker_id: "w1", alias: "codex-1", harness_id: "codex", access_mode: "workspace_write", state: "running", workspace_root: "F:\\proj"};
    const card1 = {
      request_id: "wir_appr_1",
      kind: "approval",
      worker_id: "w1",
      worker_alias: "codex-1",
      harness_id: "codex",
      workspace_root: "F:\\proj",
      tool_name: "commandExecution",
      summary: "First approval",
      allow_session_ok: true,
      visible_to_human: true,
    };
    const card2 = {
      request_id: "wir_appr_2",
      kind: "approval",
      worker_id: "w1",
      worker_alias: "codex-1",
      harness_id: "codex",
      workspace_root: "F:\\proj",
      tool_name: "commandExecution",
      summary: "Second approval",
      allow_session_ok: true,
      visible_to_human: true,
    };
    let liveInteractions = [card1, card2];
    const posted = [];

    const panel = workersPanel({
      api: async (url) => {
        if (url.startsWith("/api/workers/list")) return {items: [w1], interactions: liveInteractions};
        if (url.includes("worker_id=w1")) return {worker: w1, turns: []};
        throw new Error("unexpected url " + url);
      },
      post: async (url, body) => {
        posted.push({url, body});
        liveInteractions = liveInteractions.filter(x => x.request_id !== body.request_id);
        return {interactions: liveInteractions};
      },
      listen: (t, e, cb) => t.addEventListener(e, cb),
      session: () => ({active: true}),
      notice: () => {},
      now: () => nowMs,
    });

    await panel.open();
    const intEl = byId.get("workers-interactions");
    const firstActions = intEl.querySelectorAll(".workers-int-actions");
    const allowBtn1 = firstActions[firstActions.length - 1].querySelectorAll("button")[0];
    assert.equal(allowBtn1.disabled, false);

    // Click allow_once on card1 WITHOUT advancing simulated clock.
    allowBtn1.click();
    await new Promise(r => origSetTimeout(r, 20));
    assert.equal(posted.length, 1);
    assert.equal(posted[0].body.request_id, "wir_appr_1");

    // Even after refresh() -> selectWorker() -> schedulePoll(), card2 MUST remain guarded at +0ms!
    const guardTimer = scheduled.find(t => !t.cleared && t.ms === 400);
    assert.ok(guardTimer, "expected 400ms guard timer to remain active after schedulePoll()");

    const secondActions = intEl.querySelectorAll(".workers-int-actions");
    const allowBtn2 = secondActions[secondActions.length - 1].querySelectorAll("button")[0];
    assert.equal(allowBtn2.disabled, true, "second approval card button must stay disabled before 400ms elapses");

    // Attempting to click card2 immediately must be blocked.
    allowBtn2.click();
    await new Promise(r => origSetTimeout(r, 10));
    assert.equal(posted.length, 1, "misclick during 400ms guard must not post decision");

    // An ordinary background refresh must ALSO preserve the active guard.
    await panel.refreshIfOpen();
    assert.equal(guardTimer.cleared, false, "ordinary refresh must not cancel guard timer");
    const afterRefreshActions = intEl.querySelectorAll(".workers-int-actions");
    assert.equal(afterRefreshActions[afterRefreshActions.length - 1].querySelectorAll("button")[0].disabled, true);

    // Advance 400ms and fire guard timer -> card2 button re-enables and succeeds.
    nowMs += 400;
    guardTimer.cleared = true;
    guardTimer.fn();

    const enabledActions = intEl.querySelectorAll(".workers-int-actions");
    const enabledBtn2 = enabledActions[enabledActions.length - 1].querySelectorAll("button")[0];
    assert.equal(enabledBtn2.disabled, false, "second approval card button must enable after 400ms");
    enabledBtn2.click();
    await new Promise(r => origSetTimeout(r, 20));
    assert.equal(posted.length, 2);
    assert.equal(posted[1].body.request_id, "wir_appr_2");

    panel.stop();
  } finally {
    globalThis.setTimeout = origSetTimeout;
    globalThis.clearTimeout = origClearTimeout;
  }
});

test("Workers panel masks is_secret questions with password input and bypasses drafts", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "codex-1", harness_id: "codex", access_mode: "workspace_write", state: "running", workspace_root: "F:\\proj"};
  const secretCard = {
    request_id: "wir_sec",
    kind: "input",
    worker_id: "w1",
    worker_alias: "codex-1",
    harness_id: "codex",
    workspace_root: "F:\\proj",
    summary: "Enter token",
    questions: [{id: "tok", question: "Enter token", is_secret: true}],
    visible_to_human: true,
  };
  const otherCard = {
    request_id: "wir_norm",
    kind: "input",
    worker_id: "w1",
    worker_alias: "codex-1",
    harness_id: "codex",
    workspace_root: "F:\\proj",
    summary: "Pick port",
    questions: [{id: "port", question: "Pick port"}],
    visible_to_human: true,
  };
  const posted = [];
  const panel = workersPanel({
    api: async (url) => {
      if (url.startsWith("/api/workers/list")) return {items: [w1], interactions: [secretCard, otherCard]};
      if (url.includes("worker_id=w1")) return {worker: w1, turns: []};
      throw new Error("unexpected url " + url);
    },
    post: async (url, body) => {
      posted.push({url, body});
      return {interactions: [otherCard]};
    },
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  await panel.open();
  const intEl = byId.get("workers-interactions");
  const secretInputs = intEl.querySelectorAll(".workers-int-secret");
  assert.equal(secretInputs.length, 1);
  assert.equal(secretInputs[0].type, "password");
  assert.equal(secretInputs[0].autocomplete, "new-password");
  assert.equal(intEl.querySelectorAll(".workers-int-input").length, 0, "secret card must not render plaintext textarea");

  // Type secret, page away to otherCard and page back -> secret MUST NOT persist in draft!
  secretInputs[0].value = "secret-not-drafted";
  const pagerBtns = intEl.querySelectorAll(".workers-int-pager")[0].querySelectorAll("button");
  pagerBtns[1].click(); // next -> otherCard
  assert.equal(secretInputs[0].value, "", "secret input value must be cleared when switching cards");
  const pagerBtns2 = intEl.querySelectorAll(".workers-int-pager")[0].querySelectorAll("button");
  pagerBtns2[0].click(); // prev -> secretCard
  const secretInputsAgain = intEl.querySelectorAll(".workers-int-secret");
  assert.equal(secretInputsAgain[0].value || "", "", "secret input must never be restored from drafts");

  // Enter secret and submit -> sent via answers[tok] and input cleared.
  secretInputsAgain[0].value = "tok-live-123";
  const sendBtn = intEl.querySelectorAll(".workers-int-actions")[0].querySelectorAll("button")[0];
  sendBtn.click();
  await new Promise(r => setTimeout(r, 20));
  assert.equal(posted.length, 1);
  assert.deepEqual(posted[0].body, {
    request_id: "wir_sec",
    decision: "answer",
    answers: {tok: ["tok-live-123"]},
  });
  assert.equal(secretInputsAgain[0].value, "", "secret input must be cleared on submit");
  panel.stop();
});

test("Workers panel secret card survives reopen, clears on close, preserves live input on new queued request, and isolates secret options from drafts", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "codex-1", harness_id: "codex", access_mode: "workspace_write", state: "running", workspace_root: "F:\\proj"};
  const secretCard = {
    request_id: "wir_sec_reopen",
    kind: "input",
    worker_id: "w1",
    worker_alias: "codex-1",
    harness_id: "codex",
    workspace_root: "F:\\proj",
    summary: "Enter secret",
    questions: [{
      id: "sec_q",
      question: "Pick or enter secret",
      is_secret: true,
      options: [{label: "VaultA"}, {label: "VaultB"}],
    }],
    visible_to_human: true,
  };
  const extraCard = {
    request_id: "wir_other_worker",
    kind: "approval",
    worker_id: "w2",
    worker_alias: "claude-2",
    harness_id: "claude-code",
    workspace_root: "F:\\proj",
    tool_name: "Bash",
    summary: "Run check",
    allow_session_ok: true,
    visible_to_human: true,
  };
  let liveInteractions = [secretCard];
  const posted = [];
  const panel = workersPanel({
    api: async (url) => {
      if (url.startsWith("/api/workers/list")) return {items: [w1], interactions: liveInteractions};
      if (url.includes("worker_id=w1")) return {worker: w1, turns: []};
      throw new Error("unexpected url " + url);
    },
    post: async (url, body) => {
      posted.push({url, body});
      liveInteractions = liveInteractions.filter(x => x.request_id !== body.request_id);
      return {interactions: liveInteractions};
    },
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  // 1) Close and reopen same secret question -> DOM rebuilt, password input registered, submit posts!
  await panel.open();
  const intEl = byId.get("workers-interactions");
  const firstInput = intEl.querySelectorAll(".workers-int-secret")[0];
  firstInput.value = "stale-before-close";
  panel.stop();
  assert.equal(firstInput.value, "", "closing panel must wipe secret input value");
  assert.equal(intEl.children.length, 0, "closing panel must destroy secret card DOM");

  await panel.open();
  const reopenedInput = intEl.querySelectorAll(".workers-int-secret")[0];
  assert.ok(reopenedInput, "reopened panel must render fresh password input");
  assert.equal(reopenedInput.value || "", "", "reopened secret input must be empty");

  // 2) Another worker queues a new request while user is typing -> live input & DOM ref MUST stay intact!
  reopenedInput.value = "typing-live-secret";
  const optChip0 = intEl.querySelectorAll(".workers-int-opt")[0];
  optChip0.click();
  assert.equal(optChip0.getAttribute("aria-pressed"), "true");

  liveInteractions = [secretCard, extraCard];
  await panel.refreshIfOpen();
  const afterQueueInput = intEl.querySelectorAll(".workers-int-secret")[0];
  assert.equal(afterQueueInput, reopenedInput, "background queue addition must preserve active secret input node");
  assert.equal(afterQueueInput.value, "typing-live-secret", "background queue addition must not wipe in-progress secret typing");
  assert.match(intEl.textContent, /1 \/ 2/, "header pager must update in place");

  // 3) Switch away to extraCard and back -> secret option selection MUST NOT persist in ordinary drafts!
  const pagerBtns = intEl.querySelectorAll(".workers-int-pager")[0].querySelectorAll("button");
  pagerBtns[1].click(); // -> extraCard
  const pagerBtns2 = intEl.querySelectorAll(".workers-int-pager")[0].querySelectorAll("button");
  pagerBtns2[0].click(); // -> secretCard
  const optChipAfterReturn = intEl.querySelectorAll(".workers-int-opt")[0];
  assert.equal(optChipAfterReturn.getAttribute("aria-pressed"), "false", "secret option selection must not persist across card switch");

  // 4) Select secret option + type secret and submit after reopen -> POST succeeds and clears DOM!
  optChipAfterReturn.click();
  const finalInput = intEl.querySelectorAll(".workers-int-secret")[0];
  finalInput.value = "final-secret-99";
  const sendBtn = intEl.querySelectorAll(".workers-int-actions")[0].querySelectorAll("button")[0];
  sendBtn.click();
  await new Promise(r => setTimeout(r, 20));
  assert.equal(posted.length, 1, "reopened secret card must submit successfully");
  assert.deepEqual(posted[0].body, {
    request_id: "wir_sec_reopen",
    decision: "answer",
    answers: {sec_q: ["VaultA", "final-secret-99"]},
  });
  panel.stop();
});

test("timeline shows task overview, numbered rows, task prompt, earlier pages, and attention filter", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "reviewer", harness_id: "claude-code", access_mode: "read_only", state: "idle", workspace_root: "F:\\proj", role_hint: "ROLE_HINT_TEXT"};
  const t25 = {turn_id: "turn_25", worker_id: "w1", turn_seq: 25, state: "completed", prompt_preview: "Fix the bug", prompt_bytes: 12, elapsed_seconds: 42, started_at: "2026-11-21T09:00:00Z", answer_available: true};
  const t24 = {turn_id: "turn_24", worker_id: "w1", turn_seq: 24, state: "failed", elapsed_seconds: 63, started_at: "2026-11-21T08:50:00Z"};
  const t23 = {turn_id: "turn_23", worker_id: "w1", turn_seq: 23, state: "completed", prompt_preview: "Older task", prompt_bytes: 10, elapsed_seconds: 5, started_at: "2026-11-21T08:40:00Z"};
  const urls = [];
  const api = async (url) => {
    urls.push(url);
    if (url.startsWith("/api/workers/list")) return {items: [w1]};
    if (url.startsWith("/api/workers/get")) {
      return {worker: w1, summary: {turn_count: 25, turns_seconds: 1122, wall_seconds: 3900, attention_count: 1}, turns: [t25, t24], turns_has_more: true, turns_next_cursor: "cur_1"};
    }
    if (url.startsWith("/api/workers/logs?turn_id=turn_25")) return {turn: t25, entries: [{seq: 1, kind: "tool", summary: "LOG25"}], result: {text: "ANSWER25", complete: true}};
    if (url.startsWith("/api/workers/logs?turn_id=turn_24")) return {turn: {...t24, error_message: "ERR24"}, entries: []};
    if (url.startsWith("/api/workers/result?turn_id=turn_25&part=prompt")) return {text: "Fix the bug!", complete: true, part: "prompt"};
    if (url.startsWith("/api/workers/turns") && url.includes("cursor=cur_1")) return {items: [t23], has_more: false};
    if (url.startsWith("/api/workers/turns") && url.includes("filter=attention")) return {items: [t24], has_more: false};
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
  const text = () => detailEl.textContent;
  assert.match(text(), /ROLE_HINT_TEXT/);
  assert.match(text(), /18m42s/);
  assert.match(text(), /1h05m/);
  assert.match(text(), /#25/);
  assert.match(text(), /Fix the bug!/, "expanded newest turn shows the full task prompt");
  assert.match(text(), /ANSWER25/);
  assert.equal(detailEl.querySelectorAll(".worker-turn-row").length, 2);

  detailEl.querySelector(".worker-load-older").click();
  await new Promise(r => setTimeout(r, 20));
  assert.equal(detailEl.querySelectorAll(".worker-turn-row").length, 3);
  assert.match(text(), /Older task/);
  assert.equal(detailEl.querySelector(".worker-load-older"), null, "no more pages after the last cursor");

  detailEl.querySelectorAll(".worker-turn-row")[1].click();
  await new Promise(r => setTimeout(r, 20));
  assert.match(text(), /ERR24/);
  assert.ok(!urls.some(u => u.includes("turn_id=turn_24&part=prompt")), "turns without a recorded prompt must not fetch it");
  assert.match(text(), /ANSWER25/, "several turns can stay expanded");

  detailEl.querySelectorAll(".worker-filter-btn")[1].click();
  await new Promise(r => setTimeout(r, 20));
  assert.equal(detailEl.querySelectorAll(".worker-turn-row").length, 1);
  assert.match(text(), /#24/);
  assert.doesNotMatch(text(), /#25/);
  panel.stop();
});

test("polling auto-expands a newly started turn without refetching finished expanded turns", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "codex-1", harness_id: "codex", access_mode: "read_only", state: "idle", workspace_root: "F:\\proj"};
  const t1 = {turn_id: "turn_1", worker_id: "w1", turn_seq: 1, state: "completed", started_at: "2026-11-21T09:00:00Z"};
  const t2 = {turn_id: "turn_2", worker_id: "w1", turn_seq: 2, state: "running", started_at: "2026-11-21T09:05:00Z"};
  let firstPage = [t1];
  const logCalls = {turn_1: 0, turn_2: 0};
  const api = async (url) => {
    if (url.startsWith("/api/workers/list")) return {items: [w1]};
    if (url.startsWith("/api/workers/get")) return {worker: w1, summary: {turn_count: firstPage.length}, turns: firstPage};
    if (url.startsWith("/api/workers/logs?turn_id=turn_1")) {
      logCalls.turn_1++;
      return {turn: t1, entries: [], result: {text: "DONE1", complete: true}};
    }
    if (url.startsWith("/api/workers/logs?turn_id=turn_2")) {
      logCalls.turn_2++;
      return {turn: t2, entries: [{seq: 1, kind: "tool", summary: "LIVE2"}]};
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
  assert.match(detailEl.textContent, /DONE1/);
  assert.equal(logCalls.turn_1, 1);

  firstPage = [t2, t1];
  byId.get("workers-refresh").click();
  await new Promise(r => setTimeout(r, 20));
  assert.match(detailEl.textContent, /LIVE2/, "new running turn is expanded automatically");
  assert.match(detailEl.textContent, /DONE1/, "previously expanded turn stays open");
  assert.equal(logCalls.turn_1, 1, "finished expanded turns are not refetched on poll");
  const rows = detailEl.querySelectorAll(".worker-turn-row");
  assert.match(rows[0].textContent, /#2/);
  assert.match(rows[1].textContent, /#1/);
  panel.stop();
});

test("displays localized memory-disabled badge for read_only workers and omits it for default", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");
  const {setLocale} = await import("../web/i18n.mjs");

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

test("multi-question input form binds per-question custom answers and blocks incomplete submit", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "agy-1", harness_id: "antigravity", access_mode: "read_only", state: "waiting_input", workspace_root: "F:\\proj"};
  const card = {
    request_id: "wir_multi",
    kind: "input",
    worker_id: "w1",
    worker_alias: "agy-1",
    harness_id: "antigravity",
    workspace_root: "F:\\proj",
    summary: "2 questions",
    questions: [
      {id: "q1", question: "Color", is_other: true, options: [{label: "Red"}, {label: "Blue"}]},
      {id: "q2", question: "Mode", is_other: true, options: [{label: "Fast"}, {label: "Thorough"}]},
    ],
    visible_to_human: true,
  };
  let liveInteractions = [card];
  const posted = [];
  const panel = workersPanel({
    api: async (url) => {
      if (url.startsWith("/api/workers/list")) return {items: [w1], interactions: liveInteractions};
      if (url.includes("worker_id=w1")) return {worker: w1, turns: []};
      throw new Error("unexpected url " + url);
    },
    post: async (url, body) => {
      posted.push({url, body});
      liveInteractions = [];
      return {interactions: []};
    },
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  await panel.open();
  try {
    const intEl = byId.get("workers-interactions");
    const chips = intEl.querySelectorAll(".workers-int-opt");
    const inputs = intEl.querySelectorAll(".workers-int-input");
    assert.equal(inputs.length, 2, "multi-question form should render one text input per is_other question");

    // Select Red for q1, then override q1 with custom text "Purple" -> single-select must clear Red!
    chips[0].click();
    const inputsMid = intEl.querySelectorAll(".workers-int-input");
    inputsMid[0].value = "Purple";
    for (const fn of inputsMid[0].listeners.get("input") || []) fn({target: inputsMid[0]});
    // Leave q2 empty -> submit must be blocked.
    const sendBtn = intEl.querySelectorAll(".workers-int-actions")[0].querySelectorAll("button")[0];
    sendBtn.click();
    await new Promise(r => setTimeout(r, 20));
    assert.equal(posted.length, 0, "incomplete multi-question submit must not post");

    // Type custom answer for q2 -> submit must include q1=["Purple"] (not Red) and q2=["Custom mode"].
    const inputsAfter = intEl.querySelectorAll(".workers-int-input");
    inputsAfter[1].value = "Custom mode";
    for (const fn of inputsAfter[1].listeners.get("input") || []) fn({target: inputsAfter[1]});
    const sendBtn2 = intEl.querySelectorAll(".workers-int-actions")[0].querySelectorAll("button")[0];
    sendBtn2.click();
    await new Promise(r => setTimeout(r, 20));
    assert.equal(posted.length, 1);
    assert.deepEqual(posted[0].body, {
      request_id: "wir_multi",
      decision: "answer",
      answers: {q1: ["Purple"], q2: ["Custom mode"]},
    });
  } finally {
    panel.stop();
  }
});

test("single-question single-select clears chip when typing custom textarea answer", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "agy-single", harness_id: "antigravity", access_mode: "read_only", state: "waiting_input", workspace_root: "F:\\proj"};
  const card = {
    request_id: "wir_single",
    kind: "input",
    worker_id: "w1",
    worker_alias: "agy-single",
    harness_id: "antigravity",
    workspace_root: "F:\\proj",
    summary: "Pick color",
    questions: [{id: "q1", question: "Color", is_other: true, options: [{label: "Red"}, {label: "Blue"}]}],
    visible_to_human: true,
  };
  let liveInteractions = [card];
  const posted = [];
  const panel = workersPanel({
    api: async (url) => {
      if (url.startsWith("/api/workers/list")) return {items: [w1], interactions: liveInteractions};
      if (url.includes("worker_id=w1")) return {worker: w1, turns: []};
      throw new Error("unexpected url " + url);
    },
    post: async (url, body) => {
      posted.push({url, body});
      liveInteractions = [];
      return {interactions: []};
    },
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  await panel.open();
  try {
    const intEl = byId.get("workers-interactions");
    const chips = intEl.querySelectorAll(".workers-int-opt");
    chips[0].click(); // selects Red
    const ta = intEl.querySelectorAll(".workers-int-input")[0];
    ta.value = "Purple";
    for (const fn of ta.listeners.get("input") || []) fn({target: ta});
    const sendBtn = intEl.querySelectorAll(".workers-int-actions")[0].querySelectorAll("button")[0];
    sendBtn.click();
    await new Promise(r => setTimeout(r, 20));
    assert.equal(posted.length, 1);
    assert.deepEqual(posted[0].body, {
      request_id: "wir_single",
      decision: "answer",
      text: "Purple",
      answers: {},
    });
  } finally {
    panel.stop();
  }
});

test("explicit_required multi-question form with all optional questions submits partial answer", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "agy-opt", harness_id: "antigravity", access_mode: "read_only", state: "waiting_input", workspace_root: "F:\\proj"};
  const card = {
    request_id: "wir_opt",
    kind: "input",
    worker_id: "w1",
    worker_alias: "agy-opt",
    harness_id: "antigravity",
    workspace_root: "F:\\proj",
    summary: "Optional details",
    explicit_required: true,
    questions: [
      {id: "q1", question: "Update README?", is_other: true, required: false},
      {id: "q2", question: "Extra notes?", is_other: true, required: false},
    ],
    visible_to_human: true,
  };
  let liveInteractions = [card];
  const posted = [];
  const panel = workersPanel({
    api: async (url) => {
      if (url.startsWith("/api/workers/list")) return {items: [w1], interactions: liveInteractions};
      if (url.includes("worker_id=w1")) return {worker: w1, turns: []};
      throw new Error("unexpected url " + url);
    },
    post: async (url, body) => {
      posted.push({url, body});
      liveInteractions = [];
      return {interactions: []};
    },
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  await panel.open();
  try {
    const intEl = byId.get("workers-interactions");
    const inputs = intEl.querySelectorAll(".workers-int-input");
    assert.equal(inputs.length, 2);
    inputs[0].value = "yes";
    for (const fn of inputs[0].listeners.get("input") || []) fn({target: inputs[0]});
    const sendBtn = intEl.querySelectorAll(".workers-int-actions")[0].querySelectorAll("button")[0];
    sendBtn.click();
    await new Promise(r => setTimeout(r, 20));
    assert.equal(posted.length, 1);
    assert.deepEqual(posted[0].body, {
      request_id: "wir_opt",
      decision: "answer",
      answers: {q1: ["yes"]},
    });
  } finally {
    panel.stop();
  }
});
