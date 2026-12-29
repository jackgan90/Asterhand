import assert from "node:assert/strict";
import {createHash} from "node:crypto";

const uri = "ui://asterhand/codex/panel-v1.html";
const mimeType = "text/html;profile=mcp-app";
const marker = /(<script type="application\/json" id="asterhand-panel-payload">)([\s\S]+?)(<\/script>)/;
function revision(html, overrides) {
  return html.replace(marker, (_, tag, data, end) =>
    tag + JSON.stringify({...JSON.parse(data), ...overrides}).replaceAll("<", "\\u003c") + end);
}

function entry(html, policy) {
  const headers = {};
  let body = revision(html, {script: "window.stale = true;"});
  if (policy === "nonce") {
    body = body.replace('<script type="module">', '<script type="module" nonce="YWJj">')
      .replace("<style>", '<style nonce="YWJj">');
    headers["Content-Security-Policy"] = "script-src 'nonce-YWJj'; style-src 'nonce-YWJj'";
  } else if (policy) {
    const script = body.split('<script type="module">')[1].split("</script>")[0];
    const hash = createHash("sha256").update(script.replaceAll("\r\n", "\n")).digest("base64");
    headers[policy === "block" ? "Content-Security-Policy" : "Content-Security-Policy-Report-Only"] =
      "script-src-elem 'sha256-" + hash + "'; report-uri /report";
  }
  return {body, headers, contentType: "text/html"};
}

async function open(page, html, policy) {
  await page.route("**/*", route => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/panel") return route.fulfill(entry(html, policy));
    if (path === "/") return route.fulfill({contentType: "text/html", body: '<iframe sandbox="allow-scripts"></iframe>'});
    return route.abort();
  });
  await page.addInitScript(() => {
    // A missing event must not turn into a green test via the watchdog.
    const set = window.setTimeout, clear = window.clearTimeout;
    window.setTimeout = (fn, ms, ...args) => {
      if (ms !== 3000) return set(fn, ms, ...args);
      window.watchdog = fn;
      return -1;
    };
    window.clearTimeout = id => {
      if (id === -1) window.watchdog = null;
      else clear(id);
    };
    window.violations = [];
    window.scriptEvents = [];
    for (const type of ["error", "unhandledrejection"]) {
      window.addEventListener(type, e => window.scriptEvents.push([e.type, e.filename, document.URL, e.message, String(e.reason), e.error?.stack?.slice(0, 120)]));
    }
    document.addEventListener("securitypolicyviolation", e => window.violations.push(e.disposition));
  });
  await page.goto("https://host.test/");
  await page.evaluate(() => {
    const frame = document.querySelector("iframe");
    window.messages = [];
    window.send = fields => frame.contentWindow.postMessage({jsonrpc: "2.0", ...fields}, "*");
    window.addEventListener("message", ({source, data}) => {
      if (source !== frame.contentWindow) return;
      window.messages.push(data);
      if (data.method === "ui/initialize") {
        window.send({id: data.id, result: {hostContext: {locale: "en-US"}}});
      }
      if (data.method === "tools/call") {
        window.send({id: data.id, result: {structuredContent: {data: {workers: []}}}});
      }
    });
    frame.src = "/panel";
  });
  await page.waitForFunction(() => window.messages.some(m => m.method === "resources/read"));
  const modes = await page.evaluate(() => window.messages
    .filter(m => m.method === "ui/initialize").map(m => m.params.appCapabilities.availableDisplayModes));
  assert.deepEqual(modes, [["fullscreen"]]);
  const view = page.frames().find(f => f.url().endsWith("/panel"));
  const answer = async (text, error) => page.evaluate(({text, error, uri, mimeType}) => {
    const req = window.messages.filter(m => m.method === "resources/read").at(-1);
    if (req.params.uri !== uri) throw new Error("unexpected URI");
    window.send(error ? {id: req.id, error} : {id: req.id, result: {contents: [{uri, mimeType, text}]}});
  }, {text, error, uri, mimeType});
  return {view, answer};
}

