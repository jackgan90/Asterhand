import {localizeError, localizeMessage, t} from "./i18n.mjs";
import {isRevisionConflict, setText, setTone} from "./settings-feedback.mjs";
import {$} from "./ui.mjs";

export function legacyNetworkSettings({
  api,
  post,
  listen,
  session,
  confirm,
  refreshPeers,
  getBaseline,
  setRevision,
  markCommitted,
  enqueue,
  reloadBaseline,
  isDialogOpen,
}) {
  const form = $("#legacy-network-form");
  const endpointEl = $("#legacy-endpoint");
  const listenEl = $("#legacy-peer-listen");
  const rootEl = $("#legacy-root");
  const saveBtn = $("#legacy-network-save");
  const dirtyEl = $("#legacy-network-dirty");
  const statusEl = $("#legacy-network-status");
  const networkStatusEl = $("#network-status");
  const tailnetBtn = $("#use-tailnet");

  let lastNetwork = null;
  let statusState = null;
  let saving = false;
  let activeSubmitted = null;
  let openGeneration = 0;
  let networkGeneration = 0;
  let savedSnapshot = null;

  function baselineValues() {
    const c = getBaseline()?.config;
    return {
      endpoint: (c?.endpoint || "").trim(),
      peer_listen: (c?.peer_listen || "").trim(),
      root: (c?.projects?.[0]?.root || "").trim(),
    };
  }

  function currentValues() {
    return {
      endpoint: (endpointEl?.value || "").trim(),
      peer_listen: (listenEl?.value || "").trim(),
      root: (rootEl?.value || "").trim(),
    };
  }

  function sameValues(a, b) {
    return a.endpoint === b.endpoint && a.peer_listen === b.peer_listen && a.root === b.root;
  }

  function editedFields() {
    const ref = savedSnapshot || baselineValues();
    const cur = currentValues();
    return {
      endpoint: cur.endpoint !== ref.endpoint,
      peer_listen: cur.peer_listen !== ref.peer_listen,
      root: cur.root !== ref.root,
    };
  }

  function isDirty() {
    if (!getBaseline()) return false;
    const reference = activeSubmitted || baselineValues();
    return !sameValues(currentValues(), reference);
  }

  function syncDirty() {
    const dirty = isDirty();
    if (saveBtn) {
      saveBtn.disabled = saving || !dirty;
      saveBtn.setAttribute("aria-busy", String(saving));
    }
    if (dirtyEl) dirtyEl.hidden = !dirty;
  }

  function paintStatusLine() {
    if (!statusState) {
      setText(statusEl, "");
      setTone(statusEl, "");
      return;
    }
    if (statusState.kind === "tailnet_filled") {
      setText(statusEl, t("web.settings.network.tailnet_filled"));
      setTone(statusEl, "");
      return;
    }
    if (statusState.kind === "saved") {
      const msg = [
        t("web.settings.legacy.saved"),
        statusState.restartRequired ? t("web.settings.saved_restart_required") : "",
      ].filter(Boolean).join(" ");
      setText(statusEl, msg);
      setTone(statusEl, "ok");
      return;
    }
    if (statusState.kind === "error") {
      setText(statusEl, statusState.text);
      setTone(statusEl, "error");
    }
  }

  function paintNetwork() {
    if (!lastNetwork) return;
    const detail = localizeMessage(lastNetwork.message_key, lastNetwork.message_args, lastNetwork.detail || "");
    setText(networkStatusEl, `${detail}${lastNetwork.ipv4 ? " · " + lastNetwork.ipv4 : ""}`);
    if (tailnetBtn) tailnetBtn.hidden = !lastNetwork.endpoint;
  }

  function sync({force = false} = {}) {
    const base = baselineValues();
    const edited = force ? {endpoint: false, peer_listen: false, root: false} : editedFields();
    if (endpointEl && (force || !edited.endpoint)) endpointEl.value = base.endpoint;
    if (listenEl && (force || !edited.peer_listen)) listenEl.value = base.peer_listen;
    if (rootEl && (force || !edited.root)) rootEl.value = base.root;
    savedSnapshot = base;
    syncDirty();
  }

  async function detectNetwork() {
    const scope = session();
    const gen = ++networkGeneration;
    const network = await api("/api/network");
    if (!scope?.active || gen !== networkGeneration) return;
    lastNetwork = network;
    paintNetwork();
  }

  if (tailnetBtn) {
    listen(tailnetBtn, "click", () => {
      if (!lastNetwork) return;
      if (endpointEl) endpointEl.value = lastNetwork.endpoint || "";
      if (listenEl) listenEl.value = lastNetwork.listen || "";
      syncDirty();
      statusState = {kind: "tailnet_filled"};
      paintStatusLine();
    });
  }

  if (form) {
    const onEdit = () => {
      if (statusState?.kind === "error" || statusState?.kind === "saved") {
        statusState = null;
        paintStatusLine();
      }
      syncDirty();
    };
    listen(form, "input", onEdit);
    listen(form, "change", onEdit);
    listen(form, "submit", (event) => {
      event.preventDefault();
      if (saving || !isDirty()) return;
      const scope = session();
      const submitGen = openGeneration;
      const edited = editedFields();
      const submitted = currentValues();
      saving = true;
      activeSubmitted = null;
      syncDirty();
      void enqueue(async () => {
        if (!scope?.active || submitGen !== openGeneration) return;
        const baseline = getBaseline();
        if (!baseline) return;
        const c = baseline.config;
        const base = baselineValues();
        const nextValues = {
          endpoint: edited.endpoint ? submitted.endpoint : base.endpoint,
          peer_listen: edited.peer_listen ? submitted.peer_listen : base.peer_listen,
          root: edited.root ? submitted.root : base.root,
        };
        activeSubmitted = nextValues;
        syncDirty();
        markCommitted?.();
        const result = await post("/api/settings", {
          expected_revision: baseline.revision,
          name: c.name,
          name_edited: !c.name_default,
          endpoint: nextValues.endpoint,
          peer_listen: nextValues.peer_listen,
          root: nextValues.root,
          agent_runtime: c.agent_runtime,
          llm: c.llm,
          key: "",
          delete_key: false,
        });
        if (!scope?.active) return;
        markCommitted?.();
        if (submitGen !== openGeneration) {
          if (isDialogOpen?.()) await reloadBaseline().catch(() => {});
          void Promise.resolve(refreshPeers({waitPeers: false})).catch(() => {});
          return;
        }
        const latest = getBaseline();
        if (!latest) return;
        if (latest !== baseline) {
          savedSnapshot = {...nextValues};
          void reloadBaseline().catch(() => {});
        } else {
          setRevision(result.revision || latest.revision);
          latest.config.endpoint = nextValues.endpoint;
          latest.config.peer_listen = nextValues.peer_listen;
          latest.config.projects = nextValues.root
            ? [{...(latest.config.projects?.[0] || {id: "workspace"}), root: nextValues.root}]
            : [];
          savedSnapshot = {...nextValues};
          sync({force: false});
        }
        statusState = {
          kind: "saved",
          restartRequired: Boolean(result.restart_required),
        };
        paintStatusLine();
        void Promise.resolve(refreshPeers({waitPeers: false})).catch(() => {});
      }).catch(async (error) => {
        if (!scope?.active || submitGen !== openGeneration) return;
        if (isRevisionConflict(error)) {
          await reloadBaseline();
          if (!scope?.active || submitGen !== openGeneration) return;
          statusState = {kind: "error", text: t("web.settings.conflict_reloaded")};
        } else {
          statusState = {kind: "error", text: localizeError(error)};
        }
        paintStatusLine();
      }).finally(() => {
        if (submitGen === openGeneration) {
          saving = false;
          activeSubmitted = null;
          syncDirty();
        }
      });
    });
  }

  function open() {
    openGeneration++;
    lastNetwork = null;
    statusState = null;
    saving = false;
    activeSubmitted = null;
    sync({force: true});
    paintStatusLine();
    return detectNetwork();
  }

  function canClose() {
    if (activeSubmitted) {
      if (sameValues(currentValues(), activeSubmitted)) return true;
      return Boolean(confirm(t("web.settings.legacy.discard_confirm")));
    }
    if (!isDirty()) return true;
    return Boolean(confirm(t("web.settings.legacy.discard_confirm")));
  }

  function stop() {
    openGeneration++;
    networkGeneration++;
    saving = false;
    activeSubmitted = null;
    statusState = null;
    savedSnapshot = null;
  }

  function relocalize() {
    paintStatusLine();
    paintNetwork();
  }

  return {open, sync, detectNetwork, canClose, stop, relocalize};
}
