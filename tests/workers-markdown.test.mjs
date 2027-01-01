import test from "node:test";
import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {getLocale, setLocale} from "../web/sharedweb/i18n.mjs";
import {
  MAX_WORKER_COPY_BYTES,
  MAX_WORKER_RICH_TEXT_LENGTH,
  renderWorkerMarkdownBlock,
} from "../web/sharedweb/workers-markdown.mjs";
import {createTurnTimeline} from "../web/workers-timeline.mjs";
import {
  MAX_CELL_BREAKS,
  MAX_MESSAGE_TABLE_CELLS,
  MAX_TABLE_COLS,
  MAX_TABLE_ROWS,
} from "../web/sharedassets/markdown-table.mjs";
import {RenderNode, rendererDocument, withClass} from "./chat-renderer-fixture.mjs";

function byTag(root, tag) {
  const upper = tag.toUpperCase();
  return root.querySelectorAll("*").filter(n => n.tagName.toUpperCase() === upper);
}

function attachQueryHelpers(node) {
  node.querySelector = selector => {
    const cls = selector.startsWith(".") ? selector.slice(1) : "";
    for (const c of node.children) {
      if (cls && c.className.split(/\s+/).includes(cls)) return c;
      const found = c.querySelector?.(selector);
      if (found) return found;
    }
    return null;
  };
  return node;
}

function installOrderedWebDocument(t) {
  const prev = globalThis.document;
  const make = (tag, text = "") => attachQueryHelpers(new RenderNode(tag, text));
  globalThis.document = {
    documentElement: {lang: "zh-CN"},
    createElement: tag => make(tag),
    createElementNS: (_ns, tag) => make(tag),
    createTextNode: text => make("#text", text),
    createDocumentFragment: () => make("#fragment"),
  };
  t.after(() => {
    if (prev === undefined) delete globalThis.document;
    else globalThis.document = prev;
  });
}

test("renders worker result GFM pipe table with inline code paths, copy bar, and trailing prose", async t => {
  rendererDocument(t);
  const prevLocale = getLocale();
  t.after(() => setLocale(prevLocale));
  setLocale("zh-CN");

  const tableLines = [
    "| # | 修复 | 文件 |",
    "|---|---|---|",
    "| 1 | DNS 与拨号合计最多 10 秒，`http.Transport` 回归覆盖 `CancelCall`。 | `internal/workspace/web_ssrf.go`、`internal/workspace/web_service.go` |",
    "| 2 | 搜索 `url` 与抓取 `final_url` 输出规范化 `URL.href`。 | `internal/executor/workspaceplugin/web.mjs` |",
  ];
  const text = [
    "7 项审查修复已完成。`go vet` 和交叉构建均通过。",
    "",
    ...tableLines,
    "",
    "补充说明：其余模块无需调整。",
  ].join("\n");

  const copied = [];
  const errors = [];
  const box = renderWorkerMarkdownBlock(text, "worker-answer-block", {
    copy: async value => { copied.push(value); },
    onError: key => errors.push(key),
    copiedResetMs: 20,
  });

  assert.ok(box.className.split(" ").includes("md-body"));
  assert.ok(box.className.split(" ").includes("worker-rich-block"));
  assert.ok(box.className.split(" ").includes("worker-answer-block"));

  const blocks = withClass(box, "md-table-block");
  const bars = withClass(box, "md-table-bar");
  const wraps = withClass(box, "md-table-wrap");
  assert.equal(blocks.length, 1);
  assert.equal(bars.length, 1);
  assert.equal(wraps.length, 1);

  const ths = byTag(wraps[0], "th");
  assert.deepEqual(ths.map(n => n.textContent), ["#", "修复", "文件"]);
  assert.ok(ths.every(n => n.getAttribute("scope") === "col"));

  const rows = byTag(byTag(wraps[0], "tbody")[0], "tr");
  assert.equal(rows.length, 2);
  assert.deepEqual(
    byTag(rows[0], "code").map(n => n.textContent),
    ["http.Transport", "CancelCall", "internal/workspace/web_ssrf.go", "internal/workspace/web_service.go"],
  );

  const paragraphs = byTag(box, "p");
  assert.equal(paragraphs.length, 2);
  assert.equal(paragraphs[1].textContent, "补充说明：其余模块无需调整。");

  const copyBtn = byTag(bars[0], "button")[0];
  assert.equal(copyBtn.textContent, "复制表格");
  copyBtn.listeners.get("click")();
  await new Promise(r => setTimeout(r, 5));
  assert.deepEqual(copied, [tableLines.join("\n")]);
  assert.deepEqual(errors, []);
  assert.equal(copyBtn.textContent, "已复制");
  assert.equal(copyBtn.dataset.copied, "true");

  await new Promise(r => setTimeout(r, 30));
  assert.equal(copyBtn.textContent, "复制表格");
  assert.equal(copyBtn.dataset.copied, undefined);
});

