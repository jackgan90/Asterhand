import {$} from "./sharedweb/ui.mjs";
import {t} from "./sharedweb/i18n.mjs";
import {createRequestGuard} from "./settings-async.mjs";
import {createRolesView, hideSavedMark} from "./roles-view.mjs";
import {createRolesActions} from "./roles-actions.mjs";

function collectRoleElements() {
  return {
    dialog: /** @type {HTMLDialogElement | null} */ ($("#settings")),
    activeList: $("#roles-active-list"),
    archivedDetails: /** @type {HTMLDetailsElement | null} */ ($("#roles-archived-details")),
    archivedSummary: $("#roles-archived-summary"),
    archivedList: $("#roles-archived-list"),
    newBtn: /** @type {HTMLButtonElement | null} */ ($("#roles-new-btn")),
    syncBanner: $("#roles-sync-banner"),
    syncText: $("#roles-sync-text"),
    syncAdoptBtn: /** @type {HTMLButtonElement | null} */ ($("#roles-sync-adopt")),
    syncKeepBtn: /** @type {HTMLButtonElement | null} */ ($("#roles-sync-keep")),
    form: /** @type {HTMLFormElement | null} */ ($("#roles-form")),
    nameInput: /** @type {HTMLInputElement | null} */ ($("#role-name")),
    nameSaved: $("#role-name-saved"),
    nameStatus: $("#role-name-status"),
    modelSelect: /** @type {HTMLSelectElement | null} */ ($("#role-model-override")),
    modelSaved: $("#role-model-saved"),
    modelStatus: $("#role-model-status"),
    createToolsRow: $("#role-create-tools-row"),
    createToolsCheck: /** @type {HTMLInputElement | null} */ ($("#role-create-tools-enabled")),
    createActions: $("#role-create-actions"),
    createSubmitBtn: /** @type {HTMLButtonElement | null} */ ($("#role-create-submit-btn")),
    createCancelBtn: /** @type {HTMLButtonElement | null} */ ($("#role-create-cancel-btn")),
    advancedDetails: /** @type {HTMLDetailsElement | null} */ ($("#role-advanced-details")),
    descInput: /** @type {HTMLInputElement | null} */ ($("#role-description")),
    personaInput: /** @type {HTMLTextAreaElement | null} */ ($("#role-persona")),
    advancedActions: $("#role-advanced-actions"),
    advancedSaveBtn: /** @type {HTMLButtonElement | null} */ ($("#role-advanced-save-btn")),
    advancedCancelBtn: /** @type {HTMLButtonElement | null} */ ($("#role-advanced-cancel-btn")),
    advancedSaved: $("#role-advanced-saved"),
    advancedStatus: $("#role-advanced-status"),
    status: $("#role-status"),
    toolsSection: $("#role-tools-section"),
    toolsEnabled: /** @type {HTMLInputElement | null} */ ($("#role-tools-enabled")),
    toolsStatus: $("#role-tools-status"),
    toolsTrust: $("#role-tools-trust"),
    toolsModeStandard: /** @type {HTMLInputElement | null} */ ($("#role-tools-mode-standard")),
    toolsModeTurbo: /** @type {HTMLInputElement | null} */ ($("#role-tools-mode-turbo")),
    toolsAllowed: $("#role-tools-allowed"),
    toolsAllowedList: $("#role-tools-allowed-list"),
    lifecycleSection: $("#role-lifecycle-section"),
    archiveBtn: /** @type {HTMLButtonElement | null} */ ($("#role-archive-btn")),
    unarchiveBtn: /** @type {HTMLButtonElement | null} */ ($("#role-unarchive-btn")),
    deleteBox: $("#role-delete-box"),
    deleteHint: $("#role-delete-hint"),
    deleteConfirmInput: /** @type {HTMLInputElement | null} */ ($("#role-delete-confirm-input")),
    deleteBtn: /** @type {HTMLButtonElement | null} */ ($("#role-delete-btn")),
  };
}

