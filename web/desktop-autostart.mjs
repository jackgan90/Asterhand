import {localizeError, localizeMessage, t} from "./i18n.mjs";
import {setText, setTone} from "./settings-feedback.mjs";
import {$} from "./ui.mjs";

export function desktopAutoStart(api, post, {
  listen = (target, event, callback) => target.addEventListener(event, callback),
  session = () => ({active: true}),
} = {}) {
  let current = null;
  let inflight = false;
  let queuedDesired = null;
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
      setText(status, localizeMessage(
        current.message_key,
        current.message_args,
        current.message || t("status.desktop.autostart_not_installed"),
      ));
      setTone(status, "");
      return;
    }
    input.disabled = false;
    field.setAttribute?.("aria-busy", String(inflight));
    if (queuedDesired !== null) {
      input.checked = queuedDesired;
    } else if (inflight && pending) {
      input.checked = Boolean(pending.enabled);
    } else {
      input.checked = Boolean(current.enabled);
    }
    if (errorState) {
      setText(status, localizeError(errorState));
      setTone(status, "error");
      return;
    }
    if (current.conflict) {
      setText(status, localizeMessage(
        current.message_key,
        current.message_args,
        current.message || t("err.launch.autostart_conflict"),
      ));
      setTone(status, "error");
      return;
    }
    if (current.disabled_by_os) {
      setText(status, localizeMessage(
        current.message_key,
        current.message_args,
        current.message || t("status.desktop.autostart_disabled_by_os"),
      ));
      setTone(status, "warn");
      return;
    }
    setText(status, t("web.desktop.autostart_hint"));
    setTone(status, "");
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

  async function submitToggle(desired) {
    if (!current?.supported || !current?.available) {
      paint();
      return;
    }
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
    let nextQueued = null;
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
      if (queuedDesired !== null) {
        nextQueued = queuedDesired;
        queuedDesired = null;
      }
    } catch (error) {
      if (!scope?.active || pSeq !== postSeq) return;
      if (!error?.status && queuedDesired !== null) {
        try {
          const verified = await api("/api/desktop/autostart");
          if (!scope?.active || pSeq !== postSeq) return;
          nextQueued = queuedDesired;
          const willFollowUp = nextQueued !== null && nextQueued !== Boolean(verified.enabled);
          inflight = willFollowUp;
          if (!willFollowUp) {
            queuedDesired = null;
            pending = null;
          }
          errorState = null;
          applySnapshot(verified);
          if (willFollowUp) {
            queuedDesired = null;
            if (pending && pending.enabled !== nextQueued) pending = null;
          }
        } catch (verifyError) {
          if (!scope?.active || pSeq !== postSeq) return;
          inflight = false;
          errorState = verifyError;
          queuedDesired = null;
          paint();
        }
      } else {
        inflight = false;
        if (error?.status) {
          pending = null;
          if (error.details?.autostart) current = error.details.autostart;
        }
        errorState = error;
        queuedDesired = null;
        paint();
      }
    }
    if (nextQueued !== null && scope?.active && pSeq === postSeq && current && nextQueued !== Boolean(current.enabled)) {
      void submitToggle(nextQueued);
    }
  }

  const toggle = $("#desktop-autostart");
  if (toggle?.addEventListener) {
    listen(toggle, "change", () => {
      if (!current?.supported || !current?.available) {
        paint();
        return;
      }
      const desired = Boolean(toggle.checked);
      if (inflight) {
        queuedDesired = desired;
        return;
      }
      void submitToggle(desired);
    });
  }

  function relocalize() {
    paint();
  }

  function stop() {
    viewSeq++;
    postSeq++;
    inflight = false;
    queuedDesired = null;
  }

  const settingsDialog = $("#settings");
  if (settingsDialog?.addEventListener) {
    listen(settingsDialog, "close", () => {
      viewSeq++;
    });
  }

  return {open, relocalize, stop};
}
