import {node} from "../sharedweb/ui.mjs";
import {applyI18n, getLocale, localizeError, matchLocale, setLocale, t} from "../sharedweb/i18n.mjs";
import {formatDuration, stateTone, TERMINAL_STATES, turnStateLabel} from "../sharedweb/workers-timeline-format.mjs";
import {contextBadgeNode, contextMetaNode} from "../sharedweb/workers-context.mjs";
import {workspaceFolderName} from "../sharedassets/worker-interaction-model.mjs";
import {
  createDirectoryState,
  harnessDisplayName,
  mergeTurnsHeadPage,
  mergeTurnsOlderPage,
} from "./desktop-panel-state.mjs";
import {createPanelInput} from "./desktop-panel-input.mjs";
import {copyPanelText} from "./desktop-panel-copy.mjs";
import {createPanelTurn} from "./desktop-panel-turn.mjs";

/**
 * @typedef {import("../../types/workers.d.ts").PanelDetailView} PanelDetailView
 * @typedef {import("../../types/workers.d.ts").PanelHostInfo} PanelHostInfo
 * @typedef {import("../../types/workers.d.ts").PanelTransport} PanelTransport
 * @typedef {import("../../types/workers.d.ts").PanelTurnView} PanelTurnView
 * @typedef {import("../../types/workers.d.ts").PanelWorkerEntry} PanelWorkerEntry
 * @typedef {import("../../types/workers.d.ts").WorkerTurnListItem} WorkerTurnListItem
 */

/**
 * Allowlist of SEP-1865 MCP Apps host CSS variables applied to the panel root.
 * Unknown or malformed variables are ignored; missing keys fall back to CSS light-dark().
 */
const ALLOWED_HOST_STYLE_VARS = new Set([
  "--color-background-primary",
  "--color-background-secondary",
  "--color-background-tertiary",
  "--color-text-primary",
  "--color-text-secondary",
  "--color-text-tertiary",
  "--color-text-info",
  "--color-text-success",
  "--color-text-warning",
  "--color-text-danger",
  "--color-border-primary",
  "--color-border-secondary",
  "--color-ring-primary",
  "--color-ring-info",
  "--font-sans",
  "--font-mono",
]);

/**
 * @param {Record<string, any>} dom
 * @param {PanelWorkerEntry} entry
 * @param {PanelTurnView | null | undefined} actual
 */
function renderWorker(dom, entry, actual) {
  const {worker: w, summary: s = {}, latest} = entry;
  dom.worker.hidden = dom.filter.hidden = false;
  dom.project.textContent = workspaceFolderName(w.workspace_root);
  dom.project.title = w.workspace_root;
  const model = actual?.model ? actual : w;
  const tier = actual?.service_tier || latest?.service_tier || w.service_tier;
  dom.model.textContent = [model.model, model.reasoning_effort, tier].filter(Boolean).join(" · ");
  const modes = {
    auto: "web.workers.approval_auto",
    ask_human: "web.workers.approval_ask_human",
    strict_deny: "web.workers.approval_strict_deny",
    deny_escalation: "web.desktop_panel.deny_escalation",
  };
  const mode = w.effective_approval_mode || w.approval_mode || "";
  const labels = [
    t(w.access_mode === "workspace_write" ? "web.workers.access_workspace_write" : "web.workers.access_read_only"),
    modes[mode] && t(modes[mode]),
    w.session_auto_approve && t("web.workers.session_auto_badge"),
    w.state === "closed" && t("web.workers.state_closed"),
  ].filter(Boolean);
  const signature = JSON.stringify([w.workspace_root, labels, w.role_hint, w.context_snapshot]);
  if (dom.meta.dataset.signature !== signature) {
    dom.meta.dataset.signature = signature;
    dom.meta.replaceChildren(node("div", w.workspace_root), node("div", labels.join(" · ")));
    if (w.role_hint) dom.meta.append(node("pre", w.role_hint));
    for (const element of [contextBadgeNode(w.context_snapshot), contextMetaNode(w.context_snapshot)]) {
      if (element) dom.meta.append(element);
    }
  }
  const stats = [
    t("web.workers.summary_turns", {count: String(s.turn_count || 0)}),
    t("web.workers.summary_turns_seconds", {duration: formatDuration(s.turns_seconds)}),
    t("web.workers.summary_wall_seconds", {duration: formatDuration(s.wall_seconds)}),
    t("web.workers.summary_attention", {count: String(s.attention_count || 0)}),
  ];
  dom.stats.textContent = stats.join(" · ");
  dom.state.textContent = turnStateLabel(latest.state || "");
  dom.state.dataset.tone = stateTone(latest.state || "");
  dom.elapsed.textContent = formatDuration(latest.elapsed_seconds);
}