async function checkDiagnostic(page, view, answer, html, hide) {
  const data = {format: "asterhand-panel", version: 1, kind: "dev_error", title: "Error", hint: "Fix", detail: "<img onerror=bad()>"};
  await answer(html.replace(marker, (_, start, raw, end) => start + JSON.stringify(data) + end));
  assert.equal(await view.locator("pre").textContent(), data.detail);
  assert.equal(await view.locator("img").count(), 0);
  if (hide) {
    await view.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pagehide")));
    assert.equal(await view.locator("body").innerText(), "");
    return;
  }
  await page.evaluate(() => {
    window.send({method: "ui/notifications/host-context-changed", params: {theme: "dark"}});
    window.send({method: "ping", id: 91});
  });
  await page.waitForFunction(() => window.messages.some(m => m.id === 91));
  assert.equal(await view.evaluate(() => getComputedStyle(document.documentElement).colorScheme), "dark");
  assert.deepEqual(await view.locator("h1, p, pre").allTextContents(), [data.title, data.hint, data.detail]);
  await page.evaluate(() => {
    window.send({method: "ui/resource-teardown", id: 92});
    window.send({method: "ui/resource-teardown", id: 92});
  });
  await page.waitForFunction(() => window.messages.some(m => m.id === 92));
  assert.match(await view.getByRole("alert").innerText(), /disabled/);
  assert.equal(await view.locator("pre").count(), 0);
  assert.deepEqual(await page.evaluate(() => window.messages.filter(m => m.id === 91 || m.id === 92)), [
    {jsonrpc: "2.0", id: 91, result: {}}, {jsonrpc: "2.0", id: 92, result: {}},
  ]);
}

// The host owns tab placement. Exercise our side of a close/reopen on the
// same host, including teardown, a fresh handshake and one initial read.
async function checkReopen(page, html) {
  const {view, answer} = await open(page, html);
  const mount = async count => {
    await answer(html);
    // The button initially exists before the first visibility callback.
    await page.waitForFunction(n => window.messages.filter(m => m.method === "tools/call").length >= n, count);
    await view.locator("#refresh:enabled").waitFor();
  };
  await mount(1);
  await page.evaluate(() => window.send({method: "ui/resource-teardown", id: 98}));
  await page.waitForFunction(() => window.messages.some(m => m.id === 98));
  await view.locator("header").waitFor({state: "detached"});
  await page.evaluate(() => { document.querySelector("iframe").src = "/panel"; });
  await page.waitForFunction(() => window.messages.filter(m => m.method === "resources/read").length === 2);
  await mount(2);
  const messages = await page.evaluate(() => window.messages);
  const handshakes = messages.filter(m => m.method === "ui/initialize");
  assert.deepEqual(handshakes.map(m => m.params.appCapabilities.availableDisplayModes),
    [["fullscreen"], ["fullscreen"]]);
  assert.deepEqual(messages.filter(m => m.method === "tools/call").map(m => m.params.name),
    ["panel_read", "panel_read"]);
  assert.equal(messages.some(m => m.method === "ui/request-display-mode"), false);
  assert.equal(await view.locator("header").count(), 1);
}

