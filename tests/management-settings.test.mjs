import assert from "node:assert/strict";
import test from "node:test";
import {setLocale, t} from "../web/sharedweb/i18n.mjs";
import {deferred, tick} from "./web-fixture.mjs";
import {binding, mount} from "./management-settings-fixture.mjs";

test("six inline settings tabs load only the selected controls and preserve focus, scroll and language", async ctx => {
  const ui = await mount(ctx);
  assert.deepEqual(ui.calls.map(call => call.op).sort(),
    ["desktop.autostart_get", "desktop.settings_get", "desktop.shortcut_get", "settings.get"]);
  assert.equal(ui.root.open, undefined);
  assert.equal(ui.panes.filter(pane => !pane.hidden).length, 1);
  assert.equal(ui.select("#settings-name").value, "A");
  assert.equal(ui.select("#desktop-autostart-status").textContent, t("web.desktop.autostart_hint"));
  ui.scroller.scrollTop = 86;
  const locale = ui.select("#settings-locale");
  locale.value = "zh-CN";
  locale.fire("change");
  await tick();
  assert.equal(ui.requests("desktop.locale_save")[0].expected_revision, "desk-r");
  setLocale("zh-CN");
  ui.view.relocalize();
  assert.equal(locale.value, "zh-CN");
  assert.equal(ui.scroller.scrollTop, 86);
  const theme = ui.select("#frost");
  theme.checked = true;
  theme.fire("change");
  await tick();
  assert.equal(ui.requests("desktop.settings_save")[0].theme_id, "frost");
  assert.equal(ui.document.documentElement.dataset.theme, "frost");
  const root = ui.document.documentElement;
  root.dataset.rail = "expanded";
  ui.buttons[0].dispatchEvent(Object.assign(new Event("keydown"), {key: "ArrowDown"}));
  assert.equal(ui.root.dataset.tab, "roles");
  assert.equal(ui.document.activeElement, ui.buttons[1]);
  assert.equal(root.dataset.rail, "expanded");
  await ui.show("hotkey");
  assert.equal(root.dataset.rail, "expanded");
  assert.equal(ui.panes.filter(pane => !pane.hidden).length, 2);
  await ui.show("harnesses");
  assert.equal(ui.requests("harnesses.status").length, 1);
  await ui.show("general");
  assert.equal(ui.scroller.scrollTop, 86);
  assert.equal(ui.requests("settings.get").length, 1);
});

test("desktop settings and capture writes share settings_patch with distinct object revisions and receipts", async ctx => {
  const ui = await mount(ctx);
  const input = ui.select("#settings-name");
  input.value = "Node B";
  input.fire("input");
  input.fire("blur");
  await ui.show("hotkey");
  const fields = ui.select("#capture-form").elements;
  fields.hide_chat.checked = true;
  fields.hide_chat.fire("change");
  await tick();
  const [name, capture] = ui.requests("automation.human_call");
  assert.equal(name.operation, "settings_patch");
  assert.deepEqual(name.arguments, {settings: "node", expected_revision: "node-r", name: "Node B"});
  assert.equal(capture.operation, "settings_patch");
  assert.deepEqual(capture.arguments, {settings: "capture", expected_revision: "shot-r", hide_chat: true});
  assert.ok(name.operation_id && capture.operation_id && name.operation_id !== capture.operation_id);
  const [original] = await ui.editors.execute({action: "list"});
  await ui.show("about");
  ui.view.setVisible(false);
  const [hidden] = await ui.editors.execute({action: "list"});
  assert.equal(hidden.draft_id, original.draft_id);
  ui.view.dispose();
  assert.deepEqual(await ui.editors.execute({action: "list"}), []);
});

test("a capture edit received during a close prompt invalidates the earlier discard decision", async ctx => {
  const ui = await mount(ctx);
  await ui.show("hotkey");
  const [draft] = await ui.editors.execute({action: "list"});
  const editor = draft.draft_id;
  const {revision} = await ui.editors.execute({action: "get", editor});
  const content = {enabled: true, binding: binding("KeyV"), hide_chat: false};
  const update = await ui.editors.execute({action: "update", editor, expected_revision: revision, content});
  const consent = ui.close.request();
  await ui.editors.execute({action: "update", editor, expected_revision: update.revision,
    content: {...content, binding: binding("KeyQ")}});
  ui.choose("confirm");
  assert.equal(await consent, false);
  assert.equal(ui.select("#capture-form").elements.key.value, "KeyQ");
});

