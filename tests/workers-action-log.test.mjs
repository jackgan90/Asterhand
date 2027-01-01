import test from "node:test";
import assert from "node:assert/strict";
import {setLocale, getLocale, t} from "../web/sharedweb/i18n.mjs";
import {
  actionMergeKey,
  createActionLogModel,
  isPanelActionEntry,
  isPanelInlineEntry,
  isPanelMetaOnlyEntry,
  resolveActionPresentation,
  summarizeActionGroup,
} from "../web/sharedweb/workers-action-log.mjs";

test("classification excludes approval_mode, final_answer, and reasoning from panel actions", () => {
  assert.equal(isPanelInlineEntry({seq: 1, kind: "commentary"}), true);
  assert.equal(isPanelInlineEntry({seq: 2, kind: "steer"}), true);
  for (const meta of [
    {seq: 3, kind: "approval_mode", summary: "ask_human"},
    {seq: 4, kind: "final_answer", summary: "done"},
    {seq: 5, kind: "commentary", phase: "final_answer", summary: "done"},
    {seq: 6, kind: "reasoning", summary: "thinking"},
  ]) {
    assert.equal(isPanelMetaOnlyEntry(meta), true);
    assert.equal(isPanelActionEntry(meta), false);
  }
  for (const kind of ["command", "edit", "mcp", "search", "tool", "read", "approval_auto", "approval_denied", "permission_denied", "waiting_approval", "waiting_input", "interaction_resolved", "plan", "system"]) {
    assert.equal(isPanelActionEntry({seq: 7, kind}), true, `expected ${kind} to classify as panel action`);
  }
});

test("category-namespaced keys isolate tool, review, interaction, and unkeyed entries", () => {
  assert.equal(actionMergeKey({seq: 1, item_id: "id-1", kind: "command"}), "tool:id-1");
  assert.equal(actionMergeKey({seq: 2, item_id: "id-1", kind: "permission_denied"}), "tool:id-1");
  assert.equal(actionMergeKey({seq: 3, item_id: "id-1", kind: "approval_auto"}), "review:id-1");
  assert.equal(actionMergeKey({seq: 4, item_id: "id-1", kind: "waiting_approval"}), "interaction:id-1");
  assert.equal(actionMergeKey({seq: 5, item_id: "id-1", kind: "interaction_resolved"}), "interaction:id-1");
  assert.equal(actionMergeKey({seq: 6, kind: "approval_auto"}), "seq:6");
  assert.equal(actionMergeKey({seq: 7, kind: "approval_auto"}), "seq:7");
});

