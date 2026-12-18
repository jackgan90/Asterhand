import test from 'node:test';
import assert from 'node:assert/strict';
import {harness, target, A, B, flush} from './chat-ui-fixture.mjs';

const remote = {node_id:'other-device-000001', role_id:'default'};
const ticket = {
  target, kind:'command',
  conversation_id:B, turn_id:'turn-00000000003', operation_id:'operation-000003',
  approval_id:'approval-00000003', source_node_id:remote.node_id, tool:'exec_command',
};

test('a turn starting after the panel went idle wakes the activity poll and displays approval', async () => {
  const h = panel();
  try {
    await h.open();
    const turn = {id:'turn-00000000002', operation_id:'operation-000002',
      conversation_id:A, delivery:'accepted', run:'running', persistence:'pending'};
    h.queueState.active = turn;
    h.setRunning(true);
    h.override('history', () => ({turn}));
    h.override('reconcile', () => ({turn, activities:{items:[{
      id:'pending-tool-call', tool:'exec_command', turn_id:turn.id, state:'awaiting_approval', sequence:1,
      approval:{id:ticket.approval_id, kind:'command', status:'pending'},
    }], next:1}}));
    h.bridge.emit({kind:'chat_changed',conversation_id:A});
    await h.resultTick(100);
    await h.tick();
    assert.equal(h.requests.some(r => r.action === 'reconcile' && r.operation_id === turn.operation_id), true);
    const pending = node => node.dataset.approvalId === ticket.approval_id || node.children.some(pending);
    assert.equal(pending(h.elements.get('chat-messages')), true);
  } finally { h.close(); }
});

function panel() {
  const h = harness(true, (elements, Node) => {
    for (const key of ['chat-approvals-button', 'chat-approvals', 'chat-remote-approvals']) {
      const el = new Node();
      el.hidden = true;
      elements.set(key, el);
    }
  });
  h.setRunning(false);
  h.override('hello', () => ({nodes:[target, remote]}));
  return h;
}

const historyReads = h => h.requests.filter(r => r.action === 'history').length;

test('visible idle chat follows another editor, coalesces hints and keeps drafts', async () => {
  const h = panel();
  try {
    await h.open();
    const before = historyReads(h);
    h.setDraft('still writing');
    h.bridge.emit({kind:'chat_changed', conversation_id:B});
    await h.resultTick(100);
    assert.equal(historyReads(h), before);
    h.bridge.emit({kind:'chat_changed', conversation_id:A});
    h.bridge.emit({kind:'chat_changed', conversation_id:A});
    await h.resultTick(100);
    assert.equal(historyReads(h), before + 1);
    assert.equal(h.editor.snapshot().text, 'still writing');
    h.bridge.emit({kind:'visibility',visible:false});
    h.bridge.emit({kind:'chat_changed',conversation_id:A});
    await flush();
    assert.equal(historyReads(h), before + 1);
  } finally { h.close(); }
});

test('idle peer changes wake history through existing result reads, without empty history polls', async () => {
  const h = panel();
  try {
    h.hold('hello');
    h.override('peer_hello', () => ({target:remote}));
    let revision = 'v1';
    h.override('history', () => ({target:remote, conversation_version:revision}));
    h.override('results', () => ({target:remote, results:{items:[],next:0,conversation_version:revision}}));
    await h.open();
    h.reply('hello', {}, {selected_node_id:remote.node_id});
    await flush();
    assert.equal(h.panel.liveTarget().remote, true);
    const before = historyReads(h);
    await h.resultTick();
    await h.resultTick(2000);
    assert.equal(historyReads(h), before);
    revision = 'v2';
    await h.resultTick(5000);
    assert.equal(historyReads(h), before + 1);
    await h.resultTick(5000);
    assert.equal(historyReads(h), before + 1);
    h.bridge.emit({kind:'visibility', visible:false});
    revision = 'v3';
    h.bridge.emit({kind:'visibility', visible:true});
    await h.resultTick(0);
    assert.equal(historyReads(h), before + 2);
  } finally { h.close(); }
});

