/**
 * Pure tool-group summarization and adaptive-velocity progressive text reveal
 * for the shared desktop collaboration panel. Zero DOM dependencies.
 *
 * @typedef {import("../../types/workers.d.ts").WorkerLogEntry} WorkerLogEntry
 */

const MIN_STREAM_RATE = 22;
const BASE_MAX_STREAM_RATE = 900;
const INITIAL_REVEAL_SPAN_SEC = 0.72;
const MAX_FRAME_DT_SEC = 0.08;
const DEFAULT_INITIAL_SNAP_CHARS = 160;

/**
 * Reports whether a renderable log entry belongs inside a collapsible tool-call
 * output group rather than inline prose (`commentary` / `steer`).
 * @param {WorkerLogEntry | null | undefined} entry
 * @returns {boolean}
 */
export function isToolGroupEntry(entry) {
  if (!entry) return false;
  return entry.kind !== "commentary" && entry.kind !== "steer";
}

/**
 * Summarizes a consecutive group of tool-call log entries into a single
 * localized header state. Deduplicates start/complete transitions sharing an
 * `item_id` and clears orphaned running states once the turn reaches terminal.
 * @param {WorkerLogEntry[]} entries
 * @param {{terminal?: boolean}} [options]
 */
export function summarizeToolGroup(entries, {terminal = false} = {}) {
  const list = Array.isArray(entries) ? entries : [];
  /** @type {Map<string, {running: boolean, failed: boolean}>} */
  const byItem = new Map();
  let unkeyedRunning = 0;
  let unkeyedFailed = 0;
  for (const entry of list) {
    if (!entry) continue;
    const isFailed = entry.tool_status === "failed" || (typeof entry.exit_code === "number" && entry.exit_code !== 0);
    const isRunning = entry.tool_status === "running";
    if (entry.item_id && (entry.tool_status || typeof entry.exit_code === "number")) {
      byItem.set(entry.item_id, {running: isRunning, failed: isFailed});
    } else if (!entry.item_id) {
      if (isRunning) unkeyedRunning++;
      if (isFailed) unkeyedFailed++;
    }
  }
  let running = unkeyedRunning;
  let failed = unkeyedFailed;
  for (const status of byItem.values()) {
    if (status.running) running++;
    if (status.failed) failed++;
  }
  if (terminal) running = 0;
  const count = list.length;
  if (running > 0) {
    return {
      count,
      running,
      failed,
      tone: "running",
      key: count === 1 ? "web.desktop_panel.tool_group_running_one" : "web.desktop_panel.tool_group_running",
      args: {count: String(count)},
    };
  }
  if (failed > 0) {
    return {
      count,
      running,
      failed,
      tone: "error",
      key: count === 1 ? "web.desktop_panel.tool_group_failed_one" : "web.desktop_panel.tool_group_failed",
      args: {count: String(count), failed: String(failed)},
    };
  }
  return {
    count,
    running,
    failed,
    tone: "",
    key: count === 1 ? "web.desktop_panel.tool_group_one" : "web.desktop_panel.tool_group",
    args: {count: String(count)},
  };
}

/**
 * Adjusts a UTF-16 slice index so it never splits a surrogate pair.
 * @param {string} text
 * @param {number} index
 * @returns {number}
 */
export function snapCodePointBoundary(text, index) {
  if (index <= 0) return 0;
  if (index >= text.length) return text.length;
  const prev = text.charCodeAt(index - 1);
  const curr = text.charCodeAt(index);
  if (prev >= 0xd800 && prev <= 0xdbff && curr >= 0xdc00 && curr <= 0xdfff) {
    return index + 1;
  }
  return index;
}

/**
 * Computes the damped reveal velocity (chars/sec) for one animation frame.
 * Fast arrivals and large backlogs accelerate catch-up; slower arrivals ease
 * back down so text reveals smoothly without lagging far behind live output.
 * @param {{backlog: number, arrivalRate: number, currentRate: number, dt: number}} params
 * @returns {number}
 */
export function computeNextStreamRate({backlog, arrivalRate, currentRate, dt}) {
  const horizon = backlog > 400 ? 0.42 : backlog > 150 ? 0.62 : 0.85;
  const catchUpRate = backlog / horizon;
  const maxRate = Math.max(BASE_MAX_STREAM_RATE, backlog / 0.55);
  const desired = Math.min(maxRate, Math.max(MIN_STREAM_RATE, Math.max(arrivalRate, catchUpRate)));
  if (currentRate <= 0) return desired;
  const alpha = Math.min(1, Math.max(0, dt * (desired > currentRate ? 10 : 6)));
  return currentRate + (desired - currentRate) * alpha;
}

/**
 * Asymmetric EMA update for arrival speed: slows responsively when generation
 * decelerates and accelerates promptly when generation speeds up.
 * @param {number} prevRate
 * @param {boolean} hasAppended
 * @param {number} deltaChars
 * @param {number} elapsedMs
 * @returns {number}
 */
function nextArrivalRate(prevRate, hasAppended, deltaChars, elapsedMs) {
  const dtSec = Math.min(3.0, Math.max(0.25, elapsedMs / 1000));
  const instRate = deltaChars / dtSec;
  if (!hasAppended) return instRate;
  return instRate < prevRate ? prevRate * 0.3 + instRate * 0.7 : prevRate * 0.4 + instRate * 0.6;
}

