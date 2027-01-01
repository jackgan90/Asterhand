import test from "node:test";
import assert from "node:assert/strict";

import {readFileSync} from "node:fs";
import {installTimelineDOM as installFakeDOM, defer} from "./workers-fixture.mjs";

test("P2: completed turn with >100 logs continues paginating until has_more=false and then stops", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "log-heavy", harness_id: "codex", access_mode: "read_only", state: "idle", workspace_root: "F:\\proj"};
  const t1 = {turn_id: "turn_logs", worker_id: "w1", turn_seq: 1, state: "completed", started_at: "2026-11-21T09:00:00Z"};
  const allLogs = Array.from({length: 220}, (_, i) => ({seq: i + 1, kind: "tool", summary: `L${i + 1}`}));
  let logCalls = 0;

  const api = async (url) => {
    if (url.startsWith("/api/workers/list")) return {items: [w1]};
    if (url.startsWith("/api/workers/get")) return {worker: w1, turns: [t1]};
    if (url.startsWith("/api/workers/logs")) {
      logCalls++;
      const m = /after_seq=(\d+)/.exec(url);
      const after = m ? Number(m[1]) : 0;
      const slice = allLogs.filter(e => e.seq > after).slice(0, 100);
      const hasMore = after + slice.length < allLogs.length;
      return {turn: t1, entries: slice, has_more: hasMore};
    }
    throw new Error("unexpected url " + url);
  };

  const panel = workersPanel({
    api,
    post: async () => ({}),
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  await panel.open();
  const detailEl = byId.get("workers-detail");
  const logBox = detailEl.querySelector(".worker-logs-box");
  logBox.scrollTop = 140;
  assert.equal(logBox.children.length, 100);
  assert.ok(detailEl.querySelector(".worker-load-more-logs"), "expected Load more logs button when has_more=true");

  await panel.refreshIfOpen(); // fetches 101..200
  assert.equal(logBox.children.length, 200);
  assert.equal(detailEl.querySelector(".worker-logs-box"), logBox, "log box node must stay in-place");
  assert.equal(logBox.scrollTop, 140);

  await panel.refreshIfOpen(); // fetches 201..220 (has_more=false)
  assert.equal(logBox.children.length, 220);
  assert.equal(detailEl.querySelector(".worker-load-more-logs"), null, "button removed once all logs loaded");
  assert.equal(logCalls, 3);

  await panel.refreshIfOpen(); // terminal & has_more=false -> zero extra requests!
  assert.equal(logCalls, 3, "completed turn with all logs loaded must stop polling logs");
  panel.stop();
});