test('local inbox remains local on a remote target, opens a ticket without joining or auto-approving', async () => {
  const h = panel();
  try {
    h.hold('hello');
    h.override('peer_hello', req => ({target:req.target}));
    h.override('pending_approvals', () => ({pending_approvals:[ticket]}));
    await h.open();
    h.reply('hello', {}, {selected_node_id:remote.node_id});
    await flush();
    assert.equal(h.panel.liveTarget().remote, true);
    await h.resultTick(180);
    const button = h.elements.get('chat-approvals-button');
    assert.equal(button.hidden, false);
    assert.deepEqual(h.requests.find(r => r.action === 'pending_approvals').target, {node_id: target.node_id, role_id: ''});
    await button.fire('click');
    const list = h.elements.get('chat-approvals');
    assert.equal(list.hidden, false);
    assert.equal(list.children.length, 1);
    await list.children[0].fire('click');
    await flush();
    assert.equal(h.panel.liveTarget().remote, false);
    assert.equal(h.panel.liveTarget().conversation_id, B);
    assert.equal(h.requests.some(r => r.action === 'approve_tool' || r.join_shared), false);
  } finally { h.close(); }
});

test('tray action checks current tickets before jumping, protecting unsent text', async () => {
  const h = panel();
  try {
    let pending = [ticket];
    h.override('pending_approvals', () => ({pending_approvals:pending}));
    await h.open();
    h.setDraft('keep this');
    h.bridge.emit({kind:'review_approvals'});
    await flush();
    assert.equal(h.panel.liveTarget().conversation_id, B);
    assert.equal(h.editor.snapshot().text, '');
    pending = [{...ticket, source_node_id:'', conversation_id:A, approval_id:'approval-00000004'}];
    h.bridge.emit({kind:'review_approvals'});
    await flush();
    assert.equal(h.panel.liveTarget().conversation_id, A);
    assert.equal(h.editor.snapshot().text, 'keep this');
    pending = [];
    h.bridge.emit({kind:'review_approvals'});
    await flush();
    assert.equal(h.panel.liveTarget().conversation_id, A);
    assertNoApprovals(h);
    assert.equal(h.editor.snapshot().text, 'keep this');
  } finally { h.close(); }
});

function assertNoApprovals(h) {
  const button = h.elements.get('chat-approvals-button');
  const list = h.elements.get('chat-approvals');
  assert.equal(button.hidden, true);
  assert.equal(button.textContent, '');
  assert.equal(button.attributes['aria-expanded'], 'false');
  assert.equal(list.hidden, true);
  assert.equal(list.children.length, 0);
}

test('an open approval list closes at zero and stays closed when new tickets arrive', async () => {
  const h = panel();
  try {
    let pending = [ticket, {...ticket, target:remote, approval_id:'approval-00000004'}];
    h.override('pending_approvals', () => ({pending_approvals:pending}));
    await h.open();
    h.bridge.emit({kind:'review_approvals'});
    await flush();
    const list = h.elements.get('chat-approvals');
    const button = h.elements.get('chat-approvals-button');
    assert.equal(list.hidden, false);
    assert.equal(list.children.length, 2);
    assert.equal(button.attributes['aria-expanded'], 'true');
    pending = [ticket];
    await h.resultTick(2500);
    assert.equal(list.children.length, 1);
    assert.equal(h.panel.liveTarget().conversation_id, A);
    pending = [];
    await h.resultTick(2500);
    assertNoApprovals(h);
    pending = [ticket];
    h.bridge.emit({kind:'chat_changed'});
    await h.resultTick(100);
    assert.equal(button.hidden, false);
    assert.equal(list.hidden, true);
    h.bridge.emit({kind:'visibility',visible:false});
    pending = [];
    h.bridge.emit({kind:'visibility',visible:true});
    assertNoApprovals(h);
    await h.resultTick(180);
    assertNoApprovals(h);
  } finally { h.close(); }
});

test('a failed tray read shows retry feedback without a zero count and closes on an empty reply', async () => {
  const h = panel();
  try {
    let offline = true;
    h.override('pending_approvals', () => offline ? {error:{code:'unavailable'}} : {});
    await h.open();
    h.bridge.emit({kind:'review_approvals'});
    await flush();
    const list = h.elements.get('chat-approvals');
    assert.equal(h.elements.get('chat-approvals-button').hidden, true);
    assert.equal(list.hidden, false);
    assert.equal(list.children.length, 1);
    assert.equal(list.children[0].tagName, 'span');
    offline = false;
    await h.resultTick(2500);
    assertNoApprovals(h);
    assert.equal(h.panel.liveTarget().conversation_id, A);
  } finally { h.close(); }
});