test("about opens the two native directory identifiers and rechecks the stop target after confirmation", async ctx => {
  const ui = await mount(ctx);
  await ui.show("about");
  assert.equal(ui.select("#settings-webview").textContent, ui.data.node.webview2_version);
  assert.equal(ui.select("#settings-version").textContent, "1.0");
  ui.select("#settings-open-data").fire("click");
  ui.select("#settings-open-logs").fire("click");
  assert.deepEqual(ui.requests("shell.open_dir"), [{directory: "data"}, {directory: "logs"}]);
  const stop = ui.select("#stop-node");
  stop.fire("click");
  ui.data.node = {...ui.data.node, node_id: "node-b"};
  ui.view.changed("nodes");
  await tick();
  ui.choose("confirm");
  await tick();
  assert.equal(ui.requests("node.stop").length, 0);
  stop.fire("click");
  ui.choose("confirm");
  await tick();
  assert.equal(ui.requests("node.stop").length, 1);
});

test("advanced role edits survive tab switches and relocalization, save on close and retain manual tools_enabled", async ctx => {
  const ui = await mount(ctx);
  await ui.show("roles");
  const list = ui.select("#roles-active-list");
  const row = list.children[0];
  row.children[0].focus();
  ui.view.relocalize();
  assert.equal(list.children[0], row);
  assert.equal(ui.document.activeElement, row.children[0]);
  const input = ui.select("#role-persona");
  input.value = "edited";
  input.fire("input");
  ui.root.fire("input");
  await ui.clock.fire(16);
  assert.equal(ui.badges.at(-1).dirty, true);
  await ui.show("about");
  setLocale("zh-CN");
  ui.view.relocalize();
  const cancel = ui.close.request();
  ui.choose("cancel");
  assert.equal(await cancel, false);
  assert.equal(input.value, "edited");
  const decision = ui.close.request();
  ui.choose("save");
  assert.equal(await decision, true);
  assert.deepEqual(ui.requests("roles.patch"), [{role_id: "default", expected_revision: "role-r", persona: "edited"}]);
  await ui.show("roles");
  ui.select("#roles-new-btn").fire("click");
  ui.select("#role-name").value = "New";
  ui.select("#role-create-tools-enabled").checked = true;
  ui.select("#roles-form").fire("submit");
  await tick();
  assert.equal(ui.requests("roles.create")[0].tools_enabled, true);
});

test("credentials recheck a changed baseline, guard typed secrets and pending commits, and stop probe polling when hidden", async ctx => {
  const ui = await mount(ctx);
  await ui.show("model");
  assert.equal(ui.requests("diagnostics.get").length, 1);
  ui.view.setVisible(false);
  await ui.clock.fire(1500);
  assert.equal(ui.requests("diagnostics.get").length, 1);
  ui.view.setVisible(true);
  await tick();
  assert.equal(ui.requests("diagnostics.get").length, 2);
  ui.select("#credential-clear").fire("click");
  ui.data.baseline.revision = "updated";
  ui.view.changed("settings");
  await tick();
  ui.choose("confirm");
  await tick();
  assert.equal(ui.requests("settings.save_credential").length, 0);
  ui.select("#credential-replace").fire("click");
  const input = ui.select("#credential-input");
  input.value = "example";
  input.fire("input");
  const cancelled = ui.close.request();
  assert.equal(ui.modal.getAttribute("aria-label"), t("web.management.close_sensitive"));
  ui.choose("cancel");
  assert.equal(await cancelled, false);
  ui.data.credential = deferred();
  ui.select("#credential-save").fire("click");
  await tick();
  assert.deepEqual(ui.requests("settings.save_credential"), [{key: "example", expected_credential_revision: "key-r"}]);
  const pending = ui.close.request();
  assert.equal(ui.modal.getAttribute("aria-label"), t("web.management.close_pending"));
  ui.choose("cancel");
  assert.equal(await pending, false);
  ui.data.credential.resolve({has_key: true, revision: "updated", credential_revision: "updated-key"});
  await tick();
  assert.equal(input.value, "");
  assert.equal(await ui.close.request(), true);
});

