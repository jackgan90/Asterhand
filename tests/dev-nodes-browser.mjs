// Invoked only by scripts/test-dev-nodes.ps1 -Browser. All three tabs use the same
// empty browser profile; no credentials or private login links go into argv.
import assert from "node:assert/strict";
import {mkdir, readFile} from "node:fs/promises";
import path from "node:path";
import {fileURLToPath, pathToFileURL} from "node:url";

const group = process.argv[2];
if (!/^test-[a-f0-9]{12}$/.test(group)) throw Error("A disposable test group is required");
const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const root = path.join(repo, "out", "dev-nodes", group);
const output = path.join(repo, "output", "playwright", group);
const modulePath = process.env.ASTERHAND_PLAYWRIGHT_MODULE;
const executablePath = process.env.ASTERHAND_BROWSER_EXECUTABLE;
if (!modulePath || !executablePath) throw Error("Set ASTERHAND_PLAYWRIGHT_MODULE and ASTERHAND_BROWSER_EXECUTABLE first");
const {chromium} = await import(pathToFileURL(modulePath).href);
const browser = await chromium.launch({executablePath, headless:true, chromiumSandbox:true});
const context = await browser.newContext({locale:"zh-CN", viewport:{width:1200, height:760}});
const pageErrors = [];
context.setDefaultTimeout(12000);

async function login(name) {
  const home = path.join(root, name, "home");
  const metadata = JSON.parse(await readFile(path.join(home, "runtime.json"), "utf8"));
  assert.equal(metadata.development, name);
  assert.match(metadata.address, /^127\.0\.0\.1:\d+$/);
  const page = await context.newPage();
  page.on("pageerror", error => pageErrors.push(error.name));
  await page.goto("http://" + metadata.address);
  await page.locator("#login-form input").fill(await readFile(path.join(home, "web-login.token"), "utf8"));
  await page.locator("#login-form button").click();
  await page.locator("#workspace").waitFor();
  assert.equal(await page.locator("#node-title").innerText(), "Asterhand Dev " + name);
  assert.equal(await page.locator("#network-switch").isVisible(), false);
  return page;
}

async function requestGroup(page) {
  await page.locator("#group-open").click();
  await page.locator("#group-candidates button").click();
  await page.locator("#group-wait").waitFor();
  await page.locator('[data-close="group-dialog"]').click();
  await page.locator("#group-cancel").waitFor();
}

async function confirmChange(page, endpoint) {
  const dialog = page.locator("dialog.management-confirm[open]");
  const [response] = await Promise.all([
    page.waitForResponse(r => r.url().endsWith(endpoint) && r.request().method() === "POST"),
    dialog.locator('button[data-choice="confirm"]').click(),
  ]);
  assert.equal(response.status(), 200, endpoint);
}

async function leave(page) {
  await page.locator("#nodes button").first().click();
  await page.locator("#group-leave").click();
  await confirmChange(page, "/api/group/leave");
  await page.locator("#group-open").waitFor();
}

async function checkThemes(page) {
  for (const locale of ["en-US", "zh-CN"]) {
    await page.locator("#settings-open").click();
    await page.locator('[data-tab-target="general"]').click();
    await page.locator("#settings-locale").selectOption(locale);
    await page.locator('html[lang="' + locale + '"]').waitFor();
    await page.locator("#settings-close").click();
    await page.locator('html[lang="' + locale + '"]').waitFor();
    for (const theme of ["star", "frost"]) {
      await page.locator("#settings-open").click();
      await page.locator(".theme-card." + theme).click();
      await page.locator('html[data-theme="' + theme + '"]').waitFor();
      await page.locator("#settings-close").click();
      await page.locator("#group-edit").waitFor();
      assert.ok(await page.locator("body").evaluate(body => body.scrollWidth <= innerWidth));
      await page.screenshot({path:path.join(output, locale + "-" + theme + ".png"), fullPage:true});
    }
  }
}

async function revoke(page) {
  await page.locator("#peer-revoke").waitFor();
  await page.locator("#peer-revoke").click();
  await confirmChange(page, "/api/group/remove");
  await page.locator("#peer-permissions").waitFor({state:"hidden"});
}

async function openWorkers(page) {
  await page.locator("#settings-open").click();
  await page.locator("#settings-name").waitFor();
  const locale = page.locator("#settings-locale");
  if (await locale.inputValue() !== "zh-CN") {
    const changed = page.waitForResponse(response => response.url().endsWith("/api/desktop/locale") && response.request().method() === "POST");
    await locale.selectOption("zh-CN");
    assert.equal((await changed).status(), 200);
  }
  await page.locator('html[lang="zh-CN"]').waitFor();
  assert.equal(await page.locator('[data-tab-target="hotkey"]').isVisible(), false);
  await page.locator('[data-tab-target="harnesses"]').click();
  const card = page.locator('.harness-card[data-harness="codex"]');
  await card.waitFor();
  assert.equal(await page.locator('#harnesses-list input[name="general_tools_enabled"], #harnesses-list input[name="collab_caller_enabled"]').count(), 0);
  return {
    worker:card.locator('input[name="collab_worker_enabled"]'),
    write:card.locator('input[name="allow_workspace_write"]'),
  };
}

