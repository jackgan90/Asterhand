import {node} from "./ui.mjs";
import {t} from "./i18n.mjs";
import {renderWorkerMarkdownBlock} from "./workers-markdown.mjs";
import {formatDuration, formatTurnTime, stateTone, turnStateLabel} from "./workers-timeline-format.mjs";
import {buildTurnLogs, isPinnedToBottom, syncLogsInPlace} from "./workers-turn-logs.mjs";

function renderVCSSnapshot(turn) {
  const snap = turn.after_vcs || turn.baseline_vcs;
  if (!snap) return null;
  const box = node("section", null, "worker-vcs-box");
  box.append(node("h4", t("web.workers.vcs_heading")));
  if (snap.vcs === "none") {
    box.append(node("p", t("web.workers.vcs_none"), "worker-meta-line"));
    return box;
  }
  const baseDirty = Boolean(turn.baseline_vcs?.dirty_baseline);
  const meta = [
    snap.branch || "",
    snap.head_commit || "",
    t(baseDirty ? "web.workers.vcs_dirty_baseline" : "web.workers.vcs_clean_baseline"),
  ].filter(Boolean).join(" · ");
  box.append(
    node("p", meta, "worker-meta-line"),
    node("p", t("web.workers.vcs_counts", {
      staged: String(snap.staged_count || 0),
      unstaged: String(snap.unstaged_count || 0),
      untracked: String(snap.untracked_count || 0),
    }), "worker-meta-line"),
  );
  if (Array.isArray(snap.changed_files) && snap.changed_files.length) {
    box.append(node("div", snap.changed_files.join("\n"), "worker-code-block"));
  }
  if (snap.external_changes_possible) {
    box.append(node("small", t("web.workers.vcs_external_note"), "harness-note"));
  }
  return box;
}

function rowContent(item, open, now) {
  const nowMs = now();
  const seq = node("span", item.turn_seq ? `#${item.turn_seq}` : "#", "worker-turn-seq");
  if (item.turn_seq_derived) seq.title = t("web.workers.turn_seq_derived");
  const st = node("span", null, "worker-turn-state");
  const tone = stateTone(item.state);
  if (tone) st.dataset.tone = tone;
  st.append(node("span", null, "worker-turn-dot"));
  if (item.state !== "completed") st.append(node("span", turnStateLabel(item.state), "worker-turn-state-text"));
  else st.title = turnStateLabel(item.state);
  const preview = item.prompt_preview || "";
  const summary = node("span", preview || t("web.workers.turn_no_prompt_preview"), "worker-turn-summary");
  if (!preview) summary.dataset.empty = "true";
  else summary.title = preview;
  return [
    node("span", open ? "▾" : "▸", "worker-turn-caret"),
    seq,
    st,
    summary,
    node("span", formatDuration(item.elapsed_seconds), "worker-turn-num"),
    node("span", formatTurnTime(item.started_at, nowMs), "worker-turn-num worker-turn-time"),
  ];
}

function renderTextBlock(text, blockClass, {copy, isDisposed, onCopyError, notice}) {
  return renderWorkerMarkdownBlock(text, blockClass, {
    copy,
    isDisposed,
    onError: key => {
      if (isDisposed()) return;
      if (onCopyError) onCopyError(key);
      else notice?.(t(key));
    },
  });
}

function textSection(heading, page, id, part, actions) {
  /** @type {HTMLElement[]} */
  const frag = [node("h4", heading)];
  if (!page) return frag;
  if (page.expired) {
    const missingRest = Boolean(page.text) && !page.isFallbackPreview && !page.reachedEnd;
    const expKey = missingRest
      ? "web.workers.continuation_expired"
      : ((page.isFallbackPreview || !page.text) && part === "prompt"
        ? "web.workers.prompt_expired"
        : ((page.isFallbackPreview || !page.text) && page.partial ? "web.workers.partial_expired" : "web.workers.result_expired"));
    frag.push(node("p", t(expKey), "harness-note"));
  }
  if (page.text) frag.push(renderTextBlock(page.text, part === "prompt" ? "worker-prompt-block" : "worker-answer-block", actions));
  if (!page.complete && page.nextCursor) {
    const more = node("button", t("web.workers.load_rest"), "secondary worker-load-rest");
    more.type = "button";
    more.disabled = Boolean(page.loading);
    more.addEventListener("click", () => actions.loadRest(id, part));
    frag.push(more);
  }
  return frag;
}

