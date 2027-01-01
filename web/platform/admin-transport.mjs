import {t} from "../sharedweb/i18n.mjs";

/** @typedef {import("../../types/management-ipc.d.ts").ManagementOperation} Operation */
/** @typedef {import("../../types/management-ipc.d.ts").RequestBody} Body */
/** @typedef {import("../../types/management-services.d.ts").BrowserClient} BrowserClient */

/** @template {string} Name @param {Name} name @returns {`desktop.${Name}`} */
function desktop(name) {
  return `desktop.${name}`;
}

// Each run action has its own HTTP endpoint and coverage entry.
/** @param {"logs" | "stop" | "stop-all"} action */
function commandAction(action) {
  return ["POST", "/api/local-commands/" + action];
}

// These are fixed browser equivalents of the native operation registry.
// Authentication, legacy settings writes and SSE are not callable operations.
export const operations = Object.freeze({
  "node.info": ["GET", "/api/info"],
  "node.stop": ["POST", "/api/stop"],
  "peers.list": ["GET", "/api/peers"],
  "peers.update_access": ["POST", "/api/peers"],
  "network.switch": ["POST", "/api/network/switch"],
  "group.get": ["GET", "/api/group"],
  "group.discover": ["POST", "/api/group/discover"],
  "group.create": ["POST", "/api/group/create"],
  "group.rename": ["POST", "/api/group/rename"],
  "group.join": ["POST", "/api/group/join"],
  "group.join_cancel": ["POST", "/api/group/join/cancel"],
  "group.join_decision": ["POST", "/api/group/join/decision"],
  "group.leave": ["POST", "/api/group/leave"],
  "group.remove": ["POST", "/api/group/remove"],
  "settings.get": ["GET", "/api/settings"],
  "settings.save_credential": ["POST", "/api/settings/credential"],
  "diagnostics.get": ["GET", "/api/probe"],
  "diagnostics.run": ["POST", "/api/probe"],
  [desktop("settings_get")]: ["GET", "/api/desktop/settings"],
  [desktop("settings_save")]: ["POST", "/api/desktop/settings"],
  [desktop("locale_save")]: ["POST", "/api/desktop/locale"],
  [desktop("hotkey_check")]: ["POST", "/api/desktop/check"],
  [desktop("retry")]: ["POST", "/api/desktop/retry"],
  [desktop("capture_get")]: ["GET", "/api/desktop/capture"],
  [desktop("shortcut_get")]: ["GET", "/api/desktop/shortcut"],
  [desktop("shortcut_save")]: ["POST", "/api/desktop/shortcut"],
  [desktop("autostart_get")]: ["GET", "/api/desktop/autostart"],
  [desktop("autostart_save")]: ["POST", "/api/desktop/autostart"],
  [desktop("record_start")]: ["POST", "/api/desktop/recording/start"],
  [desktop("record_poll")]: ["POST", "/api/desktop/recording/poll"],
  [desktop("record_cancel")]: ["POST", "/api/desktop/recording/cancel"],
  "commands.list_page": ["GET", "/api/local-commands"],
  "commands.get": ["GET", "/api/local-commands"],
  "commands.save": ["POST", "/api/local-commands"],
  "commands.delete": ["POST", "/api/local-commands/delete"],
  "commands.delete_batch": ["POST", "/api/local-commands/delete-batch"],
  "commands.pick_script": ["POST", "/api/local-commands/browse"],
  "commands.state": ["GET", "/api/local-commands/state"],
  "commands.open_logs": commandAction("logs"),
  "commands.stop": commandAction("stop"),
  "commands.stop_all": commandAction("stop-all"),
  "roles.list": ["GET", "/api/roles"],
  "roles.get": ["GET", "/api/roles/{id}"],
  "roles.create": ["POST", "/api/roles"],
  "roles.patch": ["PATCH", "/api/roles/{id}"],
  "roles.archive": ["POST", "/api/roles/{id}/archive"],
  "roles.unarchive": ["POST", "/api/roles/{id}/unarchive"],
  "roles.delete": ["DELETE", "/api/roles/{id}"],
  "roles.workspace_permission": ["POST", "/api/roles/{id}/workspace/permission"],
  "roles.metadata_sync_resolve": ["POST", "/api/roles/{id}/metadata-sync/resolve"],
  "workspace.permission_get": ["GET", "/api/workspace/permission"],
  "workspace.permission_save": ["POST", "/api/workspace/permission"],
  "workspace.web_search_get": ["GET", "/api/workspace/web-search"],
  "workspace.web_search_save": ["POST", "/api/workspace/web-search"],
  "harnesses.status": ["GET", "/api/harnesses/status"],
  "harnesses.policy_save": ["POST", "/api/harnesses/policy"],
  "harnesses.turn_action": ["POST", "/api/harnesses/turn-action"],
  "workers.list": ["GET", "/api/workers/list"],
  "workers.interactions_list": ["GET", "/api/workers/list"],
  "workers.get": ["GET", "/api/workers/get"],
  "workers.turns": ["GET", "/api/workers/turns"],
  "workers.result": ["GET", "/api/workers/result"],
  "workers.logs": ["GET", "/api/workers/logs"],
  "workers.action": ["POST", "/api/workers/action"],
  "workers.close_batch": ["POST", "/api/workers/close-batch"],
  "workers.interaction_decide": ["POST", "/api/workers/interactions/decide"],
  "workers.session_auto_approve": ["POST", "/api/workers/session-auto-approve"],
  "automation.human_call": ["POST", "/api/automation/human-call"],
  "files.pick": ["", ""],
  "shell.open_dir": ["", ""],
});

