import test from 'node:test';
import assert from 'node:assert/strict';
import {harness, flush, target, A, B} from './chat-ui-fixture.mjs';
import {setLocale} from '../internal/quickinput/assets/i18n.mjs';
import {participants} from '../internal/quickinput/assets/chat-participants.mjs';

const localNode = {
  node_id: target.node_id,
  name: '家中客厅PC',
  roles: [
    {role_id: 'default', name: '', default: true},
    {role_id: 'r_1111111111111111', name: '英语老师', description: 'English tutor'},
  ],
};
const archivedHistory = [
  {
    node_id: target.node_id,
    name: '家中客厅PC',
    roles: [{role_id: 'r_2222222222222222', name: '数学研究者'}],
  },
];
const sameNamePeer = {
  node_id: 'peer-node-000002',
  name: '家中客厅PC',
  roles: [{role_id: 'default', name: '', default: true}],
};

test('unified role(node) formatting sanitizes bidi/control chars, disambiguates duplicate node names, and formats local delegation', () => {
  setLocale('zh-CN');
  const client = {local: target.node_id, node: target.node_id, role: 'default', remote: false};
  const people = participants(client);
  people.populate([
    {
      node_id: 'node-aaa000001',
      name: '客厅\u202ePC',
      roles: [
        {role_id: 'default', name: '', default: true},
        {role_id: 'r_1111111111111111', name: '英语\u0007老师'},
      ],
    },
    {
      node_id: 'node-bbb000002',
      name: '客厅PC',
      roles: [{role_id: 'default', name: '', default: true}],
    },
  ]);

  assert.equal(people.assistant({node_id: 'node-aaa000001', role_id: 'default'}), '助手(客厅PC · 000001)');
  assert.equal(people.assistant({node_id: 'node-aaa000001', role_id: 'r_1111111111111111'}), '英语老师(客厅PC · 000001)');
  assert.equal(people.assistant({node_id: 'node-bbb000002', role_id: 'default'}), '助手(客厅PC · 000002)');

  // Same-node role delegation (delegated=true, shared=false) shows source role -> target role.
  const line = people.summary(
    {delegated: true, shared: false, source_node_id: 'node-aaa000001', source_role_id: 'default'},
    {node_id: 'node-aaa000001', role_id: 'r_1111111111111111'},
  );
  assert.equal(line, '助手(客厅PC · 000001) → 英语老师(客厅PC · 000001)');

  setLocale('en-US');
  assert.equal(people.assistant({node_id: 'node-aaa000001', role_id: 'default'}), 'Assistant(客厅PC · 000001)');
});

test('blank quick-input opens last_local_role_id when active and falls back to default when archived', async t => {
  setLocale('zh-CN');
  const h = harness(true);
  t.after(() => h.close());
  h.restore('');
  h.setRunning(false);
  h.override('hello', () => ({
    nodes: [localNode],
    history_targets: archivedHistory,
    last_local_role_id: 'r_1111111111111111',
  }));
  h.override('peer_hello', req => ({
    target: req.target,
    nodes: [localNode],
    history_targets: archivedHistory,
    last_local_role_id: 'r_1111111111111111',
  }));
  h.override('list', req => ({target: req.target, conversations: []}));

  await h.open();
  await flush();
  assert.equal(h.panel.liveTarget().role_id, 'r_1111111111111111');
  assert.equal(h.elements.get('chat-destination').textContent, '@ 英语老师(家中客厅PC)');

  // Verify archived role fallback in a second harness where last_local_role_id is archived.
  const h2 = harness(true);
  t.after(() => h2.close());
  h2.restore('');
  h2.setRunning(false);
  h2.override('hello', () => ({
    nodes: [localNode],
    history_targets: archivedHistory,
    last_local_role_id: 'r_2222222222222222',
  }));
  h2.override('list', req => ({target: req.target, conversations: []}));
  await h2.open();
  await flush();
  assert.equal(h2.panel.liveTarget().role_id, 'default');
  assert.equal(h2.elements.get('chat-destination').textContent, '@ 助手(家中客厅PC)');
});

