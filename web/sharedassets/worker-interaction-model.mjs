/**
 * @typedef {import("../../types/workers.d.ts").WorkerInteraction} WorkerInteraction
 * @typedef {import("../../types/workers.d.ts").WorkerQuestion} WorkerQuestion
 */

export const INTERACTION_SWITCH_GUARD_MS = 400;
export const COMMAND_WRAP_THRESHOLD = 140;

export function isInteractionGuarded(nowMs, guardUntilMs) {
  return Number(nowMs) < Number(guardUntilMs);
}

export function shouldArmSwitchGuard(prevActiveID, nextActiveID, liveIDs) {
  if (!prevActiveID || !nextActiveID || nextActiveID === prevActiveID) return false;
  if (liveIDs instanceof Set) return !liveIDs.has(prevActiveID);
  if (Array.isArray(liveIDs)) return !liveIDs.includes(prevActiveID);
  return true;
}

export function shouldWrapCommand(command) {
  const text = String(command || '');
  return text.length > COMMAND_WRAP_THRESHOLD || text.includes('\n');
}

export function classifyInteractionRisk(item) {
  const hardRedline = Boolean(item?.hard_redline);
  const outsideWorkspace = Boolean(item?.outside_workspace);
  const scopeIncomplete = Boolean(item?.scope_incomplete);
  const tier = hardRedline ? 'critical' : outsideWorkspace ? 'outside' : scopeIncomplete ? 'unknown' : 'workspace';
  const riskLevel = hardRedline ? 'critical' : (item?.risk_level || ((outsideWorkspace || scopeIncomplete) ? 'high' : 'medium'));
  const allowSession = Boolean(item?.allow_session_ok) && !hardRedline && !scopeIncomplete;
  return {
    tier,
    riskLevel,
    hardRedline,
    outsideWorkspace,
    scopeIncomplete,
    allowSession,
  };
}

const COMMAND_SUMMARY_PREFIXES = new Set([
  "bash", "sh", "pwsh", "powershell", "cmd", "shell", "command", "readonly_exec",
]);

/**
 * Reports whether `candidate` equals `command` or is its ellipsis-truncated prefix.
 * @param {string} candidate
 * @param {string} command
 * @returns {boolean}
 */
function matchesCommandText(candidate, command) {
  if (!candidate) return false;
  if (candidate === command) return true;
  if (candidate.endsWith("...") || candidate.endsWith("…")) {
    const prefix = candidate.replace(/(?:\.\.\.|…)+$/, "").trimEnd();
    return Boolean(prefix) && command.startsWith(prefix);
  }
  return false;
}

/**
 * Returns the approval summary only when it adds information beyond the
 * rendered command (preventing duplicate "truncated/prefixed command + full command").
 * @param {Record<string, any> | null | undefined} item
 * @returns {string}
 */
export function distinctApprovalSummary(item) {
  const summary = typeof item?.summary === "string" ? item.summary.trim() : "";
  if (!summary) return "";
  const command = typeof item?.command === "string" ? item.command.trim() : "";
  if (!command) return summary;
  if (matchesCommandText(summary, command)) return "";
  const colon = summary.indexOf(":");
  if (colon > 0) {
    const head = summary.slice(0, colon).trim().toLowerCase();
    const rest = summary.slice(colon + 1).trim();
    const toolName = typeof item?.tool_name === "string" ? item.tool_name.trim().toLowerCase() : "";
    if (((toolName && head === toolName) || COMMAND_SUMMARY_PREFIXES.has(head)) && matchesCommandText(rest, command)) {
      return "";
    }
  }
  return summary;
}

/**
 * Formats structured human-inspection scope lines for an approval interaction
 * so desktop panels and Web Coding Workers present the same working directory,
 * split write/read paths (or fallback paths), and network request notice.
 * @param {Record<string, any> | null | undefined} item
 * @param {(key: string, args?: Record<string, string>) => string} translate
 * @returns {string[]}
 */
export function formatApprovalDetails(item, translate) {
  if (!item) return [];
  const lines = [];
  if (item.workdir) {
    lines.push(translate("common.worker_action.workdir", {path: item.workdir}));
  }
  const hasWrite = Array.isArray(item.write_paths) && item.write_paths.length > 0;
  const hasRead = Array.isArray(item.read_paths) && item.read_paths.length > 0;
  if (hasWrite) {
    lines.push(translate("common.worker_action.write_paths", {paths: item.write_paths.join(", ")}));
  }
  if (hasRead) {
    lines.push(translate("common.worker_action.read_paths", {paths: item.read_paths.join(", ")}));
  }
  if (!hasWrite && !hasRead && Array.isArray(item.paths) && item.paths.length > 0) {
    lines.push(translate("common.worker_action.paths", {paths: item.paths.join(", ")}));
  }
  if (item.network_target) {
    lines.push(translate("common.worker_action.network_requested_target", {target: item.network_target}));
  } else if (item.network_requested) {
    lines.push(translate("common.worker_action.network_requested"));
  }
  if (item.scope_incomplete) {
    lines.push(translate("common.worker_action.scope_incomplete"));
  }
  return lines;
}

