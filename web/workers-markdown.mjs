import {node} from "./ui.mjs";
import {t} from "./i18n.mjs";
import {renderMarkdown} from "./markdown-render.mjs";

// Workers paginate results in 32 KiB chunks and prompts up to 128 KiB, so keep
// rich rendering active across initial continuation while bounding DOM size.
export const MAX_WORKER_RICH_TEXT_LENGTH = 65536;
export const MAX_WORKER_RICH_TEXT_MARKERS = 2048;
export const MAX_WORKER_COPY_BYTES = 64 * 1024;

const copiedTimers = new WeakMap();

function utf8Bytes(text) {
  return typeof TextEncoder === "function" ? new TextEncoder().encode(text).length : text.length * 3;
}

function flashCopied(button, kind, resetMs, isDisposed) {
  if (!button || isDisposed?.()) return;
  const prev = copiedTimers.get(button);
  if (prev) clearTimeout(prev);
  button.textContent = t("web.workers.copied");
  if (button.dataset) button.dataset.copied = "true";
  const timer = setTimeout(() => {
    copiedTimers.delete(button);
    if (isDisposed?.()) return;
    button.textContent = t(kind === "table" ? "web.workers.copy_table" : "web.workers.copy_code");
    if (button.dataset) delete button.dataset.copied;
  }, resetMs);
  /** @type {any} */ (timer)?.unref?.();
  copiedTimers.set(button, timer);
}

function handleCopy(value, button, kind, {copy, onError, isDisposed, copiedResetMs}) {
  const text = String(value ?? "");
  if (utf8Bytes(text) > MAX_WORKER_COPY_BYTES) {
    onError?.("web.workers.copy_limit");
    return;
  }
  const fn = typeof copy === "function"
    ? copy
    : (typeof globalThis.navigator?.clipboard?.writeText === "function"
      ? v => globalThis.navigator.clipboard.writeText(v)
      : null);
  if (!fn) {
    onError?.("web.workers.copy_failed");
    return;
  }
  let result;
  try {
    result = fn(text);
  } catch {
    if (!isDisposed?.()) onError?.("web.workers.copy_failed");
    return;
  }
  Promise.resolve(result).then(
    () => flashCopied(button, kind, copiedResetMs, isDisposed),
    () => { if (!isDisposed?.()) onError?.("web.workers.copy_failed"); },
  );
}

/**
 * @param {string} text
 * @param {string} blockClass
 * @param {{copy?: any, onError?: (key: string) => void, isDisposed?: () => boolean, copiedResetMs?: number}} [options]
 */
export function renderWorkerMarkdownBlock(text, blockClass, {copy = undefined, onError = undefined, isDisposed = undefined, copiedResetMs = 1500} = {}) {
  const box = node("div", null, `md-body worker-rich-block ${blockClass}`);
  renderMarkdown(String(text ?? ""), {
    target: box,
    parseMath: false,
    maxLength: MAX_WORKER_RICH_TEXT_LENGTH,
    maxMarkers: MAX_WORKER_RICH_TEXT_MARKERS,
    includePlainCopyButton: false,
    includeMathSourceCopyButton: false,
    copy: (value, button, kind) => handleCopy(value, button, kind, {copy, onError, isDisposed, copiedResetMs}),
    labels: {
      tableLabel: t("web.workers.table_label"),
      copyTable: t("web.workers.copy_table"),
      codeDefault: t("web.workers.code_default"),
      copyCode: t("web.workers.copy_code"),
    },
  });
  return box;
}