test("supports alignments, escaped pipes, CRLF fenced code blocks, and keeps shell $vars literal", t => {
  rendererDocument(t);
  const text = [
    "执行 `$env:PATH` 与 $env:HOME 和 ($a) / ($b) 不应被识别为公式。",
    "",
    "左 | 中 | 右 | 默认",
    ":--- | :---: | ---: | ---",
    String.raw`a \| b | ` + "`" + String.raw`FLAG_A \| FLAG_B` + "` | `x | y` | $1 / $2",
    "",
    "```powershell\r\n| not | a | table |\r\n|---|---|---|\r\n| 1 | 2 | 3 |\r\n```",
  ].join("\n");

  const copied = [];
  const box = renderWorkerMarkdownBlock(text, "worker-prompt-block", {
    copy: value => { copied.push(value); },
  });

  assert.equal(withClass(box, "md-math-source").length, 0);
  assert.equal(withClass(box, "md-table-block").length, 1);
  assert.equal(withClass(box, "md-code").length, 1);

  const ths = byTag(withClass(box, "md-table-wrap")[0], "th");
  assert.deepEqual(ths.map(n => n.getAttribute("data-align")), ["left", "center", "right", null]);

  const cells = byTag(byTag(withClass(box, "md-table-wrap")[0], "tbody")[0], "td");
  assert.equal(cells[0].textContent, "a | b");
  assert.equal(byTag(cells[1], "code")[0].textContent, "FLAG_A | FLAG_B");
  assert.equal(byTag(cells[2], "code")[0].textContent, "x | y");
  assert.equal(cells[3].textContent, "$1 / $2");

  const codeBtn = byTag(withClass(box, "md-code-bar")[0], "button")[0];
  codeBtn.listeners.get("click")();
  assert.deepEqual(copied, ["| not | a | table |\r\n|---|---|---|\r\n| 1 | 2 | 3 |"]);
});

test("tilde fences preserve the copy source and close only with enough matching markers", t => {
  rendererDocument(t);
  const copied = [];
  const source = "A   B\n~~~\n```\n| a | b |\n|---|---|";
  const box = renderWorkerMarkdownBlock("~~~~ c# example.cs\n" + source + "\n~~~~~\nAfter", "result", {
    copy: value => copied.push(value),
  });
  assert.equal(byTag(box, "pre").length, 1);
  assert.equal(byTag(box, "pre")[0].textContent, source);
  assert.equal(byTag(box, "table").length, 0);
  assert.equal(byTag(box, "p").at(-1).textContent, "After");
  const bar = withClass(box, "md-code-bar")[0];
  assert.equal(byTag(bar, "span")[0].textContent, "c#");
  byTag(bar, "button")[0].listeners.get("click")();
  assert.deepEqual(copied, [source]);
});

test("whitelists bare <br> inside table cells while neutralizing HTML/XSS and enforcing break budget", t => {
  rendererDocument(t);
  const manyBreaks = Array.from({length: MAX_CELL_BREAKS + 4}, (_, i) => `R${i}`).join("<br/>");
  const text = [
    "普通段落 <br> 保持原样。",
    "",
    "| 项目 | 说明 |",
    "|---|---|",
    "| 换行 | 行一<br>行二<br/>行三<BR />**粗1<br>粗2** |",
    "| 恶意 | <br onclick=\"alert(1)\"><script>alert(1)</script><img src=x onerror=alert(1)><a href=\"javascript:1\">x</a> |",
    `| 超限 | ${manyBreaks} |`,
    "",
    "<table><tr><td>raw html</td></tr></table>",
  ].join("\n");

  const box = renderWorkerMarkdownBlock(text, "worker-answer-block");
  assert.equal(byTag(box, "table").length, 1);
  assert.equal(byTag(box, "script").length, 0);
  assert.equal(byTag(box, "img").length, 0);
  assert.equal(byTag(box, "a").length, 0);
  assert.equal(byTag(byTag(box, "p")[0], "br").length, 0);

  const bodyRows = byTag(byTag(box, "tbody")[0], "tr");
  assert.equal(byTag(bodyRows[0], "br").length, 4);
  assert.equal(byTag(bodyRows[1], "br").length, 0);
  assert.match(bodyRows[1].textContent, /<br onclick="alert\(1\)"><script>alert\(1\)<\/script>/);
  assert.equal(byTag(bodyRows[2], "br").length, MAX_CELL_BREAKS);
});