test("monotonic status precedence and summary retention hold under forward, reverse, and duplicate delivery", () => {
  const events = [
    {seq: 1, item_id: "c1", kind: "command", tool_status: "running", summary: "git diff", timestamp: "2027-01-01T10:00:00.000Z"},
    {seq: 2, item_id: "c1", kind: "permission_denied", tool_status: "failed", summary: "read-only denied [c1]", timestamp: "2027-01-01T10:00:00.200Z"},
    {seq: 3, item_id: "c1", kind: "command", tool_status: "completed", summary: "git diff", timestamp: "2027-01-01T10:00:00.300Z"},
    // Duplicate running after failure must not downgrade failure or wipe failure summary.
    {seq: 4, item_id: "c1", kind: "command", tool_status: "running", summary: "git diff", timestamp: "2027-01-01T10:00:00.350Z"},
    // Completed with exit_code=1 must classify as failed and retain exit_code even if exit_code=0 arrives later.
    {seq: 5, item_id: "c2", kind: "command", tool_status: "completed", exit_code: 1, summary: "rg missing (exit 1)", timestamp: "2027-01-01T10:00:01.000Z"},
    {seq: 6, item_id: "c2", kind: "command", tool_status: "completed", exit_code: 0, summary: "", timestamp: "2027-01-01T10:00:01.200Z"},
    // Interaction waiting -> deferred -> escalated -> resolved retains subject and decision cleanly.
    {seq: 7, item_id: "wir_1", kind: "waiting_input", tool_status: "waiting_input", summary: "Waiting for input: Which port?", timestamp: "2027-01-01T10:00:02.000Z"},
    {seq: 8, item_id: "wir_1", kind: "input_deferred", tool_status: "waiting_input", summary: "Caller verifying question; deferred human escalation by 30s", timestamp: "2027-01-01T10:00:03.000Z"},
    {seq: 9, item_id: "wir_1", kind: "interaction_resolved", tool_status: "completed", summary: "Input answered by human: 8080", timestamp: "2027-01-01T10:00:05.000Z"},
  ];

  const forward = createActionLogModel();
  forward.ingest(events);
  // Idempotent re-ingest must report changed=false.
  assert.equal(forward.ingest(events).changed, false);

  const reverse = createActionLogModel();
  reverse.ingest([...events].reverse());

  assert.equal(forward.size(), 3);
  assert.equal(reverse.size(), 3);

  for (const model of [forward, reverse]) {
    const c1 = model.get("tool:c1");
    assert.equal(c1.kind, "command");
    assert.equal(c1.rawStatus, "failed");
    assert.equal(c1.firstSeq, 1);
    assert.match(c1.summary, /git diff — read-only denied \[c1\]/);

    const c2 = model.get("tool:c2");
    assert.equal(c2.rawStatus, "failed");
    assert.equal(c2.exitCode, 1);
    const c2Pres = resolveActionPresentation(c2, {turnState: "completed", hasMoreForward: false});
    assert.equal(c2Pres.effectiveStatus, "failed");
    assert.equal(c2Pres.tone, "error");
    assert.equal(c2Pres.displaySummary, "rg missing (200ms)");

    const w1 = model.get("interaction:wir_1");
    assert.equal(w1.kind, "waiting_input");
    assert.equal(w1.rawStatus, "completed");
    assert.equal(w1.summary, "Which port? — Input answered by human: 8080");
    const w1Pres = resolveActionPresentation(w1, {turnState: "completed", hasMoreForward: false});
    assert.equal(w1Pres.tone, "ok");
    assert.equal(w1Pres.displaySummary, "Which port? — Input answered by human: 8080 (3s)");
  }
});

test("resolveActionPresentation preserves rawStatus and applies terminal cleanup only when settled", () => {
  const prevLocale = getLocale();
  setLocale("zh-CN");
  try {
    const model = createActionLogModel();
    model.ingest([{seq: 1, item_id: "cmd_run", kind: "command", tool_status: "running", summary: "go test ./..."}]);
    const item = model.get("tool:cmd_run");

    // 1. reconciliation_required is NOT terminal -> stays running.
    const reconcile = resolveActionPresentation(item, {turnState: "reconciliation_required", hasMoreForward: false});
    assert.equal(reconcile.effectiveStatus, "running");
    assert.equal(reconcile.tone, "warn");

    // 2. completed turn with hasMoreForward=true -> stays running until logs finish draining.
    const draining = resolveActionPresentation(item, {turnState: "completed", hasMoreForward: true});
    assert.equal(draining.effectiveStatus, "running");
    assert.equal(draining.tone, "warn");

    // 3. interrupted turn with hasMoreForward=false -> becomes interrupted without mutating rawStatus.
    const interrupted = resolveActionPresentation(item, {turnState: "interrupted", hasMoreForward: false});
    assert.equal(interrupted.effectiveStatus, "interrupted");
    assert.equal(interrupted.statusLabel, "已中断");
    assert.equal(interrupted.tone, "warn");
    assert.equal(item.rawStatus, "running", "presentation must never mutate action.rawStatus");

    // 4. completed turn with hasMoreForward=false -> clears running highlight to neutral.
    const settled = resolveActionPresentation(item, {turnState: "completed", hasMoreForward: false});
    assert.equal(settled.effectiveStatus, "");
    assert.equal(settled.tone, "");
    assert.equal(item.rawStatus, "running");

    // 5. Real completion arriving afterwards cleanly overrides presentation to completed.
    model.ingest([{seq: 2, item_id: "cmd_run", kind: "command", tool_status: "completed", exit_code: 0, summary: "go test ./... (80ms)"}]);
    const done = resolveActionPresentation(item, {turnState: "completed", hasMoreForward: false});
    assert.equal(done.effectiveStatus, "completed");
    assert.equal(done.tone, "ok");
    assert.equal(done.displaySummary, "go test ./... (80ms)");
  } finally {
    setLocale(prevLocale);
  }
});

