import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {pathToFileURL} from "node:url";
import {checkPanelReload} from "./desktop-panel-reload-browser.mjs";
import {checkPanelBrand, checkPanelUXPolish, checkInlineRestore, checkIncrementalPreviewAndPaginatedScroll} from "./desktop-panel-ux-browser.mjs";

// Invoked by TestDesktopPanelBrowser. The real, assembled MCP resource runs in
// a sandboxed iframe. Each check builds an isolated fixture with zero shared
// global state or cross-scenario index coupling.
const html = readFileSync(0, "utf8");
const {chromium} = await import(pathToFileURL(process.env.ASTERHAND_PLAYWRIGHT_MODULE).href);
const browser = await chromium.launch({
  headless: true, chromiumSandbox: true, executablePath: process.env.ASTERHAND_BROWSER_EXECUTABLE,
});

function createPanelFixture(overrides = {}) {
  const fixtureState = {
    host: {id: "codex", name: "Codex", review_available: true},
    state: "running",
    preview: "正在检查输入",
    question: false,
    off: false,
    missing: false,
    denyWrite: false,
    activeB: false,
    reviewItems: [],
    writes: [],
    receipts: [],
    visibility: [],
    ...overrides,
  };

  const worker = (id, extra = {}) => ({
    worker: {
      worker_id: id,
      alias: id === "a" ? "架构审查" : "单元测试",
      workspace_root: "D:/Projects/Asterhand",
      harness_id: "antigravity",
      model: "gemini",
      reasoning_effort: "low",
      access_mode: "read_only",
      effective_approval_mode: "ask_human",
      supports_steer: true,
      ...extra,
    },
    summary: {turn_count: 2, turns_seconds: 45, wall_seconds: 50},
    latest: {
      worker_id: id,
      turn_id: id + "2",
      turn_seq: 2,
      prompt_preview: "检查审批流程",
      started_at: "2026-12-27T08:45:00Z",
      elapsed_seconds: 42,
      state: id === "a" ? fixtureState.state : (fixtureState.activeB ? "running" : "completed"),
    },
  });

  function read(args) {
    switch (args.action) {
      case "workers":
        return {host: fixtureState.host, workers: [worker("a"), worker("b")]};
      case "turns": {
        const entry = worker(args.worker_id);
        if (args.attention_only) return {turns: []};
        return args.before_turn_id
          ? {turns: [{...entry.latest, turn_id: args.worker_id + "1", state: "completed", turn_seq: 1}], has_more: false}
          : {turns: [entry.latest], has_more: true};
      }
      case "detail": {
        fixtureState.visibility.push({turn: args.turn_id, ids: args.visible_requests ?? []});
        const turn = {
          ...worker(args.turn_id[0]).latest,
          turn_id: args.turn_id,
          harness_id: "antigravity",
          latest_commentary_seq: 1,
          model: "actual-" + args.turn_id,
          reasoning_effort: args.turn_id === "b2" ? undefined : "high",
        };
        const activity = {
          commentaries: args.after_commentary_seq ? [] : [{seq: 1, item_id: "x", text: "**已检查配置**"}],
        };
        if (turn.state === "running") Object.assign(activity, {preview: fixtureState.preview, preview_id: "y"});
        if (turn.state === "completed") {
          turn.after_vcs = {vcs: "git", branch: "main", changed_files: ["main.go"], staged_count: 1, unstaged_count: 0, untracked_count: 0};
          turn.latest_commentary_seq = 2;
          if (args.after_commentary_seq === 1) activity.commentaries = [{seq: 2, item_id: "y", text: "另一条补充说明"}];
        }
        if (args.turn_id === "a2" && fixtureState.reviewItems.length) {
          return {turn, activity, interactions: fixtureState.reviewItems};
        }
        if (args.turn_id !== "a2" || !fixtureState.question) return {turn, activity};
        if (fixtureState.question === "other") {
          return {
            turn,
            activity,
            interactions: [{
              turn_id: "a2",
              request_id: "other",
              kind: "input",
              questions: [{id: "q1", question: "挑选检查项", multi_select: true, is_other: true, options: [{label: "输出"}]}],
            }],
          };
        }
        return {
          turn,
          activity,
          has_secret_input: true,
          interactions: [
            {
              turn_id: "a2",
              request_id: "r",
              kind: "input",
              questions: [
                {id: "targets", question: "检查哪些文件？", required: true, multi_select: true, options: [{label: "main.go"}, {label: "util.go"}]},
                {id: "reason", question: "检查理由", required: true},
              ],
            },
            {
              turn_id: "a2",
              request_id: "approve",
              kind: "approval",
              can_review: false,
              command: "go test ./...",
              reason: fixtureState.question === "updated" ? "检查最新改动" : "检查改动",
            },
          ],
        };
      }
      case "result":
        if (args.part === "prompt") return {text: "检查审批流程的所有分支", complete: true};
        if (args.cursor) return {text: " B\n~~~\n\n尾部结论", complete: true};
        return {
          text: "结果\n\n|文件|状态|\n|---|---|\n|a|通过|\n\n<img src=x onerror=alert(1)>\n\n~~~text\nA  ",
          complete: false,
          next_cursor: "next",
        };
      case "logs":
        if (args.before_seq) return {entries: [{seq: 1, kind: "read", summary: "读取设置"}]};
        if (!args.tail) {
          const answer = {seq: 5, kind: "item", phase: "final_answer", summary: "不应显示的结果摘要"};
          return {entries: fixtureState.state === "completed" && args.after_seq < 5 ? [answer] : [], has_more: false};
        }
        return {
          earlier_before_seq: 2,
          entries: [
            {seq: 2, item_id: "x", kind: "commentary", summary: "缩短的摘要"},
            {seq: 3, kind: "command", summary: "git diff", tool_status: "completed", exit_code: 0},
            ...(args.turn_id === "b2" ? [{seq: 4, kind: "commentary", item_id: "y", summary: "另一条摘要"}] : []),
          ],
        };
      case "receipt":
        fixtureState.receipts.push(args);
        return {status: "completed"};
      default:
        throw Error("Unexpected read " + args.action);
    }
  }

  function call({name, arguments: args}) {
    if (fixtureState.off) return {error: {code: "forbidden"}};
    assert.equal(args.workspace_id, undefined);
    if (fixtureState.missing && args.action === "receipt") return {error: {code: "operation_not_found"}};
    if (name === "panel_read") return {data: read(args)};
    assert.equal(name, "panel_action");
    assert.match(args.operation_id, /^\d{13}_[a-f0-9]{32}$/);
    fixtureState.writes.push(args);
    if (fixtureState.denyWrite) return {error: {code: "forbidden", message: "write disabled"}};
    if (args.action === "steer") return {error: {code: "result_unknown"}};
    if (args.action === "reply") {
      fixtureState.question = false;
      fixtureState.state = "running";
    }
    if (args.action === "cancel" && args.turn_id === "a2") fixtureState.state = "completed";
    if (args.action === "cancel" && args.turn_id === "b2") fixtureState.activeB = false;
    return {data: {turn_id: args.turn_id, status: "completed", state: fixtureState.state}};
  }

  return {state: fixtureState, worker, read, call};
}

