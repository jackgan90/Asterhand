import test from "node:test";
import assert from "node:assert/strict";
import {desktopAutoStart} from "../web/desktop-autostart.mjs";
import {setLocale} from "../web/sharedweb/i18n.mjs";
import {domFixture, deferred, tick} from "./web-fixture.mjs";

setLocale("zh-CN");

function mountAutoStart(t, api, post) {
  const dom = domFixture();
  const field = dom.select("#desktop-autostart-field");
  const input = dom.select("#desktop-autostart");
  const status = dom.select("#desktop-autostart-status");
  input.type = "checkbox";
  const prevDoc = Object.getOwnPropertyDescriptor(globalThis, "document");
  Object.defineProperty(globalThis, "document", {value: dom.document, configurable: true, writable: true});
  t.after(() => {
    if (prevDoc) Object.defineProperty(globalThis, "document", prevDoc);
    else delete globalThis.document;
  });
  const controller = desktopAutoStart(api, post);
  return {dom, field, input, status, controller};
}

test("desktopAutoStart hides on unsupported platforms, disables when uninstalled, and warns on OS-disabled state", async t => {
  let snapshot = {supported: false, available: false, enabled: false};
  const ui = mountAutoStart(t, async () => snapshot, async () => { throw new Error("unexpected post"); });

  await ui.controller.open();
  assert.equal(ui.field.hidden, true);
  assert.equal(ui.input.disabled, true);

  snapshot = {supported: true, available: false, enabled: false, reason: "not_installed", message_key: "status.desktop.autostart_not_installed"};
  await ui.controller.open();
  assert.equal(ui.field.hidden, false);
  assert.equal(ui.input.disabled, true);
  assert.equal(ui.input.checked, false);
  assert.equal(ui.status.textContent, "仅正式安装版本可管理开机自动启动。");

  snapshot = {supported: true, available: true, enabled: false, disabled_by_os: true, reason: "disabled_by_os", message_key: "status.desktop.autostart_disabled_by_os"};
  await ui.controller.open();
  assert.equal(ui.field.hidden, false);
  assert.equal(ui.input.disabled, false);
  assert.equal(ui.input.checked, false);
  assert.equal(ui.status.dataset.tone, "warn");
  assert.equal(ui.status.textContent, "已在系统启动项设置中被禁用，重新开启即可恢复开机自动启动。");

  setLocale("en-US");
  t.after(() => setLocale("zh-CN"));
  ui.controller.relocalize();
  assert.equal(ui.status.textContent, "Disabled in your system startup settings. Turn this switch on to restore auto-start.");
});

test("desktopAutoStart handles conflicts, OS recovery, baseline-preserving lost replies, and late-response ordering", async t => {
  const posts = [];
  let getHandler = async () => ({supported: true, available: true, enabled: false, conflict: false, disabled_by_os: true, last_operation: "op-prev", message_key: "status.desktop.autostart_disabled_by_os"});
  let postHandler;
  const ui = mountAutoStart(
    t,
    async () => structuredClone(await getHandler()),
    async (_path, body) => {
      posts.push(structuredClone(body));
      return postHandler(body);
    },
  );

  await ui.controller.open();
  assert.equal(ui.input.checked, false);
  assert.equal(ui.status.dataset.tone, "warn");

  // 1. Dropped POST preserves operation_id across reopen while server still reports baseline op-prev.
  postHandler = async () => { throw new Error("network dropped"); };
  ui.input.checked = true;
  ui.input.fire("change");
  await tick();
  const droppedId = posts.at(-1).operation_id;

  getHandler = async () => ({supported: true, available: true, enabled: false, conflict: false, disabled_by_os: true, last_operation: "op-prev", message_key: "status.desktop.autostart_disabled_by_os"});
  await ui.controller.open();
  ui.input.checked = true;
  ui.input.fire("change");
  await tick();
  assert.equal(posts.at(-1).operation_id, droppedId, "retrying after reopen with unchanged last_operation must reuse operation_id");

  // Server changing last_operation to another op clears stale pending so next toggle uses a fresh ID.
  getHandler = async () => ({supported: true, available: true, enabled: false, conflict: false, disabled_by_os: false, last_operation: "op-other"});
  await ui.controller.open();
  postHandler = async body => ({supported: true, available: true, enabled: body.enabled, conflict: false, disabled_by_os: false, last_operation: body.operation_id});
  ui.input.checked = true;
  ui.input.fire("change");
  await tick();
  assert.notEqual(posts.at(-1).operation_id, droppedId);
  assert.equal(ui.input.checked, true);
  assert.equal(ui.status.dataset.tone, undefined);

  // 2. Dialog close + reopen preserves in-flight POST lock and applies it on resolution; stop() drops late pre-stop POST.
  const inflightPost = deferred();
  const secondPost = deferred();
  let call = 0;
  postHandler = () => (++call === 1 ? inflightPost.promise : secondPost.promise);
  ui.input.checked = false;
  ui.input.fire("change");
  await tick();
  ui.dom.select("#settings").fire("close");
  await ui.controller.open();
  assert.equal(ui.input.disabled, false, "reopening dialog while write is in flight must not disable switch");
  assert.equal(ui.field.getAttribute("aria-busy"), "true");
  inflightPost.resolve({supported: true, available: true, enabled: false, conflict: false, disabled_by_os: false, last_operation: posts.at(-1).operation_id});
  await tick();
  assert.equal(ui.input.disabled, false);
  assert.equal(ui.field.getAttribute("aria-busy"), "false");
  assert.equal(ui.input.checked, false);

  // Stop + reopen + newer toggle drops any late pre-stop POST.
  const preStopPost = deferred();
  postHandler = () => preStopPost.promise;
  ui.input.checked = true;
  ui.input.fire("change");
  await tick();
  ui.controller.stop();
  getHandler = async () => ({supported: true, available: true, enabled: true, conflict: false, disabled_by_os: false, last_operation: "op-1"});
  await ui.controller.open();
  postHandler = () => secondPost.promise;
  ui.input.checked = false;
  ui.input.fire("change");
  await tick();
  secondPost.resolve({supported: true, available: true, enabled: false, conflict: false, disabled_by_os: false, last_operation: posts.at(-1).operation_id});
  await tick();
  assert.equal(ui.input.checked, false);
  preStopPost.resolve({supported: true, available: true, enabled: true, conflict: false, disabled_by_os: false, last_operation: posts.at(-2).operation_id});
  await tick();
  assert.equal(ui.input.checked, false);

  // 3. Slow earlier GET resolving after a newer POST cannot overwrite newer state.
  const slowGet = deferred();
  getHandler = () => slowGet.promise;
  const openPromise = ui.controller.open();
  postHandler = async body => ({supported: true, available: true, enabled: body.enabled, conflict: false, disabled_by_os: false, last_operation: body.operation_id});
  ui.input.checked = true;
  ui.input.fire("change");
  await tick();
  assert.equal(ui.input.checked, true);
  slowGet.resolve({supported: true, available: true, enabled: false, conflict: false, disabled_by_os: false, last_operation: "op-old"});
  await openPromise;
  assert.equal(ui.input.checked, true);

  // 4. 409 external conflict reverts checkbox and paints error tone.
  postHandler = async () => {
    const err = new Error("Conflict");
    err.status = 409;
    err.messageKey = "err.launch.autostart_conflict";
    err.details = {autostart: {supported: true, available: true, enabled: false, conflict: true, message_key: "err.launch.autostart_conflict"}};
    throw err;
  };
  ui.input.checked = true;
  ui.input.fire("change");
  await tick();
  assert.equal(ui.input.checked, false);
  assert.equal(ui.status.dataset.tone, "error");
});

