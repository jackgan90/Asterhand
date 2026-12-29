import {getLocale, t} from "./i18n.mjs";

/**
 * @typedef {import("../types/workers.d.ts").PanelTransport} PanelTransport
 */

/**
 * MCP Apps JSON-RPC postMessage transport for embedding desktop panels inside
 * MCP App hosts (e.g. Codex Desktop, Antigravity aux_pane).
 * One instance per iframe; only the embedding window can satisfy a pending RPC.
 * @param {{
 *   onContext: (context: Record<string, any>) => void,
 *   onUpdate: (data: any) => void,
 *   onClose: () => void,
 *   lostMessage?: () => string,
 * }} callbacks
 * @param {Window} [host]
 * @returns {PanelTransport}
 */
export function createMCPAppTransport({onContext, onUpdate, onClose, lostMessage}, host = window) {
  let seq = 0, closed = false;
  /** @type {Map<number, (msg: any) => void>} */
  const pending = new Map();
  const send = msg => host.parent.postMessage({jsonrpc: "2.0", ...msg}, "*");
  const disconnected = () => new Error(lostMessage ? lostMessage() : t("web.desktop_panel.lost"));

  function dispose() {
    if (closed) return;
    closed = true;
    host.removeEventListener("message", receive);
    for (const reply of pending.values()) reply({error: disconnected()});
    pending.clear();
  }

  function receive(event) {
    const msg = event.data;
    if (closed || event.source !== host.parent || msg?.jsonrpc !== "2.0") return;
    if (!msg.method) return pending.get(msg.id)?.(msg);
    switch (msg.method) {
      case "ui/notifications/host-context-changed":
        onContext(msg.params || {});
        break;
      case "ui/notifications/tool-result": {
        const payload = msg.params?.structuredContent;
        onUpdate(msg.params?.isError || payload?.error ? undefined : payload?.data);
        break;
      }
      case "ping":
        send({id: msg.id, result: {}});
        break;
      case "ui/resource-teardown":
        dispose();
        onClose();
        send({id: msg.id, result: {}});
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
        reject(disconnected());
      }, timeout);
      pending.set(id, msg => {
        clearTimeout(timer);
        pending.delete(id);
        if (msg.error) reject(msg.error);
        else resolve(msg.result);
      });
      send({id, method, params});
    });
  }

  async function connect() {
    const result = await rpc("ui/initialize", {
      appInfo: {name: "Asterhand", version: "1.0.0"},
      appCapabilities: {availableDisplayModes: ["inline", "fullscreen"]},
      protocolVersion: "2026-01-26",
    }, 12000);
    onContext(result.hostContext || {});
    send({method: "ui/notifications/initialized", params: {}});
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
        onClose();
      }
      throw error;
    }
  }

  return {
    connect,
    dispose,
    read: args => call("panel_read", args, 15000),
    write: args => call("panel_action", args, 35000),
    // The host waits up to 50 seconds for the human. Only it collects a decision.
    review: ({turn_id, request_id}) => call("panel_review", {turn_id, request_id, locale: getLocale()}, 65000),
  };
}
