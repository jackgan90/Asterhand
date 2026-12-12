import test from "node:test";
import assert from "node:assert/strict";

import {setLocale} from "../web/i18n.mjs";
import {tick, descendants, deferred} from "./web-fixture.mjs";
import {page} from "./web-page-fixture.mjs";

setLocale("zh-CN");

test("R2-1/R2-2/R2-3/R2-5/R2-7: round 2 race, draft preservation, rename conflict, reopen sync, and probe error handling", async t => {
  let serverConfig = {
    node_id:"local", name:"Old Name", endpoint:"https://100.64.0.1:17433", peer_listen:"",
    agent_runtime:"openclaw", llm:{provider:"deepseek", model:"deepseek/deepseek-flash", credential_ref:"deepseek"},
    projects:[],
  };
  let serverRev = "rev-1";
  let hasKey = false;
  let getSettingsHandler = null;
  let credHandler = null;
  let legacyPostHandler = null;
  let humanCallHandler = null;
  let probeHandler = async () => ({state:"not_run"});

  const ui = await page(t, async (path, body) => {
    if (path === "/api/peers") return new Promise(() => {});
    if (path === "/api/settings" && !body) {
      if (getSettingsHandler) return getSettingsHandler();
      return {
        config: structuredClone(serverConfig), revision: serverRev, has_key: hasKey, home: "home",
        runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
        providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
      };
    }
    if (path === "/api/settings/credential") return credHandler(body);
    if (path === "/api/settings" && body) return legacyPostHandler(body);
    if (path === "/api/automation/human-call") return humanCallHandler(body);
    if (path === "/api/probe") return probeHandler();
    if (path === "/api/network") return {state:"not_installed", detail:"Optional"};
  });

  // R2-5 + R2-7: Save credential, close+reopen before completion -> syncs has_key & model availability while preserving new input; probe error doesn't reject.
  const pressKey = (target, key) => {
    const ev = new Event("keydown", {cancelable:true});
    ev.key = key;
    target.dispatchEvent(ev);
  };
  ui.select("#settings-open").fire("click");
  await tick();
  const radios = () => descendants(ui.select("#model-options")).filter(el => el.tagName === "INPUT");
  assert.equal(radios()[0].disabled, true);

  const firstCredGate = deferred();
  credHandler = async () => {
    await firstCredGate.promise;
    hasKey = true;
    serverRev = "rev-cred";
    return {has_key:true, revision:serverRev, ready:true};
  };
  probeHandler = async () => { throw new Error("probe offline"); };

  ui.select("#credential-input").value = "sk-first";
  ui.select("#credential-input").fire("input");
  ui.select("#credential-save").fire("click");
  await tick();

  ui.select("#settings").close();
  ui.select("#settings-open").fire("click");
  await tick();
  ui.select("#credential-input").value = "sk-reopened";
  ui.select("#credential-input").fire("input");

  firstCredGate.resolve();
  for (let i = 0; i < 6; i++) await tick();
  assert.equal(radios()[0].disabled, false, "R2-5: reopened dialog enables model selection after earlier save commits");
  assert.equal(ui.select("#credential-input").value, "sk-reopened", "R2-5: reopened draft input stays intact");
  assert.equal(ui.select("#credential-edit").hidden, false, "R2-5: reopened edit form stays visible while user has typed draft");
  assert.equal(ui.select("#probe-status").dataset.tone, "error", "R2-7: failed probe poll reports status error cleanly");
  probeHandler = async () => ({state:"not_run"});

  // R2-1: Stale reloadBaseline GET resolving after newer model commit cannot revert model radio.
  credHandler = async () => {
    serverRev = "rev-cred-2";
    return {has_key:true, revision:serverRev, ready:true};
  };
  const staleGet = deferred();
  let getCount = 0;
  getSettingsHandler = () => {
    getCount += 1;
    if (getCount === 1) return staleGet.promise;
    return {
      config: structuredClone(serverConfig), revision: serverRev, has_key: hasKey, home: "home",
      runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
      providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
    };
  };
  humanCallHandler = async body => {
    serverConfig.llm.model = body.arguments.model;
    serverRev = "rev-model-2";
    return {data:{revision:serverRev, name:serverConfig.name, name_default:false, provider:"deepseek", model:serverConfig.llm.model}};
  };
  ui.select("#credential-replace").fire("click");
  ui.select("#credential-input").value = "sk-second";
  ui.select("#credential-input").fire("input");
  ui.select("#credential-save").fire("click");
  await tick();

  radios()[0].checked = false; radios()[1].checked = true;
  radios()[1].fire("change");
  for (let i = 0; i < 5; i++) await tick();
  assert.equal(radios()[1].checked, true);

  staleGet.resolve({
    config: {...structuredClone(serverConfig), llm:{provider:"deepseek", model:"deepseek/deepseek-flash", credential_ref:"deepseek"}},
    revision: "rev-cred-2", has_key: true, home: "home",
    runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
    providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
  });
  for (let i = 0; i < 5; i++) await tick();
  assert.equal(radios()[1].checked, true, "R2-1: stale baseline GET must not revert newer model switch");
  getSettingsHandler = null;

  // R2-2: Legacy submit preserves newer in-flight edit on response and keeps discard confirm active.
  const legacyGate = deferred();
  legacyPostHandler = async () => {
    await legacyGate.promise;
    serverRev = "rev-legacy-1";
    return {ready:true, revision:serverRev, restart_required:false};
  };
  ui.select("#legacy-endpoint").value = "https://100.64.0.10:17433";
  ui.select("#legacy-network-form").fire("input");
  ui.select("#legacy-network-form").fire("submit");
  await tick();
  ui.select("#legacy-endpoint").value = "https://100.64.0.20:17433";
  ui.select("#legacy-network-form").fire("input");
  legacyGate.resolve();
  for (let i = 0; i < 6; i++) await tick();
  assert.equal(ui.select("#legacy-endpoint").value, "https://100.64.0.20:17433");
  let confirmCalls = 0;
  globalThis.confirm = () => { confirmCalls += 1; return false; };
  ui.select("#settings-close").fire("click");
  assert.equal(confirmCalls, 1);
  assert.equal(ui.select("#settings").open, true);
  globalThis.confirm = () => true;
  ui.select("#legacy-endpoint").value = "https://100.64.0.10:17433";
  ui.select("#legacy-network-form").fire("input");

  // R2-3: Serialized name commits send B then C (never unconfirmed D), and 409 conflict preserves newer C edit.
  const sentNames = [];
  const firstRename = deferred();
  const secondRename = deferred();
  let renameCall = 0;
  humanCallHandler = async body => {
    sentNames.push(body.arguments.name);
    renameCall += 1;
    if (renameCall === 1) return firstRename.promise;
    if (renameCall === 2) return secondRename.promise;
    serverConfig.name = body.arguments.name;
    serverRev = "rev-name-" + renameCall;
    return {data:{revision:serverRev, name:serverConfig.name, name_default:false, provider:"deepseek", model:serverConfig.llm.model}};
  };

  const nameInput = ui.select("#settings-name");
  nameInput.value = "Name B";
  nameInput.fire("input");
  pressKey(nameInput, "Enter");
  await tick();
  nameInput.value = "Name C";
  nameInput.fire("input");
  pressKey(nameInput, "Enter");
  await tick();
  nameInput.value = "Name D";
  nameInput.fire("input");

  firstRename.resolve({data:{revision:"rev-b", name:"Name B", name_default:false, provider:"deepseek", model:serverConfig.llm.model}});
  await tick(); await tick();
  secondRename.resolve({data:{revision:"rev-c", name:"Name C", name_default:false, provider:"deepseek", model:serverConfig.llm.model}});
  for (let i = 0; i < 5; i++) await tick();
  assert.deepEqual(sentNames, ["Name B", "Name C"]);
  assert.equal(nameInput.value, "Name D");

  // R2-3 conflict: 409 on Name E preserves newer confirmed Name F.
  const conflictRename = deferred();
  const followupRename = deferred();
  renameCall = 0;
  sentNames.length = 0;
  humanCallHandler = async body => {
    sentNames.push(body.arguments.name);
    renameCall += 1;
    if (renameCall === 1) return conflictRename.promise;
    return followupRename.promise;
  };
  nameInput.value = "Name E";
  nameInput.fire("input");
  pressKey(nameInput, "Enter");
  await tick();
  nameInput.value = "Name F";
  nameInput.fire("input");
  pressKey(nameInput, "Enter");
  await tick();

  serverConfig.name = "External Name";
  serverRev = "rev-ext";
  conflictRename.resolve({error:{code:"conflict", message:"conflict"}});
  for (let i = 0; i < 5; i++) await tick();
  assert.equal(nameInput.value, "Name F");
  followupRename.resolve({data:{revision:"rev-f", name:"Name F", name_default:false, provider:"deepseek", model:serverConfig.llm.model}});
  for (let i = 0; i < 5; i++) await tick();
  assert.deepEqual(sentNames, ["Name E", "Name F"]);
});

