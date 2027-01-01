import {$, localizeError, node} from "./sharedweb/ui.mjs";
import {getLocale, t} from "./sharedweb/i18n.mjs";
import {createRequestGuard, createSerialQueue, settingsAttached} from "./settings-async.mjs";

const workerNames = {
  "codex": "Codex",
  "claude-code": "Claude Code",
  "antigravity": "Antigravity",
  "deepseek-harness": "DeepSeek Harness",
};

const desktopHostNames = {
  "codex": "Codex Desktop",
  "antigravity": "Antigravity",
  "claude-code": "Claude Desktop",
  "deepseek-harness": "DeepSeek Harness Desktop",
};

function desktopHostName(id) {
  return desktopHostNames[id] || workerNames[id] || id;
}

function workerConfirmation(listen) {
  const modal = /** @type {HTMLDialogElement} */ ($("#harness-confirm"));
  const cancelButton = /** @type {HTMLButtonElement} */ ($("#harness-confirm-cancel"));
  let pending;

  function paint() {
    if (!pending) return;
    /** @type {HTMLElement} */ ($("#harness-confirm-title")).textContent = t("web.harnesses.dev_confirm_title", {
      nodes: new Intl.ListFormat(getLocale()).format(pending.nodes),
      harness: workerNames[pending.id] || pending.id,
    });
  }

  function finish(approved) {
    if (!pending) return;
    const {resolve} = pending;
    pending = null;
    if (modal.open) modal.close();
    resolve(approved);
  }

  function ask(id, nodes) {
    return new Promise(resolve => {
      pending = {id, nodes, resolve};
      paint();
      modal.showModal();
      cancelButton.focus();
    });
  }

  const cancel = () => finish(false);
  listen(modal, "close", () => { if (!modal.open) cancel(); });
  listen(cancelButton, "click", cancel);
  listen($("#harness-confirm-enable"), "click", () => finish(true));
  return {ask, paint, cancel};
}

