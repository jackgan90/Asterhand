import test from "node:test";
import assert from "node:assert/strict";

import {setLocale} from "../web/i18n.mjs";
import {tick, descendants, deferred} from "./web-fixture.mjs";
import {page} from "./web-page-fixture.mjs";

setLocale("zh-CN");

test("device name saves on blur/Enter via settings_patch, skips unchanged, restores on Escape/empty", async t => {
  let currentRev = "rev-1";
  const ui = await page(t, (path, body) => {
    if (path === "/api/settings" && !body) {
      return {
        config: {node_id:"local", name:"Old Name", endpoint:"", peer_listen:"", agent_runtime:"openclaw", llm:{provider:"deepseek", model:"deepseek/deepseek-flash", credential_ref:"deepseek"}, projects:[]},
        revision: currentRev, has_key: true, home: "home",
        runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
        providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
      };
    }
    if (path === "/api/automation/human-call" && body?.operation === "settings_patch") {
      currentRev = "rev-2";
      return {data:{revision:currentRev, name:body.arguments.name, name_default:false, provider:"deepseek", model:"deepseek/deepseek-flash"}};
    }
    if (path === "/api/probe") return {state:"not_run"};
    if (path === "/api/network") return {state:"not_installed", detail:"Optional"};
  });
  ui.select("#settings-open").fire("click");
  await tick();
  const nameInput = ui.select("#settings-name");
  assert.equal(nameInput.value, "Old Name");

  // Unchanged blur sends nothing.
  nameInput.fire("blur"); await tick();
  assert.equal(ui.requests.filter(r => r.path === "/api/automation/human-call").length, 0);

  // Empty value restores baseline and shows error.
  nameInput.value = "   ";
  nameInput.fire("blur"); await tick();
  assert.equal(nameInput.value, "Old Name");
  assert.equal(ui.select("#settings-name-status").dataset.tone, "error");

  // Escape restores edited value without submitting.
  nameInput.value = "Temp";
  const esc = new Event("keydown", {cancelable:true});
  esc.key = "Escape";
  nameInput.dispatchEvent(esc);
  assert.equal(nameInput.value, "Old Name");

  // Changed value on blur sends settings_patch with only name + expected_revision and timestamped operation_id.
  nameInput.value = "New Name";
  nameInput.fire("blur"); await tick(); await tick();
  const patch = ui.requests.find(r => r.path === "/api/automation/human-call");
  assert.match(patch.body.operation_id, /^\d{13}_[0-9a-f]{32}$/);
  assert.deepEqual(patch.body.arguments, {settings:"node", expected_revision:"rev-1", name:"New Name"});
  assert.equal(ui.select("#settings-name-saved").hidden, false);
});

test("device name error without message_key falls back to localized save_failed and restores old name", async t => {
  const ui = await page(t, (path, body) => {
    if (path === "/api/settings" && !body) {
      return {
        config: {node_id:"local", name:"Old Name", endpoint:"", peer_listen:"", agent_runtime:"openclaw", llm:{provider:"deepseek", model:"deepseek/deepseek-flash", credential_ref:"deepseek"}, projects:[]},
        revision: "rev-1", has_key: true, home: "home",
        runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
        providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash"]}],
      };
    }
    if (path === "/api/automation/human-call") {
      return {error:{code:"invalid_operation_id", message:"invalid_operation_id"}};
    }
    if (path === "/api/probe") return {state:"not_run"};
    if (path === "/api/network") return {state:"not_installed", detail:"Optional"};
  });
  ui.select("#settings-open").fire("click");
  await tick();
  const nameInput = ui.select("#settings-name");
  nameInput.value = "Jack's home PC";
  nameInput.fire("blur");
  await tick(); await tick();
  assert.equal(nameInput.value, "Old Name");
  assert.equal(ui.select("#settings-name-status").dataset.tone, "error");
  assert.equal(ui.select("#settings-name-status").textContent, "保存失败，请稍后重试");
  assert.doesNotMatch(ui.select("#settings-name-status").textContent, /invalid_operation_id/);
});

