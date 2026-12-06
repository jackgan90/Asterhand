// Shared zero-dependency Markdown & GFM table DOM renderer used by both
// quick-input chat and Web coding collaborators. Never uses innerHTML.
import {markupTokens} from './markdown-markup.mjs';
import {
  isTableLineBlank,
  MAX_CELL_BREAKS,
  MAX_MESSAGE_TABLE_CELLS,
  parseTableAt,
  renderTable,
} from './markdown-table.mjs';

export const MAX_RICH_TEXT_LENGTH = 32768;
export const MAX_RICH_TEXT_MARKERS = 1024;

const CELL_BREAK = /<br[ \t]*\/?>/gi;

function el(tag, text, className) {
  const dom = document.createElement(tag);
  if (text !== undefined) dom.textContent = text;
  if (className) dom.className = className;
  return dom;
}

function textLeaf(text) {
  return typeof document.createTextNode === 'function' ? document.createTextNode(text) : text;
}

function resolveClasses(prefix = '') {
  const cls = base => (prefix ? `md-${base} ${prefix}-${base}` : `md-${base}`);
  return {
    plain: cls('plain-text'),
    bullet: cls('bullet'),
    code: cls('code'),
    codeBar: cls('code-bar'),
    tableBlock: cls('table-block'),
    tableBar: cls('table-bar'),
    tableWrap: cls('table-wrap'),
    table: cls('table'),
    mathSource: cls('math-source'),
    copySource: cls('copy-source'),
  };
}

function appendText(parent, text, breakBudget) {
  if (!text) return;
  if (!breakBudget || breakBudget.remaining <= 0) {
    parent.append(textLeaf(text));
    return;
  }
  let start = 0;
  for (const match of text.matchAll(CELL_BREAK)) {
    if (breakBudget.remaining <= 0) break;
    if (match.index > start) parent.append(textLeaf(text.slice(start, match.index)));
    parent.append(document.createElement('br'));
    breakBudget.remaining--;
    start = match.index + match[0].length;
  }
  if (start < text.length) parent.append(textLeaf(text.slice(start)));
}

// Raw HTML is never interpreted. Inside table cells, bare <br>/<br/> literals
// are whitelisted to safe <br> elements within a per-cell budget.
function inline(parent, text, breakBudget = null) {
  const pattern = /(\*\*[^*\n]+\*\*|\*[^*\n]+\*)/g;
  let start = 0;
  for (const match of text.matchAll(pattern)) {
    appendText(parent, text.slice(start, match.index), breakBudget);
    const value = match[0];
    const tag = value.startsWith('**') ? 'strong' : 'em';
    const count = tag === 'strong' ? 2 : 1;
    const node = el(tag);
    appendText(node, value.slice(count, -count), breakBudget);
    parent.append(node);
    start = match.index + value.length;
  }
  appendText(parent, text.slice(start), breakBudget);
}

function codeBlock(token, {copy, classes, labels, roles}) {
  const wrapper = el('div', undefined, classes.code);
  const bar = el('div', undefined, classes.codeBar);
  const lang = el('span', token.language || labels.codeDefault);
  if (!token.language && roles) lang.setAttribute('data-i18n-role', 'code-lang-default');
  const button = el('button', labels.copyCode);
  button.type = 'button';
  if (roles) button.setAttribute('data-i18n-role', 'code-copy');
  button.addEventListener('click', () => copy?.(token.text, button, 'code'));
  bar.append(lang, button);
  const pre = el('pre');
  pre.append(el('code', token.text));
  wrapper.append(bar, pre);
  return wrapper;
}

function tableBlock(table, renderCell, {copy, classes, labels, roles}) {
  const wrapper = el('div', undefined, classes.tableBlock);
  const bar = el('div', undefined, classes.tableBar);
  const label = el('span', labels.tableLabel);
  if (roles) label.setAttribute('data-i18n-role', 'table-label');
  const button = el('button', labels.copyTable);
  button.type = 'button';
  if (roles) button.setAttribute('data-i18n-role', 'table-copy');
  button.addEventListener('click', () => copy?.(table.source, button, 'table'));
  bar.append(label, button);
  wrapper.append(bar, renderTable(table, renderCell, {wrapClass: classes.tableWrap, tableClass: classes.table}));
  return wrapper;
}

function splitTokenSegments(tokens) {
  const segments = [];
  let lines = [], line = [];
  const finishLine = () => { lines.push(line); line = []; };
  const finishLines = () => {
    if (line.length) finishLine();
    if (lines.length) { segments.push({kind: 'lines', lines}); lines = []; }
  };
  for (const token of tokens) {
    if (token.kind === 'code-block' || token.display) {
      finishLines();
      segments.push({kind: 'block', token});
    } else if (token.kind === 'text') {
      const parts = token.text.split('\n');
      parts.forEach((text, index) => {
        if (text) line.push({kind: 'text', text});
        if (index < parts.length - 1) finishLine();
      });
    } else line.push(token);
  }
  finishLines();
  return segments;
}

