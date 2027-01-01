// Real layout, keyboard and dialog checks with a deterministic in-memory
// host. Use ASTERHAND_MGMT_GATE separately for real WebView2 and process IPC.
import assert from "node:assert/strict";
import {readFile, mkdir} from "node:fs/promises";
import {extname, join} from "node:path";
import {pathToFileURL} from "node:url";
import {newGraph} from "../web/graph-model.mjs";

const output = process.env.ASTERHAND_MANAGEMENT_OUTPUT;
const modulePath = process.env.ASTERHAND_PLAYWRIGHT_MODULE;
const executablePath = process.env.ASTERHAND_BROWSER_EXECUTABLE;
if (!output || !modulePath || !executablePath) throw Error("Set ASTERHAND_MANAGEMENT_OUTPUT, ASTERHAND_PLAYWRIGHT_MODULE and ASTERHAND_BROWSER_EXECUTABLE.");
const {chromium} = await import(pathToFileURL(modulePath).href);
const origin = "https://management.asterhand.invalid";
const policy = (await readFile(new URL("../internal/managementhost/resources.go", import.meta.url), "utf8"))
  .match(/policy\s+= "([^"]+)"/)[1];
const pageURL = origin + "/management.html";
const first = "aaaaaaaaaaaaaaaa", second = "bbbbbbbbbbbbbbbb";
const commands = [first, second].map((id, i) => {
  const graph = newGraph();
  Object.assign(graph.nodes[1], {name: "compile", script: "C:\\build.ps1"});
  return {id, revision: id + "-r", graph, name: i ? "publish" : "build", aliases: [], description: ""};
});

function host({commands, locale, theme, layout}) {
  const channel = new EventTarget();
  window.chrome.webview = channel;
  const emit = data => channel.dispatchEvent(new MessageEvent("message", {data}));
  const info = {node_id: "local", name: "Studio", version: "1.0", webview2_version: "", peer_listen_state: "listening"};
  const role = {role_id: "default", name: "Default", default: true, revision: "1", persona: "Editor"};
  const binding = {key: "KeyK", modifiers: ["ctrl"]};
  const pending = Array.from({length: 3}, (_, i) => ({
    name: "Peer " + i, request_id: "req-" + i, node_id: "node-" + i, endpoint: "loopback",
  }));
  const catalog = commands.map(({graph, ...item}) => item);
  const data = {
    "node.info": info,
    "group.get": {state: "ungrouped"}, "group.discover": [],
    "peers.list": [{id: "peer", name: "Workshop", online: true, revision: "r", allow_chat: true,
      info: {allow_chat: true, allow_execute: true}}],
    "commands.list_page": {revision: "dir", total: 2, items: catalog}, "commands.state": {runs: {}},
    "workers.list": {items: []}, "workers.interactions_list": {items: []},
    "settings.get": {config: {...info, agent_runtime: "native", llm: {provider: "a", model: "m"}},
      home: "C:\\Studio", providers: [{id: "a", name: "Provider", models: ["m"]}], has_key: true, revision: "r"},
    "desktop.settings_get": {supported: true, desired: {binding, enabled: true, locale, theme_id: theme, revision: "r"}},
    "desktop.capture_get": {supported: true, hotkey_available: true, desired: {binding, enabled:true, hide_chat:false, revision: "r"}},
    "desktop.shortcut_get": {supported: true}, "desktop.autostart_get": {supported: true},
    "roles.list": {items: [role], tools_supported: true}, "roles.get": role,
    "workspace.permission_get": {supported: true}, "workspace.web_search_get": {provider: "builtin"},
    "diagnostics.get": {state: "not_run"}, "harnesses.status": {harnesses: []},
  };
  const messages = [];
  window.fixture = {emit, messages, admissions() {
    data["group.get"] = {state: "grouped", group_id: "test-group", name: "Test", pending_requests: pending};
    emit({type: "changed", payload: {domain: "nodes"}});
  }};
  channel.postMessage = message => {
    const {type, op, id, payload} = message;
    messages.push(message);
    if (type === "ready") {
      emit({type: "initialize", payload: {...info, webview2_version: "159.0", instance: "A", platform: "windows",
        chrome: {controls_position: "right"}, theme, locale, layout}});
      emit({type: "activate", payload: {view: "nodes"}});
    }
    if (type === "request") {
      const result = op === "commands.get" ? commands.find(c => c.id === payload.id) : data[op];
      if (!result) throw new Error("unexpected operation " + op);
      queueMicrotask(() => emit({type: "response", op, id, payload: structuredClone(result)}));
    }
    if (type === "window_action" && id) emit({type: "response", id, payload: {opened: true}});
  };
}

