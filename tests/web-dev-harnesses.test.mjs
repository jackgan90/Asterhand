import test from "node:test";
import assert from "node:assert/strict";
import {apiClient} from "../web/api-client.mjs";
import {harnessesSettings} from "../web/harnesses-settings.mjs";
import {getLocale, setLocale, t as translate} from "../web/sharedweb/i18n.mjs";
import {deferred, domFixture, tick} from "./web-fixture.mjs";

async function fixture(t, development = true, id = "codex") {
  const dom = domFixture();
  const previous = globalThis.document;
  const locale = getLocale();
  globalThis.document = dom.document;
  setLocale("zh-CN");
  t.after(() => {
    globalThis.document = previous;
    setLocale(locale);
  });
  const harness = {
    id, capabilities:{caller_managed:true, worker_managed:true, supports_worker:true},
    ...(id === "codex" ? {desktop_panel_enabled:false, desktop_panel_review_supported:true} : {}),
    ...(id === "antigravity" ? {desktop_panel_enabled:false, desktop_panel_review_supported:false} : {}),
    collab_worker_enabled:false, allow_workspace_write:false, mcp_observed:"conflict",
  };
  const status = () => ({development, revision:server.revision, harnesses:[structuredClone(harness)]});
  const requests = [], notices = [];
  const server = {nodes:[], revision:"r1"};
  const client = apiClient({fetch:async (path, options) => {
    if (path === "/api/harnesses/status") {
      const snapshot = status();
      await server.read?.promise;
      return {ok:true, json:async () => snapshot};
    }
    assert.equal(path, "/api/harnesses/policy");
    const body = JSON.parse(options.body);
    requests.push(body);
    await server.write?.promise;
    if (body.expected_revision && server.revision !== body.expected_revision) {
      return {ok:false, status:409, json:async () => ({code:"revision_conflict"})};
    }
    if (body.collab_worker_enabled && server.nodes.length &&
        JSON.stringify(body.confirmed_nodes) !== JSON.stringify(server.nodes)) {
      return {ok:false, status:409, json:async () => ({
        code:"dev_worker_confirmation_required", nodes:[...server.nodes],
      })};
    }
    Object.assign(harness, body);
    return {ok:true, json:async () => status()};
  }});
  const panel = harnessesSettings({
    ...client, session:() => ({active:true}), notice:msg => notices.push(msg),
    listen:(target, event, callback) => target.addEventListener(event, callback),
  });
  t.after(() => assert.deepEqual(notices, []));
  const settings = dom.select("#settings");
  settings.showModal();
  await panel.open();
  const card = dom.select("#harnesses-list").children[0];
  const switches = Object.fromEntries(card.querySelectorAll(".switch").map(el => [el.name, el]));
  async function toggle(input) {
    assert.ok(!input.disabled);
    input.checked = !input.checked;
    input.fire("change");
    await tick();
  }
  return {
    ...dom, settings, server, harness, requests, panel, card, switches, toggle,
    worker:switches.collab_worker_enabled, write:switches.allow_workspace_write,
    modal:dom.select("#harness-confirm"),
  };
}

test("test nodes only offer local worker settings and save a path without reconciling MCP", async t => {
  const {card, switches, requests, toggle, worker, write} = await fixture(t);
  assert.deepEqual(Object.keys(switches), ["collab_worker_enabled", "allow_workspace_write"]);
  assert.equal(card.querySelectorAll(".harness-issue")[0].hidden, true);
  assert.equal(write.parentElement.hidden, true);
  await toggle(worker);
  assert.equal(write.parentElement.hidden, false);
  await toggle(write);
  card.querySelectorAll(".harness-path-btn")[0].fire("click");
  const editor = card.querySelectorAll(".harness-path-editor")[0];
  editor.children[0].value = "  D:/programs/codex.exe  ";
  editor.children[1].fire("click");
  await tick();
  assert.equal(editor.hidden, true);
  await toggle(worker);
  assert.equal(write.parentElement.hidden, true);
  assert.deepEqual(requests, [
    {harness_id:"codex", collab_worker_enabled:true, expected_revision:"r1"},
    {harness_id:"codex", allow_workspace_write:true},
    {harness_id:"codex", manual_path:"D:/programs/codex.exe"},
    {harness_id:"codex", collab_worker_enabled:false},
  ]);
});

