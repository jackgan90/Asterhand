import test from "node:test";
import assert from "node:assert/strict";
import {setLocale} from "../web/sharedweb/i18n.mjs";
import {createPanelTurn} from "../web/panel/desktop-panel-turn.mjs";
import {createPanelMarkdown} from "../web/panel/desktop-panel-markdown.mjs";
import {renderWorkerMarkdownBlock} from "../web/sharedweb/workers-markdown.mjs";
import {desktopPanelElements, mountDesktopPanel} from "../web/panel/desktop-panel-app.mjs";

function createFakeDOM() {
  const makeNode = (tag = "div", id = "") => {
    const attrs = new Map();
    const listeners = new Map();
    const classes = new Set();
    const node = {
      id,
      tagName: tag.toUpperCase(),
      open: false,
      hidden: false,
      disabled: false,
      readOnly: false,
      checked: false,
      value: "",
      title: "",
      nodeType: tag === "#TEXT" ? 3 : 1,
      data: "",
      get length() { return this.data.length; },
      appendData(value) { this.data += value; },
      get textContent() { return this.nodeType === 3 ? this.data : this.childNodes.map(n => n.textContent).join(""); },
      set textContent(value) {
        if (this.nodeType === 3) this.data = String(value);
        else this.replaceChildren(...(value ? [makeText(value)] : []));
      },
      dataset: {},
      parentNode: null,
      childNodes: [],
      get children() { return this.childNodes.filter(n => n.nodeType === 1); },
      get lastChild() { return this.childNodes.at(-1); },
      options: [],
      scrollTop: 0,
      scrollHeight: 0,
      clientHeight: 100,
      blurCount: 0,
      style: {
        _props: new Map(),
        colorScheme: "",
        setProperty(k, v) { this._props.set(k, v); },
        removeProperty(k) { this._props.delete(k); },
      },
      get className() { return [...classes].join(" "); },
      set className(v) {
        classes.clear();
        for (const c of String(v || "").split(/\s+/).filter(Boolean)) classes.add(c);
      },
      classList: {
        add(...names) { for (const n of names) classes.add(n); },
        contains(name) { return classes.has(name); },
      },
      get childElementCount() { return this.children.length; },
      _detach(child) {
        if (!child?.parentNode) return;
        const idx = child.parentNode.childNodes.indexOf(child);
        if (idx >= 0) child.parentNode.childNodes.splice(idx, 1);
        if (child.parentNode.tagName === "SELECT") {
          const oi = child.parentNode.options.indexOf(child);
          if (oi >= 0) child.parentNode.options.splice(oi, 1);
        }
        child.parentNode = null;
      },
      _expand(nodes) {
        const out = [];
        for (const n of nodes) {
          if (!n) continue;
          if (n.tagName === "#FRAGMENT") {
            out.push(...n.childNodes.splice(0));
            for (const c of out) c.parentNode = null;
          } else {
            out.push(n);
          }
        }
        return out;
      },
      append(...nodes) {
        for (const child of this._expand(nodes)) {
          if (typeof child === "string") { this.append(makeText(child)); continue; }
          this._detach(child);
          child.parentNode = this;
          this.childNodes.push(child);
          if (this.tagName === "SELECT" && child.tagName === "OPTION") this.options.push(child);
        }
      },
      prepend(...nodes) {
        const list = this._expand(nodes);
        for (let i = list.length - 1; i >= 0; i--) {
          const child = list[i];
          if (typeof child === "string" || child.tagName === "#TEXT") continue;
          this._detach(child);
          child.parentNode = this;
          this.childNodes.unshift(child);
        }
      },
      replaceChildren(...nodes) {
        for (const c of this.childNodes) c.parentNode = null;
        this.childNodes = [];
        this.options = [];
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
      remove() {
        this.parentNode?._detach(this);
      },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) ?? null; },
      addEventListener(type, fn) {
        if (!listeners.has(type)) listeners.set(type, []);
        listeners.get(type).push(fn);
      },
      removeEventListener(type, fn) {
        const list = listeners.get(type);
        if (!list) return;
        const idx = list.indexOf(fn);
        if (idx >= 0) list.splice(idx, 1);
      },
      dispatch(type, event = {}) {
        for (const fn of [...(listeners.get(type) || [])]) fn(event);
      },
      blur() {
        this.blurCount++;
        this.dispatch("blur", {});
      },
      querySelectorAll(selector) {
        const found = [];
        const walk = cur => {
          for (const ch of cur.children || []) {
            if (matches(ch, selector)) found.push(ch);
            walk(ch);
          }
        };
        walk(this);
        return found;
      },
    };
    return node;
  };

  const makeText = text => Object.assign(makeNode("#TEXT"), {data: String(text)});
  const matches = (el, sel) => {
    if (sel.startsWith(".")) return el.classList.contains(sel.slice(1));
    return el.tagName === sel.toUpperCase();
  };

  const ids = [
    "brand-name", "project", "model", "worker", "meta", "stats", "state", "elapsed", "pending",
    "questions", "questions-secret", "questions-more", "question-items", "review-outcome",
    "notice", "message", "composer", "no-steer", "scroll", "empty", "filter", "turns", "fault",
    "workers", "draft", "attention", "send", "retry", "stop", "earlier", "others", "refresh",
    "dismiss", "latest",
  ];
  const byId = new Map(ids.map(id => [id, makeNode(id === "workers" ? "select" : "div", id)]));
  byId.get("fault").hidden = true;

  const doc = {
    title: "",
    hidden: false,
    activeElement: null,
    documentElement: makeNode("html", "html"),
    body: makeNode("body", "body"),
    getElementById: id => byId.get(id),
    createElement: tag => makeNode(tag),
    createDocumentFragment: () => makeNode("#FRAGMENT"),
    createTextNode: makeText,
    querySelectorAll: () => [],
    _listeners: new Map(),
    addEventListener(type, fn) {
      if (!this._listeners.has(type)) this._listeners.set(type, []);
      this._listeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const list = this._listeners.get(type);
      if (!list) return;
      const idx = list.indexOf(fn);
      if (idx >= 0) list.splice(idx, 1);
    },
    dispatch(type, event = {}) {
      for (const fn of [...(this._listeners.get(type) || [])]) fn(event);
    },
  };
  return {doc, byId};
}

