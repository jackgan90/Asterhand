import test from "node:test";
import assert from "node:assert/strict";
import {desktopShortcut} from "../web/desktop-shortcut.mjs";
import {setLocale} from "../web/sharedweb/i18n.mjs";
import {domFixture, tick} from "./web-fixture.mjs";

setLocale("zh-CN");

function mountShortcut(t, api, post) {
  const dom = domFixture();
  const field = dom.select("#desktop-shortcut-field");
  const input = dom.select("#desktop-shortcut");
  const status = dom.select("#desktop-shortcut-status");
  input.type = "checkbox";
  const prevDoc = Object.getOwnPropertyDescriptor(globalThis, "document");
  Object.defineProperty(globalThis, "document", {value: dom.document, configurable: true, writable: true});
  t.after(() => {
    if (prevDoc) Object.defineProperty(globalThis, "document", prevDoc);
    else delete globalThis.document;
  });
  const controller = desktopShortcut(api, post);
  return {dom, field, input, status, controller};
}

test("desktopShortcut hides on unsupported platforms and disables on uninstalled builds", async t => {
  let snapshot = {supported: false, available: false, enabled: false};
  const ui = mountShortcut(t, async () => snapshot, async () => { throw new Error("unexpected post"); });

  await ui.controller.open();
  assert.equal(ui.field.hidden, true);
  assert.equal(ui.input.disabled, true);

  snapshot = {supported: true, available: false, enabled: false, reason: "not_installed", message_key: "status.desktop.shortcut_not_installed"};
  await ui.controller.open();
  assert.equal(ui.field.hidden, false);
  assert.equal(ui.input.disabled, true);
  assert.equal(ui.input.checked, false);
  assert.equal(ui.status.textContent, "仅正式安装版本可管理桌面图标。");

  setLocale("en-US");
  t.after(() => setLocale("zh-CN"));
  ui.controller.relocalize();
  assert.equal(ui.status.textContent, "Desktop icon management is available only in installed builds.");
});

test("desktopShortcut toggles immediately, handles 409 conflicts, and reconciles lost replies", async t => {
  const posts = [];
  let getReply = {supported: true, available: true, enabled: false, conflict: false};
  let postHandler;
  const ui = mountShortcut(
    t,
    async () => structuredClone(getReply),
    async (_path, body) => {
      posts.push(structuredClone(body));
      return postHandler(body);
    },
  );

  await ui.controller.open();
  assert.equal(ui.field.hidden, false);
  assert.equal(ui.input.disabled, false);
  assert.equal(ui.input.checked, false);

  // Successful immediate ON toggle keeps input enabled while in flight (no flicker).
  let resolveToggle;
  postHandler = () => new Promise(resolve => { resolveToggle = resolve; });
  ui.input.checked = true;
  ui.input.fire("change");
  assert.equal(ui.input.disabled, false);
  assert.equal(ui.field.getAttribute("aria-busy"), "true");
  resolveToggle({supported: true, available: true, enabled: true, conflict: false, last_operation: posts.at(-1).operation_id});
  await tick();
  assert.equal(ui.field.getAttribute("aria-busy"), "false");
  assert.equal(posts.length, 1);
  assert.equal(posts[0].enabled, true);
  assert.equal(ui.input.checked, true);
  assert.equal(ui.status.textContent, "在当前用户桌面创建或移除快捷方式。");

  // 409 external conflict reverts checkbox and paints error tone.
  postHandler = async () => {
    const err = new Error("Conflict");
    err.status = 409;
    err.messageKey = "err.launch.shortcut_conflict";
    err.details = {shortcut: {supported: true, available: true, enabled: false, conflict: true, message_key: "err.launch.shortcut_conflict"}};
    throw err;
  };
  ui.input.checked = true;
  ui.input.fire("change");
  await tick();
  assert.equal(ui.input.checked, false);
  assert.equal(ui.status.dataset.tone, "error");
  assert.equal(ui.status.textContent, "桌面已存在非本安装的同名快捷方式，为安全起见未覆盖");

  // Lost network response keeps pending operation_id for same-direction retry and reconciles on reopen.
  postHandler = async () => { throw new Error("network dropped"); };
  ui.input.checked = true;
  ui.input.fire("change");
  await tick();
  const droppedId = posts.at(-1).operation_id;

  ui.input.checked = true;
  ui.input.fire("change");
  await tick();
  assert.equal(posts.at(-1).operation_id, droppedId);

  getReply = {supported: true, available: true, enabled: true, conflict: false, last_operation: droppedId};
  await ui.controller.open();
  assert.equal(ui.input.checked, true);
  assert.equal(ui.status.dataset.tone, undefined);
  assert.equal(ui.status.textContent, "在当前用户桌面创建或移除快捷方式。");
});

