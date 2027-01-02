import {renderWorkerMarkdownBlock} from "../sharedweb/workers-markdown.mjs";
import {snapCodePointBoundary} from "./desktop-panel-stream.mjs";

const SCROLL_SELECTORS = [".md-table-wrap", ".md-code pre"];
const MAX_SCROLL_HANDOFF_ITEMS = 64;

/**
 * Captures horizontally scrolled table/code containers from a rendered DOM
 * root (bounded to MAX_SCROLL_HANDOFF_ITEMS entries).
 * @param {HTMLElement} container
 * @returns {Array<{selector: string, index: number, scrollLeft: number, snippet: string}>}
 */
export function captureHorizontalScroll(container) {
  /** @type {Array<{selector: string, index: number, scrollLeft: number, snippet: string}>} */
  const items = [];
  for (const selector of SCROLL_SELECTORS) {
    const nodes = container.querySelectorAll(selector);
    for (let index = 0; index < nodes.length; index++) {
      const el = nodes[index];
      if (!el.scrollLeft) continue;
      items.push({selector, index, scrollLeft: el.scrollLeft, snippet: el.textContent || ""});
      if (items.length >= MAX_SCROLL_HANDOFF_ITEMS) return items;
    }
  }
  return items;
}

/**
 * Restores captured horizontal scroll positions onto matching blocks in
 * `container` and returns any entries whose block is not yet present or complete.
 * When `allowPrefixGrowth` is true (same-answer Load-the-rest re-renders), a
 * block at the same position whose text grew from its prior prefix is matched
 * and claimed so user adjustments survive across paginated boundaries.
 * @param {HTMLElement} container
 * @param {Array<{selector: string, index: number, scrollLeft: number, snippet: string}>} items
 * @param {Set<string>} [claimed]
 * @param {{allowPrefixGrowth?: boolean, allowPartialPreview?: boolean}} [options]
 */
export function restoreHorizontalScroll(container, items, claimed = new Set(), {
  allowPrefixGrowth = false,
  allowPartialPreview = false,
} = {}) {
  if (!items.length) return [];
  /** @type {Map<string, any>} */
  const bySelector = new Map();
  const remaining = [];
  for (const item of items) {
    const key = `${item.selector}#${item.index}`;
    if (claimed.has(key)) continue;
    let targets = bySelector.get(item.selector);
    if (!targets) {
      targets = container.querySelectorAll(item.selector);
      bySelector.set(item.selector, targets);
    }
    const target = targets[item.index];
    const targetText = target ? (target.textContent || "") : "";
    const exact = Boolean(target) && targetText === item.snippet;
    const grown = Boolean(target) && allowPrefixGrowth && Boolean(item.snippet) && targetText.startsWith(item.snippet);
    if (exact || grown) {
      target.scrollLeft = item.scrollLeft;
      claimed.add(key);
      continue;
    }
    const partial = Boolean(target) && allowPartialPreview && Boolean(targetText) && item.snippet.startsWith(targetText);
    if (partial) {
      target.scrollLeft = item.scrollLeft;
      // Consume once page 1 actually scrolled so a user scrolling back to 0 is
      // preserved on Load-the-rest; keep pending only if page 1 clamped to 0.
      if (target.scrollLeft > 0) claimed.add(key);
      else remaining.push(item);
      continue;
    }
    remaining.push(item);
  }
  return remaining;
}

/**
 * Applies a pending preview-to-answer scroll handoff across paginated result
 * renders. Returns null once all items are restored, the answer completes or
 * expires, or the answer text diverges from the preview.
 * @param {{raw: string, items: Array<{selector: string, index: number, scrollLeft: number, snippet: string}>} | null} handoff
 * @param {HTMLElement} result
 * @param {string} text
 * @param {{complete?: boolean, expired?: boolean, claimed?: Set<string>}} [meta]
 */
export function applyScrollHandoff(handoff, result, text, {complete = true, expired = false, claimed = new Set()} = {}) {
  if (!handoff || !handoff.raw || !handoff.items.length || !text) return null;
  const normRaw = handoff.raw.trim();
  const normText = complete ? text.trim() : text.trimStart();
  if (!normRaw || !normText) return null;
  const aligned = complete
    ? normText.startsWith(normRaw)
    : (normText.startsWith(normRaw) || normRaw.startsWith(normText));
  if (!aligned) return null;
  const remaining = restoreHorizontalScroll(result, handoff.items, claimed, {
    allowPrefixGrowth: true,
    allowPartialPreview: !complete,
  });
  if (!remaining.length || complete || expired) return null;
  return {raw: handoff.raw, items: remaining};
}

// The shared renderer builds an inert snapshot only when the preview changes.
// Reconcile its prefix with the live nodes once, then let animation frames
// consume just the pending insertions and text runs, in reading order.
function trimChildren(parent, length) {
  while (parent.childNodes.length > length) parent.lastChild.remove();
}

function sameNode(current, next) {
  if (!current || current.nodeType !== next.nodeType) return false;
  if (current.nodeType === 3) return true;
  return current.tagName === next.tagName && current.className === next.className &&
    current.getAttribute("data-align") === next.getAttribute("data-align");
}

