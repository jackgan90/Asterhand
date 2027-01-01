import {newUUID} from "../sharedassets/crypto-fallback.mjs";
import {localizeMessage, t} from "../sharedweb/i18n.mjs";
import {validateRequest} from "./admin-transport.mjs";

/** @typedef {import("../../types/management-ipc.d.ts").HostEvent} HostEvent */
/** @typedef {import("../../types/management-ipc.d.ts").PageMessage} PageMessage */
/** @typedef {import("../../types/management-ipc.d.ts").DesktopBridge} DesktopBridge */

const events = new Set(["initialize", "appearance", "activate", "changed", "editor_request",
  "close_request", "shutdown", "native_drag_enter", "native_drag_over", "native_drag_leave"]);
const actions = new Set(["start_drag", "minimize", "maximize_toggle", "close", "restore"]);

/** @param {import("../../types/management-ipc.d.ts").Failure} details */
function responseError(details) {
  const key = details.error_key, args = details.error_args;
  return Object.assign(new Error(localizeMessage(key, args, details.error || t("err.management.failed"))), {
    code: details.code, status: details.status, details,
    messageKey: key, messageArgs: args, rawMessage: details.error,
  });
}

// Generic selections expose only references and display metadata. Script
// selection is deliberately a separate operation, with a canonical path.
function selection(data, drop = false) {
  if (data?.error || data?.error_key) return {error: data.error, error_key: data.error_key};
  if (data?.cancelled && !drop) return {cancelled: true};
  if (!Array.isArray(data?.items) || !data.items.length || (drop && !data.drop_ref_id)) {
    throw new Error(t("err.management.protocol"));
  }
  const items = data.items.map(({ref_id, name, size, directory}) => {
    if (!ref_id || typeof name !== "string" || /[\\/]/.test(name)) throw new Error(t("err.management.protocol"));
    return {ref_id, name, size, directory};
  });
  return drop ? {drop_ref_id: data.drop_ref_id, items} : {items};
}

/** @returns {HostEvent | null} */
function hostEvent(event) {
  if (event.kind === "window_state") {
    return {type: "window_state", payload: {maximized: Boolean(event.maximized)}};
  }
  if (event.kind === "visibility") {
    return {type: "visibility", payload: {visible: event.visible}};
  }
  if (event.type === "native_drop_staged") {
    try { return {type: event.type, payload: selection(event.payload, true)}; }
    catch { return {type: event.type, payload: {error_key: "err.management.protocol"}}; }
  }
  return events.has(event.type) ? event : null;
}

/** @param {Window} [win] @returns {DesktopBridge | null} */
export function connectDesktop(win = globalThis.window) {
  const webview = win?.chrome?.webview;
  const webkit = win?.webkit?.messageHandlers?.asterhandManagement;
  const host = webview || webkit;
  if (!host) return null;
  let disposed = false;
  const listeners = new Set();
  const pending = new Map();

  /** @param {PageMessage} message */
  const send = message => {
    if (disposed) throw new Error(t("err.management.unavailable"));
    host.postMessage(message);
  };

  /** @type {DesktopBridge["request"]} */
  async function request(op, input, signal) {
    signal?.throwIfAborted();
    const payload = input ?? {};
    validateRequest(op, payload);
    return invoke(op, payload, signal);
  }

  /** @param {AbortSignal} [signal] */
  function invoke(op, payload, signal) {
    const id = newUUID();
    return new Promise((resolve, reject) => {
      const release = () => {
        pending.delete(id);
        signal?.removeEventListener("abort", cancel);
      };
      const cancel = () => {
        release();
        reject(signal?.reason);
      };
      signal?.addEventListener("abort", cancel, {once: true});
      pending.set(id, {op, resolve, reject, release});
      try { send(op ? {type: "request", id, op, payload} : {type: "window_action", id, payload: {action: "open_chat"}}); }
      catch (error) { release(); reject(error); }
    });
  }

  /** @param {import("../../types/management-ipc.d.ts").HostResponse} reply */
  function response({id, op, payload, failed}) {
    const call = pending.get(id);
    if (!call || (op && op !== call.op)) return;
    call.release();
    // Status snapshots and automation receipts can contain their own errors.
    if (failed === true) {
      call.reject(responseError(payload));
      return;
    }
    try { call.resolve(call.op === "files.pick" ? selection(payload) : payload); }
    catch (error) { call.reject(error); }
  }

  function receive(event) {
    if (disposed || !event) return;
    if (event.type === "response") return response(event);
    const data = hostEvent(event);
    if (data) for (const notify of listeners) notify(data);
  }

  const message = event => receive(event.data);
  const nativeEvent = event => receive(event.detail);
  if (webview) webview.addEventListener("message", message);
  else win.addEventListener("asterhand-management", nativeEvent);

  /** @type {DesktopBridge["windowAction"]} */
  function windowAction(action) {
    if (!actions.has(action)) throw new Error(t("err.management.protocol"));
    send({type: "window_action", payload: {action}});
  }

  return {
    ready: id => send({type: "ready", id}),
    subscribe(receive) {
      if (!disposed) listeners.add(receive);
      return () => listeners.delete(receive);
    },
    request,
    pickFiles: (mode = "file") => request("files.pick", {mode}),
    pickCommandScript: () => request("commands.pick_script"),
    windowAction,
    openChat: async () => { await invoke(null, {}); },
    saveLayout: layout => send({type: "window_action", payload: {action: "layout", layout}}),
    startWindowDrag: () => windowAction("start_drag"),
    closeDecision: allow => send({type: "close_decision", payload: {allow}}),
    replyEditor: reply => send({type: "editor_reply", id: reply.id, payload: reply}),
    dispose() {
      if (disposed) return;
      disposed = true;
      if (webview) webview.removeEventListener("message", message);
      else win.removeEventListener("asterhand-management", nativeEvent);
      listeners.clear();
      for (const call of pending.values()) {
        call.release();
        call.reject(new Error(t("err.management.unavailable")));
      }
    },
  };
}
