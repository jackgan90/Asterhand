import test from "node:test";
import assert from "node:assert/strict";
import {setLocale} from "../web/sharedweb/i18n.mjs";
import {createPanelTurn} from "../web/panel/desktop-panel-turn.mjs";
import {desktopPanelElements, mountDesktopPanel} from "../web/panel/desktop-panel-app.mjs";

function createFakeDOM() {
  const matchesSimple = (el, token) => {
    if (!token) return false;
    if (token.startsWith(".")) return el.classList.contains(token.slice(1));
    return el.tagName === token.toUpperCase();
  };
  const matchesSelector = (el, selector) => {
    const parts = selector.trim().split(/\s+/);
    if (!matchesSimple(el, parts[parts.length - 1])) return false;
    let cur = el.parentNode;
    for (let i = parts.length - 2; i >= 0; i--) {
      while (cur && !matchesSimple(cur, parts[i])) cur = cur.parentNode;
      if (!cur) return false;
      cur = cur.parentNode;
    }
    return true;
  };
  const makeNode = (tag = "div", id = "") => {
    const attrs = new Map(), listeners = new Map(), classes = new Set();
    return {
      id, tagName: tag.toUpperCase(), open: false, hidden: false, disabled: false, readOnly: false,
      checked: false, value: "", title: "", nodeType: tag === "#TEXT" ? 3 : 1, data: "",
      get length() { return this.data.length; },
      appendData(value) { this.data += value; },
      get textContent() { return this.nodeType === 3 ? this.data : this.childNodes.map(n => n.textContent).join(""); },
      set textContent(value) {
        if (this.nodeType === 3) this.data = String(value);
        else this.replaceChildren(...(value ? [makeText(value)] : []));
      },
      dataset: {}, parentNode: null, childNodes: [],
      get children() { return this.childNodes.filter(n => n.nodeType === 1); },
      get lastChild() { return this.childNodes.at(-1); },
      options: [], scrollTop: 0, scrollLeft: 0, scrollHeight: 0, clientHeight: 100,
      style: {
        _props: new Map(), colorScheme: "",
        setProperty(k, v) { this._props.set(k, v); },
        removeProperty(k) { this._props.delete(k); },
      },
      get className() { return [...classes].join(" "); },
      set className(v) { classes.clear(); for (const c of String(v || "").split(/\s+/).filter(Boolean)) classes.add(c); },
      classList: {add(...names) { for (const n of names) classes.add(n); }, contains(name) { return classes.has(name); }},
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
          if (n.tagName === "#FRAGMENT") { out.push(...n.childNodes.splice(0)); for (const c of out) c.parentNode = null; }
          else out.push(n);
        }
        return out;
      },
      append(...nodes) {
        for (const child of this._expand(nodes)) {
          if (typeof child === "string") { this.append(makeText(child)); continue; }
          this._detach(child); child.parentNode = this; this.childNodes.push(child);
          if (this.tagName === "SELECT" && child.tagName === "OPTION") this.options.push(child);
        }
      },
      prepend(...nodes) {
        const list = this._expand(nodes);
        for (let i = list.length - 1; i >= 0; i--) {
          const child = list[i];
          if (typeof child === "string" || child.tagName === "#TEXT") continue;
          this._detach(child); child.parentNode = this; this.childNodes.unshift(child);
        }
      },
      replaceChildren(...nodes) {
        for (const c of this.childNodes) c.parentNode = null;
        this.childNodes = []; this.options = []; this.append(...nodes);
      },
      replaceWith(next) {
        if (!this.parentNode) return;
        const p = this.parentNode, idx = p.childNodes.indexOf(this);
        p._detach(next); next.parentNode = p;
        if (idx >= 0) p.childNodes.splice(idx, 1, next);
        this.parentNode = null;
      },
      remove() { this.parentNode?._detach(this); },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) ?? null; },
      toggleAttribute(k, force) { if (force) attrs.set(k, ""); else attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
      blur() {},
      querySelectorAll(selector) {
        const found = [];
        const walk = cur => { for (const ch of cur.children || []) { if (matchesSelector(ch, selector)) found.push(ch); walk(ch); } };
        walk(this);
        return found;
      },
    };
  };
  const makeText = text => Object.assign(makeNode("#TEXT"), {data: String(text)});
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
    title: "", hidden: false, activeElement: null,
    documentElement: makeNode("html", "html"), body: makeNode("body", "body"),
    getElementById: id => byId.get(id), createElement: tag => makeNode(tag),
    createDocumentFragment: () => makeNode("#FRAGMENT"), createTextNode: makeText,
    querySelectorAll: () => [], addEventListener() {}, removeEventListener() {},
  };
  return {doc, byId};
}

function withFakeDOM(t) {
  const prevDoc = globalThis.document;
  const {doc} = createFakeDOM();
  globalThis.document = /** @type {any} */ (doc);
  t.after(() => { globalThis.document = prevDoc; });
  setLocale("en-US");
  return doc;
}

function makeTurnHooks(read, overrides = {}) {
  return {
    win: {performance: {now: () => 0}, matchMedia: () => ({matches: true})},
    scrolling: {nearEnd: () => true, jump() {}},
    disposed: () => false,
    copyOptions: {},
    supportsIncrementalPreview: () => true,
    harnessID: () => "codex",
    onDetail() {},
    error(err) { throw err; },
    read,
    ...overrides,
  };
}

