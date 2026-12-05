import {localizeError, localizeMessage, t} from "./i18n.mjs";
import {setText, setTone} from "./settings-feedback.mjs";
import {$} from "./ui.mjs";

export function desktopShortcut(api, post, {
  listen = (target, event, callback) => target.addEventListener(event, callback),
  session = () => ({active: true}),
} = {}) {
  let current = null;
  let inflight = false;
  let queuedDesired = null;
  let pending = null;
  let errorState = null;
  let viewGeneration = 0;
  let postGeneration = 0;

  function paint() {
    const field = $("#desktop-shortcut-field");
    const input = $("#desktop-shortcut");
    const status = $("#desktop-shortcut-status");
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
        current.message || t("status.desktop.shortcut_not_installed"),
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
        current.message || t("err.launch.shortcut_conflict"),
      ));
      setTone(status, "error");
      return;
    }
    setText(status, t("web.desktop.shortcut_hint"));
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
      viewGeneration++;
      paint();
      return;
    }
    const scope = session();
    const gen = ++viewGeneration;
    const postAtStart = postGeneration;
    try {
      const snapshot = await api("/api/desktop/shortcut");
      if (!scope?.active || gen !== viewGeneration || postAtStart !== postGeneration || inflight) return;
      errorState = null;
      applySnapshot(snapshot);
    } catch (error) {
      if (!scope?.active || gen !== viewGeneration || postAtStart !== postGeneration || inflight) return;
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
    inflight = true;
    errorState = null;
    paint();
    const scope = session();
    const pGen = ++postGeneration;
    viewGeneration++;
    let nextQueued = null;
    try {
      const snapshot = await post("/api/desktop/shortcut", {
        operation_id: pending.id,
        enabled: desired,
      });
      if (!scope?.active || pGen !== postGeneration) return;
      pending = null;
      inflight = false;
      viewGeneration++;
      applySnapshot(snapshot);
      if (queuedDesired !== null) {
        nextQueued = queuedDesired;
        queuedDesired = null;
      }
    } catch (error) {
      if (!scope?.active || pGen !== postGeneration) return;
      if (!error?.status && queuedDesired !== null) {
        try {
          const verified = await api("/api/desktop/shortcut");
          if (!scope?.active || pGen !== postGeneration) return;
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
          if (!scope?.active || pGen !== postGeneration) return;
          inflight = false;
          errorState = verifyError;
          queuedDesired = null;
          paint();
        }
      } else {
        inflight = false;
        if (error?.status) {
          pending = null;
          if (error.details?.shortcut) current = error.details.shortcut;
        }
        errorState = error;
        queuedDesired = null;
        paint();
      }
    }
    if (nextQueued !== null && scope?.active && pGen === postGeneration && current && nextQueued !== Boolean(current.enabled)) {
      void submitToggle(nextQueued);
    }
  }

  const toggle = $("#desktop-shortcut");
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
    viewGeneration++;
    postGeneration++;
    inflight = false;
    queuedDesired = null;
  }

  const settingsDialog = $("#settings");
  if (settingsDialog?.addEventListener) {
    listen(settingsDialog, "close", () => {
      viewGeneration++;
    });
  }

  return {open, relocalize, stop};
}
