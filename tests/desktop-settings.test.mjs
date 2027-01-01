import test from "node:test";
import assert from "node:assert/strict";
import {desktopSettings} from "../web/desktop-settings.mjs";
import {setLocale} from "../web/sharedweb/i18n.mjs";
import {domFixture, deferred} from "./web-fixture.mjs";

setLocale("zh-CN");

function fixture(post) {
  class Element {
    constructor() { this.listeners = {}; this.options = []; this.hidden = false; this.value = ""; this.checked = false; this.dataset = {}; this.attributes = {}; }
    addEventListener(name, fn) { this.listeners[name] = fn; this["on"+name] = fn; }
    append(option) { this.options.push(option); }
    setAttribute(k, v) { this.attributes[k] = v; }
    getAttribute(k) { return this.attributes[k] ?? null; }
    focus() {}
  }
  const elements = new Map();
  const select = id => { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); };
  const fields = {};
  for (const name of ["ctrl", "alt", "shift", "key", "enabled", "theme"]) fields[name] = name === "key" ? select("#desktop-key") : new Element();
  select("#desktop-form").elements = fields;
  globalThis.document = {querySelector:select, createElement:() => new Element()};
  const events = {};
  globalThis.window = {addEventListener:(name, fn) => events[name] = fn};
  const current = {supported:true, registration:"registered", surface:"ready", cleanup_pending:0,
    desired:{revision:"initial", enabled:true, binding:{modifiers:["ctrl", "alt"], key:"KeyJ"}, theme_id:"star"}};
  const component = desktopSettings(async () => current, post);
  return {elements, fields, events, component};
}
const tick = () => new Promise(resolve => setImmediate(resolve));

for (const outcome of ["success", "failure"]) test(`late poll ${outcome} cannot overwrite or cancel a newer recording`, async t => {
  const polls = new Map(), cancelled = [];
  let starts = 0;
  const ui = fixture(async (path, body) => {
    if (path.endsWith("/start")) return {recording_id:"lease"+(++starts)};
    if (path.endsWith("/cancel")) { cancelled.push(body.recording_id); return {}; }
    if (path.endsWith("/poll")) return new Promise((resolve, reject) => polls.set(body.recording_id, {resolve, reject}));
    throw new Error(path);
  });
  t.after(async () => { ui.events.blur(); await tick(); for (const [id, reply] of polls) reply.resolve({recording_id:id}); await tick(); });
  await ui.component.open();
  await ui.elements.get("#desktop-record-start").onclick();
  ui.elements.get("#desktop-record-cancel").onclick(); await tick();
  await ui.elements.get("#desktop-record-start").onclick();
  if (outcome === "success") polls.get("lease1").resolve({recording_id:"lease1", binding:{modifiers:["ctrl", "alt"], key:"KeyX"}});
  else polls.get("lease1").reject(new Error("late failure from an ended lease"));
  await tick();
  assert.equal(ui.fields.key.value, "KeyJ");
  assert.deepEqual(cancelled, ["lease1"]);
});

test("blur before start response releases the late lease without recording", async t => {
  let resolveStart;
  const cancelled = [], calls = [];
  const ui = fixture(async (path, body) => {
    calls.push(path);
    if (path.endsWith("/start")) return new Promise(resolve => resolveStart = resolve);
    if (path.endsWith("/cancel")) { cancelled.push(body.recording_id); return {}; }
    if (path.endsWith("/poll")) return new Promise(() => {});
    throw new Error(path);
  });
  t.after(async () => { ui.events.blur(); await tick(); });
  await ui.component.open();
  const starting = ui.elements.get("#desktop-record-start").onclick();
  await tick(); ui.events.blur(); await tick();
  resolveStart({recording_id:"blurred-lease"});
  await starting; await tick();
  assert.deepEqual(cancelled, ["blurred-lease"]);
  assert.equal(calls.filter(path => path.endsWith("/poll")).length, 0);
});

test("a new recording waits until the previous cancellation finishes", async t => {
  let starts = 0, resolveCancel;
  const polls = new Map();
  const ui = fixture(async (path, body) => {
    if (path.endsWith("/start")) return {recording_id:"lease"+(++starts)};
    if (path.endsWith("/cancel") && body.recording_id === "lease1") return new Promise(resolve => resolveCancel = resolve);
    if (path.endsWith("/cancel")) return {};
    if (path.endsWith("/poll")) return new Promise(resolve => polls.set(body.recording_id, resolve));
    throw new Error(path);
  });
  t.after(async () => { resolveCancel?.({}); ui.events.blur(); await tick(); for (const [id, resolve] of polls) resolve({recording_id:id}); await tick(); });
  await ui.component.open();
  await ui.elements.get("#desktop-record-start").onclick();
  polls.get("lease1")({recording_id:"lease1", binding:{modifiers:["ctrl", "alt"], key:"KeyK"}});
  await tick();
  const starting = ui.elements.get("#desktop-record-start").onclick();
  await tick();
  assert.equal(starts, 1);
  resolveCancel({}); await starting; await tick();
  assert.equal(starts, 2);
  assert.equal(ui.elements.get("#desktop-record-status").textContent, "请按下新的组合键…（Esc 取消）");
});

