import test from "node:test";
import assert from "node:assert/strict";

import {setLocale} from "../web/i18n.mjs";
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