test('hidden window ignores a late ticket snapshot until a fresh read on show', async () => {
  const h = panel();
  try {
    await h.open();
    h.hold('pending_approvals');
    h.bridge.emit({kind:'review_approvals'});
    h.bridge.emit({kind:'visibility',visible:false});
    h.reply('pending_approvals', {pending_approvals:[ticket]});
    await flush();
    assert.equal(h.panel.liveTarget().conversation_id, A);
    h.bridge.emit({kind:'visibility',visible:true});
    const refresh = h.resultTick(180);
    h.reply('pending_approvals', {pending_approvals:[]});
    await refresh;
    await flush();
    assert.equal(h.panel.liveTarget().conversation_id, A);
    assert.equal(h.requests.some(r => r.action === 'approve_tool'), false);
  } finally { h.close(); }
});

test('remote approval requests details only in the opened conversation and sends one decision for the named operation', async () => {
  const h = panel();
  try {
    const remoteTicket = {...ticket, target:remote, source_node_id:target.node_id};
    let pending = [remoteTicket];
    h.override('pending_approvals', () => ({pending_approvals:pending}));
    h.override('peer_hello', req => ({target:req.target}));
    h.override('approval_details', req => ({target:req.target, pending_approvals:[{...remoteTicket, details:{
      id:ticket.approval_id, kind:'command', status:'pending', command_preview:'run fixture', reason:'Inspect folder',
      can_allow_session:true, can_allow_always:true,
    }}]}));
    h.override('approve_tool', req => { pending = []; return {target:req.target}; });
    await h.open();
    await h.resultTick(180);
    assert.equal(h.requests.some(req => req.action === 'approval_details'), false);
    await h.elements.get('chat-approvals-button').fire('click');
    const list = h.elements.get('chat-approvals');
    await list.children[0].fire('click');
    await flush();
    assert.equal(h.panel.liveTarget().remote, true);
    assert.equal(h.panel.liveTarget().conversation_id, B);
    await h.resultTick(180);
    const host = h.elements.get('chat-remote-approvals');
    assert.equal(host.hidden, false);
    assert.match(host.textContent, /run fixture/);
    const actions = host.children[0].children.find(el => el.className === 'tool-approval-actions');
    assert.deepEqual(actions.children.map(el => el.dataset.decision), ['allow_once','deny']);
    const deny = actions.children[1];
    await Promise.all([deny.fire('click'), deny.fire('click')]);
    await flush();
    const calls = h.requests.filter(req => req.action === 'approve_tool');
    assert.deepEqual(calls,[{action:'approve_tool', target:remote, conversation_id:B, approval_id:ticket.approval_id,
      operation_id:ticket.operation_id, decision:'deny'}]);
    assert.equal(host.hidden, true);
    assert.equal(host.textContent, '');
  } finally { h.close(); }
});

test('an approval response arriving after the desktop is hidden cannot recreate the card', async () => {
  const h = panel();
  try {
    const item = {...ticket, target:remote, source_node_id:target.node_id};
    h.override('pending_approvals', () => ({pending_approvals:[item]}));
    h.override('peer_hello', req => ({target:req.target}));
    h.hold('approval_details');
    await h.open();
    h.bridge.emit({kind:'review_approvals'});
    await flush();
    const loading = h.resultTick(180);
    await flush();
    h.bridge.emit({kind:'visibility', visible:false});
    h.reply('approval_details', {target:remote, pending_approvals:[{...item, details:{
      id:item.approval_id, status:'pending', command_preview:'fixture',
    }}]});
    await loading;
    const host = h.elements.get('chat-remote-approvals');
    assert.equal(host.hidden, true);
    assert.equal(host.textContent, '');
    assert.equal(h.requests.some(req => req.action === 'approve_tool'), false);
  } finally { h.close(); }
});
