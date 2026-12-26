import {t} from './i18n.mjs';
import {toolActivity} from './chat-activities.mjs';
import {approvalCard} from './chat-approval.mjs';

export const ELAPSED_THRESHOLD_MS = 3000;

const TOOL_CATEGORY = Object.freeze({
  list_dir: 'view',
  ls: 'view',
  read_file: 'view',
  read: 'view',
  memory_get: 'view',
  search_files: 'search',
  web_search: 'search',
  web_fetch: 'view',
  read_pdf: 'view',
  read_image: 'view',
  memory_search: 'search',
  write_file: 'edit',
  materialize_attachment: 'edit',
  write: 'edit',
  edit_file: 'edit',
  edit: 'edit',
  apply_file_patch: 'edit',
  apply_patch: 'edit',
  exec_command: 'command',
  process_control: 'command',
  local_commands_list: 'view',
  local_command_run: 'command',
  local_command_run_status: 'command',
  coding_harnesses_list: 'view',
  coding_workers_list: 'view',
  coding_worker_create: 'command',
  coding_worker_send: 'command',
  coding_worker_wait: 'command',
  nodes_list: 'view',
  node_chat_send: 'command',
  progress_card: 'progress',
});

const CATEGORY_ORDER = Object.freeze(['view', 'search', 'edit', 'command', 'progress', 'other']);

const RUNNING_KEY = Object.freeze({
  list_dir: 'quickinput.tools.running.list_dir',
  ls: 'quickinput.tools.running.list_dir',
  read_file: 'quickinput.tools.running.read_file',
  read: 'quickinput.tools.running.read_file',
  memory_get: 'quickinput.tools.running.memory_get',
  search_files: 'quickinput.tools.running.search_files',
  web_search: 'quickinput.tools.running.web_search',
  web_fetch: 'quickinput.tools.running.web_fetch',
  read_pdf: 'quickinput.tools.running.read_pdf',
  read_image: 'quickinput.tools.running.read_image',
  memory_search: 'quickinput.tools.running.memory_search',
  write_file: 'quickinput.tools.running.write_file',
  materialize_attachment: 'quickinput.tools.running.materialize_attachment',
  write: 'quickinput.tools.running.write_file',
  edit_file: 'quickinput.tools.running.edit_file',
  edit: 'quickinput.tools.running.edit_file',
  apply_file_patch: 'quickinput.tools.running.apply_patch',
  apply_patch: 'quickinput.tools.running.apply_patch',
  exec_command: 'quickinput.tools.running.exec_command',
  process_control: 'quickinput.tools.running.process_control',
  local_commands_list: 'quickinput.tools.running.local_commands_list',
  local_command_run: 'quickinput.tools.running.local_command_run',
  local_command_run_status: 'quickinput.tools.running.local_command_run_status',
  coding_harnesses_list: 'quickinput.tools.running.coding_harnesses_list',
  coding_workers_list: 'quickinput.tools.running.coding_workers_list',
  coding_worker_create: 'quickinput.tools.running.coding_worker_create',
  coding_worker_send: 'quickinput.tools.running.coding_worker_send',
  coding_worker_wait: 'quickinput.tools.running.coding_worker_wait',
  nodes_list: 'quickinput.tools.running.nodes_list',
  node_chat_send: 'quickinput.tools.running.node_chat_send',
  progress_card: 'quickinput.tools.running.progress_card',
});

