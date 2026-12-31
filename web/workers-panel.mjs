import {$, localizeError, node, removeChildNode, trapDialogWheel} from "./ui.mjs";
import {t} from "./i18n.mjs";
import {createRequestGuard} from "./settings-async.mjs";
import {setText, setTone} from "./settings-feedback.mjs";
import {createWorkersInteractionsController} from "./workers-interactions.mjs";
import {workspaceFolderName} from "./worker-interaction-model.mjs";
import {createTurnTimeline, createWorkerSummaryUpdater, stateTone} from "./workers-timeline.mjs";
import {contextBadgeNode, contextMetaNode, contextSnapshotSignature} from "./workers-context.mjs";
import {workerSelection} from "./workers-selection.mjs";

/**
 * @typedef {import("../types/workers.d.ts").WorkerInfo} WorkerInfo
 * @typedef {import("../types/workers.d.ts").WorkerListEntry} WorkerListEntry
 * @typedef {import("../types/workers.d.ts").WorkerSummary} WorkerSummary
 * @typedef {import("../types/workers.d.ts").WorkerTimelineController} WorkerTimelineController
 * @typedef {import("../types/workers.d.ts").WorkersPanelHandle} WorkersPanelHandle
 * @typedef {import("../types/workers.d.ts").WorkersPanelOptions} WorkersPanelOptions
 */

const WORKER_STATE_KEYS = {
  idle: "web.workers.state_idle",
  running: "web.workers.state_running",
  reconciliation_required: "web.workers.state_reconciliation_required",
  closed: "web.workers.state_closed",
};

function approvalModeLabel(mode) {
  if (mode === "auto") return t("web.workers.approval_auto");
  if (mode === "ask_human") return t("web.workers.approval_ask_human");
  if (mode === "strict_deny") return t("web.workers.approval_strict_deny");
  return "";
}

function workerStateLabel(state) {
  const key = WORKER_STATE_KEYS[state];
  return key ? t(key) : state;
}

function accessLabel(mode) {
  return t(mode === "workspace_write" ? "web.workers.access_workspace_write" : "web.workers.access_read_only");
}

function reconcileChildren(parent, desired) {
  const cur = parent.children || [];
  if (cur.length === desired.length && desired.every((el, idx) => cur[idx] === el)) {
    return false;
  }
  if (typeof parent.insertBefore !== "function") {
    parent.replaceChildren(...desired);
    return true;
  }
  const keep = new Set(desired);
  for (const child of [...cur]) {
    if (!keep.has(child)) removeChildNode(parent, child);
  }
  for (let i = 0; i < desired.length; i++) {
    const nodeAt = parent.children[i];
    if (nodeAt !== desired[i]) {
      parent.insertBefore(desired[i], nodeAt || null);
    }
  }
  return true;
}

/**
 * @param {WorkersPanelOptions} options
 * @returns {WorkersPanelHandle}
 */
