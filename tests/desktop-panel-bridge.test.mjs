import test from "node:test";
import assert from "node:assert/strict";
import {createMCPAppTransport, createPanelBridge, panelURI} from "../web/panel/desktop-panel-bridge-mcp.mjs";
import {readFailure} from "../web/panel/desktop-panel-codex-resource.mjs";

test("resource errors distinguish revocation, transient failures and unknown RPC errors", () => {
  for (const code of ["forbidden", "permission_denied", "toolset_disabled", "unauthorized"]) {
    assert.equal(readFailure({data: {code}}), "off");
    assert.equal(readFailure({code: -32603, message: code + ": denied"}), "off");
  }
  for (const code of [-32602, -32002]) {
    assert.equal(readFailure({code, message: "Resource not found: " + panelURI}), "off");
    assert.equal(readFailure({code, message: "Resource not found: ui://other"}), "reopen");
    assert.equal(readFailure({code, message: "Invalid params"}), "reopen");
  }
  for (const message of ["unknown MCP server", "server has no enabled MCP App"]) {
    assert.equal(readFailure({message}), "off");
  }
  assert.equal(readFailure({code: -32603}), "reopen");
  assert.equal(readFailure({code: -32603, message: "node_unavailable: offline"}), "retry");
  assert.equal(readFailure({message: "not_forbidden"}), "reopen");
});

test("only the fixed resource matches a missing URI wrapped in punctuation", () => {
  for (const code of [-32602, -32002]) {
    for (const uri of [`(${panelURI})`, `[${panelURI}].`, `<${panelURI}>,`, `${panelURI}.`, `${panelURI},`]) {
      assert.equal(readFailure({code, message: "Resource not found: " + uri}), "off", uri);
    }
    for (const suffix of [".bak", "?version=1", "/other", ",other"]) {
      assert.equal(readFailure({code, message: `Resource not found: (${panelURI}${suffix}).`}), "reopen");
    }
    assert.equal(readFailure({code, message: `Resource not found: (${panelURI})`, data: {uri: "ui://other"}}), "reopen");
  }
});

function hostFixture() {
  const sent = [], events = [], listeners = new Set();
  const host = {
    parent: {postMessage: msg => sent.push(msg)},
    addEventListener: (_, fn) => listeners.add(fn),
    removeEventListener: (_, fn) => listeners.delete(fn),
  };
  const reply = (msg, source = host.parent) => {
    for (const fn of listeners) fn({source, data: {jsonrpc: "2.0", ...msg}});
  };
  return {host, sent, events, listeners, reply};
}

function fixture() {
  const {host, sent, events, listeners, reply} = hostFixture();
  const bridge = createPanelBridge({
    onContext() {}, onClose: () => events.push("closed"), lostMessage: () => "lost",
  }, host);
  return {bridge, sent, events, listeners, reply};
}

test("Antigravity retries a timed-out handshake once, ignoring stale replies and coalescing callers", async t => {
  t.mock.timers.enable({apis: ["setTimeout"]});
  const {host, sent, events, reply, listeners} = hostFixture();
  const view = createMCPAppTransport({
    onContext: ctx => events.push(ctx), onUpdate: data => events.push(data),
    onClose: () => events.push("closed"), lostMessage: () => "lost", getLocale: () => "en-US",
  }, host);
  t.after(() => view.dispose());
  const first = view.connect();
  const concurrent = view.connect();
  assert.deepEqual(sent.map(m => m.method), ["ui/initialize"]);
  t.mock.timers.tick(12000);
  await Promise.all([assert.rejects(first, /lost/), assert.rejects(concurrent, /lost/)]);
  const retry = view.connect();
  const joined = view.connect();
  reply({id: sent[0].id, result: {hostContext: {locale: "stale"}}});
  reply({id: sent.at(-1).id, result: {hostContext: {locale: "en-US"}}});
  await Promise.all([retry, joined]);
  await view.connect();
  assert.deepEqual(sent.map(m => m.method), ["ui/initialize", "ui/initialize", "ui/notifications/initialized"]);
  assert.notEqual(sent[0].id, sent[1].id);
  assert.deepEqual(events, [{locale: "en-US"}]);
  view.dispose();
  await assert.rejects(view.connect(), /lost/);
  assert.equal(listeners.size, 0);
  assert.equal(sent.length, 3);
});