async function snapshot(page, name) {
  assert.equal(page.url(), pageURL);
  const size = await page.evaluate(() => {
    const main = document.querySelector("main"), root = document.documentElement;
    return [root.scrollWidth - innerWidth, root.scrollHeight - innerHeight, main.scrollWidth - main.clientWidth,
      main.scrollHeight - main.clientHeight, document.querySelector(".desktop-titlebar").offsetHeight];
  });
  assert.deepEqual(size, [0, 0, 0, 0, 40], name);
  assert.equal(await page.locator("#management-notice").isVisible(), false, name);
  await page.screenshot({path: join(output, name + ".png"), animations: "disabled"});
}

async function verifyWindow(page) {
  const layout = await page.evaluate(() => fixture.messages.findLast(m => m.payload?.action === "layout")?.payload.layout);
  assert.deepEqual(layout, {nodes: 260, commands: 246, workers: 284, expanded: true});
  await page.keyboard.press("Control+2");
  assert.equal(await page.locator("#devices").isVisible(), true);
  assert.deepEqual(await page.evaluate(() => ["dragover", "drop"].map(name => {
    const dataTransfer = new DataTransfer();
    dataTransfer.items.add(new File(["fixture"], "file.txt"));
    const event = new DragEvent(name, {cancelable: true, bubbles: true, dataTransfer});
    document.body.dispatchEvent(event);
    return event.defaultPrevented;
  })), [true, true]);
  for (const maximized of [true, false]) {
    await page.evaluate(maximized => fixture.emit({kind: "window_state", maximized}), maximized);
    assert.equal(await page.locator(".desktop-resize-grips > :visible").count(), maximized ? 0 : 8);
  }
  await page.locator("#open-chat").click();
  await page.waitForFunction(() => fixture.messages.some(m => m.type === "window_action" && m.payload.action === "open_chat"));
}

async function verifyLayout(page, label) {
  const railWidth = () => page.locator(".rail").evaluate(el => el.offsetWidth);
  await page.locator("#group-inline").waitFor();
  assert.equal(await railWidth(), 64);
  await snapshot(page, label + "-devices");
  await page.locator("#rail-toggle").click();
  assert.equal(await railWidth(), 176);
  const split = page.locator("#nodes-divider");
  await split.press("ArrowRight");
  assert.equal(await split.getAttribute("aria-valuenow"), "268");
  await split.dblclick();
  assert.equal(await split.getAttribute("aria-valuenow"), "260");
  await verifyWindow(page);
  await page.locator("#nodes button").last().click();
  await page.locator("#outbound-access").waitFor();
  await snapshot(page, label + "-access");
  await page.keyboard.press("Control+4");
  await page.locator("#coding-workers").waitFor();
  assert.equal(await railWidth(), 176);
  await snapshot(page, label + "-workers");
  await page.keyboard.press("Control+,");
  for (const id of ["general", "roles", "model", "hotkey", "harnesses", "about"]) {
    await page.locator('[data-tab-target="' + id + '"]').click();
    await page.locator('[data-pane="' + id + '"]').first().waitFor();
    assert.equal(await railWidth(), 176, id);
    if (id === "roles") {
      for (const expanded of [false, true]) {
        await page.locator("#rail-toggle").click();
        assert.equal(await railWidth(), expanded ? 176 : 64);
        assert.equal(await page.evaluate(() =>
          fixture.messages.findLast(m => m.payload?.action === "layout").payload.layout.expanded), expanded);
      }
    }
    await snapshot(page, label + "-" + id);
  }
  await page.locator("#settings-webview").getByText("159.0").waitFor();
  const runtime = await page.locator("#runtime-status").textContent();
  assert.ok(runtime.includes("C:\\Studio"));
  assert.doesNotMatch(runtime, /\{home\}/);
  assert.equal(await page.locator("#go-settings").getAttribute("data-dirty"), "false");
  await page.keyboard.press("Control+3");
  await page.locator(".graph-viewport").waitFor();
  assert.equal(await railWidth(), 176);
  await page.locator("#commands-metadata").waitFor();
  await page.locator("#commands-properties").click();
  await page.locator(".graph-fullscreen").click();
  assert.equal(await page.locator("#commands-sidebar").isVisible(), false);
  assert.equal(await railWidth(), 176);
  await page.keyboard.press("Escape");
  await page.locator("#commands-sidebar").waitFor();
  assert.equal(await railWidth(), 176);
  await snapshot(page, label + "-commands");
}

