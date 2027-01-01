import {newUUID} from "./sharedassets/crypto-fallback.mjs";
import {localizeError, localizeMessage, t} from "./sharedweb/i18n.mjs";
import {createRequestGuard} from "./settings-async.mjs";
import {setText, setTone} from "./settings-feedback.mjs";
import {applyTheme} from "./sharedweb/ui.mjs";
import {hotkeyRecorder, sameBinding} from "./hotkey-recorder.mjs";

const regKeys = {
  initializing: "web.desktop.reg.initializing",
  recovering: "web.desktop.reg.recovering",
  conflict: "web.desktop.reg.conflict",
  unavailable: "web.desktop.reg.unavailable",
  unsupported: "web.desktop.reg.unsupported",
  config_invalid: "web.desktop.reg.config_invalid",
};

function sameNonLocale(a, b) {
  if (!a || !b) return false;
  return Boolean(a.enabled) === Boolean(b.enabled) &&
    a.theme_id === b.theme_id &&
    sameBinding(a.binding, b.binding);
}

function snapshotBaseline(desired) {
  if (!desired) return null;
  return {
    revision: desired.revision,
    enabled: Boolean(desired.enabled),
    binding: structuredClone(desired.binding),
    theme_id: desired.theme_id,
  };
}

/**
 * @param {any} api
 * @param {any} post
 * @param {{listen?: any, session?: any}} [options]
 */
