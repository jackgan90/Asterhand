import {t, localizeError, hasKey} from "./i18n.mjs";
import {setText, setTone} from "./settings-feedback.mjs";
import {$} from "./ui.mjs";

function roleErrorText(error) {
  if (error?.messageKey && hasKey(error.messageKey)) {
    return localizeError(error);
  }
  return error?.message || t("web.settings.save_failed");
}

function isDriftStatus(sync) {
  const st = sync?.status || "";
  return st === "backend_changed" || st === "conflict" || st === "unparseable";
}

export function rolesSettings({api, post, patch, del, listen, session, refreshPeers}) {
  const pane = $("#roles-settings");
  if (!pane) return {open() {}, stop() {}, relocalize() {}};

  const dialog = $("#settings");
  const activeList = $("#roles-active-list");
  const archivedDetails = $("#roles-archived-details");
  const archivedSummary = $("#roles-archived-summary");
  const archivedList = $("#roles-archived-list");
  const newBtn = $("#roles-new-btn");
  const syncBanner = $("#roles-sync-banner");
  const syncText = $("#roles-sync-text");
  const syncAdoptBtn = $("#roles-sync-adopt");
  const syncKeepBtn = $("#roles-sync-keep");
  const form = $("#roles-form");
  const nameInput = $("#role-name");
  const descInput = $("#role-description");
  const personaInput = $("#role-persona");
  const modelSelect = $("#role-model-override");
  const createToolsRow = $("#role-create-tools-row");
  const createToolsCheck = $("#role-create-tools-enabled");
  const saveBtn = $("#role-save-btn");
  const advancedDetails = $("#role-advanced-details");
  const advancedSaveBtn = $("#role-advanced-save-btn");
  const statusEl = $("#role-status");
  const toolsSection = $("#role-tools-section");
  const toolsEnabledInput = $("#role-tools-enabled");
  const toolsStatusEl = $("#role-tools-status");
  const toolsTrustBox = $("#role-tools-trust");
  const toolsModeStandard = $("#role-tools-mode-standard");
  const toolsModeTurbo = $("#role-tools-mode-turbo");
  const toolsAllowedBox = $("#role-tools-allowed");
  const toolsAllowedList = $("#role-tools-allowed-list");
  const lifecycleSection = $("#role-lifecycle-section");
  const archiveBtn = $("#role-archive-btn");
  const unarchiveBtn = $("#role-unarchive-btn");
  const deleteBox = $("#role-delete-box");
  const deleteHint = $("#role-delete-hint");
  const deleteConfirmInput = $("#role-delete-confirm-input");
  const deleteBtn = $("#role-delete-btn");

  let generation = 0;
  let items = [];
  let models = [];
  let defaultModel = "";
  let toolsSupported = false;
  let selectedId = "default";
  let creating = false;
  let busy = false;
  let statusMsg = "";
  let statusTone = "";
  let toolsMsg = "";
  let toolsTone = "";
  let formBaseline = null;
  let deleteConfirmTarget = {role_id: "", revision: ""};
  const detailSeq = new Map();
  const bumpDetailSeq = (roleID) => {
    const next = (detailSeq.get(roleID) || 0) + 1;
    detailSeq.set(roleID, next);
    return next;
  };

  const currentRole = () => items.find((r) => r.role_id === selectedId) || null;
  const clearDeleteConfirm = () => {
    deleteConfirmTarget = {role_id: "", revision: ""};
    if (deleteConfirmInput) deleteConfirmInput.value = "";
  };
  const hasDuplicateArchivedName = (role) => {
    if (!role?.archived) return false;
    const target = (role.name || "").trim().toLocaleLowerCase();
    if (!target) return false;
    let count = 0;
    for (const item of items) {
      if (item.archived && (item.name || "").trim().toLocaleLowerCase() === target) count++;
    }
    return count > 1;
  };
  const archivedDisplayName = (role) => {
    const base = role?.name || role?.role_id || "";
    return hasDuplicateArchivedName(role) ? `${base} · ${String(role.role_id || "").slice(-6)}` : base;
  };

  function renderSidebar() {
    if (!activeList || !archivedList) return;
    const active = items.filter((r) => !r.archived);
    const archived = items.filter((r) => r.archived);
    const buildRows = (list, target) => {
      const nodes = list.map((role) => {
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
          clearDeleteConfirm();
          if (advancedDetails) advancedDetails.open = false;
          statusMsg = "";
          statusTone = "";
          toolsMsg = "";
          toolsTone = "";
          paint();
          void refreshRoleDetail(role.role_id, true);
        });
        li.append(btn);
        return li;
      });
      target.replaceChildren(...nodes);
    };
    buildRows(active, activeList);
    buildRows(archived, archivedList);
    if (archivedDetails) archivedDetails.hidden = archived.length === 0;
    if (archivedSummary) setText(archivedSummary, t("web.roles.archived_count", {count: String(archived.length)}));
  }

  function renderModelOptions(selectedValue) {
    if (!modelSelect) return;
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
    modelSelect.replaceChildren(...opts);
    modelSelect.value = selectedValue || "";
  }

  function renderSyncBanner(role) {
    if (!syncBanner || !syncText) return;
    const sync = !creating ? role?.metadata_sync : null;
    if (!sync || (sync.status !== "backend_changed" && sync.status !== "conflict" && sync.status !== "unparseable")) {
      syncBanner.hidden = true;
      return;
    }
    syncBanner.hidden = false;
    syncBanner.dataset.tone = sync.status === "unparseable" ? "error" : "warn";
    const hostName = role.name || role.role_id;
    const backendName = sync.observed_backend?.kind === "literal"
      ? (sync.observed_backend.value || "")
      : t("web.roles.sync_placeholder_value");
    if (sync.status === "unparseable") {
      setText(syncText, t("web.roles.sync_unparseable_hint"));
      if (syncAdoptBtn) syncAdoptBtn.hidden = true;
      if (syncKeepBtn) syncKeepBtn.hidden = true;
      return;
    }
    const key = sync.status === "conflict" ? "web.roles.sync_conflict_hint" : "web.roles.sync_backend_changed_hint";
    if (role.archived) {
      setText(syncText, `${t(key, {host: hostName, backend: backendName})} ${t("web.roles.sync_archived_hint")}`);
      if (syncAdoptBtn) syncAdoptBtn.hidden = true;
      if (syncKeepBtn) syncKeepBtn.hidden = true;
      return;
    }
    setText(syncText, t(key, {host: hostName, backend: backendName}));
    const canAdopt = sync.observed_backend?.kind === "literal" && Boolean(sync.observed_backend?.value);
    if (syncAdoptBtn) {
      syncAdoptBtn.hidden = !canAdopt;
      syncAdoptBtn.disabled = busy;
    }
    if (syncKeepBtn) {
      syncKeepBtn.hidden = false;
      syncKeepBtn.disabled = busy;
    }
  }

  function renderTools(role) {
    if (!toolsSection) return;
    if (creating || !role || role.archived) {
      toolsSection.hidden = true;
      return;
    }
    toolsSection.hidden = false;
    const ws = role.workspace_status;
    const supported = ws ? ws.supported === true : toolsSupported;
    const enabled = ws ? ws.authorized === true : role.effective_tools_enabled === true;
    const mode = (ws?.execution_mode || role.tools?.execution_mode) === "turbo" ? "turbo" : "standard";
    if (toolsEnabledInput) {
      toolsEnabledInput.checked = enabled;
      toolsEnabledInput.disabled = busy || !supported;
    }
    if (toolsTrustBox) {
      toolsTrustBox.hidden = !supported || !enabled;
    }
    if (toolsModeStandard) {
      toolsModeStandard.checked = mode === "standard";
      toolsModeStandard.disabled = busy || !supported || !enabled;
    }
    if (toolsModeTurbo) {
      toolsModeTurbo.checked = mode === "turbo";
      toolsModeTurbo.disabled = busy || !supported || !enabled;
    }
    if (toolsAllowedBox && toolsAllowedList) {
      const allowed = Array.isArray(ws?.allowed_items) ? ws.allowed_items : [];
      toolsAllowedBox.hidden = !enabled || allowed.length === 0;
      const nodes = allowed.map((item) => {
        const li = document.createElement("li");
        li.className = "tools-allowed-item";
        const span = document.createElement("span");
        span.textContent = t(item.kind === "folder" ? "web.settings.tools.allowed_folder" : "web.settings.tools.allowed_command", {label: item.label});
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "secondary";
        btn.disabled = busy;
        btn.textContent = t("web.settings.tools.remove_rule");
        btn.addEventListener("click", () => void updateRoleWorkspace(role.role_id, {remove_rule_id: item.id}));
        li.append(span, btn);
        return li;
      });
      toolsAllowedList.replaceChildren(...nodes);
    }
    setText(toolsStatusEl, toolsMsg || t(supported ? "web.roles.tools_hint" : "web.settings.tools.unsupported"));
    setTone(toolsStatusEl, toolsTone);
  }

  function renderLifecycle(role) {
    if (!lifecycleSection) return;
    if (creating || !role || role.default || role.role_id === "default") {
      lifecycleSection.hidden = true;
      return;
    }
    lifecycleSection.hidden = false;
    if (archiveBtn) {
      archiveBtn.hidden = role.archived;
      archiveBtn.disabled = busy;
    }
    if (unarchiveBtn) {
      unarchiveBtn.hidden = !role.archived;
      unarchiveBtn.disabled = busy;
    }
    if (deleteBox) {
      deleteBox.hidden = !role.archived;
      const targetRev = role.revision || "";
      if (deleteConfirmTarget.role_id && (deleteConfirmTarget.role_id !== role.role_id || deleteConfirmTarget.revision !== targetRev)) {
        clearDeleteConfirm();
      }
      if (deleteHint) {
        const exactName = role.name || role.role_id;
        if (hasDuplicateArchivedName(role)) {
          setText(deleteHint, t("web.roles.delete_confirm_hint_disambiguated", {
            name: exactName,
            short_id: String(role.role_id || "").slice(-6),
          }));
        } else {
          setText(deleteHint, t("web.roles.delete_confirm_hint", {name: exactName}));
        }
      }
      if (deleteConfirmInput) {
        deleteConfirmInput.disabled = busy;
        deleteConfirmInput.placeholder = role.name || role.role_id;
      }
      if (deleteBtn) {
        const bound = deleteConfirmTarget.role_id === role.role_id && deleteConfirmTarget.revision === targetRev;
        const match = bound && (deleteConfirmInput?.value || "").trim() === (role.name || "").trim();
        deleteBtn.disabled = busy || !match;
      }
    }
  }

  function populateFormValues() {
    const role = currentRole();
    if (creating) {
      formBaseline = null;
      if (nameInput) nameInput.value = "";
      if (descInput) descInput.value = "";
      if (personaInput) personaInput.value = "";
      renderModelOptions("");
      if (createToolsCheck) createToolsCheck.checked = true;
    } else if (role) {
      formBaseline = {
        role_id: role.role_id,
        revision: role.revision || "",
        name: (role.name || "").trim(),
        description: (role.description || "").trim(),
        persona: role.persona || "",
        model_override: role.model_override || "",
      };
      if (nameInput) nameInput.value = role.name || "";
      if (descInput) descInput.value = role.description || "";
      if (personaInput) personaInput.value = role.persona || "";
      renderModelOptions(role.model_override || "");
    }
  }

  function syncFormControls() {
    const role = currentRole();
    const readonly = !creating && Boolean(role?.archived);
    if (modelSelect && modelSelect.children?.[0]?.value === "") {
      const shortDefault = (defaultModel || "").replace(/^[^/]+\//, "");
      modelSelect.children[0].textContent = shortDefault
        ? t("web.roles.model_inherit_named", {model: shortDefault})
        : t("web.roles.model_inherit");
    }
    if (creating) {
      if (nameInput) nameInput.disabled = busy;
      if (descInput) descInput.disabled = busy;
      if (personaInput) personaInput.disabled = busy;
      if (modelSelect) modelSelect.disabled = busy;
      if (createToolsRow) createToolsRow.hidden = false;
      if (createToolsCheck) createToolsCheck.disabled = busy || !toolsSupported;
      if (saveBtn) { setText(saveBtn, t("web.roles.create_submit")); saveBtn.hidden = false; saveBtn.disabled = busy; }
      if (advancedSaveBtn) { setText(advancedSaveBtn, t("web.roles.create_submit")); advancedSaveBtn.hidden = false; advancedSaveBtn.disabled = busy; }
    } else if (role) {
      if (nameInput) nameInput.disabled = busy || readonly;
      if (descInput) descInput.disabled = busy || readonly;
      if (personaInput) personaInput.disabled = busy || readonly;
      if (modelSelect) modelSelect.disabled = busy || readonly;
      if (createToolsRow) createToolsRow.hidden = true;
      if (saveBtn) { setText(saveBtn, t("web.roles.save_button")); saveBtn.hidden = readonly; saveBtn.disabled = busy; }
      if (advancedSaveBtn) { setText(advancedSaveBtn, t("web.roles.save_button")); advancedSaveBtn.hidden = readonly; advancedSaveBtn.disabled = busy; }
    }
  }

  function paint({preserveForm = false} = {}) {
    renderSidebar();
    const role = currentRole();
    if (!preserveForm) populateFormValues();
    syncFormControls();
    renderSyncBanner(role);
    renderTools(role);
    renderLifecycle(role);
    setText(statusEl, statusMsg);
    setTone(statusEl, statusTone);
  }

  function upsertRole(updated) {
    const idx = items.findIndex((r) => r.role_id === updated.role_id);
    if (idx >= 0) items[idx] = updated;
    else items.push(updated);
  }

  function mergeRoleIntoForm(detail, {forceName = false} = {}) {
    if (!detail || creating || selectedId !== detail.role_id) return;
    if (!formBaseline || formBaseline.role_id !== detail.role_id) {
      populateFormValues();
      return;
    }
    const nameDirty = (nameInput?.value || "").trim() !== formBaseline.name;
    const descDirty = (descInput?.value || "").trim() !== formBaseline.description;
    const personaDirty = (personaInput?.value || "") !== formBaseline.persona;
    const modelDirty = (modelSelect?.value || "") !== formBaseline.model_override;
    const nextName = (detail.name || "").trim();
    const nextDesc = (detail.description || "").trim();
    const nextPersona = detail.persona || "";
    const nextModel = detail.model_override || "";
    const conflict =
      (nameDirty && !forceName && nextName !== formBaseline.name) ||
      (descDirty && nextDesc !== formBaseline.description) ||
      (personaDirty && nextPersona !== formBaseline.persona) ||
      (modelDirty && nextModel !== formBaseline.model_override);
    if (!nameDirty || forceName) {
      if (nameInput) nameInput.value = detail.name || "";
      formBaseline.name = nextName;
    }
    if (!descDirty) {
      if (descInput) descInput.value = nextDesc;
      formBaseline.description = nextDesc;
    }
    if (!personaDirty) {
      if (personaInput) personaInput.value = nextPersona;
      formBaseline.persona = nextPersona;
    }
    if (!modelDirty) {
      renderModelOptions(nextModel);
      formBaseline.model_override = nextModel;
    }
    if (!conflict) {
      formBaseline.revision = detail.revision || formBaseline.revision;
    }
  }

  async function refreshRoleDetail(roleID, checkSync = false) {
    const scope = session();
    const gen = generation;
    const seq = bumpDetailSeq(roleID);
    try {
      const detail = await (checkSync
        ? api(`/api/roles/${encodeURIComponent(roleID)}?check_sync=1`)
        : api(`/api/roles/${encodeURIComponent(roleID)}`));
      if (!scope?.active || gen !== generation || detailSeq.get(roleID) !== seq) return;
      upsertRole(detail);
      if (selectedId === roleID && !creating) {
        mergeRoleIntoForm(detail);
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
    const gen = ++generation;
    clearDeleteConfirm();
    if (advancedDetails) advancedDetails.open = false;
    statusMsg = "";
    statusTone = "";
    toolsMsg = "";
    toolsTone = "";
    try {
      const data = await api("/api/roles?include_archived=1");
      if (!scope?.active || gen !== generation) return;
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
      if (!scope?.active || gen !== generation) return;
      statusMsg = roleErrorText(error);
      statusTone = "error";
      paint();
    }
  }

  async function submitForm(event) {
    event.preventDefault();
    const scope = session();
    if (!scope?.active || busy) return;
    const name = (nameInput?.value || "").trim();
    if (!name) {
      statusMsg = t("web.roles.name_required");
      statusTone = "error";
      paint({preserveForm: true});
      return;
    }
    if (Array.from(name).length > 40) {
      statusMsg = hasKey("err.role.invalid_name") ? t("err.role.invalid_name") : t("web.settings.save_failed");
      statusTone = "error";
      paint({preserveForm: true});
      return;
    }
    const nextDesc = (descInput?.value || "").trim();
    if (Array.from(nextDesc).length > 200) {
      if (advancedDetails) advancedDetails.open = true;
      statusMsg = hasKey("err.role.invalid_description") ? t("err.role.invalid_description") : t("web.settings.save_failed");
      statusTone = "error";
      paint({preserveForm: true});
      return;
    }
    if (!creating) {
      const role = currentRole();
      if (!role) return;
      const base = formBaseline && formBaseline.role_id === role.role_id ? formBaseline : null;
      const nextPersona = personaInput?.value || "";
      const nextModel = modelSelect?.value || "";
      const changed = !base ||
        name !== base.name ||
        nextDesc !== base.description ||
        nextPersona !== base.persona ||
        nextModel !== base.model_override;
      if (!changed) {
        if (base && base.revision !== (role.revision || "")) {
          statusMsg = hasKey("err.role.revision_conflict") ? t("err.role.revision_conflict") : t("web.settings.save_failed");
          statusTone = "error";
        } else {
          statusMsg = t("web.roles.saved_notice");
          statusTone = "ok";
        }
        paint({preserveForm: true});
        return;
      }
    }
    busy = true;
    statusMsg = "";
    statusTone = "";
    paint({preserveForm: true});
    try {
      if (creating) {
        const created = await post("/api/roles", {
          name,
          description: nextDesc,
          persona: personaInput?.value || "",
          model_override: modelSelect?.value || "",
          tools_enabled: Boolean(createToolsCheck?.checked),
        });
        if (!scope?.active) return;
        creating = false;
        bumpDetailSeq(created.role_id);
        upsertRole(created);
        selectedId = created.role_id;
        statusMsg = t("web.roles.created_notice");
        statusTone = "ok";
      } else {
        const role = currentRole();
        if (!role) return;
        const base = formBaseline && formBaseline.role_id === role.role_id ? formBaseline : null;
        const nextPersona = personaInput?.value || "";
        const nextModel = modelSelect?.value || "";
        const payload = {
          expected_revision: base ? base.revision : role.revision,
        };
        if (!base || name !== base.name) payload.name = name;
        if (!base || nextDesc !== base.description) payload.description = nextDesc;
        if (!base || nextPersona !== base.persona) payload.persona = nextPersona;
        if (!base || nextModel !== base.model_override) payload.model_override = nextModel;
        const updated = await patch(`/api/roles/${encodeURIComponent(role.role_id)}`, payload);
        if (!scope?.active) return;
        bumpDetailSeq(updated.role_id);
        upsertRole(updated);
        statusMsg = t("web.roles.saved_notice");
        statusTone = "ok";
      }
      void Promise.resolve(refreshPeers?.({waitPeers: false})).catch(() => {});
      paint();
    } catch (error) {
      if (!scope?.active) return;
      statusMsg = roleErrorText(error);
      statusTone = "error";
      paint({preserveForm: true});
    } finally {
      busy = false;
      paint({preserveForm: true});
    }
  }

  async function updateRoleWorkspace(roleID, payload) {
    const scope = session();
    if (!scope?.active || busy) return;
    busy = true;
    toolsMsg = "";
    toolsTone = "";
    paint({preserveForm: true});
    try {
      const res = await post(`/api/roles/${encodeURIComponent(roleID)}/workspace/permission`, payload);
      if (!scope?.active) return;
      if (res?.role) {
        bumpDetailSeq(res.role.role_id);
        upsertRole(res.role);
        if (formBaseline && formBaseline.role_id === res.role.role_id) {
          const unchanged =
            (res.role.name || "").trim() === formBaseline.name &&
            (res.role.description || "").trim() === formBaseline.description &&
            (res.role.persona || "") === formBaseline.persona &&
            (res.role.model_override || "") === formBaseline.model_override;
          if (unchanged) {
            formBaseline.revision = res.role.revision || formBaseline.revision;
          } else {
            statusMsg = hasKey("err.role.revision_conflict") ? t("err.role.revision_conflict") : t("web.settings.save_failed");
            statusTone = "error";
          }
        }
      }
      toolsMsg = t("web.roles.tools_saved");
      toolsTone = "";
    } catch (error) {
      if (!scope?.active) return;
      toolsMsg = roleErrorText(error);
      toolsTone = "error";
      if (error?.code === "role_archived" || error?.messageKey === "err.conv.role_archived") {
        await refreshRoleDetail(roleID, true);
      }
    } finally {
      busy = false;
      paint({preserveForm: true});
    }
  }

  async function resolveSync(action) {
    const scope = session();
    const role = currentRole();
    const sync = role?.metadata_sync;
    if (!scope?.active || !role || !sync || busy) return;
    busy = true;
    statusMsg = "";
    statusTone = "";
    paint({preserveForm: true});
    try {
      const res = await post(`/api/roles/${encodeURIComponent(role.role_id)}/metadata-sync/resolve`, {
        action,
        expected_role_revision: role.revision,
        expected_source_hash: sync.observed_source_hash || "",
        expected_sync_revision: sync.sync_revision || "",
      });
      if (!scope?.active) return;
      if (res?.role) {
        bumpDetailSeq(res.role.role_id);
        upsertRole(res.role);
        mergeRoleIntoForm(res.role, {forceName: true});
      }
      statusMsg = t("web.roles.sync_resolved");
      statusTone = "ok";
      void Promise.resolve(refreshPeers?.({waitPeers: false})).catch(() => {});
      paint({preserveForm: true});
    } catch (error) {
      if (!scope?.active) return;
      statusMsg = roleErrorText(error);
      statusTone = "error";
      await refreshRoleDetail(role.role_id, true);
    } finally {
      busy = false;
      paint({preserveForm: true});
    }
  }

  async function setArchived(archived) {
    const scope = session();
    const role = currentRole();
    if (!scope?.active || !role || busy) return;
    busy = true;
    statusMsg = "";
    statusTone = "";
    paint({preserveForm: true});
    try {
      const updated = await (archived
        ? post(`/api/roles/${encodeURIComponent(role.role_id)}/archive`, {expected_revision: role.revision})
        : post(`/api/roles/${encodeURIComponent(role.role_id)}/unarchive`, {expected_revision: role.revision}));
      if (!scope?.active) return;
      bumpDetailSeq(updated.role_id);
      upsertRole(updated);
      clearDeleteConfirm();
      statusMsg = t(archived ? "web.roles.archived_notice" : "web.roles.unarchived_notice");
      statusTone = "ok";
      void Promise.resolve(refreshPeers?.({waitPeers: false})).catch(() => {});
      paint();
    } catch (error) {
      if (!scope?.active) return;
      statusMsg = roleErrorText(error);
      statusTone = "error";
      paint({preserveForm: true});
    } finally {
      busy = false;
      paint({preserveForm: true});
    }
  }

  async function hardDeleteRole() {
    const scope = session();
    const role = currentRole();
    if (!scope?.active || !role || !role.archived || busy) return;
    if (deleteConfirmTarget.role_id !== role.role_id || deleteConfirmTarget.revision !== (role.revision || "")) return;
    busy = true;
    statusMsg = "";
    statusTone = "";
    paint({preserveForm: true});
    try {
      await del(`/api/roles/${encodeURIComponent(role.role_id)}`, {
        expected_revision: role.revision,
        confirm_name: (deleteConfirmInput?.value || "").trim(),
      });
      if (!scope?.active) return;
      bumpDetailSeq(role.role_id);
      items = items.filter((r) => r.role_id !== role.role_id);
      selectedId = "default";
      clearDeleteConfirm();
      statusMsg = t("web.roles.deleted_notice");
      statusTone = "ok";
      void Promise.resolve(refreshPeers?.({waitPeers: false})).catch(() => {});
      paint();
    } catch (error) {
      if (!scope?.active) return;
      statusMsg = roleErrorText(error);
      statusTone = "error";
      paint({preserveForm: true});
    } finally {
      busy = false;
      paint({preserveForm: true});
    }
  }

  if (newBtn) {
    listen(newBtn, "click", () => {
      creating = true;
      clearDeleteConfirm();
      if (advancedDetails) advancedDetails.open = false;
      statusMsg = "";
      statusTone = "";
      toolsMsg = "";
      toolsTone = "";
      paint();
      nameInput?.focus?.();
    });
  }
  if (form) listen(form, "submit", (e) => void submitForm(e));
  if (syncAdoptBtn) listen(syncAdoptBtn, "click", () => void resolveSync("adopt_backend"));
  if (syncKeepBtn) listen(syncKeepBtn, "click", () => void resolveSync("keep_host"));
  if (toolsEnabledInput) {
    listen(toolsEnabledInput, "change", () => {
      const role = currentRole();
      if (!role) return;
      const rev = role.workspace_status?.policy_revision ?? role.tools?.revision ?? "";
      void updateRoleWorkspace(role.role_id, {enabled: Boolean(toolsEnabledInput.checked), expected_revision: rev});
    });
  }
  if (toolsModeStandard) {
    listen(toolsModeStandard, "change", () => {
      const role = currentRole();
      if (role && toolsModeStandard.checked) void updateRoleWorkspace(role.role_id, {execution_mode: "standard"});
    });
  }
  if (toolsModeTurbo) {
    listen(toolsModeTurbo, "change", () => {
      const role = currentRole();
      if (role && toolsModeTurbo.checked) void updateRoleWorkspace(role.role_id, {execution_mode: "turbo"});
    });
  }
  if (archiveBtn) listen(archiveBtn, "click", () => void setArchived(true));
  if (unarchiveBtn) listen(unarchiveBtn, "click", () => void setArchived(false));
  if (deleteConfirmInput) {
    listen(deleteConfirmInput, "input", () => {
      const role = currentRole();
      deleteConfirmTarget = role ? {role_id: role.role_id, revision: role.revision || ""} : {role_id: "", revision: ""};
      renderLifecycle(role);
    });
  }
  if (deleteBtn) listen(deleteBtn, "click", () => void hardDeleteRole());
  if (dialog) listen(dialog, "close", () => { generation++; creating = false; clearDeleteConfirm(); });

  return {
    open,
    stop() { generation++; creating = false; busy = false; clearDeleteConfirm(); },
    relocalize() { paint({preserveForm: true}); },
  };
}
