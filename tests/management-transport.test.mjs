import assert from "node:assert/strict";
import {readFile, readdir} from "node:fs/promises";
import test from "node:test";
import {deferred, domFixture} from "./web-fixture.mjs";
import {createAdminTransport, operations, validateRequest} from "../web/platform/admin-transport.mjs";
import {connectDesktop} from "../web/platform/desktop-bridge.mjs";
import {createApplication} from "../web/shell/application.mjs";
import {apiClient} from "../web/api-client.mjs";
import {liveEditors} from "../web/sharedassets/live-editors.mjs";
import {getLocale, setLocale, t} from "../web/sharedweb/i18n.mjs";

function desktop() {
  const webview = new EventTarget(), sent = [];
  let next = deferred();
  webview.postMessage = message => {
    sent.push(message);
    next.resolve(message);
    next = deferred();
  };
  const emit = data => webview.dispatchEvent(Object.assign(new Event("message"), {data}));
  return {
    bridge: connectDesktop({chrome: {webview}}),
    sent, emit, next: () => next.promise,
    respond({id, op}, payload, failed) { emit({type: "response", id, op, payload, failed}); },
  };
}

function documentFixture(ctx) {
  const doc = globalThis.document, locale = getLocale();
  const {document, select} = domFixture();
  select("#local-commands");
  document.body = select("body");
  document.documentElement.style = {setProperty(key, value) { this[key] = value; }};
  globalThis.document = document;
  ctx.after(() => { globalThis.document = doc; setLocale(locale); });
  return document;
}

