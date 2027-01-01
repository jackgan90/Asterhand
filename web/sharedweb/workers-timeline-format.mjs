import {t} from "./i18n.mjs";

export const TERMINAL_STATES = new Set([
  "completed",
  "failed",
  "cancelled",
  "cancelled_authorization_revoked",
  "interrupted",
  "blocked_unsupported_approval",
  "blocked_unsupported_user_input",
]);

const TURN_STATE_KEYS = {
  prepared: "web.workers.turn_state_prepared",
  running: "web.workers.turn_state_running",
  waiting_approval: "web.workers.turn_state_waiting_approval",
  waiting_input: "web.workers.turn_state_waiting_input",
  completed: "web.workers.turn_state_completed",
  failed: "web.workers.turn_state_failed",
  cancelled: "web.workers.turn_state_cancelled",
  cancelled_authorization_revoked: "web.workers.turn_state_cancelled_authorization_revoked",
  interrupted: "web.workers.turn_state_interrupted",
  reconciliation_required: "web.workers.turn_state_reconciliation_required",
  blocked_unsupported_approval: "web.workers.turn_state_blocked_unsupported_approval",
  blocked_unsupported_user_input: "web.workers.turn_state_blocked_unsupported_user_input",
};

export function turnStateLabel(state) {
  const key = TURN_STATE_KEYS[state];
  return key ? t(key) : state;
}

export function stateTone(state) {
  if (state === "running" || state === "prepared" || state === "waiting_approval" || state === "waiting_input") return "warn";
  if (state === "completed" || state === "idle") return "ok";
  if (state === "reconciliation_required" || state.startsWith("blocked_")) return "warn";
  if (state === "failed" || state === "interrupted" || state.startsWith("cancelled")) return "error";
  return "";
}

const pad2 = n => String(n).padStart(2, "0");

// Compact duration: 42s, 18m42s, 1h05m.
export function formatDuration(totalSeconds) {
  const s = Math.max(0, Math.floor(Number(totalSeconds) || 0));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m${pad2(s % 60)}s`;
  return `${Math.floor(s / 3600)}h${pad2(Math.floor((s % 3600) / 60))}m`;
}

// Same-day timestamps show the clock time; older ones also show the date.
export function formatTurnTime(raw, nowMs = Date.now()) {
  if (!raw) return "";
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return "";
  const now = new Date(nowMs);
  const clock = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
  if (d.toDateString() === now.toDateString()) return `${clock}:${pad2(d.getSeconds())}`;
  return `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${clock}`;
}

export function formatLogTime(raw) {
  if (!raw) return "";
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return "";
  return d.toTimeString().slice(0, 8);
}
