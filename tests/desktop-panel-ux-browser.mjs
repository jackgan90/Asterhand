import assert from "node:assert/strict";

export async function checkPanelBrand(page, mountHost, fx) {
  // Keep the host fixed while changing the selected worker and the directory.
  let workers = [
    fx.worker("a"),
    fx.worker("b", {harness_id: "codex"}),
    fx.worker("c", {harness_id: "claude-code"}),
  ];
  const {view, errors} = await mountHost(page, {
    call(params) {
      if (params.arguments.action === "workers") return {data: {host: fx.state.host, workers}};
      return fx.call(params);
    },
  });
  const select = view.locator("#workers");
  async function checkIcon(label, id) {
    await view.locator(".brand").getByText(label, {exact: true}).waitFor();
    const icon = view.locator(".brand svg:visible");
    assert.equal(await icon.count(), 1);
    assert.equal(await icon.getAttribute("data-harness"), id);
    assert.equal(await icon.getAttribute("aria-hidden"), "true");
    const {width, height} = await icon.boundingBox();
    assert.ok(width >= 18 && width === height);
  }

  await checkIcon("AGY", "antigravity");
  await select.selectOption("b");
  await checkIcon("Codex", "codex");
  await select.selectOption("c");
  await checkIcon("Claude Code", "claude-code");
  await page.evaluate(() => window.notify({theme: "dark", locale: "en-US"}));
  await view.locator('html[lang="en-US"]').waitFor();
  await checkIcon("Claude Code", "claude-code");
  await select.selectOption("a");
  await checkIcon("AGY", "antigravity");
  workers = [fx.worker("a", {harness_id: "deepseek-harness"})];
  await page.evaluate(() => window.notify());
  await checkIcon("DeepSeek", null);
  workers = [];
  await page.evaluate(() => window.notify());
  await checkIcon("Asterhand", null);
  assert.deepEqual(errors, []);
}

export async function checkInlineRestore(page, mountHost, fx) {
  const {view, errors} = await mountHost(page, {call: fx.call, displayMode: "inline"});
  const change = displayMode => page.evaluate(mode => window.notify({displayMode: mode}), displayMode);
  const body = view.locator("body");
  const draft = view.locator("#draft");
  await page.waitForFunction(() => window.sizes.length === 1);
  assert.equal(await body.isVisible(), false);
  assert.equal(await page.evaluate(() => window.listReads), 0);
  assert.deepEqual(await page.evaluate(() => window.sizes), [{width: 390, height: 0}]);

  await change("fullscreen");
  await view.getByText(fx.state.preview).waitFor();
  await draft.fill("保留我的草稿");
  await view.locator("#refresh:enabled").waitFor();
  await change("inline");
  await page.waitForFunction(() => window.sizes.length === 2);
  assert.equal(await body.isVisible(), false);
  assert.equal(await draft.isVisible(), false);
  const before = await page.evaluate(() => window.listReads);
  fx.state.preview = "重新展开后补读";
  await page.evaluate(() => { window.notify(); window.notify({theme: "dark"}); });
  await page.clock.runFor(5000);
  assert.equal(await view.locator("html").evaluate(el => el.style.colorScheme), "dark");
  assert.equal(await body.isVisible(), false);
  assert.equal(await page.evaluate(() => window.listReads), before);

  await change("fullscreen");
  await view.getByText(fx.state.preview).waitFor();
  assert.equal(await draft.inputValue(), "保留我的草稿");
  assert.equal(await view.locator(".turn").count(), 1);
  assert.deepEqual(fx.state.writes, []);
  assert.deepEqual(errors, []);
}