test("desktopShortcut queues latest toggle while a request is in flight without dropping clicks", async t => {
  const posts = [];
  let resolveFirst;
  let call = 0;
  const ui = mountShortcut(
    t,
    async () => ({supported: true, available: true, enabled: false, conflict: false}),
    async (_path, body) => {
      posts.push(structuredClone(body));
      call += 1;
      if (call === 1) return new Promise(resolve => { resolveFirst = resolve; });
      return {supported: true, available: true, enabled: body.enabled, conflict: false, last_operation: body.operation_id};
    },
  );
  await ui.controller.open();

  // Rapid ON then OFF while first request is in flight.
  ui.input.checked = true;
  ui.input.fire("change");
  assert.equal(posts.length, 1);
  assert.equal(posts[0].enabled, true);

  ui.input.checked = false;
  ui.input.fire("change");
  assert.equal(posts.length, 1);
  assert.equal(ui.input.checked, false);

  resolveFirst({supported: true, available: true, enabled: true, conflict: false, last_operation: posts[0].operation_id});
  await tick(); await tick();
  assert.equal(posts.length, 2);
  assert.equal(posts[1].enabled, false);
  assert.equal(ui.input.checked, false);
});

test("desktopShortcut avoids snap-back while draining queue and verifies GET on unknown network failure", async t => {
  const posts = [];
  let getCalls = 0;
  let getReply = {supported: true, available: true, enabled: false, conflict: false};
  let postHandler;
  const ui = mountShortcut(
    t,
    async () => {
      getCalls += 1;
      return structuredClone(getReply);
    },
    async (_path, body) => {
      posts.push(structuredClone(body));
      return postHandler(body);
    },
  );
  await ui.controller.open();

  // Rapid ON -> OFF with deferred second POST must not snap UI back to true in between.
  let resolveFirst;
  let resolveSecond;
  let call = 0;
  postHandler = () => (++call === 1
    ? new Promise(resolve => { resolveFirst = resolve; })
    : new Promise(resolve => { resolveSecond = resolve; }));

  ui.input.checked = true;
  ui.input.fire("change");
  ui.input.checked = false;
  ui.input.fire("change");
  resolveFirst({supported: true, available: true, enabled: true, conflict: false, last_operation: posts[0].operation_id});
  await tick();
  assert.equal(posts.length, 2);
  assert.equal(posts[1].enabled, false);
  assert.equal(ui.input.checked, false, "checkbox must stay at queued OFF while second POST is in flight");

  resolveSecond({supported: true, available: true, enabled: false, conflict: false, last_operation: posts[1].operation_id});
  await tick();
  assert.equal(ui.input.checked, false);

  // Rapid ON -> OFF -> ON starting from false settles on true without redundant POST after first ON returns true.
  let resolveCycle;
  call = 0;
  postHandler = () => (++call === 1
    ? new Promise(resolve => { resolveCycle = resolve; })
    : Promise.reject(new Error("unexpected extra post")));
  ui.input.checked = true;
  ui.input.fire("change");
  ui.input.checked = false;
  ui.input.fire("change");
  ui.input.checked = true;
  ui.input.fire("change");
  resolveCycle({supported: true, available: true, enabled: true, conflict: false, last_operation: posts.at(-1).operation_id});
  await tick(); await tick();
  assert.equal(posts.length, 3);
  assert.equal(ui.input.checked, true);

  // Unknown network failure on first POST while OFF is queued checks GET before flushing queued OFF.
  const postsBeforeErr = posts.length;
  const getsBeforeErr = getCalls;
  let rejectDropped;
  let resolveFollowup;
  let errCall = 0;
  postHandler = () => (++errCall === 1
    ? new Promise((_, reject) => { rejectDropped = reject; })
    : new Promise(resolve => { resolveFollowup = resolve; }));

  ui.input.checked = false;
  ui.input.fire("change");
  ui.input.checked = true;
  ui.input.fire("change");
  getReply = {supported: true, available: true, enabled: false, conflict: false, last_operation: posts[postsBeforeErr].operation_id};
  rejectDropped(new Error("network dropped"));
  for (let i = 0; i < 6; i++) await tick();

  assert.equal(getCalls, getsBeforeErr + 1);
  assert.equal(posts.length, postsBeforeErr + 2);
  assert.equal(posts[postsBeforeErr + 1].enabled, true);
  assert.notEqual(posts[postsBeforeErr + 1].operation_id, posts[postsBeforeErr].operation_id);
  resolveFollowup({supported: true, available: true, enabled: true, conflict: false, last_operation: posts[postsBeforeErr + 1].operation_id});
  await tick();
  assert.equal(ui.input.checked, true);
});
