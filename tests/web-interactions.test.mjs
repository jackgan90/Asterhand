import test from "node:test";
import assert from "node:assert/strict";

import {setLocale} from "../web/sharedweb/i18n.mjs";
import {tick, descendants} from "./web-fixture.mjs";
import {page} from "./web-page-fixture.mjs";

setLocale("zh-CN");

test("the home page and refresh stream do not poll retired task endpoints", async t => {
  const ui = await page(t);
  ui.streams[0].dispatchEvent(new Event("refresh")); await tick();
  assert.equal(ui.requests.some(({path}) => path === "/api/jobs" || path === "/api/outbox"), false);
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

test("pagehide stops subscriptions and persisted pageshow restores one stream", async t => {
  const ui = await page(t);
  ui.window.dispatchEvent(new Event("pagehide"));
  assert.equal(ui.streams[0].closed,true);
  assert.equal(ui.clock.timers.size,0);
  const shown = new Event("pageshow"); shown.persisted = true;
  ui.window.dispatchEvent(shown); ui.window.dispatchEvent(shown); await tick();
  assert.equal(ui.streams.filter(stream => !stream.closed).length,1);
  assert.equal([...ui.clock.timers.values()].filter(timer => timer.interval).length,1);
});

test("pagehide clears dialog timers (probe, saved flash, workers poll) while dialog close/reopen keeps hide-and-reuse intact", async t => {
  let settingsOpens = 0;
  let workersOpens = 0;
  const ui = await page(t, (path, body) => {
    if (path === "/api/settings" && !body) {
      settingsOpens++;
      return {
        config: {node_id: "local", name: "Old", endpoint: "", peer_listen: "", agent_runtime: "openclaw", llm: {provider: "deepseek", model: "deepseek/deepseek-flash", credential_ref: "deepseek"}, projects: []},
        revision: "rev-1", has_key: true, home: "home",
        runtimes: [{id: "openclaw", name: "OpenClaw", providers: ["deepseek"]}],
        providers: [{id: "deepseek", name: "DeepSeek", models: ["deepseek/deepseek-flash"]}],
      };
    }
    if (path === "/api/probe") return {state: "running"};
    if (path === "/api/automation/human-call") {
      return {data: {revision: "rev-2", name: body.arguments.name, name_default: false, provider: "deepseek", model: "deepseek/deepseek-flash"}};
    }
    if (path.startsWith("/api/workers/list")) {
      workersOpens++;
      return {items: [{worker_id: "w1", alias: "alpha", state: "running", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\p1"}], interactions: []};
    }
    if (path.startsWith("/api/workers/get")) {
      return {worker: {worker_id: "w1", alias: "alpha", state: "running", harness_id: "codex", access_mode: "read_only", workspace_root: "F:\\p1"}, summary: {turn_count: 0}, turns: []};
    }
    if (path === "/api/harnesses/status") return {development: false, harnesses: []};
  });

  // Open settings (starts 1500ms probe timer + 1500ms saved flash timer) and workers (starts 2000ms poll timer).
  ui.select("#settings-open").fire("click");
  await tick(); await tick();
  ui.select("#settings-name").value = "Renamed";
  ui.select("#settings-name").fire("input");
  ui.select("#settings-name").fire("blur");
  await tick(); await tick();
  ui.select("#workers-open").fire("click");
  await tick(); await tick();
  assert.ok(ui.clock.timers.size >= 4, "expected peer interval + probe + saved flash + workers poll timers active");

  // Closing settings dialog alone clears its timers while keeping hide-and-reuse intact.
  ui.select("#settings").close();
  assert.equal(ui.select("#settings-name-saved").hidden, true);
  ui.select("#settings-open").fire("click");
  await tick(); await tick();
  assert.equal(ui.select("#settings").open, true);
  assert.ok(settingsOpens >= 2, "settings dialog reopens cleanly after close");

  // pagehide tears down EVERY timer and EventSource cleanly.
  ui.window.dispatchEvent(new Event("pagehide"));
  assert.equal(ui.streams[0].closed, true);
  assert.equal(ui.clock.timers.size, 0, "pagehide must leave zero active timers");
  assert.equal(ui.select("#coding-workers").open, false);

  // Persisted pageshow restores one stream and both dialogs reopen seamlessly.
  const shown = new Event("pageshow");
  shown.persisted = true;
  ui.window.dispatchEvent(shown);
  await tick(); await tick();
  assert.equal(ui.streams.filter(s => !s.closed).length, 1);
  ui.select("#workers-open").fire("click");
  await tick(); await tick();
  assert.equal(ui.select("#coding-workers").open, true);
  assert.equal(workersOpens, 2);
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