export function workspaceFolderName(rootPath) {
  if (!rootPath) return '';
  const raw = String(rootPath);
  const cleaned = raw.replace(/[\\/]+$/, '');
  const parts = cleaned.split(/[\\/]/);
  return parts[parts.length - 1] || raw;
}

export function interactionQuestions(item) {
  return Array.isArray(item?.questions) && item.questions.length > 0
    ? item.questions
    : [{id: 'q1', question: item?.summary || ''}];
}

export function hasSecretQuestions(questions) {
  return Array.isArray(questions) && questions.some(q => Boolean(q?.is_secret));
}

export function isPerQuestionMode(questions) {
  return hasSecretQuestions(questions) || (Array.isArray(questions) && questions.length > 1);
}

/**
 * @param {{
 *   item?: WorkerInteraction | null,
 *   renderedRequestID?: string,
 *   hasLiveDom?: boolean,
 *   localeChanged?: boolean,
 * }} [options]
 * @returns {boolean}
 */
export function shouldPreserveSecretInputs({
  item = null,
  renderedRequestID = '',
  hasLiveDom = true,
  localeChanged = false,
} = {}) {
  if (!item || item.kind === 'approval') return false;
  if (!hasLiveDom || localeChanged) return false;
  if (!renderedRequestID || item.request_id !== renderedRequestID) return false;
  return hasSecretQuestions(interactionQuestions(item));
}

function readSelectedValues(source, key) {
  if (!source) return [];
  const raw = source instanceof Map ? source.get(key) : source[key];
  if (!raw) return [];
  const list = Array.isArray(raw) ? raw : Array.from(raw);
  return list.filter(value => value !== '' && value !== null && value !== undefined);
}

function readTextValue(source, key) {
  if (!source) return '';
  const raw = source instanceof Map ? source.get(key) : source[key];
  return typeof raw === 'string' ? raw : '';
}

/**
 * @param {{
 *   item?: WorkerInteraction | null,
 *   draft?: {text?: string, selected?: any, answers?: any} | null,
 *   secretSelected?: Map<string, any> | Record<string, any> | null,
 *   secretValues?: Map<string, string> | Record<string, string> | null,
 * }} [options]
 */
export function collectAnswers({
  item = null,
  draft = null,
  secretSelected = null,
  secretValues = null,
} = {}) {
  const qs = interactionQuestions(item);
  const perQuestion = isPerQuestionMode(qs);
  const draftSelected = draft?.selected || null;
  const draftAnswers = draft?.answers || null;
  const answers = {};
  let hasAnswer = false;

  if (perQuestion) {
    for (const q of qs) {
      const qID = q.id || 'q1';
      const parts = [];
      const selected = q.is_secret
        ? readSelectedValues(secretSelected, qID)
        : readSelectedValues(draftSelected, qID);
      if (selected.length > 0) parts.push(...selected);
      if (q.is_secret) {
        const secretText = readTextValue(secretValues, qID);
        if (secretText !== '') parts.push(secretText);
      } else {
        const trimmed = readTextValue(draftAnswers, qID).trim();
        if (trimmed) parts.push(trimmed);
      }
      if (parts.length > 0) {
        answers[qID] = parts;
        hasAnswer = true;
      }
    }
    return {perQuestion: true, text: '', answers, hasAnswer};
  }

  const text = typeof draft?.text === 'string' ? draft.text.trim() : '';
  const single = qs.length === 1 ? qs[0] : null;
  const mergeOther = Boolean(single?.multi_select && single?.is_other && text);
  for (const q of qs) {
    const qID = q.id || 'q1';
    const selected = readSelectedValues(draftSelected, qID);
    const parts = mergeOther ? [...selected, text] : selected;
    if (parts.length > 0) {
      answers[qID] = parts;
      hasAnswer = true;
    }
  }
  const topText = mergeOther ? '' : text;
  if (topText) hasAnswer = true;
  return {perQuestion: false, text: topText, answers, hasAnswer};
}

export function validateAnswers(item, collected) {
  const qs = interactionQuestions(item);
  const perQuestion = collected?.perQuestion ?? isPerQuestionMode(qs);
  const answers = collected?.answers || {};
  const text = typeof collected?.text === 'string' ? collected.text.trim() : '';
  const hasAnswer = Boolean(
    collected?.hasAnswer ??
    (text.length > 0 || Object.values(answers).some(list => Array.isArray(list) && list.length > 0)),
  );

  if (!perQuestion) {
    if (!hasAnswer) {
      return {valid: false, reason: 'empty', missingQuestionID: qs[0]?.id || 'q1'};
    }
    return {valid: true, reason: '', missingQuestionID: ''};
  }

  const hasExplicitReq = Boolean(item?.explicit_required) || qs.some(q => Boolean(q?.required));
  if (hasExplicitReq || qs.length > 1) {
    for (const q of qs) {
      const qID = q.id || 'q1';
      const isReq = hasExplicitReq ? Boolean(q?.required) : qs.length > 1;
      if (isReq && (!answers[qID] || answers[qID].length === 0)) {
        return {valid: false, reason: 'required', missingQuestionID: qID};
      }
    }
  }
  if (!hasAnswer) {
    return {valid: false, reason: 'empty', missingQuestionID: qs[0]?.id || 'q1'};
  }
  return {valid: true, reason: '', missingQuestionID: ''};
}
