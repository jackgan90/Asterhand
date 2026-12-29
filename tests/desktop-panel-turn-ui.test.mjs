import test from "node:test";
import assert from "node:assert/strict";
import {setLocale} from "../web/i18n.mjs";
import {createPanelTurn} from "../web/desktop-panel-turn.mjs";
import {desktopPanelElements, mountDesktopPanel} from "../web/desktop-panel-app.mjs";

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
      textContent: "",
      dataset: {},
      parentNode: null,
      children: [],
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
        const idx = child.parentNode.children.indexOf(child);
        if (idx >= 0) child.parentNode.children.splice(idx, 1);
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
            out.push(...n.children.splice(0));
            for (const c of out) c.parentNode = null;
          } else {
            out.push(n);
          }
        }
        return out;
      },
      append(...nodes) {
        for (const child of this._expand(nodes)) {
          if (typeof child === "string") { this.textContent += child; continue; }
          if (child.tagName === "#TEXT") { this.textContent += child.textContent; continue; }
          this._detach(child);
          child.parentNode = this;
          this.children.push(child);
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
          this.children.unshift(child);
        }
      },
      replaceChildren(...nodes) {
        for (const c of this.children) c.parentNode = null;
        this.children = [];
        this.options = [];
        this.append(...nodes);
      },
      replaceWith(next) {
        if (!this.parentNode) return;
        const p = this.parentNode;
        const idx = p.children.indexOf(this);
        p._detach(next);
        next.parentNode = p;
        if (idx >= 0) p.children.splice(idx, 1, next);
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
    createTextNode: text => ({tagName: "#TEXT", textContent: String(text)}),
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

    // 1. Logs container has inline commentary + single collapsed tool-group (3 entries).
    const eventsArea = turn.root.querySelectorAll(".events")[0];
    const groups = eventsArea.querySelectorAll(".tool-group");
    assert.equal(groups.length, 1);
    assert.equal(groups[0].open, false, "tool group must default to collapsed");
    assert.equal(groups[0].querySelectorAll(".tool-group-label")[0].textContent, "工具调用 · 3 条");
    assert.equal(groups[0].querySelectorAll(".event").length, 3);

    // 2. Working indicator renders persistent 3-dot element without ellipsis in text.
    const liveDots = turn.root.querySelectorAll(".live-dots")[0];
    const liveHead = turn.root.querySelectorAll(".live-head")[0];
    assert.equal(liveDots.children.length, 3);
    assert.equal(liveDots.getAttribute("aria-hidden"), "true");
    assert.equal(liveHead.children[0].textContent, "Codex 正在处理");

    // Expand tool group, append another running tool, and change turn.progress ->
    // open state and .live-dots DOM identity must both survive.
    groups[0].open = true;
    logEntries = [
      ...logEntries,
      {seq: 7, item_id: "cmd2", kind: "command", summary: "go vet ./...", tool_status: "running"},
    ];
    turnProgress = "running cmd 2";
    await turn.refresh();
    assert.equal(groups[0].open, true, "incremental poll must keep user-expanded tool group open");
    assert.equal(groups[0].querySelectorAll(".tool-group-label")[0].textContent, "工具调用 · 4 条 · 运行中");
    assert.equal(groups[0].dataset.tone, "running");
    assert.equal(turn.root.querySelectorAll(".live-dots")[0], liveDots, ".live-dots DOM node must stay persistent");

    // Locale switch re-translates both tool-group summary and working label in place while keeping open state.
    setLocale("en-US");
    turn.relocalize();
    assert.equal(groups[0].open, true);
    assert.equal(groups[0].querySelectorAll(".tool-group-label")[0].textContent, "Tool calls · 4 · Running");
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
    // Pruning c2 merges group(cmd1..cmd2) + group(cmd3), AND terminal clears orphaned running status on cmd2.
    const afterMerge = eventsArea.querySelectorAll(".tool-group");
    assert.equal(afterMerge.length, 2);
    assert.equal(afterMerge[1].open, true);
    assert.equal(afterMerge[1].dataset.tone, undefined);
    assert.equal(afterMerge[1].querySelectorAll(".tool-group-label")[0].textContent, "Tool calls · 5");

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
