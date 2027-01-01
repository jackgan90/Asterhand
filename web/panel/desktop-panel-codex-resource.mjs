import {isReadTimeout, panelURI} from "./desktop-panel-bridge-mcp.mjs";

// Chromium can emit a blank filename for exceptions from dynamic inline
// modules. Label this source locally for error attribution (no URL fetch).
const moduleSource = "asterhand-panel-module.mjs";

// Never evaluate the HTML or the bootstrap returned by resources/read.
export function parsePanelResource(result) {
  const items = result?.contents;
  if (!Array.isArray(items) || items.length !== 1) return null;
  const item = items[0];
  if (item?.uri !== panelURI || item.mimeType !== "text/html;profile=mcp-app" ||
      typeof item.text !== "string" || item.blob != null) return null;
  const doc = new DOMParser().parseFromString(item.text, "text/html");
  const nodes = doc.querySelectorAll('[id="asterhand-panel-payload"]');
  if (nodes.length !== 1 || !nodes[0].matches('script[type="application/json"]')) return null;
  const payload = JSON.parse(nodes[0].textContent || "");
  if (payload?.format !== "asterhand-panel" || payload.version !== 1) return null;
  const fields = payload.kind === "app" ? ["body_html", "css", "script"] :
    payload.kind === "dev_error" ? ["title", "hint", "detail"] : null;
  if (!fields || Object.keys(payload).length !== fields.length + 3 ||
      fields.some(k => typeof payload[k] !== "string")) return null;
  if (payload.kind === "app" && (!payload.script.trim() || !payload.body_html.trim())) return null;
  return payload;
}

export function readFailure(error) {
  if (isReadTimeout(error)) return "retry";
  const message = typeof error?.message === "string" ? error.message : "";
  const codes = [error?.code, error?.data?.code, error?.data?.error?.code, error?.data?.reason];
  const denied = /\b(forbidden|permission_denied|unauthorized|toolset_disabled)\b/i;
  if (codes.some(code => typeof code === "string" && denied.test(code)) ||
      denied.test(message) || /has no enabled mcp app|unknown mcp server/i.test(message)) return "off";
  if ([-32602, -32002].includes(error?.code) && /resource not found/i.test(message)) {
    // Strip punctuation only from prose. A structured URI must match exactly.
    const uri = error?.data?.uri || message.match(/ui:\/\/[^\s'"<>]+/)?.[0]?.replace(/[)\]},;:.]+$/, "");
    if (!uri || uri === panelURI) return "off";
  }
  if (codes.includes("node_unavailable") || /\bnode_unavailable\b/i.test(message)) return "retry";
  return "reopen";
}

// The registration belongs to this exact DOM node, never to window or a
// message from the embedding host. Only one registration can settle the load.
export function registerPanel(script, source, onReady, onFailure) {
  script.textContent = source + "\n//# sourceURL=" + moduleSource + "\n";
  let done = false;
  function release() {
    if (done) return false;
    done = true;
    clearTimeout(timer);
    script.removeEventListener("asterhand:panel-ready", ready);
    script.removeEventListener("error", fail);
    document.removeEventListener("securitypolicyviolation", violation);
    window.removeEventListener("error", executionError);
    return true;
  }
  function fail() {
    if (release()) onFailure();
  }
  function ready(event) {
    if (event.target !== script) return;
    if (event.detail?.version !== 1 || typeof event.detail.mount !== "function") return fail();
    if (release()) onReady(event.detail.mount);
  }
  function violation(event) {
    const directive = event.effectiveDirective || event.violatedDirective;
    if (event.disposition === "enforce" && event.blockedURI === "inline" &&
        (event.target === script || event.target === document) &&
        ["script-src-elem", "script-src", "default-src"].includes(directive)) fail();
  }
  function executionError(event) {
    if (event.target === script || event.filename === moduleSource ||
        (!event.filename && event.error?.stack?.includes(moduleSource)) ||
        (event.filename === document.URL && event.error?.name === "SyntaxError")) fail();
  }
  script.addEventListener("asterhand:panel-ready", ready);
  script.addEventListener("error", fail);
  document.addEventListener("securitypolicyviolation", violation);
  window.addEventListener("error", executionError);
  const timer = setTimeout(fail, 3000);
  return release;
}
