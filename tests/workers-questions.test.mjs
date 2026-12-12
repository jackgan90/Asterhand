import test from "node:test";
import assert from "node:assert/strict";

import {installFakeDOM} from "./workers-fixture.mjs";

test("Workers panel masks is_secret questions with password input and bypasses drafts", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "codex-1", harness_id: "codex", access_mode: "workspace_write", state: "running", workspace_root: "F:\\proj"};
  const secretCard = {
    request_id: "wir_sec",
    kind: "input",
    worker_id: "w1",
    worker_alias: "codex-1",
    harness_id: "codex",
    workspace_root: "F:\\proj",
    summary: "Enter token",
    questions: [{id: "tok", question: "Enter token", is_secret: true}],
    visible_to_human: true,
  };
  const otherCard = {
    request_id: "wir_norm",
    kind: "input",
    worker_id: "w1",
    worker_alias: "codex-1",
    harness_id: "codex",
    workspace_root: "F:\\proj",
    summary: "Pick port",
    questions: [{id: "port", question: "Pick port"}],
    visible_to_human: true,
  };
  const posted = [];
  const panel = workersPanel({
    api: async (url) => {
      if (url.startsWith("/api/workers/list")) return {items: [w1], interactions: [secretCard, otherCard]};
      if (url.includes("worker_id=w1")) return {worker: w1, turns: []};
      throw new Error("unexpected url " + url);
    },
    post: async (url, body) => {
      posted.push({url, body});
      return {interactions: [otherCard]};
    },
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  await panel.open();
  const intEl = byId.get("workers-interactions");
  const secretInputs = intEl.querySelectorAll(".workers-int-secret");
  assert.equal(secretInputs.length, 1);
  assert.equal(secretInputs[0].type, "password");
  assert.equal(secretInputs[0].autocomplete, "new-password");
  assert.equal(intEl.querySelectorAll(".workers-int-input").length, 0, "secret card must not render plaintext textarea");

  // Type secret, page away to otherCard and page back -> secret MUST NOT persist in draft!
  secretInputs[0].value = "secret-not-drafted";
  const pagerBtns = intEl.querySelectorAll(".workers-int-pager")[0].querySelectorAll("button");
  pagerBtns[1].click(); // next -> otherCard
  assert.equal(secretInputs[0].value, "", "secret input value must be cleared when switching cards");
  const pagerBtns2 = intEl.querySelectorAll(".workers-int-pager")[0].querySelectorAll("button");
  pagerBtns2[0].click(); // prev -> secretCard
  const secretInputsAgain = intEl.querySelectorAll(".workers-int-secret");
  assert.equal(secretInputsAgain[0].value || "", "", "secret input must never be restored from drafts");

  // Enter secret and submit -> sent via answers[tok] and input cleared.
  secretInputsAgain[0].value = "tok-live-123";
  const sendBtn = intEl.querySelectorAll(".workers-int-actions")[0].querySelectorAll("button")[0];
  sendBtn.click();
  await new Promise(r => setTimeout(r, 20));
  assert.equal(posted.length, 1);
  assert.deepEqual(posted[0].body, {
    request_id: "wir_sec",
    decision: "answer",
    answers: {tok: ["tok-live-123"]},
  });
  assert.equal(secretInputsAgain[0].value, "", "secret input must be cleared on submit");
  panel.stop();
});