const DONE_SINGLE_KEY = Object.freeze({
  list_dir: 'quickinput.tools.done_single.list_dir',
  ls: 'quickinput.tools.done_single.list_dir',
  read_file: 'quickinput.tools.done_single.read_file',
  read: 'quickinput.tools.done_single.read_file',
  memory_get: 'quickinput.tools.done_single.memory_get',
  search_files: 'quickinput.tools.done_single.search_files',
  web_search: 'quickinput.tools.done_single.web_search',
  web_fetch: 'quickinput.tools.done_single.web_fetch',
  read_pdf: 'quickinput.tools.done_single.read_pdf',
  read_image: 'quickinput.tools.done_single.read_image',
  memory_search: 'quickinput.tools.done_single.memory_search',
  write_file: 'quickinput.tools.done_single.write_file',
  materialize_attachment: 'quickinput.tools.done_single.materialize_attachment',
  write: 'quickinput.tools.done_single.write_file',
  edit_file: 'quickinput.tools.done_single.edit_file',
  edit: 'quickinput.tools.done_single.edit_file',
  apply_file_patch: 'quickinput.tools.done_single.apply_patch',
  apply_patch: 'quickinput.tools.done_single.apply_patch',
  exec_command: 'quickinput.tools.done_single.exec_command',
  process_control: 'quickinput.tools.done_single.process_control',
  local_commands_list: 'quickinput.tools.done_single.local_commands_list',
  local_command_run: 'quickinput.tools.done_single.local_command_run',
  local_command_run_status: 'quickinput.tools.done_single.local_command_run_status',
  coding_harnesses_list: 'quickinput.tools.done_single.coding_harnesses_list',
  coding_workers_list: 'quickinput.tools.done_single.coding_workers_list',
  coding_worker_create: 'quickinput.tools.done_single.coding_worker_create',
  coding_worker_send: 'quickinput.tools.done_single.coding_worker_send',
  coding_worker_wait: 'quickinput.tools.done_single.coding_worker_wait',
  nodes_list: 'quickinput.tools.done_single.nodes_list',
  node_chat_send: 'quickinput.tools.done_single.node_chat_send',
  progress_card: 'quickinput.tools.done_single.progress_card',
});

const CATEGORY_KEY = Object.freeze({
  view: 'quickinput.tools.cat.view',
  search: 'quickinput.tools.cat.search',
  edit: 'quickinput.tools.cat.edit',
  command: 'quickinput.tools.cat.command',
  progress: 'quickinput.tools.cat.progress',
  other: 'quickinput.tools.cat.other',
});

const ISSUE_STATE_KEY = Object.freeze({
  failed: 'common.workspace.state.failed',
  denied: 'common.workspace.state.denied',
  cancelled: 'common.workspace.state.cancelled',
  unknown: 'common.workspace.state.unknown',
});

export function isVisibleTextBlock(block) {
  return block?.type === 'image' || block?.type === 'file' || block?.type === 'text' && (Boolean(block.text) || Boolean(block.truncated));
}

export function isPendingApproval(tool) {
  return Boolean(tool && tool.state === 'awaiting_approval' && tool.approval?.status === 'pending' && tool.approval?.id);
}

export function groupMessageBlocks(blocks = [], fallbackKey = 'inline') {
  /** @type {any[]} */
  const segments = [];
  /** @type {{type: 'tool-group', key: string, tools: any[]} | null} */
  let openGroup = null;
  let groupSeq = 0;
  for (const block of blocks) {
    if (block?.type === 'tool' && block.tool) {
      if (!openGroup) {
        const key = block.tool.id || `${fallbackKey}:tool:${groupSeq++}`;
        openGroup = {type: 'tool-group', key, tools: []};
        segments.push(openGroup);
      }
      openGroup.tools.push(block.tool);
    } else if (block?.type === 'text' || block?.type === 'image' || block?.type === 'file') {
      openGroup = null;
      segments.push(block);
    }
  }
  return segments;
}

export function buildTimelineEntries(messages = []) {
  /** @type {any[]} */
  const entries = [];
  /** @type {{type: 'tool-group', key: string, anchorId: string, tools: any[]} | null} */
  let openGroup = null;
  const pushTools = (tools, anchorId) => {
    if (!tools.length) return;
    if (!openGroup) {
      openGroup = {type: 'tool-group', key: tools[0].id || anchorId, anchorId, tools: []};
      entries.push(openGroup);
    }
    openGroup.tools.push(...tools);
  };
  for (const message of messages) {
    const msgKey = message.ui_id ?? message.id;
    const blocks = message.blocks ?? [];
    const hasTools = blocks.some(block => block?.type === 'tool' && block.tool);
    if (message.role === 'user' || !hasTools || message.delivery_status || message.delivery_status_key) {
      openGroup = null;
      entries.push({type: 'message', key: msgKey, message});
      continue;
    }
    let firstText = -1;
    let lastText = -1;
    for (let i = 0; i < blocks.length; i++) {
      if (isVisibleTextBlock(blocks[i])) {
        if (firstText < 0) firstText = i;
        lastText = i;
      }
    }
    if (firstText < 0) {
      const tools = blocks.filter(block => block?.type === 'tool' && block.tool).map(block => block.tool);
      pushTools(tools, msgKey);
      continue;
    }
    const leading = blocks.slice(0, firstText).filter(b => b?.type === 'tool' && b.tool).map(b => b.tool);
    if (leading.length) pushTools(leading, `tool-lead:${msgKey}`);
    openGroup = null;
    entries.push({type: 'message', key: msgKey, message: {...message, blocks: blocks.slice(firstText, lastText + 1)}});
    const trailing = blocks.slice(lastText + 1).filter(b => b?.type === 'tool' && b.tool).map(b => b.tool);
    if (trailing.length) pushTools(trailing, `tool-tail:${msgKey}`);
  }
  return entries;
}

