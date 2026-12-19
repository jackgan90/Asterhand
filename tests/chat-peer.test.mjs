import test from 'node:test';
import assert from 'node:assert/strict';
import {harness, target, flush, A} from './chat-ui-fixture.mjs';
import {conversationClient} from '../internal/quickinput/assets/chat-client.mjs';
import {setLocale} from '../internal/quickinput/assets/i18n.mjs';

const remote = {node_id:'remote-node-012345678',role_id:'default'};

async function openPeerHistory(h, messages) {
  setLocale('zh-CN');
  h.hold('hello');
  h.override('peer_hello', () => ({target:remote}));
  h.override('history', () => ({target:remote, page:{messages}}));
  await h.open();
  h.reply('hello', {nodes:[target, remote]}, {selected_node_id:remote.node_id});
  await flush();
  assert.equal(h.panel.liveTarget().remote, true);
  assert.equal(h.panel.liveTarget().conversation_id, A);
  return h.elements.get('chat-messages');
}

function findClass(root, name) {
  if (root.className === name) return root;
  for (const child of root.children) {
    const match = findClass(child, name);
    if (match) return match;
  }
}

test('peer history folds four assistant messages into one expandable group of nine web calls', async () => {
  const h = harness(true);
  try {
    h.setRunning(false);
    let count = 0;
    const calls = [2, 2, 3, 2].map((size, index) => ({
      id:'batch-' + index, role:'assistant',
      blocks:Array.from({length:size}, () => ({type:'tool', tool:{
        id:'call-' + (++count), tool:index === 0 ? 'web_search' : 'web_fetch',
        state:count === 4 ? 'failed' : 'completed', summary:index === 0 ? 'news' : 'news.example',
      }})),
    }));
    const container = await openPeerHistory(h, [
      {id:'prompt', role:'user', blocks:[{type:'text', text:'news'}]},
      ...calls,
      {id:'answer', role:'assistant', blocks:[{type:'text', text:'headlines'}]},
    ]);
    assert.equal(container.children.length, 3);
    const group = container.children[1];
    assert.equal(findClass(group, 'tool-group-summary').textContent, '已完成 8 项操作 · 1 项失败');
    const toggle = findClass(group, 'tool-group-toggle');
    const list = findClass(group, 'tool-group-list');
    assert.equal(list.hidden, true);
    await toggle.fire('click');
    assert.equal(list.hidden, false);
    assert.equal(list.children.length, 9);
    assert.match(list.children[0].textContent, /web_search news/);
    assert.match(list.children[3].textContent, /web_fetch news.example/);
    assert.deepEqual(list.children.map(row => row.dataset.state), calls.flatMap(msg => msg.blocks.map(b => b.tool.state)));
    await h.elements.get('chat-refresh').fire('click');
    assert.equal(findClass(container, 'tool-group-list'), list);
    assert.equal(list.hidden, false);
    await toggle.fire('click');
    assert.equal(list.hidden, true);
  } finally { h.close(); }
});

test('peer tool activity is read-only and its expanded row survives the handoff to history', async () => {
  const h = harness(true);
  try {
    const turn = {id:'turn-00000000001', operation_id:'operation-000001', conversation_id:A, delivery:'accepted', run:'running'};
    h.queueState.active = turn;
    const activity = {id:'tool-1', tool:'exec_command', turn_id:turn.id, state:'awaiting_approval', sequence:1};
    h.override('reconcile', () => ({target:remote, activities:{items:[{...activity}], next:activity.sequence}}));
    const messages = [{id:'prompt', role:'user', blocks:[{type:'text',text:'build'}]}];
    const container = await openPeerHistory(h, messages);
    await h.tick();
    const toggle = findClass(container, 'tool-group-toggle');
    assert.equal(toggle.textContent, '等待确认');
    await toggle.fire('click');
    assert.equal(findClass(container, 'tool-approval-card'), undefined);
    const list = findClass(container, 'tool-group-list');
    assert.equal(list.children[0].dataset.state, 'awaiting_approval');
    Object.assign(activity, {state:'started', sequence:2});
    await h.tick();
    assert.equal(list.children[0].dataset.state, 'started');
    assert.deepEqual(h.requests.filter(r => r.action === 'reconcile').map(r => r.offset ?? 0), [0, 1]);
    messages.push({id:'persisted', role:'assistant', blocks:[{type:'tool', tool:{...activity, state:'completed'}}]});
    h.setRunning(false);
    h.queueState.active = null;
    await h.tick();
    assert.equal(findClass(container, 'tool-group-list'), list);
    assert.equal(list.hidden, false);
    assert.equal(list.children.length, 1);
    assert.equal(list.children[0].dataset.state, 'completed');
    assert.equal(h.requests.some(r => r.action === 'approve_tool' || r.action === 'activities'), false);
  } finally { h.close(); }
});