// Exercise the assembled panel's actual button wiring, without touching the
// machine clipboard. This host exposes writeText but refuses every request.
async function checkPanelCopy(view, block) {
  const source = [
    "| 执行命令 | 结果 | 耗时 | 模式 | 范围 | 说明 |",
    "|---|---|---|---|---|---|",
    "| `go vet` | ✅ 通过 | 1s | 本机 | 全部 | **无报错** |",
    "| `node --check ./scripts/sync-i18n.mjs` | 通过 | 2s | 本机 | 前端 | 已检查 |",
  ].join("\n");
  const clipboard = await block.evaluateHandle(() => {
    const state = {allow: true, payloads: [], asyncCalls: 0};
    Object.defineProperty(navigator, "clipboard", {configurable: true, value: {
      async writeText() { state.asyncCalls++; throw new DOMException("Blocked", "NotAllowedError"); },
    }});
    document.execCommand = command => {
      if (command !== "copy" || !state.allow) return false;
      const clipboardData = new DataTransfer();
      const event = new ClipboardEvent("copy", {clipboardData, bubbles: true, cancelable: true});
      document.activeElement.dispatchEvent(event);
      if (event.defaultPrevented) state.payloads.push(clipboardData.getData("text/plain"));
      return true;
    };
    return state;
  });
  const table = block.locator(".md-table-bar button");
  const code = block.locator(".md-code-bar button");
  await table.click();
  await code.click();
  assert.equal(await table.getAttribute("data-copied"), "true");
  assert.equal(await code.getAttribute("data-copied"), "true");
  assert.deepEqual(await clipboard.jsonValue(), {
    allow: true, payloads: [source, "  echo 'a | b'"], asyncCalls: 0,
  });
  await clipboard.evaluate(state => { state.allow = false; });
  await code.click();
  await view.getByText("请选中文本后手动复制。", {exact: true}).waitFor();
  assert.equal(await code.getAttribute("data-copied"), null);
  assert.equal(await clipboard.evaluate(state => state.asyncCalls), 1);
  await clipboard.evaluate(state => { state.allow = true; });
  await code.click();
  assert.equal(await code.getAttribute("data-copied"), "true");
  assert.equal(await view.locator("#notice").isHidden(), true);
  await clipboard.evaluate(() => {
    delete navigator.clipboard;
    delete document.execCommand;
  });
  await clipboard.dispose();
}

async function checkStreamingMarkdown(page, view, append) {
  const live = view.locator(".live-body");
  // Observe intermediate frames too. A correct final DOM can hide a flash of raw Markdown.
  const probe = await live.evaluateHandle(root => {
    let sawPipe = false;
    const observer = new MutationObserver(() => { sawPipe ||= root.textContent.includes("|"); });
    observer.observe(root, {subtree: true, childList: true, characterData: true});
    return () => { observer.disconnect(); return sawPipe; };
  });

  // With motion disabled the heading signals that the entire first chunk has been consumed.
  await page.emulateMedia({reducedMotion: "reduce"});
  await append("\n\n### 检查清单\n\n| 执行命令 | 结果 | 耗时 | 模式 | 范围 | 说明 |\n|---|---|--");
  await live.getByRole("heading", {name: "检查清单"}).waitFor();
  const headingStyle = el => [getComputedStyle(el).fontSize, getComputedStyle(el).color];
  const previewStyle = await live.locator("h4").evaluate(headingStyle);
  const table = live.locator(".md-table");
  assert.equal(await table.count(), 0);
  await page.emulateMedia({reducedMotion: "no-preference"});
  await append("-|---|---|---|\n");
  await table.getByRole("columnheader", {name: "说明"}).waitFor();
  assert.equal(await table.locator("th").count(), 6);
  assert.equal(await table.locator("tbody tr").count(), 0);

  await append("| `go vet` | ✅ 通");
  const result = table.locator("tbody tr").first().locator("td").nth(1);
  await result.filter({hasText: "✅ 通"}).waitFor();
  await append("过 | 1s | 本机 | 全部 | **无报错** |\n");
  await table.locator("strong").filter({hasText: "无报错"}).waitFor();
  assert.equal(await result.textContent(), "✅ 通过");

  const readState = await table.evaluateHandle(grid => {
    const row = grid.tBodies[0].rows[0];
    const wrap = grid.closest(".md-table-wrap");
    document.getSelection().selectAllChildren(row.querySelector("code"));
    wrap.scrollLeft = 40;
    const left = wrap.scrollLeft, width = row.cells[0].offsetWidth;
    return () => ({
      retained: grid.isConnected && grid.tBodies[0].rows[0] === row,
      selected: document.getSelection().toString(),
      scrolled: left > 0 && wrap.scrollLeft === left,
      stableWidth: row.cells[0].offsetWidth === width,
    });
  });
  await append("| `node --check ./scripts/sync-i18n.mjs` | 通过 | 2s | 本机 | 前端 | 已检查 |\n\n> 测试记录\n- 复查完成");
  await live.locator(".md-bullet").filter({hasText: "复查完成"}).waitFor();
  assert.equal(await live.locator("blockquote").textContent(), "测试记录");
  assert.equal(await table.locator("tbody tr").count(), 2);
  assert.equal(await probe.evaluate(stop => stop()), false, "live table exposed raw pipes");
  assert.deepEqual(await readState.evaluate(read => read()), {
    retained: true, selected: "go vet", scrolled: true, stableWidth: true,
  });
  await probe.dispose();
  await readState.dispose();

  await append("\n\n```sh\n  echo");
  const code = live.locator(".md-code pre code");
  await code.filter({hasText: "echo"}).waitFor();
  await code.evaluate(el => { el.dataset.marker = "open-fence"; });
  await append(" 'a | b'\n```\n\n**预览完成**");
  await live.locator("strong").filter({hasText: "预览完成"}).waitFor();
  assert.equal(await code.textContent(), "  echo 'a | b'");
  assert.equal(await code.getAttribute("data-marker"), "open-fence");
  await checkPanelCopy(view, live);

  const horizontal = await live.locator(".md-table-wrap").evaluate(el => el.scrollLeft);
  assert.ok(horizontal > 0);
  await append("", true);
  await view.locator(".result").getByText("节点已确认").waitFor();
  await view.locator(".live").waitFor({state: "hidden"});
  assert.equal(await view.locator(".result table").count(), 1);
  assert.equal(await view.locator(".turn table:visible").count(), 1);
  assert.equal(await view.locator(".result .md-table-wrap").evaluate(el => el.scrollLeft), horizontal);
  assert.deepEqual(await view.locator(".result .md-body h4").evaluate(headingStyle), previewStyle);
  await checkPanelCopy(view, view.locator(".result"));
}