test("modal cancellation preserves shortcut recording, while leaving the hotkey tab releases its lease", async ctx => {
  const ui = await mount(ctx);
  await ui.show("hotkey");
  ui.select("#desktop-record-start").fire("click");
  await tick();
  assert.equal(ui.requests("desktop.record_poll").length, 1);
  const closing = ui.close.request();
  ui.select("#desktop-record").blur();
  await ui.clock.fire(250);
  assert.equal(ui.requests("desktop.record_poll").length, 1);
  assert.equal(ui.modal.getAttribute("aria-label"), t("web.management.close_sensitive"));
  ui.choose("cancel");
  assert.equal(await closing, false);
  await ui.clock.fire(250);
  assert.equal(ui.requests("desktop.record_poll").length, 2);
  await ui.show("about");
  assert.equal(ui.requests("desktop.record_cancel").length, 1);
  await ui.clock.fire(250);
  assert.equal(ui.requests("desktop.record_poll").length, 2);
  assert.equal(await ui.close.request(), true);
});

test("credential clear binds the independent revision and reloads after a concurrent replacement", async ctx => {
  const ui = await mount(ctx);
  await ui.show("model");
  const clear = ui.select("#credential-clear");
  clear.fire("click");
  ui.data.baseline.credential_revision = "key-b";
  ui.view.changed("settings");
  await tick();
  ui.choose("confirm");
  await tick();
  assert.equal(ui.requests("settings.save_credential").length, 0);
  clear.fire("click");
  ui.data.baseline.credential_revision = "key-c";
  ui.choose("confirm");
  await tick();
  assert.equal(ui.select("#credential-status").textContent, t("web.settings.conflict_reloaded"));
  assert.equal(ui.select("#credential-view").hidden, false);
  clear.fire("click");
  ui.choose("confirm");
  await tick();
  assert.deepEqual(ui.requests("settings.save_credential"), [
    {delete: true, expected_credential_revision: "key-b"},
    {delete: true, expected_credential_revision: "key-c"},
  ]);
  assert.equal(ui.select("#credential-view").hidden, true);
});

async function selectEditorRole(ctx) {
  const ui = await mount(ctx);
  ui.data.extra.push({role_id: "r_0123456789abcdef", name: "Editor", revision: "role-b", persona: "original"});
  await ui.show("roles");
  ui.select("#roles-active-list").children[1].children[0].fire("click");
  await tick();
  return ui;
}

async function roleDraft(ctx) {
  const ui = await selectEditorRole(ctx);
  const input = ui.select("#role-persona");
  input.value = "draft";
  input.fire("input");
  return {...ui, input, archive: ui.select("#role-archive-btn")};
}

test("canceling archive preserves advanced role edits and a changed role invalidates consent", async ctx => {
  const ui = await roleDraft(ctx);
  ui.archive.fire("click");
  assert.equal(ui.modal.getAttribute("aria-label"), t("web.roles.discard_draft"));
  ui.choose("cancel");
  await tick();
  assert.equal(ui.input.value, "draft");
  ui.archive.fire("click");
  ui.input.value = "new draft";
  ui.input.fire("input");
  ui.choose("confirm");
  await tick();
  ui.archive.fire("click");
  ui.data.extra[0].revision = "role-b2";
  ui.view.changed("roles");
  await tick();
  ui.choose("confirm");
  await tick();
  assert.deepEqual(ui.requests("roles.archive"), []);
  assert.equal(ui.input.value, "new draft");
});

test("confirming archive discards only the approved role revision", async ctx => {
  const ui = await roleDraft(ctx);
  ui.archive.fire("click");
  ui.choose("confirm");
  await tick();
  assert.deepEqual(ui.requests("roles.archive"), [{role_id: ui.data.extra[0].role_id, expected_revision: "role-b"}]);
  assert.equal(ui.input.value, "original");
  assert.equal(ui.select("#roles-archived-list").children.length, 1);
});

