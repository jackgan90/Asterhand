import test from "node:test";
import assert from "node:assert/strict";
import {
  computeNextStreamRate,
  createAdaptiveTextStreamer,
  isToolGroupEntry,
  snapCodePointBoundary,
  summarizeToolGroup,
} from "../web/panel/desktop-panel-stream.mjs";

test("isToolGroupEntry keeps commentary and steer inline, omits approval_mode, and groups actions", () => {
  assert.equal(isToolGroupEntry({seq: 1, kind: "commentary"}), false);
  assert.equal(isToolGroupEntry({seq: 2, kind: "steer"}), false);
  assert.equal(isToolGroupEntry({seq: 3, kind: "approval_mode"}), false);
  assert.equal(isToolGroupEntry({seq: 4, kind: "final_answer"}), false);
  assert.equal(isToolGroupEntry({seq: 5, kind: "reasoning"}), false);
  for (const kind of ["command", "edit", "mcp", "search", "tool", "read", "approval_auto", "approval_denied", "waiting_approval", "waiting_input", "plan", "system", ""]) {
    assert.equal(isToolGroupEntry({seq: 6, kind}), true, `expected ${kind || "<empty>"} to group`);
  }
  assert.equal(isToolGroupEntry(null), false);
});

test("summarizeToolGroup deduplicates actions by item_id, surfaces current activity, and cleans terminal state", () => {
  // Running command + Guardian auto-approval review -> 2 merged actions (both active), latest is approval_auto.
  const whileRunning = summarizeToolGroup([
    {seq: 1, item_id: "cmd-1", kind: "command", tool_status: "running", summary: "pwsh"},
    {seq: 2, item_id: "review:r1", kind: "approval_auto", tool_status: "running", summary: "Codex Guardian reviewing..."},
  ]);
  assert.equal(whileRunning.count, 2);
  assert.equal(whileRunning.running, 2);
  assert.equal(whileRunning.tone, "running");
  assert.equal(whileRunning.key, "web.desktop_panel.action_group_running_multi");
  assert.equal(whileRunning.activityKey, "web.desktop_panel.action_activity_approval_auto");

  // Single running command uses singular key + command activity.
  const singleRunning = summarizeToolGroup([{seq: 1, item_id: "cmd-1", kind: "command", tool_status: "running"}]);
  assert.equal(singleRunning.key, "web.desktop_panel.action_group_running_one");
  assert.equal(singleRunning.activityKey, "web.desktop_panel.action_activity_command");

  // Matching completed events merge into 2 logical actions (1 command + 1 review).
  const afterComplete = summarizeToolGroup([
    {seq: 1, item_id: "cmd-1", kind: "command", tool_status: "running", summary: "pwsh"},
    {seq: 2, item_id: "review:r1", kind: "approval_auto", tool_status: "running", summary: "Codex Guardian reviewing..."},
    {seq: 3, item_id: "review:r1", kind: "approval_auto", tool_status: "completed", summary: "Approved"},
    {seq: 4, item_id: "cmd-1", kind: "command", tool_status: "completed", exit_code: 0, summary: "pwsh"},
  ]);
  assert.equal(afterComplete.count, 2);
  assert.equal(afterComplete.running, 0);
  assert.equal(afterComplete.failed, 0);
  assert.equal(afterComplete.tone, "");
  assert.equal(afterComplete.key, "web.desktop_panel.action_group");
  assert.deepEqual(afterComplete.args, {count: "2"});

  // Non-zero exit code marks failure count and error tone with merged action count = 2.
  const withFailure = summarizeToolGroup([
    {seq: 1, item_id: "cmd-1", kind: "command", tool_status: "running"},
    {seq: 2, item_id: "cmd-1", kind: "command", tool_status: "completed", exit_code: 1},
    {seq: 3, item_id: "edit-1", kind: "edit", tool_status: "completed"},
  ]);
  assert.equal(withFailure.count, 2);
  assert.equal(withFailure.failed, 1);
  assert.equal(withFailure.tone, "error");
  assert.equal(withFailure.key, "web.desktop_panel.action_group_failed");
  assert.deepEqual(withFailure.args, {count: "2", failed: "1"});

  // Single failed entry uses singular failure key.
  const singleFailed = summarizeToolGroup([{seq: 1, kind: "command", tool_status: "failed"}]);
  assert.equal(singleFailed.key, "web.desktop_panel.action_group_failed_one");

  // reconciliation_required does NOT clear running state; settled terminal turn DOES.
  const stillReconciling = summarizeToolGroup(
    [{seq: 1, item_id: "cmd-orphan", kind: "command", tool_status: "running"}],
    {turnState: "reconciliation_required", hasMoreForward: false},
  );
  assert.equal(stillReconciling.running, 1);
  assert.equal(stillReconciling.tone, "running");

  const drainingTerminal = summarizeToolGroup(
    [{seq: 1, item_id: "cmd-orphan", kind: "command", tool_status: "running"}],
    {turnState: "completed", hasMoreForward: true},
  );
  assert.equal(drainingTerminal.running, 1);

  const orphanedOnTerminal = summarizeToolGroup(
    [{seq: 1, item_id: "cmd-orphan", kind: "command", tool_status: "running"}],
    {turnState: "completed", hasMoreForward: false},
  );
  assert.equal(orphanedOnTerminal.running, 0);
  assert.equal(orphanedOnTerminal.tone, "");
  assert.equal(orphanedOnTerminal.key, "web.desktop_panel.action_group_one");
});