export function classifyGroupState(tools = []) {
  const awaiting = [];
  const active = [];
  let done = 0;
  let failed = 0;
  let denied = 0;
  let cancelled = 0;
  let unknown = 0;
  for (const tool of tools) {
    if (tool.state === 'awaiting_approval') awaiting.push(tool);
    else if (tool.state === 'started' || tool.state === 'queued') active.push(tool);
    else if (tool.state === 'completed' || tool.state === 'reconciled') done++;
    else if (tool.state === 'failed') failed++;
    else if (tool.state === 'denied') denied++;
    else if (tool.state === 'cancelled') cancelled++;
    else unknown++;
  }
  let tone = 'completed';
  let state = 'completed';
  if (awaiting.length) {
    tone = 'awaiting';
    state = 'awaiting_approval';
  } else if (active.length) {
    tone = 'running';
    state = active.some(item => item.state === 'started') ? 'started' : 'queued';
  } else if (failed) {
    tone = 'failed';
    state = 'failed';
  } else if (denied || cancelled || unknown) {
    tone = 'warn';
    state = denied ? 'denied' : cancelled ? 'cancelled' : 'unknown';
  }
  return {tone, state, awaiting, active, done, failed, denied, cancelled, unknown};
}

export function formatElapsed(elapsedMs = 0) {
  if (!Number.isFinite(elapsedMs) || elapsedMs < ELAPSED_THRESHOLD_MS) return '';
  const totalSec = Math.floor(elapsedMs / 1000);
  if (totalSec < 60) return t('quickinput.tools.meta.elapsed_sec', {seconds: totalSec});
  return t('quickinput.tools.meta.elapsed_min', {minutes: Math.floor(totalSec / 60), seconds: totalSec % 60});
}

function categoryBreakdown(tools) {
  const counts = Object.create(null);
  for (const tool of tools) {
    const cat = Object.hasOwn(TOOL_CATEGORY, tool.tool) ? TOOL_CATEGORY[tool.tool] : 'other';
    counts[cat] = (counts[cat] || 0) + 1;
  }
  const parts = [];
  for (const cat of CATEGORY_ORDER) {
    const count = counts[cat] || 0;
    if (!count) continue;
    const key = cat === 'command' && count === 1 ? 'quickinput.tools.cat.command_one' : CATEGORY_KEY[cat];
    parts.push(t(key, {count}));
  }
  return parts.join(' · ');
}

function issueSummary(tools, stats) {
  if (tools.length === 1) {
    const only = tools[0];
    const stateKey = only.detail === 'approval_timeout'
      ? 'common.workspace.state.approval_timeout'
      : (ISSUE_STATE_KEY[only.state] ?? ISSUE_STATE_KEY.unknown);
    return t('quickinput.tools.summary.one_issue', {state: t(stateKey)});
  }
  const issues = [];
  if (stats.failed) issues.push(t('quickinput.tools.issue.failed', {count: stats.failed}));
  if (stats.denied) issues.push(t('quickinput.tools.issue.denied', {count: stats.denied}));
  if (stats.cancelled) issues.push(t('quickinput.tools.issue.cancelled', {count: stats.cancelled}));
  if (stats.unknown) issues.push(t('quickinput.tools.issue.unknown', {count: stats.unknown}));
  if (stats.done) return [t('quickinput.tools.summary.done_count', {count: stats.done}), ...issues].join(' · ');
  return t('quickinput.tools.summary.total_issues', {count: tools.length, issues: issues.join(' · ')});
}

