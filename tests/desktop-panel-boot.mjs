// Build-time check of the assembled resource. Real parsing and CSP belong to
// the browser suite. The host supplies a different revision than the entry.
import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {runInThisContext} from "node:vm";

const codex = process.argv[2] === "codex";
const hidden = process.argv[3] === "hidden";
const timers = new Map();
let sequence = 0;
globalThis.setTimeout = (fn, ms) => {
  timers.set(++sequence, {fn, ms});
  return sequence;
};
globalThis.clearTimeout = id => timers.delete(id);
const html = readFileSync(0, "utf8");
const source = html.split('<script type="module">')[1].split("</script>")[0];
const payload = /<script type="application\/json" id="asterhand-panel-payload">([\s\S]+?)<\/script>/.exec(html)?.[1];
const sent = [];
const elements = new Map();
function element(id) {
  return Object.assign(new EventTarget(), {
    id, hidden: false, disabled: false, value: "", textContent: "", title: "",
    dataset: {}, style: {}, options: [], children: [], content: {querySelector: () => null, querySelectorAll: () => []},
    append() {}, prepend() {}, replaceChildren() {}, remove() {}, insertBefore() {},
    setAttribute() {}, getAttribute() { return null; }, toggleAttribute() {},
    querySelectorAll() { return []; }, querySelector() { return null; },
    focus() {}, click() {},
  });
}
globalThis.document = Object.assign(new EventTarget(), {
  hidden, title: "", documentElement: {lang: "en", style: {}},
  body: element("body"),
  head: {append(el) {
    if (el.type === "module") {
      elements.set(el.id, el);
      runInThisContext(el.textContent);
    }
  }},
  getElementById(id) {
    if (!elements.has(id)) elements.set(id, element(id));
    return elements.get(id);
  },
  createElement: element, createTextNode: text => ({textContent: text}),
  createDocumentFragment: () => element("fragment"),
  querySelector: () => null, querySelectorAll: () => [],
});
globalThis.DOMParser = class {
  parseFromString(text) {
    assert.equal(text, "latest");
    const app = JSON.parse(payload);
    app.script = "globalThis.latest = true;\n" + app.script;
    return {querySelectorAll: () => [{matches: () => true, textContent: JSON.stringify(app)}]};
  }
};
globalThis.window = Object.assign(new EventTarget(), {
  navigator: {language: "en-US"},
  parent: {postMessage(msg) {
    assert.equal(msg.jsonrpc, "2.0");
    sent.push(msg);
    if (msg.method === "ui/initialize") reply({id: msg.id, result: {hostContext: {locale: "en-US"}}});
    if (msg.method === "resources/read") {
      assert.equal(msg.params.uri, "ui://asterhand/codex/panel-v1.html");
      reply({method: "ui/notifications/tool-result", params: {structuredContent: {data: {worker_id: "w", turn_id: "t"}}}});
      reply({id: msg.id, result: {contents: [{uri: msg.params.uri, mimeType: "text/html;profile=mcp-app", text: "latest"}]}});
    }
  }},
});
function reply(fields) {
  queueMicrotask(() => window.dispatchEvent(Object.assign(new Event("message"), {
    source: window.parent, data: {jsonrpc: "2.0", ...fields},
  })));
}
runInThisContext(source);
await new Promise(resolve => setImmediate(resolve));
if (hidden) {
  assert.equal(sent.filter(m => m.method === "tools/call").length, 0);
  document.hidden = false;
  document.dispatchEvent(new Event("visibilitychange"));
  await new Promise(resolve => setImmediate(resolve));
}
assert.deepEqual(sent.map(m => m.method), [
  "ui/initialize", "ui/notifications/initialized", ...(codex ? ["resources/read"] : []), "tools/call",
]);
assert.deepEqual(sent[0].params.appCapabilities.availableDisplayModes,
  codex ? ["fullscreen"] : ["inline", "fullscreen"]);
assert.equal(Boolean(globalThis.latest), codex);
assert.equal(sent.at(-1).params.name, "panel_read");
assert.equal(sent.at(-1).params.arguments.action, "workers");
const workers = id => reply({id, result: {structuredContent: {data: {workers: []}}}});
workers(sent.at(-1).id);
await new Promise(resolve => setImmediate(resolve));
assert.deepEqual([...timers.values()].map(t => t.ms), [4500], "replay must not queue a second refresh");
const update = {method: "ui/notifications/tool-result", params: {}};
reply(update);
await new Promise(resolve => setImmediate(resolve));
const second = sent.at(-1).id;
reply(update);
reply(update);
workers(second);
await new Promise(resolve => setImmediate(resolve));
assert.deepEqual([...timers.values()].map(t => t.ms), [0], "coalesce new updates during a read");
reply({id: 99, method: "ui/resource-teardown"});
await new Promise(resolve => setImmediate(resolve));
assert.equal(timers.size, 0);
assert.deepEqual(sent.at(-1), {jsonrpc: "2.0", id: 99, result: {}});
