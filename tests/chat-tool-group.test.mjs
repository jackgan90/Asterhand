import test from 'node:test';
import assert from 'node:assert/strict';
import {messageRenderer} from '../internal/quickinput/assets/chat-renderer.mjs';
import {buildTimelineEntries, formatGroupSummary} from '../internal/quickinput/assets/chat-tool-group.mjs';
import {setLocale} from '../internal/quickinput/assets/i18n.mjs';
import {RenderNode, rendererDocument, withClass} from './chat-renderer-fixture.mjs';

const toolRow = (id, name, state = 'completed', extra = {}) => ({id, tool: name, state, ...extra});
const toolOnlyMsg = (msgId, ...tools) => ({
  id: msgId,
  role: 'assistant',
  blocks: tools.map(tool => ({type: 'tool', tool})),
});

test('attachment copy has localized progress and completion labels', t => {
  t.after(() => setLocale('zh-CN'));
  setLocale('zh-CN');
  assert.equal(formatGroupSummary([toolRow('a', 'materialize_attachment', 'started')]), '正在将附件复制到工作区…');
  assert.equal(formatGroupSummary([toolRow('a', 'materialize_attachment')]), '已将附件复制到工作区');
  setLocale('en-US');
  assert.equal(formatGroupSummary([toolRow('a', 'materialize_attachment', 'started')]), 'Copying attachment to workspace…');
  assert.equal(formatGroupSummary([toolRow('a', 'materialize_attachment')]), 'Copied attachment to workspace');
});

test('consecutive tool-only messages merge into one collapsed group with category summary and toggle expand/collapse', t => {
  rendererDocument(t);
  setLocale('zh-CN');
  const container = new RenderNode('main');
  const render = messageRenderer(container, {copy() {}, expand() {}});

  const messages = [
    {id: 'u1', role: 'user', blocks: [{type: 'text', text: '你以后就叫灵素吧'}]},
    toolOnlyMsg('t1', toolRow('c1', 'list_dir', 'completed', {summary: '.'})),
    toolOnlyMsg('t2', toolRow('c2', 'exec_command', 'completed', {summary: 'openclaw onboard recommendations --json'})),
    toolOnlyMsg('t3', toolRow('c3', 'read_file', 'completed', {summary: 'IDENTITY.md'})),
    toolOnlyMsg('t4', toolRow('c4', 'read_file', 'completed', {summary: 'USER.md'})),
    toolOnlyMsg('t5', toolRow('c5', 'read_file', 'completed', {summary: 'SOUL.md'})),
    toolOnlyMsg('t6', toolRow('c6', 'list_dir', 'completed', {summary: 'memory'})),
    toolOnlyMsg('t7', toolRow('c7', 'read_file', 'completed', {summary: 'memory/2026-11-19.md'})),
    toolOnlyMsg('t8', toolRow('c8', 'read_file', 'completed', {summary: 'memory/2026-11-16.md'})),
    toolOnlyMsg('t9', toolRow('c9', 'read_file', 'completed', {summary: 'memory/2026-11-15.md'})),
    toolOnlyMsg('t10', toolRow('c10', 'read_file', 'completed', {summary: 'TOOLS.md'})),
    toolOnlyMsg('t11', toolRow('c11', 'write_file', 'completed', {summary: 'IDENTITY.md'})),
    toolOnlyMsg('t12', toolRow('c12', 'write_file', 'completed', {summary: 'USER.md'})),
    toolOnlyMsg('t13', toolRow('c13', 'write_file', 'completed', {summary: 'memory/2026-12-06.md'})),
    {id: 'a1', role: 'assistant', blocks: [{type: 'text', text: '好的，以后我就叫灵素。'}]},
  ];
  render(messages);

  // User + 1 merged tool group + final assistant reply = 3 top-level articles.
  assert.equal(container.children.length, 3);
  assert.equal(container.children[1].dataset.messageId, 't1');
  const groups = withClass(container, 'tool-group');
  assert.equal(groups.length, 1);
  const group = groups[0];
  const toggle = withClass(group, 'tool-group-toggle')[0];
  const summary = withClass(group, 'tool-group-summary')[0];
  const list = withClass(group, 'tool-group-list')[0];

  // Collapsed by default with natural-language category summary.
  assert.equal(group.dataset.tone, 'completed');
  assert.equal(group.dataset.expanded, 'false');
  assert.equal(toggle.getAttribute('aria-expanded'), 'false');
  assert.equal(list.hidden, true);
  assert.equal(list.children.length, 13);
  assert.equal(summary.textContent, '已完成 13 项操作（查看 9 · 修改 3 · 命令 1）');
  assert.match(toggle.title, /点击展开工具调用详情/);

  // Click expands the full list; click again collapses it.
  toggle.listeners.get('click')();
  assert.equal(group.dataset.expanded, 'true');
  assert.equal(toggle.getAttribute('aria-expanded'), 'true');
  assert.equal(list.hidden, false);
  assert.match(toggle.title, /点击收起工具调用详情/);

  // Language switch updates summary and list in place without losing expanded state.
  setLocale('en-US');
  render.relocalize();
  assert.equal(group.dataset.expanded, 'true');
  assert.equal(list.hidden, false);
  assert.equal(summary.textContent, 'Completed 13 actions (9 viewed · 3 edited · 1 command)');
  assert.match(toggle.title, /Click to hide tool call details/);

  // Second click collapses back.
  toggle.listeners.get('click')();
  assert.equal(group.dataset.expanded, 'false');
  assert.equal(toggle.getAttribute('aria-expanded'), 'false');
  assert.equal(list.hidden, true);

  render.dispose();
  setLocale('zh-CN');
});