async function assertNoPlaceholders(view) {
  const summary = await view.locator("body").evaluate(body => {
    const attrs = [...body.querySelectorAll("[title],[aria-label],[placeholder]")].flatMap(el => [
      el.getAttribute("title") || "",
      el.getAttribute("aria-label") || "",
      el.getAttribute("placeholder") || "",
    ]);
    return {title: document.title, text: body.innerText, attrs};
  });
  for (const text of [summary.title, summary.text, ...summary.attrs]) {
    assert.doesNotMatch(text, /\{(?:host|harness|worker|code)\}/, `unexpanded placeholder in: ${text}`);
  }
}

async function mountHost(page, {call, firstResult, displayMode} = {}) {
  const errors = [];
  page.setDefaultTimeout(5500);
  await page.clock.install();
  await page.addInitScript(() => {
    if (window !== window.top) Object.defineProperty(document, "hidden", {value: true, configurable: true});
  });
  page.on("pageerror", err => errors.push(err.message));
  await page.route("**/*", route => route.request().url() === "https://test.invalid/"
    ? route.fulfill({contentType: "text/html", body: '<!doctype html><iframe style="display:block;border:0;width:100%;height:100vh" sandbox="allow-scripts"></iframe><style>body{margin:0}</style>'})
    : route.abort());
  await page.exposeFunction("testCall", call);
  await page.goto("https://test.invalid/");
  await page.evaluate(({html, firstResult, displayMode}) => {
    const frame = document.querySelector("iframe");
    const post = payload => frame.contentWindow.postMessage({jsonrpc: "2.0", ...payload}, "*");
    window.toolResult = data => post({method: "ui/notifications/tool-result", params: {structuredContent: {data}}});
    window.notify = (change = null) => post(change
      ? {method: "ui/notifications/host-context-changed", params: change}
      : {method: "ui/notifications/tool-result", params: {}});
    window.reviews = [];
    window.sizes = [];
    window.listReads = 0;
    window.addEventListener("message", async event => {
      if (event.source !== frame.contentWindow) return;
      const {method, id, params} = event.data;
      if (method === "ui/initialize") post({id, result: {hostContext: {locale: "zh-CN", theme: "light", displayMode}}});
      if (method === "ui/notifications/size-changed") window.sizes.push(params);
      if (method === "ui/notifications/initialized") window.ready = true;
      if (method === "resources/read") {
        post({id, result: {contents: [{uri: params.uri, mimeType: "text/html;profile=mcp-app", text: html}]}});
      }
      if (method === "tools/call") {
        if (params.arguments.action === "workers") {
          window.listReads++;
          if (window.listReads === 1 && firstResult) window.toolResult(firstResult);
        }
        const reply = structuredContent => post({id, result: {structuredContent, isError: Boolean(structuredContent.error)}});
        if (params.name === "panel_review") {
          window.reviews.push({args: params.arguments, reply});
          return;
        }
        const result = await window.testCall(params);
        const read = params.arguments.action === "result" ? params.arguments.part : params.arguments.action;
        if (window.holdRead && read === window.holdRead) {
          window.holdRead = null;
          window.releaseRead = () => { window.releaseRead = null; reply(result); };
        } else reply(result);
      }
    });
    frame.srcdoc = html;
  }, {html, firstResult, displayMode});
  await page.waitForFunction(() => window.ready);
  assert.equal(await page.evaluate(() => window.listReads), 0);
  const view = page.frameLocator("iframe");
  await view.locator("body").evaluate(() => {
    delete document.hidden;
    document.dispatchEvent(new Event("visibilitychange"));
  });
  return {view, errors};
}