test("summarizeActionGroup selects active activity by highest lastSeq and respects reverse pagination stability", () => {
  const prevLocale = getLocale();
  setLocale("zh-CN");
  try {
    const model = createActionLogModel();
    model.ingest([
      {seq: 1, item_id: "cmd1", kind: "command", tool_status: "running", summary: "go test"},
      {seq: 2, item_id: "rev1", kind: "approval_auto", tool_status: "running", summary: "reviewing"},
      {seq: 3, item_id: "cmd_fail", kind: "command", tool_status: "failed", exit_code: 1, summary: "rg nope"},
    ]);

    // Running takes priority over failed; highest lastSeq active item is rev1 (approval_auto).
    const multi = summarizeActionGroup(model.items(), {turnState: "running", hasMoreForward: false});
    assert.equal(multi.count, 3);
    assert.equal(multi.active, 2);
    assert.equal(multi.failed, 1);
    assert.equal(multi.tone, "running");
    assert.equal(multi.key, "web.desktop_panel.action_group_running_multi");
    assert.equal(multi.activityKey, "web.desktop_panel.action_activity_approval_auto");
    assert.equal(t(multi.key, {...multi.args, activity: t(multi.activityKey)}), "动作 · 3 · 正在自动审单（共 2 项运行中）");

    // Once rev1 finishes, current activity falls back to remaining active cmd1 (command).
    model.ingest([{seq: 4, item_id: "rev1", kind: "approval_auto", tool_status: "completed", summary: "approved"}]);
    const single = summarizeActionGroup(model.items(), {turnState: "running", hasMoreForward: false});
    assert.equal(single.count, 3);
    assert.equal(single.active, 1);
    assert.equal(single.key, "web.desktop_panel.action_group_running");
    assert.equal(single.activityKey, "web.desktop_panel.action_activity_command");
    assert.equal(t(single.key, {...single.args, activity: t(single.activityKey)}), "动作 · 3 · 正在执行命令");

    // Once cmd1 finishes, header transitions cleanly to failed count with identical count basis (3).
    model.ingest([{seq: 5, item_id: "cmd1", kind: "command", tool_status: "completed", exit_code: 0, summary: "go test"}]);
    const doneFail = summarizeActionGroup(model.items(), {turnState: "completed", hasMoreForward: false});
    assert.equal(doneFail.count, 3);
    assert.equal(doneFail.failed, 1);
    assert.equal(doneFail.tone, "error");
    assert.equal(doneFail.key, "web.desktop_panel.action_group_failed");
    assert.equal(t(doneFail.key, doneFail.args), "动作 · 3 · 1 项失败");

    setLocale("en-US");
    assert.equal(t(doneFail.key, doneFail.args), "Actions · 3 · 1 failed");
  } finally {
    setLocale(prevLocale);
  }
});

