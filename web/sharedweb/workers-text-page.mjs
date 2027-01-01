/**
 * @typedef {import("../../types/workers.d.ts").WorkerTextPageState} WorkerTextPageState
 * @typedef {import("../../types/workers.d.ts").WorkerResultPageResponse} WorkerResultPageResponse
 */

/**
 * Builds the initial client-side pagination state from a workers_result or
 * inline logs result payload.
 * @param {WorkerResultPageResponse | null | undefined} page
 * @returns {WorkerTextPageState | null}
 */
export function createTextPageState(page) {
  if (!page) return null;
  const expired = Boolean(page.expired);
  const complete = page.complete !== false;
  return {
    text: page.text || "",
    complete: expired || complete,
    reachedEnd: !expired && complete,
    nextCursor: expired ? "" : (page.next_cursor || ""),
    expired,
    isFallbackPreview: false,
    partial: Boolean(page.partial),
    partialOutput: page.partial_output || "",
    resultTruncated: Boolean(page.result_truncated),
    loading: false,
  };
}

/**
 * Marks a text page expired without discarding bytes already loaded locally.
 * @param {WorkerTextPageState} page
 */
export function markTextPageExpired(page) {
  page.expired = true;
  page.complete = true;
  page.nextCursor = "";
}

/**
 * Reports whether two text page snapshots hold identical display content.
 * @param {WorkerTextPageState | null | undefined} a
 * @param {WorkerTextPageState | null | undefined} b
 * @returns {boolean}
 */
export function sameTextPageContent(a, b) {
  if (a === b) return true;
  if (!a || !b) return false;
  return a.text === b.text
    && a.complete === b.complete
    && a.nextCursor === b.nextCursor
    && a.expired === b.expired
    && a.partial === b.partial
    && a.partialOutput === b.partialOutput
    && a.resultTruncated === b.resultTruncated;
}

/**
 * Merges a continuation page into an existing text page state while preserving
 * expiry observed concurrently by background polling.
 * @param {WorkerTextPageState} page
 * @param {WorkerResultPageResponse} res
 * @returns {WorkerTextPageState}
 */
export function applyTextContinuation(page, res) {
  const hadText = Boolean(page.text);
  const chunk = res.text || (!hadText ? res.partial_output : "") || "";
  if (chunk) page.text += chunk;
  if (!hadText && !res.text && res.partial_output) page.isFallbackPreview = true;
  if (res.partial) page.partial = true;
  if (res.partial_output && !page.partialOutput) page.partialOutput = res.partial_output;
  if (res.result_truncated) page.resultTruncated = true;
  if (!res.expired && res.complete !== false) page.reachedEnd = true;
  if (res.expired || page.expired) {
    markTextPageExpired(page);
  } else {
    page.complete = res.complete !== false;
    page.nextCursor = res.next_cursor || "";
  }
  return page;
}

/**
 * Resolves the localized notice key for an expired or truncated text page.
 * @param {WorkerTextPageState | null | undefined} page
 * @param {"prompt" | "answer"} part
 * @param {string} [truncatedKey]
 * @returns {string}
 */
export function resolveTextPageNoticeKey(page, part, truncatedKey = "") {
  if (!page) return "";
  if (page.expired) {
    const missingRest = Boolean(page.text) && !page.isFallbackPreview && !page.reachedEnd;
    if (missingRest) return "web.workers.continuation_expired";
    if ((page.isFallbackPreview || !page.text) && part === "prompt") return "web.workers.prompt_expired";
    if ((page.isFallbackPreview || !page.text) && page.partial) return "web.workers.partial_expired";
    return "web.workers.result_expired";
  }
  if (page.resultTruncated && truncatedKey) return truncatedKey;
  return "";
}
