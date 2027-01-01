import {applyI18n, setLocale} from "../sharedweb/i18n.mjs";
import {liveEditors, newOperationID} from "../sharedassets/live-editors.mjs";
import {createAdminTransport} from "../platform/admin-transport.mjs";
import {createConfirmDialog} from "../platform/confirm-dialog.mjs";
import {copyText} from "../platform/clipboard.mjs";
import {createCloseGuard} from "./close-guard.mjs";
import {createRouter} from "./router.mjs";
import {createTitlebar, isPrimaryMod} from "./titlebar.mjs";
import {createViewLifecycle} from "./view-lifecycle.mjs";

/** @param {Document} doc @param {ReturnType<typeof createTitlebar>} titlebar */
function createAppearance(doc, titlebar) {
  /** @type {import("../../types/window-state.d.ts").WindowState | undefined} */
  let state;
  return {
    get platform() { return state?.platform; },
    /** @param {Extract<import("../../types/management-ipc.d.ts").HostEvent, {type: "initialize" | "appearance"}>} event */
    update(event) {
      if (event.type === "initialize") state = event.payload;
      else if (state) state = {...state, ...event.payload};
      if (!state) return;
      doc.documentElement.dataset.theme = state.theme;
      setLocale(state.locale);
      applyI18n(doc);
      titlebar.update(state);
    },
  };
}

/**
 * One host document owns one editor page, one set of subscriptions and one
 * in-memory router. Minimize changes visibility only, never editor identity.
 * @param {{
 *   bridge: import("../../types/management-ipc.d.ts").DesktopBridge,
 *   views: import("../../types/navigation.d.ts").Views,
 *   report: (error: unknown) => void,
 *   doc?: Document,
 *   shell?: ReturnType<typeof import('./workbench.mjs').createWorkbench>,
 * }} options
 */
export function createApplication({bridge, views, report, shell, doc = document}) {
  const editors = liveEditors();
  const admin = createAdminTransport({bridge, editors, onError: report});
  const dialog = createConfirmDialog(doc);
  const guard = createCloseGuard(dialog, {
    report,
    beforePrompt() {
      if (doc.documentElement.dataset.minimized === "true") bridge.windowAction("restore");
    },
  });
  const titlebar = createTitlebar(doc, bridge);
  const drags = new Set();
  const appearance = createAppearance(doc, titlebar);
  let disposed = false, closing = false;

  /** @type {import("../../types/management-services.d.ts").ManagementServices} */
  const services = {
    admin, editors, newOperationID, copy: copyText, confirm: dialog.confirm,
    pickFiles: bridge.pickFiles, pickCommandScript: bridge.pickCommandScript,
    isPrimaryMod: event => isPrimaryMod(event, appearance.platform),
    navigate: target => router.navigate(target),
    onCloseCheck: guard.register,
    onDrag(callback) {
      drags.add(callback);
      return () => drags.delete(callback);
    },
  };
  const lifecycle = createViewLifecycle(views, services);
  const router = createRouter({...lifecycle, commands: views.commands, activate(route) {
    shell?.show(route.view);
    lifecycle.activate(route);
  }});
  const unsubscribe = admin.subscribe(lifecycle.changed);
  const disconnect = bridge.subscribe(receive);

  /** @param {import("../../types/management-ipc.d.ts").HostEvent} event */
  function receive(event) {
    if (disposed) return;
    switch (event.type) {
      case "initialize":
      case "appearance":
        appearance.update(event);
        shell?.appearance(event);
        lifecycle.relocalize();
        break;
      case "activate":
        void router.navigate(event.payload).catch(report);
        break;
      case "window_state":
        doc.documentElement.dataset.maximized = String(event.payload.maximized);
        break;
      case "visibility":
        doc.documentElement.dataset.minimized = String(!event.payload.visible);
        shell?.visible(event.payload.visible);
        lifecycle.setVisible(event.payload.visible);
        break;
      case "close_request":
        void requestClose();
        break;
      case "shutdown":
        dispose();
        break;
      case "native_drop_staged":
      case "native_drag_enter":
      case "native_drag_over":
      case "native_drag_leave":
        if (event.type === "native_drop_staged" && "error_key" in event.payload) report(event.payload);
        for (const notify of drags) notify(event);
        break;
    }
  }

  async function requestClose() {
    if (closing) return;
    closing = true;
    let allow = false;
    try { allow = await guard.request(); }
    catch (error) { report(error); }
    if (disposed) return;
    if (allow) dispose(true);
    else {
      closing = false;
      bridge.closeDecision(false);
    }
  }

  function dispose(approved = false) {
    if (disposed) return;
    disposed = true;
    disconnect();
    unsubscribe();
    router.dispose();
    lifecycle.dispose();
    shell?.dispose();
    drags.clear();
    titlebar.dispose();
    guard.dispose();
    dialog.dispose();
    admin.dispose();
    if (approved) bridge.closeDecision(true);
    bridge.dispose();
  }

  // Attach editor and host listeners before the host can send its first event.
  shell?.mount(services);
  bridge.ready(editors.page);
  return {navigate: router.navigate, current: router.current, dispose: () => dispose()};
}