function createGate() {
  /** @type {() => void} */
  let resolve;
  const promise = new Promise(r => { resolve = r; });
  return {promise, resolve: () => resolve()};
}

function makeSliceServer(fullText, {chunkBytes = 32768, seg = 1, previewID = "seg-1", truncated = false} = {}) {
  const buf = Buffer.from(fullText, "utf8");
  return function serve(args) {
    if (args.preview_mode === "skip") {
      return {preview: "", preview_id: "", preview_truncated: false, preview_revision: 0, commentaries: []};
    }
    const legacy = !args.preview_mode;
    let start = 0, delta = false;
    if (!legacy && args.preview_cursor) {
      const [s, o] = String(args.preview_cursor).split(":");
      if (Number(s) === seg) { start = Number(o); delta = true; }
    }
    let end = Math.min(buf.length, start + chunkBytes);
    while (end > start && end < buf.length && (buf[end] & 0xc0) === 0x80) end--;
    const chunk = buf.subarray(start, end).toString("utf8");
    const hasMore = end < buf.length;
    if (legacy) {
      return {preview: chunk, preview_id: previewID, preview_truncated: truncated || hasMore, preview_revision: 1, commentaries: []};
    }
    return {
      preview: chunk, preview_id: previewID, preview_delta: delta, preview_cursor: `${seg}:${end}`,
      preview_has_more: hasMore, preview_truncated: truncated && !hasMore, preview_revision: 1, commentaries: [],
    };
  };
}

test("80 KiB catches up in one batch and idle poll keeps buffer without truncation", async t => {
  withFakeDOM(t);
  const unit = "中文流式增量预览验证行 `internal/workers/service_panel_activity.go`\n";
  const body80k = unit.repeat(Math.ceil(81920 / Buffer.byteLength(unit)));
  const serve80k = makeSliceServer(body80k, {chunkBytes: 32768});
  const detailCalls = [];
  const turn = createPanelTurn({turn_id: "t-80k", turn_seq: 1, state: "running", prompt_preview: "audit"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      detailCalls.push(args);
      return {turn: {turn_id: "t-80k", worker_id: "w1", harness_id: "codex", state: "running"}, activity: serve80k(args), interactions: []};
    }
    if (args.action === "logs") return {entries: [], has_more: false};
    return {text: "audit", complete: true};
  }));
  turn.root.open = true;
  await turn.refresh(true);

  assert.equal(detailCalls.length, 3);
  assert.equal(detailCalls[0].preview_mode, "incremental");
  assert.equal("preview_cursor" in detailCalls[0], false);
  assert.equal(turn.root.querySelectorAll(".live-body")[0].textContent, body80k);
  assert.equal(turn.root.querySelectorAll(".live small")[1].hidden, true);
  await turn.refresh(true);
  assert.equal(detailCalls.length, 4);
  assert.equal(turn.root.querySelectorAll(".live-body")[0].textContent, body80k);
  assert.equal(turn.streaming, false);
});

test("512 KiB drains in two batches with plain-text reuse and 2 MiB cap shows truncated only at end", async t => {
  withFakeDOM(t);
  const body512k = "A".repeat(512 * 1024);
  const serve512k = makeSliceServer(body512k, {chunkBytes: 32768, seg: 2, previewID: "seg-512k"});
  const calls512 = [];
  const turn512 = createPanelTurn({turn_id: "t-512k", turn_seq: 2, state: "running", prompt_preview: "big"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      calls512.push(args);
      return {turn: {turn_id: "t-512k", worker_id: "w1", harness_id: "codex", state: "running"}, activity: serve512k(args), interactions: []};
    }
    if (args.action === "logs") return {entries: [], has_more: false};
    return {text: "big", complete: true};
  }));
  turn512.root.open = true;
  await turn512.refresh(true);
  assert.equal(calls512.length, 9);
  assert.equal(turn512.streaming, true);
  const plainPreBefore = turn512.root.querySelectorAll(".live-body .md-plain-text")[0];
  assert.ok(plainPreBefore);
  await turn512.refresh(true);
  assert.equal(calls512.length, 16);
  assert.equal(turn512.root.querySelectorAll(".live-body")[0].textContent, body512k);
  assert.equal(turn512.root.querySelectorAll(".live-body .md-plain-text")[0], plainPreBefore);
  await turn512.refresh(true);
  assert.equal(turn512.streaming, false);

  // Full 2 MiB overflow: 64 chunks across 8 batches, Content truncated hidden until batch 8.
  const body2M = "B".repeat(2 * 1024 * 1024);
  const serve2M = makeSliceServer(body2M, {chunkBytes: 32768, seg: 3, previewID: "seg-2m", truncated: true});
  const turn2M = createPanelTurn({turn_id: "t-2m", turn_seq: 3, state: "running", prompt_preview: "cap"}, makeTurnHooks(async args => {
    if (args.action === "detail") return {turn: {turn_id: "t-2m", worker_id: "w1", harness_id: "codex", state: "running"}, activity: serve2M(args), interactions: []};
    if (args.action === "logs") return {entries: [], has_more: false};
    return {text: "cap", complete: true};
  }));
  turn2M.root.open = true;
  for (let batch = 1; batch <= 7; batch++) {
    await turn2M.refresh(true);
    assert.equal(turn2M.root.querySelectorAll(".live small")[1].hidden, true, `batch ${batch} must not show truncated early`);
    assert.equal(turn2M.streaming, true);
  }
  await turn2M.refresh(true);
  assert.equal(turn2M.root.querySelectorAll(".live-body")[0].textContent, body2M);
  assert.equal(turn2M.root.querySelectorAll(".live small")[1].hidden, false, "batch 8 end must show Content truncated");
});