test("web search clear confirms the provider and rejects changed revisions and expired sessions", async ctx => {
  const ui = await mount(ctx);
  ui.data.search = {provider: "tavily", has_key: true, revision: "key-1"};
  await ui.show("model");
  const clear = ui.select("#web-search-clear");
  clear.fire("click");
  assert.match(ui.modal.getAttribute("aria-label"), /Tavily/);
  ui.choose("cancel");
  await tick();
  clear.fire("click");
  ui.data.search.revision = "key-2";
  ui.view.changed("settings");
  await tick();
  ui.choose("confirm");
  await tick();
  assert.deepEqual(ui.requests("workspace.web_search_save"), []);
  clear.fire("click");
  ui.choose("confirm");
  await tick();
  ui.data.search = {provider: "brave", has_key: true, revision: "key-3"};
  ui.view.changed("settings");
  await tick();
  clear.fire("click");
  ui.scope.active = false;
  ui.choose("confirm");
  await tick();
  assert.deepEqual(ui.requests("workspace.web_search_save"), [
    {provider: "tavily", expected_revision: "key-2", clear_api_key: true},
  ]);
});

test("external role creation, archival and deletion refresh the sidebar without replacing focused drafts", async ctx => {
  const ui = await mount(ctx);
  await ui.show("roles");
  const input = ui.select("#role-persona");
  input.value = "draft";
  input.fire("input");
  input.focus();
  const active = ui.select("#roles-active-list"), archived = ui.select("#roles-archived-list");
  const row = active.children[0];
  ui.data.extra.push({role_id: "r_0123456789abcdef", name: "External", revision: "new"});
  ui.data.role.name = "Renamed";
  ui.data.role.revision = "role-r2";
  ui.view.changed("roles");
  await tick();
  assert.equal(active.children.length, 2);
  assert.equal(ui.select("#role-name").value, "Renamed");
  ui.data.extra[0].archived = true;
  ui.view.changed("roles");
  await tick();
  assert.equal(active.children.length, 1);
  assert.equal(archived.children.length, 1);
  ui.data.extra = [];
  ui.view.changed("roles");
  await tick();
  assert.equal(archived.children.length, 0);
  assert.equal(active.children[0], row);
  assert.equal(ui.document.activeElement, input);
  assert.equal(input.value, "draft");
  assert.equal(ui.requests("roles.get").length, 4);
});

test("external desktop changes update the form baseline and retain a manual hotkey draft", async ctx => {
  const ui = await mount(ctx);
  await ui.show("hotkey");
  const fields = ui.select("#desktop-form").elements;
  Object.assign(ui.data.desktop.desired, {enabled: false, binding: binding("KeyH"), theme_id: "frost", revision: "changed"});
  ui.view.changed("settings");
  await tick();
  assert.equal(fields.enabled.checked, false);
  assert.equal(fields.theme.value, "frost");
  assert.equal(fields.key.value, "KeyH");
  assert.equal(ui.select("#desktop-manual-apply").hidden, true);
  assert.equal(await ui.close.request(), true);
  fields.key.value = "KeyM";
  fields.key.fire("change");
  ui.data.desktop.desired.binding = binding("KeyJ");
  ui.view.changed("settings");
  await tick();
  assert.equal(fields.key.value, "KeyM");
  assert.equal(ui.select("#desktop-manual-apply").hidden, false);
});

test("manual hotkey draft follows an external toggle and theme revision on first apply", async ctx => {
  const ui = await mount(ctx);
  await ui.show("hotkey");
  const fields = ui.select("#desktop-form").elements, apply = ui.select("#desktop-manual-apply");
  fields.key.value = "KeyM";
  fields.key.fire("change");
  Object.assign(ui.data.desktop.desired, {enabled: false, theme_id: "frost", revision: "external"});
  ui.view.changed("settings");
  await tick();
  assert.equal(fields.enabled.checked, false);
  assert.equal(fields.theme.value, "frost");
  assert.equal(fields.key.value, "KeyM");
  assert.equal(apply.hidden, false);
  apply.fire("click");
  await tick();
  const [save] = ui.requests("desktop.settings_save");
  assert.equal(save.expected_revision, "external");
  assert.equal(save.enabled, false);
  assert.equal(save.theme_id, "frost");
  assert.deepEqual(ui.data.desktop.desired.binding, binding("KeyM"));
  assert.equal(apply.hidden, true);
});

