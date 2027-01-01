import test from "node:test";
import assert from "node:assert/strict";

import {installTimelineDOM as installFakeDOM} from "./workers-fixture.mjs";

test("P2 perf: 500 loaded turns and 20 expanded large turns avoid O(N^2) ID scans and JSON re-serialization on idle render", async () => {
  installFakeDOM();
  const {createTurnTimeline} = await import("../web/workers-timeline.mjs");

  let idReads = 0;
  const makeItem = (seq) => {
    const rawId = `turn_${String(seq).padStart(4, "0")}`;
    const obj = {
      worker_id: "w_perf",
      turn_seq: seq,
      state: "completed",
      prompt_preview: "preview " + seq,
      prompt_bytes: 32768,
      elapsed_seconds: 12,
      started_at: "2026-11-21T09:00:00Z",
    };
    Object.defineProperty(obj, "turn_id", {
      enumerable: true,
      get() { idReads++; return rawId; },
    });
    return obj;
  };
  const items500 = Array.from({length: 500}, (_, i) => makeItem(500 - i));
  const bigPrompt = "P".repeat(32768);
  const bigAnswer = "A".repeat(16384);

  const tl = createTurnTimeline({
    api: async (url) => {
      if (url.startsWith("/api/workers/logs")) {
        return {turn: {turn_id: "t", state: "completed", prompt_bytes: 32768}, entries: [], result: {text: bigAnswer, complete: true}};
      }
      if (url.startsWith("/api/workers/result")) {
        return {text: bigPrompt, part: "prompt", complete: true};
      }
      throw new Error("unexpected " + url);
    },
    workerID: "w_perf",
  });

  await tl.applyFirstPage({turns: items500, turns_has_more: false});
  tl.render();
  // Expand 19 additional turns so 20 large completed turns are open simultaneously.
  const rows = tl.root.querySelectorAll(".worker-turn-row");
  for (let i = 1; i < 20; i++) rows[i].click();
  await new Promise(r => setTimeout(r, 30));

  const origStringify = JSON.stringify;
  let stringifyBytes = 0;
  JSON.stringify = (...args) => {
    const s = origStringify(...args);
    if (typeof s === "string") stringifyBytes += s.length;
    return s;
  };
  idReads = 0;
  try {
    tl.render();
  } finally {
    JSON.stringify = origStringify;
  }

  assert.ok(idReads <= 600, `expected linear turn_id reads (~500), got ${idReads}`);
  assert.equal(stringifyBytes, 0, `expected 0 JSON.stringify bytes on unchanged timeline render, got ${stringifyBytes}`);
  tl.dispose();
});

test("R6, R7 & R8: closed-dialog relocalize updates timeline, wall_seconds tick preserves close button, and 0-turn worker auto-expands first completed turn", async () => {
  const byId = installFakeDOM();
  const {setLocale} = await import("../web/sharedweb/i18n.mjs");
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "ux-worker", harness_id: "codex", access_mode: "read_only", state: "idle", workspace_root: "F:\\proj", role_hint: "Line1\nLine2\nLine3"};
  const t1 = {turn_id: "t_first", worker_id: "w1", turn_seq: 1, state: "failed", started_at: "2026-11-21T09:00:00Z"};

  let turns = [];
  let wallSec = 10;
  let logFetches = 0;

  const api = async (url) => {
    if (url.startsWith("/api/workers/list")) return {items: [w1]};
    if (url.startsWith("/api/workers/get")) {
      return {worker: w1, summary: {turn_count: turns.length, turns_seconds: 5, wall_seconds: wallSec, attention_count: turns.length}, turns};
    }
    if (url.startsWith("/api/workers/logs")) {
      logFetches++;
      return {turn: t1, entries: []};
    }
    throw new Error("unexpected url " + url);
  };

  setLocale("en-US");
  try {
    const panel = workersPanel({
      api,
      post: async () => ({}),
      listen: (t, e, cb) => t.addEventListener(e, cb),
      session: () => ({active: true}),
      notice: () => {},
    });

    // R8: open when worker has 0 turns; first turn completes before next poll -> must auto-expand!
    await panel.open();
    const detailEl = byId.get("workers-detail");
    const headActions = detailEl.querySelector(".worker-detail-head").querySelector(".actions");
    const closeBtnBefore = headActions.querySelectorAll("button")[0];
    assert.ok(closeBtnBefore);

    // R7: idle poll advances only wall_seconds -> close button DOM node MUST remain identical!
    wallSec = 13;
    await panel.refreshIfOpen();
    const closeBtnAfter = detailEl.querySelector(".worker-detail-head").querySelector(".actions").querySelectorAll("button")[0];
    assert.equal(closeBtnAfter, closeBtnBefore, "R7: wall_seconds tick must not replace close worker button");
    assert.match(detailEl.textContent, /13s/);

    // R8 continued: first already-terminal turn arrives on poll -> auto-expanded and logs fetched!
    turns = [t1];
    await panel.refreshIfOpen();
    const rowEn = detailEl.querySelector(".worker-turn-row");
    assert.equal(rowEn.getAttribute("aria-expanded"), "true", "R8: first arriving turn must auto-expand even if already terminal");
    assert.equal(logFetches, 1);
    assert.match(detailEl.textContent, /Failed/);

    // R6: close panel, switch locale to zh-CN while closed, reopen -> turn row and detail badge must localize!
    panel.stop();
    setLocale("zh-CN");
    panel.relocalize();
    await panel.open();

    assert.match(detailEl.textContent, /失败/);
    assert.doesNotMatch(detailEl.textContent, /Failed/);
    panel.stop();
  } finally {
    setLocale("zh-CN");
  }
});