export function desktopSettings(api, post, {listen = (target, event, callback) => target.addEventListener(event, callback), session = () => ({active: true})} = {}) {
  const form = /** @type {HTMLFormElement} */ (document.querySelector("#desktop-form"));
  const fields = /** @type {any} */ (form.elements);
  const state = /** @type {HTMLElement} */ (document.querySelector("#desktop-state"));
  const manualApplyBtn = /** @type {HTMLButtonElement | null} */ (document.querySelector("#desktop-manual-apply"));
  const themeStatus = /** @type {HTMLElement | null} */ (document.querySelector("#theme-status"));
  const themeRadios = /** @type {HTMLInputElement[]} */ ([...(document.querySelectorAll?.('input[name="ui-theme"]') ?? [])]);
  let current;
  /** @type {any} */
  let formBaseline = null;
  let pending;
  /** @type {any} */
  let pendingLocale = null;
  let busy;
  /** @type {any} */
  let activeSave = null;
  /** @type {any} */
  let themeError = null;
  /** @type {any} */
  let pendingTheme = null;
  const pageGuard = createRequestGuard(session), localeGuard = createRequestGuard(session);
  let requestClock = 0, latestAppliedClock = 0, manualEditSeq = 0;
  /** @type {any} */
  let stateOverride = null;
  const {binding, label, setBinding, recordInput, paintRecordStatus, endRecording, active} = hotkeyRecorder({
    prefix:"desktop", fields, listen, run, post,
    onStart: () => { pending = null; },
    onRecorded: nextBinding => applyCheckedBinding(nextBinding, {fromRecording:true}),
  });
  function hasManualDraft(target = current?.desired) {
    return Boolean(target?.binding && !sameBinding(binding(), target.binding));
  }
  function syncManualApply() {
    if (!manualApplyBtn) return;
    manualApplyBtn.hidden = !current?.supported || !hasManualDraft();
    manualApplyBtn.disabled = Boolean(activeSave);
  }
  function paintTheme() {
    const id = current?.desired?.theme_id;
    for (const radio of themeRadios) radio.checked = radio.value === id;
    if (!themeStatus) return;
    setText(themeStatus, themeError ? localizeError(themeError) : t("web.desktop.theme_hint"));
    setTone(themeStatus, themeError ? "error" : "");
  }
  function paintState() {
    const error = stateOverride?.kind === "error" && stateOverride.error;
    if (error && (error.status !== 409 || !current)) {
      setText(state, localizeError(error));
      setTone(state, "error");
      return;
    }
    if (!current) {
      setText(state, t("web.desktop.loading"));
      return;
    }
    const value = current;
    const usable = value.registration === "registered" && value.surface === "ready" && value.effective_binding;
    const desired = label(value.desired.binding);
    let text, tone = "warn";
    if (!value.supported) [text, tone] = [t("web.desktop.state.unsupported_full"), "muted"];
    else if (usable && label(value.effective_binding) === desired) [text, tone] = [t("web.desktop.state.active", {binding: desired}), "ok"];
    else if (usable) text = t("web.desktop.state.pending_new", {effective: label(value.effective_binding), desired});
    else if (value.registration === "disabled") [text, tone] = [t("web.desktop.state.disabled"), "muted"];
    else if (value.surface === "failed") [text, tone] = [t("web.desktop.state.surface_failed"), "error"];
    else {
      const reason = t(regKeys[value.registration] || "web.desktop.reg.pending");
      [text, tone] = [t("web.desktop.state.inactive_with_reason", {reason, desired}), value.registration === "conflict" ? "error" : "warn"];
    }
    if (value.cleanup_pending) text += t("web.desktop.state.cleanup_pending");
    const detailError = localizeMessage(value.error_key, value.error_args, value.error || "");
    if (detailError) text += ` · ${detailError}`;
    setText(state, error ? `${localizeError(error)} · ${text}` : text);
    setTone(state, error ? "error" : tone);
  }
  function syncImmediateFields(desired) {
    fields.enabled.checked = Boolean(desired.enabled);
    fields.theme.value = desired.theme_id;
  }
  function syncBaseline(desired) {
    formBaseline = snapshotBaseline(desired);
    syncImmediateFields(desired);
  }
  function render(value, fill = false) {
    current = value;
    stateOverride = null;
    paintState();
    paintTheme();
    const usable = value.registration === "registered" && value.surface === "ready" && value.effective_binding;
    /** @type {HTMLElement} */ (document.querySelector("#desktop-retry")).hidden = !value.supported || (!value.cleanup_pending && (usable || !value.desired.enabled));
    applyTheme(value.desired.theme_id);
    /** @type {HTMLFieldSetElement} */ (document.querySelector("#desktop-fields")).disabled = !value.supported;
    if (fill) {
      syncBaseline(value.desired);
      setBinding(value.desired.binding);
    } else if (!pending && formBaseline && sameNonLocale(formBaseline, value.desired)) {
      formBaseline.revision = value.desired.revision;
    }
    syncManualApply();
    reconcileTheme(value, fill);
  }
  function reconcileTheme(value, fill) {
    if (!pendingTheme || !value?.desired) return;
    if (fill) { pendingTheme = null; return; }
    if (!pendingTheme.confirmed) {
      if (value.last_operation === pendingTheme.operation) {
        pendingTheme.confirmed = structuredClone(value.desired);
        themeError = null; paintTheme();
      } else if (value.desired.revision !== pendingTheme.base.revision) {
        pendingTheme = null;
        return;
      }
    }
    settleTheme();
  }
  function settleTheme() {
    if (!pendingTheme?.confirmed || pending) return;
    themeSaved(pendingTheme.base, pendingTheme.confirmed);
    pendingTheme = null;
  }
  const isCurrent = (generation, scope) => pageGuard.isAlive(scope, generation);
  /**
   * @param {{allowError?: boolean, generation?: number, scope?: any, valid?: () => boolean}} [options]
   */
  async function fetchSettings({allowError = false, generation = pageGuard.current(), scope = session(), valid = () => true} = {}) {
    const stillValid = () => isCurrent(generation, scope) && valid();
    if (!stillValid()) return {stale: true, value: current};
    const stamp = ++requestClock;
    try {
      const value = await api("/api/desktop/settings");
      if (!stillValid() || stamp < latestAppliedClock) return {stale: true, value: current};
      latestAppliedClock = stamp;
      return {stale: false, value};
    } catch (error) {
      if (allowError) throw error;
      return {stale: !stillValid() || stamp < latestAppliedClock, value: null};
    }
  }
  function commitWriteSnapshot(value, fill = false) {
    latestAppliedClock = ++requestClock;
    render(value, fill);
  }
  async function refresh(fill = false) {
    const generation = pageGuard.current(), scope = session();
    const {stale, value} = await fetchSettings({allowError: true, generation, scope});
    if (!stale && value) render(value, fill);
    return stale ? current : value;
  }
  async function run(fn) {
    if (busy?.generation === pageGuard.current()) return;
    const generation = pageGuard.current(), scope = session();
    if (!scope?.active) return;
    const transaction = busy = {generation};
    try { await fn(); }
    catch (error) { if (isCurrent(generation, scope)) { stateOverride = {kind: "error", error}; paintState(); } }
    finally { if (busy === transaction) busy = undefined; }
  }
  /**
   * @param {{
   *   enabled?: any,
   *   binding?: any,
   *   reset?: boolean,
   *   immediate?: boolean,
   *   keepManualBinding?: boolean,
   *   useCurrentBinding?: boolean,
   *   useCurrentEnabled?: boolean,
   *   startManualSeq?: number | null,
   * }} options
   */
  async function applyRequest({enabled, binding: nextBinding, reset = false, immediate = false, keepManualBinding = false, useCurrentBinding = false, useCurrentEnabled = false, startManualSeq = null}) {
    const generation = pageGuard.current(), scope = session();
    const hadManualDraft = hasManualDraft();
    const preSaveManualSeq = startManualSeq ?? manualEditSeq;
    await endRecording();
    if (!isCurrent(generation, scope)) return;
    settleTheme();
    const expectedRevision = immediate ? current.desired.revision : (formBaseline ? formBaseline.revision : current.desired.revision);
    const targetEnabled = reset || useCurrentEnabled ? Boolean(current.desired.enabled) : Boolean(enabled);
    const targetBinding = reset || useCurrentBinding ? structuredClone(current.desired.binding) : structuredClone(nextBinding);
    const samePending = pending &&
      pending.reset === Boolean(reset) &&
      pending.enabled === targetEnabled &&
      sameBinding(pending.binding, targetBinding) &&
      pending.expected_revision === expectedRevision;
    if (!samePending) {
      pending = {
        operation_id: newUUID(),
        expected_revision: expectedRevision,
        enabled: targetEnabled,
        binding: targetBinding,
        theme_id: current.desired.theme_id,
        reset: Boolean(reset),
      };
    }
    const sent = pending;
    const preSaveBaselineBinding = formBaseline ? structuredClone(formBaseline.binding) : null;
    const manualDraftEdited = (desired = current?.desired) =>
      (manualEditSeq !== preSaveManualSeq || hadManualDraft) && hasManualDraft(desired);
    try {
      const result = await post("/api/desktop/settings", sent);
      if (!isCurrent(generation, scope)) return;
      if (pending === sent) pending = null;
      if (keepManualBinding) {
        const manualWasEdited = manualDraftEdited(result.desired);
        commitWriteSnapshot(result, false);
        if (!manualWasEdited) {
          setBinding(result.desired.binding);
          if (formBaseline) formBaseline.binding = structuredClone(result.desired.binding);
        }
        if (formBaseline && sameBinding(formBaseline.binding, result.desired.binding) && formBaseline.theme_id === result.desired.theme_id) {
          formBaseline.revision = result.desired.revision;
          formBaseline.enabled = Boolean(result.desired.enabled);
        }
        syncImmediateFields(result.desired);
        syncManualApply();
      } else if (!reset && manualEditSeq !== preSaveManualSeq) {
        commitWriteSnapshot(result, false);
        syncBaseline(result.desired);
        syncManualApply();
      } else {
        commitWriteSnapshot(result, true);
      }
    } catch (error) {
      if (!isCurrent(generation, scope)) return;
      const checkingTheme = Boolean(pendingTheme);
      await refresh(false);
      if (!isCurrent(generation, scope)) return;
      const manualWasEditedAfterRefresh = manualDraftEdited();
      if (sent.operation_id && current.last_operation === sent.operation_id) {
        if (pending === sent) pending = null;
        const preserveManualDraft = !reset && (keepManualBinding ? manualWasEditedAfterRefresh : manualEditSeq !== preSaveManualSeq);
        if (!keepManualBinding || !preserveManualDraft || !formBaseline || sameBinding(formBaseline.binding, current.desired.binding)) {
          formBaseline = snapshotBaseline(current.desired);
        }
        syncImmediateFields(current.desired);
        if (!preserveManualDraft) setBinding(current.desired.binding);
        syncManualApply();
        settleTheme();
        return;
      }
      if (pending === sent && (error.status || current.desired.revision !== sent.expected_revision)) pending = null;
      if (!immediate && error.status === 409 && current?.desired) {
        // A conflicting binding must first be shown to the user. Never
        // resubmit the manual draft implicitly or confirm an uncertain theme.
        if (!checkingTheme || !sameBinding(preSaveBaselineBinding, current.desired.binding)) {
          syncBaseline(current.desired);
        }
      } else if (immediate && error.status === 409 && current?.desired) {
        if (!keepManualBinding || !manualWasEditedAfterRefresh) {
          formBaseline = snapshotBaseline(current.desired);
          setBinding(current.desired.binding);
        } else if (formBaseline && sameBinding(formBaseline.binding, current.desired.binding)) {
          formBaseline = snapshotBaseline(current.desired);
        }
        syncImmediateFields(current.desired);
        syncManualApply();
      }
      settleTheme();
      throw error;
    }
  }
  async function apply(opts) {
    const saveToken = activeSave = {};
    form.setAttribute("aria-busy", "true");
    syncManualApply();
    try { await applyRequest(opts); }
    finally {
      if (activeSave === saveToken) {
        activeSave = null;
        form.setAttribute("aria-busy", "false");
        syncManualApply();
      }
    }
  }
  /**
   * @param {any} nextBinding
   * @param {{fromRecording?: boolean, startManualSeq?: number | null}} [options]
   */
  async function applyCheckedBinding(nextBinding, {fromRecording = false, startManualSeq = null} = {}) {
    try {
      await post("/api/desktop/check", {binding: nextBinding});
      await apply({useCurrentEnabled: true, binding: nextBinding, immediate: fromRecording, startManualSeq});
      if (fromRecording) paintRecordStatus("done");
    } catch (error) {
      if (fromRecording) {
        if (current?.desired) {
          setBinding(current.desired.binding);
          syncManualApply();
        }
        paintRecordStatus({error});
        return;
      }
      throw error;
    }
  }
  listen(fields.enabled, "change", () => {
    if (busy?.generation === pageGuard.current() || activeSave || !current?.supported) {
      if (current?.desired) fields.enabled.checked = Boolean(current.desired.enabled);
      return;
    }
    const desiredEnabled = Boolean(fields.enabled.checked);
    void run(async () => {
      try {
        await apply({enabled: desiredEnabled, useCurrentBinding: true, immediate: true, keepManualBinding: true});
      } catch (error) {
        if (current?.desired) fields.enabled.checked = Boolean(current.desired.enabled);
        throw error;
      }
    });
  });
  function onManualInput(event) {
    if (event.target === fields.enabled || event.target === fields.theme || event.target?.name === "ui-theme") return;
    manualEditSeq++;
    pending = null;
    recordInput.value = label(binding());
    syncManualApply();
  }
  listen(form, "input", onManualInput);
  listen(form, "change", onManualInput);
  listen(fields.key, "change", onManualInput);
  for (const m of ["ctrl", "alt", "shift"]) listen(fields[m], "change", onManualInput);
  if (manualApplyBtn) {
    listen(manualApplyBtn, "click", () => {
      const nextBinding = binding();
      const startManualSeq = manualEditSeq;
      void run(() => applyCheckedBinding(nextBinding, {fromRecording: false, startManualSeq}));
    });
  }
  function inspectLocaleSnapshot(snap, fill = false) {
    if (!snap?.desired?.binding) return {outcome: "offline"};
    render(snap, fill);
    if (!pendingLocale) return {outcome: "synced", status: snap};
    if (snap.last_locale_operation === pendingLocale.operation_id) {
      pendingLocale = null;
      return {outcome: "confirmed", status: snap};
    }
    if (snap.desired?.revision !== pendingLocale.expected_revision) {
      pendingLocale = null;
      return {outcome: "superseded", status: snap};
    }
    return {outcome: "pending", status: snap, pending: pendingLocale};
  }
  async function reconcileLocale(snap = null) {
    const pGen = pageGuard.current(), lGen = localeGuard.current(), scope = session();
    if (snap) {
      if (!isCurrent(pGen, scope) || !localeGuard.isAlive(scope, lGen)) return {outcome: "stale", status: current};
      latestAppliedClock = ++requestClock;
      return inspectLocaleSnapshot(snap);
    }
    const {stale, value} = await fetchSettings({generation: pGen, scope, valid: () => localeGuard.isAlive(scope, lGen)});
    if (!isCurrent(pGen, scope) || !localeGuard.isAlive(scope, lGen) || stale) return {outcome: "stale", status: current};
    return inspectLocaleSnapshot(value);
  }
  async function setLocalePreference(locale) {
    const pGen = pageGuard.current(), lGen = localeGuard.next(), scope = session();
    const sameLocaleGen = () => localeGuard.isAlive(scope, lGen);
    if (!scope?.active) return {ok: false, stale: true};
    if (!current?.desired?.revision) {
      const initial = await fetchSettings({allowError: true, generation: pGen, scope, valid: sameLocaleGen});
      if (!isCurrent(pGen, scope) || !sameLocaleGen()) return {ok: false, stale: true};
      if (!initial.stale && initial.value) render(initial.value, false);
    }
    const payload = pendingLocale && pendingLocale.locale === locale && pendingLocale.expected_revision === current.desired.revision
      ? pendingLocale
      : {operation_id: newUUID(), expected_revision: current.desired.revision, locale};
    pendingLocale = payload;
    try {
      const result = await post("/api/desktop/locale", payload);
      if (!isCurrent(pGen, scope) || !sameLocaleGen()) return {ok: false, stale: true};
      if (pendingLocale !== payload) return {ok: true, status: current || result};
      pendingLocale = null;
      commitWriteSnapshot(result, false);
      return {ok: true, status: result};
    } catch (error) {
      if (!isCurrent(pGen, scope) || !sameLocaleGen()) return {ok: false, stale: true};
      const hadPending = pendingLocale === payload;
      if (error?.status) {
        if (hadPending) pendingLocale = null;
        if (error.details?.desktop && hadPending) {
          commitWriteSnapshot(error.details.desktop, false);
        } else if (!error.details?.desktop) {
          const fetched = await fetchSettings({generation: pGen, scope, valid: sameLocaleGen});
          if (!isCurrent(pGen, scope) || !sameLocaleGen()) return {ok: false, stale: true};
          if (!fetched.stale && fetched.value) render(fetched.value, false);
        }
        return {ok: false, rejected: true, status: current || error.details?.desktop, error};
      }
      const fetched = await fetchSettings({generation: pGen, scope, valid: sameLocaleGen});
      if (!isCurrent(pGen, scope) || !sameLocaleGen()) return {ok: false, stale: true};
      if (fetched.stale) {
        return current?.last_locale_operation === payload.operation_id
          ? {ok: true, reconciled: true, status: current}
          : {ok: false, unknown: Boolean(pendingLocale), superseded: !pendingLocale, status: current, pending: pendingLocale, error};
      }
      const rec = inspectLocaleSnapshot(fetched.value);
      if (rec.outcome === "confirmed") return {ok: true, reconciled: true, status: rec.status};
      return {ok: false, unknown: rec.outcome !== "superseded", superseded: rec.outcome === "superseded", status: rec.status || current, pending: pendingLocale, error};
    }
  }
  function relocalize() {
    paintState();
    paintTheme();
    paintRecordStatus();
  }
  function themeSaved(base, desired) {
    if (formBaseline && !pending && formBaseline.revision === base.revision) {
      formBaseline.revision = desired.revision;
      formBaseline.theme_id = desired.theme_id;
    }
    fields.theme.value = desired.theme_id;
  }
  async function saveTheme(id) {
    const generation = pageGuard.current(), scope = session();
    if (busy?.generation === generation || !scope?.active) { paintTheme(); return; }
    const transaction = busy = {generation};
    themeError = null;
    try {
      if (!current?.desired || pendingTheme) await refresh();
      if (pendingTheme?.confirmed) return;
      if (!isCurrent(generation, scope) || !current?.desired || current.desired.theme_id === id) return;
      const base = structuredClone(current.desired), operation = newUUID();
      pendingTheme = {operation, base};
      applyTheme(id);
      const result = await post("/api/desktop/settings", {
        operation_id: operation, expected_revision: base.revision,
        enabled: base.enabled, binding: structuredClone(base.binding), theme_id: id, reset: false,
      });
      if (!isCurrent(generation, scope)) return;
      if (pendingTheme?.operation === operation) pendingTheme = null;
      commitWriteSnapshot(result, false);
      themeSaved(base, result.desired);
    } catch (error) {
      if (!isCurrent(generation, scope)) return;
      themeError = error;
      if (error?.status) pendingTheme = null;
      try { await refresh(); } catch { /* keep the error visible */ }
      if (!isCurrent(generation, scope)) return;
      applyTheme(current?.desired?.theme_id);
    } finally {
      if (busy === transaction) busy = undefined;
      if (isCurrent(generation, scope)) paintTheme();
    }
  }
  for (const radio of themeRadios) listen(radio, "change", () => { if (radio.checked) void saveTheme(radio.value); });
  listen(form, "submit", event => { event.preventDefault(); });
  listen(document.querySelector("#desktop-reset"), "click", () => run(() => {
    pending = null;
    return apply({enabled: current?.desired?.enabled, binding: current?.desired?.binding, reset: true, immediate: true});
  }));
  listen(document.querySelector("#desktop-retry"), "click", () => run(async () => {
    const generation = pageGuard.current(), scope = session();
    await endRecording();
    if (!isCurrent(generation, scope)) return;
    const value = await post("/api/desktop/retry");
    if (isCurrent(generation, scope)) commitWriteSnapshot(value);
  }));
  return {
    open: () => run(async () => {
      const generation = pageGuard.current(), scope = session();
      await endRecording();
      if (!isCurrent(generation, scope)) return;
      const fetched = await fetchSettings({allowError: true, generation, scope});
      if (!isCurrent(generation, scope)) return;
      const value = fetched.stale ? current : fetched.value;
      if (pending && (value.last_operation === pending.operation_id || value.desired.revision !== pending.expected_revision)) pending = null;
      if (!fetched.stale) inspectLocaleSnapshot(value);
      render(value, !pending);
    }),
    setLocale: setLocalePreference,
    async refresh() {
      const {stale, value} = await fetchSettings({allowError: true});
      if (stale || active() || activeSave || pending || pendingTheme) return;
      // Follow remote changes on a clean form, and clear a draft saved elsewhere.
      const draft = hasManualDraft() && hasManualDraft(value?.desired);
      inspectLocaleSnapshot(value, !draft);
      if (!draft) return;
      if (formBaseline && sameBinding(formBaseline.binding, value.desired.binding)) syncBaseline(value.desired);
      else syncImmediateFields(value.desired); // Keep the old revision for conflict detection.
    },
    reconcileLocale,
    relocalize,
    status: () => current,
    endRecording,
    closeState: () => ({
      recording: active(),
      dirty: hasManualDraft(),
      pending: Boolean(pending || pendingTheme || pendingLocale || activeSave),
      revision: [manualEditSeq, formBaseline?.revision, pending?.operation_id].join("/"),
    }),
    pendingLocale: () => pendingLocale,
    stop: () => {
      pageGuard.invalidate();
      localeGuard.invalidate();
      latestAppliedClock = ++requestClock;
      activeSave = null;
      form.setAttribute("aria-busy", "false");
      syncManualApply();
      void endRecording();
    },
  };
}