test("catch-up stops on hide without extra log fetch, commits chunks on failure, and keeps fast poll during waiting_input", async t => {
  withFakeDOM(t);

  // 1. Commentary arrives then panel hides during catch-up -> stops catch-up AND skips hidden logs.load.
  let hideLogCalls = 0, hideDetailCalls = 0;
  /** @type {any} */
  let turnHide;
  turnHide = createPanelTurn({turn_id: "t-hide", turn_seq: 1, state: "running", prompt_preview: "p"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      hideDetailCalls++;
      if (hideDetailCalls === 1) {
        return {
          turn: {turn_id: "t-hide", worker_id: "w1", harness_id: "codex", state: "running"},
          activity: {preview: "AAA", preview_id: "m1", preview_delta: false, preview_cursor: "1:3", preview_has_more: true, commentaries: []},
          interactions: [],
        };
      }
      if (hideDetailCalls === 2) {
        return {
          turn: {turn_id: "t-hide", worker_id: "w1", harness_id: "codex", state: "running"},
          activity: {preview: "BBB", preview_id: "m1", preview_delta: true, preview_cursor: "1:6", preview_has_more: true, commentaries: [{seq: 1, item_id: "c0", text: "note"}]},
          interactions: [],
        };
      }
      turnHide.setVisible(false);
      return {
        turn: {turn_id: "t-hide", worker_id: "w1", harness_id: "codex", state: "running"},
        activity: {preview: "CCC", preview_id: "m1", preview_delta: true, preview_cursor: "1:9", preview_has_more: false, commentaries: []},
        interactions: [],
      };
    }
    if (args.action === "logs") { hideLogCalls++; return {entries: [], has_more: false}; }
    return {text: "p", complete: true};
  }));
  turnHide.root.open = true;
  await turnHide.refresh(true);
  assert.equal(hideDetailCalls, 3);
  assert.equal(hideLogCalls, 1, "must not issue extra logs.load after hiding during catch-up");
  assert.equal(turnHide.root.querySelectorAll(".live-body")[0].textContent, "AAABBB");

  // 2. Catch-up fails after chunk 1 -> renders chunk 1 immediately, keeps streaming=true, propagates error, next refresh resumes.
  let failStep = 0;
  const turnFail = createPanelTurn({turn_id: "t-fail", turn_seq: 2, state: "running", prompt_preview: "p"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      failStep++;
      if (failStep === 1) {
        return {
          turn: {turn_id: "t-fail", worker_id: "w1", harness_id: "codex", state: "running"},
          activity: {preview: "A", preview_id: "f1", preview_delta: false, preview_cursor: "1:1", preview_has_more: true, commentaries: []},
          interactions: [],
        };
      }
      if (failStep === 2) throw new Error("transient catch-up timeout");
      assert.equal(args.preview_cursor, "1:1");
      return {
        turn: {turn_id: "t-fail", worker_id: "w1", harness_id: "codex", state: "running"},
        activity: {preview: "B", preview_id: "f1", preview_delta: true, preview_cursor: "1:2", preview_has_more: false, commentaries: []},
        interactions: [],
      };
    }
    if (args.action === "logs") return {entries: [], has_more: false};
    return {text: "p", complete: true};
  }));
  turnFail.root.open = true;
  await assert.rejects(() => turnFail.refresh(true), /transient catch-up timeout/);
  assert.equal(turnFail.root.querySelectorAll(".live-body")[0].textContent, "A");
  assert.equal(turnFail.streaming, true);
  await turnFail.refresh(true);
  assert.equal(turnFail.root.querySelectorAll(".live-body")[0].textContent, "AB");
});

test("trailing logs failure after catch-up still renders new segment, and waiting_input keeps fast poll", async t => {
  withFakeDOM(t);

  // 1. Catch-up merges commentary + new segment, then trailing logs.load fails -> renders new segment before rethrowing.
  let logFailStep = 0, logFailCalls = 0;
  const turnLogFail = createPanelTurn({turn_id: "t-logfail", turn_seq: 3, state: "running", prompt_preview: "p"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      logFailStep++;
      if (logFailStep === 1) {
        return {
          turn: {turn_id: "t-logfail", worker_id: "w1", harness_id: "codex", state: "running"},
          activity: {preview: "A", preview_id: "s1", preview_delta: false, preview_cursor: "1:1", preview_has_more: true, commentaries: []},
          interactions: [],
        };
      }
      return {
        turn: {turn_id: "t-logfail", worker_id: "w1", harness_id: "codex", state: "running"},
        activity: {preview: "B", preview_id: "s2", preview_delta: false, preview_cursor: "2:1", preview_has_more: false, commentaries: [{seq: 1, item_id: "s1", text: "A"}]},
        interactions: [],
      };
    }
    if (args.action === "logs") {
      logFailCalls++;
      if (logFailCalls === 2) throw new Error("trailing logs fetch failed");
      return {entries: [], has_more: false};
    }
    return {text: "p", complete: true};
  }));
  turnLogFail.root.open = true;
  await assert.rejects(() => turnLogFail.refresh(true), /trailing logs fetch failed/);
  assert.equal(turnLogFail.root.querySelectorAll(".live-body")[0].textContent, "B");

  // 2. waiting_input with hasMore=true (including 0-byte chunk) keeps streaming=true without spinning catch-up.
  let waitCalls = 0;
  const turnWait = createPanelTurn({turn_id: "t-wait", turn_seq: 4, state: "waiting_input", prompt_preview: "p"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      waitCalls++;
      return {
        turn: {turn_id: "t-wait", worker_id: "w1", harness_id: "codex", state: "waiting_input"},
        activity: {preview: "", preview_id: "w1", preview_delta: false, preview_cursor: "1:0", preview_has_more: true, commentaries: []},
        interactions: [],
      };
    }
    if (args.action === "logs") return {entries: [], has_more: false};
    return {text: "p", complete: true};
  }));
  turnWait.root.open = true;
  await turnWait.refresh(true);
  assert.equal(waitCalls, 1);
  assert.equal(turnWait.streaming, true);
});