export function workersPanel({api, post, listen, session, notice, confirm = () => true, copy, now = () => Date.now()}) {
  const dialog = /** @type {HTMLDialogElement | null} */ ($("#coding-workers"));
  const openBtn = /** @type {HTMLButtonElement | null} */ ($("#workers-open"));
  const closeBtn = /** @type {HTMLButtonElement | null} */ ($("#workers-close"));
  const manageBtn = /** @type {HTMLButtonElement | null} */ ($("#workers-manage"));
  const selectAllEl = /** @type {HTMLInputElement | null} */ ($("#workers-select-all"));
  const archiveSelectedBtn = /** @type {HTMLButtonElement | null} */ ($("#workers-archive-selected"));
  const refreshBtn = /** @type {HTMLButtonElement | null} */ ($("#workers-refresh"));
  const includeClosedEl = /** @type {HTMLInputElement | null} */ ($("#workers-include-closed"));
  const statusEl = $("#workers-status");
  const interactionsEl = $("#workers-interactions");
  const listEl = $("#workers-list");
  const detailEl = $("#workers-detail");

  /** @type {WorkerInfo[]} */
  let workers = [];
  let selectedWorkerID = "";
  /** @type {WorkerInfo | null} */
  let selectedWorker = null;
  /** @type {WorkerSummary | null} */
  let summary = null;
  /** @type {WorkerTimelineController | null} */
  let timeline = null;
  let roleHintExpanded = false;
  /** @type {ReturnType<typeof setTimeout> | null} */
  let pollTimer = null;
  let refreshing = false;
  let refreshSeq = 0;
  let pendingRefresh = false;
  let busyAction = false;
  const loadGuard = createRequestGuard(session);
  const listGuard = createRequestGuard(session);
  let localeRev = 0;

  // Render cache so polling patches the list and detail pane in place instead
  // of recreating surviving DOM nodes or dropping keyboard focus.
  /** @type {string | null} */
  let lastWorkersSig = null;
  let attachedWorkerID = "";
  /** @type {HTMLDivElement | null} */
  let headHost = null;
  /** @type {HTMLDivElement | null} */
  let headBarEl = null;
  /** @type {string | null} */
  let lastWorkerBarSig = null;
  /** @type {{el: HTMLElement, update: (w: WorkerInfo | null | undefined, s: WorkerSummary | null | undefined, opts?: {roleHintExpanded?: boolean, localeRev?: number, force?: boolean}) => boolean} | null} */
  let summaryUpdater = null;
  /** @type {Map<string, WorkerListEntry>} */
  const listEntries = new Map();

  const interactionsCtrl = createWorkersInteractionsController({
    interactionsEl,
    dialog,
    now,
    getBusyAction: () => busyAction,
    onDecide: payload => decideInteraction(payload),
  });

  function syncBusyControls() {
    if (refreshBtn) refreshBtn.disabled = busyAction || refreshing;
    if (includeClosedEl) includeClosedEl.disabled = busyAction;
    if (closeBtn) closeBtn.disabled = busyAction;
    for (const entry of listEntries.values()) entry.btn.disabled = busyAction;
  }

  function setBusyAction(value) {
    busyAction = Boolean(value);
    syncBusyControls();
    if (busyAction) clearPoll();
    else if (dialog?.open) schedulePoll();
    interactionsCtrl.render();
    renderDetail();
    selection.paint();
  }

  const selection = workerSelection({
    post,
    confirm,
    locked: () => busyAction,
    lock: value => setBusyAction(value),
    active: () => Boolean(session()?.active),
    archived: ids => {
      listGuard.invalidate();
      const closedSet = new Set(ids);
      if (!includeClosedEl?.checked) {
        workers = workers.filter(w => !closedSet.has(w.worker_id));
      } else {
        workers = workers.map(w => closedSet.has(w.worker_id) ? {...w, state: "closed"} : w);
      }
      renderList(true);
    },
    settled: async () => {
      await refresh();
    },
  });

  function invalidateDetailCache() {
    attachedWorkerID = "";
    headHost = null;
    headBarEl = null;
    lastWorkerBarSig = null;
    summaryUpdater = null;
  }

  function setStatus(key, isError = false) {
    if (!statusEl) return;
    statusEl.textContent = key ? t(key) : "";
    if (isError) statusEl.dataset.tone = "error";
    else delete statusEl.dataset.tone;
  }

  function clearPoll() {
    if (pollTimer !== null) {
      clearTimeout(pollTimer);
      pollTimer = null;
    }
  }

  function schedulePoll() {
    clearPoll();
    if (!dialog?.open || busyAction) return;
    const waitingFirstTurn = Boolean(selectedWorker && selectedWorker.state !== "closed" && timeline && timeline.turnCount() === 0);
    const hasActive = Boolean(timeline?.hasActive())
      || workers.some(w => w.state === "running")
      || interactionsCtrl.hasItems()
      || waitingFirstTurn;
    const delay = hasActive ? 2000 : 3000;
    pollTimer = setTimeout(() => {
      pollTimer = null;
      void refreshSelectedTurnAndList();
    }, delay);
  }

  function syncListSelection() {
    for (const [id, entry] of listEntries.entries()) {
      if (id === selectedWorkerID) entry.btn.dataset.selected = "true";
      else delete entry.btn.dataset.selected;
    }
  }

  async function decideInteraction(payload) {
    if (busyAction || interactionsCtrl.isGuarded()) return;
    const scope = session();
    setBusyAction(true);
    interactionsCtrl.render(true);
    try {
      const res = await post("/api/workers/interactions/decide", payload);
      if (!scope?.active) return;
      interactionsCtrl.setItems(res.interactions);
      interactionsCtrl.render(true);
      await refresh();
    } catch (err) {
      if (!scope?.active) return;
      notice?.(localizeError(err));
    } finally {
      if (scope?.active) setBusyAction(false);
      else busyAction = false;
      if (scope?.active) interactionsCtrl.render(true);
    }
  }

  async function setSessionAutoApprove(workerID, enabled) {
    const scope = session();
    setBusyAction(true);
    renderDetail(true);
    try {
      await post("/api/workers/session-auto-approve", {worker_id: workerID, enabled});
      if (!scope?.active) return;
      await refresh();
    } catch (err) {
      if (!scope?.active) return;
      notice?.(localizeError(err));
    } finally {
      if (scope?.active) setBusyAction(false);
      else busyAction = false;
      if (scope?.active) renderDetail(true);
    }
  }

  function createWorkerListEntry(w) {
    const workerID = w.worker_id;
    const btn = node("button", null, "worker-list-item");
    btn.type = "button";
    const top = node("div", null, "worker-item-top");
    const titleEl = node("strong", "");
    const badgeEl = node("span", "", "badge");
    top.append(titleEl, badgeEl);

    const sub = node("div", null, "worker-item-sub");
    const workspaceEl = node("span", "");
    const metaEl = node("span", "");
    sub.append(workspaceEl, metaEl);

    btn.append(top, sub);
    btn.addEventListener("click", () => {
      if (!busyAction) void selectWorker(workerID);
    });
    const row = node("div", null, "worker-list-row");
    const checkbox = selection.checkbox(w);
    row.append(checkbox, btn);
    return {row, checkbox, btn, titleEl, badgeEl, workspaceEl, metaEl};
  }

  function patchWorkerListEntry(entry, w) {
    entry.btn.disabled = busyAction;
    if (w.worker_id === selectedWorkerID) entry.btn.dataset.selected = "true";
    else delete entry.btn.dataset.selected;
    setText(entry.titleEl, w.alias || w.worker_id);
    setText(entry.badgeEl, workerStateLabel(w.state));
    setTone(entry.badgeEl, stateTone(w.state));
    setText(entry.workspaceEl, workspaceFolderName(w.workspace_root));
    setText(entry.metaEl, `${w.harness_id} · ${accessLabel(w.access_mode)}`);
  }

  /** @returns {{id: string, part: "btn" | "checkbox"} | null} */
  function findFocusedListControl() {
    const activeEl = /** @type {HTMLElement | null} */ (globalThis.document?.activeElement || null);
    if (!activeEl) return null;
    for (const [id, entry] of listEntries.entries()) {
      if (entry.btn === activeEl) return {id, part: "btn"};
      if (entry.checkbox === activeEl) return {id, part: "checkbox"};
    }
    const selectionID = activeEl.dataset?.workerSelection;
    if (selectionID && listEntries.has(selectionID)) {
      return {id: selectionID, part: "checkbox"};
    }
    return null;
  }

  function renderList(force = false) {
    if (!listEl) return;
    const workersSig = JSON.stringify(workers);
    if (!force && workersSig === lastWorkersSig) {
      selection.sync(workers);
      syncListSelection();
      return;
    }
    lastWorkersSig = workersSig;
    const focused = findFocusedListControl();
    const prevScrollTop = listEl.scrollTop;
    if (!workers.length) {
      listEntries.clear();
      listEl.replaceChildren(node("div", t("web.workers.empty_list"), "empty"));
      selection.sync(workers);
      return;
    }
    const activeIDs = new Set();
    const desiredRows = [];
    for (const w of workers) {
      activeIDs.add(w.worker_id);
      let entry = listEntries.get(w.worker_id);
      if (!entry) {
        entry = createWorkerListEntry(w);
        listEntries.set(w.worker_id, entry);
      }
      patchWorkerListEntry(entry, w);
      desiredRows.push(entry.row);
    }
    for (const [id, entry] of listEntries.entries()) {
      if (!activeIDs.has(id)) {
        removeChildNode(listEl, entry.row);
        listEntries.delete(id);
      }
    }
    reconcileChildren(listEl, desiredRows);
    selection.sync(workers);
    if (listEl.scrollTop !== prevScrollTop) listEl.scrollTop = prevScrollTop;
    if (focused) {
      const target = listEntries.get(focused.id)?.[focused.part];
      if (target && !target.disabled && !target.hidden && globalThis.document?.activeElement !== target) {
        target.focus?.({preventScroll: true});
      }
    }
  }

  function buildWorkerHead(w) {
    const header = node("div", null, "worker-detail-head");
    const info = node("div", null, "worker-detail-meta");
    const titleRow = node("div", null, "worker-detail-title");
    titleRow.append(node("h3", w.alias || w.worker_id));
    const modeBadge = node("span", accessLabel(w.access_mode), "badge");
    if (w.access_mode === "workspace_write") modeBadge.dataset.tone = "warn";
    titleRow.append(modeBadge);
    if (w.memory_mode === "disabled") {
      titleRow.append(node("span", t("web.workers.memory_disabled"), "badge"));
    }
    const ctxBadge = contextBadgeNode(w.context_snapshot);
    if (ctxBadge) titleRow.append(ctxBadge);
    if (w.access_mode === "workspace_write") {
      const apprText = approvalModeLabel(w.effective_approval_mode || w.approval_mode);
      if (apprText) titleRow.append(node("span", apprText, "badge"));
      if (w.session_auto_approve) {
        const sessBadge = node("span", t("web.workers.session_auto_badge"), "badge");
        sessBadge.dataset.tone = "ok";
        titleRow.append(sessBadge);
      }
    }
    info.append(
      titleRow,
      node("small", w.workspace_root, "harness-path"),
      node("small", [w.harness_id, w.model, w.reasoning_effort, w.service_tier].filter(Boolean).join(" · "), "worker-meta-line"),
    );
    const ctxMeta = contextMetaNode(w.context_snapshot);
    if (ctxMeta) info.append(ctxMeta);
    const headActions = node("div", null, "actions");
    if (w.state !== "closed" && w.session_auto_approve) {
      const revokeAutoBtn = node("button", t("web.workers.revoke_session_auto"), "secondary");
      revokeAutoBtn.type = "button";
      revokeAutoBtn.disabled = busyAction;
      revokeAutoBtn.addEventListener("click", () => void setSessionAutoApprove(w.worker_id, false));
      headActions.append(revokeAutoBtn);
    }
    if (w.state !== "closed") {
      const closeBtn = node("button", t("web.workers.close_worker"), "secondary");
      closeBtn.type = "button";
      closeBtn.disabled = busyAction || w.state === "running";
      closeBtn.addEventListener("click", () => void runAction({action: "close", worker_id: w.worker_id}));
      headActions.append(closeBtn);
    }
    header.append(info, headActions);
    return header;
  }

  function workerBarSignature(w) {
    return JSON.stringify([
      w.worker_id, w.alias, w.state, w.access_mode, w.approval_mode,
      w.effective_approval_mode, w.memory_mode, Boolean(w.session_auto_approve),
      w.workspace_root, w.harness_id, w.model, w.reasoning_effort, w.service_tier,
      contextSnapshotSignature(w.context_snapshot),
      busyAction, localeRev, t("web.workers.close_worker"),
    ]);
  }

  function syncHeadHost(force = false) {
    if (!selectedWorker || !headHost) return;
    const barSig = workerBarSignature(selectedWorker);
    let barChanged = false;
    if (force || !headBarEl || barSig !== lastWorkerBarSig) {
      headBarEl = buildWorkerHead(selectedWorker);
      lastWorkerBarSig = barSig;
      barChanged = true;
    }
    if (!summaryUpdater) {
      summaryUpdater = createWorkerSummaryUpdater(() => {
        roleHintExpanded = !roleHintExpanded;
        renderDetail();
      });
    }
    const hasSummaryContent = summaryUpdater.update(selectedWorker, summary, {roleHintExpanded, localeRev, force});
    const wantedChildren = hasSummaryContent ? [headBarEl, summaryUpdater.el] : [headBarEl];
    const cur = headHost.children || [];
    const layoutChanged = barChanged
      || cur.length !== wantedChildren.length
      || cur[0] !== wantedChildren[0]
      || cur[1] !== wantedChildren[1];
    if (layoutChanged) headHost.replaceChildren(...wantedChildren);
  }

  // Swaps the detail pane atomically only when the selected worker changes;
  // otherwise patches header controls and summary counters independently in place.
  function renderDetail(force = false) {
    if (!detailEl) return;
    if (!selectedWorker || !timeline) {
      if (attachedWorkerID !== "" || !detailEl.children?.length || force) {
        detailEl.replaceChildren(node("div", t("web.workers.empty_select"), "empty"));
      }
      invalidateDetailCache();
      return;
    }
    if (attachedWorkerID !== selectedWorker.worker_id) {
      headHost = node("div", null, "worker-detail-top");
      headBarEl = null;
      lastWorkerBarSig = null;
      summaryUpdater = null;
      syncHeadHost(true);
      timeline.render(true);
      detailEl.replaceChildren(headHost, timeline.root);
      detailEl.scrollTop = 0;
      attachedWorkerID = selectedWorker.worker_id;
      return;
    }
    syncHeadHost(force);
    timeline.render(force);
  }

  function newTimeline(workerID) {
    return createTurnTimeline({
      api,
      workerID,
      now,
      copy,
      isBusy: () => busyAction,
      onAction: payload => void runAction(payload),
      notice: err => { if (session()?.active) notice?.(localizeError(err)); },
      onCopyError: key => {
        if (!session()?.active) return;
        setStatus(key, true);
        notice?.(t(key));
      },
    });
  }

  async function selectWorker(workerID, {isPoll = false} = {}) {
    const scope = session();
    const seq = loadGuard.next();
    selectedWorkerID = workerID;
    syncListSelection();

    if (!workerID) {
      timeline?.dispose();
      timeline = null;
      selectedWorker = null;
      summary = null;
      renderDetail();
      schedulePoll();
      return;
    }

    // Decide reuse strictly against the Worker ID actually bound to the live
    // timeline instance, never selectedWorkerID (which updates optimistically
    // before the async fetch settles and may outpace timeline after an error or
    // overlapping refresh).
    const tl = timeline && timeline.workerID === workerID ? timeline : newTimeline(workerID);
    const token = tl.queryToken();
    const filterQuery = token.filter !== "all" ? `&filter=${encodeURIComponent(token.filter)}` : "";

    try {
      // Fetch the worker, summary, newest timeline page, and expanded turn
      // details BEFORE touching detailEl, so switching workers swaps the right
      // pane atomically in a single paint with no intermediate empty frame.
      const res = await api(`/api/workers/get?worker_id=${encodeURIComponent(workerID)}${filterQuery}`);
      if (!loadGuard.isAlive(scope, seq) || selectedWorkerID !== workerID) {
        if (tl !== timeline) tl.dispose();
        return;
      }
      if (res?.worker?.worker_id && res.worker.worker_id !== workerID) {
        throw new Error("worker_mismatch");
      }
      await tl.applyFirstPage(res, token);
      if (!loadGuard.isAlive(scope, seq) || selectedWorkerID !== workerID) {
        if (tl !== timeline) tl.dispose();
        return;
      }
      if (tl !== timeline) {
        timeline?.dispose();
        timeline = tl;
        roleHintExpanded = false;
        invalidateDetailCache();
      }
      selectedWorker = res.worker || null;
      summary = res.summary || null;
      setStatus("");
      renderDetail();
      schedulePoll();
    } catch (err) {
      if (tl !== timeline) tl.dispose();
      if (!loadGuard.isAlive(scope, seq)) return;
      if (attachedWorkerID && attachedWorkerID !== workerID) {
        timeline?.dispose();
        timeline = null;
        selectedWorker = null;
        summary = null;
        renderDetail();
      }
      if (!isPoll) {
        setStatus("web.workers.load_failed", true);
        notice?.(localizeError(err));
      }
      schedulePoll();
    }
  }

  async function refresh({isPoll = false} = {}) {
    const scope = session();
    if (!scope?.active) return;
    const seq = listGuard.next();
    const refToken = ++refreshSeq;
    refreshing = true;
    if (refreshBtn && !isPoll) {
      refreshBtn.disabled = true;
      refreshBtn.title = t("web.workers.loading");
    }
    try {
      const inc = includeClosedEl?.checked ? "true" : "false";
      const res = await api(`/api/workers/list?include_closed=${inc}`);
      if (!listGuard.isAlive(scope, seq)) return;
      workers = Array.isArray(res.items) ? res.items : [];
      interactionsCtrl.setItems(res.interactions);
      setStatus("");
      const nextWorkerID = workers.some(w => w.worker_id === selectedWorkerID)
        ? selectedWorkerID
        : (workers[0]?.worker_id || "");
      interactionsCtrl.render();
      renderList();
      await selectWorker(nextWorkerID, {isPoll});
    } catch (err) {
      if (!listGuard.isAlive(scope, seq)) return;
      if (!isPoll) {
        setStatus("web.workers.load_failed", true);
        notice?.(localizeError(err));
      }
      schedulePoll();
    } finally {
      if (refToken === refreshSeq) refreshing = false;
      if (refreshBtn) {
        refreshBtn.disabled = busyAction || refreshing;
        refreshBtn.title = t("web.workers.refresh");
      }
      if (pendingRefresh && dialog?.open && scope?.active && !busyAction && !refreshing) {
        pendingRefresh = false;
        void refresh({isPoll: true});
      }
    }
  }

  async function refreshSelectedTurnAndList() {
    if (!dialog?.open || busyAction) return;
    if (refreshing) {
      pendingRefresh = true;
      return;
    }
    await refresh({isPoll: true});
  }

  async function runAction(payload) {
    const scope = session();
    setBusyAction(true);
    try {
      await post("/api/workers/action", payload);
      if (!scope?.active) return;
      await refresh();
    } catch (err) {
      if (!scope?.active) return;
      notice?.(localizeError(err));
    } finally {
      if (scope?.active) setBusyAction(false);
      else busyAction = false;
    }
  }

  async function open() {
    if (!dialog) return;
    if (!dialog.open) dialog.showModal();
    await refresh();
  }

  function stop() {
    clearPoll();
    listGuard.invalidate();
    loadGuard.invalidate();
    refreshSeq++;
    refreshing = false;
    pendingRefresh = false;
    busyAction = false;
    lastWorkersSig = null;
    syncBusyControls();
    if (refreshBtn) refreshBtn.title = t("web.workers.refresh");
    selection.stop();
    interactionsCtrl.stop();
    if (dialog?.open) dialog.close();
  }

  if (openBtn) listen(openBtn, "click", () => void open());
  if (closeBtn) listen(closeBtn, "click", () => { if (!busyAction) dialog?.close(); });
  if (manageBtn) listen(manageBtn, "click", () => selection.toggle());
  if (selectAllEl) listen(selectAllEl, "change", () => selection.selectAll());
  if (archiveSelectedBtn) listen(archiveSelectedBtn, "click", () => void selection.submit());
  if (refreshBtn) listen(refreshBtn, "click", () => { if (!busyAction) void refresh(); });
  if (includeClosedEl) listen(includeClosedEl, "change", () => { if (!busyAction) void refresh(); });
  if (dialog) {
    listen(dialog, "cancel", event => { if (busyAction) event.preventDefault(); });
    listen(dialog, "close", () => {
      clearPoll();
      pendingRefresh = false;
      selection.leave();
      interactionsCtrl.stop();
    });
    trapDialogWheel(dialog, listen);
  }

  return {
    open,
    stop,
    refreshIfOpen: refreshSelectedTurnAndList,
    relocalize: () => {
      localeRev++;
      interactionsCtrl.invalidateLocale();
      timeline?.invalidateLocale();
      lastWorkersSig = null;
      lastWorkerBarSig = null;
      selection.paint();
      if (!dialog?.open) return;
      interactionsCtrl.render(true);
      renderList(true);
      renderDetail(true);
    },
  };
}