for (const confirmed of [false,true]) test(`page resume reconciles a pending desktop save (confirmed=${confirmed})`, async () => {
  const dom = domFixture(), replies = [], writes = [];
  globalThis.document = dom.document; globalThis.window = new EventTarget();
  let scope = {active:true}, reads = 0;
  const current = {supported:true,registration:"registered",surface:"ready",desired:{revision:"initial",enabled:true,binding:{modifiers:["ctrl","alt"],key:"KeyJ"},theme_id:"star"}};
  const component = desktopSettings(async () => { reads++; return structuredClone(current); }, async (path, body) => {
    assert.equal(path,"/api/desktop/settings");
    const reply = deferred(); replies.push(reply); writes.push(structuredClone(body)); return reply.promise;
  }, {session:() => scope});
  await component.open();
  const enabledField = dom.select("#desktop-form").elements.enabled;
  enabledField.checked = false;
  enabledField.fire("change"); await tick();
  assert.equal(dom.select("#desktop-fields").disabled,false);
  assert.equal(dom.select("#desktop-form").getAttribute("aria-busy"),"true");
  scope.active = false; component.stop(); scope = {active:true};
  if (confirmed) {
    current.last_operation = writes[0].operation_id;
    current.desired.revision = "confirmed";
    current.desired.enabled = false;
  }
  await component.open();
  assert.equal(reads,2);
  assert.equal(dom.select("#desktop-fields").disabled,false);
  enabledField.checked = false;
  enabledField.fire("change"); await tick();
  assert.equal(writes.length,2);
  if (!confirmed) assert.deepEqual(writes[1],writes[0]);
  else assert.notEqual(writes[1].operation_id,writes[0].operation_id);
  replies[0].resolve({...current,registration:"old response"}); await tick();
  // The ended transaction must not unlock the new in-flight transaction.
  enabledField.checked = true;
  enabledField.fire("change"); await tick();
  assert.equal(writes.length,2);
  assert.equal(dom.select("#desktop-fields").disabled,false);
  assert.equal(dom.select("#desktop-form").getAttribute("aria-busy"),"true");
  replies[1].resolve(current); await tick();
  assert.equal(dom.select("#desktop-form").getAttribute("aria-busy"),"false");
  assert.doesNotMatch(dom.select("#desktop-state").textContent,/old response/);
  component.stop();
});

for (const outcome of ["saved", "rejected"]) test(`theme applies on selection without unsaved shortcut edits (${outcome})`, async () => {
  const dom = domFixture(), writes = [];
  globalThis.document = dom.document; globalThis.window = new EventTarget();
  const radios = ["star", "frost"].map(value => Object.assign(dom.document.createElement("input"), {value}));
  dom.document.querySelectorAll = selector => selector.includes("ui-theme") ? radios : [];
  let current = {supported:true,registration:"registered",surface:"ready",desired:{revision:"initial",enabled:true,binding:{modifiers:["ctrl","alt"],key:"KeyJ"},theme_id:"star"}};
  const component = desktopSettings(async () => structuredClone(current), async (path, body) => {
    if (path === "/api/desktop/check") return {};
    assert.equal(path, "/api/desktop/settings");
    writes.push(structuredClone(body));
    if (outcome === "rejected" && writes.length === 1) throw Object.assign(new Error("rejected"), {status:409});
    current = {...current, last_operation:body.operation_id, desired:{...current.desired, revision:"r"+writes.length, binding:body.binding, enabled:body.enabled, theme_id:body.theme_id}};
    return structuredClone(current);
  });
  await component.open();
  assert.equal(radios[0].checked, true);
  dom.select("#desktop-form").elements.key.value = "KeyK"; // unsaved shortcut edit
  radios[1].checked = true; radios[1].fire("change"); await tick(); await tick();
  assert.deepEqual(writes[0].binding, {modifiers:["ctrl","alt"], key:"KeyJ"}, "theme save must keep the saved shortcut");
  assert.equal(writes[0].theme_id, "frost");
  assert.equal(writes[0].expected_revision, "initial");
  if (outcome === "rejected") {
    assert.equal(radios[0].checked, true, "a rejected theme reverts the selection");
    assert.equal(dom.document.documentElement.dataset.theme, "star");
    assert.notEqual(dom.select("#theme-status").textContent, "");
    component.stop();
    return;
  }
  assert.equal(dom.document.documentElement.dataset.theme, "frost");
  dom.select("#desktop-manual-apply").fire("click"); await tick(); await tick();
  assert.equal(writes[1].expected_revision, "r1", "a later shortcut save follows the theme revision");
  assert.equal(writes[1].binding.key, "KeyK");
  assert.equal(writes[1].theme_id, "frost");
  component.stop();
});