function bodyContent(item, id, d, actions) {
  const {isBusy, onAction, loadMoreLogs} = actions;
  const trn = d.turn || item;
  const busy = isBusy();
  const head = node("div", null, "worker-turn-head");
  const meta = node("div", null, "worker-turn-meta");
  const badge = node("span", turnStateLabel(trn.state), "badge");
  const tone = stateTone(trn.state);
  if (tone) badge.dataset.tone = tone;
  meta.append(badge, node("small", trn.turn_id, "worker-meta-line worker-turn-id"));
  const btns = node("div", null, "actions");
  const action = (key, cls, payload) => {
    const b = node("button", t(key), cls);
    b.type = "button";
    b.disabled = busy;
    b.addEventListener("click", () => onAction?.(payload));
    btns.append(b);
  };
  if (trn.state === "running" || trn.state === "prepared") action("web.harnesses.turn_stop", "danger", {action: "cancel", turn_id: trn.turn_id});
  if (trn.state === "reconciliation_required") {
    action("web.harnesses.turn_reconcile", "secondary", {action: "reconcile", turn_id: trn.turn_id});
    action("web.harnesses.turn_resolve", "secondary", {action: "resolve", turn_id: trn.turn_id});
  }
  head.append(meta, btns);
  /** @type {HTMLElement[]} */
  const out = [head];
  if (trn.error_message) out.push(node("p", trn.error_message, "worker-error-line"));

  const promptBytes = trn.prompt_bytes || item.prompt_bytes || 0;
  if (promptBytes > 0) {
    let page = d.prompt || (item.prompt_preview ? {text: item.prompt_preview, complete: true, expired: true, isFallbackPreview: true} : null);
    if (page?.expired && !page.text && item.prompt_preview) page = {...page, text: item.prompt_preview, isFallbackPreview: true};
    out.push(...textSection(t("web.workers.prompt_heading"), page, id, "prompt", actions));
  } else {
    out.push(node("h4", t("web.workers.prompt_heading")), node("p", t("web.workers.prompt_missing"), "worker-meta-line"));
  }

  const vcs = renderVCSSnapshot(trn);
  if (vcs) out.push(vcs);

  if (d.result?.partial) {
    let page = d.result;
    const fallbackPreview = page.partialOutput || trn.partial_output || "";
    if (page.expired && !page.text && fallbackPreview) page = {...page, text: fallbackPreview, isFallbackPreview: true};
    out.push(...textSection(t("web.workers.partial_heading"), page, id, "answer", actions));
  } else if (d.result?.text || d.result?.expired) {
    out.push(...textSection(t("web.workers.answer_heading"), d.result, id, "answer", actions));
  } else if (trn.partial_output) {
    out.push(node("h4", t("web.workers.partial_heading")), renderTextBlock(trn.partial_output, "worker-answer-block", actions));
  }

  const logs = buildTurnLogs(id, d, trn, loadMoreLogs);
  out.push(logs.logsDetails);
  return {nodes: out, ...logs};
}

function bodySignature(item, d, langKey, isBusy) {
  const trn = d.turn || item;
  return `${d.bodyRev}|${isBusy() ? 1 : 0}|${trn.state}|${item.prompt_bytes || 0}|${d.prompt ? "" : (item.prompt_preview || "")}|${langKey}`;
}