async function verifyDraft(page) {
  const activate = command_id => page.evaluate(command_id => fixture.emit({
    type: "activate", payload: command_id ? {view: "commands", command_id} : {},
  }), command_id);
  await activate(first);
  const input = page.locator('#command-form [name="name"]');
  await page.waitForFunction(() => document.querySelector('#command-form [name="name"]').value === "build");
  if (!await input.isVisible()) await page.locator("#commands-properties").click();
  await input.fill("edited");
  await activate(first);
  await page.keyboard.press("Control+,");
  await page.locator("#settings").waitFor();
  assert.equal(await page.locator("#go-commands").getAttribute("data-dirty"), "true");
  await activate();
  await activate(second);
  await page.locator('[data-choice="cancel"]').click();
  assert.equal(await input.inputValue(), "edited");
  assert.equal(await page.locator("#settings").isVisible(), true);
  await page.evaluate(() => fixture.emit({type: "close_request"}));
  await page.locator('[data-choice="cancel"]').click();
  await page.waitForFunction(() => fixture.messages.some(m => m.type === "close_decision" && !m.payload.allow));
  await page.evaluate(() => fixture.admissions());
  await page.locator("#admissions-toggle").waitFor();
  assert.equal(await page.locator(".group-request:visible").count(), 2);
  await page.locator("#admissions-toggle").click();
  assert.equal(await page.locator(".group-request:visible").count(), 3);
  await page.keyboard.press("Control+1");
  await page.locator("#devices").waitFor();
  assert.equal(await page.locator(".group-request:visible").count(), 3);
  assert.equal(page.url(), pageURL);
  assert.equal(await page.locator(".rail").evaluate(el => el.offsetWidth), 176);
  await page.evaluate(() => fixture.emit({type: "close_request"}));
  await page.locator('[data-choice="confirm"]').click();
  await page.waitForFunction(() => fixture.messages.some(m => m.type === "close_decision" && m.payload.allow));
}

async function check(browser, width, height, locale, theme) {
  const page = await browser.newPage({viewport: {width, height}});
  page.setDefaultTimeout(4500);
  const errors = [], label = theme + "-" + width;
  page.on("pageerror", e => errors.push(String(e)));
  page.on("console", m => { if (m.type() === "error") errors.push(m.text()); });
  await page.route("**/*", async route => {
    const url = new URL(route.request().url());
    assert.equal(url.origin, origin);
    const body = await readFile(new URL("../web" + url.pathname, import.meta.url));
    const types = {".mjs": "application/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".html": "text/html"};
    await route.fulfill({body, contentType: types[extname(url.pathname)], headers: {"Content-Security-Policy": policy}});
  });
  await page.addInitScript(host, {commands, locale, theme});
  try {
    await page.goto(pageURL);
    await verifyLayout(page, label);
    await verifyDraft(page);
    assert.deepEqual(errors, []);
    console.log("Passed", label, locale);
  } catch (error) {
    console.error(errors, await page.locator("#management-notice").textContent());
    await page.screenshot({path: join(output, label + "-error.png")});
    throw error;
  } finally { await page.close(); }
}

await mkdir(output, {recursive: true});
const browser = await chromium.launch({headless: true, executablePath});
try {
  await check(browser, 1280, 820, "zh-CN", "star");
  await check(browser, 880, 600, "en-US", "frost");
} finally { await browser.close(); }