/** @param {Document} [doc] */
export function desktopPanelElements(doc = document) {
  const byID = id => /** @type {HTMLElement} */ (doc.getElementById(id));
  const button = id => /** @type {HTMLButtonElement} */ (byID(id));
  return {
    brandName: byID("brand-name"), brandIcons: Array.from(doc.querySelectorAll(".brand svg")),
    project: byID("project"), model: byID("model"), worker: byID("worker"), meta: byID("meta"),
    stats: byID("stats"), state: byID("state"), elapsed: byID("elapsed"), pending: byID("pending"),
    questions: byID("questions"), questionsSecret: byID("questions-secret"), questionsMore: byID("questions-more"),
    questionItems: byID("question-items"), reviewOutcome: byID("review-outcome"),
    notice: byID("notice"), message: byID("message"), composer: byID("composer"), noSteer: byID("no-steer"),
    scroll: byID("scroll"), empty: byID("empty"), filter: byID("filter"), turns: byID("turns"), fault: byID("fault"),
    workers: /** @type {HTMLSelectElement} */ (byID("workers")),
    draft: /** @type {HTMLTextAreaElement} */ (byID("draft")),
    attention: /** @type {HTMLInputElement} */ (byID("attention")),
    send: button("send"), retry: button("retry"), stop: button("stop"), earlier: button("earlier"),
    others: button("others"), refresh: button("refresh"), dismiss: button("dismiss"), latest: button("latest"),
  };
}

/**
 * @param {Record<string, any>} dom
 * @param {PanelTransport} transport
 * @param {() => void} refresh
 * @param {(host: PanelHostInfo) => void} onHostInfo
 * @param {(incremental: boolean) => void} onNodeCaps
 */
function panelDirectory(dom, transport, refresh, onHostInfo, onNodeCaps) {
  const state = createDirectoryState();

  function showSelection(idBefore = state.selected() || dom.workers.value) {
    const reading = state.select(idBefore);
    for (const option of [...dom.workers.options]) {
      if (!state.has(option.value)) option.remove();
    }
    for (const entry of state.entries()) {
      const id = entry.worker.worker_id;
      let option = [...dom.workers.options].find(o => o.value === id);
      if (!option) {
        option = /** @type {HTMLOptionElement} */ (node("option"));
        option.value = id;
        dom.workers.append(option);
      }
      const {worker, latest} = entry;
      const label = [
        worker.alias || workspaceFolderName(worker.workspace_root) || id,
        turnStateLabel(latest.state || ""),
        entry.unread && t("web.desktop_panel.unread"),
      ].filter(Boolean).join(" · ");
      if (option.textContent !== label) option.textContent = label;
    }
    dom.workers.value = reading;
    dom.workers.hidden = !reading;
    dom.others.hidden = !state.nextCursor();
  }

  async function load(disposed) {
    let cursor = "", loaded = 0;
    /** @type {PanelWorkerEntry[]} */
    const rows = [];
    const seen = new Set();
    do {
      const page = await transport.read({action: "workers", cursor});
      if (disposed()) return;
      if (page?.host) onHostInfo(page.host);
      onNodeCaps(Boolean(page?.preview_incremental));
      for (const row of page.workers || []) {
        rows.push(row);
        seen.add(row.worker.worker_id);
      }
      cursor = page.next_cursor || "";
      loaded++;
      const target = state.targetWorkerID();
      if (loaded >= state.pages() && (!target || seen.has(target))) break;
    } while (cursor);
    const reading = state.applyRows(rows, {nextCursor: cursor, loadedPages: loaded});
    showSelection(reading);
  }

  dom.others.onclick = () => { state.requestMorePages(); refresh(); };
  return {
    current: () => state.current(),
    select: id => state.select(id),
    load,
    showSelection,
    onUpdate(data) {
      if (data?.host) onHostInfo(data.host);
      state.recordUpdate(data);
    },
    clear: () => state.clear(),
    active: () => state.hasActive(),
  };
}