async function checkRunningRowComputedColor(page, group, seq) {
  const iframeHandle = await page.locator("iframe").elementHandle();
  try {
    const contentFrame = await iframeHandle?.contentFrame();
    assert.ok(contentFrame, "panel iframe contentFrame missing");
    for (const theme of ["dark", "light"]) {
      await page.evaluate(next => window.notify({theme: next}), theme);
      await contentFrame.waitForFunction(expected => document.documentElement.style.colorScheme === expected, theme);
      const colors = await group.evaluate((el, targetSeq) => {
        const probe = colorExpr => {
          const tmp = document.createElement("span");
          tmp.style.color = colorExpr;
          document.body.append(tmp);
          const resolved = getComputedStyle(tmp).color;
          tmp.remove();
          return resolved;
        };
        const row = el.querySelector(`.event[data-seq="${targetSeq}"]`);
        return {
          fg: probe("var(--fg)"),
          muted: probe("var(--muted)"),
          warn: probe("var(--warn)"),
          row: getComputedStyle(row).color,
          code: getComputedStyle(row.querySelector("code")).color,
          pre: getComputedStyle(row.querySelector("pre")).color,
          time: getComputedStyle(row.querySelector("time")).color,
        };
      }, seq);
      assert.notEqual(colors.fg, colors.warn, `${theme}: foreground and warn colors must be distinct`);
      assert.equal(colors.row, colors.warn, `${theme}: running action row must compute to var(--warn)`);
      assert.equal(colors.code, colors.warn, `${theme}: running action tag must compute to var(--warn)`);
      assert.equal(colors.pre, colors.warn, `${theme}: running action summary must compute to var(--warn)`);
      assert.equal(colors.time, colors.muted, `${theme}: running action time must stay muted`);
    }
  } finally {
    await iframeHandle?.dispose();
  }
}

