import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {pathToFileURL} from "node:url";

// Invoked by TestCodexPanelBrowser. The real, assembled MCP resource runs in a
// sandboxed iframe. Only the Codex host and its tool transport are simulated.
const html = readFileSync(0, "utf8");
const {chromium} = await import(pathToFileURL(process.env.ASTERHAND_PLAYWRIGHT_MODULE).href);
const browser = await chromium.launch({
  headless: true, chromiumSandbox: true, executablePath: process.env.ASTERHAND_BROWSER_EXECUTABLE,
});
const errors = [], writes = [], receipts = [], visibility = [];
let state = "running", preview = "正在检查输入", question = false, off = false;
let missing = false, denyWrite = false, activeB = false;
let reviewItems = [];
const fixture = id => ({
  worker: {worker_id: id, alias: id === "a" ? "架构审查" : "单元测试", workspace_root: "D:/Projects/Asterhand",
    model: "gemini", reasoning_effort: "low", access_mode: "read_only", effective_approval_mode: "ask_human"},
  summary: {turn_count: 2, turns_seconds: 45, wall_seconds: 50},
  latest: {worker_id: id, turn_id: id + "2", turn_seq: 2, prompt_preview: "检查审批流程", started_at: "2026-12-27T08:45:00Z",
    elapsed_seconds: 42, state: id === "a" ? state : activeB ? "running" : "completed"},
});

function read(args) {
  switch (args.action) {
    case "workers": return {workers: [fixture("a"), fixture("b")]};
    case "turns": {
      const entry = fixture(args.worker_id);
      if (args.attention_only) return {turns: []};
      return args.before_turn_id ? {turns: [{...entry.latest, turn_id: args.worker_id + "1", state: "completed", turn_seq: 1}]} :
        {turns: [entry.latest], has_more: true};
    }
    case "detail": {
      visibility.push({turn: args.turn_id, ids: args.visible_requests ?? []});
      const turn = {...fixture(args.turn_id[0]).latest, turn_id: args.turn_id, latest_commentary_seq: 1,
        model: "actual-" + args.turn_id, reasoning_effort: args.turn_id === "b2" ? undefined : "high"};
      const activity = {commentaries: args.after_commentary_seq ? [] :
        [{seq: 1, item_id: "x", text: "**已检查配置**"}]};
      if (turn.state === "running") Object.assign(activity, {preview, preview_id: "y"});
      if (turn.state === "completed") {
        turn.after_vcs = {vcs: "git", branch: "main", changed_files: ["main.go"], staged_count: 1, unstaged_count: 0, untracked_count: 0};
        turn.latest_commentary_seq = 2;
        if (args.after_commentary_seq === 1) activity.commentaries = [{seq: 2, item_id: "y", text: "另一条补充说明"}];
      }
      if (args.turn_id === "a2" && reviewItems.length) return {turn, activity, review_available: true, interactions: reviewItems};
      if (args.turn_id !== "a2" || !question) return {turn, activity};
      if (question === "other") return {turn, activity, interactions: [
        {turn_id: "a2", request_id: "other", kind: "input", questions: [
          {id: "q1", question: "挑选检查项", multi_select: true, is_other: true, options: [{label: "输出"}]},
        ]},
      ]};
      return {turn, activity, has_secret_input: true, interactions: [
        {turn_id: "a2", request_id: "r", kind: "input", questions: [
          {id: "targets", question: "检查哪些文件？", required: true, multi_select: true,
            options: [{label: "main.go"}, {label: "util.go"}]},
          {id: "reason", question: "检查理由", required: true},
        ]},
        {turn_id: "a2", request_id: "approve", kind: "approval", command: "go test ./...",
          reason: question === "updated" ? "检查最新改动" : "检查改动"},
      ]};
    }
    case "result":
      if (args.part === "prompt") return {text: "检查审批流程的所有分支", complete: true};
      if (args.cursor) return {text: " B\n~~~\n\n尾部结论", complete: true};
      return {text: "结果\n\n|文件|状态|\n|---|---|\n|a|通过|\n\n<img src=x onerror=alert(1)>\n\n~~~text\nA  ", next_cursor: "next"};
    case "logs":
      if (args.before_seq) return {entries: [{seq: 1, kind: "read", summary: "读取设置"}]};
      if (!args.tail) {
        const answer = {seq: 5, kind: "item", phase: "final_answer", summary: "不应显示的结果摘要"};
        return {entries: state === "completed" && args.after_seq < 5 ? [answer] : []};
      }
      return {earlier_before_seq: 2, entries: [
        {seq: 2, item_id: "x", kind: "commentary", summary: "缩短的摘要"},
        {seq: 3, kind: "command", summary: "git diff", tool_status: "completed", exit_code: 0},
        ...(args.turn_id === "b2" ? [{seq: 4, kind: "commentary", item_id: "y", summary: "另一条摘要"}] : []),
      ]};
    case "receipt":
      receipts.push(args);
      return {status: "completed"};
    default: throw Error("Unexpected read " + args.action);
  }
}