test("desktopAutoStart queues latest toggle while a request is in flight without dropping clicks", async t => {
  const posts = [];
  let resolveFirst;
  let call = 0;
  const ui = mountAutoStart(
    t,
    async () => ({supported: true, available: true, enabled: false, conflict: false, disabled_by_os: false}),
    async (_path, body) => {
      posts.push(structuredClone(body));
      call += 1;
      if (call === 1) return new Promise(resolve => { resolveFirst = resolve; });
      return {supported: true, available: true, enabled: body.enabled, conflict: false, disabled_by_os: false, last_operation: body.operation_id};
    },
  );
  await ui.controller.open();

  ui.input.checked = true;
  ui.input.fire("change");
  assert.equal(posts.length, 1);
  assert.equal(posts[0].enabled, true);

  ui.input.checked = false;
  ui.input.fire("change");
  assert.equal(posts.length, 1);
  assert.equal(ui.input.checked, false);

  resolveFirst({supported: true, available: true, enabled: true, conflict: false, disabled_by_os: false, last_operation: posts[0].operation_id});
  await tick(); await tick();
  assert.equal(posts.length, 2);
  assert.equal(posts[1].enabled, false);
  assert.equal(ui.input.checked, false);
});

test("desktopAutoStart avoids snap-back while draining queue and verifies GET on unknown network failure", async t => {
  const posts = [];
  let getCalls = 0;
  let getReply = {supported: true, available: true, enabled: false, conflict: false, disabled_by_os: false};
  let postHandler;
  const ui = mountAutoStart(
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
  resolveFirst({supported: true, available: true, enabled: true, conflict: false, disabled_by_os: false, last_operation: posts[0].operation_id});
  await tick();
  assert.equal(posts.length, 2);
  assert.equal(posts[1].enabled, false);
  assert.equal(ui.input.checked, false, "checkbox must stay at queued OFF while second POST is in flight");

  resolveSecond({supported: true, available: true, enabled: false, conflict: false, disabled_by_os: false, last_operation: posts[1].operation_id});
  await tick();
  assert.equal(ui.input.checked, false);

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
  resolveCycle({supported: true, available: true, enabled: true, conflict: false, disabled_by_os: false, last_operation: posts.at(-1).operation_id});
  await tick(); await tick();
  assert.equal(posts.length, 3);
  assert.equal(ui.input.checked, true);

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
  getReply = {supported: true, available: true, enabled: false, conflict: false, disabled_by_os: false, last_operation: posts[postsBeforeErr].operation_id};
  rejectDropped(new Error("network dropped"));
  for (let i = 0; i < 6; i++) await tick();

  assert.equal(getCalls, getsBeforeErr + 1);
  assert.equal(posts.length, postsBeforeErr + 2);
  assert.equal(posts[postsBeforeErr + 1].enabled, true);
  assert.notEqual(posts[postsBeforeErr + 1].operation_id, posts[postsBeforeErr].operation_id);
  resolveFollowup({supported: true, available: true, enabled: true, conflict: false, disabled_by_os: false, last_operation: posts[postsBeforeErr + 1].operation_id});
  await tick();
  assert.equal(ui.input.checked, true);
});