test('trailing tools, intermediate tool-only messages, and leading tools merge into one group between text bubbles', () => {
  const messages = [
    {id: 'm1', role: 'assistant', blocks: [{type: 'text', id: 'm1_t0', text: '先检查一下'}, {type: 'tool', tool: toolRow('c1', 'list_dir')}]},
    toolOnlyMsg('m2', toolRow('c2', 'read_file')),
    {id: 'm3', role: 'assistant', transient: 'tool', blocks: [{type: 'tool', tool: toolRow('c3', 'write_file', 'started')}]},
    {id: 'm4', role: 'assistant', blocks: [{type: 'tool', tool: toolRow('c4', 'exec_command')}, {type: 'text', id: 'm4_t1', text: '全部完成'}]},
  ];
  const entries = buildTimelineEntries(messages);
  assert.equal(entries.length, 3);
  assert.equal(entries[0].type, 'message');
  assert.equal(entries[0].message.blocks.length, 1);
  assert.equal(entries[1].type, 'tool-group');
  assert.deepEqual(entries[1].tools.map(item => item.id), ['c1', 'c2', 'c3', 'c4']);
  assert.equal(entries[2].type, 'message');
  assert.equal(entries[2].message.blocks.length, 1);
});

test('running state tracks live progress, elapsed seconds after 3s, step reset, visibility pause, and preserves user expansion across polls', t => {
  rendererDocument(t);
  setLocale('zh-CN');
  let clock = 10_000;
  const container = new RenderNode('main');
  const render = messageRenderer(container, {copy() {}, expand() {}, now: () => clock});

  // Step 1 running (< 3s): no elapsed seconds yet.
  render([toolOnlyMsg('m1', toolRow('c1', 'exec_command', 'started', {summary: 'python build.py'}))]);
  const group = withClass(container, 'tool-group')[0];
  const toggle = withClass(group, 'tool-group-toggle')[0];
  const summary = withClass(group, 'tool-group-summary')[0];
  assert.equal(group.dataset.tone, 'running');
  assert.equal(group.dataset.paused, 'false');
  assert.equal(summary.textContent, '正在运行命令…');

  // After 2.9s still no seconds; at 5s shows elapsed seconds.
  clock += 2900;
  render([toolOnlyMsg('m1', toolRow('c1', 'exec_command', 'started', {summary: 'python build.py'}))]);
  assert.equal(summary.textContent, '正在运行命令…');
  clock += 2100;
  render([toolOnlyMsg('m1', toolRow('c1', 'exec_command', 'started', {summary: 'python build.py'}))]);
  assert.equal(summary.textContent, '正在运行命令…（5s）');

  // User expands while running; polling and adding step 2 keeps expanded and resets per-step timer.
  toggle.listeners.get('click')();
  assert.equal(group.dataset.expanded, 'true');
  clock += 1000;
  render([
    toolOnlyMsg('m1', toolRow('c1', 'exec_command', 'completed', {summary: 'python build.py'})),
    toolOnlyMsg('m2', toolRow('c2', 'read_file', 'started', {summary: 'report.txt'})),
  ]);
  assert.equal(withClass(container, 'tool-group')[0], group);
  assert.equal(group.dataset.expanded, 'true');
  assert.equal(summary.textContent, '正在读取文件…（已完成 1 项）');

  // Long running single step >= 60s formats minutes and seconds.
  clock += 65_000;
  render([
    toolOnlyMsg('m1', toolRow('c1', 'exec_command', 'completed', {summary: 'python build.py'})),
    toolOnlyMsg('m2', toolRow('c2', 'read_file', 'started', {summary: 'report.txt'})),
  ]);
  assert.equal(summary.textContent, '正在读取文件…（已完成 1 项 · 1m 5s）');

  // Parallel active tools show parallel count.
  render([
    toolOnlyMsg('m1', toolRow('c1', 'exec_command', 'completed')),
    toolOnlyMsg('m2', toolRow('c2', 'read_file', 'started'), toolRow('c3', 'write_file', 'started')),
  ]);
  assert.equal(summary.textContent, '正在执行 2 项操作…（已完成 1 项）');

  // Window visibility hides pauses animation/timer; showing resumes.
  render.visible(false);
  assert.equal(group.dataset.paused, 'true');
  render.visible(true);
  assert.equal(group.dataset.paused, 'false');

  // English localization while running.
  setLocale('en-US');
  render.relocalize();
  assert.equal(summary.textContent, 'Running 2 actions… (1 done)');

  render.dispose();
  setLocale('zh-CN');
});

