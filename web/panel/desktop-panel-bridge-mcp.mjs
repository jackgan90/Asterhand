/**
 * @typedef {import("../../types/workers.d.ts").PanelTransport} PanelTransport
 * @typedef {{
 *   onContext: (context: Record<string, any>) => void,
 *   onUpdate: (data: any) => void,
 *   onClose: () => void,
 *   lostMessage: () => string,
 *   getLocale: () => string,
 * }} ViewCallbacks
 */

export const panelURI = "ui://asterhand/codex/panel-v1.html";

/** @param {ViewCallbacks} callbacks */
export function createMCPAppTransport(callbacks, host = window) {
  return createPanelBridge(callbacks, host).attach(callbacks);
}

// Preserve omitted fields, but replace the whole variables palette on an
// explicit change (including an empty palette).
function mergeContext(base, update) {
  const merged = {...base, ...update};
  if (update.styles) merged.styles = {...base.styles, ...update.styles};
  return merged;
}

/**
 * One listener and request sequence for the lifetime of the document.
 * @param {Pick<ViewCallbacks,"onContext"|"onClose"|"lostMessage">} bootstrap
 * @param {Window} [host]
 * @param {Array<"inline" | "fullscreen">} [availableDisplayModes]
 */
export function createPanelBridge(bootstrap, host = window, availableDisplayModes = ["inline", "fullscreen"]) {
  /** @type {ViewCallbacks | undefined} */
  let view;
  /** @type {Promise<void> | undefined} */
  let handshake;
  /** @type {Record<string, any>} */
  let context = {};
  let connected = false, delivered = false;
  let firstDispatch, latestHost;
  let seq = 0, closed = false;
  /** @type {Map<number, (msg: any) => void>} */
  const pending = new Map();
  const send = msg => host.parent.postMessage({jsonrpc: "2.0", ...msg}, "*");
  const disconnected = () => new Error((view || bootstrap).lostMessage());

  function dispose() {
    if (closed) return;
    closed = true;
    host.removeEventListener("message", receive);
    for (const reply of pending.values()) reply({error: disconnected()});
    pending.clear();
    context = {};
    firstDispatch = latestHost = undefined;
  }

  function receive(event) {
    const msg = event.data;
    if (closed || event.source !== host.parent || msg?.jsonrpc !== "2.0") return;
    if (!msg.method) return pending.get(msg.id)?.(msg);
    switch (msg.method) {
      case "ui/notifications/host-context-changed":
        if (delivered) view?.onContext(msg.params || {});
        else {
          context = mergeContext(context, msg.params || {});
          if (!view) bootstrap.onContext(context);
        }
        break;
      case "ui/notifications/tool-result": {
        const payload = msg.params?.structuredContent;
        const data = msg.params?.isError || payload?.error ? undefined : payload?.data;
        if (delivered) view?.onUpdate(data);
        else {
          if (data?.host) latestHost = data.host;
          if (!firstDispatch && typeof data?.worker_id === "string" && data.worker_id &&
              typeof data.turn_id === "string" && data.turn_id) {
            firstDispatch = {worker_id: data.worker_id, turn_id: data.turn_id};
          }
        }
        break;
      }
      case "ping":
        send({id: msg.id, result: {}});
        break;
      case "ui/resource-teardown":
        dispose();
        send({id: msg.id, result: {}});
        (view || bootstrap).onClose();
        break;
    }
  }
  host.addEventListener("message", receive);

  function rpc(method, params, timeout) {
    if (closed) return Promise.reject(disconnected());
    const id = ++seq;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        pending.delete(id);
        reject(method === "resources/read" ? new ReadTimeout() : disconnected());
      }, timeout);
      pending.set(id, msg => {
        clearTimeout(timer);
        pending.delete(id);
        if (msg.error) reject(msg.error);
        else resolve(msg.result);
      });
      try {
        send({id, method, params});
      } catch (error) {
        pending.delete(id);
        clearTimeout(timer);
        reject(error);
      }
    });
  }

  async function initialize() {
    const result = await rpc("ui/initialize", {
      appInfo: {name: "Asterhand", version: "1.0.0"},
      appCapabilities: {availableDisplayModes},
      protocolVersion: "2026-01-26",
    }, 12000);
    if (closed) throw disconnected();
    context = mergeContext(result.hostContext || {}, context);
    if (!view) bootstrap.onContext(context);
    send({method: "ui/notifications/initialized", params: {}});
    connected = true;
  }

  function connect() {
    if (closed) return Promise.reject(disconnected());
    // Share an active or successful handshake, but let a later refresh retry a failure.
    return handshake ??= initialize().catch(error => {
      handshake = undefined;
      throw error;
    });
  }

  async function connectView() {
    await connect();
    if (closed || !view) throw disconnected();
    if (delivered) return;
    delivered = true;
    view.onContext(context);
    if (firstDispatch || latestHost) {
      view.onUpdate({...firstDispatch, ...(latestHost ? {host: latestHost} : {})});
    }
    firstDispatch = latestHost = undefined;
    context = {};
  }

  async function readResource(uri) {
    if (!connected || uri !== panelURI) throw disconnected();
    return rpc("resources/read", {uri}, 15000);
  }

  async function call(name, args, timeout) {
    try {
      const result = await rpc("tools/call", {name, arguments: args}, timeout);
      const payload = result?.structuredContent;
      if (payload?.error) throw payload.error;
      if (result?.isError || !payload?.data) throw disconnected();
      return payload.data;
    } catch (error) {
      const code = error?.code;
      const message = typeof error?.message === "string" ? error.message : "";
      // A write may be denied or the optional form tool may disappear while
      // logs remain authorized. The next read detects a broader loss of access.
      const missing = code === -32601 || /unknown tool|tool not found|no such tool|unknown mcp server|has no enabled mcp app/i.test(message);
      const readDenied = name === "panel_read" && (
        code === "forbidden" ||
        code === "permission_denied" ||
        /\bpermission_denied\b/i.test(message)
      );
      if (readDenied || code === "toolset_disabled" || code === "unauthorized" ||
          (name !== "panel_review" && missing)) {
        dispose();
        view?.onClose();
      }
      throw error;
    }
  }

  /** @param {ViewCallbacks} callbacks @returns {PanelTransport} */
  function attach(callbacks) {
    if (closed || view) throw disconnected();
    view = callbacks;
    return {
      connect: connectView,
      dispose,
      collapseInline() {
        if (!connected || closed || availableDisplayModes.includes("inline")) return;
        send({method: "ui/notifications/size-changed", params: {width: host.innerWidth, height: 0}});
      },
      read: args => call("panel_read", args, 15000),
      write: args => call("panel_action", args, 35000),
      // The host waits up to 50 seconds for the human. Only it collects a decision.
      review: ({turn_id, request_id}) => call("panel_review", {turn_id, request_id, locale: callbacks.getLocale()}, 65000),
    };
  }

  return {connect, readResource, attach, dispose};
}

class ReadTimeout extends Error {}
export function isReadTimeout(error) {
  return error instanceof ReadTimeout;
}