for (const peer of [false, true]) {
  test((peer ? 'peer' : 'local') + ' tools first seen after completion render once before history arrives', async t => {
    const h = harness(true);
    t.after(() => h.close());
    const turn = {id:'turn-00000000001', operation_id:'operation-000001', conversation_id:A, delivery:'accepted', run:'running'};
    h.queueState.active = turn;
    const done = {id:'quick', tool:'web_search', turn_id:turn.id, state:'completed', sequence:1};
    const started = {...done, id:'failed', state:'started', sequence:2};
    const failed = {...started, state:'failed', sequence:3};
    const old = {...done, id:'old', turn_id:'earlier'};
    h.override('reconcile', request => ({activities:{items:request.offset ? [] : [old, done, started, failed], next:3}}));
    const messages = [{id:'request', role:'user', blocks:[{type:'text',text:'news'}]}];
    if (peer) await openPeerHistory(h, messages);
    else {
      h.override('history', () => ({page:{messages}}));
      await h.open();
    }
    const container = h.elements.get('chat-messages');
    await h.tick();
    const list = findClass(container, 'tool-group-list');
    assert.ok(list);
    assert.deepEqual(list.children.map(row => row.dataset.state), ['completed', 'failed']);
    await h.tick();
    assert.equal(findClass(container, 'tool-group-list'), list);
    messages.push({id:'persisted', role:'assistant', blocks:[done, failed].map(tool => ({type:'tool',tool}))});
    await h.elements.get('chat-refresh').fire('click');
    assert.equal(findClass(container, 'tool-group-list'), list);
    assert.equal(list.children.length, 2);
  });
}

test('a late stop receipt leaves the new node connection in the header and its draft hint intact', async t => {
  setLocale('zh-CN');
  const h = harness(true);
  t.after(() => h.close());
  h.override('hello', () => ({nodes:[target, remote]}));
  h.queueState.active = {id:'turn-00000000001', operation_id:'operation-000001', conversation_id:A, delivery:'accepted', run:'running'};
  await h.open();
  h.hold('cancel');
  h.hold('peer_hello');
  const stop = h.elements.get('chat-stop');
  const stopped = stop.fire('click');
  await flush();
  assert.equal(stop.disabled, true);
  await h.choose(remote.node_id);
  await stopped;
  await flush();
  const status = h.elements.get('chat-status');
  const connection = h.elements.get('chat-connection');
  assert.equal(connection.dataset.state, 'connecting');
  assert.equal(status.textContent, '输入内容，开始新对话');
  assert.equal(stop.disabled, false);
  h.reply('cancel');
  await flush();
  assert.equal(connection.dataset.state, 'connecting');
  assert.equal(status.textContent, '输入内容，开始新对话');
  h.reply('peer_hello', {target:remote});
  await flush();
  assert.equal(h.panel.liveTarget().remote, true);
  assert.equal(h.elements.get('chat-send').disabled, false);
  assert.equal(connection.dataset.state, 'connected');
  assert.equal(status.textContent, '输入内容，开始新对话');
});

test('changing to a peer ignores late history and pins future reads to the new node', async () => {
  let receive;
  const requests=[], envelopes=[];
  const client=conversationClient({subscribe(cb){receive=cb;return ()=>{};}},{post(_kind,request){requests.push(request);}},value=>envelopes.push(value));
  function resolve(i,to){receive({kind:'chat_result',id:requests[i].id,reply:{response:{target:to}}});}
  const connecting=client.call('hello');
  resolve(0,target);
  await connecting;
  const old=client.call('history',{conversation_id:'previous-conversation'});
  client.choose(remote.node_id);
  await assert.rejects(old,{code:'switched'});
  const hello=client.call('hello');
  assert.equal(requests[2].chat.action,'peer_hello');
  resolve(2,remote);
  await hello;
  resolve(1,target);
  assert.equal(client.node,remote.node_id);
  assert.equal(envelopes.length,2);
  client.choose(target.node_id);
  const restored=client.call('hello');
  resolve(3,target);
  await restored;
  resolve(1,target);
  assert.equal(envelopes.length,3,'A → B → A must not revive an expired read');
  client.dispose();
});