for (const writer of ["this page", "another page"]) test(`a lost theme response is reconciled by operation identity (${writer})`, async () => {
  const dom = domFixture(), writes = [];
  globalThis.document = dom.document; globalThis.window = new EventTarget();
  const radios = ["star", "frost"].map(value => Object.assign(dom.document.createElement("input"), {value}));
  dom.document.querySelectorAll = selector => selector.includes("ui-theme") ? radios : [];
  let current = {supported:true,registration:"registered",surface:"ready",desired:{revision:"r1",enabled:true,binding:{modifiers:["ctrl","alt"],key:"KeyJ"},theme_id:"star"}};
  const commit = (body, operation) => {
    current = {...current, last_operation:operation, desired:{...current.desired, revision:"r"+(Number(current.desired.revision.slice(1))+1), binding:body.binding, enabled:body.enabled, theme_id:body.theme_id}};
  };
  const component = desktopSettings(async () => structuredClone(current), async (path, body) => {
    if (path === "/api/desktop/check") return {};
    writes.push(structuredClone(body));
    if (writes.length === 1) {
      // The server applies frost, but this page never receives the response.
      commit(body, writer === "this page" ? body.operation_id : "other-page-operation");
      throw new Error("connection reset");
    }
    if (body.expected_revision !== current.desired.revision) throw Object.assign(new Error("revision conflict"), {status:409});
    commit(body, body.operation_id);
    return structuredClone(current);
  });
  await component.open();
  dom.select("#desktop-form").elements.key.value = "KeyK"; // unsaved shortcut edit
  radios[1].checked = true; radios[1].fire("change"); await tick(); await tick(); await tick();
  assert.equal(dom.document.documentElement.dataset.theme, "frost");
  assert.equal(radios[1].checked, true);
  dom.select("#desktop-manual-apply").fire("click"); await tick(); await tick(); await tick();
  if (writer === "this page") {
    assert.equal(dom.select("#theme-status").textContent, "同时应用于快捷面板和此页面。");
    assert.equal(writes[1].expected_revision, "r2", "the reconciled save advances the shortcut baseline");
    assert.equal(writes[1].theme_id, "frost");
    assert.equal(current.desired.binding.key, "KeyK", "the unsaved shortcut edit is kept and saved");
  } else {
    assert.equal(writes[1].expected_revision, "r1", "another page's save keeps conflict protection");
    assert.equal(current.desired.binding.key, "KeyJ");
  }
  component.stop();
});

for (const writer of ["this page", "another page"]) test(`an unknown theme save is settled by a later snapshot after the immediate check fails (${writer})`, async () => {
  const dom = domFixture(), writes = [];
  globalThis.document = dom.document; globalThis.window = new EventTarget();
  const radios = ["star", "frost"].map(value => Object.assign(dom.document.createElement("input"), {value}));
  dom.document.querySelectorAll = selector => selector.includes("ui-theme") ? radios : [];
  let current = {supported:true,registration:"registered",surface:"ready",desired:{revision:"r1",enabled:true,binding:{modifiers:["ctrl","alt"],key:"KeyJ"},theme_id:"star"}};
  let offline = false;
  const commit = (body, operation) => {
    current = {...current, last_operation:operation, desired:{...current.desired, revision:"r"+(Number(current.desired.revision.slice(1))+1), binding:body.binding, enabled:body.enabled, theme_id:body.theme_id}};
  };
  const component = desktopSettings(async () => {
    if (offline) throw new Error("temporarily unreachable");
    return structuredClone(current);
  }, async (path, body) => {
    if (path === "/api/desktop/check") return {};
    writes.push(structuredClone(body));
    if (writes.length === 1) {
      commit(body, writer === "this page" ? body.operation_id : "other-page-operation");
      offline = true; // the response and the immediate check are both lost
      throw new Error("connection reset");
    }
    if (body.expected_revision !== current.desired.revision) throw Object.assign(new Error("revision conflict"), {status:409});
    commit(body, body.operation_id);
    return structuredClone(current);
  });
  await component.open();
  dom.select("#desktop-form").elements.key.value = "KeyK"; // unsaved shortcut edit
  radios[1].checked = true; radios[1].fire("change"); await tick(); await tick(); await tick();
  assert.equal(dom.document.documentElement.dataset.theme, "star", "an unconfirmed theme is not shown as applied");
  offline = false;
  await component.reconcileLocale();
  assert.equal(dom.document.documentElement.dataset.theme, "frost");
  dom.select("#desktop-manual-apply").fire("click"); await tick(); await tick(); await tick();
  if (writer === "this page") {
    assert.equal(writes[1].expected_revision, "r2", "the later snapshot confirms this operation and advances the baseline");
    assert.equal(writes[1].theme_id, "frost");
    assert.equal(current.desired.binding.key, "KeyK", "the unsaved shortcut edit is kept and saved");
    assert.equal(dom.select("#theme-status").textContent, "同时应用于快捷面板和此页面。");
  } else {
    assert.equal(writes[1].expected_revision, "r1", "another page's save keeps conflict protection");
    assert.equal(current.desired.binding.key, "KeyJ");
  }
  component.stop();
});

