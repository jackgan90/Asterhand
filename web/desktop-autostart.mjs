import {localizeError, localizeMessage, t} from "./i18n.mjs";
import {$} from "./ui.mjs";

export function desktopAutoStart(api, post, {
  listen = (target, event, callback) => target.addEventListener(event, callback),
  session = () => ({active: true}),
} = {}) {
  let current = null;
  let inflight = false;
  let pending = null;
  let errorState = null;
  let viewSeq = 0;
  let postSeq = 0;

  function paint() {
    const field = $("#desktop-autostart-field");
    const input = $("#desktop-autostart");
    const status = $("#desktop-autostart-status");
    if (!field || !input || !status) return;
    if (!current || !current.supported) {
      field.hidden = true;
      input.disabled = true;
      return;
    }
    field.hidden = false;
    if (!current.available) {
      input.checked = false;
      input.disabled = true;
      status.textContent = localizeMessage(
        current.message_key,
        current.message_args,
        current.message || t("status.desktop.autostart_not_installed"),
      );
      delete status.dataset.tone;
      return;
    }
    input.disabled = inflight;
    if (!inflight) {
      input.checked = Boolean(current.enabled);
    }
    if (errorState) {
      status.textContent = localizeError(errorState);
      status.dataset.tone = "error";
      return;
    }
    if (current.conflict) {
      status.textContent = localizeMessage(
        current.message_key,
        current.message_args,
        current.message || t("err.launch.autostart_conflict"),
      );
      status.dataset.tone = "error";
      return;
    }
    if (current.disabled_by_os) {
      status.textContent = localizeMessage(
        current.message_key,
        current.message_args,
        current.message || t("status.desktop.autostart_disabled_by_os"),
      );
      status.dataset.tone = "warn";
      return;
    }
    status.textContent = t("web.desktop.autostart_hint");
    delete status.dataset.tone;
  }

  function applySnapshot(snapshot) {
    current = snapshot;
    const serverOp = snapshot?.last_operation || "";
    if (pending && serverOp && (serverOp === pending.id || serverOp !== pending.baselineOp)) {
      pending = null;
      errorState = null;
    }
    paint();
  }

  async function open() {
    if (inflight) {
      viewSeq++;
      paint();
      return;
    }
    const scope = session();
    const seq = ++viewSeq;
    const postAtStart = postSeq;
    try {
      const snapshot = await api("/api/desktop/autostart");
      if (!scope?.active || seq !== viewSeq || postAtStart !== postSeq || inflight) return;
      errorState = null;
      applySnapshot(snapshot);
    } catch (error) {
      if (!scope?.active || seq !== viewSeq || postAtStart !== postSeq || inflight) return;
      errorState = error;
      paint();
    }
  }

  const toggle = $("#desktop-autostart");
  if (toggle?.addEventListener) {
    listen(toggle, "change", async () => {
      if (inflight || !current?.supported || !current?.available) {
        paint();
        return;
      }
      const desired = Boolean(toggle.checked);
      if (!pending || pending.enabled !== desired) {
        pending = {
          id: crypto.randomUUID(),
          enabled: desired,
          baselineOp: current?.last_operation || "",
        };
      }
      const pSeq = ++postSeq;
      viewSeq++;
      inflight = true;
      errorState = null;
      paint();
      const scope = session();
      try {
        const snapshot = await post("/api/desktop/autostart", {
          operation_id: pending.id,
          enabled: desired,
        });
        if (!scope?.active || pSeq !== postSeq) return;
        viewSeq++;
        pending = null;
        inflight = false;
        applySnapshot(snapshot);
      } catch (error) {
        if (!scope?.active || pSeq !== postSeq) return;
        inflight = false;
        if (error?.status) {
          pending = null;
          if (error.details?.autostart) current = error.details.autostart;
        }
        errorState = error;
        paint();
      }
    });
  }

  function relocalize() {
    paint();
  }

  function stop() {
    viewSeq++;
    postSeq++;
    inflight = false;
  }

  const settingsDialog = $("#settings");
  if (settingsDialog?.addEventListener) {
    listen(settingsDialog, "close", () => {
      viewSeq++;
    });
  }

  return {open, relocalize, stop};
}