test("enforces 64 KiB copy limit and reports copy failure without throwing", async t => {
  rendererDocument(t);
  const hugeCode = "```txt\n" + "x".repeat(MAX_WORKER_COPY_BYTES + 16) + "\n```";
  // Use smaller text length with >64 KiB UTF-8 (3-byte CJK chars stay below 65536 chars!)
  const cjkBlock = "```txt\n" + "中".repeat(22000) + "\n```";
  assert.ok(cjkBlock.length < MAX_WORKER_RICH_TEXT_LENGTH);

  const errors = [];
  let called = 0;
  const overBox = renderWorkerMarkdownBlock(cjkBlock, "worker-answer-block", {
    copy: () => { called++; },
    onError: key => errors.push(key),
  });
  byTag(withClass(overBox, "md-code-bar")[0], "button")[0].listeners.get("click")();
  assert.equal(called, 0);
  assert.deepEqual(errors, ["web.workers.copy_limit"]);

  const failErrors = [];
  const failBox = renderWorkerMarkdownBlock("| A | B |\n|---|---|\n| 1 | 2 |", "worker-answer-block", {
    copy: () => Promise.reject(new Error("denied")),
    onError: key => failErrors.push(key),
  });
  byTag(withClass(failBox, "md-table-bar")[0], "button")[0].listeners.get("click")();
  await new Promise(r => setTimeout(r, 5));
  assert.deepEqual(failErrors, ["web.workers.copy_failed"]);

  // Verify oversized >65536 chars degrades to plain <pre> without injecting extra buttons inside the block.
  const plainBox = renderWorkerMarkdownBlock(hugeCode, "worker-answer-block");
  assert.equal(withClass(plainBox, "md-plain-text").length, 1);
  assert.equal(byTag(plainBox, "button").length, 0);
  assert.equal(plainBox.textContent, hugeCode);
});

test("falls back cleanly when table exceeds column, row, or total cell budgets", t => {
  rendererDocument(t);
  const wideCols = MAX_TABLE_COLS + 1;
  const wideTable = [
    "| " + Array.from({length: wideCols}, (_, i) => `C${i}`).join(" | ") + " |",
    "| " + Array.from({length: wideCols}, () => "---").join(" | ") + " |",
    "| " + Array.from({length: wideCols}, (_, i) => `V${i}`).join(" | ") + " |",
  ].join("\n");
  const wideBox = renderWorkerMarkdownBlock(wideTable, "worker-answer-block");
  assert.equal(byTag(wideBox, "table").length, 0);
  assert.match(wideBox.textContent, /C0/);

  const longRows = [
    "| A | B |",
    "|---|---|",
    ...Array.from({length: MAX_TABLE_ROWS + 1}, (_, i) => `| r${i} | v${i} |`),
  ].join("\n");
  const longBox = renderWorkerMarkdownBlock(longRows, "worker-answer-block");
  assert.equal(byTag(longBox, "table").length, 0);
  assert.match(longBox.textContent, /r0/);

  const chunk = [
    "| A | B | C | D | E |",
    "|---|---|---|---|---|",
    ...Array.from({length: 119}, (_, i) => `| ${i} | 1 | 2 | 3 | 4 |`),
  ].join("\n");
  const multi = `${chunk}\n\n${chunk}\n\n${chunk}`;
  const multiBox = renderWorkerMarkdownBlock(multi, "worker-answer-block");
  const renderedCells = byTag(multiBox, "th").length + byTag(multiBox, "td").length;
  assert.equal(byTag(multiBox, "table").length, 2);
  assert.ok(renderedCells <= MAX_MESSAGE_TABLE_CELLS);
});

