import assert from "node:assert/strict";
import {readFile, readdir} from "node:fs/promises";
import test from "node:test";
import {domFixture} from "./web-fixture.mjs";
import {createWorkbench} from "../web/shell/workbench.mjs";
import {t} from "../web/sharedweb/i18n.mjs";

test("only the rail toggle changes the saved expansion across views and splitter adjustments", async ctx => {
  const {document: doc, select} = domFixture();
  const previous = {document: globalThis.document, window: globalThis.window};
  Object.assign(globalThis, {document: doc, window: new EventTarget()});
  select("#local-commands");
  const styles = new Map(), saved = [], errors = [];
  doc.documentElement.style = {setProperty: (name, value) => styles.set(name, value)};
  const responses = {"node.info": {node_id: "local"}, "peers.list": [], "group.get": {state: "ungrouped"},
    "commands.list_page": {total: 0}, "workers.interactions_list": {items: []}};
  const shell = createWorkbench(doc, {saveLayout: value => saved.push(value)}, {stop() {}}, e => errors.push(e));
  ctx.after(() => {
    try { shell.dispose(); }
    finally { Object.assign(globalThis, previous); }
  });
  shell.mount({admin: {request: async op => responses[op], subscribe: () => () => {}}});
  const defaults = {expanded: true, nodes: 232, commands: 260, workers: 280};
  shell.appearance({type: "initialize", payload: {layout: defaults}});
  await shell.refreshNodes();
  assert.equal(styles.get("--nodes-width"), "232px");
  assert.equal(styles.get("--commands-width"), "260px");
  assert.equal(styles.get("--workers-sidebar-width"), "280px");
  const toggle = select("#rail-toggle");
  function checkRail(expanded) {
    assert.equal(doc.documentElement.dataset.rail, expanded ? "expanded" : "compact");
    assert.equal(toggle.getAttribute("aria-expanded"), String(expanded));
    assert.equal(toggle.getAttribute("aria-label"), t(expanded ? "web.management.collapse" : "web.management.expand"));
  }
  for (const view of ["nodes", "workers", "settings", "commands"]) {
    shell.show(view);
    checkRail(true);
  }
  assert.deepEqual(saved, []);
  toggle.fire("click");
  checkRail(false);
  assert.deepEqual(saved, [{...defaults, expanded: false}]);
  for (const view of ["workers", "nodes", "commands", "settings"]) {
    shell.show(view);
    checkRail(false);
  }
  toggle.fire("click");
  checkRail(true);
  assert.deepEqual(saved, [{...defaults, expanded: false}, defaults]);
  const firstDrag = saved.length;
  for (const [key, low, high, initial] of [
    ["nodes", 220, 340, 260], ["commands", 194, 360, 246], ["workers", 270, 300, 284],
  ]) {
    const splitter = select("#" + key + "-divider");
    const fire = (type, clientX, pointerId = 1) =>
      splitter.dispatchEvent(Object.assign(new Event(type), {button: 0, pointerId, clientX}));
    fire("pointerdown", 50);
    fire("pointermove", 5000, 2);
    assert.equal(Number(splitter.getAttribute("aria-valuenow")), defaults[key]);
    fire("pointermove", 5000);
    assert.equal(Number(splitter.getAttribute("aria-valuenow")), high);
    fire("pointermove", -5000);
    fire("lostpointercapture", -5000);
    assert.equal(saved.at(-1)[key], low);
    splitter.fire("dblclick");
    assert.equal(saved.at(-1)[key], initial);
  }
  checkRail(true);
  toggle.fire("click");
  assert.deepEqual(saved.at(-1), {expanded: false, nodes: 260, commands: 246, workers: 284});
  assert.equal(saved[firstDrag].nodes, 220, "a later change mutated a pending host message");
  assert.deepEqual(errors, []);
});

test("only the lightweight harness prompt remains modal, with no browser session or synchronous confirmation in desktop modules", async () => {
  const root = new URL("../web/", import.meta.url);
  const html = await readFile(new URL("management.html", root), "utf8");
  const ids = Array.from(html.matchAll(/\bid="([^"]+)"/g), match => match[1]);
  assert.equal(new Set(ids).size, ids.length);
  assert.deepEqual(Array.from(html.matchAll(/<dialog\s+id="([^"]+)"/g), m => m[1]), ["harness-confirm"]);
  for (const id of ["settings", "local-commands", "coding-workers", "devices", "transfers"]) assert.ok(ids.includes(id));
  assert.doesNotMatch(html, /id="go-transfers"|id="group-dialog"|id="login"|<a\s+href=/);
  const files = await readdir(root);
  for (const name of files.filter(name => name.endsWith(".mjs") || name === "app.js")) {
    const source = await readFile(new URL(name, root), "utf8");
    assert.doesNotMatch(source, /\b(?:window|globalThis|browser)\.confirm\s*\(/, name);
    if (name.startsWith("management-")) {
      assert.doesNotMatch(source, /trapDialogWheel|\b(?:fetch|EventSource|location|history|sessionStorage)\b/, name);
    }
  }
  const devices = await readFile(new URL("node-controller.mjs", root), "utf8");
  assert.doesNotMatch(devices, /data-tab-target|#settings-/);
});