test("legacy ACP suffixes strip only for keyed tools when start summary lacks suffix, and Codex native failed durations do not duplicate", () => {
  const model = createActionLogModel();
  model.ingest([
    {seq: 1, item_id: "a1", kind: "command", tool_status: "completed", exit_code: 0, summary: "echo hi (completed)"},
    {seq: 2, item_id: "a2", kind: "command", tool_status: "completed", exit_code: 1, summary: "Set-Content foo (exit 1)"},
    // Literal "(exit 2)" when exit_code is 0 must NOT be stripped.
    {seq: 3, item_id: "a3", kind: "command", tool_status: "completed", exit_code: 0, summary: "echo (exit 2)"},
    // Claude reading a real file named "C:\test (completed)" has identical start & end summary -> MUST NOT strip!
    {seq: 4, item_id: "tu_file", kind: "read", tool_status: "running", summary: "Read C:\\test (completed)", timestamp: "2027-01-01T10:00:00.000Z"},
    {seq: 5, item_id: "tu_file", kind: "read", tool_status: "completed", summary: "Read C:\\test (completed)", timestamp: "2027-01-01T10:00:01.000Z"},
    // Non-tool entry ending with "(completed)" must never be stripped.
    {seq: 6, item_id: "review:r1", kind: "approval_auto", tool_status: "completed", summary: "Codex Guardian review (completed)"},
    // Codex failure without exit code already carrying native "(failed, 100ms)" must NOT append duplicate "(1s)".
    {seq: 7, item_id: "cx_fail", kind: "command", tool_status: "running", summary: "build", timestamp: "2027-01-01T10:00:00.000Z"},
    {seq: 8, item_id: "cx_fail", kind: "command", tool_status: "failed", summary: "build (failed, 100ms)", timestamp: "2027-01-01T10:00:01.000Z"},
    // Codex failure without native duration still appends computed elapsed "(1s)".
    {seq: 9, item_id: "cx_fail2", kind: "command", tool_status: "running", summary: "lint", timestamp: "2027-01-01T10:00:00.000Z"},
    {seq: 10, item_id: "cx_fail2", kind: "command", tool_status: "failed", summary: "lint (failed)", timestamp: "2027-01-01T10:00:01.000Z"},
    // Codex completion-only tail entry editing a file named "C:\report (completed)" MUST preserve suffix even without start event.
    {seq: 11, item_id: "cx_edit", kind: "edit", tool_status: "completed", summary: "C:\\report (completed)", timestamp: "2027-01-01T10:00:02.000Z"},
  ]);
  assert.equal(resolveActionPresentation(model.get("tool:a1"), {harnessID: "antigravity"}).displaySummary, "echo hi");
  assert.equal(resolveActionPresentation(model.get("tool:a2"), {harnessID: "deepseek-harness"}).displaySummary, "Set-Content foo");
  assert.equal(resolveActionPresentation(model.get("tool:a3"), {harnessID: "antigravity"}).displaySummary, "echo (exit 2)");
  assert.equal(resolveActionPresentation(model.get("tool:tu_file"), {harnessID: "claude-code"}).displaySummary, "Read C:\\test (completed) (1s)");
  assert.equal(resolveActionPresentation(model.get("review:review:r1"), {harnessID: "codex"}).displaySummary, "Codex Guardian review (completed)");
  assert.equal(resolveActionPresentation(model.get("tool:cx_fail"), {harnessID: "codex"}).displaySummary, "build (failed, 100ms)");
  assert.equal(resolveActionPresentation(model.get("tool:cx_fail2"), {harnessID: "codex"}).displaySummary, "lint (failed) (1s)");
  assert.equal(resolveActionPresentation(model.get("tool:cx_edit"), {harnessID: "codex"}).displaySummary, "C:\\report (completed)");
  assert.equal(resolveActionPresentation(model.get("tool:cx_edit"), {harnessID: "claude-code"}).displaySummary, "C:\\report (completed)");
});

test("legacy unkeyed interaction logs stay neutral and standalone commentary/steer entries never collapse by shared item_id", () => {
  const model = createActionLogModel();
  model.ingest([
    {seq: 1, kind: "waiting_input", summary: "Waiting for input: old question"},
    {seq: 2, kind: "input_deferred", summary: "Caller verifying question"},
    {seq: 3, kind: "input_escalated", summary: "Escalated to human"},
    {seq: 4, kind: "interaction_resolved", summary: "Input answered by human: yes"},
    {seq: 5, kind: "waiting_approval", summary: "Waiting for human approval: old cmd"},
    // Claude multi-text-block assistant message shares item_id="msg1" across seq 6 & seq 8.
    {seq: 6, item_id: "msg1", kind: "commentary", summary: "first"},
    {seq: 7, item_id: "tool1", kind: "read", tool_status: "completed", summary: "Read x"},
    {seq: 8, item_id: "msg1", kind: "commentary", summary: "second"},
  ]);

  assert.equal(model.size(), 8, "legacy unkeyed interactions and multi-block commentary must remain distinct rows");
  assert.deepEqual(
    model.items().slice(5).map(it => it.summary),
    ["first", "Read x", "second"],
  );

  for (const seq of [1, 2, 3, 4, 5]) {
    const item = model.get(`seq:${seq}`);
    for (const turnState of ["running", "completed", "failed", "interrupted"]) {
      const pres = resolveActionPresentation(item, {turnState, hasMoreForward: false});
      assert.equal(pres.effectiveStatus, "", `legacy seq:${seq} under ${turnState} must stay neutral`);
      assert.equal(pres.tone, "", `legacy seq:${seq} under ${turnState} must have neutral tone`);
    }
  }
  const summaryRunning = summarizeActionGroup(model.items().slice(0, 5), {turnState: "running", hasMoreForward: false});
  assert.equal(summaryRunning.active, 0, "legacy unkeyed interactions must not inflate active count");
  assert.equal(summaryRunning.tone, "");
});

