import test from "node:test";
import assert from "node:assert/strict";
import {setLocale, getLocale} from "../web/sharedweb/i18n.mjs";
import {createPanelTurn} from "../web/panel/desktop-panel-turn.mjs";

function createPanelDOM() {
  const makeText = value => ({nodeType: 3, tagName: "#TEXT", data: String(value ?? ""), get textContent() { return this.data; }, set textContent(v) { this.data = String(v ?? ""); }, parentNode: null});
  const makeNode = (tag = "div") => {
    const attrs = new Map();
    const classes = new Set();
    const el = {
      tagName: tag.toUpperCase(),
      open: false,
      hidden: false,
      disabled: false,
      title: "",
      nodeType: 1,
      dataset: {},
      parentNode: null,
      childNodes: [],
      get children() { return this.childNodes.filter(n => n.nodeType === 1); },
      get childElementCount() { return this.children.length; },
      get textContent() { return this.childNodes.map(n => n.textContent).join(""); },
      set textContent(v) { this.replaceChildren(...(v ? [makeText(v)] : [])); },
      get className() { return [...classes].join(" "); },
      set className(v) { classes.clear(); for (const c of String(v || "").split(/\s+/).filter(Boolean)) classes.add(c); },
      classList: {
        add(...names) { for (const n of names) classes.add(n); },
        contains(name) { return classes.has(name); },
      },
      _detach(child) {
        if (!child?.parentNode) return;
        const idx = child.parentNode.childNodes.indexOf(child);
        if (idx >= 0) child.parentNode.childNodes.splice(idx, 1);
        child.parentNode = null;
      },
      append(...nodes) {
        for (const n of nodes) {
          if (!n) continue;
          const child = typeof n === "string" ? makeText(n) : n;
          this._detach(child);
          child.parentNode = this;
          this.childNodes.push(child);
        }
      },
      insertBefore(child, ref) {
        this._detach(child);
        child.parentNode = this;
        const idx = ref ? this.childNodes.indexOf(ref) : -1;
        if (idx < 0) this.childNodes.push(child);
        else this.childNodes.splice(idx, 0, child);
      },
      replaceChildren(...nodes) {
        for (const c of this.childNodes) c.parentNode = null;
        this.childNodes = [];
        this.append(...nodes);
      },
      replaceWith(next) {
        if (!this.parentNode) return;
        const p = this.parentNode;
        const idx = p.childNodes.indexOf(this);
        p._detach(next);
        next.parentNode = p;
        if (idx >= 0) p.childNodes.splice(idx, 1, next);
        this.parentNode = null;
      },
      remove() { this.parentNode?._detach(this); },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) ?? null; },
      querySelectorAll(sel) {
        const out = [];
        const walk = cur => {
          for (const c of cur.children) {
            if (sel.startsWith(".") && c.classList.contains(sel.slice(1))) out.push(c);
            else if (!sel.startsWith(".") && c.tagName === sel.toUpperCase()) out.push(c);
            walk(c);
          }
        };
        walk(this);
        return out;
      },
    };
    return el;
  };
  return {
    createElement: tag => makeNode(tag),
    createTextNode: text => makeText(text),
    createDocumentFragment: () => makeNode("#FRAGMENT"),
  };
}