// Keep row nodes stable when only the expanded log or the elapsed time changes.
function createTurnListView(listEl, actions) {
  const {isBusy, now, toggle, loadMoreLogs} = actions;
  let orderSig = "";
  const views = new Map();

  function renderItem(item, id, open, d, dayKey, langKey, force) {
    let v = views.get(id);
    if (!v) {
      const el = node("div", null, "worker-turn-item");
      const row = node("button", null, "worker-turn-row");
      row.type = "button";
      row.addEventListener("click", () => toggle(id));
      el.append(row);
      v = {el, row, body: null, rowSig: "", bodySig: "", logsDetails: null, logBox: null, logCount: 0, logSummary: null, logMoreBtn: null};
      views.set(id, v);
    }
    const rowSig = `${item.turn_seq || 0}|${item.turn_seq_derived ? 1 : 0}|${item.state}|${item.prompt_preview || ""}|${item.elapsed_seconds || 0}|${item.started_at || ""}|${open ? 1 : 0}|${dayKey}|${langKey}`;
    if (force || rowSig !== v.rowSig) {
      v.rowSig = rowSig;
      v.row.replaceChildren(...rowContent(item, open, now));
      v.row.setAttribute("aria-expanded", String(open));
      if (open) v.el.dataset.open = "true";
      else delete v.el.dataset.open;
    }
    if (!open || !d?.loaded) {
      if (v.body) {
        v.body = null;
        v.bodySig = "";
        v.logsDetails = null;
        v.logBox = null;
        v.logSummary = null;
        v.logMoreBtn = null;
        v.el.replaceChildren(v.row);
      }
      return;
    }
    const bodySig = bodySignature(item, d, langKey, isBusy);
    if (!force && v.body && bodySig === v.bodySig) {
      syncLogsInPlace(id, v, d, loadMoreLogs);
      return;
    }
    const prevLog = v.logBox;
    const prevPinned = prevLog ? isPinnedToBottom(prevLog) : true;
    const prevLogTop = prevLog ? prevLog.scrollTop : 0;
    const prevPromptTop = v.body?.querySelector?.(".worker-prompt-block")?.scrollTop || 0;
    const prevAnswerTop = v.body?.querySelector?.(".worker-answer-block")?.scrollTop || 0;
    const built = bodyContent(item, id, d, actions);
    const body = v.body || node("div", null, "worker-turn-detail");
    body.replaceChildren(...built.nodes);
    if (!v.body) {
      v.body = body;
      v.el.replaceChildren(v.row, body);
    }
    v.bodySig = bodySig;
    v.logsDetails = built.logsDetails;
    v.logBox = built.logBox;
    v.logSummary = built.logSummary;
    v.logMoreBtn = built.logMoreBtn;
    v.logCount = d.logs.length;
    const promptPre = body.querySelector?.(".worker-prompt-block");
    if (promptPre) promptPre.scrollTop = prevPromptTop;
    const answerPre = body.querySelector?.(".worker-answer-block");
    if (answerPre) answerPre.scrollTop = prevAnswerTop;
    if (v.logBox) v.logBox.scrollTop = prevLog && !prevPinned ? prevLogTop : v.logBox.scrollHeight;
  }

  return function renderList(items, expanded, details, localeRev, force) {
    const dayKey = new Date(now()).toDateString();
    const langKey = `${localeRev}:${t("web.workers.turns_heading")}`;
    const n = items.length;
    const ids = new Array(n);
    for (let i = 0; i < n; i++) {
      const item = items[i];
      const id = item.turn_id;
      ids[i] = id;
      renderItem(item, id, expanded.has(id), details.get(id), dayKey, langKey, force);
    }
    const sig = ids.join("|");
    if (force || sig !== orderSig) {
      orderSig = sig;
      const els = new Array(n);
      for (let i = 0; i < n; i++) els[i] = views.get(ids[i]).el;
      listEl.replaceChildren(...els);
    }
    if (views.size > n) {
      const keep = new Set(ids);
      for (const id of views.keys()) {
        if (!keep.has(id)) views.delete(id);
      }
    }
  };
}

function collapseAllIcon() {
  const ns = "http://www.w3.org/2000/svg";
  const make = tag => (typeof document.createElementNS === "function" ? document.createElementNS(ns, tag) : document.createElement(tag));
  const svg = make("svg");
  svg.setAttribute("class", "icon");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  const path = make("path");
  path.setAttribute("d", "m7 4 5 5 5-5M7 20l5-5 5 5");
  svg.append(path);
  return svg;
}