async function checkStaleDispatch(page) {
  const fx = createPanelFixture();
  const {view, errors} = await mountHost(page, {call: fx.call, firstResult: {worker_id: "b", turn_id: "b1"}});
  await view.locator("#workers").waitFor();
  assert.equal(await view.locator("#workers").inputValue(), "a");
  await view.getByText("actual-a2 · high").waitFor();
  await assertNoPlaceholders(view);
  assert.deepEqual(errors, []);
}

async function checkDispatchPaginationAndVisibility(page) {
  const fx = createPanelFixture();
  let ids = ["b", "a"];
  const {view, errors} = await mountHost(page, {
    firstResult: {worker_id: "a", turn_id: "a2"},
    call({name, arguments: args}) {
      assert.equal(name, "panel_read");
      if (args.action !== "workers") return {data: fx.read(args)};
      const start = args.cursor ? ids.indexOf(args.cursor) + 1 : 0;
      const workers = ids.slice(start, start + 1).map(id => fx.worker(id));
      return {data: {host: fx.state.host, workers, next_cursor: start + 1 < ids.length ? ids[start] : ""}};
    },
  });
  const select = view.locator("#workers");
  const idle = view.locator("#refresh:enabled");
  await select.waitFor();
  assert.equal(await select.inputValue(), "a");
  assert.match(await select.locator('option[value="b"]').textContent(), /新动态/);
  await view.locator("#draft").fill("请保留草稿");
  await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now() + 5000)));
  await idle.waitFor();

  ids = ["c", "e", "b", "a"];
  await page.clock.runFor(1000);
  await select.locator('option[value="c"]').waitFor({state: "attached"});
  assert.equal(await select.inputValue(), "a");
  assert.equal(await view.locator("#draft").inputValue(), "请保留草稿");
  await idle.waitFor();
  await select.selectOption("c");
  await view.getByText("actual-c2 · high").waitFor();

  // Hidden tab suspends polling and resumes automatically when shown again.
  await idle.waitFor();
  await view.locator("body").evaluate(() => {
    Object.defineProperty(document, "hidden", {value: true, configurable: true});
    document.dispatchEvent(new Event("visibilitychange"));
  });
  ids = ["d", "c", "b", "a"];
  const reads = await page.evaluate(() => window.listReads);
  await page.clock.fastForward(5000);
  assert.equal(await page.evaluate(() => window.listReads), reads);
  await view.locator("body").evaluate(() => {
    delete document.hidden;
    document.dispatchEvent(new Event("visibilitychange"));
  });
  await select.locator('option[value="d"]').waitFor({state: "attached"});
  assert.equal(await select.inputValue(), "c");
  assert.deepEqual(errors, []);
}

