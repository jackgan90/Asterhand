import test from "node:test";
import assert from "node:assert/strict";
import {deferred, domFixture} from "./web-fixture.mjs";
import {createRouter} from "../web/shell/router.mjs";
import {createViewLifecycle} from "../web/shell/view-lifecycle.mjs";
import {createCloseGuard} from "../web/shell/close-guard.mjs";
import {createConfirmDialog} from "../web/platform/confirm-dialog.mjs";
import {copyText} from "../web/platform/clipboard.mjs";
import {createTitlebar, isPrimaryMod} from "../web/shell/titlebar.mjs";
import {getLocale, setLocale, t} from "../web/sharedweb/i18n.mjs";

const a = "command_a_00000001", b = "command_b_00000002";
const first = {view: "commands", command_id: a};
const second = {view: "commands", command_id: b};

test("AC-09: native deep links focus an existing draft, cancel a switch behind settings and keep the URL", async ctx => {
  const original = globalThis.location;
  const url = new URL("https://fixture.invalid/path?test=1#original");
  globalThis.location = url;
  ctx.after(() => { globalThis.location = original; });
  const visits = [], prompts = [];
  let selected, focused = 0, allow = false;
  const router = createRouter({
    activate(route) {
      visits.push(route);
      if (route.command_id) selected = route.command_id;
    },
    canLeave: () => true,
    commands: {
      currentCommand: () => selected,
      focusCommand: () => { focused++; },
      canSwitchCommand(id) {
        if (!selected) return true;
        prompts.push(id);
        return allow;
      },
    },
  });
  assert.equal(await router.navigate(), true);
  assert.deepEqual(router.current(), {view: "nodes"});
  assert.equal(await router.navigate({view: "settings", command_id: a}), true);
  assert.deepEqual(router.current(), first);
  await router.navigate(first);
  assert.equal(focused, 1);
  assert.deepEqual(visits, [{view: "nodes"}, first]);
  await router.navigate({view: "settings"});
  await router.navigate({});
  assert.equal(await router.navigate(second), false);
  assert.equal(selected, a);
  assert.deepEqual(router.current(), {view: "settings"});
  await router.navigate(first);
  assert.equal(focused, 2);
  assert.deepEqual(visits.at(-1), {view: "commands"});
  assert.deepEqual(prompts, [b]);
  allow = true;
  assert.equal(await router.navigate(second), true);
  assert.deepEqual(visits.at(-1), second);
  assert.equal(selected, b);
  for (const target of [{view: "transfers"}, {view: "workers", command_id: a}, {view: "commands", command_id: "bad"}]) {
    assert.equal(await router.navigate(target), false);
    assert.deepEqual(router.current(), second);
  }
  assert.equal(globalThis.location.href, "https://fixture.invalid/path?test=1#original");
});

test("serialized routing rejects stale command choices, respects canLeave and stops on dispose", async () => {
  const began = deferred(), choice = deferred(), visits = [];
  let selected = a;
  const router = createRouter({
    activate: route => visits.push(route),
    canLeave: route => route.view !== "workers",
    commands: {
      currentCommand: () => selected,
      canSwitchCommand() { began.resolve(); return choice.promise; },
    },
  });
  await router.navigate(first);
  const switching = router.navigate(second);
  await began.promise;
  const behind = router.navigate({view: "workers"});
  selected = undefined;
  choice.resolve(true);
  assert.equal(await switching, false);
  assert.equal(await behind, false);
  router.dispose();
  assert.equal(await router.navigate({view: "settings"}), false);
  assert.deepEqual(visits, [{view: "commands"}]);
});

test("mounted views keep draft state, pause on minimize and coalesce hidden domain changes", async () => {
  const events = [], services = {};
  const lifecycle = createViewLifecycle({
    commands: {
      mount(value) { assert.equal(value, services); events.push("mount"); },
      activate: () => events.push("activate"),
      deactivate: () => events.push("deactivate"),
      setVisible: visible => events.push(visible),
      changed: domain => events.push(domain),
      canLeave: next => next.view !== "workers",
      relocalize: () => events.push("translate"),
      dispose: () => events.push("dispose"),
    },
    settings: {},
  }, services);
  const router = createRouter(lifecycle);
  await router.navigate(first);
  lifecycle.changed("commands");
  assert.equal(await router.navigate({view: "workers"}), false);
  await router.navigate({view: "settings"});
  lifecycle.changed("settings");
  lifecycle.changed("settings");
  lifecycle.relocalize();
  await router.navigate({view: "commands"});
  lifecycle.setVisible(false);
  lifecycle.changed("commands");
  lifecycle.changed("commands");
  lifecycle.setVisible(false);
  assert.deepEqual(events, ["mount", "activate", true, "commands", false, "deactivate",
    "translate", "activate", true, "settings", false]);
  lifecycle.setVisible(true);
  lifecycle.dispose();
  lifecycle.dispose();
  lifecycle.changed("roles");
  assert.deepEqual(events.slice(-5), [true, "commands", false, "deactivate", "dispose"]);
});

