import {apiClient} from "./api-client.mjs";
import {appLifecycle} from "./app-lifecycle.mjs";
import {browserActions} from "./browser-actions.mjs";
import {t} from "./i18n.mjs";
import {localeController} from "./locale-controller.mjs";
import {$, localizeError, noticeView, applyTheme, restoreTheme, settingsTabs, trapDialogWheel} from "./ui.mjs";
import {desktopSettings} from "./desktop-settings.mjs";
import {desktopShortcut} from "./desktop-shortcut.mjs";
import {desktopAutoStart} from "./desktop-autostart.mjs";
import {displayNodeName, nodeController} from "./node-controller.mjs";
import {nodeSettings} from "./node-settings.mjs";
import {taskController} from "./task-controller.mjs";
import {taskView} from "./task-view.mjs";
import {localCommands} from "./local-commands.mjs";
import {liveEditors} from "./live-editors.mjs";
import {toolSettings} from "./tool-settings.mjs";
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
  let lifecycle, tasks, onlineState = null;
  const session = () => lifecycle?.session();
  const notice = notices.show;
  async function guarded(fn) {
    const scope = session();
    if (!scope?.active) return;
    try { await fn(); } catch (error) { if (scope.active) notice(localizeError(error)); }
  }
  const editors = liveEditors();
  const desktop = desktopSettings(client.api, client.post, {listen, session});
  const shortcut = desktopShortcut(client.api, client.post, {listen, session});
  const autostart = desktopAutoStart(client.api, client.post, {listen, session});
  const commands = localCommands({...client, listen, session, guarded, actions, editors});
  const tools = toolSettings({...client,listen,session});
  const harnesses = harnessesSettings({...client, listen, session, notice});
  const workers = workersPanel({...client, listen, session, notice, confirm:actions.confirm, copy:actions.copy});
  let commandTarget = new URLSearchParams(location.hash.slice(1)).get("commands");
  const nodes = nodeController({...client, session, guarded, notice, actions, listen, isSubmitting:() => tasks?.submitting() || false});
  const settings = nodeSettings({...client, session, desktop, shortcut, autostart, tools, harnesses, guarded, notice, listen, confirm:actions.confirm, refreshPeers:nodes.refresh});
  const view = taskView({guarded, editors, submissionChanged:nodes.updateSubmission, callbacks:{
    answer:(...args) => tasks.answer(...args), cancel:(...args) => tasks.cancel(...args),
    resolve:job => tasks.resolve(job), detail:(...args) => tasks.detail(...args), refresh:() => tasks.refresh(),
  }});
  tasks = taskController({...client, view, selection:nodes.selection, session, notice, actions});
  editors.register({
    ownsInput:el=>el===$("#goal")||el===$("#task-form"),
    targetVersion:nodes.taskTargetVersion,
    target:()=>$("#workspace").hidden||!$("#project").value?null:{kind:'task_goal',node_id:$("#target").value,project_id:$("#project").value},
    busy:()=>tasks.submitting()||Boolean(sessionStorage.getItem('asterhand-pending')),
    read:()=>({text:$("#goal").value}),
    apply:value=>{$("#goal").value=value.text;nodes.updateSubmission();},
    commit:async(id,_snapshot,stillCurrent)=>{if($("#submit-task").disabled)throw Object.assign(new Error('busy'),{code:'busy'});await tasks.submit(nodes.content(),stillCurrent,id);return 'accepted';}
  });
  settingsTabs($("#settings"), listen);
  const paintConnection = () => {
    if (onlineState === "unauthenticated") {
      $("#connection").textContent = t("web.topbar.not_logged_in");
      $("#connection").dataset.state = "offline";
      return;
    }
    if (onlineState === null) {
      $("#connection").textContent = t("web.topbar.connecting");
      return;
    }
    const {info} = nodes.selection();
    const label = displayNodeName(info, info?.name || "");
    $("#connection").textContent = onlineState ? label : t("web.topbar.node_offline", {name: label});
    $("#connection").dataset.state = onlineState ? "online" : "offline";
  };
  const connection = online => {
    onlineState = Boolean(online);
    paintConnection();
  };
  const relocalizeViews = () => {
    paintConnection();
    nodes.relocalize();
    view.relocalize();
    desktop.relocalize();
    shortcut.relocalize();
    autostart.relocalize();
    settings.relocalize();
    commands.relocalize();
    tools.relocalize();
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
      if (token && $("#login-form").elements.token.value === token) $("#login-form").reset();
      $("#login").hidden = true;
      $("#workspace").hidden = false;
      // Theme and locale sync without blocking main task/peer rendering if unavailable.
      desktop.reconcileLocale().then(rec => {
        if (scope.active && rec?.outcome !== "stale" && rec?.status) {
          applyTheme(rec.status?.desired?.theme_id);
          locale.syncDesktopStatus(rec.status);
        }
      }, () => {});
      await nodes.refresh({waitPeers: false});
      if (!scope.active) return;
      connection(true);
      $("#version").textContent = `v${nodes.selection().info.version}`;
      await tasks.refresh(scope);
      if (!scope.active) return;
      await settings.resume();
      if(scope.active && typeof window.fetch==='function')editors.attach();
      if (scope.active && commandTarget !== null) {
        const id = commandTarget; commandTarget = null;
        try { await commands.open(id); } catch (error) { notice(localizeError(error)); }
      }
    } catch (error) {
      if (scope.active) {
        $("#login").hidden = false;
        $("#workspace").hidden = true;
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
    editorPage:typeof window.fetch==='function'?editors.page:undefined,
    editorRequest:event=>editors.receive(JSON.parse(event.data),data=>client.post('/api/automation/editor',data)),
    refreshPeers:nodes.refresh,
    refreshTasks:async scope => {
      void syncDesktopStream(scope);
      await tasks.refresh(scope);
    },
    refreshWorkers:async () => { await workers.refreshIfOpen(); },
    connection,
    stopped:() => { editors.stop(); settings.stop(); desktop.stop(); shortcut.stop(); autostart.stop(); commands.stop(); tools.stop(); workers.stop(); notices.stop(); },
    failed:error => {
      if (error?.messageKey === "err.http.login_link_required") return;
      notice(localizeError(error));
    },
  });
  for (const element of document.querySelectorAll("[data-close]"))
    listen(element, "click", () => document.getElementById(element.dataset.close).close());
  for (const dlg of document.querySelectorAll("dialog"))
    trapDialogWheel(dlg, listen);
  listen($("#login-form"), "submit", event => {
    event.preventDefault();
    const token = new FormData(event.target).get("token");
    void lifecycle.start(token);
  });
  listen($("#task-form"), "submit", event => { event.preventDefault(); void guarded(() => tasks.submit(nodes.content())); });
  listen($("#stop-node"), "click", () => {
    if (actions.confirm(t("web.settings.network.stop_confirm")))
      void guarded(async () => {
        const scope = session();
        await client.post("/api/stop");
        if (scope.active) notice(t("web.settings.network.stopping_notice"));
      });
  });
  listen(window, "pagehide", lifecycle.stop);
  listen(window, "pageshow", event => { if (event.persisted && !session()?.active) void lifecycle.start(); });
  const token = new URLSearchParams(location.hash.slice(1)).get("login");
  if (token) history.replaceState(null, "", location.pathname);
  const ready = lifecycle.start(token);
  return {
    ready,
    start:lifecycle.start,
    stop:lifecycle.stop,
    dispose:() => { lifecycle.stop(); locale.dispose(); for (const remove of listeners) remove(); },
  };
}

export const app = mountApp();
