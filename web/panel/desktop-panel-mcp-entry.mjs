import {createMCPAppTransport} from "./desktop-panel-bridge-mcp.mjs";
import {desktopPanelElements, mountDesktopPanel} from "./desktop-panel-app.mjs";

mountDesktopPanel({
  dom: desktopPanelElements(document),
  createTransport: callbacks => createMCPAppTransport(callbacks, window),
  doc: document,
  win: window,
});
