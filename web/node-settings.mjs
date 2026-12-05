import {credentialSettings} from "./credential-settings.mjs";
import {hasKey, t, localizeError} from "./i18n.mjs";
import {legacyNetworkSettings} from "./legacy-network-settings.mjs";
import {editorOperation, newOperationID} from "./live-editors.mjs";
import {flashSaved, isRevisionConflict, setText, setTone} from "./settings-feedback.mjs";
import {$, dialog, node} from "./ui.mjs";

function settingsErrorText(error) {
  if (error?.messageKey && hasKey(error.messageKey)) {
    return localizeError(error);
  }
  return t("web.settings.save_failed");
}

export function nodeSettings({
  api,
  post,
  session,
  desktop,
  shortcut,
  autostart,
  tools,
  harnesses,
  guarded,
  refreshPeers,
  listen,
  confirm,
}) {
  const settingsDialog = $("#settings");
  const closeBtn = $("#settings-close");
  const nameInput = $("#settings-name");
  const nameSavedEl = $("#settings-name-saved");
  const nameStatusEl = $("#settings-name-status");
  const providerEl = $("#settings-provider");
  const modelOptionsEl = $("#model-options");
  const modelStatusEl = $("#model-status");
  const runtimeEl = $("#settings-runtime");
  const runtimeStatusEl = $("#runtime-status");

  let openGeneration = 0;
  let loadedData = null;
  let stateEpoch = 0;
  let readSeq = 0;
  let nameDirty = false;
  let nameSaving = false;
  let pendingName = null;
  let nameEditSeq = 0;
  let nameRevertedByEscape = false;
  let modelSaving = false;
  let renderedDefaultName = "";
  let writeChain = Promise.resolve();
  const modelRadios = new Map();

  function enqueue(fn) {
    const next = writeChain.then(fn, fn);
    writeChain = next.catch(() => {});
    return next;
  }

  function baselineNameDisplay() {
    if (!loadedData) return "";
    return loadedData.config.name_default ? renderedDefaultName : (loadedData.config.name || "");
  }

  function paintName({force = false} = {}) {
    if (!loadedData || !nameInput) return;
    if (loadedData.config.name_default) {
      renderedDefaultName = t("common.default_node_name");
    } else {
      renderedDefaultName = "";
    }
    const editingName = globalThis.document?.activeElement === nameInput && nameDirty;
    if (force || !editingName) {
      nameInput.value = baselineNameDisplay();
      nameDirty = false;
    }
  }

  function paintProvider() {
    if (!loadedData || !providerEl) return;
    const provider = loadedData.providers?.find((p) => p.id === loadedData.config.llm.provider);
    setText(providerEl, provider?.name || loadedData.config.llm.provider || "");
  }

  function paintAbout() {
    if (!loadedData) return;
    const rt = loadedData.runtimes?.find((r) => r.id === loadedData.config.agent_runtime);
    setText(runtimeEl, rt?.name || loadedData.config.agent_runtime || "");
    setText(runtimeStatusEl, t("web.settings.network.runtime_info", {
      node_id: loadedData.config.node_id,
      home: loadedData.home,
    }));
  }

  function paintModelSelection() {
    if (!loadedData) return;
    const hasKey = Boolean(loadedData.has_key);
    const currentModel = loadedData.config.llm.model;
    for (const [id, entry] of modelRadios.entries()) {
      entry.radio.checked = id === currentModel;
      entry.radio.disabled = !hasKey;
    }
    if (!hasKey) {
      setText(modelStatusEl, t("web.settings.model.model_needs_key"));
      setTone(modelStatusEl, "");
    } else if (modelStatusEl?.dataset?.tone !== "error") {
      setText(modelStatusEl, "");
      setTone(modelStatusEl, "");
    }
  }

  function renderModels() {
    if (!loadedData || !modelOptionsEl) return;
    const provider = loadedData.providers?.find((p) => p.id === loadedData.config.llm.provider);
    const models = provider?.models || [];
    const activeIDs = new Set(models);
    for (const [id, entry] of modelRadios.entries()) {
      if (!activeIDs.has(id)) {
        entry.label.remove();
        modelRadios.delete(id);
      }
    }
    for (const id of models) {
      let entry = modelRadios.get(id);
      if (!entry) {
        const label = node("label", null, "tools-radio model-option");
        const radio = document.createElement("input");
        radio.type = "radio";
        radio.name = "settings-model";
        radio.value = id;
        radio.addEventListener("change", () => {
          if (radio.checked) void selectModel(id);
        });
        const span = document.createElement("span");
        const title = node("strong", id.replace(/^[^/]+\//, ""));
        span.append(title);
        label.append(radio, span);
        entry = {label, radio, title};
        modelRadios.set(id, entry);
        modelOptionsEl.append(label);
      }
    }
    paintModelSelection();
  }

  async function reloadBaseline({preserveNameInput = false} = {}) {
    const scope = session();
    const generation = openGeneration;
    const startEpoch = stateEpoch;
    const nameSeqAtStart = nameEditSeq;
    const seq = ++readSeq;
    const data = await api("/api/settings");
    if (!scope?.active || generation !== openGeneration || startEpoch !== stateEpoch || seq !== readSeq) return;
    loadedData = data;
    const editedDuringRead = nameEditSeq !== nameSeqAtStart && !nameRevertedByEscape;
    if (!preserveNameInput && !editedDuringRead) {
      paintName({force: false});
    } else if (nameInput) {
      nameDirty = nameInput.value !== baselineNameDisplay();
    }
    paintProvider();
    renderModels();
    paintAbout();
    credential.sync();
    legacy.sync({force: false});
  }

  const credential = credentialSettings({
    api,
    post,
    listen,
    session,
    confirm,
    getBaseline: () => loadedData,
    setRevision: (rev) => { if (loadedData && rev) loadedData.revision = rev; },
    markCommitted: () => { stateEpoch++; },
    enqueue,
    reloadBaseline,
    isDialogOpen: () => Boolean(settingsDialog?.open),
    onCredentialChange: () => {
      if (modelStatusEl?.dataset?.tone === "error") {
        setText(modelStatusEl, "");
        setTone(modelStatusEl, "");
      }
      paintModelSelection();
    },
  });

  const legacy = legacyNetworkSettings({
    api,
    post,
    listen,
    session,
    confirm,
    refreshPeers,
    getBaseline: () => loadedData,
    setRevision: (rev) => { if (loadedData && rev) loadedData.revision = rev; },
    markCommitted: () => { stateEpoch++; },
    enqueue,
    reloadBaseline,
    isDialogOpen: () => Boolean(settingsDialog?.open),
  });

  async function commitName(queued = null) {
    if (!loadedData || !nameInput) return;
    const raw = queued ? queued.raw : nameInput.value;
    const seq = queued ? queued.seq : nameEditSeq;
    if (nameSaving) {
      pendingName = {raw, seq};
      return;
    }
    const trimmed = raw.trim();
    const baselineText = baselineNameDisplay();
    if (!trimmed) {
      if (nameEditSeq === seq) {
        nameInput.value = baselineText;
        nameDirty = false;
      }
      setText(nameStatusEl, t("web.settings.general.name_required"));
      setTone(nameStatusEl, "error");
      return;
    }
    if (trimmed === baselineText) {
      if (nameEditSeq === seq) {
        if (nameInput.value !== trimmed) nameInput.value = trimmed;
        nameDirty = false;
      }
      return;
    }
    const scope = session();
    const generation = openGeneration;
    nameSaving = true;
    pendingName = null;
    setText(nameStatusEl, "");
    setTone(nameStatusEl, "");
    let succeeded = false;
    let staleSuccess = false;
    try {
      await enqueue(async () => {
        if (!loadedData || !scope?.active || generation !== openGeneration) return;
        stateEpoch++;
        const result = await editorOperation(post, "settings_patch", newOperationID(), {
          settings: "node",
          expected_revision: loadedData.revision,
          name: trimmed,
        });
        if (!scope?.active) return;
        stateEpoch++;
        if (generation !== openGeneration) {
          staleSuccess = true;
          if (settingsDialog?.open) await reloadBaseline().catch(() => {});
          return;
        }
        loadedData.revision = result.revision || loadedData.revision;
        loadedData.config.name = result.name ?? trimmed;
        loadedData.config.name_default = Boolean(result.name_default);
        succeeded = true;
        if (!pendingName && (nameEditSeq === seq || nameRevertedByEscape)) {
          nameDirty = false;
          nameRevertedByEscape = false;
          paintName({force: true});
          flashSaved(nameSavedEl);
        } else {
          nameDirty = nameInput.value !== baselineNameDisplay();
        }
      });
      if ((staleSuccess && scope?.active && settingsDialog?.open) || (succeeded && scope?.active && generation === openGeneration)) {
        void Promise.resolve(refreshPeers({waitPeers: false})).catch(() => {});
      }
    } catch (error) {
      if (!scope?.active || generation !== openGeneration) return;
      const hasNewerInput = Boolean(pendingName) || (nameEditSeq !== seq && !nameRevertedByEscape);
      if (isRevisionConflict(error)) {
        await reloadBaseline({preserveNameInput: hasNewerInput});
        const hasNewerAfterReload = Boolean(pendingName) || (nameEditSeq !== seq && !nameRevertedByEscape);
        if (hasNewerAfterReload) {
          nameDirty = nameInput.value !== baselineNameDisplay();
        } else {
          nameRevertedByEscape = false;
        }
        setText(nameStatusEl, t("web.settings.conflict_reloaded"));
      } else {
        if (!hasNewerInput) {
          nameRevertedByEscape = false;
          paintName({force: true});
        }
        setText(nameStatusEl, settingsErrorText(error));
      }
      setTone(nameStatusEl, "error");
    } finally {
      nameSaving = false;
      if (pendingName && scope?.active && generation === openGeneration) {
        const nextCommit = pendingName;
        pendingName = null;
        void commitName(nextCommit);
      }
    }
  }

  async function selectModel(modelId) {
    if (!loadedData) return;
    if (!loadedData.has_key || modelSaving) {
      paintModelSelection();
      return;
    }
    if (modelId === loadedData.config.llm.model) return;
    const scope = session();
    const generation = openGeneration;
    modelSaving = true;
    setText(modelStatusEl, "");
    setTone(modelStatusEl, "");
    let succeeded = false;
    let staleSuccess = false;
    try {
      await enqueue(async () => {
        if (!loadedData || !scope?.active || generation !== openGeneration) return;
        stateEpoch++;
        const result = await editorOperation(post, "settings_patch", newOperationID(), {
          settings: "node",
          expected_revision: loadedData.revision,
          model: modelId,
        });
        if (!scope?.active) return;
        stateEpoch++;
        if (generation !== openGeneration) {
          staleSuccess = true;
          if (settingsDialog?.open) await reloadBaseline().catch(() => {});
          return;
        }
        loadedData.revision = result.revision || loadedData.revision;
        loadedData.config.llm.model = result.model ?? modelId;
        succeeded = true;
        paintModelSelection();
      });
      if ((staleSuccess && scope?.active && settingsDialog?.open) || (succeeded && scope?.active && generation === openGeneration)) {
        void credential.refreshProbe().catch(() => {});
        void Promise.resolve(refreshPeers({waitPeers: false})).catch(() => {});
      }
    } catch (error) {
      if (!scope?.active || generation !== openGeneration) return;
      if (isRevisionConflict(error)) {
        await reloadBaseline();
        setText(modelStatusEl, t("web.settings.conflict_reloaded"));
      } else {
        paintModelSelection();
        setText(modelStatusEl, settingsErrorText(error));
      }
      setTone(modelStatusEl, "error");
    } finally {
      modelSaving = false;
    }
  }

  if (nameInput) {
    listen(nameInput, "input", () => {
      nameEditSeq++;
      nameRevertedByEscape = false;
      nameDirty = nameInput.value !== baselineNameDisplay();
      if (nameStatusEl?.textContent) {
        setText(nameStatusEl, "");
        setTone(nameStatusEl, "");
      }
    });
    listen(nameInput, "blur", () => { void commitName(); });
    listen(nameInput, "keydown", (event) => {
      if (event.isComposing || event.keyCode === 229) return;
      if (event.key === "Enter") {
        event.preventDefault();
        void commitName();
        return;
      }
      if (event.key === "Escape" && (nameInput.value !== baselineNameDisplay() || pendingName || nameSaving)) {
        event.preventDefault();
        event.stopPropagation();
        nameEditSeq++;
        nameRevertedByEscape = true;
        pendingName = null;
        nameInput.value = baselineNameDisplay();
        nameDirty = false;
        setText(nameStatusEl, "");
        setTone(nameStatusEl, "");
      }
    });
  }

  function canClose() {
    return legacy.canClose();
  }

  if (closeBtn) {
    listen(closeBtn, "click", () => {
      if (canClose()) settingsDialog.close();
    });
  }
  if (settingsDialog) {
    listen(settingsDialog, "cancel", (event) => {
      if (!canClose()) event.preventDefault();
    });
  }

  async function openSettings() {
    const scope = session();
    const generation = ++openGeneration;
    const seq = ++readSeq;
    void desktop.open();
    void shortcut?.open?.();
    void autostart?.open?.();
    void tools?.open?.();
    void harnesses?.open?.();
    let data = null;
    let needTrailingReload = false;
    for (let attempt = 0; attempt < 4; attempt++) {
      const epochAtStart = stateEpoch;
      data = await api("/api/settings");
      if (!scope?.active || generation !== openGeneration || seq !== readSeq) return;
      if (epochAtStart === stateEpoch) {
        needTrailingReload = false;
        break;
      }
      needTrailingReload = true;
    }
    loadedData = data;
    stateEpoch++;
    nameDirty = false;
    nameSaving = false;
    pendingName = null;
    nameRevertedByEscape = false;
    modelSaving = false;
    setText(nameStatusEl, "");
    setTone(nameStatusEl, "");
    if (nameSavedEl) {
      nameSavedEl.classList?.remove("show");
      nameSavedEl.hidden = true;
    }
    setText(modelStatusEl, "");
    setTone(modelStatusEl, "");
    paintName({force: true});
    paintProvider();
    renderModels();
    paintAbout();
    const legacyNetworkPromise = legacy.open();
    const probePromise = credential.open();
    dialog("#settings");
    settingsDialog.scrollTop = 0;
    if (needTrailingReload) void reloadBaseline().catch(() => {});
    await Promise.allSettled([probePromise, legacyNetworkPromise]);
  }

  listen($("#settings-open"), "click", () => guarded(openSettings));

  function relocalize() {
    if (loadedData?.config?.name_default && !nameDirty && nameInput && nameInput.value === renderedDefaultName) {
      renderedDefaultName = t("common.default_node_name");
      nameInput.value = renderedDefaultName;
    }
    paintProvider();
    renderModels();
    paintAbout();
    credential.relocalize();
    legacy.relocalize();
  }

  function stop() {
    openGeneration++;
    readSeq++;
    nameDirty = false;
    nameSaving = false;
    pendingName = null;
    nameRevertedByEscape = false;
    modelSaving = false;
    credential.stop();
    legacy.stop();
  }

  listen(settingsDialog, "close", stop);
  return {open: openSettings, relocalize, stop, resume: () => settingsDialog.open ? openSettings() : undefined};
}
