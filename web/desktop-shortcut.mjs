import {createDesktopToggleController} from "./desktop-toggle.mjs";

/**
 * @param {any} api
 * @param {any} post
 * @param {{listen?: any, session?: any}} [options]
 */
export function desktopShortcut(api, post, {listen = undefined, session = undefined} = {}) {
  return createDesktopToggleController({
    api,
    post,
    listen,
    session,
    endpoint: "/api/desktop/shortcut",
    fieldSelector: "#desktop-shortcut-field",
    inputSelector: "#desktop-shortcut",
    statusSelector: "#desktop-shortcut-status",
    errorDetailKey: "shortcut",
    unavailableFallbackKey: "status.desktop.shortcut_not_installed",
    conflictFallbackKey: "err.launch.shortcut_conflict",
    hintKey: "web.desktop.shortcut_hint",
  });
}
