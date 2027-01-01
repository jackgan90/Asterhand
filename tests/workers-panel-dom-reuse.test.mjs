import test from "node:test";
import assert from "node:assert/strict";
import {workersPanel} from "../web/workers-panel.mjs";
import {setLocale} from "../web/sharedweb/i18n.mjs";
import {domFixture, deferred, tick} from "./web-fixture.mjs";

function installWorkersDOM(t) {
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
  dom.select("#workers-list").scrollTop = 0;
  const prevDoc = globalThis.document;
  globalThis.document = dom.document;
  setLocale("zh-CN");
  t.after(() => {
    globalThis.document = prevDoc;
    setLocale("zh-CN");
  });
  return dom;
}

function makePanel(dom, getList, {session = () => ({active: true})} = {}) {
  return workersPanel({
    api: async path => {
      if (path.startsWith("/api/workers/list")) {
        return {items: getList().map(w => ({...w})), interactions: []};
      }
      if (path.startsWith("/api/workers/get")) {
        const id = new URL("http://localhost" + path).searchParams.get("worker_id");
        const w = getList().find(item => item.worker_id === id);
        return {
          worker: w ? {...w} : null,
          summary: {turn_count: 0, turns_seconds: 0, wall_seconds: 0, attention_count: 0},
          turns: [],
          turns_has_more: false,
        };
      }
      throw new Error("unexpected path: " + path);
    },
    post: async () => ({}),
    listen: (el, evt, fn) => el.addEventListener(evt, fn),
    session,
    notice: () => {},
    confirm: () => true,
  });
}

