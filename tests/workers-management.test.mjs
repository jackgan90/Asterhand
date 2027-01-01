import test from "node:test";
import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {workerView} from "../web/management-workers.mjs";
import {viewClient} from "../web/platform/view-client.mjs";
import {createViewLifecycle} from "../web/shell/view-lifecycle.mjs";
import {createCloseGuard} from "../web/shell/close-guard.mjs";
import {clockFixture, deferred, domFixture, tick} from "./web-fixture.mjs";

const worker = (worker_id, state = "idle") => ({
  worker_id, state, alias: worker_id, harness_id: "codex", workspace_root: "D:\\repo", access_mode: "read_only",
});
const pending = (request_id, worker_id) => ({
  request_id, worker_id, kind: "approval", harness_id: "codex", command: "build",
  workspace_root: "D:\\repo", visible_to_human: true,
});
const page = (items, next_cursor = "") => ({items, next_cursor, has_more: Boolean(next_cursor)});

function mount(t, handle) {
  const dom = domFixture();
  const clock = clockFixture();
  const before = {document: globalThis.document, setTimeout, clearTimeout};
  globalThis.document = dom.document;
  globalThis.setTimeout = clock.setTimeout;
  globalThis.clearTimeout = clock.clearTimeout;
  const calls = [], badges = [], notices = [];
  const admin = {
    request: async (op, payload) => {
      calls.push({op, payload});
      return handle(op, payload);
    },
  };
  const shell = {
    badge: (view, state) => badges.push({view, ...state}),
    context: () => ({
      ...viewClient(admin),
      actions: {confirm: async () => true},
      listen: (target, name, listener) => target.addEventListener(name, listener),
      session: () => ({active: true}),
      notice: message => notices.push(message),
    }),
  };
  const root = dom.select("#coding-workers");
  root.showModal = () => assert.fail("desktop worker view opened a dialog");
  const close = {choice: "cancel", prompts: []};
  const guard = createCloseGuard({choose: options => {
    close.prompts.push(options);
    return close.choice;
  }});
  const lifecycle = createViewLifecycle({workers: workerView(shell), settings: {}}, {
    admin, onCloseCheck: check => {
      close.state = check;
      return guard.register(check);
    },
  });
  t.after(() => {
    lifecycle.dispose();
    guard.dispose();
    Object.assign(globalThis, before);
    assert.deepEqual(notices, []);
  });
  lifecycle.activate({view: "workers"});
  return {...dom, clock, calls, badges, lifecycle, guard, close, list: dom.select("#workers-list"), queue: dom.select("#workers-interactions")};
}

function closeFixture(t, requests, action) {
  return mount(t, (op, payload) => {
    if (op === "workers.interactions_list") return page([...requests]);
    if (op === "workers.list") return page([worker("w")]);
    if (op === "workers.get") return {worker: worker("w"), turns: []};
    return action(op, payload);
  });
}

test("worker close guard protects ordinary answers across views and pending decisions", async t => {
  const requests = [{...pending("input", "w"), kind: "input", questions: [{id: "q", question: "Question"}]}];
  const reply = deferred();
  const h = closeFixture(t, requests, () => reply.promise);
  await tick();
  assert.equal(await h.guard.request(), true);
  const input = () => h.queue.querySelectorAll(".workers-int-input")[0];
  input().value = "draft";
  input().fire("input");
  h.lifecycle.activate({view: "settings"});
  assert.equal(await h.guard.request(), false);
  assert.equal(h.close.prompts.at(-1).messageKey, "web.management.close_discard");
  h.lifecycle.activate({view: "workers"});
  await tick();
  assert.equal(input().value, "draft");
  h.queue.querySelectorAll(".workers-int-actions")[0].children[0].fire("click");
  h.lifecycle.setVisible(false);
  assert.equal(await h.guard.request(), false);
  assert.equal(h.close.prompts.at(-1).messageKey, "web.management.close_pending");
  requests.pop();
  reply.resolve({resolved: {request_id: "input"}});
  await tick();
  assert.equal(await h.guard.request(), true);
});