test("preconnected bridge hands off early messages once without a second handshake", async () => {
  const {bridge, sent, events, reply, listeners} = fixture();
  const first = bridge.connect(), second = bridge.connect();
  assert.equal(sent.length, 1);
  const change = params => reply({method: "ui/notifications/host-context-changed", params});
  change({locale: "zh-CN"});
  reply({id: sent[0].id, result: {hostContext: {locale: "en-US", theme: "dark", styles: {variables: {a: "blue"}}}}});
  await Promise.all([first, second]);
  assert.equal(sent[1].method, "ui/notifications/initialized");
  await assert.rejects(bridge.readResource("ui://other"), /lost/);
  const read = bridge.readResource(panelURI);
  const req = sent.at(-1);
  assert.equal(req.method, "resources/read");
  assert.deepEqual(req.params, {uri: "ui://asterhand/codex/panel-v1.html"});
  reply({id: req.id, result: "spoof"}, {});
  reply({id: req.id, jsonrpc: "1.0", result: "spoof"});
  reply({id: req.id + 1, result: "spoof"});
  const update = (data, isError = false) => reply({method: "ui/notifications/tool-result", params: {structuredContent: {data}, isError}});
  update({worker_id: "err", turn_id: "t"}, true);
  update({worker_id: "a", turn_id: "t"});
  update(null);
  change({styles: {variables: {}}});
  update({worker_id: "b", turn_id: "u", host: {name: "new"}});
  reply({id: req.id, result: "ok"});
  assert.equal(await read, "ok");
  let locale = "zh-CN";
  const view = bridge.attach({
    onContext: v => events.push(v), onUpdate: v => events.push(v),
    onClose: () => events.push("view closed"), getLocale: () => locale, lostMessage: () => "lost",
  });
  assert.deepEqual(events, []);
  assert.equal(view.readResource, undefined);
  await view.connect();
  await view.connect();
  assert.deepEqual(events, [
    {locale: "zh-CN", theme: "dark", styles: {variables: {}}},
    {worker_id: "a", turn_id: "t", host: {name: "new"}},
  ]);
  assert.equal(sent.length, 3);
  update({worker_id: "c", turn_id: "v"});
  assert.equal(events.at(-1).worker_id, "c");
  locale = "en-US";
  const review = view.review({turn_id: "u", request_id: "r"});
  assert.equal(sent.at(-1).params.arguments.locale, locale);
  reply({id: 900, method: "ui/resource-teardown"});
  reply({id: 900, method: "ui/resource-teardown"});
  await assert.rejects(review, /lost/);
  assert.deepEqual(events.slice(3), ["view closed"]);
  assert.equal(sent.filter(m => m.id === 900).length, 1);
  assert.equal(listeners.size, 0);
});

test("teardown rejects pending initialization, ignores late success and prohibits attach", async () => {
  const {bridge, sent, events, reply, listeners} = fixture();
  const connect = bridge.connect();
  reply({method: "ping", id: 41});
  reply({method: "ui/resource-teardown", id: 42});
  reply({id: sent[0].id, result: {}});
  await assert.rejects(connect, /lost/);
  assert.throws(() => bridge.attach({}), /lost/);
  assert.deepEqual(events, ["closed"]);
  assert.equal(listeners.size, 0);
  assert.deepEqual(sent.slice(1).map(m => m.id), [41, 42]);
});

test("retry uses a new request id and ignores late replies after read timeout", async t => {
  t.mock.timers.enable({apis: ["setTimeout"]});
  const {bridge, sent, reply} = fixture();
  const opening = bridge.connect();
  reply({id: sent[0].id, result: {}});
  await opening;
  const first = bridge.readResource(panelURI);
  const old = sent.at(-1).id;
  t.mock.timers.tick(15000);
  await assert.rejects(first, error => readFailure(error) === "retry");
  const second = bridge.readResource(panelURI);
  const current = sent.at(-1).id;
  assert.notEqual(current, old);
  reply({id: old, result: "stale"});
  reply({id: current, result: "fresh"});
  assert.equal(await second, "fresh");
  bridge.dispose();
});
