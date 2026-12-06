import test from 'node:test';
import assert from 'node:assert/strict';
import {getLocale, setLocale} from '../internal/quickinput/assets/i18n.mjs';
import {markdown, messageRenderer} from '../internal/quickinput/assets/chat-renderer.mjs';
import {
  MAX_CELL_BREAKS,
  MAX_MESSAGE_TABLE_CELLS,
  MAX_TABLE_COLS,
  MAX_TABLE_ROWS,
} from '../internal/quickinput/assets/chat-table.mjs';
import {RenderNode, rendererDocument, withClass} from './chat-renderer-fixture.mjs';

function byTag(root, tag) {
  return root.querySelectorAll('*').filter(node => node.tagName === tag);
}

test('renders standard GFM pipe table with inline code, bold, and trailing prose intact', t => {
  rendererDocument(t);
  const text = [
    '### 对照默认 OpenClaw 缺失的工具',
    '',
    '| 类别 | 缺的代表工具 | 缺了会怎样 |',
    '|---|---|---|',
    '| 联网 | `web_search`、`web_fetch`、`x_search` | 查不了实时信息，读不了网页 |',
    '| **交互** | `ask_user`、`secrets` | *没法弹出结构化选项* |',
    '另外，`screen` 是 Control UI 专用，可以忽略。',
    '### 建议补的顺序',
  ].join('\n');

  let copied = '';
  const dom = markdown(text, value => { copied = value; });
  const blocks = withClass(dom, 'chat-table-block');
  const bars = withClass(dom, 'chat-table-bar');
  const wraps = withClass(dom, 'chat-table-wrap');
  assert.equal(blocks.length, 1);
  assert.equal(bars.length, 1);
  assert.equal(wraps.length, 1);
  const copyButton = byTag(bars[0], 'button')[0];
  assert.ok(copyButton);
  assert.equal(copyButton.getAttribute('data-i18n-role'), 'table-copy');
  copyButton.listeners.get('click')();
  assert.equal(copied, [
    '| 类别 | 缺的代表工具 | 缺了会怎样 |',
    '|---|---|---|',
    '| 联网 | `web_search`、`web_fetch`、`x_search` | 查不了实时信息，读不了网页 |',
    '| **交互** | `ask_user`、`secrets` | *没法弹出结构化选项* |',
  ].join('\n'));

  const ths = byTag(wraps[0], 'th');
  assert.deepEqual(ths.map(node => node.textContent), ['类别', '缺的代表工具', '缺了会怎样']);
  assert.ok(ths.every(node => node.getAttribute('scope') === 'col'));

  const bodyRows = byTag(byTag(wraps[0], 'tbody')[0], 'tr');
  assert.equal(bodyRows.length, 2);
  assert.deepEqual(byTag(bodyRows[0], 'code').map(node => node.textContent), ['web_search', 'web_fetch', 'x_search']);
  assert.equal(byTag(bodyRows[1], 'strong')[0].textContent, '交互');
  assert.equal(byTag(bodyRows[1], 'em')[0].textContent, '没法弹出结构化选项');

  const paragraphs = byTag(dom, 'p');
  assert.equal(paragraphs.length, 1);
  assert.equal(paragraphs[0].textContent, '另外，screen 是 Control UI 专用，可以忽略。');
  assert.equal(byTag(dom, 'h4').length, 2);
});

test('supports alignments, optional outer pipes, empty cells, escaped pipes, code pipes, and inline math', t => {
  rendererDocument(t);
  const text = [
    '左对齐 | 居中 | 右对齐 | 默认',
    ':--- | :---: | ---: | ---',
    String.raw`a \| b | ` + '`' + String.raw`DISABLE_MAX_PRIVILEGE \| LUA_TOKEN` + '` | `x | y` | $|x| + \\|v\\|$',
    '| | B | | |',
  ].join('\r\n');

  let copied = '';
  const dom = markdown(text, value => { copied = value; });
  const table = byTag(dom, 'table')[0];
  assert.ok(table);
  byTag(withClass(dom, 'chat-table-bar')[0], 'button')[0].listeners.get('click')();
  assert.equal(copied, text.replaceAll('\r\n', '\n'));
  const ths = byTag(table, 'th');
  assert.deepEqual(ths.map(node => node.getAttribute('data-align')), ['left', 'center', 'right', null]);
  assert.ok(ths.every(node => Object.keys(node.style).length === 0));

  const rows = byTag(byTag(table, 'tbody')[0], 'tr');
  assert.equal(rows.length, 2);
  const firstCells = byTag(rows[0], 'td');
  assert.equal(firstCells[0].textContent, 'a | b');
  assert.equal(byTag(firstCells[1], 'code')[0].textContent, 'DISABLE_MAX_PRIVILEGE | LUA_TOKEN');
  assert.equal(byTag(firstCells[2], 'code')[0].textContent, 'x | y');
  assert.equal(withClass(firstCells[3], 'chat-math').length, 1);
  assert.equal(byTag(firstCells[3], 'math').length, 1);

  const secondCells = byTag(rows[1], 'td');
  assert.deepEqual(secondCells.map(node => node.textContent), ['', 'B', '', '']);
});

