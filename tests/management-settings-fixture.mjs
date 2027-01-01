import assert from "node:assert/strict";

import {settingsView} from "../web/management-settings.mjs";
import {createCloseGuard} from "../web/shell/close-guard.mjs";
import {createConfirmDialog} from "../web/platform/confirm-dialog.mjs";
import {viewClient} from "../web/platform/view-client.mjs";
import {liveEditors} from "../web/sharedassets/live-editors.mjs";
import {getLocale, setLocale} from "../web/sharedweb/i18n.mjs";
import {clockFixture, domFixture, tick} from "./web-fixture.mjs";

const tabs = ["general", "roles", "model", "hotkey", "harnesses", "about"];
export const binding = key => ({key, modifiers: ["ctrl"]});

function setupDocument(ctx) {
  const {document, select} = domFixture(), clock = clockFixture();
  const win = new EventTarget();
  win.requestAnimationFrame = callback => clock.setTimeout(callback, 16);
  win.cancelAnimationFrame = id => clock.clearTimeout(id);
  const previous = {document: globalThis.document, window: globalThis.window,
    setTimeout: globalThis.setTimeout, clearTimeout: globalThis.clearTimeout};
  Object.assign(globalThis, {document, window: win, setTimeout: winTimeout, clearTimeout: id => clock.clearTimeout(id)});
  function winTimeout(fn, delay) { return clock.setTimeout(fn, delay); }
  const locale = getLocale();
  const restore = () => { Object.assign(globalThis, previous); setLocale(locale); };
  setLocale("en-US");
  const root = select("#settings"), scroller = select(".settings-panes");
  root.tagName = "SECTION";
  root.dataset.tab = "general";
  const buttons = tabs.map(id => {
    const button = select("#tab-" + id);
    button.dataset.tabTarget = id;
    return button;
  });
  const panes = [...tabs, "hotkey"].map(id => {
    const pane = document.createElement("section");
    pane.dataset.pane = id;
    return pane;
  });
  root.querySelector = select;
  root.querySelectorAll = query => query === "[data-pane]" ? panes : buttons;
  select("#web-search-settings");
  const frost = select("#frost");
  frost.value = "frost";
  document.querySelectorAll = query => query.includes("ui-theme") ? [frost] : [];
  const dialog = createConfirmDialog(document);
  const modal = document.body.lastChild;
  document.querySelector = query => query === ".management-confirm" ? modal : select(query);
  const choose = action => {
    assert.equal(modal.open, true);
    modal.querySelectorAll("button").find(button => button.dataset.choice === action).fire("click");
  };
  return {document, select, buttons, panes, scroller, clock, root, dialog, modal, choose, restore};
}

