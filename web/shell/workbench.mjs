import {t} from "../sharedweb/i18n.mjs";
import {viewClient} from "../platform/view-client.mjs";
import {readWorkerInteractions} from "../management-workers.mjs";
import {deviceWorkspace} from "../management-nodes.mjs";
import {createLayout} from "./layout.mjs";

const labels = {
  nodes: "web.management.devices", commands: "web.management.commands",
  workers: "web.management.workers", settings: "web.settings.title",
};
const targets = {nodes: "devices", commands: "local-commands", workers: "coding-workers", settings: "settings"};
const keys = {"1": "nodes", "2": "transfers", "3": "commands", "4": "workers", ",": "settings"};

function navigation(doc, listen, services, report) {
  const go = view => void services.navigate({view}).catch(report);
  for (const id of Object.keys(targets)) listen(doc.getElementById("go-" + id), "click", () => go(id));
  listen(doc, "keydown", e => {
    if (e.defaultPrevented || e.isComposing || e.altKey || e.shiftKey || !services.isPrimaryMod(e) ||
        !Object.hasOwn(keys, e.key) || doc.querySelector("dialog[open]")) return;
    const view = keys[e.key];
    if (!Object.hasOwn(targets, view)) return;
    e.preventDefault();
    if (!e.repeat) go(view);
  });
  // WebView2 supplies native drop metadata separately. Never let a file
  // replace the document. Text selection and internal canvas drags still work.
  for (const name of ["dragover", "drop"]) {
    listen(window, name, e => {
      if (e.dataTransfer?.types?.includes("Files")) e.preventDefault();
    }, true);
  }
}

function createBadges(doc, admin) {
  const state = {}, generation = {};
  function badge(id, patch) {
    const button = doc.getElementById("go-" + id);
    const next = state[id] = {...state[id], ...patch};
    const count = doc.getElementById("count-" + id);
    count.hidden = !next.count;
    count.textContent = next.count ? String(next.count) : "";
    button.dataset.dirty = String(Boolean(next.dirty));
    button.dataset.warning = String(Boolean(next.warning));
    const label = [t(labels[id]), next.count, next.dirty && t("web.management.unsaved"),
      next.warning && t("web.management.attention")].filter(Boolean).join(" · ");
    button.setAttribute("aria-label", label);
    const shortcut = button.dataset.shortcut || "";
    button.title = label + "  " + (doc.documentElement.dataset.platform === "macos" ? shortcut.replace("Ctrl", "Cmd") : shortcut);
    generation[id] = (generation[id] || 0) + 1;
  }
  async function refresh(id) {
    const stamp = generation[id];
    if (id === "commands") {
      const page = await admin.request("commands.list_page", {limit: 1});
      if (generation[id] === stamp) badge(id, {count: page.total});
    } else if (id === "workers") {
      const items = await readWorkerInteractions(admin, () => generation[id] === stamp);
      if (generation[id] === stamp) badge(id, {count: items.length, warning: !!items.length});
    }
  }
  return {badge, refresh, render() { for (const id of Object.keys(targets)) badge(id, {}); }};
}

// One session per management document. Hidden views keep field controllers
// and editor handles. Subscriptions stop with the window, including on shutdown.
export function createWorkbench(doc, bridge, notices, report) {
  const scope = {active: true};
  const cleanup = [];
  const main = doc.querySelector("main");
  let devices, badges, current, visible = true;
  const stale = new Set(["commands", "workers"]);
  function listen(element, event, callback, options = undefined) {
    element.addEventListener(event, callback, options);
    cleanup.push(() => element.removeEventListener(event, callback, options));
  }
  const layout = createLayout(doc, listen, bridge.saveLayout);
  async function guarded(fn) {
    if (!scope.active) return;
    try { return await fn(); } catch (error) { if (scope.active) report(error); }
  }
  function drain() {
    if (!visible || !current) return;
    for (const id of stale) {
      stale.delete(id);
      if (id !== current) void guarded(() => badges.refresh(id));
    }
  }
  function changed(domain) {
    if (domain === "nodes") void devices.refresh();
    if (domain === "commands" || domain === "workers") stale.add(domain);
    drain();
  }
  const shell = {
    webview2Version: "",
    nodes: {
      activate: () => devices.activate(true),
      deactivate: () => devices.activate(false),
    },
    context(services) {
      const {admin, editors, confirm, copy} = services;
      return {...viewClient(admin), admin, editors, session: () => scope, listen, guarded,
        notice: notices.show, actions: {confirm, copy}};
    },
    mount(services) {
      badges = createBadges(doc, services.admin);
      devices = deviceWorkspace(shell, services, doc);
      navigation(doc, listen, services, report);
      listen(doc.getElementById("open-chat"), "click", () => guarded(bridge.openChat));
      cleanup.push(services.admin.subscribe(changed));
    },
    info: () => devices.info(),
    refreshNodes: () => devices.refresh(),
    badge: (id, patch) => badges.badge(id, patch),
    appearance(event) {
      if (event.type === "initialize") {
        shell.webview2Version = event.payload.webview2_version || "";
        layout.init(event.payload.layout);
        doc.getElementById("node-version").textContent = event.payload.version;
      }
      layout.relocalize();
      badges.render();
      devices.relocalize();
    },
    show(view) {
      if (current === view) return;
      current = main.dataset.view = view;
      for (const [id, name] of Object.entries(targets)) {
        doc.getElementById(name).hidden = id !== view;
        doc.getElementById("go-" + id).setAttribute("aria-current", id === view ? "page" : "false");
      }
      if (view !== "nodes" && !devices.info()) void devices.refresh();
      drain();
    },
    visible(value) {
      visible = value;
      devices.visible(value);
      drain();
    },
    dispose() {
      scope.active = false;
      for (const remove of cleanup.splice(0)) remove();
      devices.dispose();
      notices.stop();
    },
  };
  return shell;
}
