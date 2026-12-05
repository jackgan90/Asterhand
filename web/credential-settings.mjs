import {localizeError, localizeMessage, t} from "./i18n.mjs";
import {isRevisionConflict, setText, setTone} from "./settings-feedback.mjs";
import {$} from "./ui.mjs";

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
  const inputEl = $("#credential-input");
  const replaceBtn = $("#credential-replace");
  const clearBtn = $("#credential-clear");
  const saveBtn = $("#credential-save");
  const cancelBtn = $("#credential-cancel");
  const statusEl = $("#credential-status");
  const probeBtn = $("#probe");
  const probeStatusEl = $("#probe-status");

  let editing = false;
  let saving = false;
  let mutationSeq = 0;
  let activeMutationId = 0;
  let mutationSent = false;
  let lastProbe = null;
  let probeTimer;
  let probeGeneration = 0;
  let openGeneration = 0;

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

  async function refreshProbe() {
    const scope = session();
    const generation = ++probeGeneration;
    const dialogGen = openGeneration;
    clearTimeout(probeTimer);
    try {
      const result = await api("/api/probe");
      if (!scope?.active || generation !== probeGeneration || dialogGen !== openGeneration) return;
      lastProbe = result;
      paintProbe();
      if (result.state === "running") {
        probeTimer = setTimeout(() => { void refreshProbe(); }, 1500);
      }
    } catch (error) {
      if (!scope?.active || generation !== probeGeneration || dialogGen !== openGeneration) return;
      if (lastProbe?.state === "running") lastProbe = {...lastProbe, state: "failed"};
      setText(probeStatusEl, localizeError(error));
      setTone(probeStatusEl, "error");
      paintCard();
    }
  }

  async function mutateCredential(payload) {
    if (saving) return;
    const scope = session();
    const generation = openGeneration;
    const myId = ++mutationSeq;
    activeMutationId = myId;
    saving = true;
    mutationSent = false;
    setText(statusEl, "");
    setTone(statusEl, "");
    paintCard();
    let needReload = false;
    let succeeded = false;
    let staleSuccess = false;
    try {
      await enqueue(async () => {
        if (!scope?.active || generation !== openGeneration || myId !== activeMutationId) return;
        mutationSent = true;
        paintCard();
        markCommitted?.();
        const res = await post("/api/settings/credential", payload);
        if (!scope?.active) return;
        markCommitted?.();
        if (generation !== openGeneration || myId !== activeMutationId) {
          staleSuccess = true;
          if (isDialogOpen?.()) await reloadBaseline().catch(() => {});
          return;
        }
        const baseline = getBaseline();
        if (baseline) {
          baseline.has_key = Boolean(res.has_key);
          if (res.revision && baseline.revision && res.revision !== baseline.revision) {
            needReload = true;
          } else if (res.revision) {
            setRevision(res.revision);
          }
        }
        if (inputEl) inputEl.value = "";
        editing = false;
        succeeded = true;
        onCredentialChange?.();
      });
      if (staleSuccess && scope?.active && isDialogOpen?.()) {
        void refreshProbe().catch(() => {});
      } else if (succeeded && scope?.active && generation === openGeneration && myId === activeMutationId) {
        if (needReload) void reloadBaseline().catch(() => {});
        void refreshProbe().catch(() => {});
      }
    } catch (error) {
      if (!scope?.active || generation !== openGeneration || myId !== activeMutationId) return;
      if (isRevisionConflict(error)) {
        await reloadBaseline();
        setText(statusEl, t("web.settings.conflict_reloaded"));
      } else {
        setText(statusEl, localizeError(error));
      }
      setTone(statusEl, "error");
    } finally {
      if (generation === openGeneration && myId === activeMutationId) {
        saving = false;
        mutationSent = false;
        paintCard();
      }
    }
  }

  async function saveKey() {
    const key = inputEl?.value.trim() || "";
    if (!key) return;
    await mutateCredential({key});
  }

  async function clearKey() {
    const baseline = getBaseline();
    if (saving || !baseline?.has_key) return;
    if (!confirm(t("web.settings.model.key_clear_confirm"))) return;
    await mutateCredential({delete: true});
  }

  function cancelEdit() {
    if (saving && mutationSent) return;
    if (saving && !mutationSent) {
      activeMutationId = ++mutationSeq;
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
      const generation = openGeneration;
      void (async () => {
        const scope = session();
        try {
          await post("/api/probe");
          if (scope?.active && generation === openGeneration) await refreshProbe();
        } catch (error) {
          if (!scope?.active || generation !== openGeneration) return;
          setText(probeStatusEl, localizeError(error));
          setTone(probeStatusEl, "error");
        }
      })();
    });
  }

  function open() {
    clearTimeout(probeTimer);
    probeGeneration++;
    openGeneration++;
    activeMutationId = ++mutationSeq;
    editing = false;
    saving = false;
    mutationSent = false;
    if (inputEl) inputEl.value = "";
    setText(statusEl, "");
    setTone(statusEl, "");
    paintCard();
    return refreshProbe();
  }

  function sync() {
    paintCard();
  }

  function stop() {
    openGeneration++;
    probeGeneration++;
    activeMutationId = ++mutationSeq;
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

  return {open, sync, stop, relocalize, refreshProbe};
}
