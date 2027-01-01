import {localizeError} from "./sharedweb/i18n.mjs";
import {noticeView} from "./sharedweb/ui.mjs";
import {connectDesktop} from "./platform/desktop-bridge.mjs";
import {createApplication} from "./shell/application.mjs";
import {createWorkbench} from "./shell/workbench.mjs";
import {commandView} from "./management-commands.mjs";
import {settingsView} from "./management-settings.mjs";
import {workerView} from "./management-workers.mjs";

const notices = noticeView(document.getElementById("management-notice"));
const report = error => notices.show(localizeError(error, "err.management.failed"));
const bridge = connectDesktop();
if (bridge) {
  const shell = createWorkbench(document, bridge, notices, report);
  const views = {
    nodes: shell.nodes,
    commands: commandView(shell),
    workers: workerView(shell),
    settings: settingsView(shell),
  };
  const app = createApplication({bridge, views, report, shell});
  window.addEventListener("pagehide", app.dispose, {once: true});
} else {
  report({error_key: "err.management.unavailable"});
}
