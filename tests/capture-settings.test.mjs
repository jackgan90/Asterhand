import test from "node:test";
import assert from "node:assert/strict";
import {captureSettings} from "../web/capture-settings.mjs";
import {liveEditors} from "../web/sharedassets/live-editors.mjs";
import {deferred, domFixture, tick} from "./web-fixture.mjs";

const shortcut = key => ({modifiers:["ctrl", "alt"], key});
const flush = async () => { for (let i = 0; i < 6; i++) await tick(); };

async function fixture(t) {
  const dom = domFixture(), $ = dom.select;
  globalThis.document = dom.document;
  globalThis.window = new EventTarget();
  const dialog = $("#settings");
  dialog.open = true;
  const editors = liveEditors();
  const desired = {revision:"r0", binding:shortcut("KeyS"), enabled:true, hide_chat:true};
  const state = {supported:true, available:true, hotkey_available:true, desired,
    registration:"registered", effective_binding:desired.binding};
  const fields = $("#capture-form").elements;
  const calls = [], scope = {active:true}, poll = deferred();
  let seq = 0;
  const controls = {
    conflict:false, reject:false, dropReply:false,
    async post(path, body) {
      calls.push({path, body});
      if (path.endsWith("/recording/start")) return {recording_id:"lease"};
      if (path.endsWith("/recording/poll")) return poll.promise;
      if (path.endsWith("/recording/cancel")) return {};
      if (path.endsWith("/check")) {
        if (controls.conflict) throw new Error("In use");
        return {};
      }
      assert.equal(path, "/api/automation/human-call");
      assert.equal(body.operation, "settings_patch");
      const {settings, expected_revision, reset, ...changes} = body.arguments;
      assert.equal(settings, "capture");
      if (controls.reject || expected_revision !== state.desired.revision) {
        return {error:{code:"conflict",message:"Changed elsewhere"}};
      }
      state.desired = {...(reset ? desired : {...state.desired, ...changes}), revision:"r" + (++seq)};
      state.last_operation = body.operation_id;
      state.registration = state.desired.enabled ? "registered" : "disabled";
      state.effective_binding = state.desired.enabled ? state.desired.binding : undefined;
      if (controls.dropReply) throw new Error("Connection lost");
      return {data:structuredClone(state)};
    },
  };
  const component = captureSettings({
    api:async path => {
      assert.equal(path,"/api/desktop/capture");
      return structuredClone(state);
    },
    post:controls.post, listen:(el, event, callback) => el.addEventListener(event, callback),
    session:() => scope, editors,
  });
  t.after(() => { scope.active = false; component.stop(); });
  await component.open();
  const writes = () => calls.filter(c => c.path.endsWith("/human-call")).map(c => c.body);
  return {$, fields, calls, writes, controls, component, state, editors, poll};
}

test("capture switches preserve the manual binding, reconcile lost replies and reset only capture", async t => {
  const {$, fields, writes, calls, controls, state} = await fixture(t);
  assert.equal(fields.key.value, "KeyS");
  fields.key.value = "KeyK";
  fields.key.fire("change");
  assert.equal($("#capture-apply").hidden, false);
  fields.hide_chat.checked = false;
  fields.hide_chat.fire("change");
  await flush();
  assert.deepEqual(writes()[0].arguments,{settings:"capture",expected_revision:"r0",hide_chat:false});
  assert.equal(state.desired.binding.key,"KeyS");
  assert.equal(fields.key.value,"KeyK");
  controls.dropReply = true;
  $("#capture-apply").fire("click");
  await flush();
  assert.equal(writes().length,2);
  assert.deepEqual(calls[1].body,{action:"capture",binding:shortcut("KeyK")});
  assert.equal(state.desired.binding.key,"KeyK");
  assert.equal($("#capture-apply").hidden,true);
  assert.equal($("#capture-feedback").hidden,true);
  controls.dropReply = false;
  controls.reject = true;
  fields.enabled.checked = false;
  fields.enabled.fire("change");
  await flush();
  assert.equal(fields.enabled.checked,true);
  assert.equal($("#capture-feedback").hidden,false);
  controls.reject = false;
  $("#capture-reset").fire("click");
  await flush();
  assert.deepEqual(writes().at(-1).arguments,{settings:"capture",expected_revision:"r2",reset:true});
  assert.equal(fields.hide_chat.checked,true);
  assert.equal(fields.key.value,"KeyS");
});

test("capture recording rejects live commits, routes registered keys through poll and restores after collision", async t => {
  const {$, editors, controls, calls, poll, fields, writes} = await fixture(t);
  const [draft] = await editors.execute({action:"list"});
  const request = {editor:draft.draft_id};
  const before = await editors.execute({...request,action:"get"});
  $("#capture-record-start").fire("click");
  await flush();
  await assert.rejects(editors.execute({...request,action:"commit",expected_revision:before.revision,operation_id:"draft-save"}), {code:"busy"});
  controls.conflict = true;
  poll.resolve({binding:shortcut("KeyJ")});
  await flush();
  assert.deepEqual(calls.map(c=>c.path.split("/").at(-1)),["start","poll","cancel","check"]);
  assert.deepEqual(calls.at(-1).body,{action:"capture",binding:shortcut("KeyJ")});
  assert.equal(writes().length,0);
  assert.equal(fields.key.value,"KeyS");
  assert.equal($("#capture-feedback").hidden,false);
});

test("capture live editor replaces complete content, protects stale edits and commits through the original operation", async t => {
  const {$, fields, editors, component, state, writes} = await fixture(t);
  const [draft] = await editors.execute({action:"list"});
  assert.equal(draft.target.settings,"capture");
  assert.equal(draft.target.baseline_revision,"r0");
  const request = {editor:draft.draft_id};
  const before = await editors.execute({...request,action:"get"});
  const content = {enabled:false, binding:shortcut("KeyH"), hide_chat:false};
  const after = await editors.execute({...request,action:"update",expected_revision:before.revision,content});
  assert.equal(writes().length,0);
  assert.equal(fields.key.value,"KeyH");
  await assert.rejects(editors.execute({...request,action:"commit",expected_revision:before.revision}), {code:"conflict"});
  const saved = await editors.execute({...request,action:"commit",expected_revision:after.revision,operation_id:"original-child"});
  assert.equal(saved.state,"saved");
  assert.equal(writes()[0].operation_id,"original-child");
  assert.deepEqual(writes()[0].arguments,{settings:"capture",expected_revision:"r0",...content});
  fields.key.value = "KeyN";
  fields.key.fire("change");
  state.desired = {...state.desired, hide_chat:true, revision:"changed-by-menu"};
  await component.refreshIfOpen();
  assert.equal($("#capture-reload").hidden,false);
  assert.equal($("#capture-apply").disabled,true);
  assert.equal(fields.key.value,"KeyN");
  $("#capture-reload").fire("click");
  await flush();
  assert.equal(fields.key.value,"KeyH");
  assert.equal(fields.hide_chat.checked,true);
  assert.equal(writes().length,1);
  $("#settings").close();
  assert.deepEqual(await editors.execute({action:"list"}),[]);
});