test('whitelists bare <br> inside table cells while neutralizing all other HTML and enforcing break budget', t => {
  rendererDocument(t);
  const manyBreaks = Array.from({length: MAX_CELL_BREAKS + 5}, (_, i) => `L${i}`).join('<br/>');
  const text = [
    '段落里的 <br> 保持原样。',
    '',
    '| 场景 | 内容 |',
    '|---|---|',
    '| 换行 | 第一行<br>第二行<br/>第三行<BR />**粗1<br>粗2** |',
    '| 代码 | `<br>` 不转义 |',
    '| 恶意 | <br onclick="alert(1)"><script>alert(1)</script><img src=x onerror=alert(1)><a href="javascript:1">x</a> |',
    `| 超限 | ${manyBreaks} |`,
    '',
    '<table><tr><td>raw html</td></tr></table>',
  ].join('\n');

  const dom = markdown(text, () => {});
  assert.equal(byTag(dom, 'table').length, 1);
  assert.equal(byTag(dom, 'script').length, 0);
  assert.equal(byTag(dom, 'img').length, 0);
  assert.equal(byTag(dom, 'a').length, 0);

  const paragraph = byTag(dom, 'p')[0];
  assert.equal(byTag(paragraph, 'br').length, 0);
  assert.equal(paragraph.textContent, '段落里的 <br> 保持原样。');

  const rows = byTag(byTag(dom, 'tbody')[0], 'tr');
  assert.equal(byTag(rows[0], 'br').length, 4);
  assert.equal(byTag(byTag(rows[0], 'strong')[0], 'br').length, 1);

  assert.equal(byTag(rows[1], 'br').length, 0);
  assert.equal(byTag(rows[1], 'code')[0].textContent, '<br>');

  const evilCell = byTag(rows[2], 'td')[1];
  assert.equal(byTag(evilCell, 'br').length, 0, 'attributed <br> must remain plain text');
  assert.ok(evilCell.textContent.includes('<br onclick="alert(1)">'));
  assert.ok(evilCell.textContent.includes('<script>alert(1)</script>'));

  const overflowCell = byTag(rows[3], 'td')[1];
  assert.equal(byTag(overflowCell, 'br').length, MAX_CELL_BREAKS);
  assert.ok(overflowCell.textContent.includes('<br/>'), 'excess breaks must remain lossless text');
});

test('does not misparse fenced code, plain pipes, Setext underlines, or heading prefixes as tables', t => {
  rendererDocument(t);
  const text = [
    '```markdown',
    '| A | B |',
    '|---|---|',
    '| 1 | 2 |',
    '```',
    '',
    '普通 | 竖线 | 文本',
    '',
    '标题文本',
    '---',
    '',
    '## 标题 | 副标题',
    '|---|---|',
    '| 1 | 2 |',
    '',
    '| A | B |',
    '|---|',
    '| 1 | 2 |',
  ].join('\n');

  const dom = markdown(text, () => {});
  assert.equal(byTag(dom, 'table').length, 0);
  assert.equal(byTag(dom, 'pre').length, 1);
  assert.equal(byTag(dom, 'h3').length, 1);
});

test('handles streaming partial tables, short rows, extra cells, and 1-column tables stably', t => {
  rendererDocument(t);
  const headerOnly = '| A | B | C |';
  assert.equal(byTag(markdown(headerOnly, () => {}), 'table').length, 0);

  const partialDelim = '| A | B | C |\n|---|--';
  assert.equal(byTag(markdown(partialDelim, () => {}), 'table').length, 0);

  const headerAndDelim = '| A | B | C |\n|---|---|---|';
  const headOnlyDom = markdown(headerAndDelim, () => {});
  assert.equal(byTag(headOnlyDom, 'table').length, 1);
  assert.equal(byTag(headOnlyDom, 'th').length, 3);
  assert.equal(byTag(headOnlyDom, 'tbody').length, 0);

  const partialRow = '| A | B | C |\n|---|---|---|\n| 1 | `foo`';
  const partialDom = markdown(partialRow, () => {});
  const partialCells = byTag(byTag(partialDom, 'tbody')[0], 'td');
  assert.deepEqual(partialCells.map(node => node.textContent), ['1', 'foo', '']);

  const extraRow = '| A | B |\n|---|---|\n| 1 | 2 | 3 | 4 |';
  const extraCells = byTag(byTag(markdown(extraRow, () => {}), 'tbody')[0], 'td');
  assert.deepEqual(extraCells.map(node => node.textContent), ['1', '2']);

  const singleCol = '| 单列 |\n|---|\n| 值 |';
  const singleDom = markdown(singleCol, () => {});
  assert.equal(byTag(singleDom, 'th').length, 1);
  assert.equal(byTag(singleDom, 'td')[0].textContent, '值');
});

