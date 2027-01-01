import {locales, localizeError, t, validPreference} from "./sharedweb/i18n.mjs";
import {node} from "./sharedweb/ui.mjs";
import {desktopSettings} from "./desktop-settings.mjs";
import {desktopShortcut} from "./desktop-shortcut.mjs";
import {desktopAutoStart} from "./desktop-autostart.mjs";
import {captureSettings} from "./capture-settings.mjs";
import {nodeSettings} from "./node-settings.mjs";
import {toolSettings} from "./tool-settings.mjs";
import {rolesSettings} from "./roles-settings.mjs";
import {harnessesSettings} from "./harnesses-settings.mjs";

// The desktop host owns effective language and theme. Browser storage and
// navigator.languages must never override the native system-locale result.
function languageControl({listen, guarded, notice, session}, desktop) {
  const select = /** @type {HTMLSelectElement} */ (document.querySelector("#settings-locale"));
  const automatic = node("option", t("common.locale_auto"));
  automatic.value = "auto";
  const options = locales.map(entry => {
    const option = node("option", entry.label);
    option.value = entry.id;
    return option;
  });
  select.replaceChildren(automatic, ...options);

  function paint() {
    automatic.textContent = t("common.locale_auto");
    const mode = desktop.pendingLocale()?.locale ?? desktop.status()?.desired.locale;
    select.value = validPreference(mode) ? mode : "auto";
  }
  listen(select, "change", () => guarded(async () => {
    const result = await desktop.setLocale(select.value);
    if (!session()?.active || result.stale) return;
    paint();
    if (!result.ok && result.error) notice(localizeError(result.error));
  }));
  paint();
  return paint;
}

function aboutPanel({listen, admin, guarded, session, notice, actions}, isVisible, shell) {
  const version = /** @type {HTMLElement} */ (document.querySelector("#settings-version"));
  const runtime = /** @type {HTMLElement} */ (document.querySelector("#settings-webview"));
  let info, epoch = 0;
  function paint() {
    if (!info) return;
    version.textContent = info.version;
    runtime.textContent = shell.webview2Version || info.webview2_version || t("common.unconfirmed");
  }
  async function refresh() {
    const id = ++epoch;
    const result = await admin.request("node.info");
    if (!session()?.active || id !== epoch) return;
    info = result;
    paint();
  }
  for (const directory of ["data", "logs"]) {
    listen(document.querySelector("#settings-open-" + directory), "click", () =>
      guarded(() => admin.request("shell.open_dir", {directory})));
  }
  listen(document.querySelector("#stop-node"), "click", () => guarded(async () => {
    const scope = session(), target = info?.node_id;
    if (!target || !await actions.confirm(t("web.settings.network.stop_confirm"))) return;
    if (!scope?.active || !isVisible() || target !== info?.node_id) return;
    await admin.request("node.stop");
    if (scope.active) notice(t("web.settings.network.stopping_notice"));
  }));
  return {open: refresh, refresh, relocalize: paint};
}

