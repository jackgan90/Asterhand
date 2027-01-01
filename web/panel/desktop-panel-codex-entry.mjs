import {mountDesktopPanel} from "./desktop-panel-app.mjs";

const entry = document.getElementById("asterhand-panel-module");
if (!entry) throw new Error("Missing panel entry");
entry.dispatchEvent(new CustomEvent("asterhand:panel-ready", {
  detail: {
    version: 1,
    mount: ({createTransport}) => mountDesktopPanel({createTransport, fullscreenOnly: true}),
  },
}));
