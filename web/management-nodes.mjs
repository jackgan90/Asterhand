import {nodeController} from "./node-controller.mjs";
import {t} from "./sharedweb/i18n.mjs";

// Pending requests stay available above every workspace. The network probe
// runs only for the device view, except on a host invalidation.
export function deviceWorkspace(shell, services, doc) {
  const ctx = shell.context(services);
  const strip = doc.getElementById("admissions"), more = doc.getElementById("admissions-toggle");
  const dot = doc.getElementById("network-dot");
  let expanded = false, requests = 0, timer, active = false, visible = true, pending = false;

  function showRequests(count) {
    if (count <= 2) expanded = false;
    requests = count;
    strip.hidden = !count;
    strip.dataset.expanded = String(expanded);
    more.hidden = count <= 2;
    more.setAttribute("aria-expanded", String(expanded));
    if (!more.hidden) more.textContent = expanded ? t("web.management.less") : t("web.management.more", {count: count - 2});
  }
  ctx.listen(more, "click", () => {
    expanded = !expanded;
    showRequests(requests);
  });

  function status(info) {
    const state = info.peer_listen_state;
    dot.dataset.state = state;
    dot.title = t(state === "degraded" ? "web.management.degraded" :
      state === "listening" ? "web.management.connected" : "web.management.local");
    dot.setAttribute("aria-label", dot.title);
    shell.badge("settings", {warning: state === "degraded"});
  }
  const controller = nodeController({...ctx, inlineGroup: true,
    infoChanged: status,
    devicesChanged(devices, count) {
      showRequests(count);
      shell.badge("nodes", {count: devices.length, warning: count > 0});
    },
  });

  function refresh() {
    pending = !visible;
    if (visible) return ctx.guarded(() => controller.refresh({waitPeers: false}));
  }
  function poll() {
    clearInterval(timer);
    if (active && visible) timer = setInterval(refresh, 20000);
  }
  return {
    info: () => controller.selection().info,
    refresh,
    activate(value) {
      active = value;
      poll();
      if (active) void refresh();
    },
    visible(value) {
      visible = value;
      poll();
      if (value && (active || pending)) void refresh();
    },
    relocalize() {
      controller.relocalize();
      if (controller.selection().info) status(controller.selection().info);
    },
    dispose() {
      clearInterval(timer);
      controller.stop();
    },
  };
}