test("model selection disables without key, switches immediately with key, and reverts on busy", async t => {
  let busy = false;
  let hasKey = false;
  const ui = await page(t, (path, body) => {
    if (path === "/api/settings" && !body) {
      return {
        config: {node_id:"local", name:"Node", endpoint:"", peer_listen:"", agent_runtime:"openclaw", llm:{provider:"deepseek", model:"deepseek/deepseek-flash", credential_ref:"deepseek"}, projects:[]},
        revision: "rev-1", has_key: hasKey, home: "home",
        runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
        providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
      };
    }
    if (path === "/api/settings/credential") { hasKey = true; return {has_key:true, revision:"rev-1", ready:false}; }
    if (path === "/api/automation/human-call") {
      if (busy) return {error:{code:"busy", message_key:"err.conv.busy_before_model_settings", message:"busy"}};
      return {data:{revision:"rev-3", name:"Node", name_default:false, provider:"deepseek", model:body.arguments.model}};
    }
    if (path === "/api/probe") return {state:"not_run"};
    if (path === "/api/network") return {state:"not_installed", detail:"Optional"};
  });
  ui.select("#settings-open").fire("click");
  await tick();
  const radios = descendants(ui.select("#model-options")).filter(el => el.tagName === "INPUT");
  assert.equal(radios.length, 2);
  assert.equal(radios.every(r => r.disabled), true);

  // Save credential to enable model radios.
  ui.select("#credential-input").value = "sk-test";
  ui.select("#credential-input").fire("input");
  ui.select("#credential-save").fire("click");
  await tick(); await tick();
  assert.equal(radios.every(r => !r.disabled), true);

  // Busy error reverts selection and uses valid operation_id format.
  busy = true;
  radios[0].checked = false; radios[1].checked = true;
  radios[1].fire("change"); await tick(); await tick();
  const modelPatch = ui.requests.find(r => r.path === "/api/automation/human-call");
  assert.match(modelPatch.body.operation_id, /^\d{13}_[0-9a-f]{32}$/);
  assert.equal(radios[0].checked, true);
  assert.equal(radios[1].checked, false);
  assert.equal(ui.select("#model-status").dataset.tone, "error");
});

test("model switching stays responsive without waiting on slow /api/peers probe", async t => {
  let rev = 1;
  const ui = await page(t, (path, body) => {
    if (path === "/api/peers") return new Promise(() => {});
    if (path === "/api/settings" && !body) {
      return {
        config: {node_id:"local", name:"Node", endpoint:"", peer_listen:"", agent_runtime:"openclaw", llm:{provider:"deepseek", model:"deepseek/deepseek-flash", credential_ref:"deepseek"}, projects:[]},
        revision: `rev-${rev}`, has_key: true, home: "home",
        runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
        providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash", "deepseek/deepseek-v4-pro"]}],
      };
    }
    if (path === "/api/automation/human-call") {
      rev += 1;
      return {data:{revision:`rev-${rev}`, name:"Node", name_default:false, provider:"deepseek", model:body.arguments.model}};
    }
    if (path === "/api/probe") return {state:"not_run"};
    if (path === "/api/network") return {state:"not_installed", detail:"Optional"};
  });
  ui.select("#settings-open").fire("click");
  await tick();
  const radios = descendants(ui.select("#model-options")).filter(el => el.tagName === "INPUT");
  assert.equal(radios.length, 3);

  radios[0].checked = false; radios[1].checked = true;
  radios[1].fire("change"); await tick(); await tick();
  assert.equal(ui.select("#model-status").textContent, "");

  radios[1].checked = false; radios[2].checked = true;
  radios[2].fire("change"); await tick(); await tick();
  const calls = ui.requests.filter(r => r.path === "/api/automation/human-call");
  assert.equal(calls.length, 2);
  assert.equal(calls[0].body.arguments.model, "deepseek/deepseek-v4-flash");
  assert.equal(calls[1].body.arguments.model, "deepseek/deepseek-v4-pro");
  assert.equal(calls[1].body.arguments.expected_revision, "rev-2");
});