async function checkNextTurnScrollAndLogDrain(page) {
  const fx = createPanelFixture({state: "completed"});
  const turns = [fx.worker("a").latest];
  let startA5 = false;
  let a4Terminal = false;
  let a4TerminalForwardReads = 0;
  let failA4LogsOnce = true;
  const {view, errors} = await mountHost(page, {
    call({name, arguments: args}) {
      assert.equal(name, "panel_read");
      if (args.action === "workers") {
        // Switch at the directory read. A poll already reading a4 must not
        // encounter its held terminal answer before a5 is in the directory.
        if (startA5) {
          startA5 = false;
          a4Terminal = true;
          turns[0].state = "completed";
          fx.state.preview = "显示新一轮";
          turns.unshift({...fx.worker("a").latest, turn_id: "a5", turn_seq: 5});
        }
        return {data: {host: fx.state.host, workers: [{...fx.worker("a"), latest: turns[0]}]}};
      }
      if (args.action === "turns") return {data: {turns, has_more: false}};
      if (args.action === "result" && args.part === "answer") {
        return {data: {text: "检查结果  \n".repeat(30) + "完成 " + args.turn_id, complete: true}};
      }
      if (args.action === "logs" && args.turn_id === "a4" && !args.tail) {
        if (!a4Terminal) return {data: {entries: [], has_more: false}};
        a4TerminalForwardReads++;
        if (args.after_seq < 10) return {data: {entries: [{seq: 10, kind: "tool", summary: "a4 尾部日志页 1"}], has_more: true}};
        if (args.after_seq < 11) {
          if (failA4LogsOnce) {
            failA4LogsOnce = false;
            return {error: {code: "capacity", message: "busy"}};
          }
          return {data: {entries: [{seq: 11, kind: "tool", summary: "a4 尾部日志页 2"}], has_more: false}};
        }
        return {data: {entries: [], has_more: false}};
      }
      const data = fx.read(args);
      if (args.action === "detail") Object.assign(data.turn, turns.find(t => t.turn_id === args.turn_id));
      return {data};
    },
  });
  const scroll = view.locator("#scroll");
  const atEnd = () => scroll.evaluate(el => el.scrollHeight - el.clientHeight - el.scrollTop <= 1);
  const notify = () => page.evaluate(() => window.notify());
  await view.getByText(/完成 a2/).waitFor();
  assert.equal(await atEnd(), true);

  fx.state.state = "running";
  fx.state.preview = "下一轮开始";
  turns.unshift({...fx.worker("a").latest, turn_id: "a3", turn_seq: 3});
  await notify();
  await view.getByText(fx.state.preview).waitFor();
  assert.equal(await atEnd(), true, "a newly appended turn should follow the previous turn");

  fx.state.state = turns[0].state = "completed";
  await notify();
  await view.getByText(/完成 a3/).waitFor();
  assert.equal(await atEnd(), true, "follow the final answer");

  // Scroll up -> pauses following and shows Latest pill.
  await scroll.evaluate(el => { el.scrollTop = 0; });
  const latest = view.getByRole("button", {name: "回到最新"});
  await latest.waitFor();
  fx.state.state = "running";
  fx.state.preview = "上滚时的新任务";
  turns.unshift({...fx.worker("a").latest, turn_id: "a4", turn_seq: 4});
  await notify();
  await view.getByText(fx.state.preview).waitFor();
  assert.equal(await scroll.evaluate(el => el.scrollTop), 0);

  // Clicking Latest while logs are in flight resumes following for the arriving preview.
  fx.state.preview = "继续输出\n".repeat(30) + "点击后跟随";
  await page.evaluate(() => { window.holdRead = "logs"; window.notify(); });
  await page.waitForFunction(() => Boolean(window.releaseRead));
  await latest.click();
  assert.equal(await atEnd(), true);
  await latest.waitFor({state: "hidden"});
  await page.evaluate(() => window.releaseRead());
  await view.getByText(/点击后跟随/).waitFor();
  assert.equal(await atEnd(), true, "resume during a log read");

  // Previous turn finishes right as a5 starts; page 1 loads, page 2 hits a
  // transient capacity error, and the next refresh automatically resumes and
  // finishes draining the expanded older turn while keeping a5 in view.
  await page.evaluate(() => { window.holdRead = "answer"; });
  startA5 = true;
  await notify();
  await page.waitForFunction(() => Boolean(window.releaseRead));
  await view.locator('details.turn[data-turn="a5"]').getByText("显示新一轮").waitFor();
  // Let the current refresh settle while the older answer is still held.
  // Automatic polling must not clear the transient error before we inspect it.
  await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now() + 5000)));
  await view.locator("#refresh:enabled").waitFor();
  await page.evaluate(() => window.releaseRead());
  await view.getByText(/完成 a4/).waitFor();
  const a4 = view.locator('details.turn[data-turn="a4"]');
  await a4.getByText("a4 尾部日志页 1").waitFor({state: "attached"});
  await view.locator("#fault").waitFor();
  assert.equal(await a4.locator(".live").isVisible(), false, "answer retires preview even on log failure");
  assert.equal(await view.getByText("a4 尾部日志页 2").count(), 0);
  await notify();
  await a4.getByText("a4 尾部日志页 2").waitFor({state: "attached"});
  await view.locator("#fault").waitFor({state: "hidden"});
  assert.ok(a4TerminalForwardReads >= 3, "expected post-terminal drain to retry and complete after transient error");
  assert.equal(await atEnd(), true, "late previous answer and older-turn drain should keep the latest turn visible");
  await page.clock.resume();
  // Clicking an offscreen summary scrolls to the older turn and ends following.
  await a4.locator("details.tool-group").last().locator("summary").click();
  await a4.getByText("a4 尾部日志页 1").waitFor();
  await a4.getByText("a4 尾部日志页 2").waitFor();
  assert.deepEqual(errors, []);
}

async function checkRunningQuestionsAndReconcile(page) {
  const fx = createPanelFixture();
  const {view, errors} = await mountHost(page, {call: fx.call});
  await view.getByText("正在检查输入").waitFor();
  await view.getByText("已检查配置").waitFor();
  assert.equal(await view.getByText("缩短的摘要").count(), 0);
  const firstToolGroup = view.locator("details.tool-group").first();
  await firstToolGroup.waitFor();
  assert.equal(await firstToolGroup.evaluate(el => el.open), false);
  await firstToolGroup.locator("summary").click();
  await view.getByText(/退出码 0/).waitFor();
  await assertNoPlaceholders(view);

  // IME Enter does not submit.
  const draft = view.locator("#draft");
  await draft.fill("请关注本地模式");
  await draft.dispatchEvent("compositionstart");
  await draft.press("Enter");
  await draft.dispatchEvent("compositionend");
  assert.equal(fx.state.writes.length, 0);

  // Steer returns result_unknown -> reconciles via receipt on retry.
  await view.locator("#send").click();
  await view.locator("#retry").waitFor();
  await view.locator("#retry").click();
  await view.locator("#retry").waitFor({state: "hidden"});
  assert.equal(fx.state.writes.length, 1);
  assert.equal(fx.state.receipts[0].operation_id, fx.state.writes[0].operation_id);

  // Ordinary multi-question & single-question multi_select + is_other.
  fx.state.state = "waiting_input";
  fx.state.question = true;
  await page.evaluate(() => window.notify());
  const box = view.locator("#questions");
  await box.getByText(/需要人工输入保密信息/).waitFor();
  await box.locator(".primary").click();
  await box.getByText(/请先回答必填问题/).waitFor();
  await box.getByText("main.go").click();
  await box.getByText("util.go").click();
  await box.locator("textarea").fill("关联修改");
  await box.locator(".primary").click();
  await box.waitFor({state: "hidden"});
  assert.deepEqual(fx.state.writes.at(-1).answers, {targets: ["main.go", "util.go"], reason: ["关联修改"]});

  fx.state.question = "other";
  fx.state.state = "waiting_input";
  await page.evaluate(() => window.notify());
  await box.getByText("输出").waitFor();
  await box.getByText("输出").click();
  await box.locator("textarea").fill("内存占用");
  await box.locator(".primary").click();
  await box.waitFor({state: "hidden"});
  assert.deepEqual(fx.state.writes.at(-1).answers, {q1: ["输出", "内存占用"]});
  assert.equal(fx.state.writes.at(-1).text, "");

  // Missing receipt dismiss keeps draft intact.
  fx.state.missing = true;
  await draft.fill("核对前保留的草稿");
  await view.locator("#send").click();
  await view.locator("#retry").click();
  await view.getByText(/找不到原操作的回执/).waitFor();
  await view.locator("#dismiss").click();
  assert.equal(await draft.inputValue(), "核对前保留的草稿");
  fx.state.missing = false;

  // Cancel, paginated markdown result, locale switch without residual placeholders, and disable teardown.
  await view.locator("#stop").click();
  await view.locator(".result table").waitFor();
  assert.equal(await view.locator(".result img").count(), 0);
  await view.locator(".result > button").click();
  await view.getByText("尾部结论").waitFor();
  await page.evaluate(() => window.notify({theme: "dark", locale: "en-US"}));
  await view.locator("html[lang='en-US']").waitFor();
  await assertNoPlaceholders(view);
  fx.state.off = true;
  await page.evaluate(() => window.notify());
  await view.locator("body > .issue").waitFor();
  assert.equal(await view.locator("button, textarea, #turns").count(), 0);
  assert.deepEqual(errors, []);
}

