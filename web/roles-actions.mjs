import {t, hasKey} from "./sharedweb/i18n.mjs";
import {createSerialQueue, settingsAttached} from "./settings-async.mjs";
import {flashSaved} from "./settings-feedback.mjs";
import {
  isArchivedError,
  isRoleConflict,
  roleErrorText,
  roleMatchesBaseline,
  validateRoleDescText,
  validateRoleNameText,
} from "./roles-form-state.mjs";

export function createRolesActions({
  api, post, patch, del, session, refreshPeers, ui, state, view,
  readGuard, writeGuard, bumpDetailSeq, currentRole, setMsg, resetTransientEdits, upsertRole, closeState,
}) {
  const enqueue = createSerialQueue();

  async function refreshRoleDetail(roleID, checkSync = false, mergeOpts = {}) {
    const scope = session();
    const gen = readGuard.current();
    const seq = bumpDetailSeq(roleID);
    try {
      const detail = await (checkSync
        ? api(`/api/roles/${encodeURIComponent(roleID)}?check_sync=1`)
        : api(`/api/roles/${encodeURIComponent(roleID)}`));
      if (!readGuard.isAlive(scope, gen) || state.detailSeq.get(roleID) !== seq) return;
      upsertRole(detail);
      if (state.selectedId === roleID && !state.creating) {
        view.mergeRoleIntoForm(detail, mergeOpts);
        view.paint({preserveForm: true});
      } else {
        view.renderSidebar();
      }
    } catch {
      // Keep cached list state on transient detail check errors.
    }
  }

  let listSequence = 0;
  async function loadRoles(refresh) {
    const scope = session();
    const gen = refresh ? readGuard.current() : readGuard.next();
    const seq = ++listSequence;
    if (!refresh) resetTransientEdits();
    try {
      const data = await api("/api/roles?include_archived=1");
      if (!readGuard.isAlive(scope, gen) || seq !== listSequence) return;
      const previous = state.items;
      const draft = refresh && closeState().dirty;
      if (refresh && closeState().pending) return;
      state.items = Array.isArray(data.items) ? data.items : [];
      for (const role of previous) {
        if (!state.items.some(r => r.role_id === role.role_id)) bumpDetailSeq(role.role_id);
      }
      state.models = Array.isArray(data.models) ? data.models : [];
      state.defaultModel = data.default_model || "";
      state.toolsSupported = Boolean(data.tools_supported);
      if (!state.creating && !currentRole() && !draft) {
        state.selectedId = state.items[0]?.role_id || "default";
        if (refresh) resetTransientEdits();
      }
      if (refresh) view.mergeRoleIntoForm(currentRole());
      view.paint({preserveForm: refresh});
      if (!state.creating && currentRole()) void refreshRoleDetail(state.selectedId, true);
    } catch (error) {
      if (!readGuard.isAlive(scope, gen) || seq !== listSequence) return;
      setMsg("status", roleErrorText(error), "error");
      view.paint({preserveForm: refresh});
    }
  }

  async function runQueuedPatch({roleID, wGen, rGen, capturedRev, buildPayload, onApplied}) {
    const scope = session();
    await enqueue(async () => {
      if (!writeGuard.isAlive(scope, wGen)) return;
      const latestBase = rGen === readGuard.current() && state.formBaseline?.role_id === roleID ? state.formBaseline : null;
      const latestRole = state.items.find((r) => r.role_id === roleID);
      if (!latestRole || latestRole.archived) return;
      const body = buildPayload(latestBase, latestRole);
      if (!body) return;
      body.expected_revision = latestBase ? latestBase.revision : (capturedRev || latestRole.revision);
      const updated = await patch(`/api/roles/${encodeURIComponent(roleID)}`, body);
      if (!writeGuard.isAlive(scope, wGen)) return;
      bumpDetailSeq(updated.role_id);
      upsertRole(updated);
      if (rGen === readGuard.current()) onApplied(updated);
      else if (settingsAttached(ui.dialog)) void refreshRoleDetail(roleID, false);
      void Promise.resolve(refreshPeers?.({waitPeers: false})).catch(() => {});
    });
  }

  async function handleInstantFieldError({field, roleID, error, mergeKey, isLatest, rollback}) {
    if (state.creating || state.selectedId !== roleID) {
      setMsg("status", roleErrorText(error), "error");
      view.paintMessages();
      return;
    }
    if (isRoleConflict(error)) {
      setMsg(field, t("web.settings.conflict_reloaded"), "error");
      view.paintMessages();
      await refreshRoleDetail(roleID, true, {[mergeKey]: isLatest});
    } else if (isArchivedError(error)) {
      setMsg(field, roleErrorText(error), "error");
      view.paintMessages();
      await refreshRoleDetail(roleID, true, {[mergeKey]: true});
    } else {
      if (isLatest) rollback();
      setMsg(field, roleErrorText(error), "error");
      view.paintMessages();
    }
  }

  /** @param {{roleID: string, raw: string, seq: number, capturedRev: string} | null} [queued] */
  async function commitName(queued = null) {
    const scope = session();
    if (!scope?.active || (!queued && state.creating) || !ui.nameInput) return;
    const roleID = queued ? queued.roleID : state.selectedId;
    const role = state.items.find((r) => r.role_id === roleID);
    if (!role || role.archived) return;
    const raw = queued ? queued.raw : ui.nameInput.value;
    const seq = queued ? queued.seq : state.nameEditSeq;
    const capturedRev = queued ? queued.capturedRev : (state.formBaseline?.role_id === roleID ? state.formBaseline.revision : (role.revision || ""));
    if (state.nameSaving) {
      if (state.inFlightName?.roleID === roleID && state.inFlightName?.raw === raw) return;
      state.pendingName = {roleID, raw, seq, capturedRev};
      return;
    }
    const baseName = state.formBaseline?.role_id === roleID ? state.formBaseline.name : (role.name || "").trim();
    const baseRaw = state.formBaseline?.role_id === roleID ? state.formBaseline.raw_name : (role.name || "");
    const trimmed = raw.trim();
    const viewingThis = !state.creating && state.selectedId === roleID;
    const errText = validateRoleNameText(trimmed);
    if (errText) {
      if (!trimmed && viewingThis && state.nameEditSeq === seq) ui.nameInput.value = baseRaw;
      if (viewingThis) { setMsg("name", errText, "error"); view.paintMessages(); }
      return;
    }
    if (trimmed === baseName) {
      if (viewingThis && state.nameEditSeq === seq && ui.nameInput.value !== trimmed) ui.nameInput.value = trimmed;
      return;
    }
    const rGen = readGuard.current();
    const wGen = writeGuard.current();
    state.nameSaving = true;
    state.inFlightName = {roleID, raw};
    state.pendingName = null;
    if (viewingThis) { setMsg("name"); view.paintMessages(); }
    try {
      await runQueuedPatch({
        roleID, wGen, rGen, capturedRev,
        buildPayload: (latestBase) => (latestBase && trimmed === latestBase.name ? null : {name: trimmed}),
        onApplied: (updated) => {
          if (!state.creating && state.selectedId === roleID) {
            if (state.formBaseline?.role_id === roleID) {
              state.formBaseline.raw_name = updated.name || "";
              state.formBaseline.name = (updated.name || "").trim();
              state.formBaseline.revision = updated.revision || state.formBaseline.revision;
            }
            if (!state.pendingName && (state.nameEditSeq === seq || state.nameRevertedByEscape)) {
              state.nameRevertedByEscape = false;
              ui.nameInput.value = updated.name || "";
              flashSaved(ui.nameSaved);
            }
            view.renderSyncBanner(updated);
          }
          view.renderSidebar();
        },
      });
    } catch (error) {
      if (!readGuard.isAlive(scope, rGen)) return;
      const hasNewer = Boolean(state.pendingName?.roleID === roleID) || (!state.creating && state.selectedId === roleID && state.nameEditSeq !== seq && !state.nameRevertedByEscape);
      await handleInstantFieldError({
        field: "name", roleID, error, mergeKey: "forceName", isLatest: !hasNewer,
        rollback: () => {
          state.nameRevertedByEscape = false;
          ui.nameInput.value = state.formBaseline?.role_id === roleID ? state.formBaseline.raw_name : baseRaw;
        },
      });
    } finally {
      state.nameSaving = false;
      state.inFlightName = null;
      if (state.pendingName && readGuard.isAlive(scope, rGen)) {
        const nextCommit = state.pendingName;
        state.pendingName = null;
        void commitName(nextCommit);
      }
    }
  }

  async function commitModelOverride() {
    const scope = session();
    const role = currentRole();
    if (!scope?.active || state.creating || !role || role.archived || !ui.modelSelect) return;
    const roleID = role.role_id;
    const nextModel = ui.modelSelect.value || "";
    const baseModel = state.formBaseline?.role_id === roleID ? state.formBaseline.model_override : (role.model_override || "");
    if (nextModel === baseModel) return;
    const rGen = readGuard.current();
    const wGen = writeGuard.current();
    const seq = ++state.modelChangeSeq;
    const capturedRev = state.formBaseline?.role_id === roleID ? state.formBaseline.revision : (role.revision || "");
    setMsg("model");
    view.paintMessages();
    try {
      await runQueuedPatch({
        roleID, wGen, rGen, capturedRev,
        buildPayload: (latestBase, latestRole) => {
          const cur = latestBase ? latestBase.model_override : (latestRole.model_override || "");
          return nextModel === cur ? null : {model_override: nextModel};
        },
        onApplied: (updated) => {
          if (!state.creating && state.selectedId === roleID) {
            if (state.formBaseline?.role_id === roleID) {
              state.formBaseline.model_override = updated.model_override || "";
              state.formBaseline.revision = updated.revision || state.formBaseline.revision;
            }
            if (state.modelChangeSeq === seq) {
              view.renderModelOptions(updated.model_override || "");
              flashSaved(ui.modelSaved);
            }
          }
        },
      });
    } catch (error) {
      if (!readGuard.isAlive(scope, rGen)) return;
      await handleInstantFieldError({
        field: "model", roleID, error, mergeKey: "forceModel", isLatest: state.modelChangeSeq === seq,
        rollback: () => view.renderModelOptions(state.formBaseline?.role_id === roleID ? state.formBaseline.model_override : baseModel),
      });
    }
  }

  async function commitAdvanced() {
    const scope = session();
    const role = currentRole();
    if (!scope?.active || state.creating || !role || role.archived || state.advancedSaving) return;
    const nextDesc = (ui.descInput?.value || "").trim();
    const descErr = validateRoleDescText(nextDesc);
    if (descErr) {
      if (ui.advancedDetails) ui.advancedDetails.open = true;
      setMsg("advanced", descErr, "error");
      view.paintMessages();
      return;
    }
    const roleID = role.role_id;
    const base = state.formBaseline?.role_id === roleID ? state.formBaseline : null;
    const nextPersona = ui.personaInput?.value || "";
    const descChanged = !base || nextDesc !== base.description;
    const personaChanged = !base || nextPersona !== base.persona;
    if (!descChanged && !personaChanged) {
      if (base && base.revision !== (role.revision || "")) {
        setMsg("advanced", hasKey("err.role.revision_conflict") ? t("err.role.revision_conflict") : t("web.settings.save_failed"), "error");
      } else {
        setMsg("advanced");
        view.syncAdvancedActions();
      }
      view.paintMessages();
      return;
    }
    const rGen = readGuard.current();
    const wGen = writeGuard.current();
    const capturedRev = base ? base.revision : (role.revision || "");
    state.advancedSaving = true;
    setMsg("advanced");
    view.syncAdvancedActions();
    view.paintMessages();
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
          if (!state.creating && state.selectedId === roleID) {
            const sameDesc = (ui.descInput?.value || "").trim() === nextDesc;
            const samePersona = (ui.personaInput?.value || "") === nextPersona;
            if (state.formBaseline?.role_id === roleID) {
              state.formBaseline.raw_description = updated.description || "";
              state.formBaseline.description = (updated.description || "").trim();
              state.formBaseline.persona = updated.persona || "";
              state.formBaseline.revision = updated.revision || state.formBaseline.revision;
            }
            if (sameDesc && ui.descInput) ui.descInput.value = updated.description || "";
            if (samePersona && ui.personaInput) ui.personaInput.value = updated.persona || "";
            flashSaved(ui.advancedSaved);
          }
        },
      });
    } catch (error) {
      if (!readGuard.isAlive(scope, rGen)) return;
      if (!state.creating && state.selectedId === roleID) {
        setMsg("advanced", roleErrorText(error), "error");
        if (isArchivedError(error) || isRoleConflict(error)) await refreshRoleDetail(roleID, true);
      }
    } finally {
      state.advancedSaving = false;
      if (rGen === readGuard.current()) { view.syncAdvancedActions(); view.paintMessages(); }
    }
  }

  function cancelAdvanced() {
    if (state.creating || state.advancedSaving || !state.formBaseline || state.formBaseline.role_id !== state.selectedId) return;
    if (ui.descInput) ui.descInput.value = state.formBaseline.raw_description;
    if (ui.personaInput) ui.personaInput.value = state.formBaseline.persona;
    setMsg("advanced");
    view.syncAdvancedActions();
    view.paintMessages();
  }

  /**
   * @param {(scope: any, rGen: number, wGen: number) => Promise<void>} work
   * @param {{onError?: (error: any) => Promise<void> | void}} [options]
   */
  async function runLifecycleAction(work, {onError = undefined} = {}) {
    const scope = session();
    if (!scope?.active || state.lifecycleBusy) return;
    const rGen = readGuard.current();
    const wGen = writeGuard.current();
    state.lifecycleBusy = true;
    setMsg("status");
    view.paint({preserveForm: true});
    try {
      await enqueue(async () => {
        if (!writeGuard.isAlive(scope, wGen)) return;
        await work(scope, rGen, wGen);
      });
    } catch (error) {
      if (!readGuard.isAlive(scope, rGen)) return;
      setMsg("status", roleErrorText(error), "error");
      if (onError) await onError(error);
    } finally {
      state.lifecycleBusy = false;
      if (rGen === readGuard.current()) view.paint({preserveForm: true});
    }
  }

  async function submitCreate() {
    if (!state.creating || state.lifecycleBusy) return;
    const name = (ui.nameInput?.value || "").trim();
    const nextDesc = (ui.descInput?.value || "").trim();
    setMsg("name"); setMsg("advanced"); setMsg("status");
    const nameErr = validateRoleNameText(name);
    if (nameErr) { setMsg("name", nameErr, "error"); view.paintMessages(); return; }
    const descErr = validateRoleDescText(nextDesc);
    if (descErr) {
      if (ui.advancedDetails) ui.advancedDetails.open = true;
      setMsg("advanced", descErr, "error");
      view.paintMessages();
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
      if (!state.creating || rGen !== readGuard.current()) return;
      const created = await post("/api/roles", payload);
      if (!writeGuard.isAlive(scope, wGen)) return;
      state.creating = false;
      bumpDetailSeq(created.role_id);
      upsertRole(created);
      state.selectedId = created.role_id;
      void Promise.resolve(refreshPeers?.({waitPeers: false})).catch(() => {});
      if (rGen === readGuard.current()) {
        resetTransientEdits();
        setMsg("status", t("web.roles.created_notice"), "ok");
        view.paint();
      }
    });
  }

  async function updateRoleWorkspace(roleID, payload) {
    const scope = session();
    if (!scope?.active) return;
    const rGen = readGuard.current();
    const wGen = writeGuard.current();
    state.toolsBusy = true;
    setMsg("tools");
    view.renderTools(currentRole());
    try {
      await enqueue(async () => {
        if (!writeGuard.isAlive(scope, wGen)) return;
        const reqPayload = {...payload};
        if ("enabled" in reqPayload) {
          const latest = state.items.find((r) => r.role_id === roleID);
          if (latest) {
            reqPayload.expected_revision = latest.workspace_status?.policy_revision ?? latest.tools?.revision ?? reqPayload.expected_revision ?? "";
          }
        }
        const res = await post(`/api/roles/${encodeURIComponent(roleID)}/workspace/permission`, reqPayload);
        if (!writeGuard.isAlive(scope, wGen)) return;
        if (res?.role) {
          bumpDetailSeq(res.role.role_id);
          upsertRole(res.role);
          if (rGen === readGuard.current() && state.formBaseline && state.formBaseline.role_id === res.role.role_id) {
            if (roleMatchesBaseline(res.role, state.formBaseline)) {
              state.formBaseline.revision = res.role.revision || state.formBaseline.revision;
            } else {
              setMsg("status", hasKey("err.role.revision_conflict") ? t("err.role.revision_conflict") : t("web.settings.save_failed"), "error");
            }
          }
        }
        if (rGen === readGuard.current()) setMsg("tools", t("web.roles.tools_saved"));
      });
    } catch (error) {
      if (!readGuard.isAlive(scope, rGen)) return;
      setMsg("tools", roleErrorText(error), "error");
      if (isArchivedError(error)) await refreshRoleDetail(roleID, true);
    } finally {
      state.toolsBusy = false;
      if (rGen === readGuard.current()) view.paint({preserveForm: true});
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
      if (!writeGuard.isAlive(scope, wGen)) return;
      if (res?.role) {
        bumpDetailSeq(res.role.role_id);
        upsertRole(res.role);
        if (rGen === readGuard.current()) view.mergeRoleIntoForm(res.role, {forceName: true});
      }
      if (rGen === readGuard.current()) setMsg("status", t("web.roles.sync_resolved"), "ok");
      void Promise.resolve(refreshPeers?.({waitPeers: false})).catch(() => {});
    }, {onError: () => refreshRoleDetail(role.role_id, true)});
  }

  async function setArchived(archived, confirmedRevision = "") {
    const role = currentRole();
    if (!role) return;
    await runLifecycleAction(async (scope, rGen, wGen) => {
      const latest = state.items.find((r) => r.role_id === role.role_id) || role;
      if (confirmedRevision && closeState().revision !== confirmedRevision) return;
      const updated = await (archived
        ? post(`/api/roles/${encodeURIComponent(role.role_id)}/archive`, {expected_revision: latest.revision})
        : post(`/api/roles/${encodeURIComponent(role.role_id)}/unarchive`, {expected_revision: latest.revision}));
      if (!writeGuard.isAlive(scope, wGen)) return;
      bumpDetailSeq(updated.role_id);
      upsertRole(updated);
      void Promise.resolve(refreshPeers?.({waitPeers: false})).catch(() => {});
      if (rGen === readGuard.current()) {
        if (archived) resetTransientEdits();
        else view.mergeRoleIntoForm(updated);
        setMsg("status", t(archived ? "web.roles.archived_notice" : "web.roles.unarchived_notice"), "ok");
        view.paint({preserveForm: !archived});
      }
    });
  }

  async function hardDeleteRole() {
    const role = currentRole();
    if (!role || !role.archived) return;
    if (state.deleteConfirmTarget.role_id !== role.role_id || state.deleteConfirmTarget.revision !== (role.revision || "")) return;
    const confirmName = (ui.deleteConfirmInput?.value || "").trim();
    await runLifecycleAction(async (scope, rGen, wGen) => {
      await del(`/api/roles/${encodeURIComponent(role.role_id)}`, {
        expected_revision: role.revision,
        confirm_name: confirmName,
      });
      if (!writeGuard.isAlive(scope, wGen)) return;
      bumpDetailSeq(role.role_id);
      state.items = state.items.filter((r) => r.role_id !== role.role_id);
      state.selectedId = "default";
      void Promise.resolve(refreshPeers?.({waitPeers: false})).catch(() => {});
      if (rGen === readGuard.current()) {
        resetTransientEdits();
        setMsg("status", t("web.roles.deleted_notice"), "ok");
        view.paint();
      }
    });
  }

  return {
    open: () => loadRoles(false),
    refresh: () => loadRoles(true),
    refreshRoleDetail,
    commitName,
    commitModelOverride,
    commitAdvanced,
    cancelAdvanced,
    submitCreate,
    updateRoleWorkspace,
    resolveSync,
    setArchived,
    hardDeleteRole,
  };
}
