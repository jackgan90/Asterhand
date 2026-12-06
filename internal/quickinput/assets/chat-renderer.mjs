import {messageText} from './chat-model.mjs';
import {markupTokens} from './chat-markup.mjs';
import {mathRenderer, MAX_WINDOW_MATH_NODES} from './chat-math.mjs';
import {formatDateTime, t} from './i18n.mjs';
import {buildTimelineEntries, groupMessageBlocks, isPendingApproval, toolGroupView} from './chat-tool-group.mjs';
import {
  isTableLineBlank,
  MAX_CELL_BREAKS,
  MAX_MESSAGE_TABLE_CELLS,
  parseTableAt,
  renderTable,
} from './chat-table.mjs';

const MAX_RICH_TEXT_LENGTH = 32768;
const MAX_RICH_TEXT_MARKERS = 1024;
const CELL_BREAK = /<br[ \t]*\/?>/gi;

const bodyRoleKeys = {
  'code-copy': 'quickinput.render.copy_code',
  'code-lang-default': 'quickinput.render.code_default',
  'table-label': 'quickinput.render.table_label',
  'table-copy': 'quickinput.render.copy_table',
  'copy-text': 'quickinput.render.copy_text',
  'copy-source': 'quickinput.render.copy_source',
};

function element(tag, text, className) {
  const node = document.createElement(tag);
  if (text !== undefined) node.textContent = text;
  if (className) node.className = className;
  return node;
}

function authorRoleLabel(role, transient) {
  if (role === 'user') return t('quickinput.render.role_user');
  return transient ? t('quickinput.render.role_assistant_streaming') : t('quickinput.render.role_assistant');
}

function relocalizeBodyControls(root) {
  if (!root?.children) return;
  for (const child of root.children) {
    const role = child.getAttribute?.('data-i18n-role');
    if (role && bodyRoleKeys[role]) child.textContent = t(bodyRoleKeys[role]);
    relocalizeBodyControls(child);
  }
}

function appendText(parent, text, breakBudget) {
  if (!text) return;
  if (!breakBudget || breakBudget.remaining <= 0) {
    parent.append(document.createTextNode(text));
    return;
  }
  let start = 0;
  for (const match of text.matchAll(CELL_BREAK)) {
    if (breakBudget.remaining <= 0) break;
    if (match.index > start) parent.append(document.createTextNode(text.slice(start, match.index)));
    parent.append(document.createElement('br'));
    breakBudget.remaining--;
    start = match.index + match[0].length;
  }
  if (start < text.length) parent.append(document.createTextNode(text.slice(start)));
}

// Message HTML is never interpreted. Only the local math engine may create
// mathematical DOM/style nodes; its input and output have independent budgets.
// Inside table cells, bare <br>/<br/> literals are whitelisted to safe <br> elements.
function inline(parent, text, breakBudget = null) {
  const pattern = /(\*\*[^*\n]+\*\*|\*[^*\n]+\*)/g;
  let start = 0;
  for (const match of text.matchAll(pattern)) {
    appendText(parent, text.slice(start, match.index), breakBudget);
    const value = match[0];
    const tag = value.startsWith('**') ? 'strong' : 'em';
    const count = tag === 'strong' ? 2 : 1;
    const node = element(tag);
    appendText(node, value.slice(count, -count), breakBudget);
    parent.append(node);
    start = match.index + value.length;
  }
  appendText(parent, text.slice(start), breakBudget);
}

function codeBlock(token, copy) {
  const wrapper = element('div', undefined, 'chat-code');
  const bar = element('div', undefined, 'chat-code-bar');
  const button = element('button', t('quickinput.render.copy_code'));
  button.type = 'button';
  button.setAttribute('data-i18n-role', 'code-copy');
  button.addEventListener('click', () => copy(token.text));
  const lang = element('span', token.language || t('quickinput.render.code_default'));
  if (!token.language) lang.setAttribute('data-i18n-role', 'code-lang-default');
  bar.append(lang, button);
  const pre = element('pre');
  pre.append(element('code', token.text));
  wrapper.append(bar, pre);
  return wrapper;
}