test("close guard shares a pending decision and rechecks every dirty revision before save or discard", async () => {
  const prompts = [];
  let choice = deferred(), revision = 1, dirty = true, saved = 0;
  const guard = createCloseGuard({choose(options) { prompts.push(options); return choice.promise; }});
  assert.equal(await guard.request(), true);
  guard.register(() => ({revision, dirty, save: async () => { saved++; dirty = false; return true; }}));
  const result = guard.request();
  assert.equal(guard.request(), result);
  assert.equal(prompts.length, 1);
  assert.equal(prompts[0].save, true);
  revision++;
  choice.resolve("confirm");
  assert.equal(await result, false);
  choice = deferred();
  const retry = guard.request();
  choice.resolve("save");
  assert.equal(await retry, true);
  assert.equal(saved, 1);
  guard.register(() => ({dirty: true, save: () => false}));
  assert.equal(await guard.request(), false);
});

test("recording, pending submissions and sensitive fields require an explicit discard", async () => {
  const prompts = [];
  let answer = "cancel";
  const guard = createCloseGuard({choose(options) { prompts.push(options); return answer; }});
  for (const [state, key] of [
    [{dirty: true}, "web.management.close_discard"],
    [{recording: true}, "web.management.close_sensitive"],
    [{sensitive: true}, "web.management.close_sensitive"],
    [{pending: true, sensitive: true}, "web.management.close_pending"],
  ]) {
    const remove = guard.register(() => state);
    assert.equal(await guard.request(), false);
    assert.equal(prompts.at(-1).messageKey, key);
    assert.equal(prompts.at(-1).save, false);
    remove();
  }
  answer = "confirm";
  guard.register(() => ({dirty: true}));
  assert.equal(await guard.request(), true);
  guard.dispose();
  assert.equal(await guard.request(), false);
});

test("asynchronous themed modal relocalizes in place, serializes prompts and cancels on Escape or dispose", async ctx => {
  const {document, select} = domFixture();
  document.body = select("body");
  const previous = getLocale();
  ctx.after(() => setLocale(previous));
  setLocale("en-US");
  const dialog = createConfirmDialog(document);
  const options = {messageKey: "web.management.close_dirty", save: true};
  const first = dialog.choose(options);
  const second = dialog.confirm(options);
  const modal = document.body.lastChild;
  const [cancel, discard, save] = modal.querySelectorAll("button");
  assert.equal(modal.tagName, "DIALOG");
  assert.equal(modal.open, true);
  assert.equal(cancel.autofocus, true);
  assert.equal(save.hidden, false);
  const label = modal.getAttribute("aria-label");
  setLocale("zh-CN");
  assert.notEqual(modal.getAttribute("aria-label"), label);
  assert.equal(save.textContent, t("web.management.save"));
  save.fire("click");
  assert.equal(await first, "save");
  assert.equal(save.hidden, true);
  modal.close();
  assert.equal(await second, false);
  const stale = dialog.confirm(options, () => false);
  discard.fire("click");
  assert.equal(await stale, false);
  const valid = dialog.confirm(options);
  discard.fire("click");
  assert.equal(await valid, true);
  const waiting = dialog.confirm(options);
  dialog.dispose();
  assert.equal(await waiting, false);
  assert.equal(document.body.children.length, 0);
});

test("title bar follows native insets, platform keyboard conventions and host drag actions", () => {
  const {document, select} = domFixture();
  document.documentElement.style = {setProperty(key, value) { this[key] = value; }};
  const events = [];
  const bar = createTitlebar(document, {
    startWindowDrag: () => events.push("drag"), windowAction: action => events.push(action),
  });
  const root = document.documentElement, controls = select(".desktop-controls"), title = select(".desktop-titlebar");
  const keys = {metaKey: true, ctrlKey: false};
  const drag = () => title.dispatchEvent(Object.assign(new Event("mousedown"), {button: 0}));
  title.closest = () => null;
  controls.closest = () => controls;
  controls.dataset.action = "minimize";
  bar.update({name: "Mac", platform: "macos", chrome: {controls_position: "native-left"}});
  assert.equal(controls.hidden, true);
  assert.equal(root.style["--titlebar-inset-left"], "76px");
  assert.equal(isPrimaryMod(keys, root.dataset.platform), true);
  drag();
  bar.update({name: "A", instance: "dev1", platform: "windows", chrome: {controls_position: "right"}});
  assert.equal(controls.hidden, false);
  assert.equal(isPrimaryMod(keys, root.dataset.platform), false);
  assert.equal(isPrimaryMod({ctrlKey: true}, root.dataset.platform), true);
  assert.match(document.title, /dev1/);
  drag();
  controls.fire("click");
  bar.dispose();
  controls.fire("click");
  assert.deepEqual(events, ["drag", "minimize"]);
});

test("clipboard is write-only and reports a localized failure on permission denial", async () => {
  const writes = [];
  await copyText("text", {writeText: text => writes.push(text)});
  assert.deepEqual(writes, ["text"]);
  await assert.rejects(copyText("other", {writeText() { throw new Error("denied"); }}),
    {message: t("web.management.clipboard_failed")});
});
