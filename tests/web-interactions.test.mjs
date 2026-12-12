import test from "node:test";
import assert from "node:assert/strict";

import {setLocale} from "../web/i18n.mjs";
import {tick, descendants, deferred} from "./web-fixture.mjs";
import {page} from "./web-page-fixture.mjs";

setLocale("zh-CN");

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