function backend() {
  const calls = [];
  const data = {
    node: {node_id: "node-a", version: "1.0", webview2_version: "139.15"},
    baseline: {
      config: {node_id: "node-a", name: "A", agent_runtime: "native", llm: {provider: "a", model: "m"}},
      providers: [{id: "a", name: "Provider", models: ["m", "n"]}], home: "C:\\Studio\\Node A", has_key: true, revision: "node-r",
      credential_revision: "key-r",
    },
    desktop: {supported: true, desired: {
      binding: binding("KeyK"), enabled: true, locale: "auto", theme_id: "star", revision: "desk-r",
    }},
    capture: {supported: true, hotkey_available: true, registration: "registered",
      desired: {binding: binding("KeyC"), enabled: true, hide_chat: false, revision: "shot-r"}},
    role: {role_id: "default", name: "Role", default: true, revision: "role-r", persona: "seed"},
    extra: [], permission: {supported: true}, search: {provider: "builtin", revision: "search-r"},
    probe: "running", credential: undefined, turns: [],
  };
  const harnessStatus = () => structuredClone({
    development: Boolean(data.node.development), revision: "policy-1",
    harnesses: data.harnesses || [], active_turns: data.turns,
  });
  async function request(op, body) {
    calls.push({op, body});
    switch (op) {
      case "node.info": return data.node;
      case "node.stop": case "shell.open_dir": return {};
      case "settings.get": return structuredClone(data.baseline);
      case "desktop.settings_get": return structuredClone(data.desktop);
      case "desktop.hotkey_check": return {};
      case "desktop.settings_save":
        if (body.expected_revision !== data.desktop.desired.revision) {
          throw {status: 409, messageKey: "err.quickinput.revision_conflict"};
        }
        Object.assign(data.desktop.desired, {binding: body.binding, enabled: body.enabled, theme_id: body.theme_id, revision: "saved"});
        return structuredClone(data.desktop);
      case "desktop.locale_save": return {...data.desktop, desired: {...data.desktop.desired, locale: body.locale}};
      case "desktop.shortcut_get": case "desktop.autostart_get": return {supported: true, available: true};
      case "desktop.capture_get": return structuredClone(data.capture);
      case "desktop.record_start": return {recording_id: "rec"};
      case "desktop.record_poll": case "desktop.record_cancel": return {};
      case "diagnostics.get": return data.probeRead?.promise ?? {state: data.probe};
      case "workspace.permission_get": return structuredClone(data.permission);
      case "workspace.web_search_get": return structuredClone(data.search);
      case "workspace.web_search_save": return {...data.search, has_key: false, revision: "search-next"};
      case "settings.save_credential":
        if (body.expected_credential_revision !== data.baseline.credential_revision) throw {status: 409, code: "revision_conflict"};
        return data.credential?.promise ?? {has_key: !body.delete, revision: "node-r", credential_revision: "key-next"};
      case "harnesses.status":
        await data.harnessRead?.promise;
        return harnessStatus();
      case "harnesses.policy_save":
        if (!body.confirmed_nodes) {
          throw {status: 409, details: {code: "dev_worker_confirmation_required", nodes: ["A"]}};
        }
        data.harnesses[0].collab_worker_enabled = body.collab_worker_enabled;
        return harnessStatus();
      case "roles.list": return {items: structuredClone([data.role, ...data.extra]), tools_supported: true,
        default_model: data.baseline.config.llm.model};
      case "roles.get": return structuredClone([data.role, ...data.extra].find(role => role.role_id === body.role_id));
      case "roles.archive": return {...data.extra[0], archived: true, revision: "archived"};
      case "roles.unarchive": return {...Object.assign(data.extra[0], {archived: false, revision: "restored"})};
      case "roles.patch": {
        const previous = [data.role, ...data.extra].find(role => role.role_id === body.role_id);
        assert.equal(body.expected_revision, previous.revision);
        return {...Object.assign(previous, body, {revision: "role-r2"})};
      }
      case "roles.create": return {...body, role_id: "r_0123456789abcdef", revision: "new"};
      case "automation.human_call":
        if (body.arguments.settings === "node") return {data: {revision: "node-r2", name: body.arguments.name}};
        return {data: {...data.capture, desired: {...data.capture.desired, ...body.arguments, revision: "shot-r2"}}};
      default: throw new Error("Unexpected operation " + op);
    }
  }
  return {data, calls, admin: {request}};
}

export async function mount(ctx, webview2Version = "") {
  const ui = setupDocument(ctx);
  const {data, calls, admin} = backend();
  const scope = {active: true}, badges = [], errors = [];
  const editors = liveEditors(), notices = [];
  const close = createCloseGuard(ui.dialog, {report: error => notices.push(error.message)});
  editors.attach();
  const shell = {
    webview2Version, info: () => data.node,
    badge(id, state) { assert.equal(id, "settings"); badges.push(state); },
    refreshNodes() {},
    context: () => ({
      ...viewClient(admin), actions: {confirm: ui.dialog.confirm}, session: () => scope,
      listen: (el, event, fn) => el.addEventListener(event, fn),
      guarded: fn => fn().catch(error => errors.push(error)), notice() {},
    }),
  };
  const view = settingsView(shell);
  const visits = [];
  view.mount({editors, admin, onCloseCheck: close.register, navigate: async target => {
    visits.push(target);
    view.setVisible(true);
    return true;
  }});
  ctx.after(() => {
    view.dispose();
    editors.stop();
    close.dispose();
    ui.dialog.dispose();
    ui.restore();
    assert.deepEqual(errors, []);
  });
  view.setVisible(true);
  await tick();
  async function show(tab) {
    ui.select("#tab-" + tab).fire("click");
    await tick();
  }
  return {...ui, view, close, editors, show, scope, badges, data, calls, visits, notices,
    requests: op => calls.filter(call => call.op === op).map(call => call.body)};
}