test("renderList reuses exact row/button/checkbox DOM nodes across polls and patches changed fields in place", async t => {
  const dom = installWorkersDOM(t);
  let list = [
    {worker_id: "w1", alias: "alpha", state: "idle", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\repo-a"},
    {worker_id: "w2", alias: "beta", state: "idle", harness_id: "claude-code", access_mode: "workspace_write", workspace_root: "F:\\repo-b"},
  ];
  const panel = makePanel(dom, () => list);
  t.after(() => panel.stop());

  await panel.open();
  await tick();

  const listEl = dom.select("#workers-list");
  const row1Before = listEl.children[0];
  const row2Before = listEl.children[1];
  const chk1Before = row1Before.children[0];
  const btn1Before = row1Before.children[1];
  const btn2Before = row2Before.children[1];
  const title1Before = btn1Before.children[0].children[0];
  const badge1Before = btn1Before.children[0].children[1];
  const ws1Before = btn1Before.children[1].children[0];
  const meta1Before = btn1Before.children[1].children[1];

  let listReplaceCalls = 0;
  let listInsertCalls = 0;
  const origReplace = listEl.replaceChildren.bind(listEl);
  const origInsert = listEl.insertBefore.bind(listEl);
  listEl.replaceChildren = (...args) => { listReplaceCalls++; return origReplace(...args); };
  listEl.insertBefore = (...args) => { listInsertCalls++; return origInsert(...args); };

  // Focus w2 button and scroll down.
  btn2Before.focus();
  listEl.scrollTop = 140;
  assert.equal(dom.document.activeElement, btn2Before);

  // Poll updates w1 state, alias, workspace, and access_mode while keeping worker IDs in the same order.
  list = [
    {worker_id: "w1", alias: "alpha-renamed", state: "running", harness_id: "codex", access_mode: "workspace_write", workspace_root: "F:\\repo-a2"},
    {worker_id: "w2", alias: "beta", state: "idle", harness_id: "claude-code", access_mode: "workspace_write", workspace_root: "F:\\repo-b"},
  ];
  await panel.refreshIfOpen();
  await tick();

  assert.equal(listReplaceCalls, 0, "in-place poll update must not call replaceChildren");
  assert.equal(listInsertCalls, 0, "same-order poll update must not move DOM children");
  assert.equal(listEl.children[0], row1Before);
  assert.equal(listEl.children[1], row2Before);
  assert.equal(listEl.children[0].children[0], chk1Before);
  assert.equal(listEl.children[0].children[1], btn1Before);
  assert.equal(listEl.children[1].children[1], btn2Before);
  assert.equal(btn1Before.children[0].children[0], title1Before);
  assert.equal(btn1Before.children[0].children[1], badge1Before);
  assert.equal(btn1Before.children[1].children[0], ws1Before);
  assert.equal(btn1Before.children[1].children[1], meta1Before);

  assert.equal(title1Before.textContent, "alpha-renamed");
  assert.equal(badge1Before.dataset.tone, "warn");
  assert.equal(ws1Before.textContent, "repo-a2");
  assert.match(meta1Before.textContent, /codex/);
  assert.equal(dom.document.activeElement, btn2Before, "focused worker button retains focus across polls");
  assert.equal(listEl.scrollTop, 140, "scrollTop is preserved across polls");

  // Relocalize patches labels in place without replacing nodes or dropping focus.
  setLocale("en-US");
  panel.relocalize();
  assert.equal(listEl.children[0], row1Before);
  assert.equal(listEl.children[1].children[1], btn2Before);
  assert.equal(dom.document.activeElement, btn2Before);
  assert.match(badge1Before.textContent, /Running/i);
});

test("renderList preserves surviving DOM nodes, checkbox/button focus, and scrollTop across additions, removals, and reorders", async t => {
  const dom = installWorkersDOM(t);
  let list = [
    {worker_id: "w1", alias: "one", state: "idle", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\p1"},
    {worker_id: "w2", alias: "two", state: "idle", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\p2"},
  ];
  const panel = makePanel(dom, () => list);
  t.after(() => panel.stop());

  await panel.open();
  await tick();

  const listEl = dom.select("#workers-list");
  // Simulate browser blurring a moved node during insertBefore so we also verify explicit focus restoration.
  const origInsertBefore = listEl.insertBefore.bind(listEl);
  listEl.insertBefore = (el, before) => {
    if (dom.document.activeElement && el.contains(dom.document.activeElement)) {
      dom.document.activeElement = null;
    }
    return origInsertBefore(el, before);
  };

  // Enter manage mode and focus w2's checkbox.
  dom.select("#workers-manage").fire("click");
  const row1 = listEl.children[0];
  const row2 = listEl.children[1];
  const chk2 = row2.children[0];
  const btn2 = row2.children[1];
  chk2.focus();
  listEl.scrollTop = 95;
  assert.equal(dom.document.activeElement, chk2);

  // Prepend w3 and remove w1: w2 survives with identical row/checkbox/button and keeps checkbox focus!
  list = [
    {worker_id: "w3", alias: "three", state: "idle", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\p3"},
    {worker_id: "w2", alias: "two-updated", state: "idle", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\p2"},
  ];
  await panel.refreshIfOpen();
  await tick();

  assert.equal(listEl.children.length, 2);
  assert.notEqual(listEl.children[0], row1);
  assert.equal(listEl.children[1], row2, "surviving row must be reused by worker_id");
  assert.equal(listEl.children[1].children[0], chk2, "surviving checkbox must be reused");
  assert.equal(listEl.children[1].children[1], btn2, "surviving button must be reused");
  assert.equal(dom.document.activeElement, chk2, "focused checkbox retains focus across add/remove");
  assert.equal(listEl.scrollTop, 95, "scrollTop survives add/remove");

  // Reorder [w3, w2] -> [w2, w3] while focusing w2's button: survives move AND recovers focus!
  btn2.focus();
  list = [
    {worker_id: "w2", alias: "two-updated", state: "idle", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\p2"},
    {worker_id: "w3", alias: "three", state: "idle", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\p3"},
  ];
  await panel.refreshIfOpen();
  await tick();

  assert.equal(listEl.children[0], row2);
  assert.equal(listEl.children[0].children[1], btn2);
  assert.equal(dom.document.activeElement, btn2, "focused button survives reordering");
  assert.equal(listEl.scrollTop, 95);

  // Transition w2 from idle -> running while its checkbox is focused: checkbox becomes disabled and is NOT re-focused.
  chk2.focus();
  list = [
    {worker_id: "w2", alias: "two-updated", state: "running", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\p2"},
    {worker_id: "w3", alias: "three", state: "idle", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\p3"},
  ];
  await panel.refreshIfOpen();
  await tick();
  assert.equal(chk2.disabled, true);
  assert.equal(listEl.children[0], row2);
});

test("workersPanel stop clears in-flight refresh state and dialog close/reopen preserves hide-and-reuse", async t => {
  const dom = installWorkersDOM(t);
  let scope = {active: true};
  let listCalls = 0;
  let holdFirstList = null;
  const list = [
    {worker_id: "w1", alias: "alpha", state: "running", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\p1"},
  ];

  const panel = workersPanel({
    api: async path => {
      if (path.startsWith("/api/workers/list")) {
        listCalls++;
        if (listCalls === 1) {
          holdFirstList = deferred();
          return holdFirstList.promise;
        }
        return {items: list, interactions: []};
      }
      return {worker: list[0], summary: {turn_count: 0, turns_seconds: 0, wall_seconds: 0, attention_count: 0}, turns: []};
    },
    post: async () => ({}),
    listen: (el, evt, fn) => el.addEventListener(evt, fn),
    session: () => scope,
    notice: () => {},
    confirm: () => true,
  });
  t.after(() => panel.stop());

  // Start opening; pagehide/stop arrives while first list fetch is still in flight.
  const firstOpen = panel.open();
  assert.equal(dom.select("#workers-refresh").disabled, true);
  scope.active = false;
  panel.stop();
  assert.equal(dom.select("#coding-workers").open, false);
  assert.equal(dom.select("#workers-refresh").disabled, false, "stop() must not leave refresh button stuck disabled");

  // New session starts (e.g. pageshow persisted) and user reopens dialog via open button (hide-and-reuse).
  scope = {active: true};
  dom.select("#workers-open").fire("click");
  await tick();
  await tick();
  assert.equal(dom.select("#coding-workers").open, true);
  assert.equal(dom.select("#workers-list").children.length, 1);

  // Late response from the pre-stop fetch is ignored cleanly.
  holdFirstList.resolve({items: [], interactions: []});
  await firstOpen;
  await tick();
  assert.equal(dom.select("#workers-list").children.length, 1);

  // Normal dialog close stops polling while keeping listeners alive for subsequent reopen.
  dom.select("#workers-close").fire("click");
  assert.equal(dom.select("#coding-workers").open, false);
  dom.select("#workers-open").fire("click");
  await tick();
  await tick();
  assert.equal(dom.select("#coding-workers").open, true);
  assert.equal(listCalls, 3);
});
