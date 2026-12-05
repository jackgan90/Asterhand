import test from "node:test";
import assert from "node:assert/strict";
import {domFixture, tick, descendants, deferred} from "./web-fixture.mjs";
import {nodeSettings} from "../web/node-settings.mjs";
import {setLocale} from "../web/i18n.mjs";

setLocale("zh-CN");

test("R5-1: reopened model switch queued behind stale close-reopen rename waits for baseline reload and submits latest revision without 409", async t => {
  const dom = domFixture();
  const prevDoc = globalThis.document;
  globalThis.document = dom.document;
  t.after(() => { globalThis.document = prevDoc; });

  let serverConfig = {
    node_id: "local",
    name: "Name A",
    endpoint: "https://100.64.0.1:17433",
    peer_listen: "",
    agent_runtime: "openclaw",
    llm: {provider: "deepseek", model: "deepseek/deepseek-flash", credential_ref: "deepseek"},
    projects: [],
  };
  let serverRev = "rev-1";
  const renameGate = deferred();
  const calls = [];
  const noop = {open: async () => {}, stop: () => {}, relocalize: () => {}};

  const settings = nodeSettings({
    api: async path => {
      if (path === "/api/settings") {
        return {
          config: structuredClone(serverConfig),
          revision: serverRev,
          has_key: true,
          home: "home",
          runtimes: [{id: "openclaw", name: "OpenClaw", providers: ["deepseek"]}],
          providers: [{id: "deepseek", name: "DeepSeek", models: ["deepseek/deepseek-flash", "deepseek/deepseek-v4-flash"]}],
        };
      }
      if (path === "/api/probe") return {state: "not_run"};
      if (path === "/api/network") return {state: "not_installed", detail: "Optional"};
      return {};
    },
    post: async (path, body) => {
      if (path !== "/api/automation/human-call") return {};
      calls.push(structuredClone(body));
      if (body.arguments.name) {
        await renameGate.promise;
        if (body.arguments.expected_revision !== serverRev) {
          return {error: {code: "conflict", message: "conflict"}};
        }
        serverConfig.name = body.arguments.name;
        serverRev = "rev-2";
        return {data: {revision: serverRev, name: serverConfig.name, name_default: false, provider: "deepseek", model: serverConfig.llm.model}};
      }
      if (body.arguments.model) {
        if (body.arguments.expected_revision !== serverRev) {
          return {error: {code: "conflict", message: "conflict"}};
        }
        serverConfig.llm.model = body.arguments.model;
        serverRev = "rev-3";
        return {data: {revision: serverRev, name: serverConfig.name, name_default: false, provider: "deepseek", model: serverConfig.llm.model}};
      }
      return {};
    },
    session: () => ({active: true}),
    desktop: noop,
    shortcut: noop,
    autostart: noop,
    tools: noop,
    harnesses: noop,
    guarded: fn => fn(),
    refreshPeers: async () => {},
    listen: (el, event, fn) => el.addEventListener(event, fn),
    confirm: () => true,
  });

  await settings.open();
  const nameInput = dom.select("#settings-name");
  nameInput.value = "Name B";
  nameInput.fire("input");
  const enter = new Event("keydown", {cancelable: true});
  enter.key = "Enter";
  nameInput.dispatchEvent(enter);
  await tick();

  dom.select("#settings").close();
  await settings.open();

  const radios = descendants(dom.select("#model-options")).filter(el => el.tagName === "INPUT");
  radios[0].checked = false;
  radios[1].checked = true;
  radios[1].fire("change");
  await tick();

  renameGate.resolve();
  for (let i = 0; i < 8; i++) await tick();

  assert.equal(calls.length, 2);
  assert.equal(calls[0].arguments.name, "Name B");
  assert.equal(calls[1].arguments.model, "deepseek/deepseek-v4-flash");
  assert.equal(calls[1].arguments.expected_revision, "rev-2");
  assert.equal(serverConfig.llm.model, "deepseek/deepseek-v4-flash");
  assert.equal(radios[1].checked, true);
  assert.equal(dom.select("#settings-name").value, "Name B");
  settings.stop();
});