export function formatGroupSummary(tools = [], elapsedMs = 0) {
  const stats = classifyGroupState(tools);
  if (stats.tone === 'awaiting') {
    // A peer can report a wait without sharing its local approval card.
    if (!stats.awaiting.some(isPendingApproval)) return t('common.workspace.state.awaiting_approval');
    return stats.done
      ? t('quickinput.tools.summary.awaiting_with_done', {done: stats.done})
      : t('quickinput.tools.summary.awaiting');
  }
  if (stats.tone === 'running') {
    const started = stats.active.filter(item => item.state === 'started');
    const focus = started.length ? started : stats.active;
    const label = focus.length > 1
      ? t('quickinput.tools.running.parallel', {count: focus.length})
      : t(Object.hasOwn(RUNNING_KEY, focus[0].tool) ? RUNNING_KEY[focus[0].tool] : 'quickinput.tools.running.generic');
    const meta = [];
    if (stats.done) meta.push(t('quickinput.tools.meta.done', {count: stats.done}));
    const elapsed = formatElapsed(elapsedMs);
    if (elapsed) meta.push(elapsed);
    return meta.length ? t('quickinput.tools.summary.with_meta', {label, meta: meta.join(' · ')}) : label;
  }
  if (stats.tone === 'completed') {
    if (tools.length === 1) {
      const key = Object.hasOwn(DONE_SINGLE_KEY, tools[0].tool) ? DONE_SINGLE_KEY[tools[0].tool] : 'quickinput.tools.done_single.generic';
      return t(key);
    }
    return t('quickinput.tools.summary.completed_detail', {count: tools.length, detail: categoryBreakdown(tools)});
  }
  return issueSummary(tools, stats);
}

function sameChildren(parent, nextNodes) {
  return parent.children.length === nextNodes.length && nextNodes.every((node, idx) => parent.children[idx] === node);
}

function safeControlId(key) {
  return 'tool-group-list-' + String(key).replace(/[^A-Za-z0-9_-]/g, '_').slice(0, 48);
}

function createGroupElements(groupKey) {
  const root = document.createElement('div');
  root.className = 'tool-group';
  root.dataset.groupId = groupKey;
  const toggle = document.createElement('button');
  toggle.type = 'button';
  toggle.className = 'tool-group-toggle';
  const listId = safeControlId(groupKey);
  toggle.setAttribute('aria-controls', listId);
  const icon = document.createElement('span');
  icon.className = 'tool-group-icon';
  icon.setAttribute('aria-hidden', 'true');
  const summaryEl = document.createElement('span');
  summaryEl.className = 'tool-group-summary';
  const caret = document.createElement('span');
  caret.className = 'tool-group-caret';
  caret.setAttribute('aria-hidden', 'true');
  toggle.append(icon, summaryEl, caret);
  const approvals = document.createElement('div');
  approvals.className = 'tool-group-approvals';
  approvals.hidden = true;
  const list = document.createElement('div');
  list.className = 'tool-group-list';
  list.id = listId;
  list.setAttribute('role', 'region');
  list.hidden = true;
  root.append(toggle, approvals, list);
  return {root, toggle, summaryEl, approvals, list};
}

function syncToolItems(tools, list, toolCache, approve) {
  const nextItems = tools.map(row => {
    let node = row.id ? toolCache?.get(row.id) : null;
    if (!node) {
      node = toolActivity(row, approve, {inlineApproval: false});
      if (row.id) toolCache?.set(row.id, node);
    } else {
      node.update(row);
    }
    return node;
  });
  if (!sameChildren(list, nextItems)) list.replaceChildren(...nextItems);
  return nextItems;
}

function syncApprovalCards(tools, approvals, approvalCache, approve) {
  const nextCards = [];
  for (const row of tools) {
    if (!isPendingApproval(row)) continue;
    let card = approvalCache?.get(row.approval.id);
    if (!card) {
      card = approvalCard(row.approval, approve);
      approvalCache?.set(row.approval.id, card);
    } else {
      card.update(row.approval);
    }
    nextCards.push(card);
  }
  approvals.hidden = nextCards.length === 0;
  if (!sameChildren(approvals, nextCards)) approvals.replaceChildren(...nextCards);
  return nextCards;
}