for (const [writer, next] of [["this page", "save again"], ["this page", "refresh then save"], ["another page", "save again"]]) test(`a theme confirmed during an unresolved shortcut save updates the baseline once that save ends (${writer}, ${next})`, async () => {
  const dom = domFixture(), writes = [];
  globalThis.document = dom.document; globalThis.window = new EventTarget();
  const radios = ["star", "frost"].map(value => Object.assign(dom.document.createElement("input"), {value}));
  dom.document.querySelectorAll = selector => selector.includes("ui-theme") ? radios : [];
  let current = {supported:true,registration:"registered",surface:"ready",desired:{revision:"r1",enabled:true,binding:{modifiers:["ctrl","alt"],key:"KeyJ"},theme_id:"star"}};
  let offline = false;
  const commit = (body, operation) => {
    current = {...current, last_operation:operation, desired:{...current.desired, revision:"r"+(Number(current.desired.revision.slice(1))+1), binding:body.binding, enabled:body.enabled, theme_id:body.theme_id}};
  };
  const component = desktopSettings(async () => {
    if (offline) throw new Error("temporarily unreachable");
    return structuredClone(current);
  }, async (path, body) => {
    if (path === "/api/desktop/check") return {};
    writes.push(structuredClone(body));
    if (writes.length === 1) {
      commit(body, writer === "this page" ? body.operation_id : "other-page-operation");
      offline = true;
      throw new Error("connection reset");
    }
    if (body.expected_revision !== current.desired.revision) throw Object.assign(new Error("revision conflict"), {status:409});
    commit(body, body.operation_id);
    return structuredClone(current);
  });
  const settle = async () => { for (let i = 0; i < 6; i++) await tick(); };
  await component.open();
  dom.select("#desktop-form").elements.key.value = "KeyK"; // unsaved shortcut edit
  radios[1].checked = true; radios[1].fire("change"); await settle();
  offline = false;
  // The user saves before any automatic refresh: the old baseline is rejected,
  // and the error check is what first confirms the earlier theme save.
  dom.select("#desktop-manual-apply").fire("click"); await settle();
  assert.equal(writes[1].expected_revision, "r1");
  if (next === "refresh then save") await component.reconcileLocale();
  dom.select("#desktop-manual-apply").fire("click"); await settle();
  const last = writes.at(-1);
  if (writer === "this page") {
    assert.equal(last.expected_revision, "r2", "the confirmed theme revision becomes the shortcut baseline");
    assert.equal(last.theme_id, "frost");
    assert.equal(current.desired.binding.key, "KeyK", "the unsaved shortcut edit is kept and saved");
    assert.equal(current.desired.theme_id, "frost");
  } else {
    assert.equal(last.expected_revision, "r1", "another page's save keeps conflict protection");
    assert.equal(current.desired.binding.key, "KeyJ");
  }
  component.stop();
});

