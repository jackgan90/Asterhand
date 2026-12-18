import {t, localizeError, hasKey} from "./i18n.mjs";
import {flashSaved, setText, setTone} from "./settings-feedback.mjs";
import {$} from "./ui.mjs";

function roleErrorText(error) {
  if (error?.messageKey && hasKey(error.messageKey)) return localizeError(error);
  return error?.message || t("web.settings.save_failed");
}

function isRoleConflict(error) {
  return error?.code === "revision_conflict" || error?.messageKey === "err.role.revision_conflict";
}

function isArchivedError(error) {
  return error?.code === "role_archived" || error?.messageKey === "err.conv.role_archived";
}

function isDriftStatus(sync) {
  const st = sync?.status || "";
  return st === "backend_changed" || st === "conflict" || st === "unparseable";
}

function hideSavedMark(el) {
  if (!el) return;
  el.classList?.remove("show");
  el.hidden = true;
}

function validateRoleNameText(trimmed) {
  if (!trimmed) return t("web.roles.name_required");
  if (Array.from(trimmed).length > 40) {
    return hasKey("err.role.invalid_name") ? t("err.role.invalid_name") : t("web.settings.save_failed");
  }
  return "";
}

function validateRoleDescText(trimmed) {
  if (Array.from(trimmed).length > 200) {
    return hasKey("err.role.invalid_description") ? t("err.role.invalid_description") : t("web.settings.save_failed");
  }
  return "";
}