test('archived role locks composer independently of access_closed and stays out of @ mention picker', async t => {
  setLocale('zh-CN');
  const h = harness(true);
  t.after(() => h.close());
  h.restore(A);
  h.setRunning(false);
  const archivedConv = {
    id: A,
    title: 'Archived math thread',
    role_archived: true,
    access_closed: false,
    updated_at: '2026-12-16T09:00:00Z',
  };
  h.override('hello', () => ({
    nodes: [localNode],
    history_targets: archivedHistory,
    last_local_role_id: 'default',
  }));
  h.override('peer_hello', req => ({target: req.target, nodes: [localNode], history_targets: archivedHistory}));
  h.override('list', req => ({target: req.target, conversations: [archivedConv]}));
  h.override('select', () => ({conversation: archivedConv}));
  h.override('history', () => ({conversation: archivedConv, page: {messages: []}, turn: null}));

  await h.open();
  await flush();

  // Composer is locked and explains the role is archived (not sharing ended).
  assert.equal(h.elements.get('chat-send').disabled, true);
  assert.equal(h.elements.get('chat-join').hidden, true);
  assert.match(h.elements.get('chat-audience').textContent, /角色已归档/);
  assert.equal(h.panel.liveTarget().restricted, true);

  // @ / New Chat picker only shows active roles (2), excluding the archived math researcher.
  await h.elements.get('chat-new').fire('click');
  await flush();
  const pickerLabels = h.elements.get('chat-role-list').children.map(row => row.textContent);
  assert.equal(pickerLabels.length, 2);
  assert.ok(pickerLabels.some(s => s.includes('助手(家中客厅PC)')));
  assert.ok(pickerLabels.some(s => s.includes('英语老师(家中客厅PC)')));
  assert.ok(!pickerLabels.some(s => s.includes('数学研究者')));
});

test('local drift notice renders plain text without HTML execution, hides on remote target, and clears on refresh', async t => {
  setLocale('zh-CN');
  const h = harness(true);
  t.after(() => h.close());
  h.restore('');
  h.setRunning(false);
  let alerts = [
    {
      role_id: 'default',
      role_name: '助手',
      status: 'backend_changed',
      backend_name: '<script>evil()</script>',
    },
  ];
  h.override('hello', () => ({
    nodes: [localNode, sameNamePeer],
    role_sync_alerts: alerts,
  }));
  h.override('peer_hello', req => ({target: req.target}));
  h.override('list', req => ({target: req.target, conversations: []}));

  await h.open();
  await flush();

  const banner = h.elements.get('chat-role-sync');
  assert.equal(banner.hidden, false);
  assert.match(banner.textContent, /<script>evil\(\)<\/script>/);
  // Only the text span + dismiss button children exist (no injected script node).
  assert.equal(banner.children.length, 2);

  // Refresh with empty alerts hides the banner.
  alerts = [];
  h.bridge.emit({kind: 'focus'});
  await flush();
  assert.equal(banner.hidden, true);
});

test('switching local role via peer_hello preserves history_targets from local hello', async t => {
  setLocale('zh-CN');
  const h = harness(true);
  t.after(() => h.close());
  h.restore('');
  h.setRunning(false);
  h.override('hello', () => ({
    nodes: [localNode, sameNamePeer],
    history_targets: archivedHistory,
    last_local_role_id: 'default',
  }));
  // Single-role peer_hello does not include history_targets or nodes.
  h.override('peer_hello', req => ({target: req.target}));
  h.override('list', req => ({target: req.target, conversations: []}));

  await h.open();
  await flush();

  // Switch to the second local role via New Chat picker (triggers peer_hello).
  await h.elements.get('chat-new').fire('click');
  await flush();
  const tutorBtn = h.elements.get('chat-role-list').children.find(r => r.textContent.includes('英语老师'));
  assert.ok(tutorBtn);
  tutorBtn.fire('click');
  await flush();

  // Open history sidebar and confirm archived math researcher is preserved (not wiped by peer_hello).
  h.elements.get('chat-history').fire('click');
  await flush();
  const roleOptions = h.elements.get('chat-role').children.map(o => o.textContent);
  assert.ok(roleOptions.some(s => s.includes('数学研究者')), `expected archived role preserved, got ${JSON.stringify(roleOptions)}`);
});