test("R3-1/R3-2/R3-3/R3-4/R3-7: round 3 race, reopen epoch retry, revert-to-baseline confirm/focus, and queued cancel", async t => {
  const pressKey = (target, key) => {
    const ev = new Event("keydown", {cancelable:true});
    ev.key = key;
    target.dispatchEvent(ev);
  };
  let serverConfig = {
    node_id:"local", name:"Name A", endpoint:"https://100.64.0.1:17433", peer_listen:"",
    agent_runtime:"openclaw", llm:{provider:"deepseek", model:"deepseek/deepseek-flash", credential_ref:"deepseek"},
    projects:[],
  };
  let serverRev = "rev-1";
  let hasKey = false;
  let getSettingsHandler = null;
  let credHandler = null;
  let legacyPostHandler = null;
  let humanCallHandler = null;

  const ui = await page(t, async (path, body) => {
    if (path === "/api/peers") return new Promise(() => {});
    if (path === "/api/settings" && !body) {
      if (getSettingsHandler) return getSettingsHandler();
      return {
        config: structuredClone(serverConfig), revision: serverRev, has_key: hasKey, home: "home",
        runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
        providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
      };
    }
    if (path === "/api/settings/credential") return credHandler(body);
    if (path === "/api/settings" && body) return legacyPostHandler(body);
    if (path === "/api/automation/human-call") return humanCallHandler(body);
    if (path === "/api/probe") return {state:"not_run"};
    if (path === "/api/network") return {state:"not_installed", detail:"Optional"};
  });

  // R3-2: Credential save finishes while reopened GET is in flight before dialog opens -> retries GET and enables models.
  ui.select("#settings-open").fire("click");
  await tick();
  const radios = () => descendants(ui.select("#model-options")).filter(el => el.tagName === "INPUT");
  const firstCred = deferred();
  credHandler = async () => {
    await firstCred.promise;
    hasKey = true;
    serverRev = "rev-cred-1";
    return {has_key:true, revision:serverRev, ready:true};
  };
  ui.select("#credential-input").value = "sk-one";
  ui.select("#credential-input").fire("input");
  ui.select("#credential-save").fire("click");
  await tick();
  ui.select("#settings").close();

  const reopenGet = deferred();
  let reopenGets = 0;
  getSettingsHandler = async () => {
    reopenGets += 1;
    if (reopenGets === 1) return reopenGet.promise;
    return {
      config: structuredClone(serverConfig), revision: serverRev, has_key: hasKey, home: "home",
      runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
      providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
    };
  };
  ui.select("#settings-open").fire("click");
  await tick();
  firstCred.resolve();
  await tick();
  reopenGet.resolve({
    config: structuredClone(serverConfig), revision: "rev-1", has_key: false, home: "home",
    runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
    providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
  });
  for (let i = 0; i < 6; i++) await tick();
  assert.equal(radios()[0].disabled, false, "R3-2: reopen detects stateEpoch change and fetches has_key=true");
  getSettingsHandler = null;

  // R3-1 + R3-3: Slow background reload GET resolving during legacy save must not revert saved endpoint on next submit,
  // and reverting input back to pre-save baseline while save is in flight still triggers discard confirm.
  const bgGet = deferred();
  let bgGetStep = 0;
  credHandler = async () => {
    serverRev = "rev-cred-2";
    return {has_key:true, revision:serverRev, ready:true};
  };
  getSettingsHandler = async () => {
    bgGetStep += 1;
    if (bgGetStep === 1) return bgGet.promise;
    return {
      config: structuredClone(serverConfig), revision: serverRev, has_key: hasKey, home: "home",
      runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
      providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
    };
  };
  ui.select("#credential-replace").fire("click");
  ui.select("#credential-input").value = "sk-two";
  ui.select("#credential-input").fire("input");
  ui.select("#credential-save").fire("click");
  await tick();

  const legacyFirstGate = deferred();
  const legacyPosts = [];
  legacyPostHandler = async body => {
    legacyPosts.push(structuredClone(body));
    if (legacyPosts.length === 1) await legacyFirstGate.promise;
    serverConfig.endpoint = body.endpoint;
    serverConfig.projects = body.root ? [{id:"workspace", root:body.root}] : [];
    serverRev = "rev-leg-" + legacyPosts.length;
    return {ready:true, revision:serverRev, restart_required:false};
  };
  ui.select("#legacy-endpoint").value = "https://100.64.0.88:17433";
  ui.select("#legacy-network-form").fire("input");
  ui.select("#legacy-network-form").fire("submit");
  await tick();

  // R3-3: edit back to pre-save A while A->88 is in flight -> close still prompts confirm.
  ui.select("#legacy-endpoint").value = "https://100.64.0.1:17433";
  ui.select("#legacy-network-form").fire("input");
  let confirmCalls = 0;
  globalThis.confirm = () => { confirmCalls += 1; return false; };
  ui.select("#settings-close").fire("click");
  assert.equal(confirmCalls, 1, "R3-3: reverting to baseline mid-save must still ask confirm");
  assert.equal(ui.select("#settings").open, true);
  globalThis.confirm = () => true;

  // Restore desired .88, let stale bgGet finish first, then let legacy POST finish.
  ui.select("#legacy-endpoint").value = "https://100.64.0.88:17433";
  ui.select("#legacy-network-form").fire("input");
  bgGet.resolve({
    config: {...structuredClone(serverConfig), endpoint:"https://100.64.0.1:17433"},
    revision: "rev-cred-2", has_key: true, home: "home",
    runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
    providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
  });
  legacyFirstGate.resolve();
  for (let i = 0; i < 6; i++) await tick();
  getSettingsHandler = null;

  ui.select("#legacy-root").value = "D:\\OnlyDir";
  ui.select("#legacy-network-form").fire("input");
  ui.select("#legacy-network-form").fire("submit");
  for (let i = 0; i < 6; i++) await tick();
  assert.equal(legacyPosts[1].endpoint, "https://100.64.0.88:17433", "R3-1: second save keeps previously saved endpoint");

  // R3-4: Editing name back to baseline Name A while B and C commits are in flight keeps Name A in input; Escape converges.
  const gateB = deferred(), gateC = deferred(), sentNames = [];
  let nameCall = 0;
  humanCallHandler = async body => {
    sentNames.push(body.arguments.name);
    nameCall += 1;
    if (nameCall === 1) await gateB.promise;
    if (nameCall === 2) await gateC.promise;
    serverConfig.name = body.arguments.name;
    serverRev = "rev-n-" + nameCall;
    return {data:{revision:serverRev, name:serverConfig.name, name_default:false, provider:"deepseek", model:serverConfig.llm.model}};
  };
  const nameInput = ui.select("#settings-name");
  nameInput.value = "Name B"; nameInput.fire("input"); pressKey(nameInput, "Enter"); await tick();
  nameInput.value = "Name C"; nameInput.fire("input"); pressKey(nameInput, "Enter"); await tick();
  nameInput.value = "Name A"; nameInput.fire("input");
  gateB.resolve(); await tick(); await tick();
  gateC.resolve(); for (let i = 0; i < 5; i++) await tick();
  assert.deepEqual(sentNames, ["Name B", "Name C"]);
  assert.equal(nameInput.value, "Name A", "R3-4: reverting back to original Name A keeps live edit");

  // R3-7: Canceling credential save while queued behind rename prevents credential POST; inflight POST disables cancel.
  const renameQueueGate = deferred();
  const credRequestsBefore = ui.requests.filter(r => r.path === "/api/settings/credential").length;
  humanCallHandler = async body => {
    await renameQueueGate.promise;
    serverConfig.name = body.arguments.name;
    serverRev = "rev-n-queue";
    return {data:{revision:serverRev, name:serverConfig.name, name_default:false, provider:"deepseek", model:serverConfig.llm.model}};
  };
  nameInput.value = "Name Q"; nameInput.fire("input"); pressKey(nameInput, "Enter"); await tick();

  ui.select("#credential-replace").fire("click");
  ui.select("#credential-input").value = "sk-cancelled";
  ui.select("#credential-input").fire("input");
  ui.select("#credential-save").fire("click");
  assert.equal(ui.select("#credential-cancel").disabled, false);
  ui.select("#credential-cancel").fire("click");
  renameQueueGate.resolve();
  for (let i = 0; i < 6; i++) await tick();
  assert.equal(ui.requests.filter(r => r.path === "/api/settings/credential").length, credRequestsBefore, "R3-7: queued credential save cancelled before send");
  assert.equal(ui.select("#credential-edit").hidden, true);

  const inflightCredGate = deferred();
  credHandler = async () => { await inflightCredGate.promise; return {has_key:true, revision:serverRev, ready:true}; };
  ui.select("#credential-replace").fire("click");
  ui.select("#credential-input").value = "sk-inflight";
  ui.select("#credential-input").fire("input");
  ui.select("#credential-save").fire("click");
  await tick();
  assert.equal(ui.select("#credential-cancel").disabled, true, "R3-7: cancel is disabled while credential POST is in flight");
  inflightCredGate.resolve();
  for (let i = 0; i < 5; i++) await tick();
});

