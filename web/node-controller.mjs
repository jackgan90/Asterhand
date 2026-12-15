import {localizeMessage, t} from "./i18n.mjs";
import {nodePairing} from "./node-pairing.mjs";
import {$, node} from "./ui.mjs";

export function displayNodeName(info, fallback = "") {
  if (info?.name_default) return t("common.default_node_name");
  return fallback || info?.name || "";
}

function permission(peer) {
  if (!peer.allow_chat) return "none";
  return peer.allow_execute ? "execute" : "chat";
}

function remotePermission(peer) {
  const remote = peer.info;
  if (peer.local || typeof remote?.allow_chat !== "boolean" || typeof remote.allow_execute !== "boolean") return "";
  const access = t(!remote.allow_chat ? "web.device.remote_blocked" :
    remote.allow_execute ? "web.device.remote_execute" : "web.device.remote_chat");
  return peer.online ? access : t("web.device.remote_cached", {access});
}

export function nodeController({api, post, session, guarded, notice, actions, listen, infoChanged}) {
  let info, peers = [], selected = "", afterPair = "", snapshotGeneration = 0, mutationVersion = 0;
  let switching = false, saving = false, lastList, liveProbe = null, hasPeerSnapshot = false;
  const pairing = nodePairing({
    post, session, listen, notice,
    networkInfo:() => info,
    enable:() => switchNetwork(true),
    paired:result => {
      afterPair = result.endpoint;
      mutationVersion++;
      void guarded(() => refreshPeers());
    },
  });

  function paintList(devices) {
    const items = devices.map(p => ({
      id:p.id, name:p.name, endpoint:p.endpoint, online:p.online, local:p.local,
      status:t(p.online ? "web.node.online" : "web.node.offline"),
      tag:p.local ? t("web.node.local_tag") : "",
    }));
    const key = JSON.stringify([items, selected]);
    if (lastList === key) return;
    lastList = key;
    const root = $("#nodes");
    const focusID = document.activeElement?.dataset?.nodeId;
    root.replaceChildren();
    for (const p of items) {
      const card = node("button", null, "node");
      card.type = "button";
      card.dataset.nodeId = p.id;
      card.title = p.name + " · " + p.status + (p.endpoint ? " · " + p.endpoint : "");
      card.setAttribute("aria-pressed", String(p.id === selected));
      const dot = node("span", null, p.online ? "dot" : "dot off");
      dot.setAttribute("aria-label", p.status);
      card.append(dot, node("span", p.name, "node-name"));
      if (p.local) card.append(node("span", p.tag, "node-tag"));
      card.addEventListener("click", () => {
        selected = p.id;
        afterPair = "";
        paint();
      });
      root.append(card);
      if (focusID === p.id) card.focus();
    }
  }

  function paint() {
    if (!info) return;
    const devices = [
      {id:info.node_id, name:displayNodeName(info), endpoint:info.endpoint, online:true, local:true, info},
      ...peers.filter(p => !p.revoked).map(p => ({...p, name:displayNodeName(p.info, p.name)})),
    ];
    const choice = devices.find(p => p.id === selected) || devices[0];
    selected = choice.id;
    paintList(devices);
    const panel = $("#node-warning");
    const warning = info.development && info.peer_listen_state === "listening" ? "" :
      localizeMessage(info.network_warning_key, null, info.network_warning || "");
    panel.textContent = warning || localizeMessage(choice.error_key, choice.error_args, choice.error || "");
    panel.hidden = !panel.textContent;

    $("#node-title").textContent = choice.name;
    $("#node-kind").textContent = t(choice.local ? "web.node.local_tag" : "web.device.paired");
    const chat = choice.info?.capabilities?.chat;
    const detail = chat?.available === false ? localizeMessage(chat.message_key, chat.message_args, chat.detail || "") : "";
    $("#node-summary").textContent = [t(choice.online ? "web.node.online" : "web.node.offline"),
      choice.endpoint, choice.online ? detail : ""].filter(Boolean).join(" · ");
    $("#pair-open").disabled = switching;
    $('[data-tab-target="hotkey"]').hidden = Boolean(info.development);
    $("#local-network").hidden = !choice.local;
    $("#peer-permissions").hidden = Boolean(choice.local);
    const remote = $("#peer-remote-access");
    remote.textContent = remotePermission(choice);
    remote.hidden = !remote.textContent;
    if (choice.local) {
      const toggle = $("#network-switch");
      toggle.hidden = Boolean(info.development);
      toggle.disabled = switching;
      toggle.checked = ["listening", "degraded"].includes(info.peer_listen_state);
      $("#network-status").textContent = t(info.development ? "web.device.dev" :
        toggle.checked ? "web.device.enabled" : "web.device.disabled");
      $("#node-chat-hint").textContent = t(info.development ? "web.device.dev_chat" : "web.device.open_chat");
    } else {
      $("#peer-permission-hint").textContent = t("web.device.permission_hint", {name:choice.name});
      const shown = saving && saving.id === choice.id ? saving : choice;
      $("#peer-access").value = permission(shown);
      $("#peer-access").disabled = Boolean(saving);
      const execution = permission(shown) === "execute";
      $("#peer-approval-row").hidden = !execution;
      $("#peer-approval-hint").textContent = t("web.device.approve_hint", {name:choice.name});
      $("#peer-approve").checked = execution && Boolean(shown.allow_approve);
      $("#peer-approve").disabled = !execution || Boolean(saving);
      $("#peer-revoke").disabled = Boolean(saving);
    }
  }

  function selectAfterPair(list) {
    if (!afterPair) return;
    const match = list.find(p => !p.revoked && p.endpoint === afterPair);
    if (match) {
      selected = match.id;
      afterPair = "";
    }
  }

  function peerStateSignature(list) {
    return JSON.stringify(list.map(p => [
      p.id, p.revision || "", Boolean(p.revoked), Boolean(p.allow_chat), Boolean(p.allow_execute), Boolean(p.allow_approve),
    ]));
  }

  function applyCachedPeers(cached) {
    const changed = hasPeerSnapshot && peerStateSignature(peers) !== peerStateSignature(cached);
    hasPeerSnapshot = true;
    if (changed) {
      mutationVersion++;
      if (liveProbe) liveProbe.rerun = true;
    }
    const previous = new Map(peers.map(p => [p.id, p]));
    const disabled = info?.peer_listen_state === "disabled";
    peers = cached.map(p => {
      const prev = previous.get(p.id);
      if (!prev || prev.revoked || p.revoked || disabled || prev.revision !== p.revision) return p;
      return {
        ...p,
        online: prev.online,
        error: prev.error,
        error_key: prev.error_key,
        error_args: prev.error_args,
      };
    });
    selectAfterPair(peers);
    paint();
  }

  function applyLivePeers(nextPeers, startedVersion) {
    hasPeerSnapshot = true;
    if (mutationVersion === startedVersion) {
      peers = nextPeers;
    } else {
      // A local permission change, revoke, incoming pair, or network switch
      // happened while this probe was in flight (in this tab or another tab).
      // Merge only remote-observed status fields for matching revisions so
      // newer local writes are never overwritten or resurrected.
      const observed = new Map(nextPeers.map(p => [p.id, p]));
      peers = peers.map(p => {
        const fresh = observed.get(p.id);
        if (!fresh || p.revoked || fresh.revoked || fresh.revision !== p.revision) return p;
        return {
          ...p,
          name: fresh.name,
          endpoint: fresh.endpoint,
          online: fresh.online,
          info: fresh.info,
          checked: fresh.checked,
          error: fresh.error,
          error_key: fresh.error_key,
          error_args: fresh.error_args,
        };
      });
    }
    selectAfterPair(peers);
    paint();
  }

  function startLiveProbe(scope) {
    if (liveProbe && liveProbe.scope === scope) {
      if (mutationVersion !== liveProbe.version) liveProbe.rerun = true;
      return liveProbe.promise;
    }
    const probe = {scope, version: mutationVersion, rerun: false};
    probe.promise = api("/api/peers").then(nextPeers => {
      if (!scope?.active || liveProbe !== probe || !Array.isArray(nextPeers)) return;
      applyLivePeers(nextPeers, probe.version);
    }).finally(() => {
      const shouldRerun = probe.rerun && scope?.active;
      if (liveProbe === probe) liveProbe = null;
      if (shouldRerun) void startLiveProbe(scope).catch(() => {});
    });
    liveProbe = probe;
    return probe.promise;
  }

  async function refreshPeers({waitPeers = true} = {}) {
    const scope = session(), generation = ++snapshotGeneration;
    const nextInfo = await api("/api/info");
    if (!scope?.active || generation !== snapshotGeneration) return;
    info = nextInfo;
    infoChanged?.();
    paint();
    const cached = await api("/api/peers?cached=1").catch(() => null);
    if (!scope?.active || generation !== snapshotGeneration) return;
    if (Array.isArray(cached)) applyCachedPeers(cached);
    const live = startLiveProbe(scope);
    if (waitPeers) await live;
    else void live.catch(() => {});
  }

  async function switchNetwork(enabled) {
    const scope = session();
    if (!scope?.active || switching || info?.development) return;
    switching = true;
    paint();
    try {
      const result = await post("/api/network/switch", {enabled});
      if (!scope.active) return;
      snapshotGeneration++;
      mutationVersion++;
      info = result;
      infoChanged?.();
      void guarded(() => refreshPeers());
    } finally {
      if (scope.active) {
        switching = false;
        paint();
      }
    }
  }

  async function updatePeer(access, approval) {
    const scope = session(), peer = peers.find(p => p.id === selected && !p.revoked);
    if (!peer || saving || !scope?.active) return;
    const name = displayNodeName(peer.info, peer.name);
    const revoke = access === "revoke";
    const approvalOnly = approval !== undefined;
    const same = access === permission(peer);
    if ((approvalOnly ? !same || access !== "execute" || approval === Boolean(peer.allow_approve) : same) ||
        (revoke && !actions.confirm(t("web.node.revoke_confirm", {name}))) ||
        (!same && access === "execute" && !actions.confirm(t("web.device.confirm_tools", {name})))) {
      paint();
      return;
    }
    const target = {id:peer.id, revision:peer.revision};
    // Keep showing the proposed settings while the write is pending. A
    // refresh or a switch to another device must not move its controls.
    saving = revoke ? peer : {...target, allow_chat:access !== "none", allow_execute:access === "execute",
      allow_approve:access === "execute" && (approval ?? true)};
    paint();
    try {
      if (revoke) await api("/api/peers", {method:"DELETE", body:JSON.stringify(target)});
      else {
        const updated = await post("/api/peers", saving);
        if (!scope.active) return;
        peers = peers.map(p => p.id === peer.id && p.revision === peer.revision ?
          {...p, revision:updated.revision, allow_chat:updated.allow_chat, allow_execute:updated.allow_execute,
            allow_approve:updated.allow_approve} : p);
      }
      if (!scope.active) return;
      snapshotGeneration++;
      mutationVersion++;
      if (revoke) peers = peers.filter(p => p.id !== peer.id);
      else notice(t("web.settings.saved_mark"));
    } catch (error) {
      if (scope.active) void guarded(() => refreshPeers());
      throw error;
    } finally {
      if (scope.active) {
        saving = false;
        paint();
      }
    }
  }

  listen($("#network-switch"), "change", () => guarded(() => switchNetwork($("#network-switch").checked)));
  listen($("#peer-access"), "change", () => guarded(() => updatePeer($("#peer-access").value)));
  listen($("#peer-approve"), "change", () => guarded(() => updatePeer("execute", $("#peer-approve").checked)));
  listen($("#peer-revoke"), "click", () => guarded(() => updatePeer("revoke")));
  return {
    refresh:refreshPeers,
    relocalize:() => { paint(); pairing.relocalize(); },
    selection:() => ({info, peers}),
    resume:pairing.resume,
    stop() {
      snapshotGeneration++;
      mutationVersion++;
      liveProbe = null;
      hasPeerSnapshot = false;
      switching = saving = false;
      pairing.stop();
    },
  };
}
