import {node} from "./ui.mjs";
import {applyI18n, localizeError, matchLocale, setLocale, t} from "./i18n.mjs";
import {formatDuration, stateTone, TERMINAL_STATES, turnStateLabel} from "./workers-timeline-format.mjs";
import {contextBadgeNode, contextMetaNode} from "./workers-context.mjs";
import {workspaceFolderName} from "./worker-interaction-model.mjs";
import {createPanelBridge} from "./codex-panel-bridge.mjs";
import {createPanelInput} from "./codex-panel-input.mjs";
import {createPanelTurn} from "./codex-panel-turn.mjs";

function renderWorker(dom, entry, actual) {
  const {worker: w, summary: s = {}, latest} = entry;
  dom.worker.hidden = dom.filter.hidden = false;
  dom.project.textContent = workspaceFolderName(w.workspace_root);
  dom.project.title = w.workspace_root;
  const model = actual?.model ? actual : w;
  dom.model.textContent = [model.model, model.reasoning_effort].filter(Boolean).join(" · ");
  const modes = {auto: "web.workers.approval_auto", ask_human: "web.workers.approval_ask_human",
    strict_deny: "web.workers.approval_strict_deny", deny_escalation: "web.codex_panel.deny_escalation"};
  const mode = w.effective_approval_mode || w.approval_mode;
  const labels = [
    t(w.access_mode === "workspace_write" ? "web.workers.access_workspace_write" : "web.workers.access_read_only"),
    modes[mode] && t(modes[mode]), w.session_auto_approve && t("web.workers.session_auto_badge"),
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
  const stats = [t("web.workers.summary_turns", {count: s.turn_count || 0}),
    t("web.workers.summary_turns_seconds", {duration: formatDuration(s.turns_seconds)}),
    t("web.workers.summary_wall_seconds", {duration: formatDuration(s.wall_seconds)}),
    t("web.workers.summary_attention", {count: s.attention_count || 0})];
  dom.stats.textContent = stats.join(" · ");
  dom.state.textContent = turnStateLabel(latest.state);
  dom.state.dataset.tone = stateTone(latest.state);
  dom.elapsed.textContent = formatDuration(latest.elapsed_seconds);
}

function panelElements() {
  const byID = id => /** @type {HTMLElement} */ (document.getElementById(id));
  const button = id => /** @type {HTMLButtonElement} */ (byID(id));
  return {
    project: byID("project"), model: byID("model"), worker: byID("worker"), meta: byID("meta"),
    stats: byID("stats"), state: byID("state"), elapsed: byID("elapsed"), pending: byID("pending"),
    questions: byID("questions"), notice: byID("notice"), message: byID("message"), composer: byID("composer"),
    scroll: byID("scroll"), empty: byID("empty"), filter: byID("filter"), turns: byID("turns"), fault: byID("fault"),
    workers: /** @type {HTMLSelectElement} */ (byID("workers")),
    draft: /** @type {HTMLTextAreaElement} */ (byID("draft")),
    attention: /** @type {HTMLInputElement} */ (byID("attention")),
    send: button("send"), retry: button("retry"), stop: button("stop"), earlier: button("earlier"),
    others: button("others"), refresh: button("refresh"), dismiss: button("dismiss"), latest: button("latest"),
  };
}

function panelDirectory(dom, bridge, refresh) {
  let workers = new Map(), nextCursor = "", pages = 1;
  let initialDispatch;
  const selected = () => dom.workers.value;
  const current = () => workers.get(selected());

  function onUpdate(data) {
    // The initial dispatch can arrive while the first list is in flight.
    if (initialDispatch === undefined && data?.worker_id && data?.turn_id) {
      initialDispatch = {worker: data.worker_id, turn: data.turn_id};
    }
    refresh();
  }

  function showSelection(idBefore = selected()) {
    const reading = workers.has(idBefore) ? idBefore : workers.keys().next().value || "";
    for (const option of [...dom.workers.options]) if (!workers.has(option.value)) option.remove();
    for (const [id, entry] of workers) {
      let option = [...dom.workers.options].find(o => o.value === id);
      if (!option) {
        option = node("option");
        option.value = id;
        dom.workers.append(option);
      }
      if (id === reading) entry.unread = false;
      const {worker, latest} = entry;
      const label = [worker.alias || workspaceFolderName(worker.workspace_root) || id,
        turnStateLabel(latest.state), entry.unread && t("web.codex_panel.unread")].filter(Boolean).join(" · ");
      if (option.textContent !== label) option.textContent = label;
    }
    dom.workers.value = reading;
    dom.workers.hidden = !selected();
    dom.others.hidden = !nextCursor;
  }

  async function load(disposed) {
    let cursor = "", loaded = 0;
    const results = new Map();
    do {
      const page = await bridge.read({action: "workers", cursor});
      if (disposed()) return;
      for (const row of page.workers || []) results.set(row.worker.worker_id, row);
      cursor = page.next_cursor || "";
      loaded++;
      // Several dispatches can move the worker beyond the pages already shown.
      const target = selected() || initialDispatch?.worker;
      if (loaded >= pages && (!target || results.has(target))) break;
    } while (cursor);
    const first = initialDispatch;
    initialDispatch = null; // Never let a replay replace an already displayed selection.
    const preferred = first && results.get(first.worker)?.latest.turn_id === first.turn ? first.worker : "";
    const reading = selected() || preferred;
    if (results.has(reading)) pages = Math.max(pages, loaded);
    for (const [id, row] of results) {
      const old = workers.get(id);
      row.unread = reading && reading !== id && (!old || old.unread ||
        old.latest.turn_id !== row.latest.turn_id || old.latest.state !== row.latest.state);
    }
    nextCursor = cursor;
    workers = results;
    showSelection(reading);
  }

  dom.others.onclick = () => { pages++; refresh(); };
  return {current, load, showSelection, onUpdate, clear: () => workers.clear(),
    active: () => [...workers.values()].some(e => !TERMINAL_STATES.has(e.latest.state))};
}

function panelScroll({scroll, turns, latest}) {
  const nearEnd = () => scroll.scrollHeight - scroll.clientHeight - scroll.scrollTop < 28;
  function jump() {
    scroll.scrollTop = scroll.scrollHeight;
    latest.hidden = true;
  }

  // Manual disclosures and changes to the input area can resize the timeline
  // without a scroll event. Only update the button, never force a jump here.
  function updateButton() {
    latest.hidden = !turns.childElementCount || nearEnd();
  }
  const size = new ResizeObserver(updateButton);
  size.observe(scroll);
  size.observe(turns);
  scroll.onscroll = updateButton;
  latest.onclick = jump;
  return {nearEnd, jump, dispose() {
    size.disconnect();
    scroll.onscroll = latest.onclick = null;
  }};
}

// Invalidating the selection also invalidates pending history and log reads.
// Render replies in their original row only while that selection remains live.
function panelTimeline(dom, bridge, input, error, copyOptions) {
  const scrolling = panelScroll(dom);
  let generation = 0, selected = "", earliest = "", detail, entry, lastList = "";
  const turns = new Map();
  // Acknowledge only actionable requests already rendered by this selection.
  // Explicit host updates can still arrive while periodic reads are paused.
  function read(args) {
    if (args.action === "detail") {
      const visible = input.visibleRequests(args.turn_id);
      if (visible.length) return bridge.read({...args, visible_requests: visible});
    }
    return bridge.read(args);
  }
  function reset(id) {
    generation++;
    selected = id;
    detail = entry = null;
    lastList = earliest = "";
    turns.clear();
    dom.turns.replaceChildren();
    dom.latest.hidden = true;
    dom.earlier.hidden = true;
    dom.empty.hidden = false;
    dom.empty.dataset.i18n = id ? "web.workers.loading" : "web.codex_panel.empty";
    dom.empty.textContent = t(dom.empty.dataset.i18n);
    dom.worker.hidden = dom.filter.hidden = true;
    input.update(null, null, null);
  }

  function applyDetail(id, data) {
    if (entry?.latest.turn_id !== id) return;
    detail = data;
    entry.latest = {...entry.latest, state: data.turn.state, elapsed_seconds: data.turn.elapsed_seconds};
    renderWorker(dom, entry, detail.turn);
    input.update(entry.latest, detail, entry.worker);
  }

  async function listTurns(older = false) {
    const revision = generation;
    const disposed = () => revision !== generation;
    const page = await bridge.read({action: "turns", worker_id: selected,
      before_turn_id: older ? earliest : "", attention_only: dom.attention.checked});
    if (disposed()) return;
    const items = page.turns || [];
    const follow = !older && (!lastList || scrolling.nearEnd());
    const newRows = document.createDocumentFragment();
    for (const item of [...items].reverse()) {
      let record = turns.get(item.turn_id);
      if (!record) {
        record = createPanelTurn(item, {read, scrolling, disposed, copyOptions,
          error: reason => { if (!disposed()) error(reason); }, onDetail: applyDetail});
        turns.set(item.turn_id, record);
        newRows.append(record.root);
      } else {
        // A follow-up can be admitted before the previous turn's last poll.
        const ended = !TERMINAL_STATES.has(record.item.state) && TERMINAL_STATES.has(item.state);
        record.update(item);
        if (ended && item.turn_id !== entry.latest.turn_id) void record.refresh().catch(error);
      }
    }
    if (older) dom.turns.prepend(newRows);
    else dom.turns.append(newRows);
    if (older || !earliest) {
      earliest = items.at(-1)?.turn_id || "";
      dom.earlier.hidden = !page.has_more;
    }
    dom.empty.hidden = turns.size > 0;
    if (!turns.size) {
      dom.empty.dataset.i18n = dom.attention.checked ? "web.workers.turns_empty_attention" : "web.workers.turns_empty";
      dom.empty.textContent = t(dom.empty.dataset.i18n);
    }
    if (!older && items.length) {
      const recent = turns.get(items[0].turn_id);
      if (recent && !recent.detail) recent.root.open = true;
      if (follow) scrolling.jump();
    }
  }

  async function sync(next) {
    const id = next?.worker.worker_id;
    if (!id) { reset(""); return; }
    const {worker, latest} = next;
    const mark = [latest.turn_id, latest.state].join("/");
    if (id !== selected || dom.attention.checked && lastList && lastList !== mark) reset(id);
    const current = generation;
    const follow = mark !== lastList && scrolling.nearEnd();
    entry = next;
    if (detail?.turn?.turn_id !== latest.turn_id || detail?.turn?.state !== latest.state) detail = null;
    renderWorker(dom, entry, detail?.turn);
    input.update(latest, detail, worker);
    if (mark !== lastList) {
      // Switching from a question or a finished turn can resize the composer.
      if (follow) scrolling.jump();
      await listTurns();
      if (current !== generation) return;
      lastList = mark;
    }
    const active = turns.get(latest.turn_id);
    if (active) active.update(latest);
    if (active?.root.open) await active.refresh();
    else if (!detail || !TERMINAL_STATES.has(latest.state)) {
      const summary = await read({action: "detail", turn_id: latest.turn_id});
      if (current === generation) applyDetail(latest.turn_id, summary);
    }
  }

  dom.earlier.onclick = async () => {
    dom.earlier.disabled = true;
    try { await listTurns(true); } catch (reason) { error(reason); } finally { dom.earlier.disabled = false; }
  };
  return {reset, sync, dispose: scrolling.dispose, relocalize() {
    if (entry) renderWorker(dom, entry, detail?.turn);
    for (const row of turns.values()) row.update(row.item);
  }};
}

function startPanel() {
  const dom = panelElements();
  let running = false, queued = false, closed = false, connected = false, timer;
  // A side tab can hide the iframe without changing document.hidden.
  let inView = false;
  const visible = () => inView && !document.hidden;
  const visibility = new IntersectionObserver(entries => {
    for (const {intersectionRect: rect} of entries) {
      const shown = rect.width > 0 && rect.height > 0;
      if (shown === inView) continue;
      inView = shown;
      // Queue a fresh read if a request from before the tab reopened is still pending.
      if (!shown) clearTimeout(timer);
      else if (connected || !running) refresh();
    }
  });
  const bridge = createPanelBridge({onContext, onUpdate: data => directory.onUpdate(data), onClose: close});
  const input = createPanelInput(dom, {bridge, refresh, visible, disposed: () => closed});
  const copyOptions = {isDisposed: () => closed, onError: key => input.message(t(key) + " " + t("web.codex_panel.copy"))};
  const directory = panelDirectory(dom, bridge, refresh);
  const timeline = panelTimeline(dom, bridge, input, error, copyOptions);

  function onContext(context) {
    if (context.theme === "light" || context.theme === "dark") document.documentElement.style.colorScheme = context.theme;
    const locale = context.locale || navigator.language;
    if (!context.locale && connected) return;
    if (setLocale(matchLocale(locale))) {
      relocalize();
    }
  }

  function relocalize() {
    applyI18n();
    delete dom.meta.dataset.signature;
    directory.showSelection();
    timeline.relocalize();
    for (const button of document.querySelectorAll(".md-code-bar button, .md-table-bar button")) {
      const key = button.closest(".md-code-bar") ? "web.workers.copy_code" : "web.workers.copy_table";
      button.textContent = t(key);
    }
    input.render();
  }

  function error(reason) {
    if (closed) return;
    dom.fault.hidden = false;
    dom.fault.textContent = localizeError(reason, "web.codex_panel.lost");
  }

  function close() {
    if (closed) return;
    closed = true;
    clearTimeout(timer);
    visibility.disconnect();
    timeline.dispose();
    bridge.dispose();
    document.removeEventListener("visibilitychange", refresh);
    timeline.reset("");
    directory.clear();
    input.clear();
    document.body.replaceChildren(node("p", t("web.codex_panel.off"), "issue"));
  }

  async function refresh() {
    clearTimeout(timer);
    if (closed || (connected && document.hidden)) return;
    if (running) { queued = true; return; }
    running = true;
    dom.refresh.disabled = true;
    try {
      if (!connected) {
        // The host can restore a background tab and wait for its handshake.
        await bridge.connect();
        connected = true;
        if (!visible()) return;
      }
      await directory.load(() => closed);
      if (!closed) await timeline.sync(directory.current());
      if (!closed) dom.fault.hidden = true;
    } catch (reason) { error(reason); }
    finally {
      running = dom.refresh.disabled = false;
      const active = directory.active();
      if (!closed && visible()) timer = setTimeout(refresh, queued ? 0 : active ? 1000 : 4500);
      queued = false;
    }
  }

  dom.workers.onchange = dom.attention.onchange = () => { timeline.reset(dom.workers.value); refresh(); };
  dom.refresh.onclick = refresh;
  onContext({});
  visibility.observe(document.body);
  document.addEventListener("visibilitychange", refresh);
  window.addEventListener("pagehide", event => { if (!event.persisted) close(); }, {once: true});
  refresh();
}

startPanel();