function tool({name, arguments: args}) {
  if (off) return {error: {code: "forbidden"}};
  assert.equal(args.workspace_id, undefined);
  if (missing && args.action === "receipt") return {error: {code: "operation_not_found"}};
  if (name === "panel_read") return {data: read(args)};
  assert.equal(name, "panel_action");
  assert.match(args.operation_id, /^\d{13}_[a-f0-9]{32}$/);
  writes.push(args);
  if (denyWrite) return {error: {code: "forbidden", message: "write disabled"}};
  if (args.action === "steer") return {error: {code: "result_unknown"}};
  if (args.action === "reply") {
    question = false;
    state = "running";
  }
  if (args.action === "cancel" && args.turn_id === "a2") state = "completed";
  if (args.action === "cancel" && args.turn_id === "b2") activeB = false;
  return {data: {turn_id: args.turn_id, status: "completed", state}};
}

async function host(page, {call = tool, firstResult} = {}) {
  page.setDefaultTimeout(5500);
  await page.clock.install();
  // Restore a background tab. The host still needs ui/initialize.
  await page.addInitScript(() => {
    if (window !== window.top) Object.defineProperty(document, "hidden", {value: true, configurable: true});
  });
  page.on("pageerror", err => errors.push(err.message));
  await page.route("**/*", route => route.request().url() === "https://test.invalid/" ?
    route.fulfill({contentType: "text/html", body: '<!doctype html><iframe style="display:block;border:0;width:100%;height:100vh" sandbox="allow-scripts"></iframe><style>body{margin:0}</style>'}) :
    route.abort());
  await page.exposeFunction("testCall", call);
  await page.goto("https://test.invalid/");
  await page.evaluate(({html, firstResult}) => {
    const frame = document.querySelector("iframe");
    const post = payload => frame.contentWindow.postMessage({jsonrpc: "2.0", ...payload}, "*");
    window.toolResult = data => post({method: "ui/notifications/tool-result", params: {structuredContent: {data}}});
    window.notify = (change = null) => post(change ?
      {method: "ui/notifications/host-context-changed", params: change} : {method: "ui/notifications/tool-result", params: {}});
    window.reviews = [];
    window.listReads = 0;
    window.addEventListener("message", async event => {
      if (event.source !== frame.contentWindow) return;
      const {method, id, params} = event.data;
      if (method === "ui/initialize") post({id, result: {hostContext: {locale: "zh-CN", theme: "light"}}});
      if (method === "ui/notifications/initialized") window.ready = true;
      if (method === "tools/call") {
        if (params.arguments.action === "workers") {
          window.listReads++;
          // The dispatch result can arrive after the first read was sent.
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
  }, {html, firstResult});
  await page.waitForFunction(() => window.ready);
  assert.equal(await page.evaluate(() => window.listReads), 0);
  const view = page.frameLocator("iframe");
  await view.locator("body").evaluate(() => {
    delete document.hidden;
    document.dispatchEvent(new Event("visibilitychange"));
  });
  return view;
}

async function checkStaleDispatch(page) {
  const view = await host(page, {firstResult: {worker_id: "b", turn_id: "b1"}});
  await view.locator("#workers").waitFor();
  assert.equal(await view.locator("#workers").inputValue(), "a");
  await view.getByText("actual-a2 · high").waitFor();
}

async function checkDispatch(page) {
  let ids = ["b", "a"];
  const view = await host(page, {
    firstResult: {worker_id: "a", turn_id: "a2"},
    call({name, arguments: args}) {
      assert.equal(name, "panel_read");
      if (args.action !== "workers") return {data: read(args)};
      const start = args.cursor ? ids.indexOf(args.cursor) + 1 : 0;
      // With long role descriptions the response budget can fit just one worker.
      const workers = ids.slice(start, start + 1).map(fixture);
      return {data: {workers, next_cursor: start + 1 < ids.length ? ids[start] : ""}};
    },
  });
  const select = view.locator("#workers");
  const idle = view.locator("#refresh:enabled");
  await select.waitFor();
  assert.equal(await select.inputValue(), "a");
  assert.match(await select.locator('option[value="b"]').textContent(), /新动态/);
  await view.getByText("actual-a2 · high").waitFor();
  await view.locator("#draft").fill("请保留草稿");
  await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now() + 5000)));
  await idle.waitFor();

  // Two dispatches between polls push the current selection two pages back.
  ids = ["c", "e", "b", "a"];
  await page.clock.runFor(1000);
  await select.locator('option[value="c"]').waitFor({state: "attached"});
  assert.equal(await select.inputValue(), "a");
  assert.equal(await view.locator("#draft").inputValue(), "请保留草稿");
  assert.match(await select.locator('option[value="c"]').textContent(), /新动态/);
  await idle.waitFor();
  await select.selectOption("c");
  await view.getByText("actual-c2 · high").waitFor();
  assert.doesNotMatch(await select.locator('option[value="c"]').textContent(), /新动态/);

  // Restoring the tab fetches another dispatch without a host notification.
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
  assert.match(await select.locator('option[value="d"]').textContent(), /新动态/);
  await idle.waitFor();
  await page.clock.resume();
  const beforeReplay = await page.evaluate(() => {
    window.toolResult({worker_id: "a", turn_id: "a2"});
    return window.listReads;
  });
  await page.waitForFunction(n => window.listReads > n, beforeReplay);
  await idle.waitFor();
  assert.equal(await select.inputValue(), "c");
  assert.match(await select.locator('option[value="d"]').textContent(), /新动态/);
}

async function checkRunning(page, view) {
  await view.getByText("正在检查输入").waitFor();
  await view.getByText("actual-a2 · high").waitFor();
  await view.getByText("已检查配置").waitFor();
  assert.equal(await view.getByText("缩短的摘要").count(), 0);
  await view.getByText(/退出码 0/).waitFor();
  await view.locator(".events button").first().click();
  await view.getByText("读取设置").waitFor();
  const draft = view.locator("#draft");
  await draft.fill("请关注本地模式");
  await draft.dispatchEvent("compositionstart");
  await draft.press("Enter");
  await draft.dispatchEvent("compositionend");
  assert.equal(writes.length, 0);
  preview = "正在检查其他工具";
  await page.evaluate(() => window.notify());
  await view.getByText(preview).waitFor();
  assert.equal(await draft.evaluate(el => document.activeElement === el), true);
  assert.equal(await view.locator(".commentary").count(), 1);
  await draft.fill("请关注本地模式");
  await view.locator("#workers").selectOption("b");
  await view.locator(".result table").waitFor();
  await view.getByText("actual-b2", {exact: true}).waitFor();
  await view.locator(".events summary").click();
  await view.getByText("另一条补充说明").waitFor();
  assert.equal(await view.getByText("另一条摘要").count(), 0);
  assert.equal(await draft.inputValue(), "");
  await view.locator("#workers").selectOption("a");
  await view.getByText(preview).waitFor();
  assert.equal(await draft.inputValue(), "请关注本地模式");
  await view.locator("#send").click();
  await view.locator("#retry").waitFor();
  assert.equal(await view.locator("#send").isDisabled(), true);
  await view.locator("#retry").click();
  await view.locator("#retry").waitFor({state: "hidden"});
  assert.equal(writes.length, 1);
  assert.equal(writes[0].turn_id, "a2");
  assert.equal(receipts[0].operation_id, writes[0].operation_id);
  assert.equal(await draft.inputValue(), "");
}

async function checkNextTurnScroll(page) {
  // The first answer fills the viewport. Opening the next summary alone can
  // push the old bottom outside the follow threshold, before detail arrives.
  state = "completed";
  const turns = [fixture("a").latest];
  const view = await host(page, {
    call({name, arguments: args}) {
      assert.equal(name, "panel_read");
      if (args.action === "workers") return {data: {workers: [{...fixture("a"), latest: turns[0]}]}};
      if (args.action === "turns") return {data: {turns}};
      if (args.action === "result" && args.part === "answer") {
        return {data: {text: "检查结果  \n".repeat(30) + "完成 " + args.turn_id, complete: true}};
      }
      const data = read(args);
      if (args.action === "detail") Object.assign(data.turn, turns.find(t => t.turn_id === args.turn_id));
      return {data};
    },
  });
  const scroll = view.locator("#scroll");
  const atEnd = () => scroll.evaluate(el => el.scrollHeight - el.clientHeight - el.scrollTop <= 1);
  const notify = () => page.evaluate(() => window.notify());
  await view.getByText(/完成 a2/).waitFor();
  assert.equal(await scroll.evaluate(el => el.scrollTop > 0), true);
  assert.equal(await atEnd(), true);

  state = "running";
  preview = "下一轮开始";
  turns.unshift({...fixture("a").latest, turn_id: "a3", turn_seq: 3});
  await notify();
  await view.getByText(preview).waitFor();
  assert.equal(await atEnd(), true, "a newly appended turn should follow the previous turn");
  state = turns[0].state = "completed";
  await notify();
  await view.getByText(/完成 a3/).waitFor();
  assert.equal(await atEnd(), true, "follow the final answer");

  await scroll.evaluate(el => { el.scrollTop = 0; });
  const latest = view.getByRole("button", {name: "回到最新"});
  await latest.waitFor();
  state = "running";
  preview = "上滚时的新任务";
  turns.unshift({...fixture("a").latest, turn_id: "a4", turn_seq: 4});
  await notify();
  await view.getByText(preview).waitFor();
  assert.equal(await scroll.evaluate(el => el.scrollTop), 0);
  // The user resumes following after the refresh started but before the
  // outstanding log read allows this preview to be rendered.
  preview = "继续输出\n".repeat(30) + "点击后跟随";
  await page.evaluate(() => { window.holdRead = "logs"; window.notify(); });
  await page.waitForFunction(() => Boolean(window.releaseRead));
  await latest.click();
  assert.equal(await atEnd(), true);
  await latest.waitFor({state: "hidden"});
  await page.evaluate(() => window.releaseRead());
  await view.getByText(/点击后跟随/).waitFor();
  assert.equal(await atEnd(), true, "resume during a log read");

  // A follow-up can start before the panel sees the previous turn finish.
  turns[0].state = "completed";
  preview = "显示新一轮";
  turns.unshift({...fixture("a").latest, turn_id: "a5", turn_seq: 5});
  await page.evaluate(() => { window.holdRead = "answer"; window.notify(); });
  await page.waitForFunction(() => Boolean(window.releaseRead));
  await view.getByText(preview).waitFor();
  await page.evaluate(() => window.releaseRead());
  await view.getByText(/完成 a4/).waitFor();
  assert.equal(await atEnd(), true, "a late previous answer should keep the latest turn visible");
  preview = "正在检查输入";
}

async function checkScroll(page, view) {
  const scroll = view.locator("#scroll");
  await scroll.evaluate(el => { el.scrollTop = el.scrollHeight; });
  preview = "长任务的一行输出\n".repeat(60) + "底部标记";
  await page.evaluate(() => window.notify());
  await view.getByText(/底部标记/).waitFor();
  const atEnd = () => scroll.evaluate(el => el.scrollHeight - el.clientHeight - el.scrollTop <= 1);
  assert.equal(await atEnd(), true);
  await scroll.evaluate(el => { el.scrollTop = 0; });
  preview += "（更新）";
  await page.evaluate(() => window.notify());
  await view.getByText(/底部标记（更新）/).waitFor();
  assert.equal(await scroll.evaluate(el => el.scrollTop), 0);
  await scroll.evaluate(el => { el.scrollTop = el.scrollHeight; });
  preview += "\n自动跟随";
  await page.evaluate(() => window.notify());
  await view.getByText(/自动跟随/).waitFor();
  assert.equal(await atEnd(), true);
  preview = "准备检查工具";
}

async function checkQuestions(page, view) {
  state = "waiting_input";
  question = true;
  await page.evaluate(() => window.notify());
  const box = view.locator("#questions");
  await box.getByText(/需要人工输入保密信息/).waitFor();
  await box.getByText(/go test/).waitFor();
  assert.equal(await box.locator("textarea").count(), 1);
  assert.equal(await box.locator("button").count(), 3);
  assert.equal(await view.locator("#draft").isVisible(), false);
  await box.locator(".primary").click();
  await box.getByText(/请先回答必填问题/).waitFor();
  await box.getByText("main.go").click();
  await box.getByText(/请先回答必填问题/).waitFor();
  await box.getByText("util.go").click();
  await box.locator("textarea").fill("关联修改");
  assert.equal(await box.locator(".issue").textContent(), "");
  question = "updated";
  await page.evaluate(() => window.notify());
  await box.getByText(/检查最新改动/).waitFor();
  await view.locator("#workers").selectOption("b");
  await view.getByText("actual-b2", {exact: true}).waitFor();
  await box.waitFor({state: "hidden"});
  assert.ok(visibility.some(read => read.ids.includes("r")));
  assert.ok(visibility.every(read => !read.ids.includes("approve")));
  await view.locator("#workers").selectOption("a");
  await box.waitFor();
  assert.equal(await box.locator("textarea").inputValue(), "关联修改");
  assert.equal(await box.locator("button[aria-pressed=true]").count(), 2);
  await box.locator(".primary").click();
  await box.waitFor({state: "hidden"});
  assert.equal(writes[1].request_id, "r");
  assert.deepEqual(writes[1].answers, {targets: ["main.go", "util.go"], reason: ["关联修改"]});
  question = "other";
  state = "waiting_input";
  await page.evaluate(() => window.notify());
  await box.getByText("输出").waitFor();
  await box.locator(".primary").click();
  await box.getByText(/请至少回答一个问题/).waitFor();
  await box.getByText("输出").click();
  assert.equal(await box.locator(".issue").textContent(), "");
  await box.locator("textarea").fill("内存占用");
  await box.locator(".primary").click();
  await box.waitFor({state: "hidden"});
  assert.deepEqual(writes[2].answers, {q1: ["输出", "内存占用"]});
  assert.equal(writes[2].text, "");
}

const approval = request_id => ({turn_id: "a2", request_id, kind: "approval", command: "go test " + request_id});

async function openReview(page, button, request_id, locale = "zh-CN") {
  const count = await page.evaluate(() => window.reviews.length);
  await button.click();
  await page.waitForFunction(n => window.reviews.length > n, count);
  const args = await page.evaluate(() => window.reviews.at(-1).args);
  assert.deepEqual(args, {turn_id: "a2", request_id, locale});
}

async function checkPanelVisibility(page, box) {
  // A host may keep the frame alive when another side tab takes its place.
  const idle = page.frameLocator("iframe").locator("#refresh:enabled");
  for (const visible of [false, true]) {
    const reason = visible ? "侧栏重新显示" : "侧栏已收起";
    reviewItems[0].reason = reason;
    await page.evaluate(async show => {
      document.querySelector("iframe").style.display = show ? "block" : "none";
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    }, visible);
    // A hidden tab can receive an explicit update. Restoring it must
    // fetch new state automatically, without a notification or a click.
    if (!visible) {
      await page.evaluate(() => window.notify());
    } else {
      // Let the stale response arrive after restoration. Advance enough
      // for a queued read, but keep the ordinary polling interval frozen.
      await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now() + 5000)));
      await page.evaluate(() => window.releaseRead());
      await idle.waitFor({state: "attached"});
      await page.clock.runFor(50);
    }
    await box.getByText(new RegExp(reason)).waitFor({state: "attached"});
    assert.deepEqual(visibility.at(-1), {turn: "a2", ids: visible ? ["first", "text"] : []});
    if (!visible) {
      await idle.waitFor({state: "attached"});
      const reads = await page.evaluate(() => window.listReads);
      await page.clock.runFor(5000);
      assert.equal(await page.evaluate(() => window.listReads), reads);
      await page.evaluate(() => { window.holdRead = "detail"; window.notify(); });
      await page.waitForFunction(() => Boolean(window.releaseRead));
    } else await page.clock.resume();
  }
}