test("P2/P3: failed turn paginates partial output, prompt loadRest preserves scrollTop, and prompt CSS max-height wins", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "partial-worker", harness_id: "codex", access_mode: "read_only", state: "idle", workspace_root: "F:\\proj"};
  const t1 = {turn_id: "t_part", worker_id: "w1", turn_seq: 1, state: "failed", prompt_bytes: 40, started_at: "2026-11-21T09:00:00Z"};

  const api = async (url) => {
    if (url.startsWith("/api/workers/list")) return {items: [w1]};
    if (url.startsWith("/api/workers/get")) return {worker: w1, turns: [t1]};
    if (url.startsWith("/api/workers/logs")) {
      return {
        turn: t1,
        entries: [],
        result: {text: "PARTIAL_HEAD_", partial: true, complete: false, next_cursor: "13"},
      };
    }
    if (url.startsWith("/api/workers/result") && url.includes("part=prompt")) {
      if (url.includes("cursor=12")) return {text: "PROMPT_TAIL", part: "prompt", complete: true};
      return {text: "PROMPT_HEAD_", part: "prompt", complete: false, next_cursor: "12"};
    }
    if (url.startsWith("/api/workers/result") && url.includes("cursor=13")) {
      return {text: "PARTIAL_TAIL", partial: true, complete: true};
    }
    throw new Error("unexpected url " + url);
  };

  const panel = workersPanel({
    api,
    post: async () => ({}),
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  await panel.open();
  const detailEl = byId.get("workers-detail");
  assert.match(detailEl.textContent, /部分输出|Partial output/);
  assert.doesNotMatch(detailEl.textContent, /结果正文/);

  const promptPre = detailEl.querySelector(".worker-prompt-block");
  const answerPre = detailEl.querySelector(".worker-answer-block");
  promptPre.scrollTop = 420;
  answerPre.scrollTop = 310;

  const restBtns = detailEl.querySelectorAll(".worker-load-rest");
  assert.equal(restBtns.length, 2, "expected load-rest buttons for both prompt and partial output");
  restBtns[0].click();
  restBtns[1].click();
  await new Promise(r => setTimeout(r, 20));

  const promptAfter = detailEl.querySelector(".worker-prompt-block");
  const answerAfter = detailEl.querySelector(".worker-answer-block");
  assert.equal(promptAfter.textContent, "PROMPT_HEAD_PROMPT_TAIL");
  assert.equal(answerAfter.textContent, "PARTIAL_HEAD_PARTIAL_TAIL");
  assert.equal(promptAfter.scrollTop, 420, "prompt scrollTop must not reset to 0 on loadRest");
  assert.equal(answerAfter.scrollTop, 310, "partial output scrollTop must not reset to 0 on loadRest");

  const css = readFileSync(new URL("../web/workers.css", import.meta.url), "utf8");
  const desktop = readFileSync(new URL("../web/management-workers.css", import.meta.url), "utf8");
  assert.ok(desktop.includes(".workers-workspace .worker-rich-block.worker-prompt-block { max-height: 200px; }"));
  assert.ok(desktop.includes(".workers-workspace .worker-rich-block.worker-answer-block { max-height: min(460px, 50vh); }"));
  assert.doesNotMatch(desktop, /\.worker-(?:code-block|rich-block|logs-box)[^{]*\{[^}]*overscroll-behavior/);
  const richIdx = css.indexOf(".worker-rich-block {");
  const promptIdx = css.indexOf(".worker-rich-block.worker-prompt-block { max-height: 160px; }");
  const answerIdx = css.indexOf(".worker-rich-block.worker-answer-block { max-height: 340px; }");
  assert.ok(richIdx >= 0 && promptIdx > richIdx, "prompt max-height rule must have higher specificity and follow .worker-rich-block");
  assert.ok(answerIdx > richIdx, "answer max-height rule must have higher specificity and follow .worker-rich-block");
  const ruleOf = sel => { const i = css.indexOf(`${sel} {`); assert.ok(i >= 0, `missing ${sel}`); return css.slice(i, css.indexOf("}", i) + 1); };
  assert.ok(!ruleOf(".worker-code-block").includes("overscroll-behavior") && !ruleOf(".worker-rich-block").includes("overscroll-behavior") && !ruleOf(".worker-logs-box").includes("overscroll-behavior"), "inner blocks must chain scroll");
  for (const outer of [".workers-dialog", ".workers-list", ".workers-archive-results", ".workers-detail"]) assert.ok(ruleOf(outer).includes("overscroll-behavior: contain"));
  assert.ok(ruleOf(".worker-turns-head").includes("position: sticky; top: 0;") && ruleOf(".worker-turns-head").includes("var(--bg)"));
  assert.ok(ruleOf(".worker-turn-item").includes("scroll-margin-top:") && css.slice(css.indexOf("@media (max-width: 780px)")).includes("position: static;"));
  panel.stop();
});

test("R1 & R4: incremental log refresh preserves in-flight answer continuation, and mid-pagination expiry warns clearly", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "r1-r4", harness_id: "codex", access_mode: "read_only", state: "idle", workspace_root: "F:\\proj"};
  const t1 = {turn_id: "turn_r1", worker_id: "w1", turn_seq: 1, state: "completed", prompt_bytes: 40000, started_at: "2026-11-21T09:00:00Z", answer_available: true};
  const firstAns = "A".repeat(16384);
  const restAns = "B".repeat(8192);
  const firstPrompt = "P".repeat(32768);

  let holdAnswerRest = null;
  let logCalls = 0;
  const api = async (url) => {
    if (url.startsWith("/api/workers/list")) return {items: [w1]};
    if (url.startsWith("/api/workers/get")) return {worker: w1, turns: [t1]};
    if (url.startsWith("/api/workers/logs")) {
      logCalls++;
      if (logCalls === 1) {
        return {
          turn: t1,
          entries: Array.from({length: 100}, (_, i) => ({seq: i + 1, kind: "tool", summary: `L${i + 1}`})),
          has_more: true,
          result: {text: firstAns, complete: false, next_cursor: "16384"},
        };
      }
      return {
        turn: t1,
        entries: [{seq: 101, kind: "tool", summary: "L101"}],
        has_more: false,
        result: {text: firstAns, complete: false, next_cursor: "16384"},
      };
    }
    if (url.startsWith("/api/workers/result") && url.includes("part=prompt")) {
      if (url.includes("cursor=32768")) {
        // R4: detail expired before second page was fetched!
        return {text: "", part: "prompt", expired: true, complete: true};
      }
      return {text: firstPrompt, part: "prompt", complete: false, next_cursor: "32768"};
    }
    if (url.startsWith("/api/workers/result") && url.includes("cursor=16384")) {
      await holdAnswerRest.promise;
      return {text: restAns, complete: true};
    }
    throw new Error("unexpected url " + url);
  };

  const panel = workersPanel({
    api,
    post: async () => ({}),
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  await panel.open();
  const detailEl = byId.get("workers-detail");
  holdAnswerRest = defer();

  // Start answer continuation (held in flight), then let incremental log poll finish first!
  const restBtns = detailEl.querySelectorAll(".worker-load-rest");
  assert.equal(restBtns.length, 2);
  restBtns[1].click(); // answer loadRest
  await new Promise(r => setTimeout(r, 5));

  await panel.refreshIfOpen(); // fetches log #101 + identical 16 KiB result first page
  holdAnswerRest.resolve();
  await new Promise(r => setTimeout(r, 20));

  const answerPre = detailEl.querySelector(".worker-answer-block");
  assert.equal(answerPre.textContent.length, firstAns.length + restAns.length, "R1: log poll must not clobber in-flight answer continuation");

  // R4: click prompt loadRest -> receives expired=true, must retain 32 KiB prefix AND show expiry warning!
  const promptRestBtn = detailEl.querySelector(".worker-load-rest");
  assert.ok(promptRestBtn);
  promptRestBtn.click();
  await new Promise(r => setTimeout(r, 20));

  assert.equal(detailEl.querySelector(".worker-load-rest"), null);
  assert.equal(detailEl.querySelector(".worker-prompt-block").textContent.length, 32768);
  assert.match(detailEl.textContent, /剩余内容已按保留策略清理|Remaining content was removed/);
  panel.stop();
});

test("fourth-review regression: concurrent loadRest arriving after log expiry reconciles final vs middle page cleanly", async () => {
  const {workersPanel} = await import("../web/workers-panel.mjs");
  const w1 = {worker_id: "w1", alias: "r4-expiry", harness_id: "codex", access_mode: "read_only", state: "idle", workspace_root: "F:\\proj"};
  const prefix = "A".repeat(16 * 1024);

  for (const lastPage of [true, false]) {
    const byId = installFakeDOM();
    const holdResult = defer();
    const requested = defer();
    const suffix = "B".repeat(lastPage ? 8192 : 32768);
    const totalBytes = prefix.length + suffix.length + (lastPage ? 0 : 1024);
    const turn = {
      turn_id: "t_conc",
      worker_id: "w1",
      turn_seq: 1,
      state: "completed",
      answer_available: true,
      result_bytes: totalBytes,
      started_at: "2026-11-21T09:00:00Z",
    };

    const api = async (url) => {
      if (url.startsWith("/api/workers/list")) return {items: [w1]};
      if (url.startsWith("/api/workers/get")) return {worker: w1, turns: [turn]};
      if (url.startsWith("/api/workers/logs")) {
        if (!url.includes("after_seq=")) {
          return {
            turn,
            entries: Array.from({length: 100}, (_, i) => ({seq: i + 1, kind: "tool", summary: "ok"})),
            has_more: true,
            result: {text: prefix, complete: false, total_bytes: totalBytes, next_cursor: String(prefix.length)},
          };
        }
        return {
          turn,
          entries: [{seq: 101, kind: "tool", summary: "done"}],
          has_more: false,
          result: {text: "", complete: true, expired: true, total_bytes: totalBytes},
        };
      }
      if (url.startsWith("/api/workers/result")) {
        requested.resolve();
        await holdResult.promise;
        return {
          text: suffix,
          complete: lastPage,
          total_bytes: totalBytes,
          next_cursor: lastPage ? "" : String(prefix.length + suffix.length),
        };
      }
      throw new Error("unexpected url " + url);
    };

    const panel = workersPanel({
      api,
      post: async () => ({}),
      listen: (t, e, cb) => t.addEventListener(e, cb),
      session: () => ({active: true}),
      notice: err => { throw new Error(String(err)); },
    });

    await panel.open();
    const detailEl = byId.get("workers-detail");
    detailEl.querySelector(".worker-load-rest").click();
    await requested.promise;

    // Incremental log poll arrives first and marks result expired while loadRest is in flight.
    await panel.refreshIfOpen();

    // Now deliver the in-flight continuation page.
    holdResult.resolve();
    await new Promise(r => setTimeout(r, 20));

    assert.equal(detailEl.querySelector(".worker-answer-block").textContent, prefix + suffix);
    assert.equal(detailEl.querySelector(".worker-load-rest"), null, "loadRest button must stay hidden once server reported expiry");
    if (lastPage) {
      assert.match(detailEl.textContent, /完整结果正文已按保留策略清理|full result was removed/);
      assert.doesNotMatch(detailEl.textContent, /仅保留已加载前缀|loaded prefix only/, "late final page delivered all bytes and must clear prefix warning");
    } else {
      assert.match(detailEl.textContent, /仅保留已加载前缀|loaded prefix only/, "late middle page still lacks trailing bytes and must keep prefix warning");
    }
    panel.stop();
  }
});

test("Web turn logs merge actions by item_id across all 4 harnesses, strip legacy ACP suffixes, and reuse DOM across terminal/answer/locale changes", async () => {
  const {workersPanel} = await import("../web/workers-panel.mjs");
  const {setLocale, getLocale} = await import("../web/sharedweb/i18n.mjs");
  const prevLocale = getLocale();
  setLocale("zh-CN");
  try {
    // 1. Codex turn: same item_id running -> failed updates in-place (1 row),
    //    then terminal transition + answer arrival + locale switch all preserve the exact logBox & row DOM nodes.
    const byIdCodex = installFakeDOM();
    const wCodex = {worker_id: "w_codex", alias: "codex-web", harness_id: "codex", access_mode: "read_only", state: "running", workspace_root: "F:\\proj"};
    let tState = "running";
    let resultObj = null;
    let codexCalls = 0;
    const codexPanel = workersPanel({
      api: async (url) => {
        if (url.startsWith("/api/workers/list")) return {items: [{...wCodex, state: tState === "completed" ? "idle" : "running"}]};
        if (url.startsWith("/api/workers/get")) {
          return {worker: {...wCodex, state: tState === "completed" ? "idle" : "running"}, turns: [{turn_id: "t_codex", worker_id: "w_codex", harness_id: "codex", turn_seq: 1, state: tState, started_at: "2026-11-21T09:00:00Z"}]};
        }
        if (url.startsWith("/api/workers/logs")) {
          codexCalls++;
          const turn = {turn_id: "t_codex", worker_id: "w_codex", harness_id: "codex", turn_seq: 1, state: tState, started_at: "2026-11-21T09:00:00Z"};
          if (codexCalls === 1) {
            return {
              turn,
              entries: [
                {seq: 1, item_id: "cmd-1", kind: "command", summary: "go test ./...", tool_status: "running", timestamp: "2026-11-21T09:00:01Z"},
                {seq: 2, item_id: "review:r1", kind: "approval_auto", summary: "Codex Guardian reviewing: go test", tool_status: "running", timestamp: "2026-11-21T09:00:02Z"},
              ],
              has_more: false,
              result: resultObj,
            };
          }
          if (codexCalls === 2) {
            return {
              turn,
              entries: [
                {seq: 3, item_id: "review:r1", kind: "approval_auto", summary: "Codex Guardian review approved (risk: low) (15ms)", tool_status: "completed", timestamp: "2026-11-21T09:00:02.015Z"},
                {seq: 4, item_id: "cmd-1", kind: "command", summary: "go test ./... (42ms)", tool_status: "failed", exit_code: 1, timestamp: "2026-11-21T09:00:03Z"},
              ],
              has_more: false,
              result: resultObj,
            };
          }
          return {turn, entries: [], has_more: false, result: resultObj};
        }
        throw new Error("unexpected url " + url);
      },
      post: async () => ({}),
      listen: (t, e, cb) => t.addEventListener(e, cb),
      session: () => ({active: true}),
      notice: () => {},
    });

    try {
      await codexPanel.open();
      const codexDetail = byIdCodex.get("workers-detail");
      const logBox = codexDetail.querySelector(".worker-logs-box");
      assert.equal(logBox.children.length, 2);
      const cmdRow = logBox.children[0];
      const revRow = logBox.children[1];
      assert.equal(cmdRow.dataset.tone, "warn");
      assert.equal(revRow.dataset.tone, "warn");
      assert.match(cmdRow.textContent, /command · 运行中/);

      // Manual scroll up (not pinned)
      logBox.scrollHeight = 400;
      logBox.scrollTop = 90;

      // Poll 2: same item_ids complete (row count stays 2!) -> must update in-place & keep scrollTop=90.
      await codexPanel.refreshIfOpen();
      assert.equal(codexDetail.querySelector(".worker-logs-box"), logBox, "logBox node must survive in-place same-ID update");
      assert.equal(logBox.children.length, 2, "merged actions must NOT add duplicate rows");
      assert.equal(logBox.children[0], cmdRow, "command row DOM node must be updated in place");
      assert.equal(logBox.children[1], revRow, "auto-review row DOM node must be updated in place");
      assert.equal(cmdRow.dataset.tone, "error");
      assert.equal(revRow.dataset.tone, "ok");
      assert.match(cmdRow.textContent, /command · 失败 · 退出码 1/);
      assert.doesNotMatch(cmdRow.textContent, /\(exit 1\)/);
      assert.equal(logBox.scrollTop, 90, "manual scrollTop must be preserved on in-place update");
      assert.match(codexDetail.querySelector(".worker-turn-logs").children[0].textContent, /运行日志 · 2/);

      // Poll 3: turn becomes completed + result answer arrives -> bodyContent rebuilds, MUST still reuse logBox & rows!
      tState = "completed";
      resultObj = {text: "Final answer body", complete: true};
      await codexPanel.refreshIfOpen();
      assert.equal(codexDetail.querySelector(".worker-logs-box"), logBox, "logBox must be reused across terminal + answer rebuild");
      assert.equal(logBox.children[0], cmdRow, "cmdRow must survive terminal + answer rebuild");
      assert.equal(logBox.children[1], revRow, "revRow must survive terminal + answer rebuild");
      assert.equal(logBox.scrollTop, 90, "manual scrollTop must survive terminal + answer rebuild");

      // Locale switch -> relocalize must reuse logBox & rows, translate tags, AND preserve manual scrollTop without detaching v.el!
      setLocale("en-US");
      codexPanel.relocalize();
      assert.equal(codexDetail.querySelector(".worker-logs-box"), logBox, "logBox must survive locale switch");
      assert.equal(logBox.children[0], cmdRow, "cmdRow must survive locale switch");
      assert.equal(logBox.scrollTop, 90, "manual scrollTop must survive runtime locale switch");
      assert.match(cmdRow.textContent, /command · Failed · Exit 1/);
      assert.match(codexDetail.querySelector(".worker-turn-logs").children[0].textContent, /Execution logs · 2/);
    } finally {
      codexPanel.stop();
    }

    // 2. AGY / DSH / Claude turns all render unified structured status & tones, and legacy ACP "(exit 1)" suffix is stripped cleanly.
    setLocale("zh-CN");
    for (const harness of ["antigravity", "deepseek-harness", "claude-code"]) {
      const byIdH = installFakeDOM();
      const wH = {worker_id: "w_" + harness, alias: harness + "-web", harness_id: harness, access_mode: "read_only", state: "idle", workspace_root: "F:\\proj"};
      const tH = {turn_id: "t_" + harness, worker_id: wH.worker_id, harness_id: harness, turn_seq: 1, state: "completed", started_at: "2026-11-21T09:00:00Z"};
      const entries = harness === "claude-code"
        ? [
          {seq: 1, item_id: "tu_1", kind: "command", summary: "Bash: go test", tool_status: "running", timestamp: "2026-11-21T09:00:00.000Z"},
          {seq: 2, item_id: "tu_1", kind: "command", summary: "Bash: go test", tool_status: "failed", timestamp: "2026-11-21T09:00:00.250Z"},
        ]
        : [
          {seq: 1, item_id: "tc_1", kind: "command", summary: "Set-Content foo", tool_status: "running", timestamp: "2026-11-21T09:00:00.000Z"},
          {seq: 2, item_id: "tc_1", kind: "command", summary: "Set-Content foo (exit 1)", tool_status: "completed", exit_code: 1, timestamp: "2026-11-21T09:00:00.250Z"},
        ];
      const hPanel = workersPanel({
        api: async (url) => {
          if (url.startsWith("/api/workers/list")) return {items: [wH]};
          if (url.startsWith("/api/workers/get")) return {worker: wH, turns: [tH]};
          if (url.startsWith("/api/workers/logs")) return {turn: tH, entries, has_more: false};
          throw new Error("unexpected url " + url);
        },
        post: async () => ({}),
        listen: (t, e, cb) => t.addEventListener(e, cb),
        session: () => ({active: true}),
        notice: () => {},
      });
      try {
        await hPanel.open();
        const detail = byIdH.get("workers-detail");
        const box = detail.querySelector(".worker-logs-box");
        assert.equal(box.children.length, 1, `${harness}: start and end must merge into 1 row`);
        assert.equal(box.children[0].dataset.tone, "error", `${harness}: failed row must carry error tone`);
        assert.match(box.children[0].textContent, /command · 失败/);
        if (harness !== "claude-code") {
          assert.match(box.children[0].textContent, /退出码 1/);
          assert.doesNotMatch(box.children[0].textContent, /\(exit 1\)/, `${harness}: legacy (exit 1) suffix must not duplicate structured exit code`);
        }
        assert.match(box.children[0].textContent, /\(250ms\)/, `${harness}: elapsed duration should be computed from start/end timestamps`);
      } finally {
        hPanel.stop();
      }
    }
  } finally {
    setLocale(prevLocale);
  }
});

test("Web turn logs preserve Claude multi-block commentary sharing item_id and skip row traversal on idle polls", async () => {
  const {workersPanel} = await import("../web/workers-panel.mjs");
  const {buildTurnLogs, syncLogsInPlace} = await import("../web/workers-turn-logs.mjs");
  const {createActionLogModel} = await import("../web/sharedweb/workers-action-log.mjs");
  const {setLocale, getLocale} = await import("../web/sharedweb/i18n.mjs");
  const prevLocale = getLocale();
  setLocale("zh-CN");
  try {
    // 1. Claude multi-block commentary sharing msg1 MUST NOT collapse in Web log view.
    const byId = installFakeDOM();
    const w = {worker_id: "w_claude_multi", alias: "claude-multi", harness_id: "claude-code", access_mode: "read_only", state: "idle", workspace_root: "F:\\proj"};
    const turn = {turn_id: "t_claude_multi", worker_id: w.worker_id, harness_id: "claude-code", turn_seq: 1, state: "completed", started_at: "2026-11-21T09:00:00Z"};
    const panel = workersPanel({
      api: async (url) => {
        if (url.startsWith("/api/workers/list")) return {items: [w]};
        if (url.startsWith("/api/workers/get")) return {worker: w, turns: [turn]};
        if (url.startsWith("/api/workers/logs")) {
          return {
            turn,
            entries: [
              {seq: 1, item_id: "msg1", kind: "commentary", summary: "first"},
              {seq: 2, item_id: "tool1", kind: "read", tool_status: "completed", summary: "Read x"},
              {seq: 3, item_id: "msg1", kind: "commentary", summary: "second"},
            ],
            has_more: false,
          };
        }
        throw new Error("unexpected url " + url);
      },
      post: async () => ({}),
      listen: (t, e, cb) => t.addEventListener(e, cb),
      session: () => ({active: true}),
      notice: () => {},
    });
    try {
      await panel.open();
      const box = byId.get("workers-detail").querySelector(".worker-logs-box");
      assert.equal(box.children.length, 3, "Claude multi-block commentary must render all 3 rows without swallowing second block");
      assert.match(box.children[0].textContent, /first/);
      assert.match(box.children[1].textContent, /Read x/);
      assert.match(box.children[2].textContent, /second/);
    } finally {
      panel.stop();
    }

    // 2. Idle poll over 50 static rows performs 0 logRowMap.get() lookups while still updating load-more button state.
    installFakeDOM();
    const d = {
      turn: {turn_id: "t_50", state: "running"},
      logs: Array.from({length: 50}, (_, i) => ({
        seq: i + 1,
        item_id: `cmd_${i + 1}`,
        kind: "command",
        summary: `cmd ${i + 1}`,
        tool_status: "completed",
        exit_code: 0,
      })),
      actionLog: createActionLogModel(),
      logRev: 0,
      lastSeq: 50,
      logsHasMore: true,
      logsLoading: false,
    };
    const view = buildTurnLogs("t_50", d, d.turn, () => {}, null, 0);
    assert.equal(view.logBox.children.length, 50);

    let mapGets = 0;
    const origGet = view.logRowMap.get.bind(view.logRowMap);
    view.logRowMap.get = key => { mapGets++; return origGet(key); };

    // Idle sync with no new rows and same phase -> 0 row lookups.
    syncLogsInPlace("t_50", view, d, () => {}, {turnState: "running", localeRev: 0});
    assert.equal(mapGets, 0, "idle poll must skip row traversal completely");

    // Toggle logsLoading / logsHasMore without new rows -> still 0 row lookups, button updates cleanly.
    d.logsLoading = true;
    syncLogsInPlace("t_50", view, d, () => {}, {turnState: "running", localeRev: 0});
    assert.equal(mapGets, 0, "loading-flag update must not traverse rows");
    assert.equal(view.logMoreBtn.disabled, true);

    d.logsHasMore = false;
    syncLogsInPlace("t_50", view, d, () => {}, {turnState: "running", localeRev: 0});
    assert.equal(mapGets, 0, "clearing hasMore on running turn must not traverse rows");
    assert.equal(view.logMoreBtn, null);
  } finally {
    setLocale(prevLocale);
  }
});