test("a concurrent binding change requires a second explicit apply of the preserved hotkey draft", async ctx => {
  const ui = await mount(ctx);
  await ui.show("hotkey");
  const fields = ui.select("#desktop-form").elements, apply = ui.select("#desktop-manual-apply");
  fields.key.value = "KeyM";
  fields.key.fire("change");
  Object.assign(ui.data.desktop, {registration: "registered", surface: "ready", effective_binding: binding("KeyJ")});
  Object.assign(ui.data.desktop.desired, {binding: binding("KeyJ"), theme_id: "frost", revision: "external"});
  ui.view.changed("settings");
  await tick();
  apply.fire("click");
  await tick();
  const state = ui.select("#desktop-state");
  assert.deepEqual(ui.requests("desktop.settings_save").map(v => v.expected_revision), ["desk-r"]);
  assert.deepEqual(ui.data.desktop.desired.binding, binding("KeyJ"));
  assert.equal(fields.key.value, "KeyM");
  assert.equal(fields.theme.value, "frost");
  assert.equal(apply.hidden, false);
  assert.equal(state.dataset.tone, "error");
  assert.ok(state.textContent.includes(t("err.quickinput.revision_conflict")));
  assert.match(state.textContent, /Ctrl\+J/);
  apply.fire("click");
  await tick();
  assert.deepEqual(ui.requests("desktop.settings_save").map(v => v.expected_revision), ["desk-r", "external"]);
  assert.deepEqual(ui.data.desktop.desired.binding, binding("KeyM"));
  assert.equal(apply.hidden, true);
  assert.notEqual(state.dataset.tone, "error");
});

test("settings changes refresh workspace permission and search without erasing an unsaved key", async ctx => {
  const ui = await mount(ctx);
  await ui.show("model");
  ui.data.permission.authorized = true;
  ui.data.search = {provider: "brave", revision: "search-r2", has_key: true};
  ui.view.changed("settings");
  await tick();
  assert.equal(ui.select("#assistant-tools-enabled").checked, true);
  assert.equal(ui.select("#web-search-provider").value, "brave");
  assert.equal(ui.select("#web-search-clear").hidden, false);
  ui.select("#web-search-key").value = "draft";
  ui.data.permission.authorized = false;
  ui.view.changed("settings");
  await tick();
  assert.equal(ui.select("#assistant-tools-enabled").checked, false);
  assert.equal(ui.select("#web-search-key").value, "draft");
});

test("close-save failure returns to hidden role settings and exposes the validation error", async ctx => {
  const ui = await mount(ctx);
  await ui.show("roles");
  const input = ui.select("#role-description");
  input.value = "x".repeat(201);
  input.fire("input");
  await ui.show("about");
  ui.view.setVisible(false);
  const decision = ui.close.request();
  ui.choose("save");
  assert.equal(await decision, false);
  assert.deepEqual(ui.visits, [{view: "settings"}]);
  assert.equal(ui.root.dataset.tab, "roles");
  assert.equal(ui.select("#role-advanced-details").open, true);
  assert.equal(ui.document.activeElement, input);
  assert.equal(ui.select("#role-advanced-status").textContent, t("err.role.invalid_description"));
  assert.deepEqual(ui.notices, [t("err.role.invalid_description")]);
});

test("development mode hides the hotkey tab and keyboard navigation skips it", async ctx => {
  const ui = await mount(ctx);
  await ui.show("hotkey");
  ui.data.node.development = true;
  ui.view.changed("nodes");
  assert.equal(ui.root.dataset.tab, "general");
  assert.equal(ui.select("#tab-hotkey").hidden, true);
  const press = (tab, key) => ui.select("#tab-" + tab).dispatchEvent(Object.assign(new Event("keydown"), {key}));
  press("model", "ArrowDown");
  assert.equal(ui.root.dataset.tab, "harnesses");
  press("harnesses", "ArrowUp");
  assert.equal(ui.root.dataset.tab, "model");
  press("model", "End");
  assert.equal(ui.root.dataset.tab, "about");
  press("about", "Home");
  await ui.show("hotkey");
  assert.equal(ui.root.dataset.tab, "general");
});