async function checkToolGroupToneIsolation(page, group) {
  assert.equal(await group.getAttribute("data-tone"), "error");
  const iframeHandle = await page.locator("iframe").elementHandle();
  try {
    const contentFrame = await iframeHandle?.contentFrame();
    assert.ok(contentFrame, "panel iframe contentFrame missing");
    for (const theme of ["dark", "light"]) {
      await page.evaluate(next => window.notify({theme: next}), theme);
      await contentFrame.waitForFunction(expected => document.documentElement.style.colorScheme === expected, theme);
      const colors = await group.evaluate(el => {
        const probe = colorExpr => {
          const tmp = document.createElement("span");
          tmp.style.color = colorExpr;
          document.body.append(tmp);
          const resolved = getComputedStyle(tmp).color;
          tmp.remove();
          return resolved;
        };
        const rowColor = seq => {
          const row = el.querySelector(`.event[data-seq="${seq}"]`);
          return {
            row: getComputedStyle(row).color,
            code: getComputedStyle(row.querySelector("code")).color,
            pre: getComputedStyle(row.querySelector("pre")).color,
            time: getComputedStyle(row.querySelector("time")).color,
          };
        };
        return {
          fg: probe("var(--fg)"),
          muted: probe("var(--muted)"),
          ok: probe("var(--ok)"),
          warn: probe("var(--warn)"),
          danger: probe("var(--danger)"),
          summary: getComputedStyle(el.querySelector(".tool-group-summary")).color,
          okRow: rowColor(2),
          reviewRow: rowColor(3),
          failedRow: rowColor(5),
          approvedRow: rowColor(6),
        };
      });
      assert.notEqual(colors.fg, colors.danger, `${theme}: foreground and danger colors must be distinct`);
      assert.equal(colors.summary, colors.danger, `${theme}: failed action-group summary must stay red`);
      assert.equal(colors.failedRow.row, colors.danger, `${theme}: failed command row must stay red`);
      assert.equal(colors.failedRow.code, colors.danger, `${theme}: failed command tag must stay red`);
      assert.equal(colors.failedRow.pre, colors.danger, `${theme}: failed command summary must stay red`);
      assert.equal(colors.okRow.row, colors.ok, `${theme}: merged completed command row must stay green`);
      for (const [label, sample] of [["reviewing", colors.reviewRow], ["approved", colors.approvedRow]]) {
        assert.equal(sample.row, colors.fg, `${theme}: unkeyed approval_auto (${label}) must inherit default foreground`);
        assert.equal(sample.code, colors.fg, `${theme}: unkeyed approval_auto (${label}) tag must inherit default foreground`);
        assert.equal(sample.pre, colors.fg, `${theme}: unkeyed approval_auto (${label}) summary must inherit default foreground`);
        assert.equal(sample.time, colors.muted, `${theme}: unkeyed approval_auto (${label}) time must stay muted`);
      }
    }
  } finally {
    await iframeHandle?.dispose();
  }
}