test("same-priority failures and failed human interactions produce identical full WorkerActionItem state under forward, reverse, chunked, and duplicate delivery", () => {
  const events = [
    {seq: 1, item_id: "cmd_x", kind: "command", tool_status: "running", summary: "run suite", timestamp: "2027-01-01T10:00:00.000Z"},
    {seq: 2, item_id: "cmd_x", kind: "command", tool_status: "failed", exit_code: 1, summary: "run suite failed step 1", timestamp: "2027-01-01T10:00:01.000Z"},
    {seq: 3, item_id: "cmd_x", kind: "command", tool_status: "failed", exit_code: 2, summary: "run suite failed step 2", timestamp: "2027-01-01T10:00:02.000Z"},
    {seq: 4, item_id: "cmd_y", kind: "command", tool_status: "running", summary: "write file", timestamp: "2027-01-01T10:00:03.000Z"},
    {seq: 5, item_id: "cmd_y", kind: "permission_denied", tool_status: "failed", summary: "denied 1", timestamp: "2027-01-01T10:00:04.000Z"},
    {seq: 6, item_id: "cmd_y", kind: "permission_denied", tool_status: "failed", summary: "denied 2", timestamp: "2027-01-01T10:00:05.000Z"},
    {seq: 7, item_id: "wir_timeout", kind: "waiting_input", tool_status: "waiting_input", summary: "Waiting for input: Confirm target?", timestamp: "2027-01-01T10:00:06.000Z"},
    {seq: 8, item_id: "wir_timeout", kind: "input_escalated", tool_status: "waiting_input", summary: "Escalated to human", timestamp: "2027-01-01T10:00:07.000Z"},
    {seq: 9, item_id: "wir_timeout", kind: "interaction_resolved", tool_status: "failed", summary: "Input timed out", timestamp: "2027-01-01T10:00:10.000Z"},
  ];

  const snapshot = batches => {
    const m = createActionLogModel();
    for (const batch of batches) m.ingest(batch);
    return m.items().map(it => {
      const {rev: _ignoredRev, seenSeqs, ...rest} = it;
      return {
        ...rest,
        seenSeqs: [...seenSeqs].sort((a, b) => a - b),
        pres: resolveActionPresentation(it, {turnState: "failed", hasMoreForward: false, harnessID: "codex"}),
      };
    });
  };

  const forward = snapshot([events]);
  const reverse = snapshot([[...events].reverse()]);
  const chunked = snapshot([
    [events[8], events[5], events[2]],
    [events[0], events[4], events[7], events[2]],
    [events[1], events[3], events[6], events[5], events[8]],
  ]);

  assert.deepEqual(reverse, forward, "reverse delivery must match forward delivery on every WorkerActionItem field");
  assert.deepEqual(chunked, forward, "chunked+duplicate delivery must match forward delivery on every WorkerActionItem field");
  assert.equal(forward[0].exitCode, 2);
  assert.equal(forward[0].pres.displaySummary, "run suite failed step 2 (2s)");
  assert.equal(forward[1].pres.displaySummary, "write file — denied 2 (2s)");
  assert.equal(forward[2].failureSummary, "");
  assert.equal(forward[2].failureSeq, 0);
  assert.equal(forward[2].pres.displaySummary, "Confirm target? — Input timed out (4s)");
});