test("side panel repositions reverse-paginated action by firstSeq, removes empty groups, and updates cross-commentary actions in place", async () => {
  const prevDoc = globalThis.document;
  const prevLocale = getLocale();
  globalThis.document = /** @type {any} */ (createPanelDOM());
  setLocale("zh-CN");

  // Tail page arrives first: [seq 3: B running, seq 4: A completed].
  // Earlier page later arrives: [seq 1: A running, seq 2: commentary].
  // Expected after clicking Earlier logs: Group0([A(1, completed)]) -> Commentary(2) -> Group1([B(3, running)]).
  let turnState = "running";
  let tailEntries = [
    {seq: 3, item_id: "cmdB", kind: "command", summary: "go vet", tool_status: "running", timestamp: "2027-01-01T10:00:03.000Z"},
    {seq: 4, item_id: "cmdA", kind: "command", summary: "go test", tool_status: "completed", exit_code: 0, timestamp: "2027-01-01T10:00:04.000Z"},
  ];
  const earlierEntries = [
    {seq: 1, item_id: "cmdA", kind: "command", summary: "go test", tool_status: "running", timestamp: "2027-01-01T10:00:01.000Z"},
    {seq: 2, item_id: "c1", kind: "commentary", summary: "阶段说明", timestamp: "2027-01-01T10:00:02.000Z"},
  ];
  let jumps = 0;

  const turn = createPanelTurn(
    {turn_id: "t_rev", turn_seq: 1, state: "running", prompt_preview: "检查"},
    {
      win: {},
      disposed: () => false,
      harnessID: () => "codex",
      copyOptions: {},
      scrolling: {nearEnd: () => true, jump() { jumps++; }},
      error: err => { throw err; },
      onDetail() {},
      async read(args) {
        if (args.action === "detail") {
          return {
            turn: {turn_id: "t_rev", worker_id: "w1", harness_id: "codex", state: turnState},
            activity: {commentaries: []},
          };
        }
        if (args.action === "logs") {
          if (args.before_seq) return {entries: earlierEntries, earlier_before_seq: 0, has_more: false};
          if (args.tail) return {entries: tailEntries, earlier_before_seq: 3, has_more: false};
          const after = Number(args.after_seq || 0);
          return {entries: tailEntries.filter(e => e.seq > after), has_more: false};
        }
        if (args.action === "result") return {text: "完成", complete: true};
        return {};
      },
    },
  );

  try {
    turn.root.open = true;
    await turn.refresh();
    const eventsArea = turn.root.querySelectorAll(".events")[0];
    let groups = eventsArea.querySelectorAll(".tool-group");
    assert.equal(groups.length, 1);
    assert.equal(groups[0].querySelectorAll(".tool-group-label")[0].textContent, "动作 · 2 · 正在执行命令");
    groups[0].open = true;

    const rowA = groups[0].querySelectorAll(".event").find(r => r.dataset.actionKey === "tool:cmdA");
    const rowB = groups[0].querySelectorAll(".event").find(r => r.dataset.actionKey === "tool:cmdB");
    assert.ok(rowA && rowB);
    assert.equal(rowA.dataset.tone, "ok");
    assert.equal(rowB.dataset.tone, "warn");

    // Click "Earlier logs" -> A must move to a new group BEFORE commentary while keeping completed state & same DOM node.
    const moreBtn = eventsArea.children[1];
    await moreBtn.onclick();
    groups = eventsArea.querySelectorAll(".tool-group");
    assert.equal(groups.length, 2, "expected A moved before commentary into its own earlier group");
    assert.equal(groups[0].querySelectorAll(".event").length, 1);
    assert.equal(groups[0].querySelectorAll(".event")[0], rowA, "rowA DOM node must be reused during repositioning");
    assert.equal(rowA.dataset.seq, "1");
    assert.equal(rowA.dataset.tone, "ok", "reverse pagination must never regress completed state back to running");
    assert.match(rowA.textContent, /go test \(3s\)/, "backfilled startedAt enables elapsed duration");
    assert.equal(groups[0].querySelectorAll(".tool-group-label")[0].textContent, "动作 · 1");

    assert.equal(groups[1].open, true, "existing group containing B must preserve open state");
    assert.equal(groups[1].querySelectorAll(".event").length, 1);
    assert.equal(groups[1].querySelectorAll(".event")[0], rowB);
    assert.equal(groups[1].querySelectorAll(".tool-group-label")[0].textContent, "动作 · 1 · 正在执行命令");

    // Cross-commentary completion for B: seq 5 commentary arrives, then seq 6 B completes -> updates B in place in groups[1]!
    const jumpsBefore = jumps;
    tailEntries = [
      ...tailEntries,
      {seq: 5, item_id: "c2", kind: "commentary", summary: "第二阶段", timestamp: "2027-01-01T10:00:05.000Z"},
      {seq: 6, item_id: "cmdB", kind: "command", summary: "go vet (detailed result line)", tool_status: "failed", exit_code: 1, timestamp: "2027-01-01T10:00:06.000Z"},
    ];
    await turn.refresh();
    groups = eventsArea.querySelectorAll(".tool-group");
    assert.equal(groups.length, 2, "cross-commentary completion must NOT create a third group");
    assert.equal(groups[1].querySelectorAll(".event")[0], rowB, "B must update in place on the same DOM row");
    assert.equal(rowB.dataset.tone, "error");
    assert.match(rowB.textContent, /失败 · 退出码 1/);
    assert.equal(groups[1].querySelectorAll(".tool-group-label")[0].textContent, "动作 · 1 · 失败");
    assert.ok(jumps > jumpsBefore, "in-place update when pinned near end must still trigger follow scroll");

    // Subsequent in-place-only update (zero new rows added, only existing row text grows) must also follow scroll.
    const jumpsBeforeOnlyUpdate = jumps;
    tailEntries = [
      ...tailEntries,
      {seq: 7, item_id: "cmdB", kind: "permission_denied", tool_status: "failed", summary: "blocked by read-only policy", timestamp: "2027-01-01T10:00:07.000Z"},
    ];
    await turn.refresh();
    assert.ok(jumps > jumpsBeforeOnlyUpdate, "in-place-only update must keep bottom scroll pinned");
    assert.match(rowB.textContent, /blocked by read-only policy/);

    turn.dispose();
  } finally {
    setLocale(prevLocale);
    globalThis.document = prevDoc;
  }
});