/**
 * Browser E2E checks for the side-panel UX optimizations:
 * 1) Default-collapsed consecutive tool-call groups with click-to-expand chevron;
 * 2) Animated 1->2->3 dot working indicator with stable DOM across polls;
 * 3) Pointer worker switching clears select focus outline without breaking keyboard focus;
 * 4) Adaptive progressive left-to-right/top-to-bottom streaming preview reveal.
 * 5) Streaming Markdown across side-panel updates and final answer confirmation.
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
        const answer = args.turn_id === "w1-t1" ? preview + "\n\n节点已确认" : "全部完成";
        return {data: {text: args.part === "prompt" ? "优化侧栏体验" : answer, complete: true}};
      }
      return {data: {}};
    },
  });

  // 1. Commentary is immediately visible; consecutive merged actions are collapsed by default.
  await view.getByText("阶段说明正文保持直接可见。").waitFor();
  const group = view.locator("details.tool-group");
  await group.waitFor();
  assert.equal(await group.evaluate(el => el.open), false, "action group must be collapsed by default");
  await group.locator(".tool-group-label").getByText("动作 · 2").waitFor();
  assert.equal(await view.getByText("Codex Guardian reviewing approval request...").isVisible(), false);

  // Clicking the dropdown summary expands actions, and subsequent polls preserve open state.
  await group.locator("summary").click();
  assert.equal(await group.evaluate(el => el.open), true);
  assert.equal(await group.locator(".event").count(), 2, "cmd-1 running+completed must render as 1 merged row");
  await view.getByText("Codex Guardian reviewing approval request...").waitFor();

  logs = [...logs, {seq: 5, item_id: "cmd-2", kind: "command", summary: "npm run typecheck", tool_status: "running"}];
  progress = "step-2";
  await page.evaluate(() => window.notify());
  await group.locator(".tool-group-label").getByText("动作 · 3 · 正在执行命令").waitFor();
  assert.equal(await group.evaluate(el => el.open), true, "poll append must preserve expanded state");
  assert.equal(await group.locator('.event[data-seq="5"]').getAttribute("data-tone"), "warn");
  await checkRunningRowComputedColor(page, group, 5);

  // Failed action updates the same row (data-seq="5") from warn to error in place without
  // leaking var(--danger) to sibling unkeyed approval_auto rows or successful rows.
  logs = [
    ...logs,
    {seq: 6, kind: "approval_auto", summary: "Automatic approval review approved (risk: low): Auto-review returned a low-risk allow decision."},
    {seq: 7, item_id: "cmd-2", kind: "command", summary: "npm run typecheck (120ms)", tool_status: "failed", exit_code: 1},
  ];
  await page.evaluate(() => window.notify());
  await group.locator(".tool-group-label").getByText("动作 · 4 · 1 项失败").waitFor();
  assert.equal(await group.locator(".event").count(), 4, "cmd-2 completion must update in place without adding a duplicate row");
  await checkToolGroupToneIsolation(page, group);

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
  await view.getByText(/第三行继续流畅推进到结尾。/).waitFor();
  await checkStreamingMarkdown(page, view, async (delta, complete = false) => {
    preview += delta;
    previewRev++;
    if (complete) state = "completed";
    await page.evaluate(() => window.notify());
  });
  assert.deepEqual(errors, []);
}

export async function checkIncrementalPreviewAndPaginatedScroll(page, mountHost) {
  const table1 = "| 文件路径 | 模块 | 阶段 | 预算 | 说明 |\n|---|---|---|---|---|\n| `service_panel_activity.go` | workers | 预览 | 2MiB | 增量实时预览首表验证横向溢出 |\n\n";
  const filler = "中文长输出正文用于跨越 32 KiB 预览分片以及 24 KiB 正式结果首屏边界。\n".repeat(420);
  const table2 = "\n| 文件路径 | 模块 | 阶段 | 预算 | 状态 |\n|---|---|---|---|---|\n| `desktop-panel-markdown.mjs` | panel | 分页 | 64KiB | 第二页表格同样触发横向滚动并在续读后恢复 |\n";
  const full = table1 + filler + table2;
  const fullBuf = Buffer.from(full, "utf8");
  assert.ok(fullBuf.length > 36000, `expected >36 KiB preview, got ${fullBuf.length}`);
  const splitAt = table1.length + Math.floor(filler.length / 2);
  const ansPage1 = full.slice(0, splitAt);
  const ansPage2 = full.slice(splitAt);

  let state = "running";
  let detailCalls = [];
  const {view, errors} = await mountHost(page, {
    call({name, arguments: args}) {
      if (name !== "panel_read") return {data: {ok: true}};
      if (args.action === "workers") {
        return {
          data: {
            preview_incremental: true,
            host: {id: "antigravity", name: "Antigravity", review_available: false, preview_incremental: true},
            workers: [{
              worker: {worker_id: "w-inc", workspace_root: "F:/Asterhand", alias: "codex-inc", harness_id: "codex", access_mode: "read_only", state: state === "completed" ? "idle" : "running"},
              summary: {turn_count: 1, turns_seconds: 12, wall_seconds: 12, attention_count: 0},
              latest: {worker_id: "w-inc", turn_id: "t-inc", turn_seq: 1, prompt_preview: "增量长预览测试", started_at: "2027-01-01T12:00:00Z", state, elapsed_seconds: 12},
            }],
            next_cursor: "",
          },
        };
      }
      if (args.action === "turns") {
        return {data: {turns: [{turn_id: "t-inc", turn_seq: 1, state, prompt_preview: "增量长预览测试"}], has_more: false}};
      }
      if (args.action === "detail") {
        detailCalls.push(args);
        if (state === "completed") {
          return {
            data: {
              turn: {turn_id: "t-inc", worker_id: "w-inc", harness_id: "codex", state: "completed"},
              activity: {preview: "", preview_id: "", preview_truncated: false, preview_revision: 0, commentaries: []},
              interactions: [],
            },
          };
        }
        if (args.preview_mode === "skip") {
          return {
            data: {
              turn: {turn_id: "t-inc", worker_id: "w-inc", harness_id: "codex", state: "running"},
              activity: {preview: "", preview_id: "", preview_truncated: false, preview_revision: 0, commentaries: []},
              interactions: [],
            },
          };
        }
        let start = 0;
        let delta = false;
        if (args.preview_cursor) {
          const [, off] = String(args.preview_cursor).split(":");
          start = Number(off);
          delta = true;
        }
        let end = Math.min(fullBuf.length, start + 20000);
        while (end > start && end < fullBuf.length && (fullBuf[end] & 0xc0) === 0x80) end--;
        return {
          data: {
            turn: {turn_id: "t-inc", worker_id: "w-inc", harness_id: "codex", state: "running"},
            activity: {
              preview: fullBuf.subarray(start, end).toString("utf8"),
              preview_id: "seg-long",
              preview_delta: delta,
              preview_cursor: `1:${end}`,
              preview_has_more: end < fullBuf.length,
              preview_truncated: false,
              preview_revision: 1,
              commentaries: [],
            },
            interactions: [],
          },
        };
      }
      if (args.action === "logs") return {data: {entries: [], has_more: false}};
      if (args.action === "result") {
        if (args.part === "prompt") return {data: {text: "增量长预览测试", complete: true}};
        if (!args.cursor) return {data: {text: ansPage1, complete: false, next_cursor: String(Buffer.byteLength(ansPage1))}};
        return {data: {text: ansPage2, complete: true}};
      }
      return {data: {}};
    },
  });

  await view.locator(".live-body").getByText("第二页表格同样触发横向滚动并在续读后恢复").waitFor();
  assert.ok(detailCalls.some(c => c.preview_mode === "incremental" && c.preview_cursor), "expected incremental cursor catch-up");
  assert.equal(await view.locator(".live small[data-i18n='web.desktop_panel.truncated']").isVisible(), false, ">36 KiB preview must not show truncated notice");

  const liveWraps = view.locator(".live-body .md-table-wrap");
  assert.equal(await liveWraps.count(), 2);
  await liveWraps.nth(0).evaluate(el => { el.scrollLeft = 42; });
  await liveWraps.nth(1).evaluate(el => { el.scrollLeft = 64; });
  assert.equal(await liveWraps.nth(0).evaluate(el => el.scrollLeft), 42, "table 1 must actually overflow horizontally");
  assert.equal(await liveWraps.nth(1).evaluate(el => el.scrollLeft), 64, "table 2 must actually overflow horizontally");

  state = "completed";
  await page.evaluate(() => window.notify());
  await view.locator(".result .md-table-wrap").first().waitFor();
  assert.equal(await view.locator(".live").isVisible(), false);
  const resWraps = view.locator(".result .md-table-wrap");
  assert.equal(await resWraps.count(), 1);
  assert.equal(await resWraps.nth(0).evaluate(el => el.scrollLeft), 42);

  await resWraps.nth(0).evaluate(el => { el.scrollLeft = 70; });
  await view.locator(".result button[data-i18n='web.workers.load_rest']").click();
  await view.locator(".result").getByText("第二页表格同样触发横向滚动并在续读后恢复").waitFor();
  assert.equal(await resWraps.count(), 2);
  assert.equal(await resWraps.nth(0).evaluate(el => el.scrollLeft), 70);
  assert.equal(await resWraps.nth(1).evaluate(el => el.scrollLeft), 64);
  assert.deepEqual(errors, []);
}