/** @param {Operation} op @param {Body} body */
export function validateRequest(op, body) {
  if (!Object.hasOwn(operations, op) || !body || typeof body !== "object" || Array.isArray(body)) {
    throw new Error(t("err.management.protocol"));
  }
  if (op === "commands.state" && (!Array.isArray(body.ids) || !body.ids.length || body.ids.length > 256)) {
    throw new Error(t("err.management.protocol"));
  }
  if (op === "commands.get" && (typeof body.id !== "string" || !body.id)) {
    throw new Error(t("err.management.protocol"));
  }
  const command = op === "commands.save" || (op === "automation.human_call" &&
    (body.operation === "commands_create" || body.operation === "commands_patch"));
  const bytes = new TextEncoder().encode(JSON.stringify(body)).length;
  if (bytes > (command ? 1024 : 256) * 1024) throw Object.assign(new Error(t("web.management.too_large")), {code: "request_too_large"});
}

/** @param {Operation} op @param {Body} body */
function readQuery(op, body) {
  const query = new URLSearchParams();
  if (op === "commands.list_page" || op === "workers.list") query.set("page", "1");
  if (op === "workers.interactions_list") query.set("interactions", "1");
  for (const [key, value] of Object.entries(body)) {
    if (value == null) continue;
    if (["cached", "include_archived", "check_sync"].includes(key) && typeof value === "boolean") {
      query.set(key, value ? "1" : "0");
    } else {
      for (const item of Array.isArray(value) ? value : [value]) query.append(key, String(item));
    }
  }
  return query.size ? "?" + query.toString() : "";
}

/** @param {BrowserClient} client @param {Operation} op @param {Body} body @param {AbortSignal} [signal] */
export function browserRequest(client, op, body, signal) {
  validateRequest(op, body);
  const [method, path] = operations[op];
  if (!method) throw new Error(t("err.management.unavailable"));
  const data = {...body};
  let url = path;
  if (url.includes("{id}")) {
    const id = data.role_id;
    if (typeof id !== "string" || !/^[A-Za-z0-9_-]+$/.test(id)) throw new Error(t("err.management.protocol"));
    url = url.replace("{id}", encodeURIComponent(id));
    delete data.role_id;
  }
  if (method === "GET") return client.api(url + readQuery(op, data), {signal});
  if (op === "workers.action" || op === "workers.interaction_decide") url += "?compact=1";
  return client.api(url, {method, body: JSON.stringify(data), signal});
}