async function checkReviewsAndUnsupportedCapabilities(page) {
  const fx = createPanelFixture({
    state: "waiting_approval",
    reviewItems: [
      {turn_id: "a2", request_id: "supported", kind: "approval", can_review: true, command: "go test supported"},
      {turn_id: "a2", request_id: "unsupported-target", kind: "approval", can_review: false, command: "go test unsupported"},
    ],
  });
  const {view, errors} = await mountHost(page, {call: fx.call});
  const box = view.locator("#questions");
  const reviewButtons = box.getByRole("button", {name: "在 Codex 中审批"});
  await reviewButtons.waitFor();
  assert.equal(await reviewButtons.count(), 1, "only can_review=true approvals get a native review button");
  await assertNoPlaceholders(view);

  // Visibility reporting must include only supported approval, never unsupported target approval.
  await reviewButtons.click();
  await page.waitForFunction(() => window.reviews.length === 1);
  assert.deepEqual(await page.evaluate(() => window.reviews[0].args), {turn_id: "a2", request_id: "supported", locale: "zh-CN"});
  await page.evaluate(() => window.notify());
  await box.getByText(/等待 Codex 表单提交/).waitFor();
  assert.deepEqual(fx.state.visibility.at(-1), {turn: "a2", ids: ["supported"]});

  // Switch locale to en-US while waiting -> no placeholder leak.
  await page.evaluate(() => window.notify({locale: "en-US"}));
  await view.locator("html[lang='en-US']").waitFor();
  await box.getByText(/Waiting for the Codex form/).waitFor();
  await assertNoPlaceholders(view);

  await page.evaluate(() => window.reviews[0].reply({data: {status: "allow_once"}}));
  fx.state.reviewItems = [];
  fx.state.state = "running";
  await page.evaluate(() => window.notify());
  await box.waitFor({state: "hidden"});
  await view.getByText("Allowed once").waitFor();
  assert.deepEqual(errors, []);
}

async function checkIframeVisibilityAndStaleRead(page) {
  const fx = createPanelFixture({
    state: "waiting_approval",
    reviewItems: [
      {turn_id: "a2", request_id: "first", kind: "approval", can_review: true, command: "go test first", reason: "初始可见"},
      {turn_id: "a2", request_id: "text", kind: "input", summary: "审批前的问题"},
    ],
  });
  const {view, errors} = await mountHost(page, {call: fx.call});
  const box = view.locator("#questions");
  const idle = view.locator("#refresh:enabled");
  await box.getByText("初始可见").waitFor();
  await idle.waitFor({state: "attached"});
  // The first detail response renders the cards; the next refresh reports them as visible.
  fx.state.reviewItems[0].reason = "首次渲染后确认可见";
  await page.evaluate(() => window.notify());
  await box.getByText(/首次渲染后确认可见/).waitFor({state: "attached"});
  await idle.waitFor({state: "attached"});
  assert.deepEqual(fx.state.visibility.at(-1), {turn: "a2", ids: ["first", "text"]});

  // Host hides the iframe (display:none) while document.hidden remains false.
  fx.state.reviewItems[0].reason = "侧栏已收起";
  await page.evaluate(async () => {
    document.querySelector("iframe").style.display = "none";
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
  });
  await page.evaluate(() => window.notify());
  await box.getByText(/侧栏已收起/).waitFor({state: "attached"});
  assert.deepEqual(fx.state.visibility.at(-1), {turn: "a2", ids: []});
  await idle.waitFor({state: "attached"});
  const readsWhileHidden = await page.evaluate(() => window.listReads);
  await page.clock.runFor(5000);
  assert.equal(await page.evaluate(() => window.listReads), readsWhileHidden);

  // Hold a detail read while hidden, restore the iframe, then release the stale
  // response and confirm automatic refetch without notification or click.
  await page.evaluate(() => { window.holdRead = "detail"; window.notify(); });
  await page.waitForFunction(() => Boolean(window.releaseRead));
  fx.state.reviewItems[0].reason = "侧栏重新显示";
  await page.evaluate(async () => {
    document.querySelector("iframe").style.display = "block";
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
  });
  await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now() + 5000)));
  await page.evaluate(() => window.releaseRead());
  await idle.waitFor({state: "attached"});
  await page.clock.runFor(50);
  await box.getByText(/侧栏重新显示/).waitFor({state: "attached"});
  assert.deepEqual(fx.state.visibility.at(-1), {turn: "a2", ids: ["first", "text"]});
  await page.clock.resume();
  assert.deepEqual(errors, []);
}

