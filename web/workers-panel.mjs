import {$, localizeError, node, trapDialogWheel} from "./sharedweb/ui.mjs";
import {t} from "./sharedweb/i18n.mjs";
import {createRequestGuard} from "./settings-async.mjs";
import {createWorkerList, accessLabel} from "./workers-list.mjs";
import {createWorkersInteractionsController} from "./workers-interactions.mjs";
import {createTurnTimeline, createWorkerSummaryUpdater} from "./workers-timeline.mjs";
import {contextBadgeNode, contextMetaNode, contextSnapshotSignature} from "./sharedweb/workers-context.mjs";
import {workerSelection} from "./workers-selection.mjs";

/**
 * @typedef {import("../types/workers.d.ts").WorkerInfo} WorkerInfo
 * @typedef {import("../types/workers.d.ts").WorkerSummary} WorkerSummary
 * @typedef {import("../types/workers.d.ts").WorkerTimelineController} WorkerTimelineController
 * @typedef {import("../types/workers.d.ts").WorkersPanelHandle} WorkersPanelHandle
 * @typedef {import("../types/workers.d.ts").WorkersPanelOptions} WorkersPanelOptions
 */

function approvalModeLabel(mode) {
  if (mode === "auto") return t("web.workers.approval_auto");
  if (mode === "ask_human") return t("web.workers.approval_ask_human");
  if (mode === "strict_deny") return t("web.workers.approval_strict_deny");
  return "";
}

/**
 * @param {WorkersPanelOptions} options
 * @returns {WorkersPanelHandle}
 */