test("side panel omits approval_mode metadata, defers terminal cleanup while has_more=true, and marks interrupted orphans after draining", async () => {
  const prevDoc = globalThis.document;
  const prevLocale = getLocale();
  globalThis.document = /** @type {any} */ (createPanelDOM());
  setLocale("zh-CN");

  let turnState = "running";
  let forwardCalls = 0;
  let midDrainRowText = "";
  let midDrainLabelText = "";
  const turn = createPanelTurn(
    {turn_id: "t_meta", turn_seq: 1, state: "running", prompt_preview: "中断测试"},
    {
      win: {},
      disposed: () => false,
      harnessID: () => "antigravity",
      copyOptions: {},
      scrolling: {nearEnd: () => false, jump() {}},
      error: err => { throw err; },
      onDetail() {},
      async read(args) {
        if (args.action === "detail") {
          return {
            turn: {turn_id: "t_meta", worker_id: "w1", harness_id: "antigravity", state: turnState},
            activity: {commentaries: []},
          };
        }
        if (args.action === "logs") {
          if (args.tail) {
            return {
              entries: [
                {seq: 1, kind: "approval_mode", summary: "ask_human"},
                {seq: 2, item_id: "c1", kind: "commentary", summary: "开始"},
                {seq: 3, item_id: "cmd1", kind: "command", summary: "sleep 60", tool_status: "running"},
              ],
              earlier_before_seq: 0,
              has_more: false,
            };
          }
          forwardCalls++;
          if (forwardCalls === 1) {
            // Forward page 1 on terminal turn STILL has more logs -> must NOT prematurely flip Running to Interrupted!
            return {
              entries: [
                {seq: 4, item_id: "cmd2", kind: "command", summary: "echo ok", tool_status: "running"},
              ],
              has_more: true,
            };
          }
          // Capture DOM state mid-drain (after forward page 1 returned has_more=true on interrupted turn).
          const eventsArea = turn.root.querySelectorAll(".events")[0];
          const grp = eventsArea.querySelectorAll(".tool-group")[0];
          midDrainLabelText = grp.querySelectorAll(".tool-group-label")[0].textContent;
          midDrainRowText = grp.querySelectorAll(".event")[0].textContent;
          // Forward page 2 finishes draining: cmd2 completed normally, cmd1 was genuinely orphaned by interruption.
          return {
            entries: [
              {seq: 5, item_id: "cmd2", kind: "command", summary: "echo ok", tool_status: "completed", exit_code: 0},
            ],
            has_more: false,
          };
        }
        if (args.action === "result") return {text: "", complete: true};
        return {};
      },
    },
  );

  try {
    turn.root.open = true;
    await turn.refresh();
    // Transition turn to terminal interrupted with 2 remaining forward log pages.
    turnState = "interrupted";
    await turn.refresh();
    assert.equal(forwardCalls, 2, "must actually perform multi-page forward drain");
    assert.match(midDrainRowText, /command · 运行中/, "while has_more=true on terminal turn, running row must NOT prematurely become Interrupted");
    assert.match(midDrainLabelText, /正在执行命令/, "while has_more=true, group summary must keep active state");

    const eventsArea = turn.root.querySelectorAll(".events")[0];
    const groups = eventsArea.querySelectorAll(".tool-group");
    assert.equal(groups.length, 1, "approval_mode before commentary must NOT create an orphan action group");
    assert.equal(groups[0].querySelectorAll(".tool-group-label")[0].textContent, "动作 · 2");
    const rows = groups[0].querySelectorAll(".event");
    assert.equal(rows.length, 2);
    assert.match(rows[0].textContent, /command · 已中断/, "interrupted orphan must become Interrupted after forward logs drain");
    assert.doesNotMatch(rows[0].textContent, /运行中/);
    assert.match(rows[1].textContent, /command · 已完成/, "cmd2 completion from page 2 must settle as Completed");
    assert.equal(rows[1].dataset.tone, "ok");
    turn.dispose();
  } finally {
    setLocale(prevLocale);
    globalThis.document = prevDoc;
  }
});