test("timeline renders prompt/answer/partial tables across 32 KiB+ loadRest, keeps VCS snapshot plain, and relocalizes bars", async t => {
  installOrderedWebDocument(t);
  const prevLocale = getLocale();
  t.after(() => setLocale(prevLocale));
  setLocale("zh-CN");

  const pad = "说明文字".repeat(3500); // 14,000 chars (~42 KiB UTF-8, > 32 KiB single page, < 65536 char budget)
  const answerPage1 = `${pad}\n\n| 列A | 列B |\n|---|---|\n| 第一行`;
  const answerPage2 = ` | 值1 |\n| 第二行 | 值2 |`;
  const promptText = "| 任务 | 目标 |\n|---|---|\n| 检查 | `web/workers.css` |";
  const turn1 = {
    turn_id: "t1",
    worker_id: "w1",
    turn_seq: 2,
    state: "completed",
    prompt_bytes: promptText.length,
    started_at: "2026-12-06T10:00:00Z",
    after_vcs: {
      vcs: "git",
      branch: "main",
      head_commit: "abc1234",
      changed_files: ["|not|table|", "---", "*glob*.txt", "`tick`.go"],
    },
  };
  const turn2 = {
    turn_id: "t2",
    worker_id: "w1",
    turn_seq: 1,
    state: "running",
    prompt_bytes: 0,
    partial_output: "| 阶段 | 状态 |\n|---|---|\n| 校验 | 进行中 |",
    started_at: "2026-12-06T09:59:00Z",
  };

  const api = async url => {
    if (url.includes("turn_id=t1") && url.includes("part=prompt")) return {text: promptText, complete: true};
    if (url.includes("turn_id=t1") && url.includes("cursor=p2")) return {text: answerPage2, complete: true};
    if (url.includes("turn_id=t1")) return {turn: turn1, entries: [], result: {text: answerPage1, complete: false, next_cursor: "p2"}};
    if (url.includes("turn_id=t2")) return {turn: turn2, entries: []};
    throw new Error(`unexpected url ${url}`);
  };

  const copied = [];
  const tl = createTurnTimeline({api, workerID: "w1", copy: value => copied.push(value)});
  await tl.applyFirstPage({turns: [turn1, turn2]});
  tl.render(true);

  // Running turn t2 auto-expands first; also expand t1 to inspect prompt, VCS, and paginated answer.
  const turnRows = withClass(tl.root, "worker-turn-row");
  turnRows[0].listeners.get("click")();
  await new Promise(r => setTimeout(r, 20));

  const promptBlock = withClass(tl.root, "worker-prompt-block")[0];
  const answerBlocks = withClass(tl.root, "worker-answer-block");
  const vcsBox = withClass(tl.root, "worker-vcs-box")[0];

  assert.equal(byTag(promptBlock, "table").length, 1, "prompt renders GFM table");
  assert.equal(byTag(answerBlocks[0], "table").length, 1, "paginated half-row answer renders GFM table");
  assert.equal(byTag(answerBlocks[1], "table").length, 1, "partial_output fallback renders GFM table");
  assert.equal(byTag(vcsBox, "table").length, 0, "worktree snapshot must stay plain text");
  assert.equal(byTag(vcsBox, "code").length, 0, "worktree snapshot must not parse backticks");
  assert.equal(byTag(vcsBox, "em").length, 0, "worktree snapshot must not parse asterisks");

  // Click loadRest to merge page 2 across > 32 KiB boundary and verify full 2-row table renders.
  const loadRestBtn = withClass(tl.root, "worker-load-rest")[0];
  loadRestBtn.listeners.get("click")();
  await new Promise(r => setTimeout(r, 20));

  const mergedAnswer = withClass(tl.root, "worker-answer-block")[0];
  const mergedRows = byTag(byTag(mergedAnswer, "tbody")[0], "tr");
  assert.equal(mergedRows.length, 2);
  assert.equal(byTag(mergedRows[0], "td")[1].textContent, "值1");
  assert.equal(byTag(mergedRows[1], "td")[1].textContent, "值2");

  // Language switch updates table bar labels in place.
  setLocale("en-US");
  tl.invalidateLocale();
  tl.render(true);
  const enBar = withClass(withClass(tl.root, "worker-prompt-block")[0], "md-table-bar")[0];
  assert.equal(byTag(enBar, "span")[0].textContent, "Table");
  assert.equal(byTag(enBar, "button")[0].textContent, "Copy table");
  tl.dispose();
});

test("shared markdown.css and workers.css preserve table bar button reset, forced-colors, and heading scoping", () => {
  const mdCss = readFileSync(new URL("../web/sharedassets/markdown.css", import.meta.url), "utf8");
  const workersCss = readFileSync(new URL("../web/workers.css", import.meta.url), "utf8");

  assert.ok(mdCss.includes(".md-table-block"), "shared markdown.css defines table block");
  assert.ok(mdCss.includes(".md-table th::after"), "shared markdown.css preserves min-width column strut");
  assert.ok(mdCss.includes(".md-code-bar button, .md-table-bar button"), "toolbar buttons override global Web primary button");
  assert.ok(mdCss.includes("box-shadow: none; filter: none;"), "toolbar buttons clear Web primary button shadow/filter");
  assert.ok(mdCss.includes("@media (forced-colors: active)"), "shared markdown.css supports high contrast mode");
  assert.ok(workersCss.includes(".worker-turn-detail > h4, .worker-vcs-box > h4"), "section heading selector must not override Markdown headings inside rich blocks");
});