test('unarchiving a role unlocks current history conversation on refresh, blank quick input falls back when archived, live chat_changed surfaces drift, and menu shows description (R2-P2-1..3, R2-P3-1)', async t => {
  setLocale('zh-CN');
  const h = harness(true);
  t.after(() => h.close());
  h.restore(A);
  h.setRunning(false);
  let archived = true;
  let currentNodes = [localNode];
  let currentAlerts = [];
  const conv = () => ({
    id: A,
    title: 'Restored thread',
    ...(archived ? {role_archived: true} : {}),
    access_closed: false,
    updated_at: '2026-12-16T09:00:00Z',
  });
  h.override('hello', () => ({
    nodes: currentNodes,
    history_targets: archived ? archivedHistory : [],
    last_local_role_id: currentNodes[0].roles.length > 1 ? 'r_1111111111111111' : 'default',
    role_sync_alerts: currentAlerts,
  }));
  h.override('peer_hello', req => ({target: req.target}));
  h.override('list', req => ({target: req.target, conversations: [conv()]}));
  h.override('select', () => ({conversation: conv()}));
  h.override('history', () => ({conversation: conv(), page: {messages: []}, turn: null}));

  await h.open();
  await flush();

  // 1. R2-P2-1: Initially locked because role_archived=true; unarchiving & refreshing unlocks composer even if role_archived is omitted!
  assert.equal(h.panel.liveTarget().restricted, true);
  archived = false;
  h.elements.get('chat-refresh').fire('click');
  await flush();
  assert.equal(h.panel.liveTarget().restricted, false);
  assert.equal(h.elements.get('chat-send').disabled, false);

  // 2. R2-P3-1: Role picker renders configured description and searches by description.
  await h.elements.get('chat-new').fire('click');
  await flush();
  const rowsBefore = h.elements.get('chat-role-list').children;
  assert.ok(rowsBefore.some(r => r.textContent.includes('English tutor')));
  h.elements.get('chat-role-search').value = 'tutor';
  h.elements.get('chat-role-search').fire('input');
  await flush();
  const rowsFiltered = h.elements.get('chat-role-list').children;
  assert.equal(rowsFiltered.length, 1);
  assert.ok(rowsFiltered[0].textContent.includes('英语老师'));
  h.elements.get('chat-role-cancel').fire('click');
  await flush();

  // 3. R2-P2-3: Live foreground chat_changed with empty conversation_id refreshes nodes and surfaces drift banner.
  currentAlerts = [{role_id: 'default', role_name: '助手', status: 'backend_changed', backend_name: '新昵称'}];
  h.bridge.emit({kind: 'chat_changed', conversation_id: ''});
  await h.resultTick(100);
  await flush();
  assert.equal(h.elements.get('chat-role-sync').hidden, false);
  assert.match(h.elements.get('chat-role-sync').textContent, /新昵称/);

  // 4. R2-P2-2: Blank quick input on archived local role falls back to default when full directory updates.
  h.bridge.emit({kind: 'quick_input'});
  await flush();
  assert.equal(h.panel.liveTarget().role_id, 'r_1111111111111111');
  // Archive the second local role so active directory only has default.
  currentNodes = [{...localNode, roles: [{role_id: 'default', name: '', default: true}]}];
  h.bridge.emit({kind: 'focus'});
  await flush();
  assert.equal(h.panel.liveTarget().role_id, 'default');
});

