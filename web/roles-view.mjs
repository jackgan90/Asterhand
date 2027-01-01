import {createListReconciler} from "./sharedassets/list-reconciler.mjs";
import {t} from "./sharedweb/i18n.mjs";
import {clearSavedFlash, setText, setTone} from "./settings-feedback.mjs";
import {
  archivedDisplayName,
  computeRoleMerge,
  createFormBaseline,
  formatInheritModelLabel,
  hasDuplicateArchivedName,
  isDriftStatus,
  shortModelLabel,
} from "./roles-form-state.mjs";

export function hideSavedMark(el) {
  clearSavedFlash(el);
}

// Preserve the focused sidebar button while a locale or role detail changes.
// Clicks use the latest object for the row, including its current revision.
function roleRows(list, state, onSelectRole) {
  const buttons = new WeakMap();
  return createListReconciler(list, {
    key: role => role.role_id,
    create() {
      const li = document.createElement("li");
      const button = document.createElement("button");
      button.type = "button";
      button.className = "roles-list-btn";
      const name = document.createElement("span");
      name.className = "roles-list-name";
      const badges = document.createElement("span");
      badges.className = "roles-badges";
      const primary = document.createElement("span");
      primary.className = "roles-badge";
      const drift = document.createElement("span");
      drift.className = "roles-drift-dot";
      badges.append(primary, drift);
      button.append(name, badges);
      li.append(button);
      const row = {button, name, primary, drift, role: null};
      buttons.set(li, row);
      button.addEventListener("click", () => onSelectRole(row.role));
      return li;
    },
    update(li, role) {
      const row = buttons.get(li);
      row.role = role;
      row.button.dataset.roleId = role.role_id;
      row.button.setAttribute("aria-current", String(!state.creating && role.role_id === state.selectedId));
      setText(row.name, role.archived ? archivedDisplayName(state.items, role) : (role.name || role.role_id));
      row.primary.hidden = !role.default;
      setText(row.primary, role.default ? t("web.roles.badge_default") : "");
      row.drift.hidden = !isDriftStatus(role.metadata_sync);
      row.drift.title = t("web.roles.sync_drift_badge");
    },
  });
}

