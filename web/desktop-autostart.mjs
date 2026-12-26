import {createDesktopToggleController} from "./desktop-toggle.mjs";
import {localizeMessage, t} from "./i18n.mjs";

export function desktopAutoStart(api, post, {listen, session} = {}) {
  return createDesktopToggleController({
    api,
    post,
    listen,
    session,
    endpoint: "/api/desktop/autostart",
    fieldSelector: "#desktop-autostart-field",
    inputSelector: "#desktop-autostart",
    statusSelector: "#desktop-autostart-status",
    errorDetailKey: "autostart",
    unavailableFallbackKey: "status.desktop.autostart_not_installed",
    conflictFallbackKey: "err.launch.autostart_conflict",
    hintKey: "web.desktop.autostart_hint",
    extraStatus(current) {
      if (!current.disabled_by_os) return null;
      return {
        text: localizeMessage(
          current.message_key,
          current.message_args,
          current.message || t("status.desktop.autostart_disabled_by_os"),
        ),
        tone: "warn",
      };
    },
  });
}
