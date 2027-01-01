import {localizeError, localizeMessage, t} from "./sharedweb/i18n.mjs";
import {createRequestGuard, isRevisionConflict} from "./settings-async.mjs";
import {setText, setTone} from "./settings-feedback.mjs";
import {$} from "./sharedweb/ui.mjs";

const probeKeys = {
  not_run: "web.settings.probe.not_run",
  running: "web.settings.probe.running",
  passed: "web.settings.probe.passed",
  failed: "web.settings.probe.failed",
  stale: "web.settings.probe.stale",
};

export function credentialSettings({
  api,
  post,
  listen,
  session,
  confirm,
  getBaseline,
  setRevision,
  markCommitted,
  enqueue,
  reloadBaseline,
  isDialogOpen,
  onCredentialChange,
}) {
  const viewEl = $("#credential-view");
  const editEl = $("#credential-edit");
  const inputEl = /** @type {HTMLInputElement | null} */ ($("#credential-input"));
  const replaceBtn = /** @type {HTMLButtonElement | null} */ ($("#credential-replace"));
  const clearBtn = /** @type {HTMLButtonElement | null} */ ($("#credential-clear"));
  const saveBtn = /** @type {HTMLButtonElement | null} */ ($("#credential-save"));
  const cancelBtn = /** @type {HTMLButtonElement | null} */ ($("#credential-cancel"));
  const statusEl = $("#credential-status");
  const probeBtn = /** @type {HTMLButtonElement | null} */ ($("#probe"));
  const probeStatusEl = $("#probe-status");

  let editing = false;
  let editCredentialRevision;
  let saving = false;
  let mutationSent = false;
  /** @type {any} */
  let lastProbe = null;
  let probeTimer;
  let visible = true, refreshNeeded = false, editVersion = 0;
  const openGuard = createRequestGuard(session);
  const probeGuard = createRequestGuard(session);
  const mutationGuard = createRequestGuard(session);

  function paintCard() {
    const baseline = getBaseline();
    const hasKey = Boolean(baseline?.has_key);
    const showEdit = !hasKey || editing || Boolean(inputEl?.value);
    if (viewEl) viewEl.hidden = showEdit;
    if (editEl) editEl.hidden = !showEdit;
    if (cancelBtn) {
      cancelBtn.hidden = !hasKey || !showEdit;
      cancelBtn.disabled = saving && mutationSent;
    }
    if (saveBtn) {
      saveBtn.disabled = saving || !inputEl?.value.trim();
      saveBtn.setAttribute("aria-busy", String(saving));
    }
    if (replaceBtn) replaceBtn.disabled = saving;
    if (clearBtn) clearBtn.disabled = saving;
    if (probeBtn) probeBtn.disabled = !hasKey || lastProbe?.state === "running";
  }

  function paintProbe() {
    if (!lastProbe) return;
    const base = t(probeKeys[lastProbe.state] || probeKeys.not_run);
    const errText = localizeMessage(lastProbe.message_key, lastProbe.message_args, lastProbe.error || "");
    setText(probeStatusEl, base + (errText ? ` ${errText}` : ""));
    setTone(probeStatusEl, {passed: "ok", failed: "error", running: "warn"}[lastProbe.state] || "muted");
    paintCard();
  }

  function setVisible(next) {
    if (next === visible) return;
    visible = next;
    clearTimeout(probeTimer);
    if (visible && (refreshNeeded || lastProbe?.state === "running")) void refreshProbe();
  }

  async function refreshProbe() {
    refreshNeeded = !visible;
    if (!visible) return;
    const scope = session();
    const generation = probeGuard.next();
    const dialogGen = openGuard.current();
    clearTimeout(probeTimer);
    try {
      const result = await api("/api/probe");
      if (!probeGuard.isAlive(scope, generation) || !openGuard.isAlive(scope, dialogGen)) return;
      lastProbe = result;
      paintProbe();
      if (visible && result.state === "running") {
        probeTimer = setTimeout(() => { void refreshProbe(); }, 1500);
      }
    } catch (error) {
      if (!probeGuard.isAlive(scope, generation) || !openGuard.isAlive(scope, dialogGen)) return;
      if (lastProbe?.state === "running") lastProbe = {...lastProbe, state: "failed"};
      setText(probeStatusEl, localizeError(error));
      setTone(probeStatusEl, "error");
      paintCard();
    }
  }

  async function mutateCredential(payload) {
    if (saving) return;
    const scope = session();
    const generation = openGuard.current();
    const myId = mutationGuard.next();
    saving = true;
    mutationSent = false;
    setText(statusEl, "");
    setTone(statusEl, "");
    paintCard();
    let needReload = false;
    let succeeded = false;
    let staleSuccess = false;
    const stillActive = () => openGuard.isAlive(scope, generation) && mutationGuard.isAlive(scope, myId);
    try {
      await enqueue(async () => {
        if (!stillActive()) return;
        mutationSent = true;
        paintCard();
        markCommitted?.();
        const res = await post("/api/settings/credential", payload);
        if (!scope?.active) return;
        markCommitted?.();
        if (!stillActive()) {
          staleSuccess = true;
          if (isDialogOpen?.()) await reloadBaseline().catch(() => {});
          return;
        }
        const baseline = getBaseline();
        if (baseline) {
          baseline.has_key = Boolean(res.has_key);
          baseline.credential_revision = res.credential_revision;
          if (res.revision && baseline.revision && res.revision !== baseline.revision) {
            needReload = true;
          } else if (res.revision) {
            setRevision(res.revision);
          }
        }
        if (inputEl) inputEl.value = "";
        editing = false;
        editCredentialRevision = undefined;
        succeeded = true;
        onCredentialChange?.();
      });
      if (staleSuccess && scope?.active && isDialogOpen?.()) {
        void refreshProbe().catch(() => {});
      } else if (succeeded && stillActive()) {
        if (needReload) void reloadBaseline().catch(() => {});
        void refreshProbe().catch(() => {});
      }
    } catch (error) {
      if (!stillActive()) return;
      if (isRevisionConflict(error, "err.app.credential_conflict")) {
        await reloadBaseline();
        if (!stillActive()) return;
        editCredentialRevision = getBaseline()?.credential_revision;
        setText(statusEl, t("web.settings.conflict_reloaded"));
      } else {
        setText(statusEl, localizeError(error));
      }
      setTone(statusEl, "error");
    } finally {
      if (generation === openGuard.current() && myId === mutationGuard.current()) {
        saving = false;
        mutationSent = false;
        paintCard();
      }
    }
  }

  async function saveKey() {
    const key = inputEl?.value.trim() || "";
    const baseline = getBaseline();
    if (!key || !baseline) return;
    await mutateCredential({key, expected_credential_revision: editCredentialRevision ?? baseline.credential_revision});
  }

  async function clearKey() {
    const baseline = getBaseline();
    if (saving || !baseline?.has_key) return;
    const scope = session(), generation = openGuard.current();
    const revision = baseline.revision, edit = editVersion, mutation = mutationGuard.current();
    const credential = baseline.credential_revision;
    const target = baseline.config?.node_id, provider = baseline.config?.llm?.provider;
    if (!await confirm(t("web.settings.model.key_clear_confirm"))) return;
    const latest = getBaseline();
    if (!openGuard.isAlive(scope, generation) || !isDialogOpen() || editing || editVersion !== edit ||
        saving || mutationGuard.current() !== mutation || !latest?.has_key || latest.revision !== revision ||
        latest.config?.node_id !== target || latest.config?.llm?.provider !== provider) return;
    if (latest.credential_revision !== credential) {
      setText(statusEl, t("web.settings.conflict_reloaded"));
      setTone(statusEl, "error");
      return;
    }
    await mutateCredential({delete: true, expected_credential_revision: credential});
  }

  function cancelEdit() {
    if (saving && mutationSent) return;
    editCredentialRevision = undefined;
    if (saving && !mutationSent) {
      mutationGuard.invalidate();
      saving = false;
      mutationSent = false;
    }
    editing = false;
    if (inputEl) inputEl.value = "";
    setText(statusEl, "");
    setTone(statusEl, "");
    paintCard();
  }

  if (replaceBtn) {
    listen(replaceBtn, "click", () => {
      editing = true;
      editCredentialRevision = getBaseline()?.credential_revision;
      setText(statusEl, "");
      setTone(statusEl, "");
      paintCard();
      inputEl?.focus();
    });
  }
  if (cancelBtn) {
    listen(cancelBtn, "click", cancelEdit);
  }
  if (inputEl) {
    listen(inputEl, "input", () => {
      editVersion++;
      editCredentialRevision ??= getBaseline()?.credential_revision;
      if (saveBtn) saveBtn.disabled = saving || !inputEl.value.trim();
      if (statusEl?.textContent) {
        setText(statusEl, "");
        setTone(statusEl, "");
      }
    });
    listen(inputEl, "keydown", (event) => {
      if (event.isComposing || event.keyCode === 229) return;
      if (event.key === "Enter") {
        event.preventDefault();
        void saveKey();
        return;
      }
      if (event.key === "Escape" && getBaseline()?.has_key && (editing || inputEl.value)) {
        if (saving && mutationSent) return;
        event.preventDefault();
        event.stopPropagation();
        cancelEdit();
      }
    });
  }
  if (saveBtn) listen(saveBtn, "click", () => { void saveKey(); });
  if (clearBtn) listen(clearBtn, "click", () => { void clearKey(); });
  if (probeBtn) {
    listen(probeBtn, "click", () => {
      const generation = openGuard.current();
      void (async () => {
        const scope = session();
        try {
          await post("/api/probe");
          if (openGuard.isAlive(scope, generation)) await refreshProbe();
        } catch (error) {
          if (!openGuard.isAlive(scope, generation)) return;
          setText(probeStatusEl, localizeError(error));
          setTone(probeStatusEl, "error");
        }
      })();
    });
  }

  function open() {
    editCredentialRevision = undefined;
    clearTimeout(probeTimer);
    probeGuard.invalidate();
    openGuard.invalidate();
    mutationGuard.invalidate();
    editing = false;
    saving = false;
    mutationSent = false;
    if (inputEl) inputEl.value = "";
    setText(statusEl, "");
    setTone(statusEl, "");
    paintCard();
    return refreshProbe();
  }

  function sync({probeStale = false} = {}) {
    if (probeStale) {
      // A late GET for the previous model or key must not restore its result.
      probeGuard.invalidate();
      clearTimeout(probeTimer);
      lastProbe = null;
      setText(probeStatusEl, "");
      setTone(probeStatusEl, "");
      void refreshProbe();
    }
    paintCard();
  }

  function stop() {
    openGuard.invalidate();
    probeGuard.invalidate();
    mutationGuard.invalidate();
    clearTimeout(probeTimer);
    editing = false;
    saving = false;
    mutationSent = false;
    if (inputEl) inputEl.value = "";
    setText(statusEl, "");
    setTone(statusEl, "");
  }

  function relocalize() {
    paintProbe();
  }

  return {
    open, sync, stop, relocalize, refreshProbe, setVisible,
    closeState: () => ({sensitive: Boolean(inputEl?.value), pending: saving, revision: editVersion}),
  };
}