function formattedBlocks(tokens, target, ctx) {
  let paragraph = [];
  let remainingTableCells = ctx.maxTableCells;
  function append(parent, parts, breakBudget = null) {
    for (const token of parts) {
      if (token.kind === 'text') inline(parent, token.text, breakBudget);
      else if (token.kind === 'math' && ctx.math) parent.append(ctx.math.render(token));
      else if (token.kind === 'code') parent.append(el('code', token.text));
      else parent.append(el('span', token.raw ?? token.text, token.kind === 'source' ? ctx.classes.mathSource : undefined));
    }
  }
  function flushParagraph() {
    if (!paragraph.length) return;
    const p = el('p');
    append(p, paragraph);
    target.append(p);
    paragraph = [];
  }
  function flushLine(lineTokens) {
    if (isTableLineBlank(lineTokens)) { flushParagraph(); return; }
    const line = lineTokens.slice();
    const first = line[0]?.kind === 'text' ? line[0].text : '';
    const heading = /^(#{1,6})\s+/.exec(first);
    const quote = /^>\s?/.exec(first);
    const bullet = /^(?:[-*+]\s+|\d+\.\s+)/.exec(first);
    const prefix = heading || quote || bullet;
    if (prefix) {
      flushParagraph();
      const dom = el(heading ? 'h' + Math.min(heading[1].length + 1, 6) : quote ? 'blockquote' : 'p',
        undefined, bullet ? ctx.classes.bullet : undefined);
      line[0] = {kind: 'text', text: (bullet ? '• ' : '') + first.slice(prefix[0].length)};
      append(dom, line);
      target.append(dom);
    } else {
      if (paragraph.length) paragraph.push({kind: 'text', text: '\n'});
      paragraph.push(...line);
    }
  }
  for (const segment of splitTokenSegments(tokens)) {
    if (segment.kind === 'block') {
      flushParagraph();
      const token = segment.token;
      target.append(token.kind === 'code-block' ? codeBlock(token, ctx)
        : (token.kind === 'math' && ctx.math) ? ctx.math.render(token)
          : el('div', token.raw ?? token.text, ctx.classes.mathSource));
      continue;
    }
    const {lines} = segment;
    for (let i = 0; i < lines.length;) {
      const parsed = parseTableAt(lines, i, remainingTableCells);
      if (parsed) {
        if (parsed.table) {
          flushParagraph();
          remainingTableCells -= parsed.table.cells;
          target.append(tableBlock(parsed.table, (cell, cellTokens) => {
            append(cell, cellTokens, {remaining: MAX_CELL_BREAKS});
          }, ctx));
        } else {
          for (let j = i; j < i + parsed.consumed; j++) flushLine(lines[j]);
        }
        i += parsed.consumed;
        continue;
      }
      flushLine(lines[i]);
      i++;
    }
    flushParagraph();
  }
}

export function renderMarkdown(text, {
  target = null,
  copy = null,
  math = null,
  parseMath = Boolean(math),
  maxLength = MAX_RICH_TEXT_LENGTH,
  maxMarkers = MAX_RICH_TEXT_MARKERS,
  maxTableCells = MAX_MESSAGE_TABLE_CELLS,
  classPrefix = '',
  labels = {},
  roles = false,
  includePlainCopyButton = false,
  includeMathSourceCopyButton = false,
} = {}) {
  const out = target || (typeof document.createDocumentFragment === 'function'
    ? document.createDocumentFragment()
    : document.createElement('div'));
  const classes = resolveClasses(classPrefix);
  let markers = 0;
  for (const unused of text.matchAll(/[\n`*]/g)) { if (++markers > maxMarkers) break; }
  if (text.length > maxLength || markers > maxMarkers) {
    const pre = el('pre', text, classes.plain);
    out.append(pre);
    if (includePlainCopyButton) {
      const button = el('button', labels.copyText);
      button.type = 'button';
      if (roles) button.setAttribute('data-i18n-role', 'copy-text');
      button.addEventListener('click', () => copy?.(text, button, 'plain'));
      out.append(button);
    }
    return out;
  }
  const tokens = markupTokens(text, {parseMath});
  formattedBlocks(tokens, out, {copy, math, maxTableCells, classes, labels, roles});
  if (includeMathSourceCopyButton && tokens.some(token => token.kind === 'math' || token.kind === 'source')) {
    const button = el('button', labels.copySource, classes.copySource);
    button.type = 'button';
    if (roles) button.setAttribute('data-i18n-role', 'copy-source');
    button.addEventListener('click', () => copy?.(text, button, 'source'));
    out.append(button);
  }
  return out;
}