async function checkReviewFailureAndStaleReply(page) {
  const makeApproval = request_id => ({
    turn_id: "a2", request_id, kind: "approval", can_review: true, command: "go test " + request_id,
  });
  const fx = createPanelFixture({
    state: "waiting_approval",
    reviewItems: [
      makeApproval("first"),
      {turn_id: "a2", request_id: "text", kind: "input", summary: "审批前的问题"},
    ],
  });
  const {view, errors} = await mountHost(page, {call: fx.call});
  const box = view.locator("#questions");
  const button = box.getByRole("button", {name: "在 Codex 中审批"});
  const openReview = async (btn, request_id, locale = "zh-CN") => {
    const count = await page.evaluate(() => window.reviews.length);
    await btn.click();
    await page.waitForFunction(n => window.reviews.length > n, count);
    assert.deepEqual(await page.evaluate(() => window.reviews.at(-1).args), {turn_id: "a2", request_id, locale});
  };

  await box.getByText("审批前的问题").waitFor();
  await box.locator("textarea").fill("保留答案");
  await openReview(button, "first");
  await page.evaluate(() => window.reviews[0].reply({data: {status: "pending"}}));
  await box.getByText(/未提交审批/).waitFor();
  assert.equal(await box.locator("textarea").inputValue(), "保留答案");

  // Native approval error clears visibility reporting so the fallback popup triggers.
  await openReview(button, "first");
  await page.evaluate(() => window.reviews[1].reply({error: {code: "forbidden"}}));
  await box.getByText(/请核对原请求的最新状态/).waitFor();
  assert.equal(await view.locator("#retry").isVisible(), false);
  const afterFailure = fx.state.visibility.length;
  fx.state.reviewItems = [makeApproval("first")];
  await page.evaluate(() => window.notify());
  await box.locator("textarea").waitFor({state: "hidden"});
  assert.ok(fx.state.visibility.slice(afterFailure).some(read => read.turn === "a2" && !read.ids.includes("first")));

  // Web handled "old" and "new" arrives while "old" RPC is still in flight.
  fx.state.reviewItems = [makeApproval("old")];
  await page.evaluate(() => window.notify());
  await openReview(button, "old");
  const beforeSwitch = fx.state.visibility.length;
  await view.locator("#workers").selectOption("b");
  await view.getByText("actual-b2", {exact: true}).waitFor();
  await view.locator("#workers").selectOption("a");
  await box.getByText(/等待 Codex 表单提交/).waitFor();
  assert.ok(fx.state.visibility.slice(beforeSwitch).some(read => read.turn === "a2" && !read.ids.length));

  fx.state.reviewItems = [makeApproval("new")];
  await page.evaluate(() => window.notify());
  await box.getByText("go test new").waitFor();
  assert.equal(await button.isEnabled(), true);
  await page.evaluate(() => {
    window.reviews[2].reply({error: {code: "request_expired"}});
    window.notify({locale: "en-US"});
  });
  await view.locator("html[lang='en-US']").waitFor();
  assert.equal(await box.getByRole("status").count(), 0);
  await openReview(box.getByRole("button"), "new", "en-US");
  await page.evaluate(() => window.notify({locale: "zh-CN"}));
  await box.getByText(/等待 Codex 表单提交/).waitFor();
  assert.equal(await view.getByText(/请核对原请求的最新状态/).isVisible(), false);

  // Polling observes completion before the RPC reply arrives.
  fx.state.reviewItems = [];
  fx.state.state = "running";
  await page.evaluate(() => window.notify());
  await box.waitFor({state: "hidden"});
  await page.evaluate(() => window.reviews[3].reply({data: {status: "deny"}}));
  await view.getByText("已拒绝本次操作").waitFor();

  // Late RPC reply for worker a must not leak onto newly selected worker b.
  fx.state.state = "waiting_approval";
  fx.state.reviewItems = [makeApproval("away")];
  await page.evaluate(() => window.notify());
  await openReview(button, "away");
  await view.locator("#workers").selectOption("b");
  await view.getByText("actual-b2", {exact: true}).waitFor();
  fx.state.reviewItems = [];
  fx.state.state = "running";
  await page.evaluate(() => {
    window.reviews[4].reply({data: {status: "allow_once"}});
    window.notify({theme: "dark"});
  });
  await view.locator("html[style*='dark']").waitFor();
  assert.equal(await view.getByText("已允许本次操作").isVisible(), false);
  assert.deepEqual(errors, []);
}