test("recording checks and applies immediately, restores on conflict, and manual apply reveals on change", async () => {
  const dom = domFixture(), calls = [];
  globalThis.document = dom.document; globalThis.window = new EventTarget();
  let current = {supported:true,registration:"registered",surface:"ready",desired:{revision:"r1",enabled:true,binding:{modifiers:["ctrl","alt"],key:"KeyJ"},theme_id:"star"}};
  let rejectCheck = false;
  let applyGate = null;
  const component = desktopSettings(async () => structuredClone(current), async (path, body) => {
    calls.push({path, body:structuredClone(body)});
    if (path.endsWith("/recording/start")) return {recording_id:"rec-1"};
    if (path.endsWith("/recording/cancel")) return {};
    if (path.endsWith("/recording/poll")) return {recording_id:"rec-1", binding:{modifiers:["ctrl","alt"], key:"KeyK"}};
    if (path === "/api/desktop/check") {
      if (rejectCheck) throw Object.assign(new Error("Shortcut conflict"), {status:409});
      return {};
    }
    if (path === "/api/desktop/settings") {
      if (applyGate) await applyGate.promise;
      current = {...current, last_operation:body.operation_id, desired:{...current.desired, revision:"r2", binding:body.binding, enabled:body.enabled}};
      return structuredClone(current);
    }
    throw new Error(path);
  });
  await component.open();
  assert.equal(dom.select("#desktop-manual-apply").hidden, true);

  // 1. Check conflict restores old binding and reports error in #desktop-record-status.
  rejectCheck = true;
  dom.select("#desktop-record-start").fire("click");
  for (let i = 0; i < 6; i++) await tick();
  assert.equal(calls.some(c => c.path === "/api/desktop/check"), true);
  assert.equal(calls.some(c => c.path === "/api/desktop/settings"), false);
  assert.equal(dom.select("#desktop-form").elements.key.value, "KeyJ");
  assert.match(dom.select("#desktop-record-status").textContent, /Shortcut conflict/);

  // 2. Successful check proceeds to apply while keeping #desktop-fields enabled.
  rejectCheck = false;
  applyGate = deferred();
  calls.length = 0;
  dom.select("#desktop-record-start").fire("click");
  for (let i = 0; i < 5; i++) await tick();
  assert.equal(dom.select("#desktop-fields").disabled, false);
  assert.equal(dom.select("#desktop-form").getAttribute("aria-busy"), "true");
  applyGate.resolve();
  for (let i = 0; i < 5; i++) await tick();
  assert.deepEqual(calls.filter(c => c.path === "/api/desktop/check" || c.path === "/api/desktop/settings").map(c => c.path), ["/api/desktop/check", "/api/desktop/settings"]);
  assert.equal(dom.select("#desktop-form").elements.key.value, "KeyK");
  assert.equal(dom.select("#desktop-record-status").textContent, "已更新快捷键。");

  // 3. Manual key change reveals #desktop-manual-apply and hides it once applied.
  dom.select("#desktop-form").elements.key.value = "KeyM";
  dom.select("#desktop-form").fire("input");
  assert.equal(dom.select("#desktop-manual-apply").hidden, false);
  applyGate = null;
  dom.select("#desktop-manual-apply").fire("click");
  for (let i = 0; i < 5; i++) await tick();
  assert.equal(current.desired.binding.key, "KeyM");
  assert.equal(dom.select("#desktop-manual-apply").hidden, true);
  component.stop();
});

test("toggling enabled keeps unsaved manual binding draft and recovers on 409 conflict retry", async () => {
  const dom = domFixture(), writes = [];
  globalThis.document = dom.document; globalThis.window = new EventTarget();
  let current = {supported:true,registration:"registered",surface:"ready",desired:{revision:"r1",enabled:true,binding:{modifiers:["ctrl","alt"],key:"KeyJ"},theme_id:"star"}};
  const component = desktopSettings(async () => structuredClone(current), async (path, body) => {
    if (path === "/api/desktop/check") return {};
    writes.push(structuredClone(body));
    if (body.expected_revision !== current.desired.revision) throw Object.assign(new Error("conflict"), {status:409});
    current = {...current, last_operation:body.operation_id, desired:{...current.desired, revision:"r"+(writes.length+1), enabled:body.enabled, binding:body.binding}};
    return structuredClone(current);
  });
  await component.open();

  // R1-5: Change manual key without applying, then toggle enabled switch.
  dom.select("#desktop-form").elements.key.value = "KeyK";
  dom.select("#desktop-form").fire("input");
  assert.equal(dom.select("#desktop-manual-apply").hidden, false);

  const enabled = dom.select("#desktop-form").elements.enabled;
  enabled.checked = false;
  enabled.fire("change");
  for (let i = 0; i < 4; i++) await tick();
  assert.equal(writes.length, 1);
  assert.equal(writes[0].enabled, false);
  assert.equal(writes[0].binding.key, "KeyJ");
  assert.equal(dom.select("#desktop-form").elements.key.value, "KeyK");
  assert.equal(dom.select("#desktop-manual-apply").hidden, false);

  // R1-6: Another window updates binding concurrently; toggle gets 409, refreshes, and next click succeeds.
  current = {...current, desired:{...current.desired, revision:"r-external", binding:{modifiers:["ctrl","alt"], key:"KeyP"}}};
  enabled.checked = true;
  enabled.fire("change");
  for (let i = 0; i < 5; i++) await tick();
  assert.equal(writes.length, 2);
  assert.equal(enabled.checked, false);

  enabled.checked = true;
  enabled.fire("change");
  for (let i = 0; i < 5; i++) await tick();
  assert.equal(writes.length, 3);
  assert.equal(writes[2].expected_revision, "r-external");
  assert.equal(writes[2].binding.key, "KeyP");
  assert.equal(current.desired.enabled, true);
  assert.equal(dom.select("#desktop-form").elements.key.value, "KeyK");
  component.stop();
});