function tableBlock(table, copy, renderCell) {
  const wrapper = element('div', undefined, 'chat-table-block');
  const bar = element('div', undefined, 'chat-table-bar');
  const label = element('span', t('quickinput.render.table_label'));
  label.setAttribute('data-i18n-role', 'table-label');
  const button = element('button', t('quickinput.render.copy_table'));
  button.type = 'button';
  button.setAttribute('data-i18n-role', 'table-copy');
  button.addEventListener('click', () => copy(table.source));
  bar.append(label, button);
  wrapper.append(bar, renderTable(table, renderCell));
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

function formattedBlocks(tokens, fragment, copy, math) {
  let paragraph = [];
  let remainingTableCells = MAX_MESSAGE_TABLE_CELLS;
  function append(parent, parts, breakBudget = null) {
    for (const token of parts) {
      if (token.kind === 'text') inline(parent, token.text, breakBudget);
      else if (token.kind === 'math') parent.append(math.render(token));
      else parent.append(element(token.kind === 'code' ? 'code' : 'span', token.text,
        token.kind === 'source' ? 'chat-math-source' : undefined));
    }
  }
  function flushParagraph() {
    if (!paragraph.length) return;
    const p = element('p');
    append(p, paragraph); fragment.append(p); paragraph = [];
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
      const node = element(heading ? 'h' + Math.min(heading[1].length + 1, 6) : quote ? 'blockquote' : 'p',
        undefined, bullet ? 'chat-bullet' : undefined);
      line[0] = {kind: 'text', text: (bullet ? '• ' : '') + first.slice(prefix[0].length)};
      append(node, line); fragment.append(node);
    } else {
      if (paragraph.length) paragraph.push({kind: 'text', text: '\n'});
      paragraph.push(...line);
    }
  }
  for (const segment of splitTokenSegments(tokens)) {
    if (segment.kind === 'block') {
      flushParagraph();
      const token = segment.token;
      fragment.append(token.kind === 'code-block' ? codeBlock(token, copy) : token.kind === 'math' ?
        math.render(token) : element('div', token.text, 'chat-math-source'));
      continue;
    }
    const {lines} = segment;
    for (let i = 0; i < lines.length;) {
      const parsed = parseTableAt(lines, i, remainingTableCells);
      if (parsed) {
        if (parsed.table) {
          flushParagraph();
          remainingTableCells -= parsed.table.cells;
          fragment.append(tableBlock(parsed.table, copy, (cell, cellTokens) => {
            append(cell, cellTokens, {remaining: MAX_CELL_BREAKS});
          }));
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

export function markdown(text, copy, math = mathRenderer().message()) {
  const fragment = document.createDocumentFragment();
  // Dense markup and very long bodies remain selectable/copyable text without
  // turning a bounded byte payload into hundreds of thousands of DOM nodes.
  let markers = 0;
  for (const unused of text.matchAll(/[\n`*]/g)) { if (++markers > MAX_RICH_TEXT_MARKERS) break; }
  if (text.length > MAX_RICH_TEXT_LENGTH || markers > MAX_RICH_TEXT_MARKERS) {
    const pre = element('pre', text, 'chat-plain-text');
    const button = element('button', t('quickinput.render.copy_text'));
    button.type = 'button';
    button.setAttribute('data-i18n-role', 'copy-text');
    button.addEventListener('click', () => copy(text));
    fragment.append(pre, button);
    return fragment;
  }
  const tokens = markupTokens(text);
  formattedBlocks(tokens, fragment, copy, math);
  if (tokens.some(token => token.kind === 'math' || token.kind === 'source')) {
    const button = element('button', t('quickinput.render.copy_source'), 'chat-copy-source');
    button.type = 'button';
    button.setAttribute('data-i18n-role', 'copy-source');
    button.addEventListener('click', () => copy(text));
    fragment.append(button);
  }
  return fragment;
}

function fragmentControls(parent, state, id, expand, transient) {
  let notice, restart, more;
  if (state.fragmentStart) {
    notice = element('p', undefined, 'chat-author');
    restart = element('button');
    restart.type = 'button';
    restart.addEventListener('click', () => expand(id, true));
    parent.append(notice, restart);
  }
  if (state.truncated && !transient) {
    more = element('button'); more.type = 'button';
    more.addEventListener('click', () => expand(id));
    parent.append(more);
  }
  const relocalize = () => {
    if (notice) notice.textContent = t('quickinput.render.fragment_notice');
    if (restart) restart.textContent = t('quickinput.render.read_from_start');
    if (more) more.textContent = t(state.fragmentNext ? 'quickinput.render.read_next_fragment' : 'quickinput.render.read_full_message');
  };
  relocalize();
  return relocalize;
}

function messageBody(message, copy, expand, math, getGroup) {
  const body = element('div', undefined, 'chat-message-body');
  const groups = [], fragments = [];
  const structured = message.blocks?.some(block => block.type === 'tool' || block.id);
  if (!structured) body.append(markdown(messageText(message), copy, math));
  else for (const segment of groupMessageBlocks(message.blocks, message.ui_id ?? message.id)) {
    if (segment.type === 'tool-group') {
      const group = getGroup(segment.key);
      groups.push(group);
      body.append(group);
    } else if (segment.type === 'text') {
      const section = element('div', undefined, 'chat-message-text');
      section.append(markdown(segment.text ?? '', copy, math));
      fragments.push(fragmentControls(section, segment, segment.id ?? message.id, expand, message.transient));
      body.append(section);
    }
  }
  return {body, groups, fragments, structured};
}

function bodyIdentity(message) {
  return JSON.stringify((message.blocks ?? []).map(block => block.type === 'tool' ?
    {type: block.type, id: block.tool?.id, tool: block.tool?.tool} : block));
}

function collectActiveTimelineState(entries, expandedGroups) {
  const activeMessageKeys = new Set();
  const activeStandaloneKeys = new Set();
  const activeGroupKeys = new Set();
  const activeToolIDs = new Set();
  const activeApprovalIDs = new Set();
  const registerGroup = (key, tools) => {
    activeGroupKeys.add(key);
    if (!expandedGroups.has(key) && tools.some(item => item.id && expandedGroups.has(item.id))) {
      expandedGroups.add(key);
    }
    for (const item of tools) {
      if (item.id) activeToolIDs.add(item.id);
      if (isPendingApproval(item)) activeApprovalIDs.add(item.approval.id);
    }
  };
  for (const entry of entries) {
    if (entry.type === 'tool-group') {
      activeStandaloneKeys.add(entry.key);
      registerGroup(entry.key, entry.tools);
    } else {
      activeMessageKeys.add(entry.key);
      for (const seg of groupMessageBlocks(entry.message.blocks ?? [], entry.key)) {
        if (seg.type === 'tool-group') registerGroup(seg.key, seg.tools);
      }
    }
  }
  return {activeMessageKeys, activeStandaloneKeys, activeGroupKeys, activeToolIDs, activeApprovalIDs};
}

function buildMessageArticle(entry, message, {copy, expand, math, mathNodes, getGroup}) {
  entry.node.classList.toggle('chat-user', message.role === 'user');
  let nextMathNodes = mathNodes - entry.mathNodes;
  const formulaBudget = math.message(MAX_WINDOW_MATH_NODES - nextMathNodes);
  const {body, groups, fragments, structured} = messageBody(message, copy, expand, formulaBudget, getGroup);
  entry.mathNodes = formulaBudget.nodes;
  nextMathNodes += entry.mathNodes;
  const author = element('div', undefined, 'chat-author');
  const authorLabel = document.createTextNode(authorRoleLabel(message.role, message.transient));
  author.append(authorLabel);
  let timeEl = null;
  if (message.timestamp && Number.isFinite(Date.parse(message.timestamp))) {
    timeEl = element('time', ' · ' + formatDateTime(message.timestamp));
    timeEl.dateTime = message.timestamp;
    author.append(timeEl);
  }
  entry.node.classList.toggle('chat-tool-only', false);
  entry.node.replaceChildren(author, body);
  let deliveryEl = null;
  const deliveryText = message.delivery_status_key ? t(message.delivery_status_key) : (message.delivery_status || '');
  if (deliveryText) {
    deliveryEl = element('p', deliveryText, 'chat-delivery-status');
    entry.node.append(deliveryEl);
  }
  if (!structured) fragments.push(fragmentControls(entry.node, message, message.id, expand, message.transient));
  entry.meta = {
    role: message.role,
    transient: Boolean(message.transient),
    timestamp: message.timestamp || '',
    deliveryStatusKey: message.delivery_status_key || '',
    deliveryStatusRaw: message.delivery_status || '',
    authorLabel,
    timeEl,
    body,
    deliveryEl,
    fragments,
    groups,
  };
  return nextMathNodes;
}

function pruneRendererCaches(caches, active, mathNodes) {
  let nextMathNodes = mathNodes;
  for (const id of [...caches.toolCache.keys()]) { if (!active.activeToolIDs.has(id)) caches.toolCache.delete(id); }
  for (const id of [...caches.approvalCache.keys()]) { if (!active.activeApprovalIDs.has(id)) caches.approvalCache.delete(id); }
  for (const key of [...caches.expandedGroups]) { if (!active.activeGroupKeys.has(key)) caches.expandedGroups.delete(key); }
  for (const [key, group] of [...caches.groupCache]) {
    if (!active.activeGroupKeys.has(key)) { group.dispose?.(); caches.groupCache.delete(key); }
  }
  for (const [key, entry] of [...caches.standaloneCache]) {
    if (!active.activeStandaloneKeys.has(key)) { entry.node.remove(); caches.standaloneCache.delete(key); }
  }
  for (const [key, entry] of [...caches.cache]) {
    if (!active.activeMessageKeys.has(key)) { nextMathNodes -= entry.mathNodes; entry.node.remove(); caches.cache.delete(key); }
  }
  return nextMathNodes;
}

function renderStandaloneEntry(timelineEntry, standaloneCache, getGroup) {
  let entry = standaloneCache.get(timelineEntry.key);
  const group = getGroup(timelineEntry.key);
  if (!entry) {
    const article = element('article', undefined, 'chat-message chat-tool-only');
    const body = element('div', undefined, 'chat-message-body');
    body.append(group);
    article.append(body);
    entry = {node: article, body, group};
    standaloneCache.set(timelineEntry.key, entry);
  } else if (entry.body.children[0] !== group) {
    entry.body.replaceChildren(group);
    entry.group = group;
  }
  entry.node.dataset.messageId = timelineEntry.anchorId;
  group.update(timelineEntry.tools);
  return entry.node;
}

export function messageRenderer(container, {copy, expand, approve, now}) {
  const caches = {
    cache: new Map(), standaloneCache: new Map(), groupCache: new Map(),
    toolCache: new Map(), approvalCache: new Map(), expandedGroups: new Set(),
  };
  const math = mathRenderer();
  let mathNodes = 0, visible = true;

  const getGroup = groupKey => {
    let group = caches.groupCache.get(groupKey);
    if (!group) {
      group = toolGroupView(groupKey, {
        approve, toolCache: caches.toolCache, approvalCache: caches.approvalCache,
        expanded: caches.expandedGroups.has(groupKey), visible, now,
        onToggle: (key, isExpanded) => {
          if (isExpanded) caches.expandedGroups.add(key);
          else caches.expandedGroups.delete(key);
        },
      });
      caches.groupCache.set(groupKey, group);
    } else {
      group.setExpanded(caches.expandedGroups.has(groupKey));
    }
    return group;
  };

  const render = messages => {
    math.beginRender();
    const entries = buildTimelineEntries(messages);
    const active = collectActiveTimelineState(entries, caches.expandedGroups);
    mathNodes = pruneRendererCaches(caches, active, mathNodes);
    entries.forEach((timelineEntry, index) => {
      let node;
      if (timelineEntry.type === 'tool-group') {
        node = renderStandaloneEntry(timelineEntry, caches.standaloneCache, getGroup);
      } else {
        const message = timelineEntry.message;
        const deliveryIdentity = message.delivery_status_key || message.delivery_status || '';
        const signature = message.id + ':' + deliveryIdentity + ':' + message.role + ':' + message.timestamp + ':' + message.truncated + ':' + message.transient + ':' + message.fragmentStart + ':' + bodyIdentity(message);
        let entry = caches.cache.get(timelineEntry.key);
        if (!entry) {
          entry = {node: element('article', undefined, 'chat-message'), mathNodes: 0};
          entry.node.dataset.messageId = timelineEntry.key;
          caches.cache.set(timelineEntry.key, entry);
        }
        if (entry.signature !== signature) {
          entry.signature = signature;
          mathNodes = buildMessageArticle(entry, message, {copy, expand, math, mathNodes, getGroup});
        }
        const inlineGroups = groupMessageBlocks(message.blocks ?? [], timelineEntry.key).filter(seg => seg.type === 'tool-group');
        entry.meta.groups.forEach((group, groupIndex) => group.update(inlineGroups[groupIndex].tools));
        node = entry.node;
      }
      const current = container.children[index];
      if (current !== node) container.insertBefore(node, current ?? null);
    });
  };

  render.visible = value => {
    visible = Boolean(value);
    for (const group of caches.groupCache.values()) group.setVisible?.(visible);
  };

  render.relocalize = () => {
    for (const entry of caches.cache.values()) {
      const m = entry.meta;
      if (!m) continue;
      m.authorLabel.textContent = authorRoleLabel(m.role, m.transient);
      if (m.timeEl) m.timeEl.textContent = ' · ' + formatDateTime(m.timestamp);
      if (m.deliveryEl) m.deliveryEl.textContent = m.deliveryStatusKey ? t(m.deliveryStatusKey) : m.deliveryStatusRaw;
      m.fragments.forEach(relocalize => relocalize());
      relocalizeBodyControls(m.body);
    }
    for (const group of caches.groupCache.values()) group.relocalize?.();
  };

  render.dispose = () => {
    for (const group of caches.groupCache.values()) group.dispose?.();
    caches.cache.clear(); caches.standaloneCache.clear(); caches.groupCache.clear();
    caches.toolCache.clear(); caches.approvalCache.clear(); caches.expandedGroups.clear();
    math.clear(); mathNodes = 0;
  };
  return render;
}