// Button and keyboard activation share the same selected state. Keep each
// pane's scroll offset when revisiting it, including the two hotkey forms.
function secondaryNavigation(root, listen, change) {
  const tabs = [...root.querySelectorAll("[data-tab-target]")];
  const panes = [...root.querySelectorAll("[data-pane]")];
  const scroller = root.querySelector(".settings-panes");
  const offsets = new Map();
  let selected;
  function select(name) {
    if (tabs.some(tab => tab.dataset.tabTarget === name && tab.hidden)) return;
    if (name === selected) return;
    if (selected) offsets.set(selected, scroller.scrollTop);
    selected = name;
    root.dataset.tab = name;
    for (const tab of tabs) {
      const active = tab.dataset.tabTarget === name;
      tab.setAttribute("aria-selected", String(active));
      tab.tabIndex = active ? 0 : -1;
    }
    for (const pane of panes) pane.hidden = pane.dataset.pane !== name;
    change(name);
    scroller.scrollTop = offsets.get(name) || 0;
  }
  tabs.forEach(button => {
    const id = button.dataset.tabTarget;
    button.id = "settings-tab-" + id;
    const sections = panes.filter(pane => pane.dataset.pane === id);
    for (const pane of sections) {
      if (!pane.id) pane.id = "settings-panel-" + id;
      pane.setAttribute("role", "tabpanel");
      pane.setAttribute("aria-labelledby", button.id);
    }
    button.setAttribute("aria-controls", sections.map(pane => pane.id).join(" "));
    listen(button, "click", () => select(id));
    listen(button, "keydown", event => {
      const visible = tabs.filter(tab => !tab.hidden);
      const index = visible.indexOf(button);
      if (index < 0) return;
      const keys = {
        ArrowUp: (index + visible.length - 1) % visible.length, ArrowDown: (index + 1) % visible.length,
        Home: 0, End: visible.length - 1,
      };
      if (!Object.hasOwn(keys, event.key)) return;
      event.preventDefault();
      const next = visible[keys[event.key]];
      select(next.dataset.tabTarget);
      next.focus();
    });
  });
  listen(root, "invalid", event => {
    const pane = event.target.closest("[data-pane]");
    if (pane) select(pane.dataset.pane);
    const disclosure = event.target.closest("details");
    if (disclosure) disclosure.open = true;
  }, true);
  select(root.dataset.tab || "general");
  return {
    select,
    nodeInfo(info) {
      if (!info) return;
      const hotkey = tabs.find(tab => tab.dataset.tabTarget === "hotkey");
      hotkey.hidden = Boolean(info.development);
      if (hotkey.hidden && selected === "hotkey") select("general");
    },
  };
}

// A close prompt snapshots versions, never field contents. Recheck by querying
// the live controller after awaiting the user's choice or an editor commit.
function closeChecks(shell, services, root, context) {
  let revision = 0, inFlight = 0, frame, disposed = false;
  const checks = [], remove = [];
  const {listen} = context;
  function paint() {
    frame = undefined;
    if (disposed) return;
    const dirty = checks.some(check => {
      const state = check();
      return state.dirty || state.sensitive;
    });
    shell.badge("settings", {dirty});
  }
  function repaint() {
    if (!disposed && frame === undefined) frame = window.requestAnimationFrame(paint);
  }
  for (const type of ["input", "change", "click"]) {
    listen(root, type, () => {
      if (type !== "click") revision++;
      repaint();
    });
  }
  for (const method of ["post", "patch", "del"]) {
    const call = context[method];
    context[method] = async (path, ...args) => {
      if (["/api/desktop/recording/start", "/api/desktop/recording/poll", "/api/desktop/recording/cancel"].includes(path)) {
        return call(path, ...args);
      }
      inFlight++;
      try { return await call(path, ...args); }
      finally { inFlight--; repaint(); }
    };
  }
  remove.push(services.onCloseCheck(() => ({pending: inFlight > 0, revision})));
  return {
    register(controller, revealFailure) {
      if (!controller.closeState) return;
      const check = () => {
        const state = controller.closeState();
        const onSaveFailed = state.onSaveFailed && (async () => {
          await services.navigate({view: "settings"});
          if (disposed) return;
          revealFailure();
          return state.onSaveFailed();
        });
        return {...state, onSaveFailed, revision: [revision, state.revision].join("/")};
      };
      checks.push(check);
      remove.push(services.onCloseCheck(check));
    },
    repaint,
    dispose() {
      disposed = true;
      if (frame !== undefined) window.cancelAnimationFrame(frame);
      for (const unregister of remove) unregister();
    },
  };
}