export function workersPanel({api, post, listen, session, notice, confirm = async () => false, copy, desktop, now = () => Date.now()}) {
  const dialog = /** @type {HTMLDialogElement | null} */ (desktop ? null : $("#coding-workers"));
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
  let visible = false;
  const isVisible = () => desktop ? visible : Boolean(dialog?.open);
  let roleHintExpanded = false;
  /** @type {ReturnType<typeof setTimeout> | null} */
  let pollTimer = null;
  let refreshing = false;
  let refreshSeq = 0;
  let pendingRefresh = false;
  let busyAction = false;
  let closeRevision = 0;
  const markChanged = () => { closeRevision++; };
  const loadGuard = createRequestGuard(session);
  const listGuard = createRequestGuard(session);
  let localeRev = 0;

  // Render cache so polling patches the list and detail pane in place instead
  // of recreating surviving DOM nodes or dropping keyboard focus.
  let attachedWorkerID = "";
  /** @type {HTMLDivElement | null} */
  let headHost = null;
  /** @type {HTMLDivElement | null} */
  let headBarEl = null;
  /** @type {string | null} */
  let lastWorkerBarSig = null;
  /** @type {{el: HTMLElement, update: (w: WorkerInfo | null | undefined, s: WorkerSummary | null | undefined, opts?: {roleHintExpanded?: boolean, localeRev?: number, force?: boolean}) => boolean} | null} */
  let summaryUpdater = null;
  /** @type {import("../types/workers.d.ts").WorkerInteraction[]} */
  let interactions = [];

  const interactionsCtrl = createWorkersInteractionsController({
    interactionsEl,
    dialog,
    isVisible,
    desktop: Boolean(desktop),
    now,
    getBusyAction: () => busyAction,
    onDraftChange: markChanged,
    onDecide: payload => decideInteraction(payload),
  });

  function syncBusyControls() {
    if (refreshBtn) refreshBtn.disabled = busyAction || refreshing;
    if (includeClosedEl) includeClosedEl.disabled = busyAction;
    if (closeBtn) closeBtn.disabled = busyAction;
    list?.controls(selectedWorkerID, busyAction);
  }

  function setBusyAction(value) {
    busyAction = Boolean(value);
    markChanged();
    syncBusyControls();
    if (busyAction) clearPoll();
    else if (isVisible()) schedulePoll();
    interactionsCtrl.render();
    renderDetail();
    selection.paint();
  }

  const selection = workerSelection({
    post,
    confirm,
    locked: () => busyAction,
    lock: value => setBusyAction(value),
    onPendingChange: markChanged,
    active: () => Boolean(session()?.active),
    archived: ids => {
      listGuard.invalidate();
      const closedSet = new Set(ids);
      if (!includeClosedEl?.checked) {
        workers = workers.filter(w => !closedSet.has(w.worker_id));
      } else {
        workers = workers.map(w => closedSet.has(w.worker_id) ? {...w, state: "closed"} : w);
      }
      list?.render(workers);
    },
    settled: async () => {
      await refresh();
    },
  });

  const list = listEl && createWorkerList(listEl, {
    desktop: Boolean(desktop), selection,
    onSelect: id => { if (!busyAction) void selectWorker(id); },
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
    if (!isVisible() || busyAction) return;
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

  function applyInteractions(items) {
    interactions = Array.isArray(items) ? items : [];
    interactionsCtrl.setItems(interactions);
    interactionsCtrl.render();
    if (desktop) {
      desktop.setCount(interactions.length);
      list?.pending(interactions);
    }
  }

  async function decideInteraction(payload) {
    if (busyAction || interactionsCtrl.isGuarded() || !isVisible()) return;
    const scope = session();
    setBusyAction(true);
    interactionsCtrl.render(true);
    try {
      const res = await post("/api/workers/interactions/decide", payload);
      if (!scope?.active) return;
      applyInteractions(res.interactions ?? interactions.filter(item => item.request_id !== payload.request_id));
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
    list?.controls(selectedWorkerID, busyAction);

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

  async function displayWorkers(items, active, isPoll) {
    if (!active()) return;
    workers = Array.isArray(items) ? items : [];
    setStatus("");
    const next = workers.some(w => w.worker_id === selectedWorkerID) ? selectedWorkerID : workers[0]?.worker_id;
    list?.render(workers);
    await selectWorker(next || "", {isPoll});
  }

  async function refresh({isPoll = false} = {}) {
    const scope = session();
    if (!scope?.active || (desktop && !isVisible())) return;
    const seq = listGuard.next();
    const refToken = ++refreshSeq;
    refreshing = true;
    if (refreshBtn && !isPoll) {
      refreshBtn.disabled = true;
      refreshBtn.title = t("web.workers.loading");
    }
    try {
      const active = () => listGuard.isAlive(scope, seq);
      const includeClosed = Boolean(includeClosedEl?.checked);
      if (desktop) {
        const results = await Promise.allSettled([
          desktop.interactions(active).then(items => { if (active()) applyInteractions(items); }),
          desktop.list(includeClosed, active).then(items => displayWorkers(items, active, isPoll)),
        ]);
        for (const result of results) if (result.status === "rejected") throw result.reason;
      } else {
        const res = await api("/api/workers/list?include_closed=" + includeClosed);
        if (!active()) return;
        applyInteractions(res.interactions);
        await displayWorkers(res.items, active, isPoll);
      }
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
      if (pendingRefresh && isVisible() && scope?.active && !busyAction && !refreshing) {
        pendingRefresh = false;
        void refresh({isPoll: true});
      }
    }
  }

  async function refreshSelectedTurnAndList() {
    if (!isVisible() || busyAction) return;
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
    visible = false;
    timeline?.dispose();
    timeline = null;
    invalidateDetailCache();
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
    closeState: () => ({
      ...interactionsCtrl.closeState(),
      pending: busyAction || selection.hasPending(),
      revision: closeRevision,
    }),
    setVisible(value) {
      if (!desktop || visible === value) return;
      visible = value;
      interactionsCtrl.setVisible(visible);
      if (visible) {
        if (!busyAction) void refresh();
      } else {
        clearPoll();
        listGuard.invalidate();
        loadGuard.invalidate();
        refreshSeq++;
        refreshing = pendingRefresh = false;
      }
    },
    deactivate() {
      interactionsCtrl.stop();
      selection.leave();
    },
    refreshIfOpen: refreshSelectedTurnAndList,
    relocalize: () => {
      localeRev++;
      interactionsCtrl.invalidateLocale();
      timeline?.invalidateLocale();
      lastWorkerBarSig = null;
      selection.paint();
      if (!isVisible()) return;
      interactionsCtrl.render(true);
      list?.render(workers);
      list?.controls(selectedWorkerID, busyAction);
      renderDetail(true);
    },
  };
}
