import {isRevisionConflict} from "./settings-async.mjs";

export {isRevisionConflict};

const flashTimers = new WeakMap();

export function setText(el, text) {
  if (!el) return;
  const next = text == null ? "" : String(text);
  if (el.textContent !== next) el.textContent = next;
}

export function setTone(el, tone) {
  if (!el?.dataset) return;
  if (!tone) {
    if ("tone" in el.dataset) delete el.dataset.tone;
    return;
  }
  if (el.dataset.tone !== tone) el.dataset.tone = tone;
}

export function clearSavedFlash(el, clock = globalThis) {
  if (!el) return;
  const prev = flashTimers.get(el);
  if (prev !== undefined) {
    clock.clearTimeout?.(prev);
    flashTimers.delete(el);
  }
  el.classList?.remove("show");
  el.hidden = true;
}

export function flashSaved(el, ms = 1500, clock = globalThis) {
  if (!el) return;
  const prev = flashTimers.get(el);
  if (prev !== undefined) clock.clearTimeout?.(prev);
  el.hidden = false;
  el.classList?.add("show");
  const timer = clock.setTimeout?.(() => {
    flashTimers.delete(el);
    el.classList?.remove("show");
    el.hidden = true;
  }, ms);
  if (timer !== undefined) flashTimers.set(el, timer);
}