test('pending approval card stays visible while group list is collapsed and never duplicates when expanded', t => {
  rendererDocument(t);
  setLocale('zh-CN');
  const container = new RenderNode('main');
  const decisions = [];
  const render = messageRenderer(container, {
    copy() {},
    expand() {},
    approve: async (id, decision) => decisions.push([id, decision]),
  });

  const pendingTool = toolRow('c2', 'exec_command', 'awaiting_approval', {
    summary: 'python export.py',
    approval: {
      id: 'ap_group_0000000001',
      status: 'pending',
      kind: 'folder',
      target: 'D:\\Reports',
      reason: '需要导出报表',
      command_preview: 'python export.py',
      can_allow_session: true,
      can_allow_always: true,
    },
  });
  render([
    toolOnlyMsg('m1', toolRow('c1', 'read_file', 'completed', {summary: 'data.csv'})),
    toolOnlyMsg('m2', pendingTool),
  ]);

  const group = withClass(container, 'tool-group')[0];
  const toggle = withClass(group, 'tool-group-toggle')[0];
  const summary = withClass(group, 'tool-group-summary')[0];
  const approvals = withClass(group, 'tool-group-approvals')[0];
  const list = withClass(group, 'tool-group-list')[0];

  assert.equal(group.dataset.tone, 'awaiting');
  assert.equal(summary.textContent, '等待你确认操作（已完成 1 项）');
  assert.equal(list.hidden, true);
  assert.equal(approvals.hidden, false);
  assert.equal(withClass(container, 'tool-approval-card').length, 1);

  const cardBefore = withClass(container, 'tool-approval-card')[0];
  const buttonsBefore = [...withClass(cardBefore, 'tool-approval-actions')[0].children];

  // Expanding the list does not duplicate or recreate the approval card.
  toggle.listeners.get('click')();
  assert.equal(list.hidden, false);
  assert.equal(withClass(container, 'tool-approval-card').length, 1);
  assert.equal(withClass(container, 'tool-approval-card')[0], cardBefore);
  assert.deepEqual([...withClass(cardBefore, 'tool-approval-actions')[0].children], buttonsBefore);

  // Resolving removes the card while keeping the user's collapse/expand state.
  toggle.listeners.get('click')();
  assert.equal(list.hidden, true);
  render([
    toolOnlyMsg('m1', toolRow('c1', 'read_file', 'completed', {summary: 'data.csv'})),
    toolOnlyMsg('m2', toolRow('c2', 'exec_command', 'completed', {summary: 'python export.py'})),
  ]);
  assert.equal(approvals.hidden, true);
  assert.equal(withClass(container, 'tool-approval-card').length, 0);
  assert.equal(list.hidden, true);
  assert.equal(group.dataset.tone, 'completed');

  render.dispose();
});