async function checkReviews(page, view) {
  const box = view.locator("#questions");
  const button = box.getByRole("button", {name: "在 Codex 中审批"});
  const waiting = box.getByRole("button", {name: /等待 Codex 表单提交/});
  state = "waiting_approval";
  reviewItems = [
    {...approval("first"), details_truncated: true},
    {...approval("secret"), questions: [{id: "s", is_secret: true}]},
    {turn_id: "a2", request_id: "text", kind: "input", summary: "审批前的问题"},
  ];
  await page.evaluate(() => window.notify());
  await box.getByText("审批前的问题").waitFor();
  assert.equal(await button.count(), 0);
  assert.equal(await page.evaluate(() => window.reviews.length), 0);
  const beforeComplete = visibility.length;
  reviewItems[0] = approval("first");
  await page.evaluate(() => window.notify());
  await openReview(page, button, "first");
  assert.deepEqual(visibility[beforeComplete], {turn: "a2", ids: ["text"]});
  await waiting.evaluate(el => el.click());
  assert.equal(await view.locator("#stop").isEnabled(), true);
  await box.locator("textarea").fill("保留答案");
  const beforeRefresh = visibility.length;
  reviewItems[0].reason = "表单打开期间更新";
  await page.evaluate(() => window.notify());
  await box.getByText(/表单打开期间更新/).waitFor();
  assert.deepEqual(visibility[beforeRefresh], {turn: "a2", ids: ["first", "text"]});
  await checkPanelVisibility(page, box);
  assert.equal(await waiting.isDisabled(), true);
  assert.equal(await page.evaluate(() => window.reviews.length), 1);
  await page.evaluate(() => window.reviews[0].reply({data: {status: "pending"}}));
  await box.getByText(/未提交审批/).waitFor();
  assert.equal(await box.locator("textarea").inputValue(), "保留答案");
  await openReview(page, button, "first");
  await page.evaluate(() => window.reviews[1].reply({error: {code: "forbidden"}}));
  await box.getByText(/请核对原请求的最新状态/).waitFor();
  assert.equal(await view.locator("#retry").isVisible(), false);
  const afterFailure = visibility.length;
  reviewItems = [approval("first")];
  await page.evaluate(() => window.notify());
  await box.locator("textarea").waitFor({state: "hidden"});
  assert.ok(visibility.slice(afterFailure).some(read => read.turn === "a2" && !read.ids.includes("first")));
  await openReview(page, button, "first");
  await page.evaluate(() => window.reviews[2].reply({data: {status: "allow_once"}}));
  await box.getByText("已允许本次操作").waitFor();
  assert.equal(await button.count(), 0);
  reviewItems = [];
  state = "running";
  await page.evaluate(() => window.notify());
  await box.waitFor({state: "hidden"});
  await view.getByText("已允许本次操作").waitFor();
}

