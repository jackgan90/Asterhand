import test from "node:test";
import assert from "node:assert/strict";

import {setLocale} from "../web/i18n.mjs";
import {tick, deferred} from "./web-fixture.mjs";
import {page} from "./web-page-fixture.mjs";

setLocale("zh-CN");

test("legacy network form disables save when clean, submits baseline name/llm/runtime, and guards close when dirty", async t => {
  let confirmCalls = 0, confirmAllow = false;
  const ui = await page(t, (path, body) => {
    if (path === "/api/info") {
      return {
        node_id:"local", name:"Local node", ready:true, version:"test", projects:[],
        network_warning:"", network_warning_key:"", peer_listen_state:"disabled",
        capabilities:{chat:{available:true},model_tasks:{available:true}},
      };
    }
    if (path === "/api/settings" && !body) {
      return {
        config:{node_id:"local", name:"Baseline Node", endpoint:"", peer_listen:"", agent_runtime:"openclaw", llm:{provider:"deepseek", model:"deepseek/deepseek-flash", credential_ref:"deepseek"}, projects:[]},
        revision:"rev-1", has_key:true, home:"home",
        runtimes:[{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
        providers:[{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash"]}],
      };
    }
    if (path === "/api/settings" && body) return {ready:true, revision:"rev-2", restart_required:false};
    if (path === "/api/probe") return {state:"not_run"};
    if (path === "/api/network") return {state:"not_installed", detail:"Optional"};
  });
  globalThis.confirm = () => { confirmCalls++; return confirmAllow; };
  assert.equal(ui.select("#node-warning").hidden, true);
  assert.equal(ui.select("#node-warning").textContent, "");
  ui.select("#settings-open").fire("click");
  await tick();

  const legacyForm = ui.select("#legacy-network-form");
  const saveBtn = ui.select("#legacy-network-save");
  const dirtyNote = ui.select("#legacy-network-dirty");
  assert.equal(saveBtn.disabled, true);
  assert.equal(dirtyNote.hidden, true);

  ui.select("#legacy-endpoint").value = " https://100.64.0.1:17433 ";
  legacyForm.fire("input");
  assert.equal(saveBtn.disabled, false);
  assert.equal(dirtyNote.hidden, false);

  // Close blocked when confirm returns false.
  ui.select("#settings-close").fire("click");
  assert.equal(confirmCalls, 1);
  assert.equal(ui.select("#settings").open, true);

  legacyForm.fire("submit");
  await tick(); await tick();
  const write = ui.requests.find(r => r.path === "/api/settings" && r.options.method === "POST");
  assert.equal(write.body.name, "Baseline Node");
  assert.equal(write.body.llm.model, "deepseek/deepseek-flash");
  assert.equal(write.body.agent_runtime, "openclaw");
  assert.equal(write.body.endpoint, "https://100.64.0.1:17433");
  assert.equal(write.body.peer_listen, "");
  assert.equal(saveBtn.disabled, true);
  assert.equal(dirtyNote.hidden, true);
});

test("legacy network form preserves concurrent window settings and cancels queued submit when discarded", async t => {
  let serverConfig = {
    node_id:"local", name:"Window A Name", endpoint:"https://100.64.0.1:17433", peer_listen:"",
    agent_runtime:"openclaw", llm:{provider:"deepseek", model:"deepseek/deepseek-flash", credential_ref:"deepseek"},
    projects:[],
  };
  let serverRev = "rev-1";
  let renameGate = deferred();
  const ui = await page(t, async (path, body) => {
    if (path === "/api/peers") return new Promise(() => {});
    if (path === "/api/settings" && !body) {
      return {
        config: structuredClone(serverConfig),
        revision: serverRev, has_key: true, home: "home",
        runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
        providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
      };
    }
    if (path === "/api/settings/credential") return {has_key:true, revision:serverRev, ready:false};
    if (path === "/api/settings" && body) {
      serverRev = "rev-legacy";
      return {ready:true, revision:serverRev, restart_required:false};
    }
    if (path === "/api/automation/human-call") {
      await renameGate.promise;
      return {error:{code:"conflict", message:"conflict"}};
    }
    if (path === "/api/probe") return {state:"not_run"};
    if (path === "/api/network") return {state:"not_installed", detail:"Optional"};
  });
  globalThis.confirm = () => true;

  // R1-1 (path 1 & 2): Window B changes name and endpoint while Window A has edited only root.
  ui.select("#settings-open").fire("click");
  await tick();
  ui.select("#legacy-root").value = "D:\\OnlyRoot";
  ui.select("#legacy-network-form").fire("input");

  serverConfig.name = "Window B Name";
  serverConfig.endpoint = "https://100.64.0.2:17433";
  serverRev = "rev-b";

  // Credential save sees revision mismatch and triggers reloadBaseline, syncing unedited endpoint to B while keeping OnlyRoot.
  ui.select("#credential-replace").fire("click");
  ui.select("#credential-input").value = "sk-updated";
  ui.select("#credential-input").fire("input");
  ui.select("#credential-save").fire("click");
  for (let i = 0; i < 6; i++) await tick();

  ui.select("#legacy-network-form").fire("submit");
  await tick(); await tick();
  const legacyWrite = ui.requests.find(r => r.path === "/api/settings" && r.options.method === "POST");
  assert.equal(legacyWrite.body.name, "Window B Name");
  assert.equal(legacyWrite.body.endpoint, "https://100.64.0.2:17433");
  assert.equal(legacyWrite.body.root, "D:\\OnlyRoot");

  // R1-2: Queued legacy submit is cancelled when user closes and confirms discard before queue reaches it.
  const writesBefore = ui.requests.filter(r => r.path === "/api/settings" && r.options.method === "POST").length;
  ui.select("#settings-name").value = "Slow Name";
  ui.select("#settings-name").fire("input");
  ui.select("#settings-name").fire("blur");
  await tick();

  ui.select("#legacy-endpoint").value = "https://100.64.0.99:17433";
  ui.select("#legacy-network-form").fire("input");
  ui.select("#legacy-network-form").fire("submit");
  ui.select("#settings-close").fire("click");
  assert.equal(ui.select("#settings").open, false);

  renameGate.resolve();
  for (let i = 0; i < 6; i++) await tick();
  const writesAfter = ui.requests.filter(r => r.path === "/api/settings" && r.options.method === "POST").length;
  assert.equal(writesAfter, writesBefore);
});