export function harnessesSettings({api, post, listen, session, notice}) {
  const confirmation = workerConfirmation(listen);
  const panelGuard = createRequestGuard(session);
  const loadGuard = createRequestGuard(session);
  const enqueueMutation = createSerialQueue();
  const settingsDialog = /** @type {HTMLDialogElement | null} */ ($("#settings"));
  const statusEl = $("#harnesses-status");
  const listEl = $("#harnesses-list");
  const turnsSection = $("#harnesses-turns-section");
  const turnsEl = $("#harnesses-turns-list");
  const refreshBtn = $("#harnesses-refresh");
  let state = null;
  let refreshing = false;
  let pendingRefresh = false;
  const pendingSwitches = new Map();
  const pendingIssues = new Set();
  const pendingPaths = new Set();
  const pendingTurns = new Set();
  const cardNodes = new Map();
  let lastTurnsSig = null;

  const setTextIfChanged = (el, text) => {
    if (el && el.textContent !== text) el.textContent = text;
  };

  function setStatus(key, isError = false) {
    if (!statusEl) return;
    setTextIfChanged(statusEl, key ? t(key) : "");
    if (isError) statusEl.dataset.tone = "error";
    else delete statusEl.dataset.tone;
  }

  function syncRefreshUI() {
    if (!refreshBtn) return;
    refreshBtn.setAttribute("aria-busy", String(refreshing));
    refreshBtn.title = t(refreshing ? "web.harnesses.loading" : "web.harnesses.refresh");
  }

  /**
   * @param {string} harnessID
   * @param {string} field
   * @param {string} labelKey
   * @param {boolean} reconcileMCP
   * @param {string} [extraClass]
   * @param {Record<string, string>} [labelArgs]
   */
  function createSwitchEntry(harnessID, field, labelKey, reconcileMCP, extraClass = "", labelArgs = undefined) {
    const cls = extraClass ? `harness-switch-row ${extraClass}` : "harness-switch-row";
    const row = node("label", null, cls);
    const span = node("span", t(labelKey, labelArgs));
    const input = document.createElement("input");
    input.type = "checkbox";
    input.name = field;
    input.className = "switch";
    input.addEventListener("change", () => {
      void toggleSwitch(harnessID, field, input.checked, reconcileMCP, input);
    });
    row.append(span, input);
    return {row, span, input, labelKey, labelArgs};
  }

  function noteKeyForHarness(h) {
    if (!h.capabilities?.supports_worker) return "web.harnesses.antigravity_caller_only";
    if (!h.capabilities?.caller_managed && !h.capabilities?.worker_managed) return "web.harnesses.deepseek_discovery_only";
    if (h.capabilities?.caller_managed && !h.capabilities?.worker_managed) return "web.harnesses.worker_coming_soon";
    return "";
  }

  function createHarnessCard(h) {
    const card = node("div", null, "harness-card");
    card.dataset.harness = h.id;
    const head = node("div", null, "harness-card-head");
    const titleWrap = node("div", null, "harness-title-wrap");
    const titleEl = node("strong", state.development ? workerNames[h.id] || h.id : h.id);
    const verEl = node("span", "", "harness-version");
    verEl.hidden = true;
    titleWrap.append(titleEl, verEl);
    const headRight = node("div", null, "harness-head-right");
    const badgeEl = node("span", "", "badge");
    const pathToggleBtn = node("button", t("web.harnesses.edit_path"), "quiet harness-path-btn");
    pathToggleBtn.type = "button";
    headRight.append(badgeEl, pathToggleBtn);
    head.append(titleWrap, headRight);
    card.append(head);

    const pathEl = node("small", "", "harness-path");
    pathEl.hidden = true;
    card.append(pathEl);

    const pathEditor = node("div", null, "harness-path-editor");
    pathEditor.hidden = true;
    const pathInput = document.createElement("input");
    pathInput.type = "text";
    pathInput.placeholder = t("web.harnesses.path_placeholder");
    const pathSaveBtn = node("button", t("web.harnesses.path_save"), "secondary");
    pathSaveBtn.type = "button";
    const pathClearBtn = node("button", t("web.harnesses.path_clear"), "quiet");
    pathClearBtn.type = "button";
    pathEditor.append(pathInput, pathSaveBtn, pathClearBtn);
    card.append(pathEditor);

    const switchesEl = node("div", null, "harness-switches");
    const switches = new Map();
    let panelHint = null;
    if (!state.development && h.capabilities?.caller_managed) {
      switches.set("general_tools_enabled", createSwitchEntry(h.id, "general_tools_enabled", "web.harnesses.switch_general", true));
      switches.set("collab_caller_enabled", createSwitchEntry(h.id, "collab_caller_enabled", "web.harnesses.switch_caller", true));
      if (typeof h.desktop_panel_enabled === "boolean") {
        const panel = createSwitchEntry(h.id, "desktop_panel_enabled", "web.harnesses.switch_desktop_panel", false, "", {host: desktopHostName(h.id)});
        panelHint = node("small", "", "harness-note");
        panelHint.id = `${h.id}-desktop-panel-hint`;
        panel.input.setAttribute("aria-describedby", panelHint.id);
        switches.set("desktop_panel_enabled", panel);
      }
    }
    if (h.capabilities?.worker_managed) {
      const workerLabel = state.development ? "web.harnesses.dev_worker" : "web.harnesses.switch_worker";
      switches.set("collab_worker_enabled", createSwitchEntry(h.id, "collab_worker_enabled", workerLabel, false));
      switches.set("allow_workspace_write", createSwitchEntry(h.id, "allow_workspace_write", "web.harnesses.switch_workspace_write", false, "harness-sub-switch"));
    }
    for (const sw of switches.values()) switchesEl.append(sw.row);
    if (switches.size > 0) card.append(switchesEl);
    if (panelHint) card.append(panelHint);

    const noteKey = noteKeyForHarness(h);
    let noteEl = null;
    if (noteKey) {
      noteEl = node("small", t(noteKey), "harness-note");
      card.append(noteEl);
    }

    const issueEl = node("div", null, "harness-issue");
    issueEl.hidden = true;
    const issueText = node("p", "");
    const issueBtn = node("button", "", "secondary");
    issueBtn.type = "button";
    issueEl.append(issueText, issueBtn);
    card.append(issueEl);

    const entry = {
      card,
      verEl,
      badgeEl,
      pathToggleBtn,
      pathEl,
      pathEditor,
      pathInput,
      pathSaveBtn,
      pathClearBtn,
      switches,
      panelHint,
      noteEl,
      noteKey,
      issueEl,
      issueText,
      issueBtn,
      issueConflict: false,
      editingPath: false,
    };

    pathToggleBtn.addEventListener("click", () => {
      entry.editingPath = !entry.editingPath;
      pathEditor.hidden = !entry.editingPath;
      if (entry.editingPath) {
        const cur = state?.harnesses?.find(x => x.id === h.id);
        pathInput.value = cur?.manual_path || "";
        pathInput.focus();
      }
    });
    pathSaveBtn.addEventListener("click", () => void saveManualPath(h.id, pathInput.value, entry));
    pathClearBtn.addEventListener("click", () => {
      pathInput.value = "";
      void saveManualPath(h.id, "", entry);
    });
    issueBtn.addEventListener("click", () => void reconcileHarnessIssue(h.id, entry.issueConflict));
    return entry;
  }

  function updateHarnessCard(entry, h) {
    setTextIfChanged(entry.badgeEl, t(h.detected ? "web.harnesses.detected" : "web.harnesses.not_detected"));
    if (h.detected) entry.badgeEl.dataset.tone = "ok";
    else delete entry.badgeEl.dataset.tone;

    const ver = h.version || "";
    setTextIfChanged(entry.verEl, ver);
    entry.verEl.hidden = !ver;

    setTextIfChanged(entry.pathToggleBtn, t("web.harnesses.edit_path"));
    entry.pathInput.placeholder = t("web.harnesses.path_placeholder");
    setTextIfChanged(entry.pathSaveBtn, t("web.harnesses.path_save"));
    setTextIfChanged(entry.pathClearBtn, t("web.harnesses.path_clear"));
    const pathBusy = pendingPaths.has(h.id);
    entry.pathSaveBtn.disabled = pathBusy;
    entry.pathClearBtn.disabled = pathBusy;

    const path = h.executable_path || h.manual_path || "";
    setTextIfChanged(entry.pathEl, path);
    entry.pathEl.hidden = !path;

    for (const [field, sw] of entry.switches.entries()) {
      setTextIfChanged(sw.span, t(sw.labelKey, sw.labelArgs));
      const key = `${h.id}:${field}`;
      if (!pendingSwitches.has(key)) {
        const nextChecked = Boolean(h[field]);
        if (sw.input.checked !== nextChecked) sw.input.checked = nextChecked;
      }
      if (field === "allow_workspace_write") {
        const workerSw = entry.switches.get("collab_worker_enabled");
        const workerOn = workerSw ? workerSw.input.checked : Boolean(h.collab_worker_enabled);
        sw.row.hidden = !workerOn;
      }
    }

    if (entry.noteEl && entry.noteKey) {
      setTextIfChanged(entry.noteEl, t(entry.noteKey));
    }

    const showIssue = !state.development && Boolean(h.capabilities?.caller_managed);
    const hasConflict = showIssue && h.mcp_observed === "conflict";
    const hasError = showIssue && (h.mcp_observed === "error" || Boolean(h.last_reconcile_error));
    const hasDrift = showIssue && (
      (h.mcp_desired && h.mcp_observed !== "registered")
      || (!h.mcp_desired && h.mcp_observed === "registered")
    );
    const needsRepair = hasConflict || hasError || hasDrift;
    if (entry.panelHint) {
      entry.panelHint.hidden = !h.desktop_panel_enabled;
      const readyHint = h.desktop_panel_review_supported === false
        ? "web.harnesses.desktop_panel_hint_no_review"
        : "web.harnesses.desktop_panel_hint";
      const hint = !h.collab_caller_enabled
        ? "web.harnesses.desktop_panel_needs_caller"
        : (needsRepair ? "web.harnesses.desktop_panel_needs_connection" : readyHint);
      setTextIfChanged(entry.panelHint, t(hint, {host: desktopHostName(h.id)}));
    }
    if (!needsRepair) {
      entry.issueEl.hidden = true;
      return;
    }
    entry.issueConflict = hasConflict;
    entry.issueEl.hidden = false;
    entry.issueEl.dataset.tone = hasConflict ? "warn" : "error";
    const msg = hasConflict
      ? t("web.harnesses.issue_conflict")
      : (h.last_reconcile_error || t("web.harnesses.issue_drift"));
    setTextIfChanged(entry.issueText, msg);
    setTextIfChanged(entry.issueBtn, t(hasConflict ? "web.harnesses.takeover_config" : "web.harnesses.retry_connect"));
    entry.issueBtn.disabled = pendingIssues.has(h.id);
  }

  function renderHarnesses() {
    if (!listEl) return;
    const items = Array.isArray(state?.harnesses) ? state.harnesses : [];
    const activeIDs = new Set(items.map(h => h.id));

    for (const [id, entry] of cardNodes.entries()) {
      if (!activeIDs.has(id)) {
        entry.card.remove();
        cardNodes.delete(id);
      }
    }

    for (const h of items) {
      let entry = cardNodes.get(h.id);
      if (!entry) {
        entry = createHarnessCard(h);
        cardNodes.set(h.id, entry);
        listEl.append(entry.card);
      }
      updateHarnessCard(entry, h);
    }
  }

  function renderTurns(force = false) {
    if (!turnsEl) return;
    const turns = Array.isArray(state?.active_turns) ? state.active_turns : [];
    if (turnsSection) turnsSection.hidden = turns.length === 0;
    const sig = JSON.stringify({turns, pending: [...pendingTurns]});
    if (!force && sig === lastTurnsSig) return;
    lastTurnsSig = sig;
    turnsEl.replaceChildren();
    if (!turns.length) return;
    for (const turn of turns) {
      const li = node("li", null, "harness-row");
      const info = node("div", null, "harness-row-meta");
      info.append(
        node("strong", `${turn.turn_id} · ${turn.harness_id} · ${turn.state}`),
        node("small", turn.progress || turn.error_message || turn.worker_id),
      );
      const btns = node("div", null, "actions");
      const isPending = pendingTurns.has(turn.turn_id);
      if (turn.state === "running" || turn.state === "prepared") {
        const stopBtn = node("button", t("web.harnesses.turn_stop"), "danger");
        stopBtn.type = "button";
        stopBtn.disabled = isPending;
        stopBtn.addEventListener("click", () => void mutateTurn("cancel", turn.turn_id));
        btns.append(stopBtn);
      }
      if (turn.state === "reconciliation_required") {
        const recBtn = node("button", t("web.harnesses.turn_reconcile"), "secondary");
        recBtn.type = "button";
        recBtn.disabled = isPending;
        recBtn.addEventListener("click", () => void mutateTurn("reconcile", turn.turn_id));
        const resBtn = node("button", t("web.harnesses.turn_resolve"), "secondary");
        resBtn.type = "button";
        resBtn.disabled = isPending;
        resBtn.addEventListener("click", () => void mutateTurn("resolve", turn.turn_id));
        btns.append(recBtn, resBtn);
      }
      li.append(info, btns);
      turnsEl.append(li);
    }
  }

  function paint(force = false) {
    syncRefreshUI();
    if (!state) return;
    setTextIfChanged($("#harnesses-lead"), t(state.development ? "web.harnesses.dev_lead" : "web.harnesses.lead"));
    confirmation.paint();
    renderHarnesses();
    renderTurns(force);
  }

  async function open() {
    const scope = session();
    const ver = loadGuard.next();
    const before = state;
    refreshing = true;
    syncRefreshUI();
    try {
      const latest = await api("/api/harnesses/status");
      if (!loadGuard.isAlive(scope, ver)) return;
      if (state !== before) return;
      state = latest;
      setStatus("");
      paint();
    } catch (err) {
      if (!loadGuard.isAlive(scope, ver) || state !== before) return;
      setStatus("web.harnesses.load_failed", true);
      notice?.(localizeError(err));
    } finally {
      if (loadGuard.isAlive(scope, ver)) {
        refreshing = false;
        syncRefreshUI();
      }
    }
  }

  // Keep one external refresh while a confirmation or a write is pending.
  // Revision conflicts still use open() directly to recheck consent.
  function refresh() {
    if (!session()?.active) return;
    pendingRefresh = closeState().pending;
    if (!pendingRefresh) return open();
  }

  function finishMutation(scope, harnessID = "") {
    if (!scope?.active) return;
    if (harnessID) {
      const updated = state?.harnesses?.find(h => h.id === harnessID);
      const entry = cardNodes.get(harnessID);
      if (updated && entry) updateHarnessCard(entry, updated);
    }
    renderTurns();
    if (pendingRefresh) void refresh();
  }

  async function enableWorker(payload, scope, generation) {
    const active = () => panelGuard.isAlive(scope, generation) && settingsAttached(settingsDialog);
    let confirmed = null;
    for (;;) {
      if (!active()) return;
      const target = state.harnesses.find(item => item.id === payload.harness_id);
      if (!target || target.collab_worker_enabled) return;
      const revision = state.revision;
      try {
        return await post("/api/harnesses/policy", {
          ...payload, expected_revision: revision, ...(confirmed && {confirmed_nodes: confirmed}),
        });
      } catch (err) {
        if (!active()) return;
        if (err.status === 409 && err.details?.code === "revision_conflict") {
          confirmed = null;
          await open();
          if (state.revision === revision) throw err;
          continue;
        }
        const nodes = err.details?.nodes;
        if (err.status !== 409 || err.details?.code !== "dev_worker_confirmation_required" ||
            !Array.isArray(nodes) || !nodes.length) throw err;
        if (!await confirmation.ask(payload.harness_id, nodes)) return;
        // A refreshed policy invalidates consent even if the peer list is identical.
        confirmed = state.revision === revision ? nodes : null;
      }
    }
  }

  function toggleSwitch(harnessID, field, value, reconcileMCP, input) {
    const scope = session();
    const generation = panelGuard.current();
    const key = `${harnessID}:${field}`;
    pendingSwitches.set(key, (pendingSwitches.get(key) || 0) + 1);
    const entryImmediate = cardNodes.get(harnessID);
    const devWorker = state.development && field === "collab_worker_enabled";
    if (devWorker) {
      input.disabled = true;
      input.checked = Boolean(state.harnesses.find(h => h.id === harnessID)?.collab_worker_enabled);
    }
    if (entryImmediate && field === "collab_worker_enabled") {
      const writeSw = entryImmediate.switches.get("allow_workspace_write");
      if (writeSw) writeSw.row.hidden = !input.checked;
    }
    return enqueueMutation(async () => {
      try {
        if (!scope?.active) return;
        const payload = {harness_id: harnessID, [field]: value};
        if (reconcileMCP) payload.reconcile_mcp = true;
        const latest = devWorker && value
          ? await enableWorker(payload, scope, generation)
          : await post("/api/harnesses/policy", payload);
        if (!scope.active || !latest) return;
        state = latest;
        setStatus("");
      } catch (err) {
        if (!scope?.active) return;
        const current = state?.harnesses?.find(h => h.id === harnessID);
        if (current && (pendingSwitches.get(key) || 0) <= 1) {
          input.checked = Boolean(current[field]);
        }
        notice?.(localizeError(err));
      } finally {
        if (devWorker) input.disabled = false;
        const remaining = (pendingSwitches.get(key) || 1) - 1;
        if (remaining <= 0) pendingSwitches.delete(key);
        else pendingSwitches.set(key, remaining);
        finishMutation(scope, harnessID);
      }
    });
  }

  function saveManualPath(harnessID, manualPath, entry) {
    const scope = session();
    pendingPaths.add(harnessID);
    entry.pathSaveBtn.disabled = true;
    entry.pathClearBtn.disabled = true;
    return enqueueMutation(async () => {
      try {
        if (!scope?.active) return;
        const latest = await post("/api/harnesses/policy", {
          harness_id: harnessID,
          manual_path: manualPath.trim(),
        });
        if (!scope?.active) return;
        state = latest;
        entry.editingPath = false;
        entry.pathEditor.hidden = true;
      } catch (err) {
        if (!scope?.active) return;
        notice?.(localizeError(err));
      } finally {
        pendingPaths.delete(harnessID);
        finishMutation(scope, harnessID);
      }
    });
  }

  function reconcileHarnessIssue(harnessID, takeOverConflict) {
    const scope = session();
    pendingIssues.add(harnessID);
    const entry = cardNodes.get(harnessID);
    if (entry) entry.issueBtn.disabled = true;
    return enqueueMutation(async () => {
      try {
        if (!scope?.active) return;
        const latest = await post("/api/harnesses/policy", {
          harness_id: harnessID,
          reconcile_mcp: true,
          take_over_conflict: takeOverConflict,
        });
        if (!scope?.active) return;
        state = latest;
      } catch (err) {
        if (!scope?.active) return;
        notice?.(localizeError(err));
      } finally {
        pendingIssues.delete(harnessID);
        finishMutation(scope, harnessID);
      }
    });
  }

  async function mutateTurn(action, turnID) {
    const scope = session();
    pendingTurns.add(turnID);
    renderTurns();
    try {
      const res = await post("/api/harnesses/turn-action", {action, turn_id: turnID});
      if (!scope?.active) return;
      if (state) state = {...state, active_turns: res.active_turns || []};
    } catch (err) {
      if (!scope?.active) return;
      notice?.(localizeError(err));
    } finally {
      pendingTurns.delete(turnID);
      finishMutation(scope);
    }
  }

  if (refreshBtn) {
    listen(refreshBtn, "click", () => { if (!refreshing) void open(); });
  }

  function stop() {
    panelGuard.invalidate();
    loadGuard.invalidate();
    pendingRefresh = false;
    refreshing = false;
    syncRefreshUI();
    confirmation.cancel();
  }

  function closeState() {
    const dirty = state?.harnesses?.some(h => {
      const entry = cardNodes.get(h.id);
      return entry?.editingPath && entry.pathInput.value.trim() !== (h.manual_path || "");
    });
    return {
      dirty: Boolean(dirty),
      pending: Boolean(pendingSwitches.size || pendingIssues.size || pendingPaths.size || pendingTurns.size),
    };
  }
  return {open, refresh, stop, closeState, relocalize: () => paint(true)};
}