test("confirming old segment A as commentary preserves new anonymous empty-ID segment B and zero-byte cursor", async t => {
  withFakeDOM(t);

  // 1. Confirmed segment A followed in same poll by anonymous segment B ("", cursor 2:1) and zero-byte anonymous segment C ("", cursor 3:0, hasMore).
  let poll = 0;
  const seenCursors = [];
  const turnAnon = createPanelTurn({turn_id: "t-anon", turn_seq: 1, state: "running", prompt_preview: "p"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      poll++;
      seenCursors.push(args.preview_cursor || "");
      if (poll === 1) {
        return {
          turn: {turn_id: "t-anon", worker_id: "w1", harness_id: "codex", state: "running"},
          activity: {preview: "A", preview_id: "seg-A", preview_delta: false, preview_cursor: "1:1", preview_has_more: false, commentaries: []},
          interactions: [],
        };
      }
      if (poll === 2) {
        return {
          turn: {turn_id: "t-anon", worker_id: "w1", harness_id: "codex", state: "running"},
          activity: {preview: "B", preview_id: "", preview_delta: false, preview_cursor: "2:1", preview_has_more: false, commentaries: [{seq: 1, item_id: "seg-A", text: "A"}]},
          interactions: [],
        };
      }
      if (poll === 3) {
        return {
          turn: {turn_id: "t-anon", worker_id: "w1", harness_id: "codex", state: "running"},
          activity: {preview: "", preview_id: "", preview_delta: false, preview_cursor: "3:0", preview_has_more: true, commentaries: []},
          interactions: [],
        };
      }
      return {
        turn: {turn_id: "t-anon", worker_id: "w1", harness_id: "codex", state: "running"},
        activity: {preview: "C", preview_id: "", preview_delta: true, preview_cursor: "3:1", preview_has_more: false, commentaries: []},
        interactions: [],
      };
    }
    if (args.action === "logs") {
      return poll >= 2 ? {entries: [{seq: 1, kind: "commentary", item_id: "seg-A", summary: "A"}], has_more: false} : {entries: [], has_more: false};
    }
    return {text: "p", complete: true};
  }));
  turnAnon.root.open = true;
  await turnAnon.refresh(true);
  await turnAnon.refresh(true);
  assert.equal(turnAnon.root.querySelectorAll(".live-body")[0].textContent, "B", "anonymous segment B must not be wiped by confirmed segment A");
  await turnAnon.refresh(true);
  assert.equal(seenCursors[2], "2:1", "cursor 2:1 must be preserved after poll 2");
  assert.equal(turnAnon.streaming, true, "0-byte anonymous segment 3:0 must keep fast poll");
  await turnAnon.refresh(true);
  assert.equal(seenCursors[3], "3:0");
  assert.equal(turnAnon.root.querySelectorAll(".live-body")[0].textContent, "C");

  // 2. Catch-up switches to anonymous segment B while confirming previously rendered segment A + reloading logs.
  let cuStep = 0, cuLogs = 0;
  const turnCuAnon = createPanelTurn({turn_id: "t-cu-anon", turn_seq: 2, state: "running", prompt_preview: "p"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      cuStep++;
      if (cuStep === 1) {
        return {
          turn: {turn_id: "t-cu-anon", worker_id: "w1", harness_id: "codex", state: "running"},
          activity: {preview: "A0", preview_id: "seg-A", preview_delta: false, preview_cursor: "1:2", preview_has_more: false, commentaries: []},
          interactions: [],
        };
      }
      if (cuStep === 2) {
        return {
          turn: {turn_id: "t-cu-anon", worker_id: "w1", harness_id: "codex", state: "running"},
          activity: {preview: "A1", preview_id: "seg-A", preview_delta: true, preview_cursor: "1:4", preview_has_more: true, commentaries: []},
          interactions: [],
        };
      }
      return {
        turn: {turn_id: "t-cu-anon", worker_id: "w1", harness_id: "codex", state: "running"},
        activity: {preview: "B", preview_id: "", preview_delta: false, preview_cursor: "2:1", preview_has_more: false, commentaries: [{seq: 1, item_id: "seg-A", text: "A0A1"}]},
        interactions: [],
      };
    }
    if (args.action === "logs") {
      cuLogs++;
      return cuLogs < 3 ? {entries: [], has_more: false} : {entries: [{seq: 1, kind: "commentary", item_id: "seg-A", summary: "A0A1"}], has_more: false};
    }
    return {text: "p", complete: true};
  }));
  turnCuAnon.root.open = true;
  await turnCuAnon.refresh(true);
  await turnCuAnon.refresh(true);
  assert.equal(cuLogs, 3);
  assert.equal(turnCuAnon.root.querySelectorAll(".live-body")[0].textContent, "B");
});