test("R2-4: enabled toggle uses post-cancel binding and syncs unedited manual fields on 409", async () => {
  const dom = domFixture(), writes = [];
  globalThis.document = dom.document; globalThis.window = new EventTarget();
  let current = {supported:true,registration:"registered",surface:"ready",desired:{revision:"r1",enabled:true,binding:{modifiers:["ctrl","alt"],key:"KeyJ"},theme_id:"star"}};
  let cancelGate = null;
  let pollGate = deferred();
  const component = desktopSettings(async () => structuredClone(current), async (path, body) => {
    if (path.endsWith("/recording/start")) return {recording_id:"rec-1"};
    if (path.endsWith("/recording/poll")) return pollGate.promise;
    if (path.endsWith("/recording/cancel")) {
      if (cancelGate) await cancelGate.promise;
      return {};
    }
    if (path === "/api/desktop/check") return {};
    writes.push(structuredClone(body));
    if (body.expected_revision !== current.desired.revision) throw Object.assign(new Error("conflict"), {status:409});
    current = {...current, last_operation:body.operation_id, desired:{...current.desired, revision:"r"+(writes.length+1), enabled:body.enabled, binding:body.binding}};
    return structuredClone(current);
  });
  await component.open();

  // Start recording; toggle enabled while /recording/cancel is awaiting and another refresh updates binding to KeyR/r2.
  cancelGate = deferred();
  dom.select("#desktop-record-start").fire("click");
  await tick();
  const enabled = dom.select("#desktop-form").elements.enabled;
  enabled.checked = false;
  enabled.fire("change");
  await tick();

  current = {...current, desired:{...current.desired, revision:"r2", binding:{modifiers:["ctrl","alt"], key:"KeyR"}}};
  await component.reconcileLocale();
  cancelGate.resolve();
  for (let i = 0; i < 6; i++) await tick();

  assert.equal(writes.length, 1);
  assert.equal(writes[0].expected_revision, "r2");
  assert.equal(writes[0].binding.key, "KeyR");
  assert.equal(writes[0].enabled, false);
  assert.equal(dom.select("#desktop-form").elements.key.value, "KeyR");

  // With unedited manual fields, external 409 refreshes manual inputs to the newer server binding.
  current = {...current, desired:{...current.desired, revision:"r-external", binding:{modifiers:["ctrl","alt"], key:"KeyP"}}};
  enabled.checked = true;
  enabled.fire("change");
  for (let i = 0; i < 6; i++) await tick();
  assert.equal(writes.length, 2);
  assert.equal(dom.select("#desktop-form").elements.key.value, "KeyP");

  pollGate.resolve({});
  component.stop();
});

test("R3-5: manual shortcut edited while 409 recovery GET is in flight is not overwritten", async () => {
  const dom = domFixture(), writes = [];
  globalThis.document = dom.document; globalThis.window = new EventTarget();
  let current = {supported:true,registration:"registered",surface:"ready",desired:{revision:"r1",enabled:true,binding:{modifiers:["ctrl","alt"],key:"KeyJ"},theme_id:"star"}};
  let getCount = 0;
  let recoveryGetGate = null;
  const component = desktopSettings(async () => {
    getCount += 1;
    if (getCount === 2 && recoveryGetGate) await recoveryGetGate.promise;
    return structuredClone(current);
  }, async (path, body) => {
    if (path === "/api/desktop/check") return {};
    writes.push(structuredClone(body));
    if (body.expected_revision !== current.desired.revision) throw Object.assign(new Error("conflict"), {status:409});
    current = {...current, last_operation:body.operation_id, desired:{...current.desired, revision:"r2", enabled:body.enabled, binding:body.binding}};
    return structuredClone(current);
  });
  await component.open();

  current = {...current, desired:{...current.desired, revision:"r-external", binding:{modifiers:["ctrl","alt"], key:"KeyP"}}};
  recoveryGetGate = deferred();
  const enabled = dom.select("#desktop-form").elements.enabled;
  enabled.checked = false;
  enabled.fire("change");
  await tick();

  dom.select("#desktop-form").elements.key.value = "KeyZ";
  dom.select("#desktop-form").elements.key.fire("change");

  recoveryGetGate.resolve();
  for (let i = 0; i < 6; i++) await tick();
  assert.equal(writes.length, 1);
  assert.equal(dom.select("#desktop-form").elements.key.value, "KeyZ");
  assert.equal(dom.select("#desktop-manual-apply").hidden, false);
  component.stop();
});