/**
 * Creates a frame-paced progressive text revealer for live preview output.
 * @param {{
 *   onRender: (visibleText: string, done: boolean) => void,
 *   now?: () => number,
 *   requestFrame?: ((cb: (ts: number) => void) => number) | null,
 *   cancelFrame?: ((id: number) => void) | null,
 *   prefersReducedMotion?: () => boolean,
 *   initialSnapThreshold?: number,
 * }} options
 */
export function createAdaptiveTextStreamer({
  onRender,
  now = () => (typeof performance !== "undefined" ? performance.now() : Date.now()),
  requestFrame = null,
  cancelFrame = null,
  prefersReducedMotion = () => false,
  initialSnapThreshold = DEFAULT_INITIAL_SNAP_CHARS,
}) {
  const s = {
    segmentID: "", target: "", displayed: 0, lastRendered: -1,
    arrivalRate: 0, currentRate: 0, lastAppendAt: 0, lastFrameAt: 0,
    hasAppended: false, observedAny: false, visible: true, disposed: false,
    /** @type {number | null} */
    frameID: null,
  };
  const stopFrame = () => { if (s.frameID !== null) { cancelFrame?.(s.frameID); s.frameID = null; } };
  const emit = index => {
    const safe = index >= s.target.length ? s.target.length : snapCodePointBoundary(s.target, index);
    if (safe === s.lastRendered) return;
    s.lastRendered = safe;
    onRender(s.target.slice(0, safe), safe >= s.target.length);
  };
  const snapToEnd = () => { stopFrame(); s.displayed = s.target.length; s.currentRate = 0; emit(s.target.length); };

  function step() {
    s.frameID = null;
    if (s.disposed || !s.visible) return;
    const tNow = now();
    const dt = Math.min(MAX_FRAME_DT_SEC, Math.max(0.004, (tNow - s.lastFrameAt) / 1000));
    s.lastFrameAt = tNow;
    const backlog = s.target.length - s.displayed;
    if (backlog <= 0) { snapToEnd(); return; }
    s.currentRate = computeNextStreamRate({backlog, arrivalRate: s.arrivalRate, currentRate: s.currentRate, dt});
    s.displayed = Math.min(s.target.length, s.displayed + s.currentRate * dt);
    if (s.target.length - s.displayed < 0.5) s.displayed = s.target.length;
    emit(Math.floor(s.displayed));
    if (s.displayed < s.target.length && requestFrame) s.frameID = requestFrame(step);
  }
  const ensureRunning = () => {
    if (s.frameID !== null || s.disposed || !s.visible || !requestFrame || s.displayed >= s.target.length) return;
    s.lastFrameAt = now();
    s.frameID = requestFrame(step);
  };

  /** @param {string | null | undefined} text @param {string | null | undefined} [id] */
  function setTarget(text, id = "", {reflow = false, reset = false} = {}) {
    const nextText = text || "", nextID = id || "";
    if (!nextText) {
      stopFrame();
      Object.assign(s, {segmentID: nextID, target: "", displayed: 0, arrivalRate: 0, currentRate: 0, hasAppended: false, observedAny: true});
      emit(0);
      return {grew: false, active: false};
    }
    const instant = s.disposed || !s.visible || Boolean(prefersReducedMotion()) || !requestFrame;
    // New Markdown syntax can change a previously visible suffix, e.g. when
    // an ordinary line becomes a table. Keep the reading position and speed.
    if (reflow && nextID === s.segmentID && s.target) {
      s.target = nextText;
      s.displayed = Math.min(s.displayed, nextText.length);
      if (instant || s.displayed === nextText.length) snapToEnd(); else ensureRunning();
      return {grew: true, active: s.displayed < s.target.length};
    }
    const sameSegment = !reset && s.observedAny && nextID === s.segmentID && s.target.length > 0 && nextText.startsWith(s.target);
    if (sameSegment && nextText.length === s.target.length) {
      if (instant && s.displayed < s.target.length) snapToEnd();
      return {grew: false, active: s.displayed < s.target.length};
    }
    const tNow = now();
    if (sameSegment) {
      s.arrivalRate = nextArrivalRate(s.arrivalRate, s.hasAppended, nextText.length - s.target.length, tNow - s.lastAppendAt);
      s.hasAppended = true;
      s.lastAppendAt = tNow;
      s.target = nextText;
      if (instant) snapToEnd(); else ensureRunning();
      return {grew: true, active: s.displayed < s.target.length};
    }
    const initialLarge = !s.observedAny && nextText.length > initialSnapThreshold;
    Object.assign(s, {observedAny: true, segmentID: nextID, target: nextText, lastAppendAt: tNow, hasAppended: false, lastRendered: -1});
    if (instant || initialLarge) {
      s.arrivalRate = 0;
      snapToEnd();
      return {grew: !initialLarge, active: false};
    }
    s.arrivalRate = s.currentRate = Math.max(MIN_STREAM_RATE, nextText.length / INITIAL_REVEAL_SPAN_SEC);
    s.displayed = snapCodePointBoundary(nextText, 1);
    emit(s.displayed);
    if (s.displayed < s.target.length) ensureRunning();
    return {grew: true, active: s.displayed < s.target.length};
  }

  return {
    setTarget,
    setVisible(next) {
      const shown = Boolean(next);
      if (s.visible === shown) return;
      s.visible = shown;
      if (!shown) stopFrame();
      else if (s.target && s.displayed < s.target.length) snapToEnd();
    },
    snap: snapToEnd,
    dispose() { s.disposed = true; stopFrame(); },
    isAnimating: () => s.frameID !== null && s.displayed < s.target.length,
    get currentRate() { return s.currentRate; },
    get displayedLength() { return Math.floor(s.displayed); },
  };
}