/** @param {any} options */
export function rolesSettings({api, post, patch, del, listen, session, refreshPeers, confirm}) {
  const pane = $("#roles-settings");
  if (!pane) return {open() {}, stop() {}, relocalize() {}};

  const ui = collectRoleElements();
  const readGuard = createRequestGuard(session);
  const writeGuard = createRequestGuard(session);
  /** @type {any} */
  const state = {
    items: [], models: [], defaultModel: "", toolsSupported: false,
    selectedId: "default", creating: false, lifecycleBusy: false, toolsBusy: false,
    nameSaving: false, inFlightName: null, advancedSaving: false,
    nameEditSeq: 0, pendingName: null, nameRevertedByEscape: false, modelChangeSeq: 0,
    formBaseline: null, deleteConfirmTarget: {role_id: "", revision: ""},
    detailSeq: new Map(),
  };
  const feedback = {
    status: {msg: "", tone: ""}, name: {msg: "", tone: ""}, model: {msg: "", tone: ""},
    advanced: {msg: "", tone: ""}, tools: {msg: "", tone: ""},
  };

  const bumpDetailSeq = (roleID) => {
    const next = (state.detailSeq.get(roleID) || 0) + 1;
    state.detailSeq.set(roleID, next);
    return next;
  };
  const currentRole = () => state.items.find((r) => r.role_id === state.selectedId) || null;
  const clearDeleteConfirm = () => {
    state.deleteConfirmTarget = {role_id: "", revision: ""};
    if (ui.deleteConfirmInput) ui.deleteConfirmInput.value = "";
  };
  const setMsg = (key, msg = "", tone = "") => { feedback[key].msg = msg; feedback[key].tone = tone; };
  const hideSavedMarks = () => {
    hideSavedMark(ui.nameSaved); hideSavedMark(ui.modelSaved); hideSavedMark(ui.advancedSaved);
  };
  const clearMessages = () => {
    for (const k of Object.keys(feedback)) setMsg(k);
    hideSavedMarks();
  };
  const resetTransientEdits = () => {
    state.nameEditSeq++; state.modelChangeSeq++; state.pendingName = null; state.nameRevertedByEscape = false;
    clearDeleteConfirm();
    if (ui.advancedDetails) ui.advancedDetails.open = false;
    clearMessages();
  };
  const closeDialogState = () => {
    readGuard.invalidate(); state.creating = false; state.pendingName = null;
    clearDeleteConfirm();
    hideSavedMarks();
  };
  const resetSession = () => {
    readGuard.invalidate(); writeGuard.invalidate(); state.creating = false; state.pendingName = null; state.inFlightName = null;
    state.nameSaving = false; state.advancedSaving = false; state.lifecycleBusy = false; state.toolsBusy = false;
    clearDeleteConfirm();
    hideSavedMarks();
  };
  const isAdvancedDirty = () => {
    if (state.creating || !state.formBaseline || state.formBaseline.role_id !== state.selectedId) return false;
    return (ui.descInput?.value || "").trim() !== state.formBaseline.description ||
      (ui.personaInput?.value || "") !== state.formBaseline.persona;
  };
  const upsertRole = (updated) => {
    const idx = state.items.findIndex((r) => r.role_id === updated.role_id);
    if (idx >= 0) state.items[idx] = updated;
    else state.items.push(updated);
  };

  let actions, advancedEdits = 0;
  function closeState() {
    const role = currentRole();
    const pending = Boolean(state.nameSaving || state.pendingName || state.advancedSaving ||
      state.lifecycleBusy || state.toolsBusy);
    const unsavedName = state.formBaseline && ui.nameInput?.value !== state.formBaseline.raw_name;
    const advanced = isAdvancedDirty();
    const creation = state.creating && (ui.nameInput?.value || ui.descInput?.value || ui.personaInput?.value ||
      ui.modelSelect?.value || ui.createToolsCheck?.checked === false);
    const dirty = Boolean(advanced || unsavedName || creation);
    const revision = [state.selectedId, role?.revision, state.nameEditSeq, state.modelChangeSeq, advancedEdits].join("/");
    const save = advanced && !unsavedName && role && !role.archived ? async () => {
      await actions.commitAdvanced();
      return state.selectedId === role.role_id && !isAdvancedDirty() && !feedback.advanced.msg;
    } : undefined;
    const onSaveFailed = () => {
      if (ui.advancedDetails) ui.advancedDetails.open = true;
      const field = (ui.descInput?.value || "").trim() !== state.formBaseline?.description ? ui.descInput : ui.personaInput;
      field?.focus();
      return feedback.advanced.msg || t("web.settings.save_failed");
    };
    return {dirty, revision, pending, save, onSaveFailed};
  }

  function hasIdleUnsavedName() {
    return !state.creating && !state.nameSaving && !state.pendingName &&
      state.formBaseline?.role_id === state.selectedId && ui.nameInput?.value !== state.formBaseline.raw_name;
  }
  const hasRoleDraft = () => isAdvancedDirty() || hasIdleUnsavedName();

  async function archive() {
    if (!hasRoleDraft()) return actions.setArchived(true);
    const scope = session(), generation = readGuard.current(), revision = closeState().revision;
    if (!await confirm(t("web.roles.discard_draft"))) return;
    if (!readGuard.isAlive(scope, generation) || revision !== closeState().revision || !hasRoleDraft()) return;
    await actions.setArchived(true, revision);
  }

  async function selectRole(next) {
    if (!state.creating && next?.role_id === state.selectedId) return;
    if (confirm && (hasRoleDraft() || (state.creating && closeState().dirty))) {
      const revision = closeState().revision;
      const scope = session(), generation = readGuard.current();
      if (!await confirm(t("web.roles.discard_draft"))) return;
      if (!readGuard.isAlive(scope, generation) || revision !== closeState().revision) return;
      if (next && !state.items.some(role => role.role_id === next.role_id && role.revision === next.revision)) return;
    }
    state.creating = !next;
    if (next) state.selectedId = next.role_id;
    resetTransientEdits();
    view.paint();
    if (next) void actions.refreshRoleDetail(next.role_id, true);
    else ui.nameInput?.focus?.();
  }

  const view = createRolesView({
    ui, state, feedback, currentRole, isAdvancedDirty, clearDeleteConfirm,
    onSelectRole: role => void selectRole(role),
    onRemoveToolRule: (roleID, ruleID) => void actions.updateRoleWorkspace(roleID, {remove_rule_id: ruleID}),
  });
  actions = createRolesActions({
    api, post, patch, del, session, refreshPeers, ui, state, view,
    readGuard, writeGuard, bumpDetailSeq, currentRole, setMsg, resetTransientEdits, upsertRole, closeState,
  });

  const on = (el, ev, fn) => { if (el) listen(el, ev, fn); };
  on(ui.newBtn, "click", () => { if (!state.creating) void selectRole(null); });
  on(ui.createCancelBtn, "click", () => {
    if (!state.creating || state.lifecycleBusy) return;
    state.creating = false;
    resetTransientEdits();
    view.paint();
  });
  on(ui.form, "submit", (e) => {
    e.preventDefault();
    if (state.creating) void actions.submitCreate();
    else void actions.commitAdvanced();
  });
  on(ui.nameInput, "input", () => {
    state.nameEditSeq++;
    state.nameRevertedByEscape = false;
    if (feedback.name.msg) { setMsg("name"); view.paintMessages(); }
  });
  on(ui.nameInput, "blur", () => { if (!state.creating) void actions.commitName(); });
  on(ui.nameInput, "keydown", (event) => {
    if (state.creating || event.isComposing || event.keyCode === 229) return;
    if (event.key === "Enter") { event.preventDefault(); void actions.commitName(); return; }
    const baseRaw = state.formBaseline?.role_id === state.selectedId ? state.formBaseline.raw_name : (currentRole()?.name || "");
    if (event.key === "Escape" && ui.nameInput && (ui.nameInput.value !== baseRaw || state.pendingName || state.nameSaving || feedback.name.msg)) {
      event.preventDefault();
      event.stopPropagation();
      state.nameEditSeq++;
      state.nameRevertedByEscape = true;
      state.pendingName = null;
      ui.nameInput.value = baseRaw;
      setMsg("name");
      view.paintMessages();
    }
  });
  on(ui.modelSelect, "change", () => { if (!state.creating) void actions.commitModelOverride(); });
  for (const field of [ui.descInput, ui.personaInput]) {
    on(field, "input", () => {
      advancedEdits++;
      if (feedback.advanced.msg) { setMsg("advanced"); view.paintMessages(); }
      if (!state.creating) view.syncAdvancedActions();
    });
  }
  on(ui.advancedSaveBtn, "click", () => void actions.commitAdvanced());
  on(ui.advancedCancelBtn, "click", () => actions.cancelAdvanced());
  on(ui.syncAdoptBtn, "click", () => void actions.resolveSync("adopt_backend"));
  on(ui.syncKeepBtn, "click", () => void actions.resolveSync("keep_host"));
  on(ui.toolsEnabled, "change", () => {
    const role = currentRole();
    if (!role || !ui.toolsEnabled) return;
    const rev = role.workspace_status?.policy_revision ?? role.tools?.revision ?? "";
    void actions.updateRoleWorkspace(role.role_id, {enabled: Boolean(ui.toolsEnabled.checked), expected_revision: rev});
  });
  on(ui.toolsModeStandard, "change", () => {
    const role = currentRole();
    if (role && ui.toolsModeStandard?.checked) void actions.updateRoleWorkspace(role.role_id, {execution_mode: "standard"});
  });
  on(ui.toolsModeTurbo, "change", () => {
    const role = currentRole();
    if (role && ui.toolsModeTurbo?.checked) void actions.updateRoleWorkspace(role.role_id, {execution_mode: "turbo"});
  });
  on(ui.archiveBtn, "click", () => void archive());
  on(ui.unarchiveBtn, "click", () => void actions.setArchived(false));
  on(ui.deleteConfirmInput, "input", () => {
    const role = currentRole();
    state.deleteConfirmTarget = role ? {role_id: role.role_id, revision: role.revision || ""} : {role_id: "", revision: ""};
    view.renderLifecycle(role);
  });
  on(ui.deleteBtn, "click", () => void actions.hardDeleteRole());
  on(ui.dialog, "close", closeDialogState);

  return {
    open: actions.open,
    closeState,
    refresh: actions.refresh,
    stop: resetSession,
    relocalize() { view.paint({preserveForm: true}); },
  };
}