async function checkStaleReview(page, view) {
  const box = view.locator("#questions");
  const button = box.getByRole("button", {name: "在 Codex 中审批"});
  state = "waiting_approval";
  reviewItems = [approval("old")];
  await page.evaluate(() => window.notify());
  await openReview(page, button, "old");
  assert.equal(await view.getByText("已允许本次操作").isVisible(), false);
  const beforeSwitch = visibility.length;
  await view.locator("#workers").selectOption("b");
  await view.getByText("actual-b2", {exact: true}).waitFor();
  await view.locator("#workers").selectOption("a");
  await box.getByText(/等待 Codex 表单提交/).waitFor();
  assert.ok(visibility.every(read => read.turn === "a2" || !read.ids.length));
  assert.ok(visibility.slice(beforeSwitch).some(read => read.turn === "a2" && !read.ids.length));
  // Web handled the original request. A new request can be reviewed before
  // the host responds to the old form, even on the same turn.
  reviewItems = [approval("new")];
  await page.evaluate(() => window.notify());
  await box.getByText("go test new").waitFor();
  assert.equal(await button.isEnabled(), true);
  await page.evaluate(() => {
    window.reviews[3].reply({error: {code: "request_expired"}});
    window.notify({locale: "en-US"});
  });
  await view.locator("html[lang='en-US']").waitFor();
  assert.equal(await box.getByRole("status").count(), 0);
  await openReview(page, box.getByRole("button"), "new", "en-US");
  await page.evaluate(() => window.notify({locale: "zh-CN"}));
  await box.getByText(/等待 Codex 表单提交/).waitFor();
  assert.equal(await view.getByText(/请核对原请求的最新状态/).isVisible(), false);
  // In the reverse order, polling may observe completion before the RPC.
  reviewItems = [];
  state = "running";
  await page.evaluate(() => window.notify());
  await box.waitFor({state: "hidden"});
  await page.evaluate(() => window.reviews[4].reply({data: {status: "deny"}}));
  await view.getByText("已拒绝本次操作").waitFor();
  state = "waiting_approval";
  reviewItems = [approval("away")];
  await page.evaluate(() => window.notify());
  await openReview(page, button, "away");
  await view.locator("#workers").selectOption("b");
  await view.getByText("actual-b2", {exact: true}).waitFor();
  reviewItems = [];
  state = "running";
  await page.evaluate(() => {
    window.reviews[5].reply({data: {status: "allow_once"}});
    window.notify({theme: "dark"});
  });
  await view.locator("html[style*='dark']").waitFor();
  assert.equal(await view.getByText("已允许本次操作").isVisible(), false);
  await page.evaluate(() => window.notify({theme: "light"}));
  await view.locator("#workers").selectOption("a");
  await view.getByText("actual-a2 · high").waitFor();
  assert.equal(await page.evaluate(() => window.reviews.length), 6);
  assert.equal(writes.length, 3);
  assert.equal(receipts.length, 1);
}

