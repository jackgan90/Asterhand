import assert from "node:assert/strict";

/**
 * Browser E2E checks for the 4 side-panel UX optimizations:
 * 1) Default-collapsed consecutive tool-call groups with click-to-expand chevron;
 * 2) Animated 1->2->3 dot working indicator with stable DOM across polls;
 * 3) Pointer worker switching clears select focus outline without breaking keyboard focus;
 * 4) Adaptive progressive left-to-right/top-to-bottom streaming preview reveal.
 */
export async function checkPanelUXPolish(page, mountHost) {
  let state = "running";
  let preview = "";
  let previewRev = 0;
  let progress = "step-1";
  let logs = [
    {seq: 1, item_id: "c1", kind: "commentary", summary: "第一阶段说明"},
    {seq: 2, item_id: "cmd-1", kind: "command", summary: "go test ./web", tool_status: "running"},
    {seq: 3, kind: "approval_auto", summary: "Codex Guardian reviewing approval request..."},
    {seq: 4, item_id: "cmd-1", kind: "command", summary: "go test ./web", tool_status: "completed", exit_code: 0},
  ];
  let commentaries = [{seq: 1, item_id: "c1", text: "阶段说明正文保持直接可见。"}];

  const makeWorker = (id, alias, st) => ({
    worker: {
      worker_id: id,
      alias,
      workspace_root: "F:/Asterhand",
      harness_id: "codex",
      model: "gpt-6",
      access_mode: "workspace_write",
      effective_approval_mode: "auto",
      state: st === "completed" ? "idle" : "running",
      supports_steer: true,
    },
    summary: {turn_count: 1, turns_seconds: 12, wall_seconds: 12, attention_count: 0},
    latest: {
      worker_id: id,
      turn_id: id + "-t1",
      turn_seq: 1,
      prompt_preview: "优化侧栏体验",
      started_at: "2026-12-29T12:00:00Z",
      elapsed_seconds: 12,
      state: st,
    },
  });

  const {view, errors} = await mountHost(page, {
    call({name, arguments: args}) {
      assert.equal(name, "panel_read");
      if (args.action === "workers") {
        return {
          data: {
            host: {id: "antigravity", name: "Antigravity", review_available: false},
            workers: [makeWorker("w1", "codex-running", state), makeWorker("w2", "codex-done", "completed")],
          },
        };
      }
      if (args.action === "turns") {
        const st = args.worker_id === "w1" ? state : "completed";
        return {data: {turns: [makeWorker(args.worker_id, args.worker_id, st).latest], has_more: false}};
      }
      if (args.action === "detail") {
        const isW1 = args.turn_id === "w1-t1";
        const st = isW1 ? state : "completed";
        return {
          data: {
            turn: {
              ...makeWorker(isW1 ? "w1" : "w2", isW1 ? "w1" : "w2", st).latest,
              harness_id: "codex",
              progress,
              latest_commentary_seq: isW1 ? commentaries.length : 0,
            },
            activity: isW1
              ? {
                commentaries: args.after_commentary_seq ? [] : commentaries,
                preview,
                preview_id: preview ? "p-live" : "",
                preview_revision: previewRev,
              }
              : {commentaries: []},
          },
        };
      }
      if (args.action === "logs") {
        if (args.turn_id !== "w1-t1") return {data: {entries: [], has_more: false, earlier_before_seq: 0}};
        const after = Number(args.after_seq || 0);
        return {data: {entries: logs.filter(e => e.seq > after), has_more: false, earlier_before_seq: 0}};
      }
      if (args.action === "result") {
        return {data: {text: args.part === "prompt" ? "优化侧栏体验" : "全部完成", complete: true}};
      }
      return {data: {}};
    },
  });

  // 1. Commentary is immediately visible; consecutive tool calls are collapsed by default.
  await view.getByText("阶段说明正文保持直接可见。").waitFor();
  const group = view.locator("details.tool-group");
  await group.waitFor();
  assert.equal(await group.evaluate(el => el.open), false, "tool group must be collapsed by default");
  await group.locator(".tool-group-label").getByText("工具调用 · 3 条").waitFor();
  assert.equal(await view.getByText("Codex Guardian reviewing approval request...").isVisible(), false);

  // Clicking the dropdown summary expands tool calls, and subsequent polls preserve open state.
  await group.locator("summary").click();
  assert.equal(await group.evaluate(el => el.open), true);
  await view.getByText("Codex Guardian reviewing approval request...").waitFor();

  logs = [...logs, {seq: 5, item_id: "cmd-2", kind: "command", summary: "npm run typecheck", tool_status: "running"}];
  progress = "step-2";
  await page.evaluate(() => window.notify());
  await group.locator(".tool-group-label").getByText("工具调用 · 4 条 · 运行中").waitFor();
  assert.equal(await group.evaluate(el => el.open), true, "poll append must preserve expanded state");

  // 2. Working indicator shows animated 3-dot element and keeps the same DOM node across progress polls.
  const dots = view.locator(".live .live-dots");
  await dots.waitFor();
  assert.equal(await dots.locator("span").count(), 3);
  await view.locator(".live .live-head").getByText("Codex 正在处理").waitFor();
  await dots.evaluate(el => { el.dataset.marker = "same-node"; });
  progress = "step-3";
  await page.evaluate(() => window.notify());
  await view.locator("#refresh:enabled").waitFor();
  assert.equal(await dots.evaluate(el => el.dataset.marker), "same-node", "dots node must not recreate across polls");

  // 4. Streaming preview reveals progressively rather than jumping directly to full multi-line chunk.
  const fullStream = "第一行逐步显现的输出文本。\n第二行紧随其后从左到右展开。\n第三行继续流畅推进到结尾。";
  preview = fullStream;
  previewRev = 1;
  await page.evaluate(() => window.notify());
  const liveBody = view.locator(".live .live-body");
  await liveBody.waitFor();
  const initialLen = await liveBody.evaluate(el => el.textContent.length);
  assert.ok(initialLen > 0 && initialLen < fullStream.length, `expected progressive start, got ${initialLen}/${fullStream.length}`);
  await view.getByText(/第三行继续流畅推进到结尾。/).waitFor();

  // 3. Pointer-initiated switch on #workers clears focus outline and blurs even on completed worker.
  const select = view.locator("#workers");
  await select.dispatchEvent("pointerdown");
  await select.selectOption("w2");
  await view.getByText("全部完成").waitFor();
  const activeAfterPointer = await select.evaluate(el => ({
    focused: document.activeElement === el,
    keyboardAttr: el.dataset.keyboardFocus || "",
  }));
  assert.equal(activeAfterPointer.focused, false, "pointer switch must blur #workers");
  assert.equal(activeAfterPointer.keyboardAttr, "");

  // Keyboard focus opts into data-keyboard-focus and keeps #workers focused on switch.
  await select.focus();
  await select.dispatchEvent("keydown", {key: "ArrowUp", bubbles: true});
  await select.selectOption("w1");
  const activeAfterKeyboard = await select.evaluate(el => ({
    focused: document.activeElement === el,
    keyboardAttr: el.dataset.keyboardFocus || "",
  }));
  assert.equal(activeAfterKeyboard.focused, true, "keyboard switch keeps focus");
  assert.equal(activeAfterKeyboard.keyboardAttr, "true");
  assert.deepEqual(errors, []);
}