test("worker close guard never exposes secrets and rejects stale consent after editing", async t => {
  const h = closeFixture(t, [{...pending("secret", "w"), kind: "input",
    questions: [{id: "token", question: "Token", is_secret: true, options: [{label: "private-option"}]}],
  }]);
  await tick();
  const input = h.queue.querySelectorAll(".workers-int-secret")[0];
  input.value = "private-answer";
  input.fire("input");
  const initial = h.close.state();
  assert.deepEqual(initial, {dirty: false, sensitive: true, pending: false, revision: initial.revision});
  const decision = deferred();
  h.close.choice = decision.promise;
  const attempt = h.guard.request();
  input.value = "private-update";
  input.fire("input");
  assert.ok(h.close.state().revision > initial.revision);
  decision.resolve("confirm");
  assert.equal(await attempt, false);
  assert.equal(h.close.prompts.at(-1).messageKey, "web.management.close_sensitive");
  input.value = "";
  input.fire("input");
  assert.equal(await h.guard.request(), true);
  h.queue.querySelectorAll(".workers-int-opt")[0].fire("click");
  h.close.choice = "cancel";
  assert.equal(await h.guard.request(), false);
  assert.equal(h.close.prompts.at(-1).messageKey, "web.management.close_sensitive");
  assert.doesNotMatch(JSON.stringify([h.close.state(), h.close.prompts]), /private-/);
});

test("worker close guard protects unverified archive receipts until explicit reconciliation", async t => {
  const first = deferred();
  const attempts = [];
  const h = closeFixture(t, [], (op, payload) => {
    assert.equal(op, "workers.close_batch");
    attempts.push(payload.items);
    return attempts.length === 1 ? first.promise : {results: [{receipt: {state: "completed"}}]};
  });
  await tick();
  h.select("#workers-manage").fire("click");
  const checkbox = h.list.children[0].children[0];
  checkbox.checked = true;
  checkbox.fire("change");
  h.select("#workers-archive-selected").fire("click");
  await tick();
  assert.equal(attempts.length, 1);
  const decision = deferred();
  h.close.choice = decision.promise;
  const attempt = h.guard.request();
  first.reject(new Error("lost response"));
  await tick();
  decision.resolve("confirm");
  assert.equal(await attempt, false);
  h.lifecycle.activate({view: "settings"});
  h.close.choice = "cancel";
  assert.equal(await h.guard.request(), false);
  assert.equal(h.close.prompts.at(-1).messageKey, "web.management.close_pending");
  h.lifecycle.activate({view: "workers"});
  await tick();
  h.select("#workers-manage").fire("click");
  h.select("#workers-archive-results").querySelectorAll(".workers-retry-check")[0].fire("click");
  await tick();
  assert.deepEqual(attempts[1], attempts[0]);
  assert.equal(await h.guard.request(), true);
});

test("desktop loads all cursor pages, only requests selected details and patches rows in place", async t => {
  const gate = deferred();
  const rows = Array.from({length: 36}, (_, i) => worker("w-" + i, i === 0 ? "running" : "idle"));
  rows.at(-1).harness_id = "claude-code";
  const requests = [pending("approval-1", "w-35"), pending("approval-2", "w-35")];
  const h = mount(t, async (op, payload) => {
    if (op === "workers.interactions_list") {
      return payload.cursor ? page(requests.slice(1)) : page(requests.slice(0, 1), "next-approval");
    }
    if (op === "workers.list") {
      if (!payload.cursor) return page(rows.slice(0, 7), "next-workers");
      await gate.promise;
      return page(rows.slice(7));
    }
    if (op === "workers.get") {
      return {worker: {...rows.find(row => row.worker_id === payload.worker_id), role_hint: "x".repeat(67000)}, turns: []};
    }
    throw new Error(op);
  });
  await tick();
  assert.deepEqual(h.badges.at(-1), {view: "workers", warning: true, count: 2}, "queue is independent of the second directory page");
  assert.equal(h.queue.hidden, false);
  assert.equal(h.list.children.length, 0, "a partial directory cannot invalidate selections");
  gate.resolve();
  await tick();
  assert.equal(h.list.children.length, 36);
  const detailIDs = () => h.calls.filter(c => c.op === "workers.get").map(c => c.payload.worker_id);
  assert.deepEqual(detailIDs(), ["w-0"]);
  assert.deepEqual(h.calls.filter(c => c.op === "workers.list").map(c => c.payload),
    [{include_closed: false, cursor: ""}, {include_closed: false, cursor: "next-workers"}]);
  assert.deepEqual(h.calls.filter(c => c.op === "workers.interactions_list").map(c => c.payload.cursor), ["", "next-approval"]);
  const row = h.list.children[35], button = row.children[1];
  assert.equal(row.querySelectorAll(".worker-pending")[0].textContent, "2");
  assert.equal(row.querySelectorAll("svg")[0].dataset.harness, "claude-code");
  button.fire("click");
  await tick();
  assert.deepEqual(detailIDs(), ["w-0", "w-35"]);
  assert.equal(h.select("#workers-detail").querySelectorAll(".worker-role-hint-body")[0].textContent.length, 67000);
  h.select("#workers-manage").fire("click");
  assert.equal(h.list.children[0].children[0].disabled, true);
  row.children[0].checked = true;
  row.children[0].fire("change");
  button.focus();
  h.list.scrollTop = 91;
  rows.reverse();
  requests.pop();
  h.lifecycle.changed("workers");
  await tick();
  assert.equal(h.list.children[0], row);
  assert.equal(row.children[0].checked, true);
  assert.equal(h.document.activeElement, button);
  assert.equal(h.list.scrollTop, 91);
  assert.equal(row.querySelectorAll(".worker-pending")[0].textContent, "1");
  assert.deepEqual(detailIDs(), ["w-0", "w-35", "w-35"]);
});