export function rolesSettings({api, post, patch, del, listen, session, refreshPeers}) {
  const pane = $("#roles-settings");
  if (!pane) return {open() {}, stop() {}, relocalize() {}};

  const ui = {
    dialog: $("#settings"),
    activeList: $("#roles-active-list"),
    archivedDetails: $("#roles-archived-details"),
    archivedSummary: $("#roles-archived-summary"),
    archivedList: $("#roles-archived-list"),
    newBtn: $("#roles-new-btn"),
    syncBanner: $("#roles-sync-banner"),
    syncText: $("#roles-sync-text"),
    syncAdoptBtn: $("#roles-sync-adopt"),
    syncKeepBtn: $("#roles-sync-keep"),
    form: $("#roles-form"),
    nameInput: $("#role-name"),
    nameSaved: $("#role-name-saved"),
    nameStatus: $("#role-name-status"),
    modelSelect: $("#role-model-override"),
    modelSaved: $("#role-model-saved"),
    modelStatus: $("#role-model-status"),
    createToolsRow: $("#role-create-tools-row"),
    createToolsCheck: $("#role-create-tools-enabled"),
    createActions: $("#role-create-actions"),
    createSubmitBtn: $("#role-create-submit-btn"),
    createCancelBtn: $("#role-create-cancel-btn"),
    advancedDetails: $("#role-advanced-details"),
    descInput: $("#role-description"),
    personaInput: $("#role-persona"),
    advancedActions: $("#role-advanced-actions"),
    advancedSaveBtn: $("#role-advanced-save-btn"),
    advancedCancelBtn: $("#role-advanced-cancel-btn"),
    advancedSaved: $("#role-advanced-saved"),
    advancedStatus: $("#role-advanced-status"),
    status: $("#role-status"),
    toolsSection: $("#role-tools-section"),
    toolsEnabled: $("#role-tools-enabled"),
    toolsStatus: $("#role-tools-status"),
    toolsTrust: $("#role-tools-trust"),
    toolsModeStandard: $("#role-tools-mode-standard"),
    toolsModeTurbo: $("#role-tools-mode-turbo"),
    toolsAllowed: $("#role-tools-allowed"),
    toolsAllowedList: $("#role-tools-allowed-list"),
    lifecycleSection: $("#role-lifecycle-section"),
    archiveBtn: $("#role-archive-btn"),
    unarchiveBtn: $("#role-unarchive-btn"),
    deleteBox: $("#role-delete-box"),
    deleteHint: $("#role-delete-hint"),
    deleteConfirmInput: $("#role-delete-confirm-input"),
    deleteBtn: $("#role-delete-btn"),
  };

  let readGen = 0, writeGen = 0, items = [], models = [], defaultModel = "", toolsSupported = false;
  let selectedId = "default", creating = false, lifecycleBusy = false, toolsBusy = false;
  let nameSaving = false, inFlightName = null, advancedSaving = false;
  let nameEditSeq = 0, pendingName = null, nameRevertedByEscape = false, modelChangeSeq = 0;
  let writeChain = Promise.resolve(), formBaseline = null;
  let deleteConfirmTarget = {role_id: "", revision: ""};
  const detailSeq = new Map();
  const feedback = {
    status: {msg: "", tone: ""}, name: {msg: "", tone: ""}, model: {msg: "", tone: ""},
    advanced: {msg: "", tone: ""}, tools: {msg: "", tone: ""},
  };

  const enqueue = (fn) => { const next = writeChain.then(fn, fn); writeChain = next.catch(() => {}); return next; };
  const bumpDetailSeq = (roleID) => { const next = (detailSeq.get(roleID) || 0) + 1; detailSeq.set(roleID, next); return next; };
  const currentRole = () => items.find((r) => r.role_id === selectedId) || null;
  const clearDeleteConfirm = () => { deleteConfirmTarget = {role_id: "", revision: ""}; if (ui.deleteConfirmInput) ui.deleteConfirmInput.value = ""; };
  const setMsg = (key, msg = "", tone = "") => { feedback[key].msg = msg; feedback[key].tone = tone; };
  const clearMessages = () => {
    for (const k of Object.keys(feedback)) setMsg(k);
    hideSavedMark(ui.nameSaved); hideSavedMark(ui.modelSaved); hideSavedMark(ui.advancedSaved);
  };
  const paintMessages = () => {
    setText(ui.status, feedback.status.msg); setTone(ui.status, feedback.status.tone);
    setText(ui.nameStatus, feedback.name.msg); setTone(ui.nameStatus, feedback.name.tone);
    setText(ui.modelStatus, feedback.model.msg); setTone(ui.modelStatus, feedback.model.tone);
    setText(ui.advancedStatus, feedback.advanced.msg); setTone(ui.advancedStatus, feedback.advanced.tone);
  };
  const resetTransientEdits = () => {
    nameEditSeq++; modelChangeSeq++; pendingName = null; nameRevertedByEscape = false;
    clearDeleteConfirm();
    if (ui.advancedDetails) ui.advancedDetails.open = false;
    clearMessages();
  };
  const closeDialogState = () => {
    readGen++; creating = false; pendingName = null;
    clearDeleteConfirm();
  };
  const resetSession = () => {
    readGen++; writeGen++; creating = false; pendingName = null; inFlightName = null;
    nameSaving = false; advancedSaving = false; lifecycleBusy = false; toolsBusy = false;
    clearDeleteConfirm();
  };
  const hasDuplicateArchivedName = (role) => {
    if (!role?.archived) return false;
    const target = (role.name || "").trim().toLocaleLowerCase();
    if (!target) return false;
    return items.filter((i) => i.archived && (i.name || "").trim().toLocaleLowerCase() === target).length > 1;
  };
  const archivedDisplayName = (role) => {
    const base = role?.name || role?.role_id || "";
    return hasDuplicateArchivedName(role) ? `${base} · ${String(role.role_id || "").slice(-6)}` : base;
  };
  const isAdvancedDirty = () => {
    if (creating || !formBaseline || formBaseline.role_id !== selectedId) return false;
    return (ui.descInput?.value || "").trim() !== formBaseline.description ||
      (ui.personaInput?.value || "") !== formBaseline.persona;
  };
  const upsertRole = (updated) => {
    const idx = items.findIndex((r) => r.role_id === updated.role_id);
    if (idx >= 0) items[idx] = updated;
    else items.push(updated);
  };

  function renderSidebar() {
    if (!ui.activeList || !ui.archivedList) return;
    const active = items.filter((r) => !r.archived);
    const archived = items.filter((r) => r.archived);
    const buildRows = (list, target) => {
      target.replaceChildren(...list.map((role) => {
        const li = document.createElement("li");
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "roles-list-btn";
        btn.dataset.roleId = role.role_id;
        btn.setAttribute("aria-current", String(!creating && role.role_id === selectedId));
        const nameSpan = document.createElement("span");
        nameSpan.className = "roles-list-name";
        nameSpan.textContent = role.archived ? archivedDisplayName(role) : (role.name || role.role_id);
        const badges = document.createElement("span");
        badges.className = "roles-badges";
        if (role.default) {
          const b = document.createElement("span");
          b.className = "roles-badge";
          b.textContent = t("web.roles.badge_default");
          badges.append(b);
        }
        if (isDriftStatus(role.metadata_sync)) {
          const dot = document.createElement("span");
          dot.className = "roles-drift-dot";
          dot.title = t("web.roles.sync_drift_badge");
          badges.append(dot);
        }
        btn.append(nameSpan, badges);
        btn.addEventListener("click", () => {
          creating = false;
          selectedId = role.role_id;
          resetTransientEdits();
          paint();
          void refreshRoleDetail(role.role_id, true);
        });
        li.append(btn);
        return li;
      }));
    };
    buildRows(active, ui.activeList);
    buildRows(archived, ui.archivedList);
    if (ui.archivedDetails) ui.archivedDetails.hidden = archived.length === 0;
    if (ui.archivedSummary) setText(ui.archivedSummary, t("web.roles.archived_count", {count: String(archived.length)}));
  }

  function renderModelOptions(selectedValue) {
    if (!ui.modelSelect) return;
    const opts = [];
    const inheritOpt = document.createElement("option");
    inheritOpt.value = "";
    const shortDefault = (defaultModel || "").replace(/^[^/]+\//, "");
    inheritOpt.textContent = shortDefault
      ? t("web.roles.model_inherit_named", {model: shortDefault})
      : t("web.roles.model_inherit");
    opts.push(inheritOpt);
    for (const id of models) {
      const opt = document.createElement("option");
      opt.value = id;
      opt.textContent = id.replace(/^[^/]+\//, "");
      opts.push(opt);
    }
    if (selectedValue && !models.includes(selectedValue)) {
      const custom = document.createElement("option");
      custom.value = selectedValue;
      custom.textContent = selectedValue.replace(/^[^/]+\//, "");
      opts.push(custom);
    }
    ui.modelSelect.replaceChildren(...opts);
    ui.modelSelect.value = selectedValue || "";
  }

  function renderSyncBanner(role) {
    if (!ui.syncBanner || !ui.syncText) return;
    const sync = !creating ? role?.metadata_sync : null;
    if (!sync || !isDriftStatus(sync)) {
      ui.syncBanner.hidden = true;
      return;
    }
    ui.syncBanner.hidden = false;
    ui.syncBanner.dataset.tone = sync.status === "unparseable" ? "error" : "warn";
    const hostName = role.name || role.role_id;
    const backendName = sync.observed_backend?.kind === "literal"
      ? (sync.observed_backend.value || "")
      : t("web.roles.sync_placeholder_value");
    if (sync.status === "unparseable") {
      setText(ui.syncText, t("web.roles.sync_unparseable_hint"));
      if (ui.syncAdoptBtn) ui.syncAdoptBtn.hidden = true;
      if (ui.syncKeepBtn) ui.syncKeepBtn.hidden = true;
      return;
    }
    const key = sync.status === "conflict" ? "web.roles.sync_conflict_hint" : "web.roles.sync_backend_changed_hint";
    if (role.archived) {
      setText(ui.syncText, `${t(key, {host: hostName, backend: backendName})} ${t("web.roles.sync_archived_hint")}`);
      if (ui.syncAdoptBtn) ui.syncAdoptBtn.hidden = true;
      if (ui.syncKeepBtn) ui.syncKeepBtn.hidden = true;
      return;
    }
    setText(ui.syncText, t(key, {host: hostName, backend: backendName}));
    const canAdopt = sync.observed_backend?.kind === "literal" && Boolean(sync.observed_backend?.value);
    if (ui.syncAdoptBtn) { ui.syncAdoptBtn.hidden = !canAdopt; ui.syncAdoptBtn.disabled = lifecycleBusy; }
    if (ui.syncKeepBtn) { ui.syncKeepBtn.hidden = false; ui.syncKeepBtn.disabled = lifecycleBusy; }
  }

  function renderTools(role) {
    if (!ui.toolsSection) return;
    if (creating || !role || role.archived) {
      ui.toolsSection.hidden = true;
      return;
    }
    ui.toolsSection.hidden = false;
    ui.toolsSection.setAttribute("aria-busy", String(toolsBusy));
    const ws = role.workspace_status;
    const supported = ws ? ws.supported === true : toolsSupported;
    const enabled = ws ? ws.authorized === true : role.effective_tools_enabled === true;
    const mode = (ws?.execution_mode || role.tools?.execution_mode) === "turbo" ? "turbo" : "standard";
    if (ui.toolsEnabled) { ui.toolsEnabled.checked = enabled; ui.toolsEnabled.disabled = !supported; }
    if (ui.toolsTrust) ui.toolsTrust.hidden = !supported || !enabled;
    if (ui.toolsModeStandard) { ui.toolsModeStandard.checked = mode === "standard"; ui.toolsModeStandard.disabled = !supported || !enabled; }
    if (ui.toolsModeTurbo) { ui.toolsModeTurbo.checked = mode === "turbo"; ui.toolsModeTurbo.disabled = !supported || !enabled; }
    if (ui.toolsAllowed && ui.toolsAllowedList) {
      const allowed = Array.isArray(ws?.allowed_items) ? ws.allowed_items : [];
      ui.toolsAllowed.hidden = !enabled || allowed.length === 0;
      ui.toolsAllowedList.replaceChildren(...allowed.map((item) => {
        const li = document.createElement("li");
        li.className = "tools-allowed-item";
        const span = document.createElement("span");
        span.textContent = t(item.kind === "folder" ? "web.settings.tools.allowed_folder" : "web.settings.tools.allowed_command", {label: item.label});
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "secondary";
        btn.disabled = toolsBusy;
        btn.textContent = t("web.settings.tools.remove_rule");
        btn.addEventListener("click", () => void updateRoleWorkspace(role.role_id, {remove_rule_id: item.id}));
        li.append(span, btn);
        return li;
      }));
    }
    setText(ui.toolsStatus, feedback.tools.msg || t(supported ? "web.roles.tools_hint" : "web.settings.tools.unsupported"));
    setTone(ui.toolsStatus, feedback.tools.tone);
  }

  function renderLifecycle(role) {
    if (!ui.lifecycleSection) return;
    if (creating || !role || role.default || role.role_id === "default") {
      ui.lifecycleSection.hidden = true;
      return;
    }
    ui.lifecycleSection.hidden = false;
    if (ui.archiveBtn) { ui.archiveBtn.hidden = role.archived; ui.archiveBtn.disabled = lifecycleBusy; }
    if (ui.unarchiveBtn) { ui.unarchiveBtn.hidden = !role.archived; ui.unarchiveBtn.disabled = lifecycleBusy; }
    if (!ui.deleteBox) return;
    ui.deleteBox.hidden = !role.archived;
    const targetRev = role.revision || "";
    if (deleteConfirmTarget.role_id && (deleteConfirmTarget.role_id !== role.role_id || deleteConfirmTarget.revision !== targetRev)) {
      clearDeleteConfirm();
    }
    if (ui.deleteHint) {
      const exactName = role.name || role.role_id;
      setText(ui.deleteHint, hasDuplicateArchivedName(role)
        ? t("web.roles.delete_confirm_hint_disambiguated", {name: exactName, short_id: String(role.role_id || "").slice(-6)})
        : t("web.roles.delete_confirm_hint", {name: exactName}));
    }
    if (ui.deleteConfirmInput) {
      ui.deleteConfirmInput.disabled = lifecycleBusy;
      ui.deleteConfirmInput.placeholder = role.name || role.role_id;
    }
    if (ui.deleteBtn) {
      const bound = deleteConfirmTarget.role_id === role.role_id && deleteConfirmTarget.revision === targetRev;
      const match = bound && (ui.deleteConfirmInput?.value || "").trim() === (role.name || "").trim();
      ui.deleteBtn.disabled = lifecycleBusy || !match;
    }
  }

  function populateFormValues() {
    const role = currentRole();
    if (creating) {
      formBaseline = null;
      if (ui.nameInput) ui.nameInput.value = "";
      if (ui.descInput) ui.descInput.value = "";
      if (ui.personaInput) ui.personaInput.value = "";
      renderModelOptions("");
      if (ui.createToolsCheck) ui.createToolsCheck.checked = true;
    } else if (role) {
      formBaseline = {
        role_id: role.role_id,
        revision: role.revision || "",
        raw_name: role.name || "",
        name: (role.name || "").trim(),
        raw_description: role.description || "",
        description: (role.description || "").trim(),
        persona: role.persona || "",
        model_override: role.model_override || "",
      };
      if (ui.nameInput) ui.nameInput.value = role.name || "";
      if (ui.descInput) ui.descInput.value = role.description || "";
      if (ui.personaInput) ui.personaInput.value = role.persona || "";
      renderModelOptions(role.model_override || "");
    }
  }

  function syncAdvancedActions() {
    const role = currentRole();
    const show = !creating && Boolean(role) && !role.archived && isAdvancedDirty();
    if (ui.advancedActions) ui.advancedActions.hidden = !show;
    if (ui.advancedSaveBtn) { setText(ui.advancedSaveBtn, t("web.roles.save_button")); ui.advancedSaveBtn.disabled = advancedSaving || lifecycleBusy; }
    if (ui.advancedCancelBtn) { setText(ui.advancedCancelBtn, t("web.roles.cancel_button")); ui.advancedCancelBtn.disabled = advancedSaving || lifecycleBusy; }
  }

  function syncFormControls() {
    const role = currentRole();
    const readonly = !creating && Boolean(role?.archived);
    if (ui.modelSelect && ui.modelSelect.children?.[0]?.value === "") {
      const shortDefault = (defaultModel || "").replace(/^[^/]+\//, "");
      ui.modelSelect.children[0].textContent = shortDefault
        ? t("web.roles.model_inherit_named", {model: shortDefault})
        : t("web.roles.model_inherit");
    }
    const fieldDisabled = creating ? lifecycleBusy : readonly;
    if (ui.nameInput) ui.nameInput.disabled = fieldDisabled;
    if (ui.descInput) ui.descInput.disabled = fieldDisabled;
    if (ui.personaInput) ui.personaInput.disabled = fieldDisabled;
    if (ui.modelSelect) ui.modelSelect.disabled = fieldDisabled;
    if (ui.createToolsRow) ui.createToolsRow.hidden = !creating;
    if (ui.createToolsCheck) ui.createToolsCheck.disabled = lifecycleBusy || !toolsSupported;
    if (ui.createActions) ui.createActions.hidden = !creating;
    if (ui.createSubmitBtn) { setText(ui.createSubmitBtn, t("web.roles.create_submit")); ui.createSubmitBtn.disabled = lifecycleBusy; }
    if (ui.createCancelBtn) { setText(ui.createCancelBtn, t("web.roles.cancel_button")); ui.createCancelBtn.disabled = lifecycleBusy; }
    syncAdvancedActions();
  }

  function paint({preserveForm = false} = {}) {
    renderSidebar();
    const role = currentRole();
    if (!preserveForm) populateFormValues();
    syncFormControls();
    renderSyncBanner(role);
    renderTools(role);
    renderLifecycle(role);
    paintMessages();
  }

  function mergeRoleIntoForm(detail, {forceName = false, forceModel = false} = {}) {
    if (!detail || creating || selectedId !== detail.role_id) return;
    if (!formBaseline || formBaseline.role_id !== detail.role_id) {
      populateFormValues();
      return;
    }
    const nameDirty = (ui.nameInput?.value || "").trim() !== formBaseline.name;
    const descDirty = (ui.descInput?.value || "").trim() !== formBaseline.description;
    const personaDirty = (ui.personaInput?.value || "") !== formBaseline.persona;
    const modelDirty = (ui.modelSelect?.value || "") !== formBaseline.model_override;
    const nextName = (detail.name || "").trim();
    const nextDesc = (detail.description || "").trim();
    const nextPersona = detail.persona || "";
    const nextModel = detail.model_override || "";
    const conflict =
      (nameDirty && !forceName && nextName !== formBaseline.name) ||
      (descDirty && nextDesc !== formBaseline.description) ||
      (personaDirty && nextPersona !== formBaseline.persona) ||
      (modelDirty && !forceModel && nextModel !== formBaseline.model_override);
    if (!nameDirty || forceName) {
      if (ui.nameInput) ui.nameInput.value = detail.name || "";
      formBaseline.raw_name = detail.name || "";
      formBaseline.name = nextName;
    }
    if (!descDirty) {
      if (ui.descInput) ui.descInput.value = detail.description || "";
      formBaseline.raw_description = detail.description || "";
      formBaseline.description = nextDesc;
    }
    if (!personaDirty) {
      if (ui.personaInput) ui.personaInput.value = nextPersona;
      formBaseline.persona = nextPersona;
    }
    if (!modelDirty || forceModel) {
      renderModelOptions(nextModel);
      formBaseline.model_override = nextModel;
    }
    if (!conflict) formBaseline.revision = detail.revision || formBaseline.revision;
  }

  async function refreshRoleDetail(roleID, checkSync = false, mergeOpts = {}) {
    const scope = session();
    const gen = readGen;
    const seq = bumpDetailSeq(roleID);
    try {
      const detail = await (checkSync
        ? api(`/api/roles/${encodeURIComponent(roleID)}?check_sync=1`)
        : api(`/api/roles/${encodeURIComponent(roleID)}`));
      if (!scope?.active || gen !== readGen || detailSeq.get(roleID) !== seq) return;
      upsertRole(detail);
      if (selectedId === roleID && !creating) {
        mergeRoleIntoForm(detail, mergeOpts);
        paint({preserveForm: true});
      } else {
        renderSidebar();
      }
    } catch {
      // Keep cached list state on transient detail check errors.
    }
  }

  async function open() {
    const scope = session();
    const gen = ++readGen;
    resetTransientEdits();
    try {
      const data = await api("/api/roles?include_archived=1");
      if (!scope?.active || gen !== readGen) return;
      items = Array.isArray(data.items) ? data.items : [];
      models = Array.isArray(data.models) ? data.models : [];
      defaultModel = data.default_model || "";
      toolsSupported = Boolean(data.tools_supported);
      if (!creating && !items.some((r) => r.role_id === selectedId)) {
        selectedId = items[0]?.role_id || "default";
      }
      paint();
      if (!creating && selectedId) void refreshRoleDetail(selectedId, true);
    } catch (error) {
      if (!scope?.active || gen !== readGen) return;
      setMsg("status", roleErrorText(error), "error");
      paint();
    }
  }

  async function runQueuedPatch({roleID, wGen, rGen, capturedRev, buildPayload, onApplied}) {
    const scope = session();
    await enqueue(async () => {
      if (!scope?.active || wGen !== writeGen) return;
      const latestBase = rGen === readGen && formBaseline?.role_id === roleID ? formBaseline : null;
      const latestRole = items.find((r) => r.role_id === roleID);
      if (!latestRole || latestRole.archived) return;
      const body = buildPayload(latestBase, latestRole);
      if (!body) return;
      body.expected_revision = latestBase ? latestBase.revision : (capturedRev || latestRole.revision);
      const updated = await patch(`/api/roles/${encodeURIComponent(roleID)}`, body);
      if (!scope?.active || wGen !== writeGen) return;
      bumpDetailSeq(updated.role_id);
      upsertRole(updated);
      if (rGen === readGen) onApplied(updated);
      else if (ui.dialog?.open) void refreshRoleDetail(roleID, false);
      void Promise.resolve(refreshPeers?.({waitPeers: false})).catch(() => {});
    });
  }

  async function handleInstantFieldError({field, roleID, error, mergeKey, isLatest, rollback}) {
    if (creating || selectedId !== roleID) {
      setMsg("status", roleErrorText(error), "error");
      paintMessages();
      return;
    }
    if (isRoleConflict(error)) {
      setMsg(field, t("web.settings.conflict_reloaded"), "error");
      paintMessages();
      await refreshRoleDetail(roleID, true, {[mergeKey]: isLatest});
    } else if (isArchivedError(error)) {
      setMsg(field, roleErrorText(error), "error");
      paintMessages();
      await refreshRoleDetail(roleID, true, {[mergeKey]: true});
    } else {
      if (isLatest) rollback();
      setMsg(field, roleErrorText(error), "error");
      paintMessages();
    }
  }

  async function commitName(queued = null) {
    const scope = session();
    if (!scope?.active || (!queued && creating) || !ui.nameInput) return;
    const roleID = queued ? queued.roleID : selectedId;
    const role = items.find((r) => r.role_id === roleID);
    if (!role || role.archived) return;
    const raw = queued ? queued.raw : ui.nameInput.value;
    const seq = queued ? queued.seq : nameEditSeq;
    const capturedRev = queued ? queued.capturedRev : (formBaseline?.role_id === roleID ? formBaseline.revision : (role.revision || ""));
    if (nameSaving) {
      if (inFlightName?.roleID === roleID && inFlightName?.raw === raw) return;
      pendingName = {roleID, raw, seq, capturedRev};
      return;
    }
    const baseName = formBaseline?.role_id === roleID ? formBaseline.name : (role.name || "").trim();
    const baseRaw = formBaseline?.role_id === roleID ? formBaseline.raw_name : (role.name || "");
    const trimmed = raw.trim();
    const viewingThis = !creating && selectedId === roleID;
    const errText = validateRoleNameText(trimmed);
    if (errText) {
      if (!trimmed && viewingThis && nameEditSeq === seq) ui.nameInput.value = baseRaw;
      if (viewingThis) { setMsg("name", errText, "error"); paintMessages(); }
      return;
    }
    if (trimmed === baseName) {
      if (viewingThis && nameEditSeq === seq && ui.nameInput.value !== trimmed) ui.nameInput.value = trimmed;
      return;
    }
    const rGen = readGen;
    const wGen = writeGen;
    nameSaving = true;
    inFlightName = {roleID, raw};
    pendingName = null;
    if (viewingThis) { setMsg("name"); paintMessages(); }
    try {
      await runQueuedPatch({
        roleID, wGen, rGen, capturedRev,
        buildPayload: (latestBase) => (latestBase && trimmed === latestBase.name ? null : {name: trimmed}),
        onApplied: (updated) => {
          if (!creating && selectedId === roleID) {
            if (formBaseline?.role_id === roleID) {
              formBaseline.raw_name = updated.name || "";
              formBaseline.name = (updated.name || "").trim();
              formBaseline.revision = updated.revision || formBaseline.revision;
            }
            if (!pendingName && (nameEditSeq === seq || nameRevertedByEscape)) {
              nameRevertedByEscape = false;
              ui.nameInput.value = updated.name || "";
              flashSaved(ui.nameSaved);
            }
            renderSyncBanner(updated);
          }
          renderSidebar();
        },
      });
    } catch (error) {
      if (!scope?.active || rGen !== readGen) return;
      const hasNewer = Boolean(pendingName?.roleID === roleID) || (!creating && selectedId === roleID && nameEditSeq !== seq && !nameRevertedByEscape);
      await handleInstantFieldError({
        field: "name", roleID, error, mergeKey: "forceName", isLatest: !hasNewer,
        rollback: () => {
          nameRevertedByEscape = false;
          ui.nameInput.value = formBaseline?.role_id === roleID ? formBaseline.raw_name : baseRaw;
        },
      });
    } finally {
      nameSaving = false;
      inFlightName = null;
      if (pendingName && scope?.active && rGen === readGen) {
        const nextCommit = pendingName;
        pendingName = null;
        void commitName(nextCommit);
      }
    }
  }

  async function commitModelOverride() {
    const scope = session();
    const role = currentRole();
    if (!scope?.active || creating || !role || role.archived || !ui.modelSelect) return;
    const roleID = role.role_id;
    const nextModel = ui.modelSelect.value || "";
    const baseModel = formBaseline?.role_id === roleID ? formBaseline.model_override : (role.model_override || "");
    if (nextModel === baseModel) return;
    const rGen = readGen;
    const wGen = writeGen;
    const seq = ++modelChangeSeq;
    const capturedRev = formBaseline?.role_id === roleID ? formBaseline.revision : (role.revision || "");
    setMsg("model");
    paintMessages();
    try {
      await runQueuedPatch({
        roleID, wGen, rGen, capturedRev,
        buildPayload: (latestBase, latestRole) => {
          const cur = latestBase ? latestBase.model_override : (latestRole.model_override || "");
          return nextModel === cur ? null : {model_override: nextModel};
        },
        onApplied: (updated) => {
          if (!creating && selectedId === roleID) {
            if (formBaseline?.role_id === roleID) {
              formBaseline.model_override = updated.model_override || "";
              formBaseline.revision = updated.revision || formBaseline.revision;
            }
            if (modelChangeSeq === seq) {
              renderModelOptions(updated.model_override || "");
              flashSaved(ui.modelSaved);
            }
          }
        },
      });
    } catch (error) {
      if (!scope?.active || rGen !== readGen) return;
      await handleInstantFieldError({
        field: "model", roleID, error, mergeKey: "forceModel", isLatest: modelChangeSeq === seq,
        rollback: () => renderModelOptions(formBaseline?.role_id === roleID ? formBaseline.model_override : baseModel),
      });
    }
  }

  async function commitAdvanced() {
    const scope = session();
    const role = currentRole();
    if (!scope?.active || creating || !role || role.archived || advancedSaving) return;
    const nextDesc = (ui.descInput?.value || "").trim();
    const descErr = validateRoleDescText(nextDesc);
    if (descErr) {
      if (ui.advancedDetails) ui.advancedDetails.open = true;
      setMsg("advanced", descErr, "error");
      paintMessages();
      return;
    }
    const roleID = role.role_id;
    const base = formBaseline?.role_id === roleID ? formBaseline : null;
    const nextPersona = ui.personaInput?.value || "";
    const descChanged = !base || nextDesc !== base.description;
    const personaChanged = !base || nextPersona !== base.persona;
    if (!descChanged && !personaChanged) {
      if (base && base.revision !== (role.revision || "")) {
        setMsg("advanced", hasKey("err.role.revision_conflict") ? t("err.role.revision_conflict") : t("web.settings.save_failed"), "error");
      } else {
        setMsg("advanced");
        syncAdvancedActions();
      }
      paintMessages();
      return;
    }
    const rGen = readGen;
    const wGen = writeGen;
    const capturedRev = base ? base.revision : (role.revision || "");
    advancedSaving = true;
    setMsg("advanced");
    syncAdvancedActions();
    paintMessages();
    try {
      await runQueuedPatch({
        roleID, wGen, rGen, capturedRev,
        buildPayload: () => {
          const body = {};
          if (descChanged) body.description = nextDesc;
          if (personaChanged) body.persona = nextPersona;
          return body;
        },
        onApplied: (updated) => {
          if (!creating && selectedId === roleID) {
            const sameDesc = (ui.descInput?.value || "").trim() === nextDesc;
            const samePersona = (ui.personaInput?.value || "") === nextPersona;
            if (formBaseline?.role_id === roleID) {
              formBaseline.raw_description = updated.description || "";
              formBaseline.description = (updated.description || "").trim();
              formBaseline.persona = updated.persona || "";
              formBaseline.revision = updated.revision || formBaseline.revision;
            }
            if (sameDesc && ui.descInput) ui.descInput.value = updated.description || "";
            if (samePersona && ui.personaInput) ui.personaInput.value = updated.persona || "";
            flashSaved(ui.advancedSaved);
          }
        },
      });
    } catch (error) {
      if (!scope?.active || rGen !== readGen) return;
      if (!creating && selectedId === roleID) {
        setMsg("advanced", roleErrorText(error), "error");
        if (isArchivedError(error) || isRoleConflict(error)) await refreshRoleDetail(roleID, true);
      }
    } finally {
      advancedSaving = false;
      if (rGen === readGen) { syncAdvancedActions(); paintMessages(); }
    }
  }

  function cancelAdvanced() {
    if (creating || advancedSaving || !formBaseline || formBaseline.role_id !== selectedId) return;
    if (ui.descInput) ui.descInput.value = formBaseline.raw_description;
    if (ui.personaInput) ui.personaInput.value = formBaseline.persona;
    setMsg("advanced");
    syncAdvancedActions();
    paintMessages();
  }

  async function runLifecycleAction(work, {onError} = {}) {
    const scope = session();
    if (!scope?.active || lifecycleBusy) return;
    const rGen = readGen;
    const wGen = writeGen;
    lifecycleBusy = true;
    setMsg("status");
    paint({preserveForm: true});
    try {
      await enqueue(async () => {
        if (!scope?.active || wGen !== writeGen) return;
        await work(scope, rGen, wGen);
      });
    } catch (error) {
      if (!scope?.active || rGen !== readGen) return;
      setMsg("status", roleErrorText(error), "error");
      if (onError) await onError(error);
    } finally {
      lifecycleBusy = false;
      if (rGen === readGen) paint({preserveForm: true});
    }
  }

  async function submitCreate() {
    if (!creating || lifecycleBusy) return;
    const name = (ui.nameInput?.value || "").trim();
    const nextDesc = (ui.descInput?.value || "").trim();
    setMsg("name"); setMsg("advanced"); setMsg("status");
    const nameErr = validateRoleNameText(name);
    if (nameErr) { setMsg("name", nameErr, "error"); paintMessages(); return; }
    const descErr = validateRoleDescText(nextDesc);
    if (descErr) {
      if (ui.advancedDetails) ui.advancedDetails.open = true;
      setMsg("advanced", descErr, "error");
      paintMessages();
      return;
    }
    const payload = {
      name,
      description: nextDesc,
      persona: ui.personaInput?.value || "",
      model_override: ui.modelSelect?.value || "",
      tools_enabled: Boolean(ui.createToolsCheck?.checked),
    };
    await runLifecycleAction(async (scope, rGen, wGen) => {
      if (!creating || rGen !== readGen) return;
      const created = await post("/api/roles", payload);
      if (!scope?.active || wGen !== writeGen) return;
      creating = false;
      bumpDetailSeq(created.role_id);
      upsertRole(created);
      selectedId = created.role_id;
      void Promise.resolve(refreshPeers?.({waitPeers: false})).catch(() => {});
      if (rGen === readGen) {
        resetTransientEdits();
        setMsg("status", t("web.roles.created_notice"), "ok");
        paint();
      }
    });
  }

  async function updateRoleWorkspace(roleID, payload) {
    const scope = session();
    if (!scope?.active) return;
    const rGen = readGen;
    const wGen = writeGen;
    toolsBusy = true;
    setMsg("tools");
    renderTools(currentRole());
    try {
      await enqueue(async () => {
        if (!scope?.active || wGen !== writeGen) return;
        const reqPayload = {...payload};
        if ("enabled" in reqPayload) {
          const latest = items.find((r) => r.role_id === roleID);
          if (latest) {
            reqPayload.expected_revision = latest.workspace_status?.policy_revision ?? latest.tools?.revision ?? reqPayload.expected_revision ?? "";
          }
        }
        const res = await post(`/api/roles/${encodeURIComponent(roleID)}/workspace/permission`, reqPayload);
        if (!scope?.active || wGen !== writeGen) return;
        if (res?.role) {
          bumpDetailSeq(res.role.role_id);
          upsertRole(res.role);
          if (rGen === readGen && formBaseline && formBaseline.role_id === res.role.role_id) {
            const unchanged =
              (res.role.name || "").trim() === formBaseline.name &&
              (res.role.description || "").trim() === formBaseline.description &&
              (res.role.persona || "") === formBaseline.persona &&
              (res.role.model_override || "") === formBaseline.model_override;
            if (unchanged) formBaseline.revision = res.role.revision || formBaseline.revision;
            else setMsg("status", hasKey("err.role.revision_conflict") ? t("err.role.revision_conflict") : t("web.settings.save_failed"), "error");
          }
        }
        if (rGen === readGen) setMsg("tools", t("web.roles.tools_saved"));
      });
    } catch (error) {
      if (!scope?.active || rGen !== readGen) return;
      setMsg("tools", roleErrorText(error), "error");
      if (isArchivedError(error)) await refreshRoleDetail(roleID, true);
    } finally {
      toolsBusy = false;
      if (rGen === readGen) paint({preserveForm: true});
    }
  }

  async function resolveSync(action) {
    const role = currentRole();
    const sync = role?.metadata_sync;
    if (!role || !sync) return;
    await runLifecycleAction(async (scope, rGen, wGen) => {
      const res = await post(`/api/roles/${encodeURIComponent(role.role_id)}/metadata-sync/resolve`, {
        action,
        expected_role_revision: role.revision,
        expected_source_hash: sync.observed_source_hash || "",
        expected_sync_revision: sync.sync_revision || "",
      });
      if (!scope?.active || wGen !== writeGen) return;
      if (res?.role) {
        bumpDetailSeq(res.role.role_id);
        upsertRole(res.role);
        if (rGen === readGen) mergeRoleIntoForm(res.role, {forceName: true});
      }
      if (rGen === readGen) setMsg("status", t("web.roles.sync_resolved"), "ok");
      void Promise.resolve(refreshPeers?.({waitPeers: false})).catch(() => {});
    }, {onError: () => refreshRoleDetail(role.role_id, true)});
  }

  async function setArchived(archived) {
    const role = currentRole();
    if (!role) return;
    await runLifecycleAction(async (scope, rGen, wGen) => {
      const latest = items.find((r) => r.role_id === role.role_id) || role;
      const updated = await (archived
        ? post(`/api/roles/${encodeURIComponent(role.role_id)}/archive`, {expected_revision: latest.revision})
        : post(`/api/roles/${encodeURIComponent(role.role_id)}/unarchive`, {expected_revision: latest.revision}));
      if (!scope?.active || wGen !== writeGen) return;
      bumpDetailSeq(updated.role_id);
      upsertRole(updated);
      void Promise.resolve(refreshPeers?.({waitPeers: false})).catch(() => {});
      if (rGen === readGen) {
        resetTransientEdits();
        setMsg("status", t(archived ? "web.roles.archived_notice" : "web.roles.unarchived_notice"), "ok");
        paint();
      }
    });
  }

  async function hardDeleteRole() {
    const role = currentRole();
    if (!role || !role.archived) return;
    if (deleteConfirmTarget.role_id !== role.role_id || deleteConfirmTarget.revision !== (role.revision || "")) return;
    const confirmName = (ui.deleteConfirmInput?.value || "").trim();
    await runLifecycleAction(async (scope, rGen, wGen) => {
      await del(`/api/roles/${encodeURIComponent(role.role_id)}`, {
        expected_revision: role.revision,
        confirm_name: confirmName,
      });
      if (!scope?.active || wGen !== writeGen) return;
      bumpDetailSeq(role.role_id);
      items = items.filter((r) => r.role_id !== role.role_id);
      selectedId = "default";
      void Promise.resolve(refreshPeers?.({waitPeers: false})).catch(() => {});
      if (rGen === readGen) {
        resetTransientEdits();
        setMsg("status", t("web.roles.deleted_notice"), "ok");
        paint();
      }
    });
  }

  const on = (el, ev, fn) => { if (el) listen(el, ev, fn); };
  on(ui.newBtn, "click", () => {
    creating = true;
    resetTransientEdits();
    paint();
    ui.nameInput?.focus?.();
  });
  on(ui.createCancelBtn, "click", () => {
    if (!creating || lifecycleBusy) return;
    creating = false;
    resetTransientEdits();
    paint();
  });
  on(ui.form, "submit", (e) => {
    e.preventDefault();
    if (creating) void submitCreate();
    else void commitAdvanced();
  });
  on(ui.nameInput, "input", () => {
    nameEditSeq++;
    nameRevertedByEscape = false;
    if (feedback.name.msg) { setMsg("name"); paintMessages(); }
  });
  on(ui.nameInput, "blur", () => { if (!creating) void commitName(); });
  on(ui.nameInput, "keydown", (event) => {
    if (creating || event.isComposing || event.keyCode === 229) return;
    if (event.key === "Enter") { event.preventDefault(); void commitName(); return; }
    const baseRaw = formBaseline?.role_id === selectedId ? formBaseline.raw_name : (currentRole()?.name || "");
    if (event.key === "Escape" && (ui.nameInput.value !== baseRaw || pendingName || nameSaving || feedback.name.msg)) {
      event.preventDefault();
      event.stopPropagation();
      nameEditSeq++;
      nameRevertedByEscape = true;
      pendingName = null;
      ui.nameInput.value = baseRaw;
      setMsg("name");
      paintMessages();
    }
  });
  on(ui.modelSelect, "change", () => { if (!creating) void commitModelOverride(); });
  for (const field of [ui.descInput, ui.personaInput]) {
    on(field, "input", () => {
      if (feedback.advanced.msg) { setMsg("advanced"); paintMessages(); }
      if (!creating) syncAdvancedActions();
    });
  }
  on(ui.advancedSaveBtn, "click", () => void commitAdvanced());
  on(ui.advancedCancelBtn, "click", () => cancelAdvanced());
  on(ui.syncAdoptBtn, "click", () => void resolveSync("adopt_backend"));
  on(ui.syncKeepBtn, "click", () => void resolveSync("keep_host"));
  on(ui.toolsEnabled, "change", () => {
    const role = currentRole();
    if (!role) return;
    const rev = role.workspace_status?.policy_revision ?? role.tools?.revision ?? "";
    void updateRoleWorkspace(role.role_id, {enabled: Boolean(ui.toolsEnabled.checked), expected_revision: rev});
  });
  on(ui.toolsModeStandard, "change", () => {
    const role = currentRole();
    if (role && ui.toolsModeStandard.checked) void updateRoleWorkspace(role.role_id, {execution_mode: "standard"});
  });
  on(ui.toolsModeTurbo, "change", () => {
    const role = currentRole();
    if (role && ui.toolsModeTurbo.checked) void updateRoleWorkspace(role.role_id, {execution_mode: "turbo"});
  });
  on(ui.archiveBtn, "click", () => void setArchived(true));
  on(ui.unarchiveBtn, "click", () => void setArchived(false));
  on(ui.deleteConfirmInput, "input", () => {
    const role = currentRole();
    deleteConfirmTarget = role ? {role_id: role.role_id, revision: role.revision || ""} : {role_id: "", revision: ""};
    renderLifecycle(role);
  });
  on(ui.deleteBtn, "click", () => void hardDeleteRole());
  on(ui.dialog, "close", closeDialogState);

  return {
    open,
    stop: resetSession,
    relocalize() { paint({preserveForm: true}); },
  };
}