function markdownView(t) {
  const prior = globalThis.document;
  const {doc} = createFakeDOM();
  globalThis.document = doc;
  t.after(() => { globalThis.document = prior; });
  const body = doc.createElement("div");
  const copied = [];
  const md = createPanelMarkdown(body, {copy: text => copied.push(text)});
  const show = (text, id = "first", clipped = false) => {
    const next = md.prepare(text, id, clipped);
    md.reveal(next.text.length);
  };
  return {body, md, copied, show, find: selector => body.querySelectorAll(selector)};
}

test("live Markdown never shows the candidate pipe header, protects code and extends cells in place", t => {
  const {body, md, copied, show, find} = markdownView(t);
  const header = "### 验证\n\n| 执行命令 | 结果 |\n|:---|---:|\n";
  for (let i = 1; i <= header.length; i++) {
    show(header.slice(0, i));
    assert.doesNotMatch(body.textContent, /[|#]/);
  }
  assert.equal(find("h4")[0].textContent, "验证");
  const table = find("table")[0];
  const button = find("button")[0];
  assert.deepEqual(find("th").map(cell => cell.getAttribute("data-align")), ["left", "right"]);
  assert.equal(find("tbody").length, 0);
  show(header + "| `go test | tee");
  assert.deepEqual(find("td").map(cell => cell.textContent), ["go test | tee", ""]);
  const code = find("code")[0];
  const row = "| `go test | tee` | **通过** |";
  const {text} = md.prepare(header + row, "first", false);
  md.reveal(text.length - 1);
  assert.equal(find("strong")[0].textContent, "通");
  assert.equal(button.disabled, true);
  md.reveal(text.length);
  assert.equal(find("table")[0], table);
  assert.equal(find("code")[0], code);
  assert.equal(find("button")[0], button);
  assert.equal(button.disabled, false);
  button.onclick();
  assert.deepEqual(copied, [header.slice(header.indexOf("|")) + row]);
  show(header + row + "\n| a\\|b | 完成<br>√ |\n\n> 完成");
  assert.deepEqual(find("td").map(cell => cell.textContent), ["go test | tee", "通过", "a|b", "完成√"]);
  assert.equal(find("br").length, 1);
  assert.equal(find("blockquote")[0].textContent, "完成");
});

test("live Markdown releases disqualified and clipped candidates and resets when switching segments", t => {
  const {body, show, find} = markdownView(t);
  const candidate = "| 普通 | 文本 |";
  show(candidate);
  assert.equal(body.hidden, true);
  show(candidate + "\n说明");
  assert.equal(body.textContent, candidate + "\n说明");
  show(candidate, "second");
  assert.equal(body.textContent, "");
  show(candidate, "second", true);
  assert.equal(body.textContent, candidate);
  show("A | B");
  assert.equal(body.textContent.trim(), "A");
  show("A | B\n-");
  assert.equal(body.textContent.trim(), "A");
  show("A | B\n--- | ---\nleft | right");
  assert.equal(find("table").length, 1);
  show("内容修订");
  assert.equal(body.textContent, "内容修订");
  show("");
  assert.equal(body.childNodes.length, 0);
  assert.equal(body.hidden, true);
});

test("live Markdown handles incomplete emphasis and fences and copies only current code", t => {
  const {body, show, find, copied} = markdownView(t);
  for (const text of ["2*3", "git add src/*.go", "2 ** 3"]) {
    show(text);
    assert.equal(body.textContent, text);
  }
  show("**加粗");
  assert.equal(find("strong")[0].textContent, "加粗");
  show("**加粗** 和 *斜体*");
  assert.equal(find("em")[0].textContent, "斜体");
  const prefix = "**加粗** 和 *斜体*\n\n- 列表\n\n~~~sh\n";
  show(prefix);
  assert.equal(find(".md-bullet")[0].textContent, "• 列表");
  const code = find("code")[0];
  const value = "  echo '<img src=x>🚀'\n| A | B |\n|---|---|";
  show(prefix + value + "\n~~");
  assert.equal(code.textContent, value);
  show(prefix + value + "\n~~~\n\n结束");
  assert.equal(find("code")[0], code);
  assert.equal(find("img").length, 0);
  assert.equal(find("table").length, 0);
  assert.ok(body.textContent.endsWith("结束"));
  find("button")[0].onclick();
  assert.deepEqual(copied, [value]);
});

test("live Markdown obeys the worker renderer's fallback budgets", t => {
  const {body, show, find} = markdownView(t);
  for (const text of ["**".repeat(1100), "| A | B |\n|---|---|\n" + "| x | y |\n".repeat(201)]) {
    show(text);
    assert.equal(find("table").length, 0);
    assert.equal(body.textContent, renderWorkerMarkdownBlock(text, "").textContent);
  }
});

test("a stream update keeps the reading position through reflow, replacement and interrupted output", async t => {
  const prior = globalThis.document;
  globalThis.document = createFakeDOM().doc;
  t.after(() => { globalThis.document = prior; });
  let state = "running", preview = "A | B", id = "p1", jumps = 0;
  const turn = createPanelTurn({turn_id: "live", state}, {
    win: {matchMedia: () => ({matches: true})},
    disposed: () => false, onDetail() {}, copyOptions: {},
    scrolling: {
      nearEnd: () => !turn.root.querySelectorAll(".live-body")[0].textContent,
      jump: () => jumps++,
    },
    async read(args) {
      if (args.action === "detail") return {
        turn: {state, turn_id: "live"},
        activity: {preview_id: id, preview, commentaries: []},
      };
      if (args.action === "logs") return {entries: []};
      if (args.part === "answer") return {text: "", partial_output: preview, complete: true};
      return {text: "prompt", complete: true};
    },
  });
  t.after(() => turn.dispose());
  turn.root.open = true;
  await turn.refresh();
  const live = turn.root.querySelectorAll(".live-body")[0];
  const first = jumps;
  preview += "\n--- | ---\n1 | 2";
  await turn.refresh();
  assert.equal(live.querySelectorAll("table").length, 1);
  preview = "### 修订\n\n| 状态 |\n|---|\n| 继续 |";
  await turn.refresh();
  assert.equal(live.querySelectorAll("h4")[0].textContent, "修订");
  id = "p2";
  preview = "| 最新 |\n|---|\n| 中断 |";
  await turn.refresh();
  assert.equal(jumps, first, "clearing the old body mid-update must not re-enable following");
  assert.equal(live.querySelectorAll("table").length, 1);
  state = "interrupted";
  await turn.refresh();
  assert.equal(live.childNodes.length, 0);
  assert.equal(turn.root.querySelectorAll("table").length, 1);
  assert.equal(turn.root.querySelectorAll("td")[0].textContent, "中断");
});

test("createPanelTurn collapses consecutive tool calls by default, preserves expansion across polls/prepend/relocalize, and keeps .live-dots stable", async () => {
  const prevDoc = globalThis.document;
  const {doc} = createFakeDOM();
  globalThis.document = /** @type {any} */ (doc);
  setLocale("zh-CN");

  let clock = 0;
  let nextFrame = 1;
  /** @type {Map<number, (ts: number) => void>} */
  const rafQueue = new Map();
  const win = {
    performance: {now: () => clock},
    requestAnimationFrame: cb => { const id = nextFrame++; rafQueue.set(id, cb); return id; },
    cancelAnimationFrame: id => { rafQueue.delete(id); },
    matchMedia: () => ({matches: false}),
  };

  let turnState = "running";
  let turnProgress = "running cmd 1";
  let preview = "";
  let previewRev = 0;
  let answerItemIDs = [];
  let logEntries = [
    {seq: 3, item_id: "c1", kind: "commentary", summary: "short"},
    {seq: 4, item_id: "cmd1", kind: "command", summary: "go test ./web", tool_status: "running"},
    {seq: 5, kind: "approval_auto", summary: "Codex Guardian reviewing..."},
    {seq: 6, item_id: "cmd1", kind: "command", summary: "go test ./web", tool_status: "completed", exit_code: 0},
  ];
  let earlierEntries = [
    {seq: 1, item_id: "cmd0", kind: "command", summary: "git status", tool_status: "completed", exit_code: 0},
    {seq: 2, item_id: "c0", kind: "commentary", summary: "准备检查"},
  ];

  const turn = createPanelTurn(
    {turn_id: "t1", turn_seq: 1, state: "running", prompt_preview: "检查"},
    {
      win,
      disposed: () => false,
      harnessID: () => "codex",
      copyOptions: {},
      scrolling: {nearEnd: () => true, jump() {}},
      error: err => { throw err; },
      onDetail() {},
      async read(args) {
        if (args.action === "detail") {
          return {
            turn: {
              turn_id: "t1", worker_id: "w1", harness_id: "codex",
              state: turnState, progress: turnProgress, answer_item_ids: answerItemIDs,
            },
            activity: {
              commentaries: args.after_commentary_seq ? [] : [{seq: 1, item_id: "c1", text: "第一段阶段说明"}],
              preview, preview_id: preview ? "p1" : "", preview_revision: previewRev,
            },
          };
        }
        if (args.action === "logs") {
          if (args.before_seq) return {entries: earlierEntries, earlier_before_seq: 0, has_more: false};
          if (args.tail) return {entries: logEntries, earlier_before_seq: 3, has_more: false};
          const after = Number(args.after_seq || 0);
          return {entries: logEntries.filter(e => e.seq > after), has_more: false};
        }
        if (args.action === "result") return {text: "结果正文", complete: true};
        return {};
      },
    },
  );

  try {
    turn.root.open = true;
    await turn.refresh();

    // 1. Logs container has inline commentary + single collapsed action group (cmd1 merged + unkeyed review = 2 actions).
    const eventsArea = turn.root.querySelectorAll(".events")[0];
    const groups = eventsArea.querySelectorAll(".tool-group");
    assert.equal(groups.length, 1);
    assert.equal(groups[0].open, false, "action group must default to collapsed");
    assert.equal(groups[0].querySelectorAll(".tool-group-label")[0].textContent, "动作 · 2");
    assert.equal(groups[0].querySelectorAll(".event").length, 2);

    // 2. Working indicator renders persistent 3-dot element without ellipsis in text.
    const liveDots = turn.root.querySelectorAll(".live-dots")[0];
    const liveHead = turn.root.querySelectorAll(".live-head")[0];
    assert.equal(liveDots.children.length, 3);
    assert.equal(liveDots.getAttribute("aria-hidden"), "true");
    assert.equal(liveHead.children[0].textContent, "Codex 正在处理");

    // Expand action group, append another running tool, and change turn.progress ->
    // open state and .live-dots DOM identity must both survive.
    groups[0].open = true;
    logEntries = [
      ...logEntries,
      {seq: 7, item_id: "cmd2", kind: "command", summary: "go vet ./...", tool_status: "running"},
    ];
    turnProgress = "running cmd 2";
    await turn.refresh();
    assert.equal(groups[0].open, true, "incremental poll must keep user-expanded action group open");
    assert.equal(groups[0].querySelectorAll(".tool-group-label")[0].textContent, "动作 · 3 · 正在执行命令");
    assert.equal(groups[0].dataset.tone, "running");
    assert.equal(turn.root.querySelectorAll(".live-dots")[0], liveDots, ".live-dots DOM node must stay persistent");

    // Locale switch re-translates both action-group summary and working label in place while keeping open state.
    setLocale("en-US");
    turn.relocalize();
    assert.equal(groups[0].open, true);
    assert.equal(groups[0].querySelectorAll(".tool-group-label")[0].textContent, "Actions · 3 · Running command");
    assert.equal(liveHead.children[0].textContent, "Codex is working");
    assert.equal(turn.root.querySelectorAll(".live-dots")[0], liveDots);

    // 4. Streaming preview animates progressively via RAF rather than snapping immediately.
    preview = "Streaming output line one.\nStreaming output line two.";
    previewRev = 1;
    await turn.refresh();
    const liveBody = turn.root.querySelectorAll(".live-body")[0];
    assert.equal(liveBody.textContent, "S");
    assert.equal(turn.streaming, true);
    assert.ok(rafQueue.size > 0);
    for (let i = 0; i < 60 && rafQueue.size > 0; i++) {
      clock += 20;
      const batch = [...rafQueue.values()];
      rafQueue.clear();
      for (const cb of batch) cb(clock);
    }
    assert.equal(liveBody.textContent, preview);
    assert.equal(turn.streaming, false);

    // Prepending earlier logs adds earlier tool group + earlier commentary cleanly.
    const moreBtn = eventsArea.children[1];
    await moreBtn.onclick();
    assert.equal(eventsArea.querySelectorAll(".tool-group").length, 2);

    // Pruning commentary c1 between two tool groups merges adjacent groups into one while preserving open=true.
    // First remove c0 too or test pruning c1 when adjacent: let's add a trailing commentary c2 & tool cmd3, then prune c2.
    logEntries = [
      ...logEntries,
      {seq: 8, item_id: "c2", kind: "commentary", summary: "candidate answer"},
      {seq: 9, item_id: "cmd3", kind: "command", summary: "cleanup", tool_status: "completed", exit_code: 0},
    ];
    await turn.refresh();
    assert.equal(eventsArea.querySelectorAll(".tool-group").length, 3);
    turnState = "completed";
    answerItemIDs = ["c2"];
    await turn.refresh();
    // Pruning c2 merges group(cmd1, review, cmd2) + group(cmd3), AND terminal clears orphaned running status on cmd2.
    const afterMerge = eventsArea.querySelectorAll(".tool-group");
    assert.equal(afterMerge.length, 2);
    assert.equal(afterMerge[1].open, true);
    assert.equal(afterMerge[1].dataset.tone, undefined);
    assert.equal(afterMerge[1].querySelectorAll(".tool-group-label")[0].textContent, "Actions · 4");

    turn.dispose();
  } finally {
    setLocale("en-US");
    globalThis.document = prevDoc;
  }
});

test("mountDesktopPanel clears pointer focus ring on #workers switch while preserving keyboard focus and toggling root pause state", async () => {
  const prevDoc = globalThis.document;
  const {doc} = createFakeDOM();
  globalThis.document = /** @type {any} */ (doc);

  const win = {
    navigator: {language: "zh-CN"},
    addEventListener() {},
    removeEventListener() {},
  };

  const makeEntry = (id, state) => ({
    worker: {
      worker_id: id,
      alias: id,
      workspace_root: "F:/Asterhand",
      harness_id: "codex",
      access_mode: "read_only",
      state: state === "completed" ? "idle" : "running",
      supports_steer: true,
    },
    summary: {turn_count: 1, turns_seconds: 5, wall_seconds: 5, attention_count: 0},
    latest: {turn_id: id + "-t1", turn_seq: 1, state},
  });

  const panel = mountDesktopPanel({
    dom: desktopPanelElements(/** @type {any} */ (doc)),
    doc: /** @type {any} */ (doc),
    win: /** @type {any} */ (win),
    createTransport: ({onContext}) => ({
      async connect() { onContext({locale: "zh-CN"}); },
      dispose() {},
      async read(args) {
        if (args.action === "workers") {
          return {
            host: {id: "antigravity", name: "Antigravity", review_available: false},
            workers: [makeEntry("w1", "completed"), makeEntry("w2", "completed")],
          };
        }
        if (args.action === "turns") {
          return {turns: [makeEntry(args.worker_id, "completed").latest], has_more: false};
        }
        if (args.action === "detail") {
          return {
            turn: {turn_id: args.turn_id, worker_id: args.turn_id.split("-")[0], harness_id: "codex", state: "completed"},
            activity: {commentaries: []},
          };
        }
        if (args.action === "logs") return {entries: [], earlier_before_seq: 0, has_more: false};
        if (args.action === "result") return {text: "done", complete: true};
        return {};
      },
      async write() { return {}; },
      async review() { return {status: "pending"}; },
    }),
  });

  try {
    await new Promise(r => setTimeout(r, 25));
    const select = /** @type {any} */ (doc.getElementById("workers"));
    assert.equal(doc.documentElement.dataset.paused, "false");

    // Pointer-initiated switch (even across a popup blur/refocus cycle) keeps keyboardFocus unset and blurs #workers.
    doc.activeElement = select;
    doc.dispatch("pointerdown", {});
    select.dispatch("focus", {});
    assert.equal(select.dataset.keyboardFocus, undefined);
    // Simulate Chromium native popup opening/closing blur + refocus before change.
    select.dispatch("blur", {});
    select.dispatch("focus", {});
    assert.equal(select.dataset.keyboardFocus, undefined, "popup blur/refocus must not re-enable keyboard outline");
    select.value = "w2";
    select.onchange();
    assert.equal(select.blurCount, 1, "pointer selection must blur #workers immediately");
    await new Promise(r => setTimeout(r, 10));
    assert.equal(select.blurCount, 2, "deferred guard blurs again if host re-focused select after popup close");

    // Pointer focus followed by Escape blurs #workers.
    doc.activeElement = select;
    doc.dispatch("mousedown", {});
    doc.dispatch("keydown", {key: "Escape"});
    assert.equal(select.blurCount, 3);

    // Keyboard navigation opts into data-keyboard-focus and keeps focus on change.
    doc.activeElement = select;
    doc.dispatch("keydown", {key: "Tab"});
    select.dispatch("focus", {});
    assert.equal(select.dataset.keyboardFocus, "true");
    doc.dispatch("keydown", {key: "ArrowUp"});
    select.value = "w1";
    select.onchange();
    assert.equal(select.blurCount, 3, "keyboard switch must keep focus on #workers");
    select.dispatch("blur", {});
    assert.equal(select.dataset.keyboardFocus, undefined);

    // Hiding document pauses animations via root dataset.paused.
    doc.hidden = true;
    doc.dispatch("visibilitychange", {});
    assert.equal(doc.documentElement.dataset.paused, "true");
    doc.hidden = false;
    doc.dispatch("visibilitychange", {});
    assert.equal(doc.documentElement.dataset.paused, "false");

    panel.close();
  } finally {
    globalThis.document = prevDoc;
  }
});

test("createPanelTurn displays per-turn service_tier override when present", () => {
  const {doc} = createFakeDOM();
  const prevDoc = globalThis.document;
  globalThis.document = /** @type {any} */ (doc);
  try {
    setLocale("en-US");
    const win = {
      performance: {now: () => 0},
      requestAnimationFrame: () => 1,
      cancelAnimationFrame() {},
      matchMedia: () => ({matches: false}),
    };
    const hooks = {
      win,
      read: async () => ({}),
      scrolling: {nearEnd: () => false, jump() {}},
      disposed: () => false,
      copyOptions: {},
      harnessID: () => "codex",
      error() {},
      onDetail() {},
    };
    const withTier = createPanelTurn({turn_id: "t1", turn_seq: 1, state: "completed", service_tier: "standard", elapsed_seconds: 5}, hooks);
    try {
      const stampText = withTier.root.children[0].children[2].textContent;
      assert.match(stampText, /\bstandard\b/);
      withTier.update({turn_id: "t1", turn_seq: 1, state: "completed", elapsed_seconds: 5});
      assert.doesNotMatch(withTier.root.children[0].children[2].textContent, /\bstandard\b/);
    } finally {
      withTier.dispose();
    }
  } finally {
    globalThis.document = prevDoc;
  }
});

test("mountDesktopPanel keeps latest turn service_tier while detail loads, when detail omits it, and clears on worker switch", async () => {
  const prevDoc = globalThis.document;
  const {doc} = createFakeDOM();
  globalThis.document = /** @type {any} */ (doc);
  setLocale("en-US");

  /** @type {(v: any) => void} */
  let resolveDetail = () => {};
  const detailPromise = new Promise(resolve => { resolveDetail = resolve; });
  /** @type {() => void} */
  let markW1DetailRequested = () => {};
  const w1DetailRequested = new Promise(resolve => { markW1DetailRequested = resolve; });
  /** @type {() => void} */
  let markW1ResultRead = () => {};
  const w1ResultRead = new Promise(resolve => { markW1ResultRead = resolve; });
  /** @type {() => void} */
  let markW2ResultRead = () => {};
  const w2ResultRead = new Promise(resolve => { markW2ResultRead = resolve; });
  /**
   * @param {Promise<unknown>} promise
   * @param {string} label
   * @param {number} [ms]
   */
  const awaitSignal = (promise, label, ms = 1000) => new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(`timed out waiting for ${label}`)), ms);
    promise.then(
      () => { clearTimeout(timer); resolve(undefined); },
      err => { clearTimeout(timer); reject(err); },
    );
  });

  const w1Entry = {
    worker: {
      worker_id: "w1", alias: "codex-fast", harness_id: "codex",
      workspace_root: "F:/Asterhand", access_mode: "read_only",
      model: "gpt-6.3-astra", reasoning_effort: "xhigh", service_tier: "fast", state: "running",
    },
    summary: {turn_count: 1, turns_seconds: 5, wall_seconds: 5, attention_count: 0},
    latest: {turn_id: "w1-t1", turn_seq: 1, state: "running", service_tier: "standard", elapsed_seconds: 5, prompt_preview: "review"},
  };
  const w2Entry = {
    worker: {
      worker_id: "w2", alias: "codex-plain", harness_id: "codex",
      workspace_root: "F:/Asterhand", access_mode: "read_only",
      model: "gpt-6.3-astra", state: "idle",
    },
    summary: {turn_count: 1, turns_seconds: 2, wall_seconds: 2, attention_count: 0},
    latest: {turn_id: "w2-t1", turn_seq: 1, state: "completed", elapsed_seconds: 2, prompt_preview: "plain"},
  };

  const panel = mountDesktopPanel({
    doc: /** @type {any} */ (doc),
    win: /** @type {any} */ ({
      navigator: {language: "en-US"},
      performance: {now: () => 0},
      requestAnimationFrame: () => 1,
      cancelAnimationFrame() {},
      matchMedia: () => ({matches: false}),
      addEventListener() {},
      removeEventListener() {},
      setTimeout,
      clearTimeout,
    }),
    dom: desktopPanelElements(/** @type {any} */ (doc)),
    createTransport: ({onContext}) => ({
      async connect() { onContext({locale: "en-US"}); },
      dispose() {},
      async read(args) {
        if (args.action === "workers") {
          return {host: {id: "antigravity", name: "Antigravity", review_available: false}, workers: [w1Entry, w2Entry]};
        }
        if (args.action === "turns") {
          return {turns: [args.worker_id === "w1" ? w1Entry.latest : w2Entry.latest], has_more: false};
        }
        if (args.action === "detail") {
          if (args.turn_id === "w1-t1") {
            markW1DetailRequested();
            return detailPromise;
          }
          return {turn: {turn_id: "w2-t1", worker_id: "w2", harness_id: "codex", state: "completed", elapsed_seconds: 2}, activity: {commentaries: []}};
        }
        if (args.action === "logs") return {entries: [], earlier_before_seq: 0, has_more: false};
        if (args.action === "result") {
          if (args.turn_id === "w1-t1" && args.part === "answer") markW1ResultRead();
          if (args.turn_id === "w2-t1" && args.part === "answer") markW2ResultRead();
          return {text: "done", complete: true};
        }
        return {};
      },
      async write() { return {}; },
      async review() { return {status: "pending"}; },
    }),
  });

  try {
    await awaitSignal(w1DetailRequested, "w1 detail request");
    const modelEl = /** @type {any} */ (doc.getElementById("model"));
    const stateEl = /** @type {any} */ (doc.getElementById("state"));
    const elapsedEl = /** @type {any} */ (doc.getElementById("elapsed"));
    const faultEl = /** @type {any} */ (doc.getElementById("fault"));

    // While detail is still in flight, header must reflect latest turn override ("standard"), not worker default ("fast").
    assert.equal(modelEl.textContent, "gpt-6.3-astra · xhigh · standard");
    assert.equal(faultEl.hidden, true);

    // Degraded detail omits service_tier but updates state/elapsed; verify detail actually applied without errors.
    resolveDetail({
      turn: {turn_id: "w1-t1", worker_id: "w1", harness_id: "codex", state: "completed", elapsed_seconds: 12},
      activity: {commentaries: []},
    });
    await awaitSignal(w1ResultRead, "w1 answer result after degraded detail");
    await Promise.resolve();
    assert.equal(faultEl.hidden, true);
    assert.equal(stateEl.textContent, "Completed");
    assert.equal(elapsedEl.textContent, "12s");
    assert.equal(modelEl.textContent, "gpt-6.3-astra · xhigh · standard");

    // Switching to w2 (no tier) must clear previous tier immediately.
    const select = /** @type {any} */ (doc.getElementById("workers"));
    select.value = "w2";
    select.onchange();
    await awaitSignal(w2ResultRead, "w2 answer result after worker switch");
    assert.equal(faultEl.hidden, true);
    assert.equal(modelEl.textContent, "gpt-6.3-astra");
  } finally {
    panel.close();
    globalThis.document = prevDoc;
  }
});
