import test from "node:test";
import assert from "node:assert/strict";
import {setLocale} from "../web/i18n.mjs";
import {domFixture, clockFixture, tick, descendants, deferred} from "./web-fixture.mjs";

setLocale("zh-CN");

let sequence = 0;
async function page(t, handler = () => undefined, setup = () => {}) {
  let app;
  const dom = domFixture(), clock = clockFixture(), requests = [], streams = [];
  setup(dom);
  const info = {node_id:"local", name:"Test node", ready:true, version:"test", projects:[{id:"project",name:"Workspace",root:"test-workspace"}]};
  const storage = new Map();
  const restore = [];
  const globals = {
    document:dom.document, window:new EventTarget(), location:{hash:"",pathname:"/"}, history:{replaceState() {}},
    sessionStorage:{getItem:k => storage.get(k), setItem:(k,v) => storage.set(k,v), removeItem:k => storage.delete(k)},
    FormData:class { constructor(form) { this.form = form; } get(key) { const f = this.form.elements[key]; return f?.checked ? "on" : f?.value || ""; } },
    confirm:() => false, prompt:() => null,
    navigator:{languages:["zh-CN"], clipboard:{writeText:async () => {}}},
    ...Object.fromEntries(["setTimeout","clearTimeout","setInterval","clearInterval"].map(key => [key, clock[key].bind(clock)])),
    EventSource:class extends EventTarget { constructor() { super(); streams.push(this); } close() { this.closed = true; } },
    fetch:async (path, options = {}) => {
      const body = options.body && JSON.parse(options.body);
      requests.push({path, options, body});
      const result = await handler(path, body, options);
      const data = result ?? ({"/api/session":{csrf:"test-csrf"}, "/api/info":info, "/api/peers":[], "/api/jobs":[], "/api/outbox":[]}[path] || {});
      return {ok:true, json:async () => data};
    },
  };
  for (const [key, value] of Object.entries(globals)) {
    restore.push([key, Object.getOwnPropertyDescriptor(globalThis,key)]);
    Object.defineProperty(globalThis,key,{value, configurable:true,writable:true});
  }
  t.after(() => {
    globals.window.dispatchEvent(new Event("pagehide"));
    app?.dispose();
    for (const [key, descriptor] of restore) descriptor ? Object.defineProperty(globalThis,key,descriptor) : delete globalThis[key];
  });
  ({app} = await import(`../web/app.js?test=${++sequence}`));
  await tick();
  return {...dom, clock, requests, streams, storage, info, app, window:globals.window};
}

test("lost submission response retries the same request ID and target; confirmation clears pending", async t => {
  const submissions = [];
  const ui = await page(t, (path, body) => {
    if (path === "/api/jobs" && body) { submissions.push(body); if (submissions.length === 1) throw Error("lost response"); return {}; }
  });
  ui.select("#goal").value = "create file";
  ui.select("#task-form").fire("submit"); await tick();
  assert.ok(ui.storage.has("asterhand-pending"));
  assert.equal(ui.select("#goal").value, "create file");
  ui.select("#task-form").fire("submit"); await tick();
  assert.deepEqual(submissions[1], submissions[0]);
  assert.equal(submissions[0].target,"local");
  assert.equal(ui.storage.has("asterhand-pending"),false);
  assert.equal(ui.select("#goal").value,"");
});

test("a failed login keeps its input and a successful login clears it", async t => {
  const ui = await page(t, (path,body) => {
    if (path === "/api/login") {
      if (body.token === "bad") throw Error("invalid login");
      return {csrf:"new-session"};
    }
  });
  const form = ui.select("#login-form");
  form.elements.token.value = "bad"; form.fire("submit"); await tick();
  assert.equal(form.elements.token.value,"bad");
  assert.equal(ui.select("#login").hidden,false);
  form.elements.token.value = "good"; form.fire("submit"); await tick();
  assert.equal(form.elements.token.value,"");
  assert.equal(ui.select("#login").hidden,true);
});