test("R4-1 & R4-2: close+reopen refreshes when write lands after reopen GET, and 409 reload protects live edit back to baseline", async t => {
  const pressKey = (target, key) => {
    const ev = new Event("keydown", {cancelable:true});
    ev.key = key;
    target.dispatchEvent(ev);
  };
  let serverConfig = {
    node_id:"local", name:"Name A", endpoint:"https://100.64.0.1:17433", peer_listen:"",
    agent_runtime:"openclaw", llm:{provider:"deepseek", model:"deepseek/deepseek-flash", credential_ref:"deepseek"},
    projects:[],
  };
  let serverRev = "rev-1";
  let humanCallHandler = null;
  let legacyPostHandler = null;

  let getSettingsHandler = null;
  const ui = await page(t, async (path, body) => {
    if (path === "/api/peers") return new Promise(() => {});
    if (path === "/api/settings" && !body) {
      if (getSettingsHandler) return getSettingsHandler();
      return {
        config: structuredClone(serverConfig), revision: serverRev, has_key: true, home: "home",
        runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
        providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
      };
    }
    if (path === "/api/settings" && body) return legacyPostHandler(body);
    if (path === "/api/automation/human-call") return humanCallHandler(body);
    if (path === "/api/probe") return {state:"not_run"};
    if (path === "/api/network") return {state:"not_installed", detail:"Optional"};
  });

  // R4-1 across rename, model switch, and legacy endpoint save when reopen GET resolves before old write commits.
  const renameGate = deferred();
  humanCallHandler = async body => {
    await renameGate.promise;
    if (body.arguments.name) serverConfig.name = body.arguments.name;
    if (body.arguments.model) serverConfig.llm.model = body.arguments.model;
    serverRev = "rev-new";
    return {data:{revision:serverRev, name:serverConfig.name, name_default:false, provider:"deepseek", model:serverConfig.llm.model}};
  };
  ui.select("#settings-open").fire("click");
  await tick();
  ui.select("#settings-name").value = "Name New";
  ui.select("#settings-name").fire("input");
  pressKey(ui.select("#settings-name"), "Enter");
  await tick();
  ui.select("#settings").close();
  ui.select("#settings-open").fire("click");
  await tick();
  assert.equal(ui.select("#settings-name").value, "Name A");
  renameGate.resolve();
  for (let i = 0; i < 6; i++) await tick();
  assert.equal(ui.select("#settings-name").value, "Name New", "R4-1: rename refreshes reopened dialog");

  const modelGate = deferred();
  humanCallHandler = async body => {
    await modelGate.promise;
    serverConfig.llm.model = body.arguments.model;
    serverRev = "rev-model";
    return {data:{revision:serverRev, name:serverConfig.name, name_default:false, provider:"deepseek", model:serverConfig.llm.model}};
  };
  const radios = () => descendants(ui.select("#model-options")).filter(el => el.tagName === "INPUT");
  radios()[0].checked = false; radios()[1].checked = true;
  radios()[1].fire("change");
  await tick();
  ui.select("#settings").close();
  ui.select("#settings-open").fire("click");
  await tick();
  assert.equal(radios()[0].checked, true);
  modelGate.resolve();
  for (let i = 0; i < 6; i++) await tick();
  assert.equal(radios()[1].checked, true, "R4-1: model switch refreshes reopened dialog");

  const legacyGate = deferred();
  legacyPostHandler = async body => {
    await legacyGate.promise;
    serverConfig.endpoint = body.endpoint;
    serverRev = "rev-legacy";
    return {ready:true, revision:serverRev, restart_required:false};
  };
  globalThis.confirm = () => true;
  ui.select("#legacy-endpoint").value = "https://100.64.0.77:17433";
  ui.select("#legacy-network-form").fire("input");
  ui.select("#legacy-network-form").fire("submit");
  await tick();
  ui.select("#settings").close();
  ui.select("#settings-open").fire("click");
  await tick();
  assert.equal(ui.select("#legacy-endpoint").value, "https://100.64.0.1:17433");
  legacyGate.resolve();
  for (let i = 0; i < 6; i++) await tick();
  assert.equal(ui.select("#legacy-endpoint").value, "https://100.64.0.77:17433", "R4-1: legacy endpoint refreshes reopened dialog");

  // R4-2: 409 conflict reload protects editing name back to pre-rename baseline while GET is in flight.
  serverConfig.name = "Name Baseline";
  ui.select("#settings").close();
  ui.select("#settings-open").fire("click");
  await tick();
  const reloadGate = deferred();
  const nameInput = ui.select("#settings-name");
  nameInput.value = "Name Pending";
  nameInput.fire("input");
  humanCallHandler = async () => {
    serverConfig.name = "Window B Name";
    serverRev = "rev-ext";
    getSettingsHandler = async () => {
      await reloadGate.promise;
      return {
        config: structuredClone(serverConfig), revision: serverRev, has_key: true, home: "home",
        runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
        providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
      };
    };
    return {error:{code:"conflict", message:"conflict"}};
  };
  pressKey(nameInput, "Enter");
  await tick(); await tick();
  nameInput.value = "Name Baseline";
  nameInput.fire("input");
  reloadGate.resolve();
  for (let i = 0; i < 6; i++) await tick();
  assert.equal(nameInput.value, "Name Baseline", "R4-2: editing back to pre-rename baseline during 409 reload is preserved");
});