function mountSettings(shell, services) {
  const root = /** @type {HTMLElement} */ (document.querySelector("#settings"));
  const context = {...shell.context(services), editors: services.editors, admin: services.admin};
  const checks = closeChecks(shell, services, root, context);
  const {listen, session, api, post, guarded} = context;
  const options = {listen, session};
  const desktop = desktopSettings(api, post, options);
  const capture = captureSettings({...context, draftChanged: checks.repaint});
  const dependencies = {...context, refreshPeers: () => shell.refreshNodes(), confirm: context.actions.confirm};
  const node = nodeSettings(dependencies);
  const paintLanguage = languageControl(context, desktop);
  let selected, visible = false;
  const groups = {
    node, desktop, capture,
    shortcut: desktopShortcut(api, post, options),
    autostart: desktopAutoStart(api, post, options),
    roles: rolesSettings(dependencies),
    harnesses: harnessesSettings(context),
    tools: toolSettings(dependencies),
    about: aboutPanel(context, () => visible && selected === "about", shell),
  };
  node.setVisible(false);

  const byTab = {
    general: ["node", "desktop", "shortcut", "autostart"],
    hotkey: ["desktop", "capture"], roles: ["roles"], harnesses: ["harnesses"],
    model: ["node", "tools"], about: ["node", "about"],
  };
  const loaded = new Set(), stale = new Set();
  function reveal(tab) {
    if (selected === "hotkey" && (!visible || tab !== selected)) {
      void desktop.endRecording();
      void capture.endRecording();
    }
    selected = tab;
    node.setVisible(visible && selected === "model");
    if (!visible) return;
    for (const key of byTab[selected]) {
      if (loaded.has(key)) {
        if (stale.has(key)) refresh(key);
        continue;
      }
      loaded.add(key);
      void guarded(async () => {
        try { await groups[key].open(); }
        catch (error) { loaded.delete(key); throw error; }
        if (key === "desktop") paintLanguage();
      });
    }
  }
  const navigation = secondaryNavigation(root, listen, reveal);
  for (const [name, controller] of Object.entries(groups)) checks.register(controller, () => navigation.select(name));
  const info = shell.info?.();
  if (info) navigation.nodeInfo(info);
  else void guarded(async () => {
    const latest = await services.admin.request("node.info");
    if (session()?.active) navigation.nodeInfo(latest);
  });

  function changed(domain) {
    if (!visible || !session()?.active) return;
    if (domain === "nodes") navigation.nodeInfo(shell.info?.());
    const affected = {
      settings: ["desktop", "node", "capture", "shortcut", "autostart", "tools"],
      nodes: ["about"], roles: ["roles"], harnesses: ["harnesses"],
    };
    for (const key of affected[domain] || []) {
      if (!loaded.has(key)) continue;
      stale.add(key);
      if (byTab[selected].includes(key)) refresh(key);
    }
  }

  function refresh(key) {
    const controller = groups[key];
    const state = controller.closeState?.();
    if (state?.recording || (state?.pending && key !== "harnesses")) return;
    stale.delete(key);
    void guarded(async () => {
      if (key === "desktop") { await desktop.refresh(); paintLanguage(); }
      else if (key === "capture") await capture.refreshIfOpen();
      else if (controller.refresh) await controller.refresh();
      else await controller.open();
      checks.repaint();
    });
  }

  return {
    setVisible(value) { visible = value; reveal(selected); },
    relocalize() {
      paintLanguage();
      for (const key of loaded) groups[key].relocalize();
    },
    changed,
    dispose() {
      checks.dispose();
      for (const controller of Object.values(groups)) {
        if ("dispose" in controller) controller.dispose();
        else if ("stop" in controller) controller.stop();
      }
    },
  };
}

/** @returns {import("../types/navigation.d.ts").ManagementView} */
export function settingsView(shell) {
  let view;
  return {
    mount(services) { view = mountSettings(shell, services); },
    setVisible: value => view?.setVisible(value),
    relocalize: () => view?.relocalize(),
    changed: domain => view?.changed(domain),
    dispose() { view?.dispose(); view = undefined; },
  };
}
