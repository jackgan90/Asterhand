// Tokenize code and optional math before Markdown can interpret their punctuation.
// Tokens keep source text so incomplete/unsupported formulas remain copyable.
function escaped(text, index) {
  let slashes = 0;
  while (index > 0 && text[--index] === '\\') slashes++;
  return slashes % 2 === 1;
}

function formulaEnd(text, start, delimiter) {
  let at = start;
  while ((at = text.indexOf(delimiter, at)) !== -1) {
    if (!escaped(text, at) && (delimiter !== '$' ||
      text[at - 1] !== '$' && text[at + 1] !== '$' &&
      !/\s/.test(text[at - 1]) && !/[0-9A-Za-z]/.test(text[at + 1] ?? ''))) return at;
    at += delimiter.length;
  }
  return -1;
}

function proseTokens(text, parseMath, streaming = false) {
  const tokens = [];
  let plain = 0, at = 0;
  const push = (token, end) => {
    if (at > plain) tokens.push({kind: 'text', text: text.slice(plain, at)});
    tokens.push(token);
    plain = at = end;
  };
  while (at < text.length) {
    if (text[at] === '`' && !escaped(text, at)) {
      const match = /^`+/.exec(text.slice(at));
      const ticks = match ? match[0] : '`';
      const end = text.indexOf(ticks, at + ticks.length);
      if (end !== -1 && !text.slice(at + ticks.length, end).includes('\n')) {
        push({kind: 'code', text: text.slice(at + ticks.length, end), raw: text.slice(at, end + ticks.length)}, end + ticks.length);
        continue;
      }
      if (streaming && end === -1 && !text.includes('\n', at)) {
        // Protect pipes in the last unfinished code span without synthesizing
        // a closing delimiter in the source used for table copy.
        push({kind: 'code', text: text.slice(at + ticks.length), raw: text.slice(at)}, text.length);
        continue;
      }
    }
    if (parseMath) {
      let open = '', close = '', display = false;
      if (!escaped(text, at)) {
        const pair = text.slice(at, at + 2);
        if (pair === '\\(' || pair === '\\[') {
          open = pair; close = pair === '\\(' ? '\\)' : '\\]'; display = pair === '\\[';
        } else if (pair === '$$') {
          open = close = '$$'; display = true;
        } else if (text[at] === '$' && text[at + 1] && !/\s/.test(text[at + 1]) &&
          !/[0-9A-Za-z$]/.test(text[at - 1] ?? '')) open = close = '$';
      }
      if (open) {
        const end = formulaEnd(text, at + open.length, close);
        // Inline dollar formulas cannot span lines or use whitespace at either edge.
        const body = end < 0 ? '' : text.slice(at + open.length, end);
        if (end >= 0 && (open !== '$' || !body.includes('\n'))) {
          push({kind: 'math', text: body, raw: text.slice(at, end + close.length), display}, end + close.length);
          continue;
        }
        if (open !== '$') {
          push({kind: 'source', text: text.slice(at), display}, text.length);
          continue;
        }
        // A streaming inline formula is literal until its closing dollar arrives.
        // Stop at the line boundary so later Markdown blocks remain independent.
        const newline = text.indexOf('\n', at);
        const stop = newline < 0 ? text.length : newline;
        push({kind: 'source', text: text.slice(at, stop), display: false}, stop);
        continue;
      }
    }
    at++;
  }
  if (plain < text.length) tokens.push({kind: 'text', text: text.slice(plain)});
  return tokens;
}

export function markupTokens(text, {parseMath = true, streaming = false} = {}) {
  const tokens = [];
  const fences = /^ {0,3}(`{3,}|~{3,})([^\r\n]*)\r?$/gm;
  const closing = /^ {0,3}(`{3,}|~{3,})[ \t]*\r?$/gm;
  let start = 0, match;
  while ((match = fences.exec(text))) {
    // A backtick in a backtick fence's info string indicates inline code.
    if (match[1][0] === '`' && match[2].includes('`')) continue;
    const language = match[2].trim().split(/\s+/, 1)[0];
    tokens.push(...proseTokens(text.slice(start, match.index), parseMath));
    const bodyStart = fences.lastIndex + (text[fences.lastIndex] === '\n' ? 1 : 0);
    closing.lastIndex = bodyStart;
    // A shorter fence or the other marker is literal code.
    let end = closing.exec(text);
    while (end && !end[1].startsWith(match[1])) end = closing.exec(text);
    let code = text.slice(bodyStart, end ? end.index : text.length);
    if (streaming && !end) {
      const tail = code.slice(code.lastIndexOf('\n') + 1);
      if (/^ {0,3}(`+|~+)$/.test(tail) && match[1].startsWith(tail.trim())) {
        code = code.slice(0, -tail.length);
      }
    }
    code = code.replace(/\r?\n$/, '');
    tokens.push({kind: 'code-block', text: code, language});
    start = end ? closing.lastIndex : text.length;
    fences.lastIndex = start;
  }
  tokens.push(...proseTokens(text.slice(start), parseMath, streaming));
  return tokens;
}