test("Workers panel secret card survives reopen, clears on close, preserves live input on new queued request, and isolates secret options from drafts", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "codex-1", harness_id: "codex", access_mode: "workspace_write", state: "running", workspace_root: "F:\\proj"};
  const secretCard = {
    request_id: "wir_sec_reopen",
    kind: "input",
    worker_id: "w1",
    worker_alias: "codex-1",
    harness_id: "codex",
    workspace_root: "F:\\proj",
    summary: "Enter secret",
    questions: [{
      id: "sec_q",
      question: "Pick or enter secret",
      is_secret: true,
      options: [{label: "VaultA"}, {label: "VaultB"}],
    }],
    visible_to_human: true,
  };
  const extraCard = {
    request_id: "wir_other_worker",
    kind: "approval",
    worker_id: "w2",
    worker_alias: "claude-2",
    harness_id: "claude-code",
    workspace_root: "F:\\proj",
    tool_name: "Bash",
    summary: "Run check",
    allow_session_ok: true,
    visible_to_human: true,
  };
  let liveInteractions = [secretCard];
  const posted = [];
  const panel = workersPanel({
    api: async (url) => {
      if (url.startsWith("/api/workers/list")) return {items: [w1], interactions: liveInteractions};
      if (url.includes("worker_id=w1")) return {worker: w1, turns: []};
      throw new Error("unexpected url " + url);
    },
    post: async (url, body) => {
      posted.push({url, body});
      liveInteractions = liveInteractions.filter(x => x.request_id !== body.request_id);
      return {interactions: liveInteractions};
    },
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  // 1) Close and reopen same secret question -> DOM rebuilt, password input registered, submit posts!
  await panel.open();
  const intEl = byId.get("workers-interactions");
  const firstInput = intEl.querySelectorAll(".workers-int-secret")[0];
  firstInput.value = "stale-before-close";
  panel.stop();
  assert.equal(firstInput.value, "", "closing panel must wipe secret input value");
  assert.equal(intEl.children.length, 0, "closing panel must destroy secret card DOM");

  await panel.open();
  const reopenedInput = intEl.querySelectorAll(".workers-int-secret")[0];
  assert.ok(reopenedInput, "reopened panel must render fresh password input");
  assert.equal(reopenedInput.value || "", "", "reopened secret input must be empty");

  // 2) Another worker queues a new request while user is typing -> live input & DOM ref MUST stay intact!
  reopenedInput.value = "typing-live-secret";
  const optChip0 = intEl.querySelectorAll(".workers-int-opt")[0];
  optChip0.click();
  assert.equal(optChip0.getAttribute("aria-pressed"), "true");

  liveInteractions = [secretCard, extraCard];
  await panel.refreshIfOpen();
  const afterQueueInput = intEl.querySelectorAll(".workers-int-secret")[0];
  assert.equal(afterQueueInput, reopenedInput, "background queue addition must preserve active secret input node");
  assert.equal(afterQueueInput.value, "typing-live-secret", "background queue addition must not wipe in-progress secret typing");
  assert.match(intEl.textContent, /1 \/ 2/, "header pager must update in place");

  // 3) Switch away to extraCard and back -> secret option selection MUST NOT persist in ordinary drafts!
  const pagerBtns = intEl.querySelectorAll(".workers-int-pager")[0].querySelectorAll("button");
  pagerBtns[1].click(); // -> extraCard
  const pagerBtns2 = intEl.querySelectorAll(".workers-int-pager")[0].querySelectorAll("button");
  pagerBtns2[0].click(); // -> secretCard
  const optChipAfterReturn = intEl.querySelectorAll(".workers-int-opt")[0];
  assert.equal(optChipAfterReturn.getAttribute("aria-pressed"), "false", "secret option selection must not persist across card switch");

  // 4) Select secret option + type secret and submit after reopen -> POST succeeds and clears DOM!
  optChipAfterReturn.click();
  const finalInput = intEl.querySelectorAll(".workers-int-secret")[0];
  finalInput.value = "final-secret-99";
  const sendBtn = intEl.querySelectorAll(".workers-int-actions")[0].querySelectorAll("button")[0];
  sendBtn.click();
  await new Promise(r => setTimeout(r, 20));
  assert.equal(posted.length, 1, "reopened secret card must submit successfully");
  assert.deepEqual(posted[0].body, {
    request_id: "wir_sec_reopen",
    decision: "answer",
    answers: {sec_q: ["VaultA", "final-secret-99"]},
  });
  panel.stop();
});

test("multi-question input form binds per-question custom answers and blocks incomplete submit", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "agy-1", harness_id: "antigravity", access_mode: "read_only", state: "waiting_input", workspace_root: "F:\\proj"};
  const card = {
    request_id: "wir_multi",
    kind: "input",
    worker_id: "w1",
    worker_alias: "agy-1",
    harness_id: "antigravity",
    workspace_root: "F:\\proj",
    summary: "2 questions",
    questions: [
      {id: "q1", question: "Color", is_other: true, options: [{label: "Red"}, {label: "Blue"}]},
      {id: "q2", question: "Mode", is_other: true, options: [{label: "Fast"}, {label: "Thorough"}]},
    ],
    visible_to_human: true,
  };
  let liveInteractions = [card];
  const posted = [];
  const panel = workersPanel({
    api: async (url) => {
      if (url.startsWith("/api/workers/list")) return {items: [w1], interactions: liveInteractions};
      if (url.includes("worker_id=w1")) return {worker: w1, turns: []};
      throw new Error("unexpected url " + url);
    },
    post: async (url, body) => {
      posted.push({url, body});
      liveInteractions = [];
      return {interactions: []};
    },
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  await panel.open();
  try {
    const intEl = byId.get("workers-interactions");
    const chips = intEl.querySelectorAll(".workers-int-opt");
    const inputs = intEl.querySelectorAll(".workers-int-input");
    assert.equal(inputs.length, 2, "multi-question form should render one text input per is_other question");

    // Select Red for q1, then override q1 with custom text "Purple" -> single-select must clear Red!
    chips[0].click();
    const inputsMid = intEl.querySelectorAll(".workers-int-input");
    inputsMid[0].value = "Purple";
    for (const fn of inputsMid[0].listeners.get("input") || []) fn({target: inputsMid[0]});
    // Leave q2 empty -> submit must be blocked.
    const sendBtn = intEl.querySelectorAll(".workers-int-actions")[0].querySelectorAll("button")[0];
    sendBtn.click();
    await new Promise(r => setTimeout(r, 20));
    assert.equal(posted.length, 0, "incomplete multi-question submit must not post");

    // Type custom answer for q2 -> submit must include q1=["Purple"] (not Red) and q2=["Custom mode"].
    const inputsAfter = intEl.querySelectorAll(".workers-int-input");
    inputsAfter[1].value = "Custom mode";
    for (const fn of inputsAfter[1].listeners.get("input") || []) fn({target: inputsAfter[1]});
    const sendBtn2 = intEl.querySelectorAll(".workers-int-actions")[0].querySelectorAll("button")[0];
    sendBtn2.click();
    await new Promise(r => setTimeout(r, 20));
    assert.equal(posted.length, 1);
    assert.deepEqual(posted[0].body, {
      request_id: "wir_multi",
      decision: "answer",
      answers: {q1: ["Purple"], q2: ["Custom mode"]},
    });
  } finally {
    panel.stop();
  }
});

