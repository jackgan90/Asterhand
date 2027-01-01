import {createPanelBridge, panelURI} from "./desktop-panel-bridge-mcp.mjs";
import {catalog, defaultFallback, locales} from "./desktop-panel-bootstrap-catalog.mjs";
import {parsePanelResource, readFailure, registerPanel} from "./desktop-panel-codex-resource.mjs";

function panelLocale(preferred) {
  for (const value of [preferred, window.navigator.language]) {
    if (!value || typeof value !== "string") continue;
    const tag = value.toLowerCase().replaceAll("_", "-");
    const locale = locales.find(l => l.id.toLowerCase() === tag) ||
      locales.find(l => l.prefixes.some(p => tag === p || tag.startsWith(p + "-")));
    if (locale) return locale.id;
  }
  return defaultFallback;
}

function renderMessage(next, locale, read) {
  const text = key => catalog[locale][key];
  document.documentElement.lang = locale;
  const message = document.createElement("p");
  message.setAttribute("role", next === "loading" ? "status" : "alert");
  message.textContent = text({
    loading: "web.desktop_panel.boot_loading",
    off: "web.desktop_panel.off",
    reopen: "web.desktop_panel.boot_reopen",
    retry: "web.desktop_panel.lost",
    compat: "web.desktop_panel.boot_compat",
  }[next]);
  document.body.replaceChildren(message);
  if (next === "retry" || next === "compat") {
    const button = document.createElement("button");
    button.textContent = text("web.desktop_panel.boot_retry");
    button.onclick = read;
    document.body.append(button);
  }
}

function startPanel() {
  const entry = /** @type {HTMLScriptElement | null} */ (document.querySelector("script[type=module]"));
  const scriptNonce = entry?.nonce;
  const initialStyle = document.querySelector("style");
  let locale = panelLocale(null);
  let state = "loading", disposed = false, busy = false, attempt = 0;
  let style, script, release;
  const bridge = createPanelBridge({
    onContext(context) {
      locale = panelLocale(context.locale);
      if (context.theme === "light" || context.theme === "dark") {
        document.documentElement.style.colorScheme = context.theme;
      }
      if (!script && state !== "diagnostic") show(state);
    },
    onClose: () => stop("off"),
    lostMessage: () => catalog[locale]["web.desktop_panel.lost"],
  }, window, ["fullscreen"]);

  function show(next) {
    state = next;
    renderMessage(next, locale, read);
  }

  function pageHide(event) {
    if (!event.persisted) stop();
  }

  function stop(reason = "") {
    if (disposed) return;
    disposed = true;
    window.removeEventListener("pagehide", pageHide);
    release?.();
    script?.remove();
    style?.remove();
    bridge.dispose();
    if (reason) show(reason);
    else document.body.replaceChildren();
  }

  function diagnostic(payload) {
    // Keep the host connection and pagehide handler until the page is closed.
    state = "diagnostic";
    document.body.replaceChildren();
    for (const [tag, field] of [["h1", "title"], ["p", "hint"], ["pre", "detail"]]) {
      const el = document.createElement(tag);
      el.textContent = payload[field];
      document.body.append(el);
    }
  }

  function load(payload, generation) {
    const layout = document.createElement("template");
    layout.innerHTML = payload.body_html;
    if (layout.content.querySelector("script,style,iframe,object,embed,base,link,meta,#asterhand-panel-module,#asterhand-panel-payload") ||
        [...layout.content.querySelectorAll("*")].some(el => el.getAttributeNames().some(
          name => /^(on.+|src|srcdoc|srcset|href|xlink:href|action|formaction)$/i.test(name)))) {
      throw new Error("Invalid panel layout");
    }
    style = document.createElement("style");
    if (initialStyle?.nonce) style.nonce = initialStyle.nonce;
    style.textContent = payload.css;
    script = document.createElement("script");
    script.id = "asterhand-panel-module";
    script.type = "module";
    if (scriptNonce) script.nonce = scriptNonce;
    document.head.append(style);
    document.body.replaceChildren(layout.content);
    release = registerPanel(script, payload.script, mount => {
      if (disposed || attempt !== generation) return;
      try {
        mount({createTransport: bridge.attach});
        initialStyle?.remove();
        window.removeEventListener("pagehide", pageHide);
        disposed = true; // Ownership, including teardown, is now with the view.
      } catch {
        stop("reopen");
      }
    }, () => stop("reopen"));
    document.head.append(script);
  }

  async function read() {
    if (disposed || busy) return;
    busy = true;
    const generation = ++attempt;
    show("loading");
    let result;
    try {
      result = await bridge.readResource(panelURI);
    } catch (error) {
      if (disposed) return;
      const action = readFailure(error);
      if (action !== "retry") return stop(action);
      busy = false;
      return show(action);
    }
    if (disposed || attempt !== generation) return;
    let payload;
    try { payload = parsePanelResource(result); } catch { payload = null; }
    if (!payload) {
      busy = false;
      return show("compat");
    }
    if (payload.kind === "dev_error") return diagnostic(payload);
    try { load(payload, generation); } catch { stop("reopen"); }
  }

  window.addEventListener("pagehide", pageHide);
  show("loading");
  void bridge.connect().then(read, () => stop("reopen"));
}

startPanel();