export function createRolesView({
  ui, state, feedback, currentRole, isAdvancedDirty, clearDeleteConfirm,
  onSelectRole, onRemoveToolRule,
}) {
  function paintMessages() {
    setText(ui.status, feedback.status.msg); setTone(ui.status, feedback.status.tone);
    setText(ui.nameStatus, feedback.name.msg); setTone(ui.nameStatus, feedback.name.tone);
    setText(ui.modelStatus, feedback.model.msg); setTone(ui.modelStatus, feedback.model.tone);
    setText(ui.advancedStatus, feedback.advanced.msg); setTone(ui.advancedStatus, feedback.advanced.tone);
  }

  const activeRows = roleRows(ui.activeList, state, onSelectRole);
  const archivedRows = roleRows(ui.archivedList, state, onSelectRole);

  function renderSidebar() {
    if (!ui.activeList || !ui.archivedList) return;
    const active = state.items.filter((r) => !r.archived);
    const archived = state.items.filter((r) => r.archived);
    activeRows(active);
    archivedRows(archived);
    if (ui.archivedDetails) ui.archivedDetails.hidden = archived.length === 0;
    if (ui.archivedSummary) setText(ui.archivedSummary, t("web.roles.archived_count", {count: String(archived.length)}));
  }

  function renderModelOptions(selectedValue) {
    if (!ui.modelSelect) return;
    const opts = [];
    const inheritOpt = document.createElement("option");
    inheritOpt.value = "";
    inheritOpt.textContent = formatInheritModelLabel(state.defaultModel);
    opts.push(inheritOpt);
    for (const id of state.models) {
      const opt = document.createElement("option");
      opt.value = id;
      opt.textContent = shortModelLabel(id);
      opts.push(opt);
    }
    if (selectedValue && !state.models.includes(selectedValue)) {
      const custom = document.createElement("option");
      custom.value = selectedValue;
      custom.textContent = shortModelLabel(selectedValue);
      opts.push(custom);
    }
    ui.modelSelect.replaceChildren(...opts);
    ui.modelSelect.value = selectedValue || "";
  }

  function renderSyncBanner(role) {
    if (!ui.syncBanner || !ui.syncText) return;
    const sync = !state.creating ? role?.metadata_sync : null;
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
    if (ui.syncAdoptBtn) { ui.syncAdoptBtn.hidden = !canAdopt; ui.syncAdoptBtn.disabled = state.lifecycleBusy; }
    if (ui.syncKeepBtn) { ui.syncKeepBtn.hidden = false; ui.syncKeepBtn.disabled = state.lifecycleBusy; }
  }

  function renderTools(role) {
    if (!ui.toolsSection) return;
    if (state.creating || !role || role.archived) {
      ui.toolsSection.hidden = true;
      return;
    }
    ui.toolsSection.hidden = false;
    ui.toolsSection.setAttribute("aria-busy", String(state.toolsBusy));
    const ws = role.workspace_status;
    const supported = ws ? ws.supported === true : state.toolsSupported;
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
        btn.disabled = state.toolsBusy;
        btn.textContent = t("web.settings.tools.remove_rule");
        btn.addEventListener("click", () => onRemoveToolRule(role.role_id, item.id));
        li.append(span, btn);
        return li;
      }));
    }
    setText(ui.toolsStatus, feedback.tools.msg || t(supported ? "web.roles.tools_hint" : "web.settings.tools.unsupported"));
    setTone(ui.toolsStatus, feedback.tools.tone);
  }

  function renderLifecycle(role) {
    if (!ui.lifecycleSection) return;
    if (state.creating || !role || role.default || role.role_id === "default") {
      ui.lifecycleSection.hidden = true;
      return;
    }
    ui.lifecycleSection.hidden = false;
    if (ui.archiveBtn) { ui.archiveBtn.hidden = role.archived; ui.archiveBtn.disabled = state.lifecycleBusy; }
    if (ui.unarchiveBtn) { ui.unarchiveBtn.hidden = !role.archived; ui.unarchiveBtn.disabled = state.lifecycleBusy; }
    if (!ui.deleteBox) return;
    ui.deleteBox.hidden = !role.archived;
    const targetRev = role.revision || "";
    if (state.deleteConfirmTarget.role_id && (state.deleteConfirmTarget.role_id !== role.role_id || state.deleteConfirmTarget.revision !== targetRev)) {
      clearDeleteConfirm();
    }
    if (ui.deleteHint) {
      const exactName = role.name || role.role_id;
      setText(ui.deleteHint, hasDuplicateArchivedName(state.items, role)
        ? t("web.roles.delete_confirm_hint_disambiguated", {name: exactName, short_id: String(role.role_id || "").slice(-6)})
        : t("web.roles.delete_confirm_hint", {name: exactName}));
    }
    if (ui.deleteConfirmInput) {
      ui.deleteConfirmInput.disabled = state.lifecycleBusy;
      ui.deleteConfirmInput.placeholder = role.name || role.role_id;
    }
    if (ui.deleteBtn) {
      const bound = state.deleteConfirmTarget.role_id === role.role_id && state.deleteConfirmTarget.revision === targetRev;
      const match = bound && (ui.deleteConfirmInput?.value || "").trim() === (role.name || "").trim();
      ui.deleteBtn.disabled = state.lifecycleBusy || !match;
    }
  }

  function populateFormValues() {
    const role = currentRole();
    if (state.creating) {
      state.formBaseline = null;
      if (ui.nameInput) ui.nameInput.value = "";
      if (ui.descInput) ui.descInput.value = "";
      if (ui.personaInput) ui.personaInput.value = "";
      renderModelOptions("");
      if (ui.createToolsCheck) ui.createToolsCheck.checked = true;
    } else if (role) {
      state.formBaseline = createFormBaseline(role);
      if (ui.nameInput) ui.nameInput.value = role.name || "";
      if (ui.descInput) ui.descInput.value = role.description || "";
      if (ui.personaInput) ui.personaInput.value = role.persona || "";
      renderModelOptions(role.model_override || "");
    }
  }

  function syncAdvancedActions() {
    const role = currentRole();
    const show = !state.creating && Boolean(role) && !role.archived && isAdvancedDirty();
    if (ui.advancedActions) ui.advancedActions.hidden = !show;
    if (ui.advancedSaveBtn) { setText(ui.advancedSaveBtn, t("web.roles.save_button")); ui.advancedSaveBtn.disabled = state.advancedSaving || state.lifecycleBusy; }
    if (ui.advancedCancelBtn) { setText(ui.advancedCancelBtn, t("web.roles.cancel_button")); ui.advancedCancelBtn.disabled = state.advancedSaving || state.lifecycleBusy; }
  }

  function syncFormControls() {
    const role = currentRole();
    const readonly = !state.creating && Boolean(role?.archived);
    if (ui.modelSelect && ui.modelSelect.children?.[0]?.value === "") {
      ui.modelSelect.children[0].textContent = formatInheritModelLabel(state.defaultModel);
    }
    const fieldDisabled = state.creating ? state.lifecycleBusy : readonly;
    if (ui.nameInput) ui.nameInput.disabled = fieldDisabled;
    if (ui.descInput) ui.descInput.disabled = fieldDisabled;
    if (ui.personaInput) ui.personaInput.disabled = fieldDisabled;
    if (ui.modelSelect) ui.modelSelect.disabled = fieldDisabled;
    if (ui.createToolsRow) ui.createToolsRow.hidden = !state.creating;
    if (ui.createToolsCheck) ui.createToolsCheck.disabled = state.lifecycleBusy || !state.toolsSupported;
    if (ui.createActions) ui.createActions.hidden = !state.creating;
    if (ui.createSubmitBtn) { setText(ui.createSubmitBtn, t("web.roles.create_submit")); ui.createSubmitBtn.disabled = state.lifecycleBusy; }
    if (ui.createCancelBtn) { setText(ui.createCancelBtn, t("web.roles.cancel_button")); ui.createCancelBtn.disabled = state.lifecycleBusy; }
    syncAdvancedActions();
  }

  function mergeRoleIntoForm(detail, mergeOpts = {}) {
    if (!detail || state.creating || state.selectedId !== detail.role_id) return;
    if (!state.formBaseline || state.formBaseline.role_id !== detail.role_id) {
      populateFormValues();
      return;
    }
    const merged = computeRoleMerge(detail, state.formBaseline, {
      name: ui.nameInput?.value || "",
      description: ui.descInput?.value || "",
      persona: ui.personaInput?.value || "",
      model_override: ui.modelSelect?.value || "",
    }, mergeOpts);
    state.formBaseline = merged.nextBaseline;
    if (merged.applyName && ui.nameInput) ui.nameInput.value = merged.values.name;
    if (merged.applyDesc && ui.descInput) ui.descInput.value = merged.values.description;
    if (merged.applyPersona && ui.personaInput) ui.personaInput.value = merged.values.persona;
    if (merged.applyModel) renderModelOptions(merged.values.model_override);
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

  return {
    paint,
    paintMessages,
    renderSidebar,
    renderModelOptions,
    renderSyncBanner,
    renderTools,
    renderLifecycle,
    syncAdvancedActions,
    mergeRoleIntoForm,
  };
}