/** @param {Record<string, any>} dom */
function panelScroll({scroll, turns, latest}) {
  const nearEnd = () => scroll.scrollHeight - scroll.clientHeight - scroll.scrollTop < 28;
  function jump() {
    scroll.scrollTop = scroll.scrollHeight;
    latest.hidden = true;
  }
  function updateButton() {
    latest.hidden = !turns.childElementCount || nearEnd();
  }
  const size = typeof ResizeObserver === "function" ? new ResizeObserver(updateButton) : null;
  size?.observe(scroll);
  size?.observe(turns);
  scroll.onscroll = updateButton;
  latest.onclick = jump;
  return {
    nearEnd,
    jump,
    dispose() {
      size?.disconnect();
      scroll.onscroll = latest.onclick = null;
    },
  };
}

/**
 * Coordinates the selected worker's timeline, incremental detail polling,
 * overlap-safe head page merges, and scroll following.
 */
function panelTimeline(dom, transport, input, error, copyOptions, {getHost, renderEmpty, win, supportsIncrementalPreview}) {
  const scrolling = panelScroll(dom);
  let generation = 0, selected = "", earliest = "", hasMore = false, lastList = "", visible = true;
  /** @type {PanelDetailView | null} */
  let detail = null;
  /** @type {PanelWorkerEntry | null} */
  let entry = null;
  /** @type {WorkerTurnListItem[]} */
  let orderedItems = [];
  /** @type {Map<string, ReturnType<typeof createPanelTurn>>} */
  const turns = new Map();

  function disposeTurns() {
    for (const row of turns.values()) row.dispose();
    turns.clear();
  }

  function read(args) {
    if (args.action === "detail") {
      const visible = input.visibleRequests(args.turn_id);
      if (visible.length) return transport.read({...args, visible_requests: visible});
    }
    return transport.read(args);
  }

  function reset(id) {
    generation++;
    selected = id;
    detail = entry = null;
    orderedItems = [];
    lastList = earliest = "";
    hasMore = false;
    disposeTurns();
    dom.turns.replaceChildren();
    dom.latest.hidden = true;
    dom.earlier.hidden = true;
    dom.empty.hidden = false;
    renderEmpty(id ? "loading" : "empty");
    dom.worker.hidden = dom.filter.hidden = true;
    input.update(null, null, null);
  }

  function applyDetail(id, data) {
    if (!entry || entry.latest.turn_id !== id) return;
    detail = data;
    entry.latest = {...entry.latest, state: data.turn.state, elapsed_seconds: data.turn.elapsed_seconds};
    renderWorker(dom, entry, data.turn);
    input.update(entry.latest, data, entry.worker);
  }

  function mountRows(itemsToMount, older, disposed) {
    const frag = document.createDocumentFragment();
    for (const item of [...itemsToMount].reverse()) {
      let record = turns.get(item.turn_id);
      if (!record) {
        record = createPanelTurn(item, {
          read,
          scrolling,
          disposed,
          copyOptions,
          win,
          supportsIncrementalPreview,
          harnessID: () => entry?.worker.harness_id || "",
          error: reason => { if (!disposed()) error(reason); },
          onDetail: applyDetail,
        });
        record.setVisible(visible);
        turns.set(item.turn_id, record);
        frag.append(record.root);
      } else {
        const ended = !TERMINAL_STATES.has(record.item.state || "") && TERMINAL_STATES.has(item.state || "");
        record.update(item);
        if (ended && item.turn_id !== entry?.latest.turn_id) void record.refresh().catch(error);
      }
    }
    if (older) dom.turns.prepend(frag);
    else dom.turns.append(frag);
  }

  async function listTurns(older = false) {
    const revision = generation;
    const disposed = () => revision !== generation;
    const page = await transport.read({
      action: "turns",
      worker_id: selected,
      before_turn_id: older ? earliest : "",
      attention_only: dom.attention.checked,
    });
    if (disposed()) return;
    const incoming = page.turns || [];
    const follow = !older && (!lastList || scrolling.nearEnd());

    if (older) {
      const merged = mergeTurnsOlderPage({
        existing: orderedItems,
        incoming,
        incomingHasMore: Boolean(page.has_more),
      });
      orderedItems = merged.items;
      earliest = merged.earliest;
      hasMore = merged.hasMore;
      mountRows(merged.appended, true, disposed);
    } else {
      const merged = mergeTurnsHeadPage({
        existing: orderedItems,
        incoming,
        incomingHasMore: Boolean(page.has_more),
        existingHasMore: hasMore,
        earliest,
      });
      if (merged.reset) {
        disposeTurns();
        dom.turns.replaceChildren();
      }
      orderedItems = merged.items;
      earliest = merged.earliest;
      hasMore = merged.hasMore;
      mountRows(incoming, false, disposed);
    }

    dom.earlier.hidden = !hasMore || !earliest;
    dom.empty.hidden = turns.size > 0;
    if (!turns.size) {
      renderEmpty(dom.attention.checked ? "turns_empty_attention" : "turns_empty");
    }
    if (!older && incoming.length) {
      const recent = turns.get(incoming[0].turn_id);
      if (recent && !recent.detail) recent.root.open = true;
      if (follow) scrolling.jump();
    }
  }

  async function sync(next) {
    const id = next?.worker.worker_id;
    if (!id) { reset(""); return; }
    const {worker, latest} = next;
    const mark = [latest.turn_id, latest.state].join("/");
    if (id !== selected || (dom.attention.checked && lastList && lastList !== mark)) reset(id);
    const current = generation;
    const follow = mark !== lastList && scrolling.nearEnd();
    entry = next;
    if (detail?.turn?.turn_id !== latest.turn_id || detail?.turn?.state !== latest.state) detail = null;
    renderWorker(dom, next, detail?.turn);
    input.update(latest, detail, worker);
    if (mark !== lastList) {
      if (follow) scrolling.jump();
      await listTurns();
      if (current !== generation) return;
      lastList = mark;
    }
    const active = turns.get(latest.turn_id);
    if (active) active.update(latest);
    if (active?.root.open) await active.refresh();
    else if (!detail || !TERMINAL_STATES.has(latest.state || "")) {
      const req = {action: "detail", turn_id: latest.turn_id};
      if (supportsIncrementalPreview()) req.preview_mode = "skip";
      const summary = await read(req);
      if (current === generation) applyDetail(latest.turn_id, summary);
    }
    if (current !== generation) return;
    // Continue draining any expanded older turns whose terminal forward logs
    // hit the per-pass page cap or a transient read error.
    for (const [turnID, row] of turns) {
      if (turnID === latest.turn_id || !row.root.open || row.done) continue;
      await row.refresh();
      if (current !== generation) return;
    }
  }

  dom.earlier.onclick = async () => {
    dom.earlier.disabled = true;
    try { await listTurns(true); } catch (reason) { error(reason); } finally { dom.earlier.disabled = false; }
  };

  return {
    reset,
    sync,
    setVisible(next) {
      visible = Boolean(next);
      for (const row of turns.values()) row.setVisible(visible);
    },
    isStreaming() {
      for (const row of turns.values()) {
        if (row.root.open && row.streaming) return true;
      }
      return false;
    },
    dispose() {
      disposeTurns();
      scrolling.dispose();
    },
    relocalize() {
      if (entry) renderWorker(dom, entry, detail?.turn);
      for (const row of turns.values()) row.relocalize();
      void getHost;
    },
  };
}

