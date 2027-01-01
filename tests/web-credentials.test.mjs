import test from "node:test";
import assert from "node:assert/strict";

import {setLocale} from "../web/sharedweb/i18n.mjs";
import {tick, descendants, deferred} from "./web-fixture.mjs";
import {page} from "./web-page-fixture.mjs";

setLocale("zh-CN");

test("credential card toggles states, saves via /api/settings/credential, confirms before clearing", async t => {
  let hasKey = true;
  let credentialRevision = "credential-first";
  const ui = await page(t, (path, body) => {
    if (path === "/api/settings" && !body) {
      return {
        config: {node_id:"local", name:"Node", endpoint:"", peer_listen:"", agent_runtime:"openclaw", llm:{provider:"deepseek", model:"deepseek/deepseek-flash", credential_ref:"deepseek"}, projects:[]},
        revision: "rev-1", has_key: hasKey, credential_revision: credentialRevision, home: "home",
        runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
        providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash"]}],
      };
    }
    if (path === "/api/settings/credential") {
      hasKey = !body.delete;
      credentialRevision = hasKey ? "credential-second" : "credential-cleared";
      return {has_key:hasKey, revision:"rev-1", credential_revision:credentialRevision, ready:false};
    }
    if (path === "/api/probe") return {state:"not_run"};
  }, () => {});

  ui.select("#settings-open").fire("click");
  await tick();
  assert.equal(ui.select("#credential-view").hidden, false);
  assert.equal(ui.select("#credential-edit").hidden, true);

  // Replace opens edit mode with cancel visible.
  ui.select("#credential-replace").fire("click");
  assert.equal(ui.select("#credential-view").hidden, true);
  assert.equal(ui.select("#credential-edit").hidden, false);
  assert.equal(ui.select("#credential-cancel").hidden, false);
  assert.equal(ui.select("#credential-save").disabled, true);

  ui.select("#credential-input").value = "sk-replaced";
  ui.select("#credential-input").fire("input");
  assert.equal(ui.select("#credential-save").disabled, false);
  ui.select("#credential-save").fire("click");
  await tick(); await tick();
  const saveReq = ui.requests.find(r => r.path === "/api/settings/credential");
  assert.deepEqual(saveReq.body, {key:"sk-replaced", expected_credential_revision:"credential-first"});
  assert.equal(ui.select("#credential-view").hidden, false);
  assert.equal(ui.requests.filter(r => r.path === "/api/probe" && r.options.method === "POST").length, 0);

  // Clear cancelled does not POST; confirmed deletes credential and enters uncancelled edit mode.
  ui.select("#credential-clear").fire("click");
  ui.choose("cancel");
  await tick();
  assert.equal(ui.requests.filter(r => r.path === "/api/settings/credential").length, 1);

  ui.select("#credential-clear").fire("click");
  ui.choose("confirm");
  await tick(); await tick();
  assert.deepEqual(ui.requests.filter(r => r.path === "/api/settings/credential").at(-1).body,
    {delete:true, expected_credential_revision:"credential-second"});
  assert.equal(ui.select("#credential-view").hidden, true);
  assert.equal(ui.select("#credential-edit").hidden, false);
  assert.equal(ui.select("#credential-cancel").hidden, true);
});

test("reopening settings isolates old credential save response and slow probe never blocks model switch or overwrites name edits", async t => {
  let probeGate = deferred();
  let credGate = deferred();
  let credCount = 0;
  let rev = 1;
  const ui = await page(t, async (path, body) => {
    if (path === "/api/peers") return new Promise(() => {});
    if (path === "/api/settings" && !body) {
      return {
        config: {node_id:"local", name:"Node", endpoint:"", peer_listen:"", agent_runtime:"openclaw", llm:{provider:"deepseek", model:"deepseek/deepseek-flash", credential_ref:"deepseek"}, projects:[]},
        revision: `rev-${rev}`, has_key: true, home: "home",
        runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
        providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
      };
    }
    if (path === "/api/settings/credential") {
      credCount += 1;
      if (credCount === 1) await credGate.promise;
      return {has_key:true, revision:`rev-${rev}`, ready:false};
    }
    if (path === "/api/automation/human-call") {
      rev += 1;
      return {data:{revision:`rev-${rev}`, name:"Node", name_default:false, provider:"deepseek", model:body.arguments.model}};
    }
    if (path === "/api/probe") return probeGate.promise;
  });

  // R1-8: A name edited while /api/probe is pending survives probe completion.
  ui.select("#settings-open").fire("click");
  await tick();
  ui.select("#settings-name").value = "Draft name";
  ui.select("#settings-name").fire("input");
  probeGate.resolve({state:"not_run"});
  await tick(); await tick();
  assert.equal(ui.select("#settings-name").value, "Draft name");

  // R1-7: Save credential, close and reopen before reply arrives; old reply must not clear new input.
  ui.select("#credential-replace").fire("click");
  ui.select("#credential-input").value = "sk-first";
  ui.select("#credential-input").fire("input");
  ui.select("#credential-save").fire("click");
  await tick();

  ui.select("#settings").close();
  ui.select("#settings-open").fire("click");
  await tick();
  ui.select("#credential-replace").fire("click");
  ui.select("#credential-input").value = "sk-second";
  ui.select("#credential-input").fire("input");

  credGate.resolve();
  await tick(); await tick();
  assert.equal(ui.select("#credential-input").value, "sk-second");
  assert.equal(ui.select("#credential-edit").hidden, false);

  // R1-8: Save second credential while probeGate2 is pending; immediate model switch is not blocked by probe.
  probeGate = deferred();
  ui.select("#credential-save").fire("click");
  await tick(); await tick();
  const radios = descendants(ui.select("#model-options")).filter(el => el.tagName === "INPUT");
  radios[0].checked = false; radios[1].checked = true;
  radios[1].fire("change");
  await tick(); await tick();
  assert.equal(ui.requests.filter(r => r.path === "/api/automation/human-call").length, 1);
  probeGate.resolve({state:"not_run"});
});
