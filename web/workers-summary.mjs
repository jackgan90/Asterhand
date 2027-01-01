import {node, removeChildNode} from "./sharedweb/ui.mjs";
import {t} from "./sharedweb/i18n.mjs";
import {formatDuration} from "./sharedweb/workers-timeline-format.mjs";

/**
 * @typedef {import("../types/workers.d.ts").WorkerInfo} WorkerInfo
 * @typedef {import("../types/workers.d.ts").WorkerSummary} WorkerSummary
 */

/**
 * @param {string} hint
 * @param {boolean} expanded
 * @param {(() => void) | undefined} onToggle
 */
function buildRoleHintElement(hint, expanded, onToggle) {
  const wrap = node("div", null, "worker-role-hint");
  const head = node("div", null, "worker-role-hint-head");
  head.append(node("span", t("web.workers.role_hint_heading"), "worker-role-hint-title"));
  const long = hint.length > 160 || hint.split("\n").length > 2;
  if (long) {
    const btn = node("button", t(expanded ? "web.workers.collapse" : "web.workers.expand"), "link-button");
    btn.type = "button";
    btn.addEventListener("click", () => onToggle?.());
    head.append(btn);
  }
  const body = node("div", hint, "worker-role-hint-body");
  if (long && !expanded) body.dataset.clamped = "true";
  wrap.append(head, body);
  return wrap;
}

// In-place Worker summary updater: updates duration counters without replacing
// role-hint controls or surrounding header buttons.
/**
 * @param {() => void} [onToggleRoleHint]
 */
export function createWorkerSummaryUpdater(onToggleRoleHint) {
  const el = node("section", null, "worker-summary");
  /** @type {HTMLDivElement | null} */
  let roleEl = null;
  /** @type {string | null} */
  let lastRoleSig = null;
  /** @type {HTMLDivElement | null} */
  let statsEl = null;
  /** @type {HTMLSpanElement | null} */
  let turnsSpan = null;
  /** @type {HTMLSpanElement | null} */
  let turnsDurSpan = null;
  /** @type {HTMLSpanElement | null} */
  let wallDurSpan = null;
  /** @type {HTMLSpanElement | null} */
  let attSpan = null;
  /** @type {HTMLElement | null} */
  let partialEl = null;
  /** @type {string | null} */
  let lastStatsSig = null;

  /**
   * @param {WorkerInfo | null | undefined} worker
   * @param {WorkerSummary | null | undefined} summary
   * @param {{roleHintExpanded?: boolean, localeRev?: number, force?: boolean}} [options]
   * @returns {boolean}
   */
  function update(worker, summary, {roleHintExpanded = false, localeRev = 0, force = false} = {}) {
    const langMark = `${localeRev}:${t("web.workers.turns_heading")}`;
    const hint = String(worker?.role_hint || "").trim();
    const roleSig = hint ? `${hint}|${roleHintExpanded ? 1 : 0}|${langMark}` : "";
    let layoutDirty = false;

    if (force || roleSig !== lastRoleSig) {
      lastRoleSig = roleSig;
      roleEl = hint ? buildRoleHintElement(hint, roleHintExpanded, onToggleRoleHint) : null;
      layoutDirty = true;
    }

    const statsSig = summary
      ? `${summary.turn_count || 0}|${summary.turns_seconds || 0}|${summary.wall_seconds || 0}|${summary.attention_count || 0}|${summary.partial ? 1 : 0}|${langMark}`
      : "";
    if (force || statsSig !== lastStatsSig) {
      lastStatsSig = statsSig;
      if (!summary) {
        if (statsEl || partialEl) layoutDirty = true;
        statsEl = null;
        partialEl = null;
      } else {
        if (!statsEl) {
          statsEl = node("div", null, "worker-summary-stats");
          turnsSpan = node("span", "");
          turnsDurSpan = node("span", "");
          wallDurSpan = node("span", "");
          statsEl.append(turnsSpan, turnsDurSpan, wallDurSpan);
          attSpan = null;
          layoutDirty = true;
        }
        if (turnsSpan) turnsSpan.textContent = t("web.workers.summary_turns", {count: String(summary.turn_count || 0)});
        if (turnsDurSpan) turnsDurSpan.textContent = t("web.workers.summary_turns_seconds", {duration: formatDuration(summary.turns_seconds)});
        if (wallDurSpan) wallDurSpan.textContent = t("web.workers.summary_wall_seconds", {duration: formatDuration(summary.wall_seconds)});
        if ((summary.attention_count || 0) > 0) {
          const attText = t("web.workers.summary_attention", {count: String(summary.attention_count)});
          if (!attSpan) {
            attSpan = node("span", attText, "worker-summary-attention");
            statsEl.append(attSpan);
          } else {
            attSpan.textContent = attText;
          }
        } else if (attSpan) {
          removeChildNode(statsEl, attSpan);
          attSpan = null;
        }
        if (summary.partial) {
          const pText = t("web.workers.summary_partial");
          if (!partialEl) {
            partialEl = node("small", pText, "harness-note");
            layoutDirty = true;
          } else {
            partialEl.textContent = pText;
          }
        } else if (partialEl) {
          partialEl = null;
          layoutDirty = true;
        }
      }
    }

    const children = [];
    if (roleEl) children.push(roleEl);
    if (statsEl) children.push(statsEl);
    if (partialEl) children.push(partialEl);
    if (layoutDirty) el.replaceChildren(...children);
    return children.length > 0;
  }

  return {el, update};
}

// Stateless helper retained for standalone callers.
/**
 * @param {WorkerInfo | null | undefined} worker
 * @param {WorkerSummary | null | undefined} summary
 * @param {{roleHintExpanded?: boolean, onToggleRoleHint?: () => void}} [options]
 */
export function renderWorkerSummary(worker, summary, {roleHintExpanded = false, onToggleRoleHint = undefined} = {}) {
  const u = createWorkerSummaryUpdater(onToggleRoleHint);
  return u.update(worker, summary, {roleHintExpanded, force: true}) ? u.el : null;
}
