import {hotkeyRecorder, sameBinding} from "./hotkey-recorder.mjs";
import {localizeError, localizeMessage, t} from "./sharedweb/i18n.mjs";
import {editingSession, editorOperation, newOperationID} from "./sharedassets/live-editors.mjs";
import {createRequestGuard, settingsAttached} from "./settings-async.mjs";
import {setText, setTone} from "./settings-feedback.mjs";

const failure = code => Object.assign(new Error(code), {code});
const select = name => document.querySelector("#capture-" + name);

/** @param {any} options */
export function captureSettings({api, post, listen, session, editors, draftChanged}) {
  const dialog = /** @type {HTMLDialogElement} */ (document.querySelector("#settings"));
  const form = /** @type {HTMLFormElement} */ (select("form"));
  const fields = /** @type {any} */ (form.elements);
  const state = /** @type {HTMLElement} */ (select("state"));
  const feedback = /** @type {HTMLElement} */ (select("feedback"));
  const controls = /** @type {HTMLFieldSetElement} */ (select("fields"));
  const apply = /** @type {HTMLButtonElement} */ (select("apply"));
  const reload = /** @type {HTMLButtonElement} */ (select("reload"));
  const retry = /** @type {HTMLButtonElement} */ (select("retry"));
  const reset = /** @type {HTMLButtonElement} */ (select("reset"));
  let current, base, message, saving, pending, starting = false;
  const recordingGuard = createRequestGuard(session), readGuard = createRequestGuard(session);
  let refreshRequested = false, editVersion = 0;
  const lifetime = editingSession();
  const recorder = hotkeyRecorder({
    prefix:"capture", fields, post, listen, run:startRecording,
    onRecorded:binding => save({binding}, {recorded:true}),
  });
  const {binding, label, setBinding} = recorder;
  const read = () => ({enabled:fields.enabled.checked, binding:binding(), hide_chat:fields.hide_chat.checked});
  const stale = () => base && base.revision !== current?.desired.revision;
  const dirty = () => base && (fields.enabled.checked !== base.enabled ||
    fields.hide_chat.checked !== base.hide_chat || !sameBinding(binding(), base.binding));
  const busy = () => Boolean(saving || starting || recorder.active() || pending);

  function fill(value) {
    fields.enabled.checked = value.enabled;
    fields.hide_chat.checked = value.hide_chat;
    setBinding(value.binding);
  }

  function paint() {
    if (current) {
      const {desired, registration, effective_binding:effective, error_key:key, error_args:args} = current;
      let text, tone = "warn";
      if (!current.supported) text = t("web.desktop.reg.unsupported");
      else if (registration === "registered" && effective) {
        text = t("web.desktop.state.active", {binding:label(effective)});
        tone = "ok";
      } else if (registration === "disabled") {
        text = t("web.capture.disabled");
        tone = "muted";
      } else {
        const fallback = registration === "conflict" ? t("web.desktop.reg.conflict") : t("web.desktop.reg.pending");
        const reason = localizeMessage(key, args, fallback);
        text = t("web.desktop.state.inactive_with_reason", {reason, desired:label(desired.binding)});
        if (registration === "conflict" || registration === "config_invalid") tone = "error";
      }
      if (current.cleanup_pending) text += t("web.desktop.state.cleanup_pending");
      setText(state, text);
      setTone(state, tone);
    }
    const outstanding = Boolean(pending && !saving);
    const warning = outstanding ? t("web.capture.unknown") :
      stale() ? t("web.capture.stale") : message ? localizeError(message, "web.settings.save_failed") : "";
    setText(feedback, warning);
    setTone(feedback, warning ? "error" : "");
    feedback.hidden = !warning;
    const unavailable = !current?.hotkey_available || current?.error_code === "unsupported_version";
    const locked = Boolean(saving || outstanding);
    controls.disabled = unavailable || locked || current?.registration === "config_invalid";
    form.setAttribute("aria-busy", String(Boolean(saving)));
    reset.disabled = unavailable || locked || Boolean(stale());
    apply.hidden = !dirty();
    apply.disabled = controls.disabled || Boolean(stale());
    reload.hidden = !stale() && !outstanding && !(!current && message);
    reload.disabled = Boolean(saving);
    retry.hidden = unavailable || current?.registration === "config_invalid" ||
      (!current.cleanup_pending && (!current.desired.enabled || current.registration === "registered"));
    retry.disabled = locked || Boolean(stale());
  }

  // A menu or another window may write during an edit. Keep the original
  // baseline until the user explicitly reloads or our own operation commits.
  function receive(value, replace = false) {
    if (!value?.desired?.binding) return;
    current = value;
    if (pending && value.last_operation === pending.id) {
      accept(value, pending);
      return;
    }
    if (pending && value.desired.revision !== pending.revision) pending = null;
    if (!pending && (replace || !base || (!dirty() && !recorder.active()))) {
      base = value.desired;
      fill(base);
      message = null;
    }
    paint();
  }

  async function refresh(replace = false) {
    const scope = session(), sequence = readGuard.next();
    if (!scope?.active) return;
    if (saving) { refreshRequested = true; return; }
    try {
      const value = await api("/api/desktop/capture");
      if (readGuard.isAlive(scope, sequence)) receive(value, replace);
    } catch (error) {
      if (readGuard.isAlive(scope, sequence)) { message = error; paint(); }
    }
  }

  function accept(value, request) {
    current = value;
    base = value.desired;
    const retained = request.retained;
    fill(base);
    // Immediate switches save only themselves. Keep a separate manual draft.
    if (retained) {
      if (!request.patch.binding) setBinding(retained.binding);
      if (request.patch.enabled === undefined) fields.enabled.checked = retained.enabled;
      if (request.patch.hide_chat === undefined) fields.hide_chat.checked = retained.hide_chat;
    }
    message = pending = null;
    if (request.recorded) recorder.paintRecordStatus("done");
    paint();
  }

  /**
   * @param {any} patch
   * @param {{recorded?: boolean, id?: string, stillCurrent?: () => boolean}} [options]
   */
  async function save(patch, {recorded = false, id = newOperationID(), stillCurrent = undefined} = {}) {
    if (saving || pending || !base || !session()?.active) throw failure("busy");
    if (stale()) throw failure("conflict");
    const request = {id, revision:base.revision, patch, recorded,
      retained:patch.reset ? null : read()};
    const active = () => saving === request && session()?.active;
    saving = request;
    readGuard.invalidate();
    message = null;
    paint();
    try {
      await recorder.endRecording();
      if (!active()) throw failure("editor_closed");
      if (patch.binding && !sameBinding(base.binding, patch.binding)) {
        await post("/api/desktop/check", {action:"capture", binding:patch.binding});
      }
      if (!active() || (stillCurrent && !stillCurrent())) throw failure("conflict");
      pending = request;
      const value = await editorOperation(post, "settings_patch", id, {
        settings:"capture", expected_revision:request.revision, ...patch,
      });
      if (active()) accept(value, request);
      return "saved";
    } catch (error) {
      if (!active()) throw error;
      if (error.code && error.code !== "result_unknown") pending = null;
      // A lost reply must never lead to another registration. Query the
      // authoritative status using the original operation ID as evidence.
      let latest;
      try { latest = await api("/api/desktop/capture"); } catch { /* Leave the operation unresolved. */ }
      if (!active()) throw error;
      if (pending && latest?.last_operation === id) {
        accept(latest, request);
        return "saved";
      }
      if (patch.enabled !== undefined && !patch.binding) fields.enabled.checked = base.enabled;
      if (patch.hide_chat !== undefined && !patch.binding) fields.hide_chat.checked = base.hide_chat;
      if (recorded) setBinding(base.binding);
      if (latest) receive(latest);
      message = error;
      throw error;
    } finally {
      if (active()) {
        saving = null;
        paint();
        if (refreshRequested) {
          refreshRequested = false;
          void refresh();
        }
      }
    }
  }

  async function startRecording(fn) {
    if (starting || saving || pending || stale() || !session()?.active) return;
    const version = recordingGuard.current();
    starting = true;
    try { await fn(); }
    catch (error) { if (version === recordingGuard.current()) { message = error; paint(); } }
    finally { if (version === recordingGuard.current()) starting = false; }
  }

  function submit(patch) {
    if (busy() || stale()) {
      if (base) {
        if (patch.enabled !== undefined) fields.enabled.checked = base.enabled;
        if (patch.hide_chat !== undefined) fields.hide_chat.checked = base.hide_chat;
      }
      paint();
      return;
    }
    void save(patch).catch(() => { /* save paints the rejection and preserves the draft. */ });
  }

  for (const key of ["ctrl", "alt", "shift", "key"]) {
    listen(fields[key], "change", () => {
      recorder.recordInput.value = label(binding());
      message = null;
      paint();
    });
  }
  listen(form, "submit", event => event.preventDefault());
  listen(fields.enabled, "change", () => submit({enabled:fields.enabled.checked}));
  listen(fields.hide_chat, "change", () => submit({hide_chat:fields.hide_chat.checked}));
  listen(reset, "click", () => submit({reset:true}));
  listen(apply, "click", () => submit(read()));
  listen(reload, "click", () => { void refresh(true); });
  listen(retry, "click", () => submit({enabled:base.enabled}));

  const editor = editors.register({
    editingSession: lifetime,
    target:() => base && current?.hotkey_available && current.registration !== "config_invalid" ?
      {kind:"settings", settings:"capture", baseline_revision:base.revision} : null,
    ownsInput:target => form.contains(target),
    busy, read,
    apply(value) {
      if (stale()) throw failure("conflict");
      if (!recorder.validKey(value.binding.key) || value.binding.modifiers.some(m => !["ctrl","alt","shift"].includes(m))) {
        throw failure("invalid_parameters");
      }
      fill(value);
      editVersion++;
      draftChanged?.();
      message = null;
      paint();
    },
    commit:(id, before, stillCurrent) => save(before.content, {id, stillCurrent}),
  });

  function stop() {
    recordingGuard.invalidate();
    readGuard.invalidate();
    starting = refreshRequested = false;
    saving = null;
    lifetime.end();
    editor.invalidate();
    void recorder.endRecording();
  }
  listen(dialog, "close", stop);
  return {
    open() {
      lifetime.begin();
      return refresh(true);
    },
    refreshIfOpen:() => settingsAttached(dialog) && refresh(),
    endRecording: recorder.endRecording,
    closeState: () => ({
      dirty: Boolean(dirty()), recording: recorder.active(),
      pending: Boolean(saving || pending || starting), revision: [base?.revision, editVersion].join("/"),
      save: stale() ? undefined : async () => {
        try { await save(read()); return !dirty(); }
        catch { return false; }
      },
    }),
    dispose() { stop(); editor.dispose(); },
    relocalize() { paint(); recorder.paintRecordStatus(); },
    stop,
  };
}