test("device rename saves and unblocks immediate model switch while /api/peers is pending", async t => {
  let rev = 1;
  const ui = await page(t, (path, body) => {
    if (path === "/api/peers") return new Promise(() => {});
    if (path === "/api/settings" && !body) {
      return {
        config: {node_id:"local", name:"Old Name", endpoint:"", peer_listen:"", agent_runtime:"openclaw", llm:{provider:"deepseek", model:"deepseek/deepseek-flash", credential_ref:"deepseek"}, projects:[]},
        revision: `rev-${rev}`, has_key: true, home: "home",
        runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
        providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
      };
    }
    if (path === "/api/automation/human-call") {
      rev += 1;
      return {data:{revision:`rev-${rev}`, name:body.arguments.name || "Old Name", name_default:false, provider:"deepseek", model:body.arguments.model || "deepseek/deepseek-flash"}};
    }
    if (path === "/api/probe") return {state:"not_run"};
    if (path === "/api/network") return {state:"not_installed", detail:"Optional"};
  });
  ui.select("#settings-open").fire("click");
  await tick();
  const nameInput = ui.select("#settings-name");
  nameInput.value = "Fast Rename";
  nameInput.fire("blur");
  await tick(); await tick();
  assert.equal(ui.select("#settings-name-saved").hidden, false);

  const radios = descendants(ui.select("#model-options")).filter(el => el.tagName === "INPUT");
  radios[0].checked = false; radios[1].checked = true;
  radios[1].fire("change"); await tick(); await tick();
  const calls = ui.requests.filter(r => r.path === "/api/automation/human-call");
  assert.equal(calls.length, 2);
  assert.equal(calls[0].body.arguments.name, "Fast Rename");
  assert.equal(calls[1].body.arguments.model, "deepseek/deepseek-v4-flash");
  assert.equal(calls[1].body.arguments.expected_revision, "rev-2");
});

test("device name ignores IME composition keys and queues a newer value edited while first save is in flight", async t => {
  let rev = 1;
  const firstSave = deferred();
  let patchCount = 0;
  const ui = await page(t, async (path, body) => {
    if (path === "/api/peers") return new Promise(() => {});
    if (path === "/api/settings" && !body) {
      return {
        config: {node_id:"local", name:"Name A", endpoint:"", peer_listen:"", agent_runtime:"openclaw", llm:{provider:"deepseek", model:"deepseek/deepseek-flash", credential_ref:"deepseek"}, projects:[]},
        revision: `rev-${rev}`, has_key: true, home: "home",
        runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
        providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash"]}],
      };
    }
    if (path === "/api/automation/human-call") {
      patchCount += 1;
      if (patchCount === 1) await firstSave.promise;
      rev += 1;
      return {data:{revision:`rev-${rev}`, name:body.arguments.name, name_default:false, provider:"deepseek", model:"deepseek/deepseek-flash"}};
    }
    if (path === "/api/probe") return {state:"not_run"};
    if (path === "/api/network") return {state:"not_installed", detail:"Optional"};
  });
  ui.select("#settings-open").fire("click");
  await tick();
  const nameInput = ui.select("#settings-name");

  // R1-4: Enter during IME composition must not submit.
  nameInput.value = "pingyin";
  const imeEnter = new Event("keydown", {cancelable:true});
  imeEnter.key = "Enter";
  imeEnter.isComposing = true;
  nameInput.dispatchEvent(imeEnter);
  await tick();
  assert.equal(ui.requests.filter(r => r.path === "/api/automation/human-call").length, 0);

  // R1-3: Enter submits Name B; while in flight, edit to Name C and blur; Name B reply does not overwrite C and C submits next.
  nameInput.value = "Name B";
  nameInput.fire("input");
  const enterB = new Event("keydown", {cancelable:true});
  enterB.key = "Enter";
  nameInput.dispatchEvent(enterB);
  await tick();

  nameInput.value = "Name C";
  nameInput.fire("input");
  nameInput.fire("blur");
  await tick();

  firstSave.resolve();
  for (let i = 0; i < 6; i++) await tick();
  const calls = ui.requests.filter(r => r.path === "/api/automation/human-call");
  assert.equal(calls.length, 2);
  assert.equal(calls[0].body.arguments.name, "Name B");
  assert.equal(calls[1].body.arguments.name, "Name C");
  assert.equal(calls[1].body.arguments.expected_revision, "rev-2");
  assert.equal(nameInput.value, "Name C");
});