test("duplicate worker enable defaults to cancel, with no implicit write permission or retry", async t => {
  const {server, harness, requests, worker, write, modal, select, toggle, panel} = await fixture(t);
  server.nodes = ["A", "C"];
  await toggle(worker);
  assert.equal(modal.open, true);
  assert.equal(document.activeElement, select("#harness-confirm-cancel"));
  assert.equal(worker.disabled, true);
  assert.equal(worker.checked, false);
  assert.equal(write.parentElement.hidden, true);
  assert.match(select("#harness-confirm-title").textContent, /A.*C.*Codex/);
  setLocale("en-US");
  panel.relocalize();
  assert.equal(select("#harness-confirm-title").textContent, translate("web.harnesses.dev_confirm_title", {
    harness:"Codex", nodes:"A and C",
  }));
  select("#harness-confirm-cancel").fire("click");
  await tick();
  assert.equal(worker.disabled, false);
  assert.equal(worker.checked, false);
  await toggle(worker);
  modal.close();
  await tick();
  assert.equal(harness.collab_worker_enabled, false);
  assert.equal(worker.checked, false);
  assert.equal(requests.length, 2);
  assert.ok(requests.every(body => !body.confirmed_nodes));
});

test("confirm only the displayed peers and ask again if the set changes during the dialog", async t => {
  const {server, harness, requests, toggle, worker, write, modal, select} = await fixture(t);
  server.nodes = ["A"];
  await toggle(worker);
  server.nodes.push("C");
  select("#harness-confirm-enable").fire("click");
  await tick();
  assert.equal(modal.open, true);
  assert.match(select("#harness-confirm-title").textContent, /A.*C.*Codex/);
  assert.equal(harness.collab_worker_enabled, false);
  select("#harness-confirm-enable").fire("click");
  await tick();
  assert.equal(modal.open, false);
  assert.equal(worker.checked, true);
  assert.equal(write.parentElement.hidden, false);
  assert.equal(write.checked, false);
  const enable = {harness_id:"codex", collab_worker_enabled:true, expected_revision:"r1"};
  assert.deepEqual(requests, [enable, {...enable, confirmed_nodes:["A"]}, {...enable, confirmed_nodes:["A", "C"]}]);
});

for (const refresh of [false, true]) test(`worker consent expires on policy revision change (refresh=${refresh})`, async t => {
  const {server, harness, requests, toggle, worker, modal, select, panel} = await fixture(t);
  server.nodes = ["A"];
  await toggle(worker);
  assert.equal(modal.open, true);
  server.revision = "r2";
  if (refresh) await panel.open();
  select("#harness-confirm-enable").fire("click");
  await tick();
  assert.equal(harness.collab_worker_enabled, false);
  assert.equal(modal.open, true);
  const enable = {harness_id:"codex", collab_worker_enabled:true};
  const first = {...enable, expected_revision:"r1"};
  const next = {...enable, expected_revision:"r2"};
  assert.deepEqual(requests, [first, ...refresh ? [] : [{...first, confirmed_nodes:["A"]}], next]);
  select("#harness-confirm-enable").fire("click");
  await tick();
  assert.deepEqual(requests.at(-1), {...next, confirmed_nodes:["A"]});
  assert.equal(harness.collab_worker_enabled, true);
});

test("closing settings abandons pending or late confirmations and frees the mutation queue", async t => {
  const {settings, server, requests, panel, worker, modal, toggle} = await fixture(t);
  server.nodes = ["A"];
  server.write = deferred();
  await toggle(worker);
  settings.close();
  panel.stop();
  settings.showModal();
  await panel.open();
  server.write.resolve();
  await tick();
  assert.ok(!modal.open);
  await toggle(worker);
  assert.equal(modal.open, true);
  settings.close();
  panel.stop();
  await tick();
  assert.equal(modal.open, false);
  assert.equal(requests.length, 2);
  assert.equal(worker.disabled, false);
});

for (const development of [true, false]) test(`late refresh cannot undo an accepted enable (development=${development})`, async t => {
  const {server, worker, panel, toggle} = await fixture(t, development);
  server.read = deferred();
  const refresh = panel.open();
  await tick();
  await toggle(worker);
  server.read.resolve();
  await refresh;
  assert.equal(worker.checked, true);
});

