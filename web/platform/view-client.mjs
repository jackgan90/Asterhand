import {operations} from "./admin-transport.mjs";
import {t} from "../sharedweb/i18n.mjs";

// Reuse the existing field controllers in both documents. Only operation names
// and typed fields cross the desktop bridge, never URLs or browser credentials.
const routes = new Map();
for (const [name, [method, path]] of Object.entries(operations)) {
  if (method) routes.set(method + " " + path, name);
}
const bools = new Set(["cached", "include_archived", "check_sync", "include_closed"]);
const numbers = new Set(["limit", "offset", "after_seq", "max_bytes"]);

function queryFields(op, params) {
  const fields = {};
  for (const [key, raw] of params) {
    if (bools.has(key)) fields[key] = raw === "1" || raw === "true";
    else if (numbers.has(key) || (op === "workers.result" && key === "cursor")) fields[key] = Number(raw);
    else if (key === "ids") fields.ids = params.getAll(key);
    else if (key !== "page" && key !== "interactions") fields[key] = raw;
  }
  return fields;
}

export function viewClient(admin) {
  async function call(method, url, body = {}, signal = undefined) {
    const [path, query] = url.split("?");
    const params = new URLSearchParams(query);
    const role = /^\/api\/roles\/([\w-]+)(\/.*)?$/.exec(path);
    const route = role ? "/api/roles/{id}" + (role[2] || "") : path;
    let op = routes.get(method + " " + route);
    if (!op) throw new Error(t("err.management.protocol"));
    if (method === "GET" && route === "/api/local-commands") {
      op = params.has("id") ? "commands.get" : "commands.list_page";
    }
    if (method === "GET" && route === "/api/workers/list") {
      op = params.has("interactions") ? "workers.interactions_list" : "workers.list";
    }
    const input = method === "GET" ? queryFields(op, params) : body;
    return admin.request(op, role ? {...input, role_id: role[1]} : input, signal);
  }
  return {
    api: (path, options) => call("GET", path, {}, options?.signal),
    post: (path, input) => call("POST", path, input),
    patch: (path, input) => call("PATCH", path, input),
    del: (path, input) => call("DELETE", path, input),
  };
}