test("restoring an externally archived role keeps the editable name, description and persona drafts", async ctx => {
  const ui = await roleDraft(ctx);
  const name = ui.select("#role-name"), desc = ui.select("#role-description");
  name.value = "Renamed";
  name.fire("input");
  desc.value = "pending summary";
  desc.fire("input");
  const role = ui.data.extra[0];
  Object.assign(role, {archived: true, revision: "external-archive"});
  ui.view.changed("roles");
  await tick();
  assert.ok(name.disabled && desc.disabled && ui.input.disabled);
  ui.select("#role-unarchive-btn").fire("click");
  await tick();
  assert.deepEqual(ui.requests("roles.unarchive"), [{role_id: role.role_id, expected_revision: "external-archive"}]);
  assert.deepEqual([name.value, desc.value, ui.input.value], ["Renamed", "pending summary", "draft"]);
  assert.ok(!name.disabled && !desc.disabled && !ui.input.disabled);
  assert.equal(ui.select("#role-advanced-actions").hidden, false);
  const cancel = ui.close.request();
  ui.choose("cancel");
  assert.equal(await cancel, false);
  name.fire("blur");
  await tick();
  ui.select("#role-advanced-save-btn").fire("click");
  await tick();
  assert.deepEqual(ui.requests("roles.patch"), [
    {role_id: role.role_id, expected_revision: "restored", name: "Renamed"},
    {role_id: role.role_id, expected_revision: "role-r2", description: "pending summary", persona: "draft"},
  ]);
  assert.equal(await ui.close.request(), true);
});

test("external key and model changes invalidate the displayed diagnostic without probing", async ctx => {
  const ui = await mount(ctx);
  ui.data.probe = "passed";
  await ui.show("model");
  const status = ui.select("#probe-status"), baseline = ui.data.baseline;
  assert.equal(status.dataset.tone, "ok");
  const refresh = async () => { ui.view.changed("settings"); await tick(); };
  baseline.config.name = "New name";
  await refresh();
  assert.equal(ui.requests("diagnostics.get").length, 1);
  const old = ui.data.probeRead = deferred();
  baseline.credential_revision = "replaced";
  await refresh();
  assert.notEqual(status.dataset.tone, "ok");
  assert.equal(ui.requests("diagnostics.get").length, 2);
  ui.data.probeRead = undefined;
  ui.data.probe = "not_run";
  baseline.has_key = false;
  await refresh();
  old.resolve({state:"passed"});
  await tick();
  assert.equal(status.textContent, t("web.settings.probe.not_run"));
  assert.equal(ui.select("#probe").disabled, true);
  await ui.show("general");
  baseline.config.llm.model = "n";
  await refresh();
  assert.equal(ui.requests("diagnostics.get").length, 3);
  await ui.show("model");
  assert.equal(ui.requests("diagnostics.get").length, 4);
  baseline.config.llm.provider = "b";
  await refresh();
  baseline.config.agent_runtime = "updated";
  await refresh();
  assert.equal(ui.requests("diagnostics.get").length, 6);
  assert.deepEqual(ui.requests("diagnostics.run"), []);
});

test("role refresh updates the inherited model after a default change and preserves the draft", async ctx => {
  const ui = await roleDraft(ctx);
  const inherit = () => ui.select("#role-model-override").children[0].textContent;
  assert.equal(inherit(), t("web.roles.model_inherit_named", {model:"m"}));
  await ui.show("model");
  ui.data.baseline.config.llm.model = "n";
  ui.view.changed("roles");
  await ui.show("roles");
  assert.equal(inherit(), t("web.roles.model_inherit_named", {model:"n"}));
  assert.equal(ui.input.value, "draft");
  assert.equal(ui.select("#role-advanced-actions").hidden, false);
});

test("harness settings remove finished turns on external changes even after switching tabs", async ctx => {
  const ui = await mount(ctx);
  ui.data.turns = [{turn_id: "first", harness_id: "codex", state: "running", worker_id: "worker"}];
  await ui.show("harnesses");
  const list = ui.select("#harnesses-turns-list");
  assert.equal(list.children.length, 1);
  await ui.show("general");
  ui.data.turns = [];
  ui.view.changed("harnesses");
  assert.equal(ui.requests("harnesses.status").length, 1);
  await ui.show("harnesses");
  assert.equal(ui.requests("harnesses.status").length, 2);
  assert.equal(list.children.length, 0);
  assert.equal(ui.select("#harnesses-turns-section").hidden, true);
});

