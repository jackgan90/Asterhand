import {localizeError, t} from "./i18n.mjs";
import {$, dialog, node} from "./ui.mjs";

const statusDelay = 1200;
const expired = until => until && Date.parse(until) <= Date.now();

export function nodePairing({post, session, listen, notice, networkInfo, enable, paired}) {
  const modal = $("#pair");
  let active, cleanup = Promise.resolve();
  const current = flow => active === flow && flow.scope?.active && modal.open;
  const disabled = flow => flow.busy || flow.loading;

  function paintCandidates(flow, online) {
    if (flow.rendered !== flow.candidates) {
      const list = $("#pair-candidates");
      list.replaceChildren();
      flow.rendered = flow.candidates;
      flow.buttons = flow.candidates.map(item => {
        const row = node("div", null, "pair-candidate");
        const label = node("div");
        label.append(node("strong", item.name), node("small", item.endpoint));
        const button = node("button", null, "secondary");
        button.type = "button";
        button.addEventListener("click", () => {
          if (button.disabled || flow.pending || !flow.candidates.includes(item) || expired(flow.until)) return;
          void submit(flow, "/api/pair", {endpoint:item.endpoint});
        });
        row.append(label, button);
        list.append(row);
        return button;
      });
    }
    flow.buttons.forEach((button, index) => {
      const item = flow.candidates[index];
      button.textContent = t(item.online ? "web.pair.connect" : "web.node.offline");
      button.disabled = disabled(flow) || !flow.listReady || !item.online || !online || expired(flow.until);
    });
  }

  function paint(flow) {
    if (!current(flow)) return;
    const pending = flow.pending;
    const online = networkInfo()?.peer_listen_state === "listening";
    $("#pair-find").hidden = Boolean(pending);
    $("#pair-check").hidden = !pending;
    $("#pair-error").hidden = !flow.error;
    $("#pair-error").textContent = flow.error ? localizeError(flow.error) : "";
    if (pending) {
      $("#pair-peer").textContent = pending.name + " · " + pending.endpoint;
      $("#pair-number").textContent = pending.number;
      const instruction = pending.finalizing ? "web.pair.finalizing" : pending.approved ? "web.pair.waiting" : "web.pair.compare";
      $("#pair-instruction").textContent = t(instruction);
      $("#pair-confirm").hidden = pending.approved;
      $("#pair-confirm").disabled = flow.busy || expired(pending.expires);
      $("#pair-reject").disabled = flow.busy || Boolean(pending.finalizing && !expired(pending.expires));
      return;
    }
    $("#pair-guide").textContent = t(online ? "web.pair.pick_hint" : "web.pair.network_hint");
    $("#pair-enable").hidden = online || networkInfo()?.development;
    $("#pair-enable").disabled = disabled(flow);
    $("#pair-refresh").hidden = !online;
    $("#pair-refresh").disabled = disabled(flow);
    $("#pair-window").textContent = flow.message ? t(flow.message) : "";
    paintCandidates(flow, online);
  }

  function schedule(flow) {
    clearTimeout(flow.timer);
    if (current(flow) && !flow.busy && (flow.pending || flow.until)) {
      flow.timer = setTimeout(() => poll(flow), statusDelay);
    }
  }

  function showStatus(flow, result) {
    if (!current(flow)) return;
    if (result?.paired && result.id) {
      flow.pending = null;
      flow.finished = true;
      modal.close();
      notice(t("web.node.pair_success"));
      paired(result);
      return;
    }
    if (result?.id && (result.finalizing || !expired(result.expires))) {
      const changed = !flow.pending || flow.pending.id !== result.id || flow.pending.approved !== result.approved ||
        flow.pending.finalizing !== result.finalizing;
      flow.pending = result;
      flow.until = null;
      if (changed || flow.error || result.finalizing) {
        flow.error = null;
        paint(flow);
      }
    } else if (flow.pending || expired(flow.until)) {
      flow.error = null;
      flow.message = flow.pending && !expired(flow.pending.expires) ? "web.pair.cancelled" : "web.pair.expired";
      flow.pending = flow.until = null;
      flow.candidates = [];
      paint(flow);
    } else if (flow.error && flow.error === flow.pollError) {
      flow.error = null;
      paint(flow);
    }
  }

  async function poll(flow) {
    if (!current(flow) || flow.busy || flow.polling) return;
    flow.polling = true;
    const revision = flow.revision;
    try {
      const result = await post("/api/pair/status");
      if (revision === flow.revision) showStatus(flow, result);
    } catch (error) {
      if (revision === flow.revision) {
        flow.error = flow.pollError = error;
        paint(flow);
      }
    } finally {
      flow.polling = false;
      schedule(flow);
    }
  }

  async function find(flow, turnOn = false) {
    if (!current(flow) || disabled(flow) || flow.pending) return;
    flow.loading = true;
    flow.error = null;
    flow.message = "web.pair.searching";
    // Keep the previous rows mounted until discovery returns a new list.
    flow.listReady = false;
    const revision = ++flow.revision;
    let listing = false;
    clearTimeout(flow.timer);
    paint(flow);
    try {
      await cleanup;
      if (!current(flow)) return;
      if (turnOn) await enable();
      if (!current(flow) || networkInfo()?.peer_listen_state !== "listening") {
        flow.message = "";
        return;
      }
      flow.window = post("/api/pair/window");
      const {until, pending} = await flow.window;
      if (!current(flow)) return;
      if (pending?.id) {
        showStatus(flow, pending);
        return;
      }
      flow.until = until;
      void poll(flow);
      listing = true;
      const candidates = await post("/api/pair/candidates");
      if (!current(flow) || revision !== flow.revision || flow.pending || !flow.until) return;
      flow.candidates = candidates || [];
      flow.listReady = true;
      flow.message = flow.candidates.length ? "web.pair.discoverable" : "web.pair.empty";
    } catch (error) {
      if (!current(flow) || revision !== flow.revision || (listing && (flow.pending || !flow.until))) return;
      flow.message = "";
      flow.error = error;
    } finally {
      flow.loading = false;
      paint(flow);
      schedule(flow);
    }
  }

  async function submit(flow, path, body) {
    if (!current(flow) || flow.busy) return;
    flow.busy = true;
    flow.revision++;
    flow.error = null;
    clearTimeout(flow.timer);
    paint(flow);
    try {
      flow.write = post(path, body);
      const result = await flow.write;
      if (!current(flow)) return;
      if (body.reject && !result?.paired) {
        flow.pending = null;
        modal.close();
      } else showStatus(flow, result);
    } catch (error) {
      flow.error = error;
    } finally {
      flow.busy = false;
      paint(flow);
      schedule(flow);
    }
  }

  function start() {
    const scope = session();
    if (!scope?.active || active) return;
    const flow = active = {scope, revision:0, candidates:[], busy:false, loading:false};
    dialog("#pair");
    void find(flow);
  }

  function stop() {
    const flow = active;
    active = null;
    if (!flow) return;
    clearTimeout(flow.timer);
    if (!flow.scope?.active || !flow.window || flow.finished) return;
    // Finish any outstanding begin/decision first. A delayed close must not
    // cancel the next dialog or leave an unseen request on the other device.
    cleanup = (async () => {
      await flow.window.catch(() => {});
      const latest = await flow.write?.catch(() => null);
      if (!flow.scope.active) return;
      const pending = latest || flow.pending;
      if (pending?.id && !pending.paired && !pending.finalizing) {
        await post("/api/pair/decision", {id:pending.id, reject:true}).catch(() => {});
      }
      if (flow.scope.active) await post("/api/pair/window", {close:true});
    })().catch(() => {});
  }

  function decide(reject) {
    const flow = active;
    if (!flow?.pending || (!reject && (flow.pending.approved || expired(flow.pending.expires)))) return;
    void submit(flow, "/api/pair/decision", {id:flow.pending.id, reject});
  }

  listen($("#pair-open"), "click", start);
  listen($("#pair-enable"), "click", () => { if (active) void find(active, true); });
  listen($("#pair-refresh"), "click", () => { if (active) void find(active); });
  listen($("#pair-reject"), "click", () => decide(true));
  listen($("#pair-confirm"), "click", () => decide(false));
  listen(modal, "close", stop);
  return {stop, resume:() => { if (modal.open) start(); }, relocalize:() => { if (active) paint(active); }};
}