test("side panel idle poll over 50 static action rows performs zero row attribute writes", async () => {
  const prevDoc = globalThis.document;
  const prevLocale = getLocale();
  globalThis.document = /** @type {any} */ (createPanelDOM());
  setLocale("zh-CN");

  const initialEntries = Array.from({length: 50}, (_, i) => ({
    seq: i + 1,
    item_id: `cmd_${i + 1}`,
    kind: "command",
    summary: `step ${i + 1}`,
    tool_status: "completed",
    exit_code: 0,
  }));

  const turn = createPanelTurn(
    {turn_id: "t_idle", turn_seq: 1, state: "running", prompt_preview: "静默轮询"},
    {
      win: {},
      disposed: () => false,
      harnessID: () => "codex",
      copyOptions: {},
      scrolling: {nearEnd: () => false, jump() {}},
      error: err => { throw err; },
      onDetail() {},
      async read(args) {
        if (args.action === "detail") {
          return {
            turn: {turn_id: "t_idle", worker_id: "w1", harness_id: "codex", state: "running"},
            activity: {commentaries: []},
          };
        }
        if (args.action === "logs") {
          if (args.tail) return {entries: initialEntries, earlier_before_seq: 0, has_more: false};
          return {entries: [], has_more: false};
        }
        if (args.action === "result") return {text: "", complete: true};
        return {};
      },
    },
  );

  try {
    turn.root.open = true;
    await turn.refresh();
    const group = turn.root.querySelectorAll(".tool-group")[0];
    const rows = group.querySelectorAll(".event");
    assert.equal(rows.length, 50);

    let actionKeyWrites = 0;
    for (const row of rows) {
      let current = row.dataset.actionKey;
      Object.defineProperty(row.dataset, "actionKey", {
        configurable: true,
        enumerable: true,
        get: () => current,
        set: val => { actionKeyWrites++; current = val; },
      });
    }

    await turn.refresh();
    assert.equal(actionKeyWrites, 0, "idle poll with no new entries or phase change must perform 0 row writes");
    turn.dispose();
  } finally {
    setLocale(prevLocale);
    globalThis.document = prevDoc;
  }
});