test("answer editing pauses refresh and a lost response reuses the answer ID", async t => {
  const answers = [];
  const job = {id:"job", owner:"local", state:"waiting_input", request:{goal:"question"}, interaction:{id:"interaction",attempt:1,state:"pending",question:"answer?"}};
  const ui = await page(t, (path, body) => {
    if (path === "/api/jobs" && !body) return [job];
    if (path.endsWith("/answer")) { answers.push(body); throw Error("lost answer"); }
  });
  const input = descendants(ui.select("#tasks")).find(el => el.tagName === "INPUT");
  const form = descendants(ui.select("#tasks")).find(el => el.tagName === "FORM");
  input.value = "my answer"; input.focus();
  const reads = ui.requests.filter(r => r.path === "/api/jobs").length;
  ui.streams[0].dispatchEvent(new Event("refresh")); await tick();
  assert.equal(ui.requests.filter(r => r.path === "/api/jobs").length,reads);
  assert.equal(input.value,"my answer");
  form.fire("submit"); await tick(); form.fire("submit"); await tick();
  assert.equal(answers.length,2);
  assert.equal(answers[0].answer_id,answers[1].answer_id);
});

test("cancelled stop and reconciliation prompts cause no write", async t => {
  const job = {id:"job", owner:"local", state:"reconciliation_required", request:{goal:"check"}};
  const ui = await page(t, path => path === "/api/jobs" ? [job] : undefined);
  ui.select("#stop-node").fire("click");
  descendants(ui.select("#tasks")).find(el => el.textContent === "我已检查，关闭").fire("click");
  await tick();
  assert.equal(ui.requests.filter(r => r.options.method === "POST").length,0);
});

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

test("credential card toggles states, saves via /api/settings/credential, confirms before clearing", async t => {
  let confirmResult = false;
  let hasKey = true;
  const ui = await page(t, (path, body) => {
    if (path === "/api/settings" && !body) {
      return {
        config: {node_id:"local", name:"Node", endpoint:"", peer_listen:"", agent_runtime:"openclaw", llm:{provider:"deepseek", model:"deepseek/deepseek-flash", credential_ref:"deepseek"}, projects:[]},
        revision: "rev-1", has_key: hasKey, home: "home",
        runtimes: [{id:"openclaw", name:"OpenClaw", providers:["deepseek"]}],
        providers: [{id:"deepseek", name:"DeepSeek", models:["deepseek/deepseek-flash"]}],
      };
    }
    if (path === "/api/settings/credential") {
      hasKey = !body.delete;
      return {has_key:hasKey, revision:"rev-2", ready:false};
    }
    if (path === "/api/probe") return {state:"not_run"};
    if (path === "/api/network") return {state:"not_installed", detail:"Optional"};
  }, () => {});
  globalThis.confirm = () => confirmResult;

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
  assert.deepEqual(saveReq.body, {key:"sk-replaced"});
  assert.equal(ui.select("#credential-view").hidden, false);
  assert.equal(ui.requests.filter(r => r.path === "/api/probe" && r.options.method === "POST").length, 0);

  // Clear cancelled does not POST; confirmed deletes credential and enters uncancelled edit mode.
  ui.select("#credential-clear").fire("click");
  await tick();
  assert.equal(ui.requests.filter(r => r.path === "/api/settings/credential").length, 1);

  confirmResult = true;
  ui.select("#credential-clear").fire("click");
  await tick(); await tick();
  assert.deepEqual(ui.requests.filter(r => r.path === "/api/settings/credential").at(-1).body, {delete:true});
  assert.equal(ui.select("#credential-view").hidden, true);
  assert.equal(ui.select("#credential-edit").hidden, false);
  assert.equal(ui.select("#credential-cancel").hidden, true);
});

test("an unconfigured node opens the main page without a settings or model request", async t => {
  const ui = await page(t, path => path === "/api/info" ? {
    node_id:"local", name:"New node", ready:false, version:"test", projects:[],
    capabilities:{chat:{available:false},model_tasks:{available:false,code:"credential_missing",detail:"请配置 API key"}},
  } : undefined);
  assert.equal(ui.select("#workspace").hidden,false);
  assert.equal(ui.requests.some(r => ["/api/settings","/api/probe","/api/network"].includes(r.path)),false);
  assert.match(ui.select("#submit-status").textContent,/API key/);
  // A healthy device shows only its status dot; an unready one explains why.
  assert.match(ui.select("#nodes").children[0].children[1].textContent,/API key/);
});

test("definite task rejection is distinct from unknown delivery and has no cancel action", async t => {
  const out = {id:"route",peer_id:"remote",state:"rejected",error:"请配置 API key",request:{goal:"file"},updated:new Date().toISOString()};
  const ui = await page(t, path => path === "/api/outbox" ? [out] : undefined);
  const elements = descendants(ui.select("#tasks"));
  assert.ok(elements.some(el => el.textContent?.includes("对方未接收")));
  assert.ok(elements.some(el => el.textContent?.includes("已停止发送")));
  assert.equal(elements.some(el => el.textContent === "取消任务"),false);
  assert.equal(elements.some(el => el.textContent?.includes("正在送达")),false);
});