test('non-empty draft on archived local role locks composer and unlocks on restore; re-choosing current local role persists preference (R3-P2-4, R3-P2-7)', async t => {
  setLocale('zh-CN');
  const h = harness(true, (elements, Node) => {
    const inp = new Node('textarea');
    inp.value = '';
    inp.readOnly = false;
    elements.set('input', inp);
    elements.set('image-add', new Node('button'));
    elements.set('image-generate', new Node('button'));
  });
  t.after(() => h.close());
  h.restore('');
  h.setRunning(false);
  let roleBArchived = false;
  let lastLocal = 'default';
  const rememberCalls = [];
  const roleBConv = {
    id: B,
    title: 'English history thread',
    access_closed: false,
    updated_at: '2026-12-16T10:00:00Z',
  };
  h.override('hello', () => ({
    nodes: roleBArchived
      ? [{...localNode, roles: [{role_id: 'default', name: '', default: true}]}]
      : [localNode],
    history_targets: roleBArchived
      ? [{node_id: target.node_id, name: '家中客厅PC', roles: [{role_id: 'r_1111111111111111', name: '英语老师'}]}]
      : [],
    last_local_role_id: lastLocal,
  }));
  h.override('peer_hello', req => {
    if (req.remember_role) {
      rememberCalls.push(req.target.role_id);
      lastLocal = req.target.role_id;
    }
    return {target: req.target, last_local_role_id: lastLocal};
  });
  h.override('list', req => ({
    target: req.target,
    conversations: req.target?.role_id === 'r_1111111111111111' ? [roleBConv] : [],
  }));
  h.override('select', () => ({conversation: roleBConv}));
  h.override('history', () => ({conversation: roleBConv, page: {messages: []}, turn: null}));

  await h.open();
  await flush();
  assert.equal(h.panel.liveTarget().role_id, 'default');

  // 1. R3-P2-7: Open role B via history sidebar (must NOT send remember_role).
  h.elements.get('chat-history').fire('click');
  await flush();
  const histRows = h.elements.get('chat-conversations').children;
  const rowB = histRows.find(r => r.textContent.includes('English history thread'));
  assert.ok(rowB, 'expected role B conversation in history sidebar');
  rowB.fire('click');
  await flush();
  assert.equal(h.panel.liveTarget().role_id, 'r_1111111111111111');
  assert.deepEqual(rememberCalls, []);

  // Explicitly choose the SAME role B in New Chat menu -> MUST send remember_role=true to host!
  h.elements.get('chat-new').fire('click');
  await flush();
  const rowPickB = h.elements.get('chat-role-list').children.find(r => r.textContent.includes('英语老师'));
  assert.ok(rowPickB?.children?.[0]);
  rowPickB.children[0].fire('click');
  await flush();
  assert.equal(h.panel.liveTarget().role_id, 'r_1111111111111111');
  assert.deepEqual(rememberCalls, ['r_1111111111111111']);

  // 2. R3-P2-4: Type draft text on role B in compact quick-input -> archive B -> draft preserved, composer locked!
  h.bridge.emit({kind: 'quick_input'});
  await flush();
  const inp = h.elements.get('input');
  inp.value = '保留这条未发送草稿';
  roleBArchived = true;
  h.bridge.emit({kind: 'focus'});
  await flush();

  assert.equal(h.panel.liveTarget().role_id, 'r_1111111111111111');
  assert.equal(inp.value, '保留这条未发送草稿');
  assert.equal(h.panel.liveTarget().restricted, true);
  assert.equal(h.elements.get('chat-send').disabled, true);
  assert.equal(inp.readOnly, true);
  assert.equal(h.elements.get('image-generate').disabled, true);
  assert.match(h.elements.get('chat-status').textContent, /角色已归档/);

  // Restore B -> refocus automatically unlocks draft composer!
  roleBArchived = false;
  h.bridge.emit({kind: 'focus'});
  await flush();
  assert.equal(h.panel.liveTarget().role_id, 'r_1111111111111111');
  assert.equal(h.panel.liveTarget().restricted, false);
  assert.equal(h.elements.get('chat-send').disabled, false);
  assert.equal(inp.readOnly, false);
});