test('a connecting target can be replaced without restoring its old queue or showing a closed error',async()=>{
  const h=harness(true);
  try {
    h.setRunning(false);
    h.override('hello',()=>({nodes:[target,remote]}));
    await h.open();
    h.hold('peer_hello');
    for (const next of [remote,target]) {
      await h.choose(next.node_id);
      await flush();
    }
    assert.deepEqual(h.requests.filter(r=>r.action==='peer_hello').map(r=>r.target.node_id),[remote.node_id,target.node_id]);
    h.reply('peer_hello',{target:remote,queue:{revision:999,active:{conversation_id:A}}});
    h.reply('peer_hello',{target});
    await flush();
    assert.equal(h.panel.liveTarget().remote,false);
    assert.equal(h.panel.liveTarget().conversation_id,'', 'selecting a recipient starts a fresh chat');
    assert.doesNotMatch(h.elements.get('chat-status').textContent,/已关闭/);
    assert.equal(h.elements.get('chat-send').disabled,false);
  } finally {h.close();}
});

test('a peer draft typed during selection never enters an earlier conversation',async()=>{
  const h=harness(true);
  try {
    h.setRunning(false);
    h.override('hello',()=>({nodes:[target,remote]}));
    h.override('peer_hello',()=>({target:remote}));
    await h.open();
    h.hold('peer_hello');
    await h.choose(remote.node_id);
    await flush();
    h.setDraft('new topic');
    const early=h.editor.submit();
    await flush();
    assert.equal(h.elements.get('chat-send').disabled,true);
    assert.equal(h.editor.snapshot().text,'new topic');
    h.reply('peer_hello',{target:remote});
    await early; await flush();
    assert.equal(h.panel.liveTarget().conversation_id,'');
    assert.equal(h.requests.some(r=>['prepare','enqueue'].includes(r.action)),false);
    await h.editor.submit(); await flush();
    const send=h.requests.find(r=>r.action==='enqueue');
    assert.equal(send.target.node_id,remote.node_id);
    assert.notEqual(send.conversation_id,A);
    assert.equal(send.text,'new topic');
  } finally {h.close();}
});

test('history retries a starting peer without replaying a submission',async()=>{
  const h=harness(true);
  try {
    h.setRunning(false);
    h.override('history',()=>({connection:'connecting',error:{code:'unavailable',message_key:'err.conv.runtime.starting_draft_kept'}}));
    await h.open();
    h.override('history',()=>({page:{messages:[{id:'ready',role:'assistant',blocks:[{type:'text',text:'recovered'}]}]}}));
    await h.resultTick(1500);
    assert.match(h.elements.get('chat-messages').textContent,/recovered/);
    assert.equal(h.requests.some(r=>['enqueue','submit','prepare'].includes(r.action)),false);
  } finally {h.close();}
});

test('remote drafts refuse local editor commits and retry peer hello on reconnect', async () => {
  const h=harness(true);
  let offline=true;
  try {
    h.setRunning(false);
    h.override('hello',()=>({nodes:[{...target,name:'A'},{...remote,name:'B'}]}));
    h.override('peer_hello',()=>offline?{target:remote,error:{code:'unavailable',message:'offline'},queue:null}:{target:remote});
    await h.open();
    await h.choose(remote.node_id);
    await flush();
    assert.equal(h.panel.liveTarget().remote,true);
    assert.equal(h.panel.liveTarget().ready,false);
    assert.equal(h.elements.get('chat-send').disabled,true);
    offline=false;
    h.bridge.emit({kind:'focus'});
    await flush();
    assert.equal(h.requests.filter(r=>r.action==='peer_hello').length,2);
    h.setDraft('only for the peer');
    await assert.rejects(h.panel.submitLive('local-commit-00001',''),{code:'busy'});
    assert.equal(h.requests.filter(r=>r.action==='enqueue').length,0);
    await h.editor.submit();
    await flush();
    assert.equal(h.requests.find(r=>r.action==='enqueue')?.target.node_id,remote.node_id);
    assert.equal(h.requests.filter(r=>r.action==='submit'||r.action==='create').length,0);
  } finally { h.close(); }
});