async function checkMissingReceipt(page, view) {
  activeB = missing = true;
  await view.locator("#draft").fill("核对前保留的草稿");
  await view.locator("#send").click();
  await view.locator("#retry").click();
  await view.getByText(/找不到原操作的回执/).waitFor();
  await view.locator("#workers").selectOption("b");
  await view.getByText("actual-b2", {exact: true}).waitFor();
  await view.locator("#stop").click();
  await view.locator(".result table").waitFor();
  assert.equal(writes[4].turn_id, "b2");
  await view.locator("#workers").selectOption("a");
  await view.getByText("actual-a2 · high").waitFor();
  assert.equal(await view.locator("#send").isDisabled(), true);
  await view.locator("#dismiss").click();
  assert.equal(await view.locator("#draft").inputValue(), "核对前保留的草稿");
  assert.equal(await view.locator("#send").isDisabled(), false);
  assert.equal(writes.length, 5);
  missing = false;
}

async function checkHistory(page, view) {
  await view.locator("#draft").fill("继续看这里");
  await view.locator("#stop").click();
  await view.locator(".result table").waitFor();
  assert.equal(await view.locator(".result img").count(), 0);
  assert.equal(await view.getByText("不应显示的结果摘要").count(), 0);
  await view.locator(".result > button").click();
  await view.getByText("尾部结论").waitFor();
  assert.equal(await view.locator(".result pre").textContent(), "A   B");
  await view.locator(".result .md-code-bar button").waitFor();
  await view.locator(".vcs summary").click();
  await view.locator(".vcs").getByText("main.go").waitFor();
  await view.locator("#earlier").click();
  await view.locator('[data-turn="a1"]').waitFor();
  await view.locator("#draft").fill("继续看这里，再看看目录");
  await view.locator("#draft").press("Enter");
  assert.equal(await view.locator("#send").evaluate(el => document.activeElement === el), true);
  assert.equal(writes.length, 6);
  denyWrite = true;
  await view.locator("#send").click();
  await view.getByText("write disabled").waitFor();
  await view.locator(".result table").waitFor();
  assert.equal(await view.locator("#draft").inputValue(), "继续看这里，再看看目录");
  denyWrite = false;
  await view.locator("#send").click();
  await view.locator("#message").getByText("已发送").waitFor();
  assert.deepEqual(writes.map(w => w.action), ["steer", "reply", "reply", "steer", "cancel", "cancel", "send", "send"]);
  assert.equal(new Set(writes.map(w => w.operation_id)).size, writes.length);
  await view.locator("#attention").check();
  await view.locator("#empty").waitFor();
  await page.evaluate(() => window.notify({theme: "dark", locale: "en-US"}));
  await view.locator("html[lang='en-US']").waitFor();
  assert.equal(await view.locator("html").evaluate(el => el.style.colorScheme), "dark");
  off = true;
  await page.evaluate(() => window.notify());
  await view.locator("body > .issue").waitFor();
  assert.equal(await view.locator("button, textarea, #turns").count(), 0);
}

async function checkInteractions(page) {
  const view = await host(page);
  await checkRunning(page, view);
  await checkScroll(page, view);
  await checkQuestions(page, view);
  await checkReviews(page, view);
  await checkStaleReview(page, view);
  await checkMissingReceipt(page, view);
  await checkHistory(page, view);
}

try {
  for (const check of [checkDispatch, checkStaleDispatch, checkNextTurnScroll, checkInteractions]) {
    const page = await browser.newPage({viewport: {width: 390, height: 680}});
    try {
      await check(page);
      assert.deepEqual(errors, []);
    } catch (err) {
      const body = await page.frameLocator("iframe").locator("body").innerText();
      console.error(check.name, errors, body.slice(0, 400), body.slice(400).slice(-100));
      throw err;
    } finally {
      await page.close();
    }
  }
} finally {
  await browser.close();
}