function updateText(node, text) {
  if (node.data === text) return;
  // appendData preserves selection offsets even within a growing code span.
  if (text.startsWith(node.data)) node.appendData(text.slice(node.length));
  else node.data = text;
}

function bindToolbar(bar, template, sources) {
  const [label, button] = bar.children;
  const [nextLabel, nextButton] = template.children;
  if (label.textContent !== nextLabel.textContent) label.textContent = nextLabel.textContent;
  if (!button.dataset.copied && button.textContent !== nextButton.textContent) {
    button.textContent = nextButton.textContent;
  }
  const {source, kind, copy} = sources.get(nextButton);
  button.onclick = () => { if (!button.disabled) copy(source, button, kind); };
  return button;
}

function prepareReveal(body, snapshot, sources, shown) {
  let text = "";
  const steps = [];

  function visit(parent, children, parentStart = 0) {
    let index = 0;
    let toolbarButton;
    for (const next of children) {
      const tag = next.tagName;
      const cell = tag === "TH" || tag === "TD";
      // A row needs all its columns from the first frame. A code block
      // likewise has a toolbar and an empty pre before its first character.
      const structural = cell || parent.className === "md-code" || parent.tagName === "PRE";
      const at = structural ? parentStart : text.length + 1;
      const existing = parent.childNodes[index];
      if (at > shown || !sameNode(existing, next)) trimChildren(parent, index);
      const current = parent.childNodes[index];
      const node = current || next;
      index++;
      if (next.nodeType === 3) {
        const value = next.data;
        const offset = text.length;
        text += value;
        if (current && text.length <= shown && current.data === value) continue;
        if (!current) node.data = "";
        steps.push({at, end: text.length, apply(limit) {
          if (node.parentNode !== parent) parent.append(node);
          updateText(node, value.slice(0, limit - offset));
        }});
        continue;
      }
      const bar = next.className === "md-table-bar" || next.className === "md-code-bar";
      const inside = Array.from(next.childNodes);
      if (!current) {
        if (!bar) next.replaceChildren();
        if (cell) parent.append(node);
        else steps.push({at, end: at, apply() { parent.append(node); }});
      }
      if (bar) {
        toolbarButton = bindToolbar(node, next, sources);
        continue;
      }
      // One position for visually meaningful non-text boundaries. Markdown
      // delimiters and localized toolbar labels don't consume animation time.
      if (tag === "TR" || tag === "BR" || next.className === "md-code") text += "\n";
      const button = visit(node, inside, at);
      if (button) {
        // A snapshot may contain rows the animation hasn't reached. Enable
        // copy as soon as this block is shown, independent of later blocks.
        if (button.disabled !== (text.length > shown)) button.disabled = text.length > shown;
        if (button.disabled) steps.push({at: text.length, end: text.length, apply() { button.disabled = false; }});
      }
    }
    trimChildren(parent, index);
    return toolbarButton;
  }

  visit(body, Array.from(snapshot.childNodes));
  let cursor = 0;
  function reveal(limit) {
    while (cursor < steps.length && steps[cursor].at <= limit) {
      const step = steps[cursor];
      step.apply(limit);
      if (step.end > limit) break;
      cursor++;
    }
  }
  return {text, reveal};
}

/** One projection per live segment. Never persist preview data as a result. */
export function createPanelMarkdown(body, copyOptions) {
  let raw = "", id = "", truncated = false, shown = 0;
  /** @type {ReturnType<typeof prepareReveal>} */
  let plan = {text: "", reveal() {}};

  function reveal(length) {
    shown = snapCodePointBoundary(plan.text, length);
    plan.reveal(shown);
    if (body.hidden !== !shown) body.hidden = !shown;
  }

  function prepare(value, segment, clipped, force = false) {
    if (!force && value === raw && id === segment && truncated === clipped) {
      return {text: plan.text, reflow: false};
    }
    const continued = id === segment && value.startsWith(raw);
    const reset = !continued && Boolean(raw);
    if (!continued || !value) {
      body.replaceChildren();
      shown = 0;
    }
    raw = value;
    id = segment;
    truncated = clipped;
    const sources = new WeakMap();
    const snapshot = renderWorkerMarkdownBlock(raw, "", {
      ...copyOptions,
      streaming: !truncated,
      bindCopy: (button, source, kind, copy) => sources.set(button, {source, kind, copy}),
    });
    const previous = plan.text;
    plan = prepareReveal(body, snapshot, sources, shown);
    reveal(shown);
    return {text: plan.text, reflow: continued && !plan.text.startsWith(previous), reset, pending: previous === plan.text};
  }

  // Capture horizontally scrolled table/code blocks before clearing the preview
  // so paginated answers can restore matching blocks across Load-the-rest pages.
  function captureScrollHandoff() {
    if (!raw) return null;
    const items = captureHorizontalScroll(body);
    return items.length ? {raw, items} : null;
  }

  function transferScroll(result, text) {
    applyScrollHandoff(captureScrollHandoff(), result, text, {complete: true});
  }

  return {prepare, reveal, captureScrollHandoff, transferScroll, relocalize() { if (raw) prepare(raw, id, truncated, true); }};
}
