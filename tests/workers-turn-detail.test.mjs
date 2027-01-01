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

test("Web turn logs show structured tool_status and exit_code only for Codex turns, keeping ACP non-zero exit clean", async () => {
  const {workersPanel} = await import("../web/workers-panel.mjs");
  const {setLocale, getLocale} = await import("../web/sharedweb/i18n.mjs");
  const prevLocale = getLocale();
  setLocale("zh-CN");
  try {
    // 1. Codex turn: initial running + incremental completed with exit_code=1 rendered cleanly without duplicate exit text.
    const byIdCodex = installFakeDOM();
    const wCodex = {worker_id: "w_codex", alias: "codex-web", harness_id: "codex", access_mode: "read_only", state: "running", workspace_root: "F:\\proj"};
    const tCodex = {turn_id: "t_codex", worker_id: "w_codex", harness_id: "codex", turn_seq: 1, state: "running", started_at: "2026-11-21T09:00:00Z"};
    let codexCalls = 0;
    const codexPanel = workersPanel({
      api: async (url) => {
        if (url.startsWith("/api/workers/list")) return {items: [wCodex]};
        if (url.startsWith("/api/workers/get")) return {worker: wCodex, turns: [tCodex]};
        if (url.startsWith("/api/workers/logs")) {
          codexCalls++;
          if (codexCalls === 1) {
            return {
              turn: tCodex,
              entries: [{seq: 1, kind: "command", summary: "go test ./...", tool_status: "running"}],
              has_more: false,
            };
          }
          return {
            turn: tCodex,
            entries: [{seq: 2, kind: "command", summary: "go test ./... (42ms)", tool_status: "failed", exit_code: 1}],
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
    await codexPanel.open();
    const codexDetail = byIdCodex.get("workers-detail");
    assert.match(codexDetail.textContent, /command · 运行中/);
    await codexPanel.refreshIfOpen();
    assert.match(codexDetail.textContent, /command · 失败 · 退出码 1/);
    assert.doesNotMatch(codexDetail.textContent, /\(exit 1\)/);
    codexPanel.stop();

    // 2. ACP (AGY) turn: summary already includes "(exit 1)"; Web logs must NOT append structured exit_code again.
    const byIdAgy = installFakeDOM();
    const wAgy = {worker_id: "w_agy", alias: "agy-web", harness_id: "antigravity", access_mode: "read_only", state: "idle", workspace_root: "F:\\proj"};
    const tAgy = {turn_id: "t_agy", worker_id: "w_agy", harness_id: "antigravity", turn_seq: 1, state: "completed", started_at: "2026-11-21T09:00:00Z"};
    const agyPanel = workersPanel({
      api: async (url) => {
        if (url.startsWith("/api/workers/list")) return {items: [wAgy]};
        if (url.startsWith("/api/workers/get")) return {worker: wAgy, turns: [tAgy]};
        if (url.startsWith("/api/workers/logs")) {
          return {
            turn: tAgy,
            entries: [{seq: 1, kind: "command", summary: "Set-Content foo (exit 1)", tool_status: "completed", exit_code: 1}],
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
    await agyPanel.open();
    const agyDetail = byIdAgy.get("workers-detail");
    assert.match(agyDetail.textContent, /Set-Content foo \(exit 1\)/);
    assert.doesNotMatch(agyDetail.textContent, /退出码 1|Exit 1/);
    agyPanel.stop();
  } finally {
    setLocale(prevLocale);
  }
});