/**
 * @typedef {HTMLDivElement & {
 *   setExpanded: (value: boolean) => void,
 *   setVisible: (value: boolean) => void,
 *   update: (tools: any[]) => void,
 *   relocalize: () => void,
 *   dispose: () => void,
 * }} ToolGroupElement
 */

/**
 * @param {string} groupKey
 * @param {{approve?: any, toolCache?: Map<string, any>, approvalCache?: Map<string, any>, expanded?: boolean, visible?: boolean, now?: () => number, onToggle?: (key: string, expanded: boolean) => void}} [options]
 * @returns {ToolGroupElement}
 */
export function toolGroupView(groupKey, options = {}) {
  const {approve, toolCache, approvalCache, expanded: initialExpanded = false, visible: initialVisible = true, now = Date.now, onToggle} = options;
  const {root: rawRoot, toggle, summaryEl, approvals, list} = createGroupElements(groupKey);
  const root = /** @type {ToolGroupElement} */ (rawRoot);
  /** @type {any[]} */
  let currentTools = [];
  /** @type {any[]} */
  let currentCards = [];
  /** @type {any[]} */
  let currentItems = [];
  let expanded = Boolean(initialExpanded), visible = Boolean(initialVisible);
  let activeStepKey = '', stepStartedAt = 0;
  /** @type {(number & {unref?: () => void}) | null} */
  let tickTimer = null;

  const stopTimer = () => {
    if (tickTimer !== null) {
      clearInterval(tickTimer);
      tickTimer = null;
    }
  };

  const renderHeader = () => {
    const stats = classifyGroupState(currentTools);
    const elapsedMs = stats.tone === 'running' && stepStartedAt ? Math.max(0, now() - stepStartedAt) : 0;
    const text = formatGroupSummary(currentTools, elapsedMs);
    if (summaryEl.textContent !== text) summaryEl.textContent = text;
    if (root.dataset.tone !== stats.tone) root.dataset.tone = stats.tone;
    if (root.dataset.state !== stats.state) root.dataset.state = stats.state;
    const paused = String(!visible);
    if (root.dataset.paused !== paused) root.dataset.paused = paused;
    const expStr = String(expanded);
    if (root.dataset.expanded !== expStr) root.dataset.expanded = expStr;
    if (toggle.getAttribute('aria-expanded') !== expStr) toggle.setAttribute('aria-expanded', expStr);
    const titleText = `${text} · ${t(expanded ? 'quickinput.tools.toggle_collapse' : 'quickinput.tools.toggle_expand')}`;
    if (toggle.title !== titleText) toggle.title = titleText;
    const listLabel = t('quickinput.tools.list_aria');
    if (list.getAttribute('aria-label') !== listLabel) list.setAttribute('aria-label', listLabel);
    list.hidden = !expanded;
  };

  const syncTimer = tone => {
    if (tone === 'running' && visible) {
      if (tickTimer === null) {
        tickTimer = setInterval(renderHeader, 1000);
        tickTimer?.unref?.();
      }
    } else {
      stopTimer();
    }
  };

  toggle.addEventListener('click', () => {
    expanded = !expanded;
    onToggle?.(groupKey, expanded);
    renderHeader();
  });

  root.setExpanded = value => {
    const next = Boolean(value);
    if (expanded === next) return;
    expanded = next;
    renderHeader();
  };

  root.setVisible = value => {
    visible = Boolean(value);
    const stats = classifyGroupState(currentTools);
    renderHeader();
    syncTimer(stats.tone);
  };

  root.update = tools => {
    currentTools = Array.isArray(tools) ? tools : [];
    const stats = classifyGroupState(currentTools);
    const nextActiveKey = stats.tone === 'running' ? stats.active.map(item => item.id || item.tool).join(',') : '';
    if (nextActiveKey !== activeStepKey) {
      activeStepKey = nextActiveKey;
      stepStartedAt = nextActiveKey ? now() : 0;
    }
    currentItems = syncToolItems(currentTools, list, toolCache, approve);
    currentCards = syncApprovalCards(currentTools, approvals, approvalCache, approve);
    renderHeader();
    syncTimer(stats.tone);
  };

  root.relocalize = () => {
    renderHeader();
    currentItems.forEach(item => item.relocalize?.());
    currentCards.forEach(card => card.relocalize?.());
  };

  root.dispose = () => {
    stopTimer();
    currentItems = [];
    currentCards = [];
  };

  return root;
}