test("single-question single-select clears chip when typing custom textarea answer", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "agy-single", harness_id: "antigravity", access_mode: "read_only", state: "waiting_input", workspace_root: "F:\\proj"};
  const card = {
    request_id: "wir_single",
    kind: "input",
    worker_id: "w1",
    worker_alias: "agy-single",
    harness_id: "antigravity",
    workspace_root: "F:\\proj",
    summary: "Pick color",
    questions: [{id: "q1", question: "Color", is_other: true, options: [{label: "Red"}, {label: "Blue"}]}],
    visible_to_human: true,
  };
  let liveInteractions = [card];
  const posted = [];
  const panel = workersPanel({
    api: async (url) => {
      if (url.startsWith("/api/workers/list")) return {items: [w1], interactions: liveInteractions};
      if (url.includes("worker_id=w1")) return {worker: w1, turns: []};
      throw new Error("unexpected url " + url);
    },
    post: async (url, body) => {
      posted.push({url, body});
      liveInteractions = [];
      return {interactions: []};
    },
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  await panel.open();
  try {
    const intEl = byId.get("workers-interactions");
    const chips = intEl.querySelectorAll(".workers-int-opt");
    chips[0].click(); // selects Red
    const ta = intEl.querySelectorAll(".workers-int-input")[0];
    ta.value = "Purple";
    for (const fn of ta.listeners.get("input") || []) fn({target: ta});
    const sendBtn = intEl.querySelectorAll(".workers-int-actions")[0].querySelectorAll("button")[0];
    sendBtn.click();
    await new Promise(r => setTimeout(r, 20));
    assert.equal(posted.length, 1);
    assert.deepEqual(posted[0].body, {
      request_id: "wir_single",
      decision: "answer",
      text: "Purple",
      answers: {},
    });
  } finally {
    panel.stop();
  }
});

test("explicit_required multi-question form with all optional questions submits partial answer", async () => {
  const byId = installFakeDOM();
  const {workersPanel} = await import("../web/workers-panel.mjs");

  const w1 = {worker_id: "w1", alias: "agy-opt", harness_id: "antigravity", access_mode: "read_only", state: "waiting_input", workspace_root: "F:\\proj"};
  const card = {
    request_id: "wir_opt",
    kind: "input",
    worker_id: "w1",
    worker_alias: "agy-opt",
    harness_id: "antigravity",
    workspace_root: "F:\\proj",
    summary: "Optional details",
    explicit_required: true,
    questions: [
      {id: "q1", question: "Update README?", is_other: true, required: false},
      {id: "q2", question: "Extra notes?", is_other: true, required: false},
    ],
    visible_to_human: true,
  };
  let liveInteractions = [card];
  const posted = [];
  const panel = workersPanel({
    api: async (url) => {
      if (url.startsWith("/api/workers/list")) return {items: [w1], interactions: liveInteractions};
      if (url.includes("worker_id=w1")) return {worker: w1, turns: []};
      throw new Error("unexpected url " + url);
    },
    post: async (url, body) => {
      posted.push({url, body});
      liveInteractions = [];
      return {interactions: []};
    },
    listen: (t, e, cb) => t.addEventListener(e, cb),
    session: () => ({active: true}),
    notice: () => {},
  });

  await panel.open();
  try {
    const intEl = byId.get("workers-interactions");
    const inputs = intEl.querySelectorAll(".workers-int-input");
    assert.equal(inputs.length, 2);
    inputs[0].value = "yes";
    for (const fn of inputs[0].listeners.get("input") || []) fn({target: inputs[0]});
    const sendBtn = intEl.querySelectorAll(".workers-int-actions")[0].querySelectorAll("button")[0];
    sendBtn.click();
    await new Promise(r => setTimeout(r, 20));
    assert.equal(posted.length, 1);
    assert.deepEqual(posted[0].body, {
      request_id: "wir_opt",
      decision: "answer",
      answers: {q1: ["yes"]},
    });
  } finally {
    panel.stop();
  }
});