test("catch-up commentary re-confirmation and mid-catch-up terminal finalization retire live preview", async t => {
  withFakeDOM(t);

  let step = 0, logCalls = 0;
  const turnComm = createPanelTurn({turn_id: "t-comm", turn_seq: 1, state: "running", prompt_preview: "p"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      step++;
      if (step === 1) {
        return {
          turn: {turn_id: "t-comm", worker_id: "w1", harness_id: "codex", state: "running"},
          activity: {preview: "part1", preview_id: "c1", preview_delta: false, preview_cursor: "1:5", preview_has_more: true, commentaries: []},
          interactions: [],
        };
      }
      return {
        turn: {turn_id: "t-comm", worker_id: "w1", harness_id: "codex", state: "running"},
        activity: {preview: "", preview_id: "c1", preview_delta: true, preview_cursor: "1:5", preview_has_more: false, commentaries: [{seq: 1, item_id: "c1", text: "part1 confirmed"}]},
        interactions: [],
      };
    }
    if (args.action === "logs") {
      logCalls++;
      return logCalls === 1 ? {entries: [], has_more: false} : {entries: [{seq: 1, kind: "commentary", item_id: "c1", summary: "part1 confirmed"}], has_more: false};
    }
    return {text: "p", complete: true};
  }));
  turnComm.root.open = true;
  await turnComm.refresh(true);
  assert.equal(logCalls, 2);
  assert.equal(turnComm.root.querySelectorAll(".live-body")[0].hidden, true);

  let termStep = 0, answerLoads = 0;
  const turnTerm = createPanelTurn({turn_id: "t-term", turn_seq: 2, state: "running", prompt_preview: "p"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      termStep++;
      if (termStep === 1) {
        return {
          turn: {turn_id: "t-term", worker_id: "w1", harness_id: "codex", state: "running"},
          activity: {preview: "draft1", preview_id: "m1", preview_delta: false, preview_cursor: "1:6", preview_has_more: true, commentaries: []},
          interactions: [],
        };
      }
      return {turn: {turn_id: "t-term", worker_id: "w1", harness_id: "codex", state: "completed"}, activity: {preview: "", preview_id: "", commentaries: []}, interactions: []};
    }
    if (args.action === "logs") return {entries: [], has_more: false};
    if (args.part === "answer") { answerLoads++; return {text: "draft1 final", complete: true}; }
    return {text: "p", complete: true};
  }));
  turnTerm.root.open = true;
  await turnTerm.refresh(true);
  assert.equal(answerLoads, 1);
  assert.equal(turnTerm.done, true);
  assert.equal(turnTerm.root.querySelectorAll(".live")[0].hidden, true);
  assert.match(turnTerm.root.querySelectorAll(".result")[0].textContent, /draft1 final/);
});

test("scroll handoff survives paginated tables, cross-page growing code block, running empty preview window, and diverged answers", async t => {
  withFakeDOM(t);

  // 1. Cross-page growing code block (42->0) + page-1 table (30->72) + page-2 table (88).
  const table1 = "| ColA | ColB |\n|---|---|\n| alpha | beta |\n\n";
  const codeHead = "```go\nconst line1 = \"very_long_code_line_on_page_1\"\n";
  const codeTail = "const line2 = \"continuation_on_page_2\"\n```\n\n";
  const table2 = "| ColC | ColD |\n|---|---|\n| gamma | delta |\n";
  const full = table1 + codeHead + codeTail + table2;
  const page1Text = table1 + codeHead;
  let state = "running";
  let page2Gate = createGate();
  const serve = makeSliceServer(full, {chunkBytes: 32768});
  const turn = createPanelTurn({turn_id: "t-scroll", turn_seq: 1, state: "running", prompt_preview: "p"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      return {
        turn: {turn_id: "t-scroll", worker_id: "w1", harness_id: "codex", state},
        activity: state === "running" ? serve(args) : {preview: "", preview_id: "", commentaries: []},
        interactions: [],
      };
    }
    if (args.action === "logs") return {entries: [], has_more: false};
    if (args.part === "prompt") return {text: "p", complete: true};
    if (!args.cursor) return {text: page1Text, complete: false, next_cursor: String(Buffer.byteLength(page1Text))};
    page2Gate.resolve();
    return {text: codeTail + table2, complete: true};
  }));
  turn.root.open = true;
  await turn.refresh(true);
  turn.root.querySelectorAll(".live-body .md-table-wrap")[0].scrollLeft = 30;
  turn.root.querySelectorAll(".live-body .md-code pre")[0].scrollLeft = 42;
  turn.root.querySelectorAll(".live-body .md-table-wrap")[1].scrollLeft = 88;

  state = "completed";
  await turn.refresh(true);
  const resultEl = turn.root.querySelectorAll(".result")[0];
  const p1Table = resultEl.querySelectorAll(".md-table-wrap")[0];
  const p1Code = resultEl.querySelectorAll(".md-code pre")[0];
  assert.equal(p1Table.scrollLeft, 30);
  assert.equal(p1Code.scrollLeft, 42, "partial cross-page code block inherits preview scrollLeft");

  // User adjusts page-1 table to 72 and scrolls cross-page code block back to 0 -> Load the rest preserves both + restores page-2 table 88.
  p1Table.scrollLeft = 72;
  p1Code.scrollLeft = 0;
  const loadMoreBtn = resultEl.children.find(c => c.tagName === "BUTTON");
  loadMoreBtn.onclick();
  await page2Gate.promise;
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(resultEl.querySelectorAll(".md-table-wrap")[0].scrollLeft, 72);
  assert.equal(resultEl.querySelectorAll(".md-code pre")[0].scrollLeft, 0);
  assert.equal(resultEl.querySelectorAll(".md-table-wrap")[1].scrollLeft, 88);
});