/**
 * The browser is given an already authenticated same-origin client. The
 * desktop connection never sees browser login, CSRF or EventSource state.
 * @param {{
 *   bridge?: import("../../types/management-ipc.d.ts").DesktopBridge | null,
 *   client?: BrowserClient,
 *   connection?: (online: boolean) => void,
 *   editors: import("../../types/management-services.d.ts").LiveEditors,
 *   onError: (error: unknown) => void,
 * }} options
 * @returns {import("../../types/management-services.d.ts").AdminTransport}
 */
export function createAdminTransport({bridge, client, editors, onError, connection}) {
  if (Boolean(bridge) === Boolean(client)) throw new Error(t("err.management.protocol"));
  let disposed = false;
  const subscribers = new Set();
  const changed = domain => {
    if (!disposed) for (const notify of subscribers) notify(domain);
  };
  /** @type {() => void} */
  let unsubscribe;
  // Match the node's eight ordinary request slots during concurrent page
  // activation. Approvals, stop actions and native pickers stay independent.
  const schedule = desktopQueue();
  editors.attach();
  if (bridge) {
    unsubscribe = bridge.subscribe(event => {
      if (event.type === "changed") changed(event.payload.domain);
      if (event.type === "editor_request" && event.id === event.payload.request.id) {
        void editors.receive(event.payload, ({reply}) => bridge.replyEditor(reply)).catch(onError);
      }
    });
  } else if (client) {
    const source = client.stream(editors.page);
    source.onopen = () => { if (!disposed) connection?.(true); };
    source.onerror = () => { if (!disposed) connection?.(false); };
    const refresh = () => {
      for (const domain of ["nodes", "settings", "commands", "roles", "harnesses"]) changed(domain);
    };
    const workers = () => changed("workers");
    const editor = async event => {
      await editors.receive(JSON.parse(event.data), data => client.api("/api/automation/editor",
        {method: "POST", body: JSON.stringify(data)}));
    };
    const receive = event => { void editor(event).catch(onError); };
    source.addEventListener("refresh", refresh);
    source.addEventListener("workers", workers);
    source.addEventListener("editor", receive);
    unsubscribe = () => {
      source.removeEventListener?.("refresh", refresh);
      source.removeEventListener?.("workers", workers);
      source.removeEventListener?.("editor", receive);
      source.close();
    };
  }
  return {
    async request(op, payload, signal) {
      if (disposed) throw new Error(t("err.management.unavailable"));
      if (bridge) return schedule(op, () => bridge.request(op, payload, signal));
      return browserRequest(/** @type {BrowserClient} */ (client), op, payload ?? {}, signal);
    },
    subscribe(callback) {
      if (!disposed) subscribers.add(callback);
      return () => subscribers.delete(callback);
    },
    dispose() {
      if (disposed) return;
      disposed = true;
      schedule.stop();
      subscribers.clear();
      unsubscribe();
      editors.stop();
    },
  };
}

const bypass = new Set([
  "node.stop", "group.join_decision", "commands.stop", "commands.stop_all", "harnesses.turn_action",
  "workers.action", "workers.interaction_decide", "workers.session_auto_approve", "commands.pick_script", "files.pick",
]);

function desktopQueue() {
  const waiting = [];
  let active = 0, stopped = false;
  async function schedule(op, request) {
    if (bypass.has(op)) return request();
    if (active >= 8) await new Promise(resolve => waiting.push(resolve));
    else active++;
    if (stopped) throw new Error(t("err.management.unavailable"));
    try { return await request(); }
    finally {
      if (waiting.length) waiting.shift()();
      else active--;
    }
  }
  schedule.stop = () => {
    stopped = true;
    for (const resume of waiting.splice(0)) resume();
  };
  return schedule;
}
