export const maxDraftBytes = 16000;
export function validDraft(text) {
  if (typeof text !== "string" || text.includes("\r")) return false;
  const candidate = /** @type {string & {isWellFormed?: () => boolean}} */ (text);
  return (typeof candidate.isWellFormed !== "function" || candidate.isWellFormed()) &&
    new TextEncoder().encode(text).length <= maxDraftBytes;
}
export function normalizeNewlines(text) { return text.replace(/\r\n?/g, "\n"); }
export function insertedText(value, start, end, text) {
  return value.slice(0, start) + normalizeNewlines(text) + value.slice(end);
}

// Both views use the same grammar. Empty query opens all choices, null is prose.
export function shortcutQuery(text, prefix) {
  return typeof text === 'string' && text.startsWith(prefix) && !/[\r\n]/u.test(text)
    ? text.slice(prefix.length).trim() : null;
}

// Some IMEs dispatch the candidate-confirming Enter just after compositionend.
// Suppress that same key gesture, and repeated keydown, before send/hide actions.
export function inputKeyAction(event, composing, compositionEndedAt, now) {
  if (composing || event.isComposing || event.keyCode === 229) return '';
  if (event.key === 'Enter') {
    if (event.repeat || now - compositionEndedAt < 50) return 'consume';
    if (!event.shiftKey && !event.altKey && !event.metaKey) return 'send';
  }
  return event.key === 'Escape' ? 'hide' : '';
}