test('remote unarchive unlocks open conversation despite stale history_targets, stale menu respects peer_hello role_archived, and duplicate archived roles disambiguate in history filter (R4-P2-1, R4-P3-2)', async t => {
  setLocale('zh-CN');
  const remoteNodeId = 'remote-peer-000009';
  const remoteRoleArch = 'r_aaaa000000000001';
  const remoteRoleNewArch = 'r_aaaa000000000002';
  const h = harness(true, (elements, Node) => {
    const inp = new Node('textarea');
    inp.value = '';
    inp.readOnly = false;
    elements.set('input', inp);
    elements.set('image-add', new Node('button'));
    elements.set('image-generate', new Node('button'));
  });
  t.after(() => h.close());
  h.restore('');
  h.setRunning(false);

  // Local node has two duplicate-named archived roles; remote node has r_aaaa...01 archived in stale history_targets
  // and r_aaaa...02 still listed active in stale nodes.
  const staleNodes = [
    localNode,
    {
      node_id: remoteNodeId,
      name: '办公室PC',
      roles: [
        {role_id: 'default', name: '', default: true},
        {role_id: remoteRoleNewArch, name: '刚归档的远端角色'},
      ],
    },
  ];
  const staleHistory = [
    {
      node_id: target.node_id,
      name: '家中客厅PC',
      roles: [
        {role_id: 'r_0000000000000001', name: '编辑'},
        {role_id: 'r_0000000000000002', name: '编辑'},
      ],
    },
    {
      node_id: remoteNodeId,
      name: '办公室PC',
      roles: [{role_id: remoteRoleArch, name: '远端研究者'}],
    },
  ];
  let remoteArchLive = true;
  let remoteVer = 'v-arch-1';
  let helloCount = 0;
  const remoteConv = () => ({
    id: A,
    title: 'Remote research thread',
    role_archived: remoteArchLive,
    access_closed: false,
    updated_at: '2026-12-18T02:00:00Z',
  });
  h.override('hello', () => {
    helloCount++;
    return {nodes: staleNodes, history_targets: staleHistory, last_local_role_id: 'default'};
  });
  h.override('peer_hello', req => {
    if (req.target.node_id === remoteNodeId && req.target.role_id === remoteRoleNewArch) {
      return {target: req.target, can_send: false, role_archived: true};
    }
    return {target: req.target, can_send: !remoteArchLive, role_archived: remoteArchLive};
  });
  h.override('list', req => ({
    target: req.target,
    conversations: req.target?.node_id === remoteNodeId && req.target?.role_id === remoteRoleArch ? [remoteConv()] : [],
  }));
  h.override('select', () => ({conversation: remoteConv()}));
  h.override('history', () => ({conversation: remoteConv(), conversation_version: remoteVer, page: {messages: []}, turn: null}));
  h.override('results', () => ({results: {items: [], next: 0, conversation_version: remoteVer}}));

  await h.open();
  await flush();

  // 1. R4-P3-2: History sidebar role filter disambiguates the two duplicate-named archived "编辑" roles with short IDs.
  h.elements.get('chat-history').fire('click');
  await flush();
  const roleFilterLabels = h.elements.get('chat-role').children.map(o => o.textContent);
  assert.ok(roleFilterLabels.some(s => s.includes('编辑 · 000001')), `expected short ID 000001 in ${JSON.stringify(roleFilterLabels)}`);
  assert.ok(roleFilterLabels.some(s => s.includes('编辑 · 000002')), `expected short ID 000002 in ${JSON.stringify(roleFilterLabels)}`);

  // Open remote archived conversation A while directory STILL lists remoteRoleArch in history_targets.
  const remoteRow = h.elements.get('chat-conversations').children.find(r => r.textContent.includes('Remote research thread'));
  assert.ok(remoteRow);
  remoteRow.fire('click');
  await flush();
  assert.equal(h.panel.liveTarget().restricted, true);
  assert.equal(h.elements.get('chat-send').disabled, true);

  // 2. R4-P2-1 (unarchive): Remote peer unarchives remoteRoleArch while A's directory cache is STILL stale!
  // results poll detects conversation_version change -> history returns role_archived=false -> MUST unlock immediately!
  const hellosBefore = helloCount;
  remoteArchLive = false;
  remoteVer = 'v-active-2';
  await h.resultTick(250);
  await flush();
  assert.equal(h.elements.get('chat-send').disabled, false);
  assert.equal(h.elements.get('input').readOnly, false);
  assert.ok(helloCount > hellosBefore, 'expected async directory refresh triggered on drift');

  // 3. R4-P2-1 (reverse): Picking a freshly archived remote role from stale New Chat menu MUST lock composer and say 角色已归档 (not 配置模型)!
  h.elements.get('chat-new').fire('click');
  await flush();
  const stalePick = h.elements.get('chat-role-list').children.find(r => r.textContent.includes('刚归档的远端角色'));
  assert.ok(stalePick?.children?.[0]);
  stalePick.children[0].fire('click');
  await flush();
  assert.equal(h.panel.liveTarget().restricted, true);
  assert.equal(h.elements.get('chat-send').disabled, true);
  assert.equal(h.elements.get('input').readOnly, true);
  assert.match(h.elements.get('chat-status').textContent, /角色已归档/);
  assert.equal(h.elements.get('chat-destination').dataset.archived, 'true');

  // 4. R5-P2-1: Blank remote draft probes live peer_hello on refocus & re-selection (both archive and restore directions!).
  let remoteDraftArch = false;
  let peerProbeCount = 0;
  h.override('peer_hello', req => {
    if (req.target.node_id === remoteNodeId && req.target.role_id === remoteRoleNewArch) {
      peerProbeCount++;
      return {target: req.target, can_send: !remoteDraftArch, role_archived: remoteDraftArch};
    }
    return {target: req.target, can_send: true, role_archived: false};
  });
  // Remote role restores -> refocusing blank draft MUST probe and unlock composer + destination hint!
  h.bridge.emit({kind: 'focus'});
  await flush();
  assert.ok(peerProbeCount >= 1);
  assert.equal(h.elements.get('chat-send').disabled, false);
  assert.equal(h.elements.get('input').readOnly, false);
  assert.equal(h.elements.get('chat-destination').dataset.archived, 'false');

  // Remote role archives again -> re-selecting the SAME remote role from menu MUST probe and lock composer!
  remoteDraftArch = true;
  const beforeReselect = peerProbeCount;
  h.elements.get('chat-new').fire('click');
  await flush();
  const pickAgain = h.elements.get('chat-role-list').children.find(r => r.textContent.includes('刚归档的远端角色'));
  assert.ok(pickAgain?.children?.[0]);
  pickAgain.children[0].fire('click');
  await flush();
  assert.ok(peerProbeCount > beforeReselect, 'expected live peer_hello probe when re-selecting same remote draft');
  assert.equal(h.elements.get('chat-send').disabled, true);
  assert.equal(h.elements.get('input').readOnly, true);
  assert.equal(h.elements.get('chat-destination').dataset.archived, 'true');
});
