import {localizeError, t} from "./i18n.mjs";
import {setText, setTone} from "./settings-feedback.mjs";

const recordStatusKeys = {
  idle: "web.desktop.record_hint",
  waiting: "web.desktop.record_waiting",
  done: "web.desktop.record_done",
  cancelled: "web.desktop.record_cancelled",
  ime: "web.desktop.record_ime_hint",
};

function normalizeBinding(value) {
  return {
    modifiers: [...(value?.modifiers || [])].sort(),
    key: value?.key || "",
  };
}

export function sameBinding(a, b) {
  const ba = normalizeBinding(a), bb = normalizeBinding(b);
  return ba.key === bb.key &&
    ba.modifiers.length === bb.modifiers.length &&
    ba.modifiers.every((m, idx) => m === bb.modifiers[idx]);
}

// Both forms use the same exclusive server recorder. A WM_HOTKEY for an
// already registered key arrives through poll instead of a browser keydown.
/**
 * @param {{
 *   prefix: string,
 *   fields: any,
 *   listen: any,
 *   run: any,
 *   post: any,
 *   onStart?: () => void,
 *   onRecorded: (binding: any) => any,
 * }} options
 */
export function hotkeyRecorder({prefix, fields, listen, run, post, onStart, onRecorded}) {
  const recordInput = /** @type {HTMLInputElement} */ (document.querySelector(`#${prefix}-record`));
  const recordStatus = /** @type {HTMLElement} */ (document.querySelector(`#${prefix}-record-status`));
  const recordCancel = /** @type {HTMLButtonElement} */ (document.querySelector(`#${prefix}-record-cancel`));
  const page = crypto.randomUUID();
  let recording, poll, recordingGeneration = 0;
  /** @type {string | {error: any}} */
  let recordMode = "idle";
  let cancellation = Promise.resolve();
  const key = /** @type {HTMLSelectElement} */ (document.querySelector(`#${prefix}-key`));
  for (const name of [..."ABCDEFGHIJKLMNOPQRSTUVWXYZ"].map(c => "Key" + c)
    .concat([..."0123456789"].map(c => "Digit" + c),
      Array.from({length: 11}, (_, i) => "F" + (i + 1)),
      ["Space", "Tab", "Enter", "Pause", "Insert", "Delete", "Home", "End", "PageUp", "PageDown"])) {
    const option = document.createElement("option");
    option.value = name; option.textContent = name.replace(/^(Key|Digit)/, ""); key.append(option);
  }
  function binding() {
    return {modifiers: ["ctrl", "alt", "shift"].filter(m => fields[m].checked), key: fields.key.value};
  }
  function label(value) {
    return [...value.modifiers.map(m => m[0].toUpperCase() + m.slice(1)), value.key.replace(/^(Key|Digit)/, "")].join("+");
  }
  function setBinding(value) {
    for (const m of ["ctrl", "alt", "shift"]) fields[m].checked = value.modifiers.includes(m);
    fields.key.value = value.key; recordInput.value = label(value);
  }
  function paintRecordStatus(mode = recordMode) {
    recordMode = mode;
    if (typeof mode === "object" && mode?.error) {
      setText(recordStatus, localizeError(mode.error));
      setTone(recordStatus, "error");
      return;
    }
    setText(recordStatus, t(recordStatusKeys[mode] || recordStatusKeys.idle));
    setTone(recordStatus, "");
  }
  async function endRecording() {
    recordingGeneration++;
    const previous = recording; recording = null; clearTimeout(poll);
    recordCancel.hidden = true;
    if (previous) {
      cancellation = cancelLease(previous);
      paintRecordStatus("idle");
    }
    await cancellation;
  }
  async function cancelLease(lease) {
    if (!lease) return;
    try { await post("/api/desktop/recording/cancel", {page_id: page, recording_id: lease.recording_id}); }
    catch { /* The server lease still expires independently after 30 seconds. */ }
  }
  function validKey(name) {
    return [...key.options].some(o => o.value === name);
  }
  async function recordPoll() {
    if (!recording) return;
    const lease = recording, generation = recordingGeneration;
    const active = () => recording === lease && generation === recordingGeneration;
    try {
      const value = await post("/api/desktop/recording/poll", {page_id: page, recording_id: lease.recording_id});
      if (!active()) return;
      if (value.binding) {
        const nextBinding = value.binding;
        setBinding(nextBinding);
        onStart?.();
        const cancelled = endRecording();
        const finishing = recordingGeneration;
        await cancelled;
        if (finishing === recordingGeneration) await run(() => onRecorded(nextBinding));
        return;
      }
      poll = setTimeout(recordPoll, 250);
    } catch (error) {
      if (active()) {
        const ended = endRecording();
        paintRecordStatus({error});
        await ended;
      }
    }
  }
  listen(document.querySelector(`#${prefix}-record-start`), "click", () => run(async () => {
    const cancelled = endRecording();
    const generation = recordingGeneration;
    await cancelled;
    if (generation !== recordingGeneration) return;
    onStart?.();
    const lease = await post("/api/desktop/recording/start", {page_id: page});
    if (generation !== recordingGeneration) {
      await cancelLease(lease);
      return;
    }
    recording = lease;
    recordCancel.hidden = false;
    paintRecordStatus("waiting");
    recordInput.focus();
    void recordPoll();
  }));
  listen(recordInput, "keydown", event => {
    if (!recording || event.isComposing || event.repeat) return;
    event.preventDefault(); event.stopPropagation();
    if (event.key === "Escape") { void endRecording(); paintRecordStatus("cancelled"); return; }
    const identity = /^[a-z]$/i.test(event.key) ? "Key" + event.key.toUpperCase() : /^[0-9]$/.test(event.key) ? "Digit" + event.key : event.code;
    if (/^(Key|Digit)/.test(identity) && !/^[a-z0-9]$/i.test(event.key)) { paintRecordStatus("ime"); return; }
    if (event.metaKey || (!event.ctrlKey && !event.altKey) || !validKey(identity)) return;
    const nextBinding = {modifiers: [event.ctrlKey && "ctrl", event.altKey && "alt", event.shiftKey && "shift"].filter(Boolean), key: identity};
    setBinding(nextBinding);
    onStart?.(); void endRecording();
    void run(() => onRecorded(nextBinding));
  });
  listen(recordInput, "blur", () => { void endRecording(); });
  listen(recordCancel, "click", () => { void endRecording(); paintRecordStatus("cancelled"); });
  listen(window, "blur", () => { void endRecording(); });
  listen(document.querySelector("#settings"), "close", () => { void endRecording(); });
  return {binding, label, validKey, setBinding, recordInput, paintRecordStatus, endRecording,
    active: () => Boolean(recording)};
}