test("snapCodePointBoundary never splits UTF-16 surrogate pairs", () => {
  const text = "A🚀B"; // "A" (0), high (1), low (2), "B" (3)
  assert.equal(snapCodePointBoundary(text, 0), 0);
  assert.equal(snapCodePointBoundary(text, 1), 1);
  assert.equal(snapCodePointBoundary(text, 2), 3);
  assert.equal(snapCodePointBoundary(text, 3), 3);
  assert.equal(snapCodePointBoundary(text, 4), 4);
  assert.equal(text.slice(0, snapCodePointBoundary(text, 2)), "A🚀");
});

test("Markdown reflow retains the visible prefix and a raw rewrite resets even if the displayed text matches", () => {
  const frames = new Map(), output = [];
  let clock = 0, id = 0;
  const streamer = createAdaptiveTextStreamer({
    now: () => clock,
    requestFrame: callback => { frames.set(++id, callback); return id; },
    cancelFrame: key => frames.delete(key),
    onRender: value => output.push(value),
  });
  streamer.setTarget("已经显示的说明\n\n名称 ", "p");
  streamer.snap();
  const before = streamer.displayedLength;
  const table = "已经显示的说明\n\n\n名称说明\n命令执行中";
  streamer.setTarget(table, "p", {reflow: true});
  assert.equal(streamer.displayedLength, before);
  assert.equal(frames.size, 1);
  clock += 50;
  const frame = [...frames.values()][0];
  frames.clear();
  frame(clock);
  assert.ok(output.at(-1).length > before && table.startsWith(output.at(-1)));
  streamer.setTarget(table, "p", {reset: true});
  assert.equal(output.at(-1), "已");
  streamer.dispose();
  assert.equal(frames.size, 0);
});