/**
 * Tracks document-level keyboard vs. pointer modality for `#workers`.
 * Uses opt-in `data-keyboard-focus="true"` so native `<select>` popup blur/refocus
 * cycles on Windows Chromium/Electron never leave a lingering focus outline after
 * pointer selection, while keyboard Tab/Arrow navigation keeps `:focus-visible`.
 * @param {HTMLSelectElement} select
 * @param {Document} doc
 */
function bindWorkersKeyboardFocus(select, doc) {
  let keyboardNav = false;
  const navKeys = new Set([
    "Tab", "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight",
    "Home", "End", "PageUp", "PageDown", " ", "Enter",
  ]);
  const setFlag = on => {
    if (!select.dataset) return;
    if (on) select.dataset.keyboardFocus = "true";
    else delete select.dataset.keyboardFocus;
  };
  const onDocPointer = () => {
    keyboardNav = false;
    setFlag(false);
  };
  const onDocKeyDown = event => {
    if (event.key === "Escape") {
      if (!keyboardNav && doc.activeElement === select) select.blur?.();
      return;
    }
    if (!navKeys.has(event.key)) return;
    keyboardNav = true;
    if (doc.activeElement === select) setFlag(true);
  };
  doc.addEventListener("pointerdown", onDocPointer, true);
  doc.addEventListener("mousedown", onDocPointer, true);
  doc.addEventListener("keydown", onDocKeyDown, true);
  select.addEventListener("focus", () => { setFlag(keyboardNav); });
  select.addEventListener("blur", () => { setFlag(false); });
  return {
    onChange() {
      if (keyboardNav) return;
      setFlag(false);
      select.blur?.();
      // Guard against Chromium/Electron re-focusing `<select>` on popup close.
      setTimeout(() => { if (!keyboardNav && doc.activeElement === select) select.blur?.(); }, 0);
    },
    dispose() {
      doc.removeEventListener("pointerdown", onDocPointer, true);
      doc.removeEventListener("mousedown", onDocPointer, true);
      doc.removeEventListener("keydown", onDocKeyDown, true);
    },
  };
}

