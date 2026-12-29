// Bounded GFM pipe-table parser and safe DOM builder over markupTokens lines.
// Cell splitting operates only on text tokens so inline code and math stay intact.
export const MAX_TABLE_COLS = 24;
export const MAX_TABLE_ROWS = 200;
export const MAX_TABLE_CELLS = 1000;
export const MAX_MESSAGE_TABLE_CELLS = 1500;
export const MAX_CELL_BREAKS = 16;

const BLOCK_PREFIX = /^[ \t]*(?:#{1,6}\s+|>\s?|[-*+]\s+|\d+\.\s+)/;
const DELIMITER_ROW = /^[\t \r|:-]+$/;
const DELIMITER_CELL = /^:?-+:?$/;
const VALID_ALIGNS = new Set(['left', 'center', 'right']);

export function isTableLineBlank(lineTokens) {
  return lineTokens.every(token => token.kind === 'text' && !token.text.trim());
}

function isBlockPrefixLine(lineTokens) {
  const first = lineTokens[0];
  return first?.kind === 'text' && BLOCK_PREFIX.test(first.text);
}

function countPrecedingSlashes(text, index) {
  let slashes = 0;
  for (let i = index - 1; i >= 0 && text[i] === '\\'; i--) slashes++;
  return slashes;
}

function unescapeCodePipes(text) {
  let out = '';
  for (let i = 0; i < text.length; i++) {
    if (text[i] === '\\' && text[i + 1] === '|' && countPrecedingSlashes(text, i) % 2 === 0) {
      out += '|';
      i++;
      continue;
    }
    out += text[i];
  }
  return out;
}

function trimCellTokens(tokens) {
  let start = 0;
  let end = tokens.length;
  while (start < end && tokens[start].kind === 'text' && !tokens[start].text.trim()) start++;
  while (end > start && tokens[end - 1].kind === 'text' && !tokens[end - 1].text.trim()) end--;
  if (start === end) return [];
  const out = tokens.slice(start, end);
  if (out[0].kind === 'text') out[0] = {kind: 'text', text: out[0].text.replace(/^[ \t\r]+/, '')};
  const last = out.length - 1;
  if (out[last].kind === 'text') out[last] = {kind: 'text', text: out[last].text.replace(/[ \t\r]+$/, '')};
  return out.filter(token => token.kind !== 'text' || token.text.length > 0);
}

function firstPipe(token) {
  if (token.kind !== 'text') return -1;
  for (let i = 0; i < token.text.length; i++) {
    if (token.text[i] === '|' && countPrecedingSlashes(token.text, i) % 2 === 0) return i;
  }
  return -1;
}

function splitTableRow(lineTokens) {
  /** @type {any[][]} */
  const cells = [[]];
  let pipes = 0;
  for (const token of lineTokens) {
    if (token.kind !== 'text') {
      const value = token.kind === 'code' ? {...token, text: unescapeCodePipes(token.text)} : token;
      cells[cells.length - 1].push(value);
      continue;
    }
    const text = token.text;
    let buf = '';
    for (let i = 0; i < text.length; i++) {
      if (text[i] === '\\' && text[i + 1] === '|' && countPrecedingSlashes(text, i) % 2 === 0) {
        buf += '|';
        i++;
        continue;
      }
      if (text[i] === '|') {
        if (++pipes > MAX_TABLE_COLS + 2) return null;
        if (buf) {
          cells[cells.length - 1].push({kind: 'text', text: buf});
          buf = '';
        }
        cells.push([]);
        continue;
      }
      buf += text[i];
    }
    if (buf) cells[cells.length - 1].push({kind: 'text', text: buf});
  }
  if (pipes === 0) return null;
  if (isTableLineBlank(cells[0])) cells.shift();
  if (cells.length > 1 && isTableLineBlank(cells[cells.length - 1])) cells.pop();
  return cells.map(trimCellTokens);
}

function parseDelimiterRow(lineTokens) {
  if (!lineTokens.length || lineTokens.some(token => token.kind !== 'text')) return null;
  const raw = lineTokens.map(token => token.text).join('');
  if (!raw.includes('|') || !DELIMITER_ROW.test(raw)) return null;
  const cells = splitTableRow(lineTokens);
  if (!cells || cells.length === 0 || cells.length > MAX_TABLE_COLS) return null;
  const alignments = [];
  for (const cell of cells) {
    if (cell.length !== 1 || cell[0].kind !== 'text') return null;
    const spec = cell[0].text;
    if (!DELIMITER_CELL.test(spec)) return null;
    const left = spec.startsWith(':');
    const right = spec.endsWith(':');
    alignments.push(left && right ? 'center' : left ? 'left' : right ? 'right' : '');
  }
  return alignments;
}

function tokenSource(token) {
  if (token.kind === 'text') return token.text;
  if (token.kind === 'code') return token.raw ?? ('`' + token.text + '`');
  if (token.kind === 'math') return token.raw ?? token.text;
  return token.text;
}

function tableSource(lines, startIndex, endIndex) {
  const rawLines = [];
  for (let i = startIndex; i < endIndex; i++) {
    rawLines.push(lines[i].map(tokenSource).join('').replace(/\r$/, ''));
  }
  return rawLines.join('\n');
}

function isBodyContinuation(lineTokens) {
  return !isTableLineBlank(lineTokens) && !isBlockPrefixLine(lineTokens) && lineTokens.some(token => firstPipe(token) >= 0);
}

// Keep any already visible first-column text while waiting for a delimiter.
// An empty prefix holds a pipe-led header. null means ordinary Markdown.
export function pendingTablePrefix(lines, index, endsWithNewline) {
  const count = lines.length - index;
  if (count > 2 || (count === 2 && endsWithNewline)) return null;
  const header = lines[index];
  if (isBlockPrefixLine(header)) return null;
  if (count === 2 && !DELIMITER_ROW.test(lines[index + 1].map(tokenSource).join(''))) return null;
  const prefix = [];
  for (const token of header) {
    const pipe = firstPipe(token);
    if (pipe >= 0) {
      if (pipe) prefix.push({kind: 'text', text: token.text.slice(0, pipe)});
      return prefix;
    }
    prefix.push(token);
  }
  return null;
}

export function parseTableAt(lines, startIndex, remainingCells = MAX_MESSAGE_TABLE_CELLS) {
  if (startIndex + 1 >= lines.length) return null;
  const headerLine = lines[startIndex];
  if (isTableLineBlank(headerLine) || isBlockPrefixLine(headerLine)) return null;
  const alignments = parseDelimiterRow(lines[startIndex + 1]);
  if (!alignments) return null;
  const header = splitTableRow(headerLine);
  if (!header || header.length !== alignments.length) return null;

  const cols = alignments.length;
  const cellLimit = Math.min(MAX_TABLE_CELLS, remainingCells);
  const rows = [];
  let overflow = cols > cellLimit;
  let end = startIndex + 2;
  while (end < lines.length && isBodyContinuation(lines[end])) {
    if (!overflow) {
      const cells = splitTableRow(lines[end]);
      if (!cells) {
        overflow = true;
      } else {
        rows.push(cells);
        if (rows.length > MAX_TABLE_ROWS || cols * (1 + rows.length) > cellLimit) overflow = true;
      }
    }
    end++;
  }
  const consumed = end - startIndex;
  if (overflow) return {table: null, consumed};
  return {table: {alignments, header, rows, cells: cols * (1 + rows.length), source: tableSource(lines, startIndex, end)}, consumed};
}

export function renderTable(table, renderCell, {wrapClass = 'md-table-wrap', tableClass = 'md-table'} = {}) {
  const wrap = document.createElement('div');
  wrap.className = wrapClass;
  const tableEl = document.createElement('table');
  tableEl.className = tableClass;

  const thead = document.createElement('thead');
  const headRow = document.createElement('tr');
  table.alignments.forEach((align, col) => {
    const th = document.createElement('th');
    th.setAttribute('scope', 'col');
    if (VALID_ALIGNS.has(align)) th.setAttribute('data-align', align);
    renderCell(th, table.header[col] ?? []);
    headRow.append(th);
  });
  thead.append(headRow);
  tableEl.append(thead);

  if (table.rows.length > 0) {
    const tbody = document.createElement('tbody');
    for (const row of table.rows) {
      const tr = document.createElement('tr');
      table.alignments.forEach((align, col) => {
        const td = document.createElement('td');
        if (VALID_ALIGNS.has(align)) td.setAttribute('data-align', align);
        renderCell(td, row[col] ?? []);
        tr.append(td);
      });
      tbody.append(tr);
    }
    tableEl.append(tbody);
  }
  wrap.append(tableEl);
  return wrap;
}