test("about renders the node home returned by settings.get without a placeholder", async ctx => {
  const ui = await mount(ctx);
  await ui.show("about");
  const text = ui.select("#runtime-status").textContent;
  assert.ok(text.includes(ui.data.baseline.home));
  assert.doesNotMatch(text, /\{home\}/);
});

test("about prefers the management runtime even when quick input is disabled", async ctx => {
  const ui = await mount(ctx, "160.2");
  await ui.show("about");
  assert.equal(ui.select("#settings-webview").textContent, "160.2");
  ui.data.node.webview2_version = "";
  ui.view.changed("nodes");
  await tick();
  assert.equal(ui.select("#settings-webview").textContent, "160.2");
});

for (const choice of ["cancel", "enable"]) {
  test(`harness confirmation replays turn changes after ${choice} without duplicate reads`, async ctx => {
    const ui = await mount(ctx);
    ui.data.node.development = true;
    ui.data.harnesses = [{id: "codex", capabilities: {worker_managed: true, supports_worker: true},
      collab_worker_enabled: false}];
    ui.data.turns = [{turn_id: "first", harness_id: "codex", state: "running", worker_id: "worker"}];
    await ui.show("harnesses");
    const list = ui.select("#harnesses-turns-list");
    const worker = ui.select("#harnesses-list").querySelectorAll(".switch").find(el => el.name === "collab_worker_enabled");
    assert.equal(list.children.length, 1);
    worker.checked = true;
    worker.fire("change");
    await tick();
    assert.equal(ui.select("#harness-confirm").open, true);
    const read = ui.data.harnessRead = deferred();
    ui.data.turns = [];
    ui.view.changed("harnesses");
    ui.view.changed("harnesses");
    assert.equal(ui.requests("harnesses.status").length, 1);
    ui.select("#harness-confirm-" + choice).fire("click");
    await tick();
    assert.equal(worker.checked, choice === "enable");
    if (choice === "enable") assert.equal(list.children.length, 0, "render the policy response before the status read");
    assert.equal(ui.requests("harnesses.status").length, 2);
    read.resolve();
    await tick();
    assert.equal(list.children.length, 0);
    assert.equal(ui.select("#harnesses-turns-section").hidden, true);
    assert.equal(ui.requests("harnesses.status").length, 2);
  });
}

for (const action of ["switch", "create", "archive"]) {
  test(`restored role name draft requires confirmation before ${action} without another blur`, async ctx => {
    const ui = await selectEditorRole(ctx);
    const name = ui.select("#role-name");
    name.value = "Draft";
    name.fire("input");
    Object.assign(ui.data.extra[0], {archived: true, revision: "external-archive"});
    ui.view.changed("roles");
    await tick();
    assert.equal(name.disabled, true);
    name.fire("blur");
    ui.select("#role-unarchive-btn").fire("click");
    await tick();
    assert.equal(name.disabled, false);
    const button = action === "switch" ? ui.select("#roles-active-list").children[0].children[0]
      : ui.select(action === "create" ? "#roles-new-btn" : "#role-archive-btn");
    button.fire("click");
    assert.equal(ui.modal.getAttribute("aria-label"), t("web.roles.discard_draft"));
    ui.choose("cancel");
    await tick();
    assert.equal(name.value, "Draft");
    assert.deepEqual(ui.requests("roles.archive"), []);
    button.fire("click");
    ui.choose("confirm");
    await tick();
    assert.deepEqual(ui.requests("roles.patch"), []);
    assert.equal(name.value, {switch: "Role", create: "", archive: "Editor"}[action]);
    if (action === "archive") assert.equal(ui.requests("roles.archive")[0].expected_revision, "restored");
  });
}

test("switching roles while blur saves the name does not ask to discard it", async ctx => {
  const ui = await selectEditorRole(ctx);
  const name = ui.select("#role-name");
  name.value = "Saved";
  name.fire("input");
  name.fire("blur");
  ui.select("#roles-active-list").children[0].children[0].fire("click");
  await tick();
  assert.ok(!ui.modal.open);
  assert.equal(name.value, "Role");
  assert.equal(ui.data.extra[0].name, "Saved");
});

