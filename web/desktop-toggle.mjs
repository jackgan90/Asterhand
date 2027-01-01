import {newUUID} from "./sharedassets/crypto-fallback.mjs";
import {localizeError, localizeMessage, t} from "./sharedweb/i18n.mjs";
import {createRequestGuard} from "./settings-async.mjs";
import {setText, setTone} from "./settings-feedback.mjs";
import {$} from "./sharedweb/ui.mjs";

/**
 * @param {{
 *   api: any,
 *   post: any,
 *   listen?: any,
 *   session?: any,
 *   endpoint: string,
 *   fieldSelector: string,
 *   inputSelector: string,
 *   statusSelector: string,
 *   errorDetailKey: string,
 *   unavailableFallbackKey: string,
 *   conflictFallbackKey: string,
 *   hintKey: string,
 *   extraStatus?: ((current: any) => {text: string, tone?: string} | null) | null,
 *   dialogSelector?: string,
 * }} options
 */
export function createDesktopToggleController({
  api,
  post,
  listen = (target, event, callback) => target.addEventListener(event, callback),
  session = () => ({active: true}),
  endpoint,
  fieldSelector,
  inputSelector,
  statusSelector,
  errorDetailKey,
  unavailableFallbackKey,
  conflictFallbackKey,
  hintKey,
  extraStatus = null,
  dialogSelector = "#settings",
}) {
  let current = null;
  let inflight = false;
  let queuedDesired = null;
  let pending = null;
  let errorState = null;
  const viewGuard = createRequestGuard(session);
  const postGuard = createRequestGuard(session);

  function paint() {
    const field = $(fieldSelector);
    const input = /** @type {HTMLInputElement | null} */ ($(inputSelector));
    const status = $(statusSelector);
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
        current.message || t(unavailableFallbackKey),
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
        current.message || t(conflictFallbackKey),
      ));
      setTone(status, "error");
      return;
    }
    if (typeof extraStatus === "function") {
      const custom = extraStatus(current);
      if (custom) {
        setText(status, custom.text);
        setTone(status, custom.tone || "");
        return;
      }
    }
    setText(status, t(hintKey));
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
      viewGuard.invalidate();
      paint();
      return;
    }
    const scope = session();
    const seq = viewGuard.next();
    const postAtStart = postGuard.current();
    try {
      const snapshot = await api(endpoint);
      if (!viewGuard.isAlive(scope, seq) || postAtStart !== postGuard.current() || inflight) return;
      errorState = null;
      applySnapshot(snapshot);
    } catch (error) {
      if (!viewGuard.isAlive(scope, seq) || postAtStart !== postGuard.current() || inflight) return;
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
        id: newUUID(),
        enabled: desired,
        baselineOp: current?.last_operation || "",
      };
    }
    const pSeq = postGuard.next();
    viewGuard.invalidate();
    inflight = true;
    errorState = null;
    paint();
    const scope = session();
    let nextQueued = null;
    try {
      const snapshot = await post(endpoint, {
        operation_id: pending.id,
        enabled: desired,
      });
      if (!postGuard.isAlive(scope, pSeq)) return;
      viewGuard.invalidate();
      pending = null;
      inflight = false;
      applySnapshot(snapshot);
      if (queuedDesired !== null) {
        nextQueued = queuedDesired;
        queuedDesired = null;
      }
    } catch (error) {
      if (!postGuard.isAlive(scope, pSeq)) return;
      if (!error?.status && queuedDesired !== null) {
        try {
          const verified = await api(endpoint);
          if (!postGuard.isAlive(scope, pSeq)) return;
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
          if (!postGuard.isAlive(scope, pSeq)) return;
          inflight = false;
          errorState = verifyError;
          queuedDesired = null;
          paint();
        }
      } else {
        inflight = false;
        if (error?.status) {
          pending = null;
          if (error.details?.[errorDetailKey]) current = error.details[errorDetailKey];
        }
        errorState = error;
        queuedDesired = null;
        paint();
      }
    }
    if (nextQueued !== null && postGuard.isAlive(scope, pSeq) && current && nextQueued !== Boolean(current.enabled)) {
      void submitToggle(nextQueued);
    }
  }

  const toggle = /** @type {HTMLInputElement | null} */ ($(inputSelector));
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
    viewGuard.invalidate();
    postGuard.invalidate();
    inflight = false;
    queuedDesired = null;
  }

  const settingsDialog = $(dialogSelector);
  if (settingsDialog?.addEventListener) {
    listen(settingsDialog, "close", () => {
      viewGuard.invalidate();
    });
  }

  return {
    open, relocalize, stop,
    closeState: () => ({pending: Boolean(inflight || pending), revision: pending?.id}),
  };
}