test("R4-5 & R4-6: manual key edit during enabled toggle does not break lost-reply reconciliation, and manual apply keeps newer draft", async () => {
  for (const committed of [false, true]) {
    const dom = domFixture(), writes = [];
    globalThis.document = dom.document; globalThis.window = new EventTarget();
    let current = {supported:true,registration:"registered",surface:"ready",desired:{revision:"r1",enabled:true,binding:{modifiers:["ctrl","alt"],key:"KeyJ"},theme_id:"star"}};
    let firstPostGate = null;
    const component = desktopSettings(async () => structuredClone(current), async (path, body) => {
      if (path === "/api/desktop/check") return {};
      writes.push(structuredClone(body));
      if (writes.length === 1 && firstPostGate) {
        await firstPostGate.promise;
        if (committed) {
          current = {...current, last_operation:body.operation_id, desired:{...current.desired, revision:"r2", enabled:body.enabled, binding:body.binding}};
        }
        throw new Error("connection lost");
      }
      current = {...current, last_operation:body.operation_id, desired:{...current.desired, revision:"r"+(writes.length+1), enabled:body.enabled, binding:body.binding}};
      return structuredClone(current);
    });
    await component.open();

    firstPostGate = deferred();
    const enabled = dom.select("#desktop-form").elements.enabled;
    enabled.checked = false;
    enabled.fire("change");
    await tick();

    // Editing manual key clears pending while POST #1 is still in flight; reject with network drop.
    dom.select("#desktop-form").elements.key.value = "KeyZ";
    dom.select("#desktop-form").elements.key.fire("change");
    firstPostGate.resolve();
    for (let i = 0; i < 6; i++) await tick();

    assert.equal(dom.select("#desktop-form").elements.key.value, "KeyZ", "manual edit survives");
    if (committed) {
      assert.equal(enabled.checked, false);
      assert.doesNotMatch(dom.select("#desktop-state").textContent, /Cannot read|null/i);
    } else {
      assert.equal(enabled.checked, true);
      assert.match(dom.select("#desktop-state").textContent, /connection lost/i);
    }
    component.stop();
  }

  // R4-6: Manual Apply of KeyK followed by selecting KeyP before reply settles keeps KeyP and shows #desktop-manual-apply.
  const dom = domFixture();
  globalThis.document = dom.document; globalThis.window = new EventTarget();
  let current = {supported:true,registration:"registered",surface:"ready",desired:{revision:"r1",enabled:true,binding:{modifiers:["ctrl","alt"],key:"KeyJ"},theme_id:"star"}};
  const applyGate = deferred();
  const component = desktopSettings(async () => structuredClone(current), async (path, body) => {
    if (path === "/api/desktop/check") return {};
    await applyGate.promise;
    current = {...current, last_operation:body.operation_id, desired:{...current.desired, revision:"r2", binding:body.binding, enabled:body.enabled}};
    return structuredClone(current);
  });
  await component.open();
  dom.select("#desktop-form").elements.key.value = "KeyK";
  dom.select("#desktop-form").elements.key.fire("change");
  dom.select("#desktop-manual-apply").fire("click");
  await tick(); await tick();
  dom.select("#desktop-form").elements.key.value = "KeyP";
  dom.select("#desktop-form").elements.key.fire("change");
  applyGate.resolve();
  for (let i = 0; i < 6; i++) await tick();
  assert.equal(current.desired.binding.key, "KeyK");
  assert.equal(dom.select("#desktop-form").elements.key.value, "KeyP");
  assert.equal(dom.select("#desktop-manual-apply").hidden, false);
  component.stop();
});