async function checkRevision(page, html, scenario) {
  if (scenario === "reopen") return checkReopen(page, html);
  const policy = ["block", "report", "nonce"].includes(scenario) ? scenario : "";
  const {view, answer} = await open(page, html, policy);
  const payload = JSON.parse(marker.exec(html)[2]);
  const latest = revision(html, {
    body_html: payload.body_html.replace("<header>", '<header data-revision="C">'),
    css: payload.css + "\nheader { --revision: C; }",
    script: "window.dispatchEvent(new ErrorEvent('error',{filename:'unrelated.mjs',error:new Error()}));\n" +
      "window.revision = 'C';\n" + payload.script,
  });
  const alert = view.getByRole("alert");
  if (scenario === "retry") {
    await answer("", {code: -32603, message: "node_unavailable: offline"});
    await view.getByRole("button", {name: "Retry reading"}).click();
    await page.waitForFunction(() => window.messages.filter(m => m.method === "resources/read").length === 2);
    await answer("<html>legacy</html>");
    await view.getByRole("button", {name: "Retry reading"}).click();
    await page.waitForFunction(() => window.messages.filter(m => m.method === "resources/read").length === 3);
  }
  if (scenario === "pagehide" || scenario === "module-hide") {
    if (scenario === "module-hide") {
      await answer(revision(html, {script: "window.pending = true;"}));
      await view.waitForFunction(() => window.pending);
    }
    await view.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pagehide")));
    await answer(latest);
    assert.equal(await view.locator("body").innerText(), "");
  } else if (scenario === "diagnostic" || scenario === "diagnostic-hide") {
    await checkDiagnostic(page, view, answer, html, scenario === "diagnostic-hide");
  } else if (scenario === "mount-error") {
    const baseStyle = await view.locator("style").textContent();
    const script = `
      document.getElementById("asterhand-panel-module").dispatchEvent(new CustomEvent("asterhand:panel-ready", {
        detail: {version: 1, mount() { window.triedMount = true; throw new Error("mount failed"); }},
      }));
    `;
    await answer(revision(html, {script}));
    assert.match(await alert.innerText(), /reopen/);
    assert.equal(await view.evaluate(() => window.triedMount), true);
    assert.deepEqual(await view.locator("style").allTextContents(), [baseStyle]);
    assert.equal(await view.locator("header").count(), 0);
  } else if (scenario === "teardown") {
    await page.evaluate(() => window.send({method: "ui/resource-teardown", id: 99}));
    await page.waitForFunction(() => window.messages.some(m => m.id === 99));
    await answer(latest);
    assert.match(await alert.innerText(), /disabled/);
  } else if (scenario === "mixed") {
    await answer(revision(html, {title: "mixed"}));
    assert.match(await alert.innerText(), /mismatch/);
  } else if (scenario === "denied") {
    await answer("", {code: -32603, message: "permission_denied: revoked"});
    assert.match(await alert.innerText(), /disabled/);
    assert.equal(await view.locator("button").count(), 0);
  } else if (["syntax", "throws", "timeout", "block"].includes(scenario)) {
    const script = {syntax: "let =", throws: "throw new Error('bad')", timeout: "window.pending = true;"}[scenario];
    await answer(script ? revision(html, {script}) : latest);
    if (scenario === "timeout") {
      await view.waitForFunction(() => window.pending);
      await view.evaluate(() => {
        const node = document.querySelector("#asterhand-panel-module");
        window.watchdog();
        node.dispatchEvent(new CustomEvent("asterhand:panel-ready", {detail: {version: 1, mount: () => window.late = true}}));
      });
      assert.equal(await view.evaluate(() => window.late), undefined);
    }
    assert.match(await alert.innerText(), /reopen/);
    if (scenario === "block") assert.ok((await view.evaluate(() => window.violations)).includes("enforce"));
    assert.equal(await view.locator("header").count(), 0);
  } else {
    await answer(latest);
    await page.waitForFunction(() => window.messages.some(m => m.method === "tools/call"));
    const header = view.locator('header[data-revision="C"]');
    assert.equal(await header.evaluate(el => getComputedStyle(el).getPropertyValue("--revision").trim()), "C");
    assert.equal(await view.evaluate(() => window.revision), "C");
    if (scenario === "report") await view.waitForFunction(() => window.violations.includes("report"));
    if (scenario === "nonce") assert.deepEqual(await view.evaluate(() => window.violations), []);
    await view.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pagehide", {persisted: true})));
    await page.evaluate(() => window.send({method: "ping", id: 90}));
    await page.waitForFunction(() => window.messages.some(m => m.id === 90));
    await view.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pagehide")));
    assert.equal(await header.count(), 0);
  }
  assert.equal(await view.evaluate(() => Boolean(window.watchdog || window.stale)), false);
  const messages = await page.evaluate(() => window.messages);
  assert.equal(messages.filter(m => m.method === "ui/initialize").length, 1);
  assert.equal(messages.filter(m => m.method === "ui/notifications/initialized").length, 1);
  assert.equal(messages.filter(m => m.method === "resources/read").length, scenario === "retry" ? 3 : 1);
  const calls = messages.filter(m => m.method === "tools/call");
  if (["nonce", "report", "retry"].includes(scenario)) assert.deepEqual(calls.map(m => m.params.name), ["panel_read"]);
  else assert.equal(calls.length, 0);
}

export async function checkPanelReload(browser, html) {
  for (const scenario of ["reopen", "nonce", "report", "block", "syntax", "throws", "timeout", "retry",
    "mount-error", "diagnostic", "diagnostic-hide", "teardown", "denied", "mixed", "pagehide", "module-hide"]) {
    const page = await browser.newPage();
    page.setDefaultTimeout(7000);
    try {
      await checkRevision(page, html, scenario);
    } catch (error) {
      console.error("Reload scenario:", scenario);
      console.error(await page.frames().at(-1).evaluate(() => [window.scriptEvents, window.violations, !!window.watchdog]));
      throw error;
    } finally {
      await page.close();
    }
  }
}