/**
 * Mounts the host-agnostic desktop collaboration panel using an injected
 * PanelTransport. Has no module-level side effects.
 * @param {{
 *   dom?: ReturnType<typeof desktopPanelElements>,
 *   createTransport: (callbacks: {onContext: (ctx: any) => void, onUpdate: (data: any) => void, onClose: () => void, lostMessage: () => string, getLocale: () => string}) => PanelTransport,
 *   doc?: Document,
 *   win?: Window,
 *   fullscreenOnly?: boolean,
 * }} options
 */
export function mountDesktopPanel({
  dom = desktopPanelElements(document), createTransport, doc = document, win = window, fullscreenOnly = false,
}) {
  let running = false, queued = false, closed = false, connected = false, inView = false;
  let inline = false;
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  let timer;
  /** @type {"loading" | "empty" | "turns_empty" | "turns_empty_attention"} */
  let emptyMode = "loading";
  /** @type {PanelHostInfo} */
  let hostInfo = {id: "", name: "", review_available: false, preview_incremental: false};
  let nodePreviewIncremental = false;

  const supportsIncrementalPreview = () => Boolean(nodePreviewIncremental && hostInfo.preview_incremental);
  const visible = () => inView && !doc.hidden && !inline;
  const lostMessage = () => (hostInfo.name
    ? t("web.desktop_panel.lost_host", {host: hostInfo.name})
    : t("web.desktop_panel.lost"));

  function updateHostInfo(next) {
    if (!next || typeof next !== "object") return;
    hostInfo = {
      id: typeof next.id === "string" ? next.id : hostInfo.id,
      name: typeof next.name === "string" ? next.name : hostInfo.name,
      review_available: Boolean(next.review_available),
      preview_incremental: Boolean(next.preview_incremental),
    };
  }

  function renderEmpty(mode = emptyMode) {
    emptyMode = mode;
    if (mode === "loading") dom.empty.textContent = t("web.workers.loading");
    else if (mode === "turns_empty") dom.empty.textContent = t("web.workers.turns_empty");
    else if (mode === "turns_empty_attention") dom.empty.textContent = t("web.workers.turns_empty_attention");
    else dom.empty.textContent = hostInfo.name
      ? t("web.desktop_panel.empty_host", {host: hostInfo.name})
      : t("web.desktop_panel.empty");
  }

  function renderBrand(entry) {
    const harnessID = entry?.worker?.harness_id;
    const harness = harnessDisplayName(harnessID);
    const match = dom.brandIcons.find(icon => icon.getAttribute("data-harness") === harnessID);
    for (const icon of dom.brandIcons) {
      icon.toggleAttribute("hidden", match ? icon !== match : icon.hasAttribute("data-harness"));
    }
    dom.brandName.textContent = harness || t("web.desktop_panel.brand");
    doc.title = harness ? t("web.desktop_panel.title_target", {harness}) : t("web.desktop_panel.title");
  }

  function syncVisibility() {
    const shown = visible();
    if (doc.documentElement.dataset) doc.documentElement.dataset.paused = String(!shown);
    timeline.setVisible(shown);
  }

  const visibility = typeof IntersectionObserver === "function"
    ? new IntersectionObserver(entries => {
      for (const {intersectionRect: rect} of entries) {
        const shown = rect.width > 0 && rect.height > 0;
        if (shown === inView) continue;
        inView = shown;
        syncVisibility();
        if (!shown) clearTimeout(timer);
        else if (connected || !running) void refresh();
      }
    })
    : null;

  const transport = createTransport({
    onContext,
    onUpdate(data) {
      directory.onUpdate(data);
      // Initial replay is consumed by the first load after connect().
      if (connected) void refresh();
    },
    onClose: close,
    lostMessage,
    getLocale,
  });
  const input = createPanelInput(dom, {
    transport,
    refresh,
    visible,
    disposed: () => closed,
    getHost: () => hostInfo,
  });
  let copyNotice = "";
  const copyOptions = {
    isDisposed: () => closed,
    copy(text) {
      if (copyNotice && dom.message.textContent === copyNotice) input.message("");
      copyNotice = "";
      return copyPanelText(doc, win.navigator, text);
    },
    onError(key) {
      if (dom.message.textContent && dom.message.textContent !== copyNotice) return;
      copyNotice = t(key === "web.workers.copy_failed" ? "web.desktop_panel.copy" : key);
      input.message(copyNotice);
    },
  };
  const directory = panelDirectory(dom, transport, refresh, updateHostInfo, next => { nodePreviewIncremental = next; });
  const timeline = panelTimeline(dom, transport, input, error, copyOptions, {
    getHost: () => hostInfo,
    renderEmpty,
    win,
    supportsIncrementalPreview,
  });

  /** @type {Set<string>} */
  const appliedHostVars = new Set();
  /** @type {any} */
  let lastFault = null;

  /** @param {any} variables */
  function applyHostStyles(variables) {
    if (!variables || typeof variables !== "object" || Array.isArray(variables)) return;
    /** @type {Set<string>} */
    const nextVars = new Set();
    for (const [key, raw] of Object.entries(variables)) {
      if (!ALLOWED_HOST_STYLE_VARS.has(key) || typeof raw !== "string") continue;
      const value = raw.trim();
      if (!value || value.length > 200 || /[;{}]/.test(value)) continue;
      doc.documentElement.style.setProperty(key, value);
      nextVars.add(key);
    }
    for (const prev of appliedHostVars) {
      if (!nextVars.has(prev)) doc.documentElement.style.removeProperty(prev);
    }
    appliedHostVars.clear();
    for (const key of nextVars) appliedHostVars.add(key);
  }

  function formatFaultText(reason) {
    return reason?.code || reason?.message_key
      ? localizeError(reason, "web.desktop_panel.lost")
      : (reason?.message || lostMessage());
  }

  function onContext(context) {
    // The host can restore a previous tool result inline even when the new
    // resource only offers fullscreen. Keep the bridge and draft for reopening.
    if (fullscreenOnly && (context.displayMode === "inline" || context.displayMode === "fullscreen")) {
      const wasInline = inline;
      inline = context.displayMode === "inline";
      if (inline !== wasInline) {
        doc.body.hidden = inline;
        syncVisibility();
        if (inline) {
          clearTimeout(timer);
          if (context.containerDimensions?.height == null) transport.collapseInline?.();
        } else if (connected && visible()) void refresh();
      }
    }
    if (context.theme === "light" || context.theme === "dark") {
      doc.documentElement.style.colorScheme = context.theme;
    }
    applyHostStyles(context.styles?.variables);
    const locale = context.locale || win.navigator?.language;
    if (!context.locale && connected) return;
    if (setLocale(matchLocale(locale))) {
      relocalize();
    }
  }

  function relocalize() {
    applyI18n();
    delete dom.meta.dataset.signature;
    directory.showSelection();
    renderBrand(directory.current());
    if (!dom.empty.hidden) renderEmpty(emptyMode);
    if (!dom.fault.hidden && lastFault) dom.fault.textContent = formatFaultText(lastFault);
    timeline.relocalize();
    for (const button of doc.querySelectorAll(".md-code-bar button, .md-table-bar button")) {
      const key = button.closest(".md-code-bar") ? "web.workers.copy_code" : "web.workers.copy_table";
      button.textContent = t(key);
    }
    input.render();
  }

  function error(reason) {
    if (closed) return;
    lastFault = reason || {};
    if (emptyMode === "loading") dom.empty.hidden = true;
    dom.fault.hidden = false;
    dom.fault.textContent = formatFaultText(lastFault);
  }

  function close() {
    if (closed) return;
    closed = true;
    lastFault = null;
    clearTimeout(timer);
    visibility?.disconnect();
    timeline.dispose();
    transport.dispose();
    workersFocus.dispose();
    doc.removeEventListener("visibilitychange", onVisibilityChange);
    win.removeEventListener("pagehide", onPageHide);
    timeline.reset("");
    directory.clear();
    input.clear();
    nodePreviewIncremental = false;
    doc.body.replaceChildren(node("p", t("web.desktop_panel.off"), "issue"));
  }

  async function refresh() {
    clearTimeout(timer);
    if (closed || (connected && (doc.hidden || inline))) return;
    if (running) { queued = true; return; }
    running = true;
    dom.refresh.disabled = true;
    try {
      if (!connected) {
        await transport.connect();
        connected = true;
        if (!visible()) return;
      }
      await directory.load(() => closed);
      const selectedEntry = directory.current();
      if (!closed) {
        renderBrand(selectedEntry);
        await timeline.sync(selectedEntry);
      }
      if (!closed) {
        dom.fault.hidden = true;
        lastFault = null;
      }
    } catch (reason) {
      error(reason);
    } finally {
      running = dom.refresh.disabled = false;
      const active = directory.active();
      const delay = queued ? 0 : timeline.isStreaming() ? 450 : active ? 1000 : 4500;
      if (!closed && visible()) timer = setTimeout(refresh, delay);
      queued = false;
    }
  }

  const workersFocus = bindWorkersKeyboardFocus(dom.workers, doc);
  const onVisibilityChange = () => { syncVisibility(); void refresh(); };
  const onPageHide = event => { if (!event.persisted) close(); };
  function onWorkerOrFilterChange() {
    directory.select(dom.workers.value);
    timeline.reset(dom.workers.value);
    renderBrand(directory.current());
    void refresh();
  }
  dom.workers.onchange = () => {
    workersFocus.onChange();
    onWorkerOrFilterChange();
  };
  dom.attention.onchange = onWorkerOrFilterChange;
  dom.refresh.onclick = () => { void refresh(); };
  onContext({});
  if (visibility) visibility.observe(doc.body);
  else inView = true;
  syncVisibility();
  doc.addEventListener("visibilitychange", onVisibilityChange);
  win.addEventListener("pagehide", onPageHide);
  void refresh();

  return {refresh, close, relocalize};
}