test("createAdaptiveTextStreamer reveals progressively, adapts to fast/slow speed, and avoids lagging behind", () => {
  let clock = 0;
  let nextID = 1;
  /** @type {Map<number, (ts: number) => void>} */
  const frames = new Map();
  /** @type {Array<{text: string, done: boolean}>} */
  const renders = [];

  const streamer = createAdaptiveTextStreamer({
    now: () => clock,
    requestFrame: cb => {
      const id = nextID++;
      frames.set(id, cb);
      return id;
    },
    cancelFrame: id => { frames.delete(id); },
    onRender(text, done) { renders.push({text, done}); },
  });

  const advance = (ms, stepMs = 16) => {
    const end = clock + ms;
    while (clock < end) {
      clock = Math.min(end, clock + stepMs);
      const batch = [...frames.entries()];
      frames.clear();
      for (const [, cb] of batch) cb(clock);
    }
  };

  // Phase 1: Slow output (20 chars arriving per 1000ms).
  const chunk1 = "第一行缓慢输出的文本内容。测试一下节奏。"; // 20 chars
  const r1 = streamer.setTarget(chunk1, "seg-1");
  assert.equal(r1.grew, true);
  assert.equal(r1.active, true);
  assert.equal(renders[0].text, "第");
  assert.equal(renders[0].done, false);

  advance(250);
  const midSlow = renders.at(-1).text;
  assert.ok(midSlow.length > 1 && midSlow.length < chunk1.length, `expected partial reveal at 250ms, got ${midSlow.length}`);
  assert.ok(chunk1.startsWith(midSlow));
  const slowRate = streamer.currentRate;

  advance(800);
  assert.equal(renders.at(-1).text, chunk1);
  assert.equal(renders.at(-1).done, true);
  assert.equal(frames.size, 0, "RAF must stop once fully caught up");

  // Phase 2: Fast burst (+260 chars in 500ms -> ~520 chars/sec).
  const fastBurst = "快速输出的段落内容，包含多行日志与结论。\n".repeat(13); // 260 chars
  const fullFast = chunk1 + fastBurst;
  streamer.setTarget(fullFast, "seg-1");
  advance(200);
  const fastRate = streamer.currentRate;
  assert.ok(fastRate > slowRate * 4, `expected fast rate (${fastRate}) >> slow rate (${slowRate})`);

  // Must finish catching up within ~1s so animation never falls far behind live output.
  advance(900);
  assert.equal(renders.at(-1).text, fullFast);
  assert.equal(renders.at(-1).done, true);

  // Phase 3: Slow down again (+12 chars/sec twice -> rate eases down smoothly).
  clock += 1000;
  const afterSlow1 = fullFast + "慢下来了十二个字符的内容";
  streamer.setTarget(afterSlow1, "seg-1");
  advance(1000);
  clock += 1000;
  const afterSlow2 = afterSlow1 + "再次保持缓慢平稳输出中。";
  streamer.setTarget(afterSlow2, "seg-1");
  advance(200);
  assert.ok(streamer.currentRate < fastRate * 0.5, `expected rate to slow down (${streamer.currentRate}) vs peak (${fastRate})`);
  advance(1000);
  assert.equal(renders.at(-1).text, afterSlow2);

  streamer.dispose();
  assert.equal(frames.size, 0);
});

test("createAdaptiveTextStreamer handles initial large mount, reduced motion, surrogate pairs, visibility pause, and segment swap", () => {
  let clock = 0;
  let nextID = 1;
  /** @type {Map<number, (ts: number) => void>} */
  const frames = new Map();
  let reduced = false;
  /** @type {Array<{text: string, done: boolean}>} */
  const renders = [];

  const streamer = createAdaptiveTextStreamer({
    now: () => clock,
    requestFrame: cb => { const id = nextID++; frames.set(id, cb); return id; },
    cancelFrame: id => { frames.delete(id); },
    prefersReducedMotion: () => reduced,
    initialSnapThreshold: 40,
    onRender(text, done) { renders.push({text, done}); },
  });

  // Initial mount with large pre-existing text snaps immediately without replaying old output.
  const preExisting = "已有历史流式内容".repeat(10); // 80 chars > 40
  const initRes = streamer.setTarget(preExisting, "old-seg");
  assert.equal(initRes.active, false);
  assert.equal(renders.at(-1).text, preExisting);
  assert.equal(renders.at(-1).done, true);
  assert.equal(frames.size, 0);

  // Subsequent new segment while already observing animates from char 1 even if > threshold.
  const newSeg = "🚀" + "全新段落内容".repeat(12);
  const segRes = streamer.setTarget(newSeg, "new-seg");
  assert.equal(segRes.active, true);
  assert.equal(renders.at(-1).text, "🚀", "first emitted slice must preserve surrogate pair");
  assert.equal(frames.size, 1);

  // Hiding cancels RAF immediately; showing snaps directly to latest target.
  streamer.setVisible(false);
  assert.equal(frames.size, 0);
  streamer.setVisible(true);
  assert.equal(renders.at(-1).text, newSeg);
  assert.equal(renders.at(-1).done, true);

  // Reduced motion snaps appends immediately with zero RAF.
  reduced = true;
  clock += 500;
  streamer.setTarget(newSeg + "附加文本", "new-seg");
  assert.equal(renders.at(-1).text, newSeg + "附加文本");
  assert.equal(frames.size, 0);

  // Huge backlog elevates effective catch-up rate above base max.
  const burstRate = computeNextStreamRate({backlog: 1200, arrivalRate: 100, currentRate: 0, dt: 0.016});
  assert.ok(burstRate > 900);
});