test("R5-3 & R5-4: manual apply protects drafts edited during check/lost-reply GET, and recording uses post-cancel enabled state", async () => {
  // R5-3a: Manual key selected during /api/desktop/check is preserved after apply settles.
  {
    const dom = domFixture();
    globalThis.document = dom.document; globalThis.window = new EventTarget();
    let current = {supported:true,registration:"registered",surface:"ready",desired:{revision:"r1",enabled:true,binding:{modifiers:["ctrl","alt"],key:"KeyJ"},theme_id:"star"}};
    const checkGate = deferred();
    const component = desktopSettings(async () => structuredClone(current), async (path, body) => {
      if (path === "/api/desktop/check") { await checkGate.promise; return {}; }
      current = {...current, last_operation:body.operation_id, desired:{...current.desired, revision:"r2", binding:body.binding, enabled:body.enabled}};
      return structuredClone(current);
    });
    await component.open();
    dom.select("#desktop-form").elements.key.value = "KeyK";
    dom.select("#desktop-form").elements.key.fire("change");
    dom.select("#desktop-manual-apply").fire("click");
    await tick();
    dom.select("#desktop-form").elements.key.value = "KeyP";
    dom.select("#desktop-form").elements.key.fire("change");
    checkGate.resolve();
    for (let i = 0; i < 6; i++) await tick();
    assert.equal(current.desired.binding.key, "KeyK");
    assert.equal(dom.select("#desktop-form").elements.key.value, "KeyP");
    assert.equal(dom.select("#desktop-manual-apply").hidden, false);
    component.stop();
  }

  // R5-3b: Manual apply with lost response + GET confirmation still preserves KeyP edited before completion.
  {
    const dom = domFixture();
    globalThis.document = dom.document; globalThis.window = new EventTarget();
    let current = {supported:true,registration:"registered",surface:"ready",desired:{revision:"r1",enabled:true,binding:{modifiers:["ctrl","alt"],key:"KeyJ"},theme_id:"star"}};
    const postGate = deferred();
    const component = desktopSettings(async () => structuredClone(current), async (path, body) => {
      if (path === "/api/desktop/check") return {};
      await postGate.promise;
      current = {...current, last_operation:body.operation_id, desired:{...current.desired, revision:"r2", binding:body.binding, enabled:body.enabled}};
      throw new Error("connection lost");
    });
    await component.open();
    dom.select("#desktop-form").elements.key.value = "KeyK";
    dom.select("#desktop-form").elements.key.fire("change");
    dom.select("#desktop-manual-apply").fire("click");
    await tick(); await tick();
    dom.select("#desktop-form").elements.key.value = "KeyP";
    dom.select("#desktop-form").elements.key.fire("change");
    postGate.resolve();
    for (let i = 0; i < 6; i++) await tick();
    assert.equal(dom.select("#desktop-form").elements.key.value, "KeyP");
    assert.equal(dom.select("#desktop-manual-apply").hidden, false);
    component.stop();
  }

  // R5-4: Slow recording/cancel where another window disables shortcut uses refreshed enabled=false and revision.
  {
    const dom = domFixture(), writes = [];
    globalThis.document = dom.document; globalThis.window = new EventTarget();
    let current = {supported:true,registration:"registered",surface:"ready",desired:{revision:"r1",enabled:true,binding:{modifiers:["ctrl","alt"],key:"KeyJ"},theme_id:"star"}};
    const cancelGate = deferred();
    const component = desktopSettings(async () => structuredClone(current), async (path, body) => {
      if (path.endsWith("/recording/start")) return {recording_id:"rec-1"};
      if (path.endsWith("/recording/poll")) return {recording_id:"rec-1", binding:{modifiers:["ctrl","alt"], key:"KeyK"}};
      if (path.endsWith("/recording/cancel")) { await cancelGate.promise; return {}; }
      if (path === "/api/desktop/check") return {};
      writes.push(structuredClone(body));
      if (body.expected_revision !== current.desired.revision) throw Object.assign(new Error("conflict"), {status:409});
      current = {...current, last_operation:body.operation_id, desired:{...current.desired, revision:"r3", binding:body.binding, enabled:body.enabled}};
      return structuredClone(current);
    });
    await component.open();
    dom.select("#desktop-record-start").fire("click");
    for (let i = 0; i < 4; i++) await tick();

    // Window B disables shortcut while /recording/cancel is pending; A reconciles snapshot, then cancel finishes.
    current = {...current, desired:{...current.desired, revision:"r2", enabled:false}};
    await component.reconcileLocale();
    cancelGate.resolve();
    for (let i = 0; i < 6; i++) await tick();

    assert.equal(writes.length, 1);
    assert.equal(writes[0].expected_revision, "r2");
    assert.equal(writes[0].enabled, false);
    assert.equal(writes[0].binding.key, "KeyK");
    assert.equal(current.desired.enabled, false);
    component.stop();
  }
});