test("regular nodes retain caller configuration and MCP registration", async t => {
  const {switches, card, requests, toggle} = await fixture(t, false);
  assert.equal(card.querySelectorAll(".harness-issue")[0].hidden, false);
  await toggle(switches.collab_caller_enabled);
  assert.deepEqual(requests, [{harness_id:"codex", collab_caller_enabled:true, reconcile_mcp:true}]);
});

test("Codex Desktop panel preference is independent of caller permission and MCP registration", async t => {
  const {switches, card, requests, toggle, panel, harness} = await fixture(t, false);
  const display = switches.desktop_panel_enabled;
  const caller = switches.collab_caller_enabled;
  const hint = card.querySelectorAll(".harness-note").find(el => el.id === display.getAttribute("aria-describedby"));
  const host = "Codex Desktop";
  assert.equal(hint.id, "codex-desktop-panel-hint");
  assert.equal(display.parentElement.children[0].textContent, translate("web.harnesses.switch_desktop_panel", {host}));
  assert.doesNotMatch(display.parentElement.children[0].textContent, /\{host\}/);
  assert.equal(display.checked, false);
  assert.equal(hint.hidden, true);
  await toggle(display);
  assert.equal(caller.checked, false);
  assert.equal(hint.hidden, false);
  assert.equal(hint.textContent, translate("web.harnesses.desktop_panel_needs_caller"));
  await toggle(caller);
  assert.equal(display.checked, true);
  assert.equal(hint.textContent, translate("web.harnesses.desktop_panel_needs_connection"));
  harness.mcp_observed = "registered";
  harness.mcp_desired = true;
  await panel.open();
  assert.equal(hint.textContent, translate("web.harnesses.desktop_panel_hint", {host}));
  assert.doesNotMatch(hint.textContent, /\{host\}/);
  setLocale("en-US");
  panel.relocalize();
  assert.equal(hint.textContent, translate("web.harnesses.desktop_panel_hint", {host}));
  assert.equal(display.parentElement.children[0].textContent, translate("web.harnesses.switch_desktop_panel", {host}));
  assert.doesNotMatch(hint.textContent, /\{host\}/);
  assert.doesNotMatch(display.parentElement.children[0].textContent, /\{host\}/);
  await toggle(display);
  assert.equal(caller.checked, true);
  assert.equal(hint.hidden, true);
  assert.deepEqual(requests, [
    {harness_id:"codex", desktop_panel_enabled:true},
    {harness_id:"codex", collab_caller_enabled:true, reconcile_mcp:true},
    {harness_id:"codex", desktop_panel_enabled:false},
  ]);
});

test("Antigravity panel preference shows no-review hint across locales without placeholder leaks", async t => {
  const {switches, card, requests, toggle, panel, harness} = await fixture(t, false, "antigravity");
  const display = switches.desktop_panel_enabled;
  const caller = switches.collab_caller_enabled;
  const hint = card.querySelectorAll(".harness-note").find(el => el.id === display.getAttribute("aria-describedby"));
  const host = "Antigravity";
  assert.equal(hint.id, "antigravity-desktop-panel-hint");
  assert.equal(display.parentElement.children[0].textContent, translate("web.harnesses.switch_desktop_panel", {host}));
  assert.doesNotMatch(display.parentElement.children[0].textContent, /\{host\}/);
  await toggle(display);
  await toggle(caller);
  harness.mcp_observed = "registered";
  harness.mcp_desired = true;
  await panel.open();
  assert.equal(hint.textContent, translate("web.harnesses.desktop_panel_hint_no_review", {host}));
  assert.doesNotMatch(hint.textContent, /\{host\}/);
  setLocale("en-US");
  panel.relocalize();
  assert.equal(hint.textContent, translate("web.harnesses.desktop_panel_hint_no_review", {host}));
  assert.doesNotMatch(hint.textContent, /\{host\}/);
  assert.deepEqual(requests, [
    {harness_id:"antigravity", desktop_panel_enabled:true},
    {harness_id:"antigravity", collab_caller_enabled:true, reconcile_mcp:true},
  ]);
});

test("other desktop harnesses do not get a placeholder switch", async t => {
  const {switches} = await fixture(t, false, "claude-code");
  assert.equal(switches.desktop_panel_enabled, undefined);
  assert.ok(switches.collab_caller_enabled);
});