async function testWorkers(a, b) {
  const [first, second] = await Promise.all([openWorkers(a), openWorkers(b)]);
  const policy = page => page.waitForResponse(response => response.url().endsWith("/api/harnesses/policy"));
  // Both pages have loaded the original "off" state. Only one server may
  // commit without confirmation, even when both switches are clicked at once.
  const results = await Promise.all([policy(a), policy(b), first.worker.click(), second.worker.click()]);
  const statuses = results.slice(0, 2).map(r => r.status());
  assert.deepEqual([...statuses].sort(), [200, 409]);
  const [page, controls, owner, ownerName] = statuses[0] === 409 ? [a, first, second, "B"] : [b, second, first, "A"];
  await page.locator("#harness-confirm").waitFor();
  const title = await page.locator("#harness-confirm-title").innerText();
  assert.ok(title.includes("测试节点 " + ownerName) && title.includes("Codex"));
  assert.equal(await page.locator("#harness-confirm-cancel:focus").count(), 1);
  await page.screenshot({path:path.join(output, "worker-confirm.png"), animations:"disabled"});
  await page.locator("#harness-confirm-cancel").click();
  await controls.worker.and(page.locator(":enabled")).waitFor();
  assert.equal(await controls.worker.isChecked(), false);
  assert.equal(await controls.write.isVisible(), false);
  await controls.worker.click();
  await page.locator("#harness-confirm").waitFor();
  const [result] = await Promise.all([policy(page), page.locator("#harness-confirm-enable").click()]);
  assert.equal(result.status(), 200);
  await controls.write.waitFor();
  assert.equal(await controls.worker.isChecked(), true);
  assert.equal(await controls.write.isChecked(), false);
  const [saved] = await Promise.all([policy(page), controls.write.click()]);
  assert.equal(saved.status(), 200);
  assert.equal(await controls.write.isChecked(), true);
  assert.equal(await owner.write.isChecked(), false);
  for (const p of [a, b]) await p.locator("#settings-close").click();
}

try {
  await mkdir(output, {recursive:true});
  const a = await login("A");
  const b = await login("B");
  const c = await login("C");
  await a.reload();
  await a.locator("#workspace").waitFor();
  assert.equal((await context.cookies()).filter(item => item.name.startsWith("asterhand_session_")).length, 3);
  await a.screenshot({path:path.join(output, "home.png")});
  await a.locator("#settings-open").click();
  await a.locator("#settings-name").waitFor();
  assert.equal(await a.locator('[data-tab-target="hotkey"]').isVisible(), false);
  assert.equal(await a.locator('[data-tab-target="harnesses"]').isVisible(), true);
  const theme = a.waitForResponse(response => response.url().endsWith("/api/desktop/settings") && response.request().method() === "POST");
  await a.locator(".theme-card.frost").click();
  assert.equal((await theme).status(), 200);
  await a.locator('html[data-theme="frost"]').waitFor();
  await a.reload();
  await a.locator("#workspace").waitFor();
  assert.equal(await a.locator("html").getAttribute("data-theme"), "frost");
  assert.equal(await b.locator("html").getAttribute("data-theme"), "star");
  await testWorkers(a, b);
  await a.locator("#group-open").click();
  await a.locator("#group-new-name").fill("Studio");
  await a.locator("#group-create").click();
  await a.locator("#group-edit").waitFor();
  await checkThemes(a);
  await requestGroup(b);
  await a.locator("#group-requests button").first().click();
  await b.locator("#group-edit").waitFor();
  await requestGroup(c);
  await b.locator("#group-requests").waitFor();
  await c.locator("#group-cancel").click();
  await b.locator("#group-requests").waitFor({state:"hidden"});
  await requestGroup(c);
  await b.locator("#group-requests button").first().click();
  await c.locator("#group-edit").waitFor();
  for (const page of [a, b, c]) await page.locator("#nodes button").nth(2).waitFor();
  await leave(c);
  for (const page of [a, b]) {
    await page.locator("#nodes button").nth(2).waitFor({state:"detached"});
    await page.locator("#nodes button").nth(1).click();
    await page.locator("#peer-access").waitFor();
    assert.equal(await page.locator("#peer-access").inputValue(), "chat");
    assert.equal(await page.locator("#peer-approval-row").isVisible(), false);
  }
  await a.locator("#peer-remote-access").waitFor();
  const beforeGrant = await a.locator("#peer-remote-access").innerText();
  assert.ok(beforeGrant.length > 0);
  await b.setViewportSize({width:390, height:820});
  assert.equal(await b.locator("body").evaluate(body => body.scrollWidth <= window.innerWidth), true);
  await b.screenshot({path:path.join(output, "paired-mobile.png"), fullPage:true});
  await b.locator("#peer-access").selectOption("execute");
  await confirmChange(b, "/api/peers");
  await b.locator("#peer-access:not(:disabled)").waitFor();
  assert.equal(await b.locator("#peer-access").inputValue(), "execute");
  const approval = b.locator("#peer-approve");
  await approval.waitFor();
  assert.equal(await approval.isChecked(), true, "new grant on B permits approval from A");
  assert.equal(await b.locator("body").evaluate(body => body.scrollWidth <= window.innerWidth), true);
  const [save] = await Promise.all([
    b.waitForResponse(r => r.url().endsWith("/api/peers") && r.request().method() === "POST"),
    approval.uncheck(),
  ]);
  assert.equal(save.status(), 200);
  await b.reload();
  await b.locator("#nodes button").nth(1).click();
  await approval.waitFor();
  assert.equal(await approval.isChecked(), false, "refresh must not re-enable remote approval");
  assert.equal(await b.locator("#peer-access").inputValue(), "execute");
  await a.reload();
  await a.locator("#nodes button").nth(1).click();
  assert.equal(await a.locator("#peer-access").inputValue(), "chat");
  await a.locator("#peer-remote-access").waitFor();
  assert.notEqual(await a.locator("#peer-remote-access").innerText(), beforeGrant);
  await revoke(b);
  await a.locator("#group-open").waitFor();
  await leave(b);
  assert.deepEqual(pageErrors, []);
  console.log("PASS: same browser profile, worker conflicts, independent writes, three-node groups, directional approval defaults, opt-out and revoke");
} finally {
  await browser.close();
}
