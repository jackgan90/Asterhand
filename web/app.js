import {apiClient} from "./api-client.mjs";
import {browserRequest} from "./platform/admin-transport.mjs";
import {viewClient} from "./platform/view-client.mjs";
import {appLifecycle} from "./app-lifecycle.mjs";
import {browserActions} from "./browser-actions.mjs";
import {t} from "./sharedweb/i18n.mjs";
import {localeController} from "./locale-controller.mjs";
import {$, localizeError, noticeView, applyTheme, restoreTheme, settingsTabs, trapDialogWheel} from "./sharedweb/ui.mjs";
import {desktopSettings} from "./desktop-settings.mjs";
import {captureSettings} from "./capture-settings.mjs";
import {desktopShortcut} from "./desktop-shortcut.mjs";
import {desktopAutoStart} from "./desktop-autostart.mjs";
import {displayNodeName, nodeController} from "./node-controller.mjs";
import {nodeSettings} from "./node-settings.mjs";
import {localCommands} from "./local-commands.mjs";
import {liveEditors} from "./sharedassets/live-editors.mjs";
import {toolSettings} from "./tool-settings.mjs";
import {rolesSettings} from "./roles-settings.mjs";
import {harnessesSettings} from "./harnesses-settings.mjs";
import {workersPanel} from "./workers-panel.mjs";