test("scroll handoff discards confirmed commentary segments, survives running empty preview, and ignores diverged answers", async t => {
  withFakeDOM(t);

  // 1. Preview -> commentary confirms and clears preview -> later final answer reusing same table does NOT inherit commentary scrollLeft.
  let commPhase = "preview";
  const tableOnly = "| A | B |\n|---|---|\n| wide-1 | wide-2 |\n";
  const turnCommConfirm = createPanelTurn({turn_id: "t-comm-scroll", turn_seq: 4, state: "running", prompt_preview: "p"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      if (commPhase === "preview") {
        return {
          turn: {turn_id: "t-comm-scroll", worker_id: "w1", harness_id: "codex", state: "running"},
          activity: {preview: tableOnly, preview_id: "c-seg", preview_delta: false, preview_cursor: `1:${Buffer.byteLength(tableOnly)}`, preview_has_more: false, commentaries: []},
          interactions: [],
        };
      }
      if (commPhase === "confirmed") {
        return {
          turn: {turn_id: "t-comm-scroll", worker_id: "w1", harness_id: "codex", state: "running"},
          activity: {preview: "", preview_id: "", commentaries: [{seq: 1, item_id: "c-seg", text: tableOnly}]},
          interactions: [],
        };
      }
      return {turn: {turn_id: "t-comm-scroll", worker_id: "w1", harness_id: "codex", state: "completed"}, activity: {preview: "", preview_id: "", commentaries: []}, interactions: []};
    }
    if (args.action === "logs") {
      return commPhase === "preview"
        ? {entries: [], has_more: false}
        : {entries: [{seq: 1, kind: "commentary", item_id: "c-seg", summary: tableOnly}], has_more: false};
    }
    if (args.part === "prompt") return {text: "p", complete: true};
    return {text: tableOnly, complete: true};
  }));
  turnCommConfirm.root.open = true;
  await turnCommConfirm.refresh(true);
  turnCommConfirm.root.querySelectorAll(".live-body .md-table-wrap")[0].scrollLeft = 42;
  commPhase = "confirmed";
  await turnCommConfirm.refresh(true);
  commPhase = "completed";
  await turnCommConfirm.refresh(true);
  assert.equal(turnCommConfirm.root.querySelectorAll(".result .md-table-wrap")[0].scrollLeft, 0, "commentary-confirmed segment must discard scroll handoff");

  // 3. Preview -> running empty preview (ACP final_answer before VCS snapshot) -> completed still transfers scrollLeft.
  let phase = "preview";
  const turnEmptyGap = createPanelTurn({turn_id: "t-gap", turn_seq: 2, state: "running", prompt_preview: "p"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      if (phase === "preview") {
        return {
          turn: {turn_id: "t-gap", worker_id: "w1", harness_id: "codex", state: "running"},
          activity: {preview: tableOnly, preview_id: "g1", preview_delta: false, preview_cursor: `1:${Buffer.byteLength(tableOnly)}`, preview_has_more: false, commentaries: []},
          interactions: [],
        };
      }
      if (phase === "empty_running") {
        return {turn: {turn_id: "t-gap", worker_id: "w1", harness_id: "codex", state: "running"}, activity: {preview: "", preview_id: "", commentaries: []}, interactions: []};
      }
      return {turn: {turn_id: "t-gap", worker_id: "w1", harness_id: "codex", state: "completed"}, activity: {preview: "", preview_id: "", commentaries: []}, interactions: []};
    }
    if (args.action === "logs") return {entries: [], has_more: false};
    if (args.part === "prompt") return {text: "p", complete: true};
    return {text: tableOnly, complete: true};
  }));
  turnEmptyGap.root.open = true;
  await turnEmptyGap.refresh(true);
  turnEmptyGap.root.querySelectorAll(".live-body .md-table-wrap")[0].scrollLeft = 42;
  phase = "empty_running";
  await turnEmptyGap.refresh(true);
  assert.equal(turnEmptyGap.root.querySelectorAll(".live-body")[0].hidden, true, "empty preview still clears immediately");
  phase = "completed";
  await turnEmptyGap.refresh(true);
  assert.equal(turnEmptyGap.root.querySelectorAll(".result .md-table-wrap")[0].scrollLeft, 42, "pending handoff survives empty running poll");

  // 3. Diverged final answer discards preview scroll handoff.
  let divState = "running";
  const divTurn = createPanelTurn({turn_id: "t-div", turn_seq: 3, state: "running", prompt_preview: "p"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      return {
        turn: {turn_id: "t-div", worker_id: "w1", harness_id: "codex", state: divState},
        activity: divState === "running"
          ? {preview: tableOnly, preview_id: "d1", preview_delta: false, preview_cursor: `1:${Buffer.byteLength(tableOnly)}`, preview_has_more: false, commentaries: []}
          : {preview: "", preview_id: "", commentaries: []},
        interactions: [],
      };
    }
    if (args.action === "logs") return {entries: [], has_more: false};
    if (args.part === "prompt") return {text: "p", complete: true};
    return {text: "Rewritten answer\n\n" + tableOnly, complete: true};
  }));
  divTurn.root.open = true;
  await divTurn.refresh(true);
  divTurn.root.querySelectorAll(".live-body .md-table-wrap")[0].scrollLeft = 55;
  divState = "completed";
  await divTurn.refresh(true);
  assert.equal(divTurn.root.querySelectorAll(".result .md-table-wrap")[0].scrollLeft, 0);
});

