import test from "node:test";
import assert from "node:assert/strict";

import {installFakeDOM} from "./workers-fixture.mjs";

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