test("management shell keeps a single host bridge and never navigates the document or uses a blocking prompt", async () => {
  const web = new URL("../web/", import.meta.url);
  const modules = ["management-entry.mjs"];
  for (const dir of ["platform", "shell"]) {
    for (const name of await readdir(new URL(dir + "/", web))) {
      if (name.endsWith(".mjs")) modules.push(dir + "/" + name);
    }
  }
  for (const path of modules) {
    const source = await readFile(new URL(path, web), "utf8");
    assert.doesNotMatch(source, /postMessageWithAdditionalObjects|https?:\/\/|window\.confirm\s*\(/, path);
    assert.doesNotMatch(source, /\b(location|history)\s*(?:\.\w|=(?!=))/, path);
    if (path !== "platform/desktop-bridge.mjs") {
      assert.doesNotMatch(source, /\b(?:chrome\??\.webview|webkit\??\.messageHandlers)\b/, path);
    }
  }
});

test("browser operation mappings agree with every named native operation", async () => {
  const source = await readFile(new URL("../internal/managementipc/operations.go", import.meta.url), "utf8");
  const expected = {};
  for (const [, key, method, path] of source.matchAll(/\{"([^"]+)", "([^"]*)", "([^"]*)",/g)) {
    expected[key] = [method, path];
  }
  assert.deepEqual(operations, expected);
});

test("desktop responses match both request ID and operation, including cancellation and structured errors", async () => {
  const {bridge, sent, respond} = desktop();
  const info = bridge.request("node.info"), save = bridge.request("desktop.settings_save", {operation_id: "op"});
  assert.equal(sent[0].type, "request");
  assert.notEqual(sent[0].id, sent[1].id);
  assert.deepEqual(sent[1].payload, {operation_id: "op"});
  respond({...sent[0], op: sent[1].op}, {mixed: true});
  respond(sent[1], {error: "failed", error_key: "err.management.protocol", status: 400}, true);
  respond(sent[0], {name: "local"});
  assert.deepEqual(await info, {name: "local"});
  await assert.rejects(save, {message: t("err.management.protocol"), status: 400});
  const envelope = {error: {code: "conflict"}};
  const receipt = bridge.request("automation.human_call", {operation: "commands_patch"});
  respond(sent.at(-1), envelope);
  assert.deepEqual(await receipt, envelope);
  const controller = new AbortController();
  const pending = bridge.request("commands.list_page", {}, controller.signal);
  controller.abort();
  await assert.rejects(pending, {name: "AbortError"});
  respond(sent.at(-1), {late: true});
  await assert.rejects(bridge.request("/api/login"));
  assert.throws(() => bridge.windowAction("placement"));
  const last = bridge.request("workers.list");
  bridge.dispose();
  await assert.rejects(last, {message: t("err.management.unavailable")});
  await assert.rejects(bridge.request("node.info"));
});

test("desktop hotkey and probe errors remain readable status snapshots unless the response failed", async () => {
  const {bridge, sent, respond} = desktop();
  for (const [op, status] of [
    ["desktop.settings_get", {error: "hotkey conflict", desired: {enabled: true}}],
    ["desktop.capture_get", {error_key: "err.management.busy", desired: {enabled: false}}],
    ["diagnostics.get", {state: "failed", error: "probe failed", error_key: "err.management.failed"}],
  ]) {
    const result = bridge.request(op);
    respond(sent.at(-1), status);
    assert.deepEqual(await result, status);
    const failure = bridge.request(op);
    respond(sent.at(-1), status, true);
    await assert.rejects(failure, error => error.details === status);
  }
  bridge.dispose();
});

test("full UTF-8 request budgets allow large command commits and constrain ordinary writes", () => {
  const large = "界".repeat(90000);
  const body = {command: {name: large}, operation_id: "op"};
  validateRequest("commands.save", body);
  for (const operation of ["commands_create", "commands_patch"]) {
    validateRequest("automation.human_call", {operation, arguments: body});
  }
  const failure = {message: t("web.management.too_large")};
  assert.throws(() => validateRequest("automation.human_call", {operation: "settings_patch", arguments: body}), failure);
  assert.throws(() => validateRequest("roles.create", body), failure);
  const overhead = JSON.stringify({graph: ""}).length;
  const graph = "a".repeat(1024 * 1024 - overhead);
  validateRequest("commands.save", {graph});
  assert.throws(() => validateRequest("commands.save", {graph: graph + "x"}), failure);
});

test("native drag and generic selection expose metadata only, script picker retains canonical path", async () => {
  const {bridge, emit, sent, respond} = desktop();
  const events = [];
  bridge.subscribe(event => events.push(event));
  for (const phase of ["enter", "over", "leave"]) emit({type: "native_drag_" + phase});
  const item = {ref_id: "opaque", name: "draft.txt", size: 42, directory: false};
  const payload = {items: [{...item, path: "private"}], drop_ref_id: "drop"};
  emit({type: "native_drop_staged", payload});
  assert.deepEqual(events.map(event => event.type), [
    "native_drag_enter", "native_drag_over", "native_drag_leave", "native_drop_staged",
  ]);
  assert.deepEqual(events.at(-1).payload, {items: [item], drop_ref_id: "drop"});
  emit({type: "native_drop_staged", payload: {...payload, items: [{...item, name: "private/file"}]}});
  assert.equal(events.at(-1).payload.error_key, "err.management.protocol");
  const files = bridge.pickFiles("multiple");
  assert.equal(sent.at(-1).op, "files.pick");
  assert.deepEqual(sent.at(-1).payload, {mode: "multiple"});
  respond(sent.at(-1), payload);
  assert.deepEqual(await files, {items: [item]});
  const folder = bridge.pickFiles("folder");
  respond(sent.at(-1), {cancelled: true});
  assert.deepEqual(await folder, {cancelled: true});
  const script = bridge.pickCommandScript();
  assert.equal(sent.at(-1).op, "commands.pick_script");
  respond(sent.at(-1), {path: "C:\\Work\\start.ps1"});
  assert.equal((await script).path, "C:\\Work\\start.ps1");
  bridge.dispose();
});

test("bridge isolates a WebKit host behind the same window operations, with no implicit browser fallback", () => {
  assert.equal(connectDesktop({}), null);
  const win = new EventTarget(), sent = [], events = [];
  win.webkit = {messageHandlers: {asterhandManagement: {postMessage: message => sent.push(message)}}};
  const bridge = connectDesktop(win);
  const receive = () => win.dispatchEvent(Object.assign(new Event("asterhand-management"), {
    detail: {type: "activate", payload: {view: "settings"}},
  }));
  bridge.subscribe(event => events.push(event));
  bridge.startWindowDrag();
  assert.deepEqual(sent, [{type: "window_action", payload: {action: "start_drag"}}]);
  receive();
  bridge.dispose();
  receive();
  assert.deepEqual(events, [{type: "activate", payload: {view: "settings"}}]);
  assert.throws(() => createAdminTransport({}));
  assert.throws(() => createAdminTransport({bridge, client: {}}));
});

test("browser uses authenticated HTTP and SSE for paged operations and live editor replies", async ctx => {
  documentFixture(ctx);
  const log = [], domains = [], errors = [], reply = deferred();
  let source;
  class Source extends EventTarget {
    constructor(path) { super(); this.path = path; source = this; }
    close() { this.closed = true; }
    emit(type, value) { this.dispatchEvent(Object.assign(new Event(type), {data: JSON.stringify(value)})); }
  }
  const client = apiClient({
    EventSource: Source,
    async fetch(path, options) {
      log.push({path, ...options});
      if (path === "/api/automation/editor") reply.resolve(JSON.parse(options.body));
      return {ok: true, json: () => ({csrf: "authenticated"})};
    },
  });
  await client.authenticate();
  const editors = liveEditors();
  const transport = createAdminTransport({client, editors, onError: error => errors.push(error)});
  ctx.after(() => transport.dispose());
  transport.subscribe(domain => domains.push(domain));
  assert.equal(source.path, "/api/stream?editor_page=" + editors.page);
  for (const [op, args, path] of [
    ["commands.list_page", {revision: "r", offset: 20, limit: 10}, "/api/local-commands?page=1&revision=r&offset=20&limit=10"],
    ["commands.get", {id: "a"}, "/api/local-commands?id=a"],
    ["commands.state", {ids: ["a", "b"]}, "/api/local-commands/state?ids=a&ids=b"],
    ["workers.list", {include_closed: true}, "/api/workers/list?page=1&include_closed=true"],
    ["workers.interactions_list", {cursor: "next+1"}, "/api/workers/list?interactions=1&cursor=next%2B1"],
    ["roles.get", {role_id: "alpha", check_sync: true}, "/api/roles/alpha?check_sync=1"],
    ["desktop.settings_get", {}, "/api/desktop/settings"],
  ]) {
    await transport.request(op, args);
    assert.equal(log.at(-1).path, path);
  }
  await transport.request("roles.patch", {role_id: "alpha", name: "updated"});
  assert.equal(log.at(-1).method, "PATCH");
  assert.equal(log.at(-1).path, "/api/roles/alpha");
  assert.deepEqual(JSON.parse(log.at(-1).body), {name: "updated"});
  assert.equal(log.at(-1).headers["X-Asterhand-CSRF"], "authenticated");
  await transport.request("workers.interaction_decide", {id: "a"});
  assert.equal(log.at(-1).path, "/api/workers/interactions/decide?compact=1");
  const count = log.length;
  await assert.rejects(transport.request("roles.get", {role_id: "../login"}));
  await assert.rejects(transport.request("commands.state", {ids: []}));
  await assert.rejects(transport.request("commands.state", {ids: Array(257).fill("a")}));
  await assert.rejects(transport.request("files.pick"));
  assert.equal(log.length, count);
  source.emit("refresh");
  source.emit("workers");
  source.emit("editor", {node_id: "local", request: {id: "op", action: "list"}});
  assert.deepEqual(await reply.promise, {page: editors.page, reply: {id: "op", data: []}});
  assert.deepEqual(domains, ["nodes", "settings", "commands", "roles", "harnesses", "workers"]);
  transport.dispose();
  source.emit("workers");
  assert.equal(source.closed, true);
  assert.equal(domains.length, 6);
  assert.deepEqual(errors, []);
  await assert.rejects(transport.request("node.info"));
});

test("minimized close restores only to prompt for a draft and editor traffic stays silent", async ctx => {
  const doc = documentFixture(ctx);
  const {bridge, emit, sent, next} = desktop();
  let dirty = true;
  const app = createApplication({bridge, report: assert.fail, views: {
    commands: {mount(services) { services.onCloseCheck(() => ({dirty})); }},
  }});
  await app.navigate({view: "commands"});
  emit({kind: "visibility", visible: false});
  const id = sent[0].id + ":request_00000002";
  const reply = next();
  emit({type: "editor_request", id, payload: {node_id: "node", request: {id, action: "list"}}});
  assert.equal((await reply).type, "editor_reply");
  assert.equal(sent.some(m => m.type === "window_action"), false);
  emit({type: "close_request"});
  assert.deepEqual(sent.at(-1), {type: "window_action", payload: {action: "restore"}});
  const modal = doc.body.lastChild;
  assert.equal(modal.open, true);
  const cancelled = next();
  modal.querySelectorAll("button")[0].fire("click");
  assert.equal((await cancelled).payload.allow, false);
  dirty = false;
  const approved = next();
  emit({type: "close_request"});
  assert.deepEqual(await approved, {type: "close_decision", payload: {allow: true}});
  assert.equal(sent.filter(m => m.type === "window_action").length, 1);
});

test("desktop application keeps editor identity on minimize, cancels a close and disposes before approval", async ctx => {
  const doc = documentFixture(ctx);
  const {bridge, emit, sent, next, respond} = desktop();
  const events = [], errors = [], mounted = deferred();
  let dependencies;
  const app = createApplication({bridge, report: error => errors.push(error), views: {
    commands: {
      mount(services) {
        dependencies = services;
        services.onCloseCheck(() => ({dirty: true}));
        services.editors.register({target: () => ({kind: "command"})});
      },
      activate: mounted.resolve,
      changed: domain => events.push(domain),
      setVisible: visible => events.push(visible),
      relocalize: () => events.push("translate"),
      dispose: () => events.push("dispose"),
    },
  }});
  const [ready] = sent;
  assert.equal(ready.type, "ready");
  const state = {name: "local", platform: "windows", chrome: {controls_position: "right"}, theme: "frost", locale: "en-US"};
  emit({type: "initialize", payload: state});
  emit({type: "activate", payload: {view: "commands"}});
  assert.deepEqual(await mounted.promise, {view: "commands"});
  assert.equal(doc.documentElement.dataset.theme, "frost");
  assert.equal(dependencies.editors.page, ready.id);
  const request = dependencies.admin.request("node.info");
  respond(sent.at(-1), {name: "node"});
  assert.deepEqual(await request, {name: "node"});
  emit({type: "appearance", payload: {theme: "star", locale: "zh-CN", name: "updated"}});
  assert.equal(doc.documentElement.dataset.theme, "star");
  assert.match(doc.title, /updated/);
  emit({kind: "visibility", visible: false});
  emit({type: "changed", payload: {domain: "commands"}});
  const editor = async () => {
    const response = next();
    const id = ready.id + ":request_00000001";
    emit({type: "editor_request", id, payload: {node_id: "node", request: {id, action: "list"}}});
    const reply = await response;
    assert.equal(reply.type, "editor_reply");
    assert.equal(reply.id, id);
    assert.equal(reply.payload.id, id);
    assert.equal(reply.payload.data[0].target.node_id, "node");
    return reply.payload.data[0].draft_id;
  };
  const draft = await editor();
  assert.deepEqual(events, [true, "translate", false]);
  emit({kind: "visibility", visible: true});
  const modal = doc.body.lastChild;
  const [cancel, discard] = modal.querySelectorAll("button");
  const close = async button => {
    const decision = next();
    emit({type: "close_request"});
    assert.equal(modal.open, true);
    button.fire("click");
    return await decision;
  };
  assert.deepEqual(await close(cancel), {type: "close_decision", payload: {allow: false}});
  assert.equal(await editor(), draft);
  assert.deepEqual(await close(discard), {type: "close_decision", payload: {allow: true}});
  assert.deepEqual(events, [true, "translate", false, true, "commands", false, "dispose"]);
  assert.equal(doc.body.children.length, 0);
  assert.deepEqual(errors, []);
  assert.deepEqual(app.current(), {view: "commands"});
  assert.equal(await app.navigate({view: "settings"}), false);
});

test("entry registers its view and editor subscriptions before a synchronous host initialization", async ctx => {
  const doc = documentFixture(ctx);
  const win = new EventTarget(), webview = new EventTarget();
  const previous = globalThis.window;
  globalThis.window = win;
  ctx.after(() => { globalThis.window = previous; });
  win.chrome = {webview};
  ctx.after(() => win.dispatchEvent(new Event("pagehide")));
  const emit = data => webview.dispatchEvent(Object.assign(new Event("message"), {data}));
  const loaded = deferred(), messages = [];
  const data = {
    "node.info": {name: "entry", node_id: "local", peer_listen_state: "disabled"},
    "peers.list": [], "group.get": {state: "ungrouped"},
    "commands.list_page": {total: 7}, "workers.interactions_list": {items: []},
  };
  webview.postMessage = message => {
    messages.push(message);
    const {id, op} = message;
    if (message.type === "request") {
      emit({type: "response", id, op, payload: data[op]});
      if (op === "peers.list" && !message.payload.cached) loaded.resolve();
      return;
    }
    if (message.type === "editor_reply") return;
    assert.equal(message.type, "ready");
    assert.ok(message.id.length >= 16);
    emit({type: "initialize", payload: {
      platform: "windows", name: "entry", version: "v-test", theme: "star",
      locale: "en-US", chrome: {controls_position: "right"},
    }});
    emit({type: "activate", payload: {view: "nodes"}});
    const request = {action: "list", id: message.id + ":request_00000001"};
    emit({type: "editor_request", id: request.id, payload: {node_id: "local", request}});
  };
  await import("../web/management-entry.mjs");
  await loaded.promise;
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(messages[0].type, "ready");
  assert.deepEqual(messages.find(m => m.type === "editor_reply").payload.data, []);
  assert.equal(doc.querySelector("main").dataset.view, "nodes");
  assert.equal(doc.getElementById("go-nodes").getAttribute("aria-current"), "page");
  assert.equal(doc.getElementById("go-settings").getAttribute("aria-label"), t("web.settings.title"));
  assert.equal(doc.getElementById("count-commands").textContent, "7");
  assert.equal(doc.getElementById("node-title").textContent, "entry");
  assert.equal(doc.querySelector("#node-version").textContent, "v-test");
  win.dispatchEvent(new Event("pagehide"));
  assert.equal(doc.body.children.length, 0);
});

test("forced shutdown cancels an open prompt without sending a user close decision", async ctx => {
  const doc = documentFixture(ctx);
  const {bridge, emit, sent} = desktop();
  const app = createApplication({bridge, report: assert.fail, views: {
    settings: {mount: services => services.onCloseCheck(() => ({sensitive: true}))},
  }});
  await app.navigate({view: "settings"});
  emit({type: "close_request"});
  assert.equal(doc.body.lastChild.open, true);
  emit({type: "shutdown"});
  assert.equal(doc.body.children.length, 0);
  assert.equal(await app.navigate(), false);
  assert.deepEqual(sent.map(message => message.type), ["ready"]);
});

test("window actions keep layout and chat gestures separate from domain requests", async () => {
  const {bridge, sent, respond, emit} = desktop();
  const layout = {expanded: true, nodes: 270, commands: 230, workers: 288};
  bridge.saveLayout(layout);
  assert.deepEqual(sent.shift(), {type: "window_action", payload: {action: "layout", layout}});
  const chat = bridge.openChat(), request = sent.shift();
  assert.equal(request.type, "window_action");
  assert.deepEqual(request.payload, {action: "open_chat"});
  assert.ok(request.id);
  respond(request, {opened: true});
  await chat;
  const events = [];
  bridge.subscribe(event => events.push(event));
  emit({kind: "window_state", maximized: true});
  emit({kind: "window_state", maximized: false});
  assert.deepEqual(events.map(event => event.payload.maximized), [true, false]);
  bridge.dispose();
});

test("queued workbench reads yield to approval and stop actions, then release their slots", async () => {
  const {bridge, sent, respond} = desktop();
  const admin = createAdminTransport({bridge, editors: {attach() {}, stop() {}}, onError: assert.fail});
  const reads = Array.from({length: 9}, () => admin.request("node.info"));
  assert.equal(sent.length, 8);
  const decisions = [admin.request("workers.interaction_decide", {}), admin.request("commands.stop", {})];
  assert.deepEqual(sent.slice(8).map(m => m.op), ["workers.interaction_decide", "commands.stop"]);
  respond(sent[0], {});
  await reads[0];
  assert.equal(sent.at(-1).op, "node.info");
  assert.equal(sent.length, 11);
  for (const message of sent.slice(1)) respond(message, {});
  await Promise.all([...reads, ...decisions]);
  admin.dispose();
  bridge.dispose();
});
