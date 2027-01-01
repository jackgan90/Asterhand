import {t} from "../sharedweb/i18n.mjs";

/** @typedef {import("../../types/window-state.d.ts").WindowState} WindowState */
/** @typedef {import("../../types/window-state.d.ts").WindowAction} WindowAction */

/** @param {Pick<KeyboardEvent, "metaKey" | "ctrlKey">} event */
export function isPrimaryMod(event, platform = globalThis.document?.documentElement.dataset.platform) {
  return platform === "macos" ? event.metaKey : event.ctrlKey;
}

/** @param {Document} doc @param {import("../../types/management-ipc.d.ts").DesktopBridge} bridge */
export function createTitlebar(doc, bridge) {
  const root = doc.documentElement;
  const bar = /** @type {HTMLElement} */ (doc.querySelector(".desktop-titlebar"));
  const controls = /** @type {HTMLElement} */ (doc.querySelector(".desktop-controls"));
  const title = /** @type {HTMLElement} */ (doc.querySelector(".desktop-title"));

  function click(event) {
    const button = event.target.closest("button[data-action]");
    if (button && controls.contains(button)) bridge.windowAction(button.dataset.action);
  }
  function doubleClick(event) {
    if (!event.target.closest("button, input, a, [role=button]")) bridge.windowAction("maximize_toggle");
  }
  function start(event) {
    if (controls.contains(event.target)) event.preventDefault();
    // Windows handles the CSS drag region natively. Other platforms delegate
    // title bar drags to their local host without moving pixels in JavaScript.
    if (root.dataset.platform !== "windows" && event.button === 0 &&
        !event.target.closest("button, input, a, [role=button]")) bridge.startWindowDrag();
  }
  controls.addEventListener("click", click);
  bar.addEventListener("mousedown", start);
  bar.addEventListener("dblclick", doubleClick);

  return {
    /** @param {WindowState} state */
    update({name, instance, chrome, platform}) {
      root.dataset.platform = platform;
      root.dataset.controlsPosition = chrome.controls_position;
      const native = chrome.controls_position === "native-left";
      controls.hidden = native;
      const inset = native ? chrome.titlebar_inset_left || 76 : 0;
      root.style.setProperty("--titlebar-inset-left", inset + "px");
      const dev = instance ? t("web.management.instance", {instance}) : "";
      doc.title = [dev, name || t("common.default_node_name"), t("brand.management_window_title")]
        .filter(Boolean).join(" · ");
      title.textContent = name || t("common.default_node_name");
      const instanceLabel = doc.getElementById("development-instance");
      if (instanceLabel) {
        instanceLabel.textContent = dev;
        instanceLabel.hidden = !instance;
      }
    },
    dispose() {
      controls.removeEventListener("click", click);
      bar.removeEventListener("mousedown", start);
      bar.removeEventListener("dblclick", doubleClick);
    },
  };
}
