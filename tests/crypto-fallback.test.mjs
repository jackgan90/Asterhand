import assert from "node:assert/strict";
import {createHash} from "node:crypto";
import {readdir, readFile} from "node:fs/promises";
import {join, normalize} from "node:path";
import {fileURLToPath} from "node:url";
import test from "node:test";
import {commandSelection} from "../web/command-selection.mjs";
import {desktopSettings} from "../web/desktop-settings.mjs";
import {desktopShortcut} from "../web/desktop-shortcut.mjs";
import {graphEditor} from "../web/graph-editor.mjs";
import {liveEditors, newOperationID} from "../web/sharedassets/live-editors.mjs";
import {workerSelection} from "../web/workers-selection.mjs";
import {descendants, domFixture, tick} from "./web-fixture.mjs";

const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
const operation = /^\d+_[0-9a-f]{12}4[0-9a-f]{3}[89ab][0-9a-f]{15}$/;

test("web modules use crypto-fallback for secure-context-only APIs", async () => {
  const web = fileURLToPath(new URL("../web/", import.meta.url));
  const directCall = /(?:\brandomUUID|\[\s*["']randomUUID["']\s*\]|\bcrypto\s*\??\.\s*subtle\s*\??\.\s*digest)\s*(?:\?\.)?\s*\(/;
  for (const example of ["crypto.randomUUID()", "globalThis.crypto?.randomUUID?.()", "crypto['randomUUID']()"]) {
    assert.match(example, directCall);
  }
  for (const name of await readdir(web, {recursive: true})) {
    if (!/\.m?js$/.test(name) || normalize(name) === join("sharedassets", "crypto-fallback.mjs")) continue;
    assert.doesNotMatch(await readFile(join(web, name), "utf8"), directCall, name);
  }
});

function customScheme(t) {
  const dom = domFixture();
  let next = 0;
  const overrides = {
    document: dom.document,
    window: new EventTarget(),
    crypto: {getRandomValues: bytes => bytes.fill(++next)},
  };
  for (const [key, value] of Object.entries(overrides)) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, key);
    Object.defineProperty(globalThis, key, {value, configurable: true});
    t.after(() => {
      if (previous) Object.defineProperty(globalThis, key, previous);
      else delete globalThis[key];
    });
  }
  assert.equal(crypto.subtle, undefined);
  assert.equal(crypto.randomUUID, undefined);
  return dom;
}

test("custom scheme retains the native draft fingerprint and detects intervening edits", async t => {
  customScheme(t);
  const editors = liveEditors();
  let text = "星伴 🚀";
  editors.register({target: () => ({kind: "command", node_id: "node"}), read: () => ({text})});
  const [item] = await editors.execute({action: "list"});
  const editor = item.draft_id;
  assert.match(editors.page, uuid);
  assert.match(editor, uuid);
  assert.notEqual(editor, editors.page);
  assert.match(newOperationID(), operation);
  const draft = await editors.execute({action: "get", editor});
  const raw = JSON.stringify([0, null, {...item, content: {text}}]);
  assert.equal(draft.revision, createHash("sha256").update(raw).digest("hex"));
  text += "!";
  await assert.rejects(editors.execute({action: "update", editor, expected_revision: draft.revision}), {code: "conflict"});
});

test("custom scheme creates a graph and adds a script node via its context menu", t => {
  const {document} = customScheme(t);
  const container = document.createElement("section");
  const editor = graphEditor({container, onChange() {}, browse() {}});
  editor.load(null);
  const original = editor.rawSnapshot().nodes;
  assert.equal(original.length, 3);
  const find = name => descendants(container).find(node => node.className === name);
  find("graph-viewport").dispatchEvent(Object.assign(new Event("contextmenu", {cancelable: true}), {
    button: 2, clientX: 300, clientY: 200,
  }));
  find("graph-menu").children[0].onclick();
  const ids = editor.rawSnapshot().nodes.map(node => node.id);
  assert.equal(new Set(ids).size, 4);
  for (const id of ids) assert.match(id, uuid);
  assert.equal(document.activeElement.dataset.nodeId, ids.at(-1));
});

test("custom scheme records a hotkey and applies desktop settings with a separate operation ID", async t => {
  const {select} = customScheme(t);
  const binding = {modifiers: ["ctrl", "alt"], key: "KeyK"};
  const snapshot = {supported: true, registration: "registered", surface: "ready",
    desired: {revision: "r1", enabled: true, binding: {...binding, key: "KeyJ"}, theme_id: "star"}};
  const calls = new Map();
  const component = desktopSettings(async () => snapshot, async (path, body) => {
    calls.set(path, body);
    if (path.endsWith("/start")) return {recording_id: "lease"};
    if (path.endsWith("/poll")) return {recording_id: "lease", binding};
    if (path.endsWith("/cancel") || path.endsWith("/check")) return {};
    if (path.endsWith("/settings")) return {...snapshot, desired: {...snapshot.desired, binding, revision: "r2"}};
    throw new Error(path);
  });
  t.after(() => component.stop());
  await component.open();
  select("#desktop-record-start").fire("click");
  await tick();
  const page = calls.get("/api/desktop/recording/start").page_id;
  const save = calls.get("/api/desktop/settings");
  assert.match(page, uuid);
  assert.equal(calls.get("/api/desktop/recording/poll").page_id, page);
  assert.match(save.operation_id, uuid);
  assert.notEqual(save.operation_id, page);
  assert.deepEqual(save.binding, binding);
  assert.equal(select("#desktop-key").value, binding.key);
});

test("custom scheme submits a desktop shortcut toggle with an operation ID", async t => {
  const {select} = customScheme(t);
  const snapshot = {supported: true, available: true, enabled: false};
  let submitted;
  const component = desktopShortcut(async () => snapshot, async (_path, body) => {
    submitted = body;
    return {...snapshot, enabled: body.enabled, last_operation: body.operation_id};
  });
  t.after(() => component.stop());
  await component.open();
  const toggle = select("#desktop-shortcut");
  toggle.checked = true;
  toggle.fire("change");
  await tick();
  assert.match(submitted.operation_id, uuid);
  assert.equal(submitted.enabled, true);
  assert.equal(toggle.checked, true);
});

for (const [action, create, group] of [
  ["command deletion", commandSelection, "commands"],
  ["worker archival", workerSelection, "workers"],
]) test("custom scheme assigns independent operation IDs for batch " + action, async t => {
  const {select} = customScheme(t);
  const ids = ["first", "second"];
  const rows = ids.map(id => group === "commands"
    ? {id, name: id, revision: "r1"} : {worker_id: id, state: "idle"});
  const completed = [], sent = [];
  const complete = values => completed.push(...values);
  const selection = create({
    locked: () => false, lock() {}, active: () => true, settled: async () => {},
    confirm: async () => true, beforeDelete: () => true, deleted: complete, archived: complete,
    post: async (_path, {items}) => {
      sent.push(...items.map(item => item.operation_id));
      return {results: items.map(item => ({operation_id: item.operation_id, receipt: {state: "completed"}}))};
    },
  });
  t.after(() => selection.stop());
  selection.toggle();
  selection.sync(rows);
  select("#" + group + "-select-all").checked = true;
  selection.selectAll();
  await selection.submit();
  assert.equal(new Set(sent).size, ids.length);
  for (const id of sent) assert.match(id, operation);
  assert.deepEqual(completed, ids);
});