test('summary handles single completed verbs, legacy aliases, unknown tools, and partial or total failures in zh/en', () => {
  setLocale('zh-CN');
  assert.equal(formatGroupSummary([toolRow('1', 'read')]), '已读取文件');
  assert.equal(formatGroupSummary([toolRow('1', 'ls')]), '已查看目录');
  assert.equal(formatGroupSummary([toolRow('1', 'apply_patch')]), '已修改文件');
  assert.equal(formatGroupSummary([toolRow('1', 'future_tool')]), '已完成 1 项操作');
  assert.equal(formatGroupSummary([toolRow('1', 'exec_command', 'failed')]), '1 项操作 · 失败');
  assert.equal(formatGroupSummary([toolRow('1', 'exec_command', 'failed', {detail: 'approval_timeout'})]), '1 项操作 · 确认超时');
  assert.equal(formatGroupSummary([
    toolRow('1', 'read_file', 'completed'),
    toolRow('2', 'write_file', 'completed'),
    toolRow('3', 'exec_command', 'failed'),
  ]), '已完成 2 项操作 · 1 项失败');
  assert.equal(formatGroupSummary([
    toolRow('1', 'exec_command', 'failed'),
    toolRow('2', 'write_file', 'cancelled'),
  ]), '共 2 项操作 · 1 项失败 · 1 项已取消');
  assert.equal(formatGroupSummary([
    toolRow('1', 'search_files', 'completed'),
    toolRow('2', 'memory_search', 'completed'),
    toolRow('3', 'progress_card', 'completed'),
    toolRow('4', 'future_tool', 'completed'),
  ]), '已完成 4 项操作（搜索 2 · 进度 1 · 其他 1）');

  setLocale('en-US');
  assert.equal(formatGroupSummary([toolRow('1', 'read_file')]), 'Read file');
  assert.equal(formatGroupSummary([toolRow('1', 'exec_command')]), 'Ran command');
  assert.equal(formatGroupSummary([toolRow('1', 'exec_command', 'failed', {detail: 'approval_timeout'})]), '1 action · Timed out');
  assert.equal(formatGroupSummary([
    toolRow('1', 'exec_command', 'completed'),
    toolRow('2', 'process_control', 'completed'),
  ]), 'Completed 2 actions (2 commands)');
  assert.equal(formatGroupSummary([
    toolRow('1', 'read_file', 'completed'),
    toolRow('2', 'exec_command', 'denied'),
  ]), '1 completed · 1 not allowed');
  assert.equal(formatGroupSummary([
    toolRow('1', 'exec_command', 'unknown'),
    toolRow('2', 'read_file', 'cancelled'),
  ]), '2 actions · 1 cancelled · 1 needs check');

  setLocale('zh-CN');
});

test('prepending older tool-only messages on pagination inherits user expanded state and preserves progress steps', t => {
  rendererDocument(t);
  setLocale('zh-CN');
  const container = new RenderNode('main');
  const render = messageRenderer(container, {copy() {}, expand() {}});

  const prog = toolRow('c2', 'progress_card', 'completed', {
    progress: [{step: '收集文件', status: 'completed'}, {step: '写入摘要', status: 'in_progress'}],
  });
  render([toolOnlyMsg('m2', prog)]);
  const firstToggle = withClass(container, 'tool-group-toggle')[0];
  firstToggle.listeners.get('click')();
  assert.equal(withClass(container, 'tool-group')[0].dataset.expanded, 'true');

  // Prepend older tool-only message m1 directly before m2: merged group key changes c2 -> c1, expanded stays true.
  render([toolOnlyMsg('m1', toolRow('c1', 'list_dir', 'completed')), toolOnlyMsg('m2', prog)]);
  const merged = withClass(container, 'tool-group')[0];
  assert.equal(merged.dataset.groupId, 'c1');
  assert.equal(merged.dataset.expanded, 'true');
  assert.equal(withClass(merged, 'tool-group-list')[0].hidden, false);
  assert.match(withClass(merged, 'tool-group-list')[0].textContent, /收集文件.*已完成.*写入摘要.*进行中/s);

  // Switching conversation clears expanded state; reopening starts collapsed.
  render([]);
  render([toolOnlyMsg('m1', toolRow('c1', 'list_dir', 'completed')), toolOnlyMsg('m2', prog)]);
  assert.equal(withClass(container, 'tool-group')[0].dataset.expanded, 'false');

  render.dispose();
});

test('platform tool groups use localized labels and expected categories', () => {
  setLocale('zh-CN');
  assert.match(formatGroupSummary([toolRow('1','coding_worker_create','started')]), /正在创建编程协作者/);
  assert.match(formatGroupSummary([toolRow('2','local_command_run')]), /已启动本机命令/);
  const items = ['local_commands_list','coding_harnesses_list','coding_workers_list','nodes_list',
    'local_command_run','local_command_run_status','coding_worker_create','coding_worker_send',
    'coding_worker_wait','node_chat_send'].map((tool,i) => toolRow(String(i),tool));
  assert.match(formatGroupSummary(items), /查看 4.*命令 6/);
  assert.match(formatGroupSummary([toolRow('3','node_chat_send')]), /已给节点发消息/);
  setLocale('en-US');
  assert.match(formatGroupSummary(items), /4.*6/);
  assert.match(formatGroupSummary([toolRow('2','local_command_run')]), /Started local command/);
});