export function mountApp() {
  restoreTheme();
  const client = apiClient(), actions = browserActions(), notices = noticeView($("#notice"));
  const listeners = [];
  const listen = (target, event, callback, options) => {
    target.addEventListener(event, callback, options);
    listeners.push(() => target.removeEventListener(event, callback, options));
  };
  let lifecycle, onlineState = null;
  // Remove the old task retry draft saved by previous versions in this tab.
  try { sessionStorage.removeItem("asterhand-pending"); } catch { /* storage unavailable */ }
  const session = () => lifecycle?.session();
  const notice = notices.show;
  async function guarded(fn) {
    const scope = session();
    if (!scope?.active) return;
    try { await fn(); } catch (error) { if (scope.active) notice(localizeError(error)); }
  }
  const editors = liveEditors();
  const admin = {request: (op, body, signal) => browserRequest(client, op, body ?? {}, signal)};
  const fields = viewClient(admin);
  const desktop = desktopSettings(fields.api, fields.post, {listen, session});
  const capture = captureSettings({...fields, listen, session, editors});
  const shortcut = desktopShortcut(fields.api, fields.post, {listen, session});
  const autostart = desktopAutoStart(fields.api, fields.post, {listen, session});
  const commands = localCommands({...client, admin, listen, session, guarded, actions, editors});
  const tools = toolSettings({...fields,listen,session,confirm:actions.confirm});
  const harnesses = harnessesSettings({...fields, listen, session, notice});
  const workers = workersPanel({...client, listen, session, notice, confirm:actions.confirm, copy:actions.copy});
  let commandTarget = new URLSearchParams(location.hash.slice(1)).get("commands");
  const nodes = nodeController({...fields, session, guarded, notice, actions, listen, infoChanged:info => {
    paintConnection();
    const hotkey = /** @type {HTMLElement} */ ($('[data-tab-target="hotkey"]'));
    hotkey.hidden = Boolean(info.development);
  }});
  const roles = rolesSettings({...fields, listen, session, confirm:actions.confirm, refreshPeers:nodes.refresh});
  const settings = nodeSettings({...fields, session, desktop, capture, shortcut, autostart, tools, roles, harnesses, guarded, notice, listen, confirm:actions.confirm, refreshPeers:nodes.refresh});
  settingsTabs($("#settings"), listen);
  const paintConnection = () => {
    const connEl = /** @type {HTMLElement} */ ($("#connection"));
    if (onlineState === "unauthenticated") {
      connEl.textContent = t("web.topbar.not_logged_in");
      connEl.dataset.state = "offline";
      return;
    }
    if (onlineState === null) {
      connEl.textContent = t("web.topbar.connecting");
      return;
    }
    const {info} = nodes.selection();
    const label = displayNodeName(info, info?.name || "");
    connEl.textContent = onlineState ? label : t("web.topbar.node_offline", {name: label});
    connEl.dataset.state = onlineState ? "online" : "offline";
  };
  const connection = online => {
    onlineState = Boolean(online);
    paintConnection();
  };
  const relocalizeViews = () => {
    paintConnection();
    nodes.relocalize();
    desktop.relocalize();
    capture.relocalize();
    shortcut.relocalize();
    autostart.relocalize();
    settings.relocalize();
    commands.relocalize();
    tools.relocalize();
    roles.relocalize();
    harnesses.relocalize();
    workers.relocalize();
  };
  const locale = localeController({
    desktop,
    listen,
    notice,
    onRelocalize: relocalizeViews,
  });
  // Views above created runtime text before the restored locale was applied.
  relocalizeViews();
  async function syncDesktopStream(scope) {
    void capture.refreshIfOpen();
    const rec = await desktop.reconcileLocale();
    if (scope?.active && rec?.outcome !== "stale" && rec?.status) {
      applyTheme(rec.status?.desired?.theme_id);
      locale.syncDesktopStatus(rec.status);
    }
  }
  async function initialize(scope, token) {
    try {
      await client.authenticate(token, () => scope.active);
      if (!scope.active) return;
      locale.markAuthenticated();
      const loginForm = /** @type {HTMLFormElement} */ ($("#login-form"));
      const loginElements = /** @type {any} */ (loginForm.elements);
      if (token && loginElements.token.value === token) loginForm.reset();
      // Theme and locale sync without blocking device rendering if unavailable.
      desktop.reconcileLocale().then(rec => {
        if (scope.active && rec?.outcome !== "stale" && rec?.status) {
          applyTheme(rec.status?.desired?.theme_id);
          locale.syncDesktopStatus(rec.status);
        }
      }, () => {});
      await nodes.refresh({waitPeers: false});
      if (!scope.active) return;
      /** @type {HTMLElement} */ ($("#login")).hidden = true;
      /** @type {HTMLElement} */ ($("#workspace")).hidden = false;
      connection(true);
      /** @type {HTMLElement} */ ($("#version")).textContent = `v${nodes.selection().info.version}`;
      nodes.resume();
      await settings.resume();
      if (scope.active && commandTarget !== null) {
        const id = commandTarget; commandTarget = null;
        try { await commands.open(id); } catch (error) { notice(localizeError(error)); }
      }
    } catch (error) {
      if (scope.active) {
        /** @type {HTMLElement} */ ($("#login")).hidden = false;
        /** @type {HTMLElement} */ ($("#workspace")).hidden = true;
        onlineState = "unauthenticated";
        paintConnection();
        void locale.calibrateUnauthenticated(() => scope.active);
      }
      throw error;
    }
  }
  lifecycle = appLifecycle({
    client,
    initialize,
    editors,
    refreshPeers:nodes.refresh,
    refreshDesktop:syncDesktopStream,
    refreshWorkers:async () => { await workers.refreshIfOpen(); },
    connection,
    stopped:() => { nodes.stop(); settings.stop(); desktop.stop(); capture.stop(); shortcut.stop(); autostart.stop(); commands.stop(); tools.stop(); roles.stop(); workers.stop(); notices.stop(); },
    failed:error => {
      if (error?.messageKey === "err.http.login_link_required") return;
      notice(localizeError(error));
    },
  });
  for (const element of /** @type {NodeListOf<HTMLElement>} */ (document.querySelectorAll("[data-close]")))
    listen(element, "click", () => /** @type {HTMLDialogElement | null} */ (document.getElementById(element.dataset.close || ""))?.close());
  for (const dlg of document.querySelectorAll("dialog"))
    trapDialogWheel(dlg, listen);
  listen($("#login-form"), "submit", event => {
    event.preventDefault();
    const token = new FormData(event.target).get("token");
    void lifecycle.start(token);
  });
  listen($("#stop-node"), "click", () => guarded(async () => {
    const scope = session(), node = nodes.selection().info.node_id;
    if (!await actions.confirm(t("web.settings.network.stop_confirm")) ||
        !scope.active || nodes.selection().info.node_id !== node) return;
    await admin.request("node.stop", {}, undefined);
    if (scope.active) notice(t("web.settings.network.stopping_notice"));
  }));
  listen(window, "pagehide", lifecycle.stop);
  listen(window, "pageshow", event => { if (event.persisted && !session()?.active) void lifecycle.start(); });
  const token = new URLSearchParams(location.hash.slice(1)).get("login");
  if (token) history.replaceState(null, "", location.pathname);
  const ready = lifecycle.start(token);
  return {
    ready,
    start:lifecycle.start,
    stop:lifecycle.stop,
    dispose:() => { lifecycle.stop(); locale.dispose(); actions.dispose(); for (const remove of listeners) remove(); },
  };
}

export const app = mountApp();