export function createTimelineView({expanded, details, collapseAll, setFilter, loadOlder, ...actions}) {
  const root = node("section", null, "worker-turns-section");
  const headEl = node("div", null, "worker-turns-head");
  const listEl = node("div", null, "worker-timeline");
  const footEl = node("div", null, "worker-timeline-foot");
  root.append(headEl, listEl, footEl);
  const renderList = createTurnListView(listEl, actions);
  let localeRev = 0;
  let headSig = "";
  let footSig = "";
  /** @type {HTMLHeadingElement | null} */
  let headTitleEl = null;
  /** @type {HTMLButtonElement | null} */
  let collapseBtn = null;
  /** @type {HTMLSpanElement | null} */
  let collapseLabelEl = null;
  /** @type {Array<[string, HTMLButtonElement]> | null} */
  let filterBtns = null;

  function renderHead({items, filter}) {
    const title = t("web.workers.turns_heading");
    const collapseText = t("web.workers.collapse_all");
    const allText = t("web.workers.filter_all");
    const attText = t("web.workers.filter_attention");
    const hasVisibleExpanded = items.some(x => expanded.has(x.turn_id));
    const sig = `${filter}|${hasVisibleExpanded ? 1 : 0}|${title}|${collapseText}|${allText}|${attText}`;
    if (sig === headSig) return;
    headSig = sig;
    if (!filterBtns) {
      headTitleEl = node("h4", title);
      const actions = node("div", null, "worker-turns-actions");
      collapseBtn = node("button", null, "worker-collapse-btn");
      collapseBtn.type = "button";
      collapseLabelEl = node("span", collapseText);
      collapseBtn.append(collapseAllIcon(), collapseLabelEl);
      collapseBtn.addEventListener("click", collapseAll);
      const group = node("div", null, "worker-filter-group");
      filterBtns = [
        ["all", node("button", allText, "worker-filter-btn")],
        ["attention", node("button", attText, "worker-filter-btn")],
      ];
      for (const [value, btn] of filterBtns) {
        btn.type = "button";
        btn.addEventListener("click", () => setFilter(value));
        group.append(btn);
      }
      actions.append(collapseBtn, group);
      headEl.replaceChildren(headTitleEl, actions);
    } else {
      if (headTitleEl && headTitleEl.textContent !== title) headTitleEl.textContent = title;
      if (collapseLabelEl && collapseLabelEl.textContent !== collapseText) collapseLabelEl.textContent = collapseText;
      if (filterBtns[0][1].textContent !== allText) filterBtns[0][1].textContent = allText;
      if (filterBtns[1][1].textContent !== attText) filterBtns[1][1].textContent = attText;
    }
    if (collapseBtn) collapseBtn.disabled = !hasVisibleExpanded;
    for (const [value, btn] of filterBtns) {
      btn.setAttribute("aria-pressed", String(filter === value));
    }
  }

  function renderFoot({items, filter, hasMore, nextCursor, loadingOlder}) {
    const sig = `${items.length === 0 ? 1 : 0}|${filter}|${hasMore && Boolean(nextCursor) ? 1 : 0}|${loadingOlder ? 1 : 0}|${t("web.workers.load_older")}`;
    if (sig === footSig) return;
    footSig = sig;
    const parts = [];
    if (!items.length) parts.push(node("p", t(filter === "attention" ? "web.workers.turns_empty_attention" : "web.workers.turns_empty"), "worker-meta-line"));
    if (hasMore && nextCursor) {
      const btn = node("button", t("web.workers.load_older"), "secondary worker-load-older");
      btn.type = "button";
      btn.disabled = loadingOlder;
      btn.addEventListener("click", loadOlder);
      parts.push(btn);
    }
    footEl.replaceChildren(...parts);
  }

  function invalidateLocale() {
    localeRev++;
    headSig = "";
    footSig = "";
  }

  function render(page, force) {
    if (force) {
      headSig = "";
      footSig = "";
    }
    renderHead(page);
    renderList(page.items, expanded, details, localeRev, force);
    renderFoot(page);
  }

  return {root, render, invalidateLocale};
}