test('renders realistic dense tables (>256 markers) and falls back losslessly when table budgets overflow', t => {
  rendererDocument(t);
  // 28 rows with multiple inline codes (>300 markers, still well below 1024).
  const denseRows = Array.from({length: 28}, (_, i) =>
    `| 分类${i} | \`tool_a_${i}\`、\`tool_b_${i}\`、\`tool_c_${i}\`、\`tool_d_${i}\` | 说明 **${i}** |`);
  const denseText = ['| 分类 | 工具 | 说明 |', '|---|---|---|', ...denseRows].join('\n');
  const denseDom = markdown(denseText, () => {});
  assert.equal(byTag(denseDom, 'table').length, 1);
  assert.equal(byTag(byTag(denseDom, 'tbody')[0], 'tr').length, 28);

  // Over MAX_TABLE_COLS -> lossless plain-text fallback.
  const wideCols = MAX_TABLE_COLS + 1;
  const wideText = [
    '|' + Array.from({length: wideCols}, (_, i) => `C${i}`).join('|') + '|',
    '|' + Array.from({length: wideCols}, () => '---').join('|') + '|',
    '|' + Array.from({length: wideCols}, (_, i) => `V${i}`).join('|') + '|',
  ].join('\n');
  const wideDom = markdown(wideText, () => {});
  assert.equal(byTag(wideDom, 'table').length, 0);
  assert.ok(wideDom.textContent.includes(`V${wideCols - 1}`));

  // Over MAX_TABLE_ROWS -> entire oversized table falls back losslessly without splitting.
  const tallRows = Array.from({length: MAX_TABLE_ROWS + 1}, (_, i) => `| R${i} | D${i} |`);
  const tallText = ['| K | V |', '|---|---|', ...tallRows].join('\n');
  const tallDom = markdown(tallText, () => {});
  assert.equal(byTag(tallDom, 'table').length, 0);
  assert.ok(tallDom.textContent.includes(`R${MAX_TABLE_ROWS}`));

  // Cumulative per-message cell budget: first two tables (1200 cells) render, third (600 cells) falls back.
  const makeTable = (prefix, cols, bodyRows) => [
    '|' + Array.from({length: cols}, (_, c) => `${prefix}H${c}`).join('|') + '|',
    '|' + Array.from({length: cols}, () => '---').join('|') + '|',
    ...Array.from({length: bodyRows}, (_, r) =>
      '|' + Array.from({length: cols}, (_, c) => `${prefix}${r}_${c}`).join('|') + '|'),
  ].join('\n');
  assert.ok(600 * 2 <= MAX_MESSAGE_TABLE_CELLS && 600 * 3 > MAX_MESSAGE_TABLE_CELLS);
  const multiText = [makeTable('A', 10, 59), '', makeTable('B', 10, 59), '', makeTable('C', 10, 59)].join('\n');
  const multiDom = markdown(multiText, () => {});
  assert.equal(byTag(multiDom, 'table').length, 2);
  assert.ok(multiDom.textContent.includes('C58_9'));
});

test('copy table preserves multi-backtick code fences, math, and <br> source losslessly', t => {
  rendererDocument(t);
  const tableText = [
    '| 语法 | 示例 |',
    '|:---|---:|',
    '| 双反引号与换行 | ``a`b``<br>$x^2$ |',
  ].join('\n');
  let copied = '';
  const dom = markdown('前置段落。\n\n' + tableText + '\n\n后置段落。', value => { copied = value; });
  const btn = byTag(withClass(dom, 'chat-table-bar')[0], 'button')[0];
  btn.listeners.get('click')();
  assert.equal(copied, tableText);
});

test('messageRenderer relocalizes table bar labels in place without rebuilding table DOM', t => {
  rendererDocument(t);
  const previousLocale = getLocale();
  t.after(() => { setLocale(previousLocale); });
  setLocale('zh-CN');
  const container = new RenderNode('div');
  const render = messageRenderer(container, {copy() {}, expand() {}});
  const text = '| 项 | 值 |\n|---|---|\n| 名称 | `Asterhand` |';
  render([{id: 't1', role: 'assistant', blocks: [{type: 'text', text}]}]);
  const tableBefore = byTag(container, 'table')[0];
  const bar = withClass(container, 'chat-table-bar')[0];
  const label = byTag(bar, 'span')[0];
  const button = byTag(bar, 'button')[0];
  assert.ok(tableBefore);
  assert.equal(label.textContent, '表格');
  assert.equal(button.textContent, '复制表格');

  setLocale('en-US');
  render.relocalize();
  assert.equal(byTag(container, 'table')[0], tableBefore);
  assert.equal(label.textContent, 'Table');
  assert.equal(button.textContent, 'Copy table');
  render.dispose();
});
