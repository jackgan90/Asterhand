import {renderWorkerMarkdownBlock} from "../sharedweb/workers-markdown.mjs";
import {snapCodePointBoundary} from "./desktop-panel-stream.mjs";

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

  // The result is always rendered from the node response. If it continues
  // this exact preview, keep wide tables and code at the user's reading column.
  function transferScroll(result, text) {
    if (!raw || !text.startsWith(raw)) return;
    for (const selector of [".md-table-wrap", ".md-code pre"]) {
      const targets = result.querySelectorAll(selector);
      body.querySelectorAll(selector).forEach((source, index) => {
        if (source.scrollLeft && targets[index]) targets[index].scrollLeft = source.scrollLeft;
      });
    }
  }

  return {prepare, reveal, transferScroll, relocalize() { if (raw) prepare(raw, id, truncated, true); }};
}