test("scroll handoff preserves candidate answer across trimmed whitespace and discards later multi-block segments", async t => {
  withFakeDOM(t);
  const tableOnly = "| ColA | ColB |\n| --- | --- |\n| val1 | val2 |\n";

  // 1. Candidate final text with trailing newline in preview -> commentary poll -> Go strings.TrimSpace final answer.
  let candPhase = "preview";
  const turnCandAnswer = createPanelTurn({turn_id: "t-cand-ans", turn_seq: 5, state: "running", prompt_preview: "p"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      if (candPhase === "preview") {
        return {
          turn: {turn_id: "t-cand-ans", worker_id: "w1", harness_id: "claude-code", state: "running"},
          activity: {preview: tableOnly, preview_id: "msg_1:text:0", preview_delta: false, preview_cursor: `1:${Buffer.byteLength(tableOnly)}`, preview_has_more: false, commentaries: []},
          interactions: [],
        };
      }
      if (candPhase === "confirmed") {
        return {
          turn: {turn_id: "t-cand-ans", worker_id: "w1", harness_id: "claude-code", state: "running"},
          activity: {preview: "", preview_id: "", commentaries: [{seq: 1, item_id: "msg_1:text:0", text: tableOnly.trim()}]},
          interactions: [],
        };
      }
      return {
        turn: {turn_id: "t-cand-ans", worker_id: "w1", harness_id: "claude-code", state: "completed", answer_item_ids: ["msg_1:text:0"]},
        activity: {preview: "", preview_id: "", commentaries: []},
        interactions: [],
      };
    }
    if (args.action === "logs") {
      return candPhase === "preview"
        ? {entries: [], has_more: false}
        : {entries: [{seq: 1, kind: "commentary", item_id: "msg_1:text:0", summary: tableOnly.trim()}], has_more: false};
    }
    if (args.part === "prompt") return {text: "p", complete: true};
    return {text: tableOnly.trim(), complete: true};
  }));
  turnCandAnswer.root.open = true;
  await turnCandAnswer.refresh(true);
  turnCandAnswer.root.querySelectorAll(".live-body .md-table-wrap")[0].scrollLeft = 48;
  candPhase = "confirmed";
  await turnCandAnswer.refresh(true);
  candPhase = "completed";
  await turnCandAnswer.refresh(true);
  assert.equal(turnCandAnswer.root.querySelectorAll(".result .md-table-wrap")[0].scrollLeft, 48, "candidate answer with trailing newline must preserve scroll handoff against trimmed final answer");

  // 2. Multi-block joined final answer: later block (index > 0) sharing identical/same-prefix table with block 0
  //    must discard handoff so scrollLeft never bleeds onto block 0's table.
  let multiPhase = "preview";
  const turnMultiBlock = createPanelTurn({turn_id: "t-multi-ans", turn_seq: 6, state: "running", prompt_preview: "p"}, makeTurnHooks(async args => {
    if (args.action === "detail") {
      if (multiPhase === "preview") {
        return {
          turn: {turn_id: "t-multi-ans", worker_id: "w1", harness_id: "claude-code", state: "running"},
          activity: {preview: tableOnly, preview_id: "msg_2:text:1", preview_delta: false, preview_cursor: `2:${Buffer.byteLength(tableOnly)}`, preview_has_more: false, commentaries: [{seq: 1, item_id: "msg_2:text:0", text: tableOnly.trim()}]},
          interactions: [],
        };
      }
      if (multiPhase === "confirmed") {
        return {
          turn: {turn_id: "t-multi-ans", worker_id: "w1", harness_id: "claude-code", state: "running"},
          activity: {preview: "", preview_id: "", commentaries: [{seq: 2, item_id: "msg_2:text:1", text: tableOnly.trim()}]},
          interactions: [],
        };
      }
      return {
        turn: {turn_id: "t-multi-ans", worker_id: "w1", harness_id: "claude-code", state: "completed", answer_item_ids: ["msg_2:text:0", "msg_2:text:1"]},
        activity: {preview: "", preview_id: "", commentaries: []},
        interactions: [],
      };
    }
    if (args.action === "logs") {
      return multiPhase === "preview"
        ? {entries: [{seq: 1, kind: "commentary", item_id: "msg_2:text:0", summary: tableOnly.trim()}], has_more: false}
        : {entries: [{seq: 1, kind: "commentary", item_id: "msg_2:text:0", summary: tableOnly.trim()}, {seq: 2, kind: "commentary", item_id: "msg_2:text:1", summary: tableOnly.trim()}], has_more: false};
    }
    if (args.part === "prompt") return {text: "p", complete: true};
    return {text: tableOnly.trim() + "\n\n" + tableOnly.trim(), complete: true};
  }));
  turnMultiBlock.root.open = true;
  await turnMultiBlock.refresh(true);
  turnMultiBlock.root.querySelectorAll(".live-body .md-table-wrap")[0].scrollLeft = 64;
  multiPhase = "confirmed";
  await turnMultiBlock.refresh(true);
  multiPhase = "completed";
  await turnMultiBlock.refresh(true);
  const multiTables = turnMultiBlock.root.querySelectorAll(".result .md-table-wrap");
  assert.equal(multiTables.length, 2);
  assert.equal(multiTables[0].scrollLeft, 0, "later multi-block preview must not bleed scroll onto block 0");
  assert.equal(multiTables[1].scrollLeft, 0);
});