async function checkMissingReceiptSwitchAndDraftEnter(page) {
  const fx = createPanelFixture({activeB: true, missing: true});
  const {view, errors} = await mountHost(page, {call: fx.call});
  const draft = view.locator("#draft");
  await view.getByText("正在检查输入").waitFor();

  // Lost reply on worker a stays isolated while stopping worker b, and survives switch back.
  await draft.fill("核对前保留的草稿");
  await view.locator("#send").click();
  await view.locator("#retry").click();
  await view.getByText(/找不到原操作的回执/).waitFor();
  await view.locator("#workers").selectOption("b");
  await view.getByText("actual-b2", {exact: true}).waitFor();
  await view.locator("#stop").click();
  await view.locator(".result table").waitFor();
  assert.equal(fx.state.writes.at(-1).turn_id, "b2");
  await view.locator("#workers").selectOption("a");
  await view.getByText("actual-a2 · high").waitFor();
  assert.equal(await view.locator("#send").isDisabled(), true);
  await view.locator("#dismiss").click();
  assert.equal(await draft.inputValue(), "核对前保留的草稿");
  assert.equal(await view.locator("#send").isDisabled(), false);
  fx.state.missing = false;

  // Draft composed during running crosses into completed; Enter must focus #send instead of auto-sending.
  await draft.fill("继续看这里");
  await view.locator("#stop").click();
  await view.locator(".result table").waitFor();
  const writesBeforeEnter = fx.state.writes.length;
  await draft.fill("继续看这里，再看看目录");
  await draft.press("Enter");
  assert.equal(await view.locator("#send").evaluate(el => document.activeElement === el), true);
  assert.equal(fx.state.writes.length, writesBeforeEnter);

  fx.state.denyWrite = true;
  await view.locator("#send").click();
  await view.getByText("write disabled").waitFor();
  assert.equal(await draft.inputValue(), "继续看这里，再看看目录");
  fx.state.denyWrite = false;
  await view.locator("#send").click();
  await view.locator("#message").getByText("已发送").waitFor();
  assert.equal(fx.state.writes.at(-1).action, "send");
  assert.equal(new Set(fx.state.writes.map(w => w.operation_id)).size, fx.state.writes.length);
  assert.deepEqual(errors, []);
}

async function checkNoSteerWorker(page) {
  const fx = createPanelFixture({state: "running"});
  const origWorker = fx.worker;
  const {view, errors} = await mountHost(page, {
    call({name, arguments: args}) {
      if (name === "panel_read" && args.action === "workers") {
        return {data: {host: fx.state.host, workers: [origWorker("a", {harness_id: "deepseek-harness", supports_steer: false})]}};
      }
      return fx.call({name, arguments: args});
    },
  });
  await view.locator("#no-steer").waitFor();
  assert.equal(await view.locator("#draft").isVisible(), false);
  assert.equal(await view.locator("#stop").isVisible(), true);
  assert.match(await view.locator("#no-steer").textContent(), /DeepSeek/);
  await assertNoPlaceholders(view);
  assert.deepEqual(errors, []);
}

