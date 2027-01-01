import {messageText} from './chat-model.mjs';
import {mathRenderer, MAX_WINDOW_MATH_NODES} from './chat-math.mjs';
import {formatDateTime, t} from './i18n.mjs';
import {buildTimelineEntries, groupMessageBlocks, isPendingApproval, toolGroupView} from './chat-tool-group.mjs';
import {renderMarkdown} from '../../../web/sharedassets/markdown-render.mjs';

const bodyRoleKeys = {
  'code-copy': 'quickinput.render.copy_code',
  'code-lang-default': 'quickinput.render.code_default',
  'table-label': 'quickinput.render.table_label',
  'table-copy': 'quickinput.render.copy_table',
  'copy-text': 'quickinput.render.copy_text',
  'copy-source': 'quickinput.render.copy_source',
  'file-save': 'quickinput.file.save',
  'file-missing': 'quickinput.file.missing',
};

function element(tag, text, className) {
  const node = document.createElement(tag);
  if (text !== undefined) node.textContent = text;
  if (className) node.className = className;
  return node;
}

function authorRoleLabel(role, transient) {
  if (role === 'result') return t('quickinput.result.author');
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

export function markdown(text, copy, math = mathRenderer().message()) {
  return renderMarkdown(text, {
    copy,
    math,
    parseMath: true,
    classPrefix: 'chat',
    roles: true,
    includePlainCopyButton: true,
    includeMathSourceCopyButton: true,
    labels: {
      copyCode: t('quickinput.render.copy_code'),
      codeDefault: t('quickinput.render.code_default'),
      tableLabel: t('quickinput.render.table_label'),
      copyTable: t('quickinput.render.copy_table'),
      copyText: t('quickinput.render.copy_text'),
      copySource: t('quickinput.render.copy_source'),
    },
  });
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

function messageBody(message, copy, expand, math, getGroup, imageView) {
  const body = element('div', undefined, 'chat-message-body md-body');
  const groups = [], fragments = [];
  const structured = message.blocks?.some(block => ['tool','image','file'].includes(block.type) || block.id);
  if (!structured) body.append(markdown(messageText(message), copy, math));
  else for (const segment of groupMessageBlocks(message.blocks, message.ui_id ?? message.id)) {
    if (segment.type === 'tool-group') {
      const group = getGroup(segment.key);
      groups.push(group);
      body.append(group);
    } else if (segment.type === 'file') {
      const file = segment.file ?? segment.image;
      if (file?.kind === 'file' && imageView) body.append(imageView(file,[],segment.unarchived));
      else {
        const missing=element('span',t('quickinput.file.missing'));
        missing.setAttribute('data-i18n-role','file-missing');
        body.append(missing);
      }
    } else if (segment.type === 'image') {
      const gallery = (message.blocks ?? []).filter(b => b.image).map(b => b.image);
      if (segment.image && imageView) body.append(imageView(segment.image, gallery));
      else body.append(element('span',t('err.chatimage.missing')));
    } else if (segment.type === 'text') {
      const section = element('div', undefined, 'chat-message-text');
      section.append(markdown(segment.text ?? '', copy, math));
      fragments.push(fragmentControls(section, segment.id ? segment : message, segment.id ?? message.id, expand, message.transient));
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

function buildMessageArticle(entry, message, {copy, expand, math, mathNodes, getGroup, imageView}) {
  entry.node.classList.toggle('chat-user', message.role === 'user');
  let nextMathNodes = mathNodes - entry.mathNodes;
  const formulaBudget = math.message(MAX_WINDOW_MATH_NODES - nextMathNodes);
  const {body, groups, fragments, structured} = messageBody(message, copy, expand, formulaBudget, getGroup, imageView);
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

/**
 * @param {HTMLElement | null} container
 * @param {{copy: any, expand: any, approve: any, now?: () => number, imageView?: any, author?: any}} options
 */
export function messageRenderer(container, {copy, expand, approve, now = undefined, imageView = undefined, author = undefined}) {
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
          mathNodes = buildMessageArticle(entry, message, {copy, expand, math, mathNodes, getGroup, imageView});
        }
        // Author stamps can arrive after the local preview without any body change.
        if (author) {
          const label = author(message) || authorRoleLabel(message.role, message.transient);
          if (entry.meta.authorLabel.textContent !== label) entry.meta.authorLabel.textContent = label;
        }
        const inlineGroups = groupMessageBlocks(message.blocks ?? [], timelineEntry.key).filter(seg => seg.type === 'tool-group');
        entry.meta.groups.forEach((group, groupIndex) => group.update(inlineGroups[groupIndex].tools));
        node = entry.node;
      }
      if (container) {
        const current = container.children[index];
        if (current !== node) container.insertBefore(node, current ?? null);
      }
    });
  };

  render.expandedGroups = () => [...caches.expandedGroups];
  render.restoreGroups = keys => {caches.expandedGroups = new Set(keys);};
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