test("mountDesktopPanel negotiates 3-party preview_incremental, skips preview when collapsed, and degrades cleanly on old MCP", async t => {
  const winStub = {navigator: {language: "en-US"}, addEventListener() {}, removeEventListener() {}, performance: {now: () => 0}, matchMedia: () => ({matches: true})};

  // Scenario A: New Page + Old MCP + New Node -> omits new fields, shows Content truncated, 0 catch-up.
  {
    const doc = withFakeDOM(t);
    const detailReqs = [];
    const firstDone = createGate();
    const serve = makeSliceServer("Z".repeat(40 * 1024), {chunkBytes: 32768});
    const panel = mountDesktopPanel({
      dom: desktopPanelElements(/** @type {any} */ (doc)),
      doc: /** @type {any} */ (doc),
      win: /** @type {any} */ (winStub),
      createTransport: ({onContext}) => ({
        async connect() { onContext({locale: "en-US"}); },
        dispose() {},
        async read(args) {
          if (args.action === "workers") {
            return {
              preview_incremental: true,
              host: {id: "antigravity", name: "Antigravity", review_available: false},
              workers: [{worker: {worker_id: "w1", workspace_root: "F:/Asterhand", harness_id: "codex", access_mode: "read_only", state: "running"}, latest: {turn_id: "t1", state: "running"}}],
              next_cursor: "",
            };
          }
          if (args.action === "turns") return {turns: [{turn_id: "t1", turn_seq: 1, state: "running", prompt_preview: "p"}], has_more: false};
          if (args.action === "detail") {
            detailReqs.push(args);
            return {turn: {turn_id: "t1", worker_id: "w1", harness_id: "codex", state: "running"}, activity: serve(args), interactions: []};
          }
          if (args.action === "logs") return {entries: [], has_more: false};
          if (args.action === "result") { firstDone.resolve(); return {text: "p", complete: true}; }
          return {};
        },
        async write() { return {}; },
        async review() { return {status: "pending"}; },
      }),
    });
    t.after(() => panel.close());
    await firstDone.promise;
    // Wait until the initial refresh settles before inspecting DOM and request count.
    await new Promise(r => setImmediate(r));
    assert.equal(detailReqs.length, 1, "old MCP must not trigger incremental catch-up");
    assert.equal("preview_mode" in detailReqs[0], false);
    assert.equal("preview_cursor" in detailReqs[0], false);
    assert.equal(doc.getElementById("turns").querySelectorAll(".live small")[1].hidden, false);
    panel.close();
  }

  // Scenario B: All New + Collapsed latest turn sends preview_mode="skip", re-expanding resumes cleanly.
  {
    const doc = withFakeDOM(t);
    const detailReqs = [];
    const mounted = createGate();
    const serve = makeSliceServer("Hello incremental", {chunkBytes: 32768});
    const panel = mountDesktopPanel({
      dom: desktopPanelElements(/** @type {any} */ (doc)),
      doc: /** @type {any} */ (doc),
      win: /** @type {any} */ (winStub),
      createTransport: ({onContext}) => ({
        async connect() { onContext({locale: "en-US"}); },
        dispose() {},
        async read(args) {
          if (args.action === "workers") {
            return {
              preview_incremental: true,
              host: {id: "antigravity", name: "Antigravity", review_available: false, preview_incremental: true},
              workers: [{worker: {worker_id: "w1", workspace_root: "F:/Asterhand", harness_id: "codex", access_mode: "read_only", state: "running"}, latest: {turn_id: "t1", state: "running"}}],
              next_cursor: "",
            };
          }
          if (args.action === "turns") return {turns: [{turn_id: "t1", turn_seq: 1, state: "running", prompt_preview: "p"}], has_more: false};
          if (args.action === "detail") {
            detailReqs.push(args);
            return {turn: {turn_id: "t1", worker_id: "w1", harness_id: "codex", state: "running"}, activity: serve(args), interactions: []};
          }
          if (args.action === "logs") return {entries: [], has_more: false};
          if (args.action === "result") { mounted.resolve(); return {text: "p", complete: true}; }
          return {};
        },
        async write() { return {}; },
        async review() { return {status: "pending"}; },
      }),
    });
    t.after(() => panel.close());
    await mounted.promise;
    await new Promise(r => setImmediate(r));
    assert.equal(detailReqs[0].preview_mode, "incremental");
    const turnDetails = doc.getElementById("turns").children[0];
    turnDetails.open = false;
    await panel.refresh();
    assert.equal(detailReqs.at(-1).preview_mode, "skip");
    assert.equal("preview_cursor" in detailReqs.at(-1), false);
    turnDetails.open = true;
    await panel.refresh();
    assert.equal(detailReqs.at(-1).preview_mode, "incremental");
    assert.equal(detailReqs.at(-1).preview_cursor, "1:17");
    panel.close();
  }
});
