import test from "node:test";
import assert from "node:assert/strict";
import {workersPanel} from "../web/workers-panel.mjs";
import {domFixture, deferred, tick} from "./web-fixture.mjs";
import {setLocale} from "../web/sharedweb/i18n.mjs";

function installBatchWorkersDOM(t) {
  const dom = domFixture();
  dom.select("#coding-workers").tagName = "DIALOG";
  for (const [id, tag] of [
    ["#workers-open", "BUTTON"],
    ["#workers-close", "BUTTON"],
    ["#workers-manage", "BUTTON"],
    ["#workers-select-all", "INPUT"],
    ["#workers-selection", "DIV"],
    ["#workers-selection-count", "SPAN"],
    ["#workers-archive-selected", "BUTTON"],
    ["#workers-archive-results", "DIV"],
    ["#workers-refresh", "BUTTON"],
    ["#workers-include-closed", "INPUT"],
    ["#workers-status", "DIV"],
    ["#workers-interactions", "SECTION"],
    ["#workers-list", "DIV"],
    ["#workers-detail", "SECTION"],
  ]) {
    dom.select(id).tagName = tag;
  }
  globalThis.document = dom.document;
  t.after(() => {
    delete globalThis.document;
    setLocale("en-US");
  });
  return dom;
}

test("checking workers does not change selected detail, and batch archive updates list and detail", async t => {
  const dom = installBatchWorkersDOM(t);
  let workers = [
    {worker_id: "wkr_1", alias: "alpha", state: "idle", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\repo1"},
    {worker_id: "wkr_2", alias: "beta", state: "idle", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\repo2"},
    {worker_id: "wkr_3", alias: "busy", state: "running", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\repo3"},
  ];
  const getCalls = [];
  const panel = workersPanel({
    api: async path => {
      if (path.startsWith("/api/workers/list")) {
        const inc = path.includes("include_closed=true");
        return {
          items: inc ? workers : workers.filter(w => w.state !== "closed"),
          interactions: [],
        };
      }
      if (path.startsWith("/api/workers/get")) {
        const id = new URL("http://localhost" + path).searchParams.get("worker_id");
        getCalls.push(id);
        const w = workers.find(x => x.worker_id === id);
        return {
          worker: w,
          summary: {total_turns: 0, total_turn_seconds: 0, wall_clock_seconds: 0, attention_turns: 0},
          turns: [],
          turns_has_more: false,
        };
      }
      throw new Error("unexpected api path: " + path);
    },
    post: async (path, body) => {
      assert.equal(path, "/api/workers/close-batch");
      const set = new Set(body.items.map(i => i.worker_id));
      workers = workers.map(w => set.has(w.worker_id) ? {...w, state: "closed"} : w);
      return {results: body.items.map(() => ({receipt: {state: "completed"}}))};
    },
    listen: (el, evt, fn) => el.addEventListener(evt, fn),
    session: () => ({active: true}),
    notice: () => {},
    confirm: () => true,
  });
  t.after(() => panel.stop());

  await panel.open();
  await tick();
  assert.deepEqual(getCalls, ["wkr_1"]);
  assert.equal(dom.select("#workers-selection").hidden, true);

  // Enter manage mode.
  dom.select("#workers-manage").fire("click");
  assert.equal(dom.select("#workers-selection").hidden, false);

  const rows = () => dom.select("#workers-list").children;
  assert.equal(rows().length, 3);
  assert.equal(rows()[2].children[0].disabled, true, "running worker checkbox is disabled");

  // Check beta without changing right-side detail (still alpha).
  rows()[1].children[0].checked = true;
  rows()[1].children[0].fire("change");
  assert.deepEqual(getCalls, ["wkr_1"]);

  // Clicking beta card switches detail while keeping checkbox state.
  rows()[1].children[1].fire("click");
  await tick();
  assert.deepEqual(getCalls, ["wkr_1", "wkr_2"]);
  assert.equal(rows()[1].children[0].checked, true);

  // Batch archive beta -> removed from active list, detail switches to remaining worker.
  dom.select("#workers-archive-selected").fire("click");
  await tick();
  await tick();
  assert.equal(workers.find(w => w.worker_id === "wkr_2").state, "closed");
  assert.equal(rows().length, 2);
  assert.equal(getCalls.at(-1), "wkr_1");

  // Background refresh turning wkr_1 to running automatically unchecks and disables it while keeping manage mode.
  rows()[0].children[0].checked = true;
  rows()[0].children[0].fire("change");
  assert.equal(dom.select("#workers-selection-count").textContent.includes("1"), true);

  workers = workers.map(w => w.worker_id === "wkr_1" ? {...w, state: "running"} : w);
  await panel.refreshIfOpen();
  await tick();
  assert.equal(dom.select("#workers-selection").hidden, false);
  assert.equal(rows()[0].children[0].checked, false);
  assert.equal(rows()[0].children[0].disabled, true);
  assert.equal(dom.select("#workers-archive-selected").disabled, true);

  // Closing dialog exits manage mode and clears selection.
  dom.select("#workers-close").fire("click");
  assert.equal(dom.select("#coding-workers").open, false);
  assert.equal(dom.select("#workers-selection").hidden, true);
});

test("dialog cancel and close are blocked while batch archive is in flight", async t => {
  const dom = installBatchWorkersDOM(t);
  const pending = deferred();
  let workers = [
    {worker_id: "wkr_1", alias: "alpha", state: "idle", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\repo1"},
  ];
  const panel = workersPanel({
    api: async path => {
      if (path.startsWith("/api/workers/list")) return {items: workers, interactions: []};
      return {
        worker: workers[0],
        summary: {total_turns: 0, total_turn_seconds: 0, wall_clock_seconds: 0, attention_turns: 0},
        turns: [],
        turns_has_more: false,
      };
    },
    post: () => pending.promise,
    listen: (el, evt, fn) => el.addEventListener(evt, fn),
    session: () => ({active: true}),
    notice: () => {},
    confirm: () => true,
  });
  t.after(() => panel.stop());

  await panel.open();
  dom.select("#workers-manage").fire("click");
  dom.select("#workers-select-all").checked = true;
  dom.select("#workers-select-all").fire("change");
  dom.select("#workers-archive-selected").fire("click");
  await tick();

  assert.equal(dom.select("#workers-close").disabled, true);
  assert.equal(dom.select("#workers-include-closed").disabled, true);
  const cancelEvt = new Event("cancel", {cancelable: true});
  dom.select("#coding-workers").dispatchEvent(cancelEvt);
  assert.equal(cancelEvt.defaultPrevented, true);

  workers = [];
  pending.resolve({results: [{receipt: {state: "completed"}}]});
  await tick();
  await tick();
  assert.equal(dom.select("#workers-close").disabled, false);
  assert.equal(dom.select("#workers-include-closed").disabled, false);
});

test("lost reply after server archive can be reconciled with original operation_id via retry button", async t => {
  const dom = installBatchWorkersDOM(t);
  let workers = [
    {worker_id: "wkr_1", alias: "alpha", state: "idle", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\repo1"},
    {worker_id: "wkr_2", alias: "beta", state: "idle", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\repo2"},
  ];
  const postedBatches = [];
  let dropNextReply = true;
  const panel = workersPanel({
    api: async path => {
      if (path.startsWith("/api/workers/list")) {
        const inc = path.includes("include_closed=true");
        return {items: inc ? workers : workers.filter(w => w.state !== "closed"), interactions: []};
      }
      const id = new URL("http://localhost" + path).searchParams.get("worker_id");
      const w = workers.find(x => x.worker_id === id);
      return {
        worker: w,
        summary: {total_turns: 0, total_turn_seconds: 0, wall_clock_seconds: 0, attention_turns: 0},
        turns: [],
        turns_has_more: false,
      };
    },
    post: async (path, body) => {
      assert.equal(path, "/api/workers/close-batch");
      postedBatches.push(body.items);
      // Server actually closes wkr_1 before the reply is lost.
      const set = new Set(body.items.map(i => i.worker_id));
      workers = workers.map(w => set.has(w.worker_id) ? {...w, state: "closed"} : w);
      if (dropNextReply) {
        dropNextReply = false;
        throw new Error("connection reset");
      }
      return {results: body.items.map(() => ({receipt: {state: "completed"}}))};
    },
    listen: (el, evt, fn) => el.addEventListener(evt, fn),
    session: () => ({active: true}),
    notice: () => {},
    confirm: () => true,
  });
  t.after(() => panel.stop());

  await panel.open();
  dom.select("#workers-manage").fire("click");
  dom.select("#workers-list").children[0].children[0].checked = true;
  dom.select("#workers-list").children[0].children[0].fire("change");
  dom.select("#workers-archive-selected").fire("click");
  await tick();
  await tick();

  // After settled refresh, wkr_1 disappeared from active list, and stays disabled under show-closed.
  assert.equal(dom.select("#workers-list").children.length, 1);
  dom.select("#workers-include-closed").checked = true;
  dom.select("#workers-include-closed").fire("change");
  await tick();
  assert.equal(dom.select("#workers-list").children[0].children[0].disabled, true);

  // Retry check button remains available and replays exact original operation_id.
  const retryBtn = dom.select("#workers-archive-results").children.find(c => c.tagName === "BUTTON");
  assert.ok(retryBtn && !retryBtn.disabled);
  retryBtn.fire("click");
  await tick();
  await tick();

  assert.equal(postedBatches.length, 2);
  assert.deepEqual(postedBatches[1], postedBatches[0]);
  assert.equal(dom.select("#workers-archive-results").hidden, true);
});

test("stale pre-archive list response arriving late does not restore archived worker", async t => {
  const dom = installBatchWorkersDOM(t);
  let workers = [
    {worker_id: "wkr_1", alias: "alpha", state: "idle", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\repo1"},
    {worker_id: "wkr_2", alias: "beta", state: "idle", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\repo2"},
  ];
  let holdStalePoll = null;
  let listCount = 0;
  const panel = workersPanel({
    api: async path => {
      if (path.startsWith("/api/workers/list")) {
        listCount++;
        if (listCount === 2) {
          holdStalePoll = deferred();
          return holdStalePoll.promise;
        }
        return {items: workers.filter(w => w.state !== "closed"), interactions: []};
      }
      const id = new URL("http://localhost" + path).searchParams.get("worker_id");
      const w = workers.find(x => x.worker_id === id);
      return {
        worker: w,
        summary: {total_turns: 0, total_turn_seconds: 0, wall_clock_seconds: 0, attention_turns: 0},
        turns: [],
        turns_has_more: false,
      };
    },
    post: async (_path, body) => {
      const set = new Set(body.items.map(i => i.worker_id));
      workers = workers.map(w => set.has(w.worker_id) ? {...w, state: "closed"} : w);
      return {results: body.items.map(() => ({receipt: {state: "completed"}}))};
    },
    listen: (el, evt, fn) => el.addEventListener(evt, fn),
    session: () => ({active: true}),
    notice: () => {},
    confirm: () => true,
  });
  t.after(() => panel.stop());

  await panel.open();
  dom.select("#workers-manage").fire("click");

  // Start a poll while wkr_1 is still idle, hold its response.
  const staleSnapshot = workers.map(w => ({...w}));
  const pollPromise = panel.refreshIfOpen();
  await tick();

  // Archive wkr_1 before the stale poll resolves.
  dom.select("#workers-list").children[0].children[0].checked = true;
  dom.select("#workers-list").children[0].children[0].fire("change");
  dom.select("#workers-archive-selected").fire("click");
  await tick();
  await tick();
  assert.equal(dom.select("#workers-list").children.length, 1);

  // Now the stale pre-archive poll resolves late -> must be ignored.
  holdStalePoll.resolve({items: staleSnapshot, interactions: []});
  await pollPromise;
  await tick();
  assert.equal(dom.select("#workers-list").children.length, 1);
  assert.equal(dom.select("#workers-list").children[0].children[1].children[0].children[0].textContent, "beta");
});