async function checkAntigravityStylesApprovalScopeFaultAndLiveDedup(page) {
  let state = "running";
  let answerItemIDs = [];
  let faultOnce = false;
  const logs = [
    {seq: 1, kind: "reasoning", item_id: "r1", summary: "secret thought"},
    {seq: 2, kind: "commentary", item_id: "m-live", summary: "Draft candidate text"},
  ];
  let interactions = [
    {
      turn_id: "c1",
      request_id: "perm-1",
      kind: "approval",
      tool_name: "permissions",
      can_review: false,
      summary: "Grant folder & network",
      workdir: "F:\\Asterhand\\sub",
      write_paths: ["F:\\out"],
      read_paths: ["F:\\docs"],
      network_requested: true,
    },
    {
      turn_id: "c1",
      request_id: "perm-trunc",
      kind: "approval",
      tool_name: "permissions",
      can_review: false,
      details_truncated: true,
      summary: "Oversized scope",
    },
    {
      turn_id: "c1",
      request_id: "q-1",
      kind: "input",
      summary: "Pick one",
      questions: [{id: "q1", question: "Pick one", required: true}],
    },
  ];
  const agHost = {id: "antigravity", name: "Antigravity", review_available: false};
  const {view, errors} = await mountHost(page, {
    call({name, arguments: args}) {
      if (faultOnce) {
        return {error: {code: "thread_required", message_key: "err.desktop_panel.thread_required", message: "fallback"}};
      }
      if (name === "panel_read" && args.action === "workers") {
        return {
          data: {
            host: agHost,
            workers: [{
              worker: {worker_id: "w1", alias: "codex-rev", workspace_root: "F:\\Asterhand", harness_id: "codex", access_mode: "workspace_write", state: state === "completed" ? "idle" : "running", supports_steer: true},
              summary: {turn_count: 1, turns_seconds: 5, wall_seconds: 5, attention_count: 0},
              latest: {turn_id: "c1", turn_seq: 1, state, prompt_preview: "Audit", started_at: "2026-12-28T00:00:00Z", elapsed_seconds: 5},
            }],
            next_cursor: "",
          },
        };
      }
      if (name === "panel_read" && args.action === "turns") {
        return {data: {turns: [{turn_id: "c1", turn_seq: 1, state, prompt_preview: "Audit", started_at: "2026-12-28T00:00:00Z", elapsed_seconds: 5}], has_more: false}};
      }
      if (name === "panel_read" && args.action === "detail") {
        return {
          data: {
            turn: {turn_id: "c1", worker_id: "w1", harness_id: "codex", turn_seq: 1, state, answer_item_ids: answerItemIDs, started_at: "2026-12-28T00:00:00Z"},
            activity: {commentaries: []},
            interactions: state === "completed" ? [] : interactions,
          },
        };
      }
      if (name === "panel_read" && args.action === "logs") {
        const after = Number(args.after_seq || 0);
        return {data: {entries: logs.filter(e => e.seq > after), has_more: false, earlier_before_seq: 0}};
      }
      if (name === "panel_read" && args.action === "result") {
        return {data: {text: args.part === "prompt" ? "Audit prompt" : "Draft candidate text", complete: true}};
      }
      return {data: {status: "completed"}};
    },
  });

  // 1. Live candidate m-live renders while running, reasoning stays hidden, and approval scope + truncation hint render cleanly without host review buttons.
  await view.getByText("Draft candidate text").waitFor();
  assert.equal(await view.getByText("secret thought").count(), 0);
  const qBox = view.locator("#questions");
  await qBox.getByText(/工作目录：F:\\Asterhand\\sub/).waitFor();
  await qBox.getByText(/写入路径：F:\\out/).waitFor();
  await qBox.getByText(/读取路径：F:\\docs/).waitFor();
  await qBox.getByText(/请求开启网络访问/).waitFor();
  await qBox.getByText(/Asterhand Web「编程协作者」页面/).waitFor();
  assert.equal(await qBox.getByRole("button", {name: /审批|Approve in/}).count(), 0);

  // 2. Host styles.variables: theme-only update applies whitelisted vars & --font-mono, ignores disallowed vars, cleans stale vars on swap, and preserves palette on locale-only change.
  await page.evaluate(() => window.notify({
    theme: "dark",
    styles: {
      variables: {
        "--color-background-primary": "#111213",
        "--color-text-primary": "#f5f6f7",
        "--font-mono": "JetBrains Mono, monospace",
        "--not-allowed": "red",
        "--color-border-primary": "1px; background: url(evil)",
      },
    },
  }));
  const styleCheck1 = await view.locator("html").evaluate(el => ({
    bg: el.style.getPropertyValue("--color-background-primary"),
    fg: el.style.getPropertyValue("--color-text-primary"),
    mono: el.style.getPropertyValue("--font-mono"),
    bad: el.style.getPropertyValue("--not-allowed"),
    injected: el.style.getPropertyValue("--color-border-primary"),
    scheme: el.style.colorScheme,
  }));
  assert.equal(styleCheck1.bg, "#111213");
  assert.equal(styleCheck1.fg, "#f5f6f7");
  assert.equal(styleCheck1.mono, "JetBrains Mono, monospace");
  assert.equal(styleCheck1.bad, "");
  assert.equal(styleCheck1.injected, "");
  assert.equal(styleCheck1.scheme, "dark");

  // Theme swap removes stale --color-text-primary while applying new --color-background-primary.
  await page.evaluate(() => window.notify({
    theme: "light",
    styles: {variables: {"--color-background-primary": "#fafafa"}},
  }));
  const styleCheck2 = await view.locator("html").evaluate(el => ({
    bg: el.style.getPropertyValue("--color-background-primary"),
    fg: el.style.getPropertyValue("--color-text-primary"),
    scheme: el.style.colorScheme,
  }));
  assert.equal(styleCheck2.bg, "#fafafa");
  assert.equal(styleCheck2.fg, "");
  assert.equal(styleCheck2.scheme, "light");

  // 3. Question validation message re-translates in place on locale-only update while preserving host palette.
  await qBox.locator(".primary").click();
  await qBox.getByText(/请至少回答一个问题|请先回答必填问题/).waitFor();
  await page.evaluate(() => window.notify({locale: "en-US"}));
  await view.locator("html[lang='en-US']").waitFor();
  await qBox.getByText(/Answer at least one question|Answer the required questions first/).waitFor();
  assert.equal(await view.locator("html").evaluate(el => el.style.getPropertyValue("--color-background-primary")), "#fafafa");
  await assertNoPlaceholders(view);

  // 4. Live turn completes with answer_item_ids=["m-live"] -> prunes duplicate log row, renders answer once in .result, no false gap.
  state = "completed";
  answerItemIDs = ["m-live"];
  interactions = [];
  await page.evaluate(() => window.notify());
  await view.locator(".result").getByText("Draft candidate text").waitFor();
  assert.equal(await view.locator(".events").getByText("Draft candidate text").count(), 0);
  assert.equal(await view.locator(".events p.muted").isVisible(), false);

  // 5. Visible thread_required fault re-translates immediately on locale switch.
  faultOnce = true;
  await page.evaluate(() => window.notify());
  await view.locator("#fault").getByText(/originating local conversation/).waitFor();
  await page.evaluate(() => window.notify({locale: "zh-CN"}));
  await view.locator("#fault").getByText(/原本地对话/).waitFor();
  assert.deepEqual(errors, []);
}

try {
  await checkPanelReload(browser, html);
  for (const check of [
    checkStaleDispatch,
    page => checkPanelBrand(page, mountHost, createPanelFixture()),
    page => checkInlineRestore(page, mountHost, createPanelFixture()),
    checkDispatchPaginationAndVisibility,
    checkNextTurnScrollAndLogDrain,
    checkRunningQuestionsAndReconcile,
    checkReviewsAndUnsupportedCapabilities,
    checkIframeVisibilityAndStaleRead,
    checkReviewFailureAndStaleReply,
    checkMissingReceiptSwitchAndDraftEnter,
    checkNoSteerWorker,
    checkAntigravityStylesApprovalScopeFaultAndLiveDedup,
    page => checkPanelUXPolish(page, mountHost),
    page => checkIncrementalPreviewAndPaginatedScroll(page, mountHost),
  ]) {
    const page = await browser.newPage({viewport: {width: 390, height: 680}});
    try {
      await check(page);
    } catch (err) {
      const body = await page.frameLocator("iframe").locator("body").innerText().catch(() => "");
      console.error(check.name, body.slice(0, 400));
      throw err;
    } finally {
      await page.close();
    }
  }
} finally {
  await browser.close();
}