test("pagehide invalidates in-flight task reads; persisted pageshow restores one subscription", async t => {
  const pending = deferred();
  let delay = false;
  const ui = await page(t, (path, body) => path === "/api/jobs" && !body && delay ? pending.promise : undefined);
  delay = true;
  ui.streams[0].dispatchEvent(new Event("refresh")); await tick();
  const children = ui.select("#tasks").children;
  ui.window.dispatchEvent(new Event("pagehide"));
  pending.resolve([{id:"late",owner:"local",state:"running",request:{goal:"stale task"}}]); await tick();
  assert.equal(ui.select("#tasks").children, children);
  assert.equal(ui.streams[0].closed,true);
  assert.equal(ui.clock.timers.size,0);
  delay = false;
  const shown = new Event("pageshow"); shown.persisted = true;
  ui.window.dispatchEvent(shown); ui.window.dispatchEvent(shown); await tick();
  assert.equal(ui.streams.filter(stream => !stream.closed).length,1);
  assert.equal([...ui.clock.timers.values()].filter(timer => timer.interval).length,1);
});

test("an answer focused while a task read is in flight is retained", async t => {
  const pending = deferred(); let delayed = false;
  const job = {id:"job", owner:"local",state:"waiting_input",request:{goal:"question"},interaction:{id:"i",attempt:1,state:"pending",question:"?"}};
  const ui = await page(t, (path,body) => path === "/api/jobs" && !body ? delayed ? pending.promise : [job] : undefined);
  const input = descendants(ui.select("#tasks")).find(el => el.tagName === "INPUT");
  delayed = true; ui.streams[0].dispatchEvent(new Event("refresh")); await tick();
  input.value = "keep draft"; input.focus(); pending.resolve([]); await tick();
  assert.ok(descendants(ui.select("#tasks")).includes(input));
  assert.equal(input.value,"keep draft");
  input.blur(); delayed = false; ui.streams[0].dispatchEvent(new Event("refresh")); await tick();
  assert.notEqual(descendants(ui.select("#tasks")).find(el => el.tagName === "INPUT"),input);
});

test("stopping subscriptions retains an unknown write and never resends it", async t => {
  const pending = deferred();
  const ui = await page(t, (path,body) => path === "/api/jobs" && body ? pending.promise : undefined);
  ui.select("#goal").value = "write"; ui.select("#task-form").fire("submit"); await tick();
  ui.window.dispatchEvent(new Event("pagehide"));
  assert.ok(ui.storage.has("asterhand-pending"));
  pending.reject(Error("lost write response")); await tick();
  await ui.app.start();
  assert.equal(ui.requests.filter(request => request.body?.goal === "write").length,1);
  assert.ok(ui.storage.has("asterhand-pending"));
  assert.equal(ui.select("#goal").value,"write");
});

test("runtime text created before the locale is restored shows the restored language on first render", async t => {
  // The page module starts in the fallback language; the browser asks for zh-CN.
  setLocale("en-US");
  t.after(() => setLocale("zh-CN"));
  const ui = await page(t, undefined, dom => {
    dom.select("#local-commands");
    dom.select("#command-form").elements.namedItem = name => dom.select("#command-form").elements[name];
  });
  const labels = descendants(ui.select("#command-graph-editor")).map(el => el.textContent);
  assert.ok(labels.includes("添加步骤"), "graph editor controls must follow the restored locale");
  assert.equal(labels.includes("Add step"), false);
});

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

test("reopening settings isolates old credential save response and slow probe never blocks model switch or overwrites legacy inputs", async t => {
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
    if (path === "/api/network") return {state:"not_installed", detail:"Optional"};
  });

  // R1-8: Open settings while /api/probe is still pending; legacy input edited early is preserved when probe resolves.
  ui.select("#settings-open").fire("click");
  await tick();
  ui.select("#legacy-endpoint").value = "https://100.64.0.9:17433";
  ui.select("#legacy-network-form").fire("input");
  probeGate.resolve({state:"not_run"});
  await tick(); await tick();
  assert.equal(ui.select("#legacy-endpoint").value, "https://100.64.0.9:17433");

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