async function manualHotkey(ctx) {
  const ui = await mount(ctx);
  await ui.show("hotkey");
  const fields = ui.select("#desktop-form").elements;
  function chooseKey(key) {
    fields.key.value = key;
    fields.key.fire("change");
  }
  async function external(change) {
    Object.assign(ui.data.desktop.desired, change);
    ui.view.changed("settings");
    await tick();
  }
  chooseKey("KeyM");
  return {...ui, fields, chooseKey, external, apply: ui.select("#desktop-manual-apply")};
}

test("returning to the old hotkey after a conflict keeps the draft dirty until an explicit retry", async ctx => {
  const ui = await manualHotkey(ctx);
  await ui.external({binding: binding("KeyJ"), revision: "other"});
  ui.chooseKey("KeyK");
  assert.equal(ui.apply.hidden, false);
  const closing = ui.close.request();
  assert.equal(ui.modal.getAttribute("aria-label"), t("web.management.close_discard"));
  ui.choose("cancel");
  assert.equal(await closing, false);
  await ui.external({enabled: false, theme_id: "frost", revision: "latest"});
  assert.equal(ui.fields.key.value, "KeyK");
  assert.equal(ui.fields.enabled.checked, false);
  assert.equal(ui.fields.theme.value, "frost");
  ui.apply.fire("click");
  await tick();
  assert.ok(ui.select("#desktop-state").textContent.includes(t("err.quickinput.revision_conflict")));
  assert.deepEqual(ui.data.desktop.desired.binding, binding("KeyJ"));
  assert.equal(ui.fields.key.value, "KeyK");
  ui.apply.fire("click");
  await tick();
  assert.deepEqual(ui.requests("desktop.settings_save").map(v => v.expected_revision), ["desk-r", "latest"]);
  assert.deepEqual(ui.data.desktop.desired.binding, binding("KeyK"));
  assert.equal(ui.data.desktop.desired.enabled, false);
  assert.equal(ui.apply.hidden, true);
  assert.equal(await ui.close.request(), true);
});

test("an external save matching the manual hotkey clears the draft and advances the revision", async ctx => {
  const ui = await manualHotkey(ctx);
  await ui.external({binding: binding("KeyM"), enabled: false, theme_id: "frost", revision: "matches"});
  assert.equal(ui.apply.hidden, true);
  const closing = ui.close.request();
  assert.ok(!ui.modal.open);
  assert.equal(await closing, true);
  assert.equal(ui.fields.enabled.checked, false);
  assert.equal(ui.fields.theme.value, "frost");
  ui.chooseKey("KeyP");
  ui.apply.fire("click");
  await tick();
  assert.deepEqual(ui.requests("desktop.settings_save").map(v => v.expected_revision), ["matches"]);
  assert.deepEqual(ui.data.desktop.desired.binding, binding("KeyP"));
});

test("toggling quick input preserves a hotkey draft reverted to the pre-conflict binding", async ctx => {
  const ui = await manualHotkey(ctx);
  await ui.external({binding: binding("KeyJ"), revision: "other"});
  ui.chooseKey("KeyK");
  assert.equal(ui.apply.hidden, false);
  ui.fields.enabled.checked = false;
  ui.fields.enabled.fire("change");
  await tick();
  assert.equal(ui.fields.enabled.checked, false);
  assert.equal(ui.data.desktop.desired.enabled, false);
  assert.deepEqual(ui.data.desktop.desired.binding, binding("KeyJ"));
  assert.equal(ui.fields.key.value, "KeyK");
  assert.equal(ui.apply.hidden, false);
  const closing = ui.close.request();
  assert.equal(ui.modal.getAttribute("aria-label"), t("web.management.close_discard"));
  ui.choose("cancel");
  assert.equal(await closing, false);
  ui.apply.fire("click");
  await tick();
  assert.ok(ui.select("#desktop-state").textContent.includes(t("err.quickinput.revision_conflict")));
  assert.equal(ui.fields.key.value, "KeyK");
  ui.apply.fire("click");
  await tick();
  assert.deepEqual(ui.requests("desktop.settings_save").map(v => v.expected_revision), ["other", "desk-r", "saved"]);
  assert.deepEqual(ui.data.desktop.desired.binding, binding("KeyK"));
  assert.equal(ui.data.desktop.desired.enabled, false);
  assert.equal(ui.apply.hidden, true);
  assert.equal(await ui.close.request(), true);
});