test("minimize and deactivate pause polling and invalidate partially loaded worker pages", async t => {
  const first = deferred();
  let paused = false;
  const h = mount(t, (op, payload) => {
    if (op === "workers.interactions_list") return page([]);
    if (op === "workers.list") return paused ? first.promise : page([worker("current")]);
    if (op === "workers.get") return {worker: worker(payload.worker_id), turns: []};
    throw new Error(op);
  });
  await tick();
  assert.ok(h.clock.timers.size > 0);
  paused = true;
  h.lifecycle.changed("workers");
  h.lifecycle.setVisible(false);
  const count = h.calls.length;
  first.resolve(page([worker("stale")], "stale-cursor"));
  await tick();
  assert.equal(h.calls.length, count);
  assert.equal(h.clock.timers.size, 0);
  h.lifecycle.changed("workers");
  assert.equal(h.calls.length, count);
  paused = false;
  h.lifecycle.setVisible(true);
  await tick();
  assert.ok(h.calls.length > count);
  assert.equal(h.list.children[0].dataset.workerId, "current");
  h.lifecycle.activate({view: "settings"});
  assert.equal(h.clock.timers.size, 0);
});

test("desktop approval changes retain the 400 ms guard and collapse scrubs live password input", async t => {
  let now = 10000;
  t.mock.method(Date, "now", () => now);
  const requests = [pending("first", "w"), {
    ...pending("secret", "w"), kind: "input",
    questions: [{id: "token", question: "Token", is_secret: true}],
  }];
  const h = mount(t, (op, payload) => {
    if (op === "workers.interactions_list") return page([...requests]);
    if (op === "workers.list") return page([worker("w")]);
    if (op === "workers.get") return {worker: worker("w"), turns: []};
    if (op === "workers.interaction_decide") {
      requests.shift();
      return {resolved: {request_id: payload.request_id}};
    }
    throw new Error(op);
  });
  await tick();
  const actions = () => h.queue.children.at(-1);
  const password = () => h.queue.querySelectorAll(".workers-int-secret")[0];
  const toggle = () => h.queue.querySelectorAll(".workers-int-toggle")[0].fire("click");
  assert.equal(actions().className, "workers-int-actions");
  assert.equal(actions().parentElement, h.queue);
  assert.equal(h.queue.querySelectorAll(".workers-int-body").length, 1);
  actions().children[0].fire("click");
  await tick();
  assert.equal(actions().children[0].disabled, true);
  assert.equal(password().type, "password");
  password().value = "not-for-drafts";
  actions().children[0].fire("click");
  assert.equal(h.calls.filter(call => call.op === "workers.interaction_decide").length, 1);
  now += 400;
  await h.clock.fire(400);
  assert.equal(actions().children[0].disabled, false);
  const input = password();
  h.lifecycle.changed("workers");
  await tick();
  assert.equal(password(), input);
  assert.equal(input.value, "not-for-drafts");
  toggle();
  assert.equal(h.queue.dataset.collapsed, "true");
  assert.equal(password(), undefined);
  assert.equal(input.value, "");
  h.lifecycle.changed("workers");
  await tick();
  assert.equal(password(), undefined);
  toggle();
  assert.equal(password().type, "password");
  assert.equal(password().value, "");
  assert.deepEqual(h.badges.at(-1), {view: "workers", warning: true, count: 1});
});

test("desktop worker layout bounds the queue and keeps decisions outside the scrollable pane", () => {
  const css = readFileSync(new URL("../web/management-workers.css", import.meta.url), "utf8");
  assert.match(css, /max-height: min\(34vh, 260px\)/);
  assert.match(css, /\.workers-interactions\[data-collapsed="true"\] \{[^}]*height: 36px/);
  assert.match(css, /\.workers-int-body \{[^}]*overflow-y: auto/);
  assert.match(css, /\.workers-interactions > \.workers-int-actions \{[^}]*grid-column: 2/);
  assert.match(css, /clamp\(270px, var\(--workers-sidebar-width, 284px\), 300px\)/);
});
