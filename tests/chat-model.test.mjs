import test from 'node:test';
import assert from 'node:assert/strict';
import {ChatWindow, MAX_BODY_BYTES, bodyBytes, unsettled} from '../internal/quickinput/assets/chat-model.mjs';
import {setLocale} from '../internal/quickinput/assets/i18n.mjs';

setLocale('zh-CN');
import {conversationClient} from '../internal/quickinput/assets/chat-client.mjs';
import {historyPage, historyCursor, messageFragment, StreamState, observation, byteSize} from '../internal/executor/chatbridge/projection.mjs';

const message = (id, text = '中文🙂') => ({id, role: 'assistant', blocks: [{type: 'text', text}]});

test('history window bounds count and bytes, deduplicates pages, and resets stale cursors', () => {
  const state = new ChatWindow();
  state.apply({messages: Array.from({length: 250}, (_, i) => message(String(i))), cursor: 'one', next_offset: 250, has_more: true});
  assert.equal(state.messages.length, 200);
  assert.equal(state.messages[0].id, '50');
  state.apply({messages: [message('older'), message('50')], cursor: 'one', next_offset: 252, has_more: true}, true);
  assert.equal(state.messages.length, 200);
  assert.equal(state.messages[0].id, 'older');
  assert.equal(state.messages.filter(item => item.id === '50').length, 1);
  state.apply({messages: [message('new')], cursor: 'two', reset: true}, true);
  assert.deepEqual(state.messages.map(item => item.id), ['new']);
  state.apply({messages: Array.from({length: 20}, (_, i) => message(String(i), '中'.repeat(50000)))});
  assert.ok(state.messages.reduce((sum, item) => sum + bodyBytes(item), 0) <= MAX_BODY_BYTES);
  for (let i = 0; i < 100; i++) state.live({...message('live-' + i), transient: true});
  assert.equal(state.messages.filter(item => item.transient).length, 1);
  assert.equal(unsettled({run: 'interrupted', persistence: 'unknown'}), false);
});

test('ten thousand native history rows remain independently reachable through a bounded window', () => {
  const state = new ChatWindow();
  const visited = new Set();
  for (let offset = 0; offset < 10000; offset += 50) {
    const entries = Array.from({length: 50}, (_, index) => message(String(9999 - offset - index))).reverse();
    entries.forEach(entry => visited.add(entry.id));
    state.apply({messages: entries, cursor: 'stable', next_offset: offset + 50, has_more: offset < 9950}, offset !== 0);
    assert.ok(state.messages.length <= 200);
    assert.ok(state.messages.reduce((sum, entry) => sum + bodyBytes(entry), 0) <= MAX_BODY_BYTES);
  }
  assert.equal(visited.size, 10000);
  assert.equal(state.messages[0].id, '0');
  assert.equal(state.hasMore, false);
});

test('native projection is bounded after Go escaping and fragments preserve exact Unicode', () => {
  const text = '<>&🙂中文\u2028\n'.repeat(9000);
  const native = {role: 'assistant', timestamp: 1700000000000, content: [{type: 'text', text}], __openclaw: {id: 'native-1', runId: 'turn'}};
  const page = historyPage({sessionId: 'session', deltaCursor: 'revision', messages: Array.from({length: 24}, (_, i) => ({...native, __openclaw: {id: 'id-' + i}}))});
  assert.ok(byteSize(page) < 64 * 1024);
  assert.ok(page.messages.every(item => item.truncated));
  assert.equal(page.messages[0].timestamp, new Date(native.timestamp).toISOString());
  assert.notEqual(historyCursor({sessionId: 'session', deltaCursor: 'changed'}), page.cursor);
  let restored = '', offset = 0, fragment;
  do {
    fragment = messageFragment(native, 'native-1', offset);
    assert.ok(Buffer.byteLength(fragment.text) <= 8192);
    restored += fragment.text;
    offset = fragment.next_offset;
  } while (fragment.has_more);
  assert.equal(restored, text);
  assert.throws(() => messageFragment(native, 'native-1', 4));
});

test('stream ignores duplicates, retains bounded runs, and requires stop proof', () => {
  const state = new StreamState();
  const event = (runId, seq, deltaText) => ({event: 'chat', payload: {sessionKey: 'session', runId, seq, state: 'delta', deltaText}});
  state.event(event('one', 1, 'first'));
  state.event(event('one', 1, 'duplicate'));
  state.event(event('one', 0, 'old'));
  assert.equal(state.get('one', 'session').text, 'first');
  state.event(event('one', 2, '中'.repeat(10000)));
  assert.ok(Buffer.byteLength(state.get('one', 'session').text) <= 8192);
  for (let i = 0; i < 20; i++) state.event(event(String(i), 1, 'value'));
  assert.equal(state.runs.size, 16);
  const history = {sessionInfo: {hasActiveRun: false}, messages: []};
  assert.equal(observation(history, 'run', 200, 100, null).stopped, false);
  assert.equal(observation(history, 'run', 100, 200, null).stopped, true);
  history.sessionInfo.hasActiveRun = true;
  assert.equal(observation(history, 'run', 100, 200, {terminal: 'final'}).stopped, false);
});

test('only the saved final answer supplies text for the conversation preview', () => {
  const message = {role:'assistant', stopReason:'stop', __openclaw:{id:'final', runId:'run'}, content:[
    {type:'thinking',text:'internal'}, {type:'tool',text:'private'}, {type:'text',text:'Hello'},
  ]};
  const history = {sessionInfo:{hasActiveRun:false}, messages:[message]};
  assert.equal(observation(history,'run',200,100,null).preview, 'Hello');
  history.sessionInfo.hasActiveRun = true;
  assert.equal(observation(history,'run',200,100,null).preview, undefined);
  assert.equal(observation(history,'other',200,100,{text:'uncommitted'}).preview, undefined);
});

test('an intermediate assistant tool-call message cannot finish a tool turn',()=>{
 const history={sessionInfo:{hasActiveRun:false},messages:[{role:'assistant',stopReason:'toolUse',content:'Editing the file',__openclaw:{id:'mid',runId:'run'}}]};
 assert.equal(observation(history,'run',200,100,null).stopped,false);
 history.messages.push({role:'assistant',stopReason:'stop',content:'Finished',__openclaw:{id:'final',runId:'run'}});
 assert.equal(observation(history,'run',200,100,null).run,'completed');
 history.sessionInfo.hasActiveRun=true;
 assert.equal(observation(history,'run',200,100,{terminal:'final'}).stopped,false);
});

test('client applies the matching receipt but ignores an untracked late reply', async () => {
  let receive;
  const posts = [], envelopes = [], receipts = [];
  const client = conversationClient({subscribe(fn) { receive = fn; return () => {}; }}, {post(kind, value) { posts.push({kind, ...value}); }},
    value => envelopes.push(value), value => receipts.push(value));
  const hello = client.call('hello');
  receive({kind: 'chat_result', id: posts[0].id, reply: {response: {target: {node_id: 'node', role_id: 'default'}}}});
  await hello;
  const pending = client.call('submit', {operation_id: 'operation', conversation_id: 'conversation', text: 'private', draft_revision: 7});
  assert.equal(posts[1].chat.operation_id, 'operation');
  receive({kind: 'chat_result', id: posts[1].id, reply: {clear_sequence: 7, response: {turn: {delivery: 'accepted'}}}});
  await pending;
  receive({kind: 'chat_result', id: 'late-id', reply: {clear_sequence: 6, response: {}}});
  assert.equal(envelopes.length, 2);
  assert.equal(envelopes.at(-1).clear_sequence, 7);
  assert.equal(posts.length, 2);
  const poll = client.call('connection');
  receive({kind:'chat_result',id:posts[2].id,reply:{clear_image_ids:['sent'],response:{connection:'connected'}}});
  await poll;
  assert.equal(receipts.length,2);
  assert.deepEqual(receipts.at(-1).clear_image_ids,['sent']);
  assert.equal(envelopes.length,2);
  client.dispose();
});

import {ChatOutbox} from '../internal/quickinput/assets/chat-outbox.mjs';
import {visibleHistory, visibleBodyState, inputReceipt} from '../internal/executor/chatbridge/projection.mjs';

test('durable input receipts confirm custody before visible history without guessing by run activity or text', () => {
  for (const receipt of [{runId: 'current', state: 'pending'}, {idempotencyKey: 'current', state: 'consumed'}]) {
    const history = {messages: [], inputReceipts: [receipt]};
    assert.deepEqual(inputReceipt(history, 'current'), {accepted: true, user_message: ''});
    assert.equal(observation(history, 'current', 200, 100, null).accepted, true);
  }
  for (const identity of [{idempotencyKey: 'current:user'}, {__openclaw: {id: 'native', idempotencyKey: 'current:user'}}]) {
    const native = {role: 'user', content: 'same text', __openclaw: {id: 'native'}, ...identity};
    assert.deepEqual(inputReceipt({messages: [native]}, 'current'), {accepted: true, user_message: 'native'});
  }
  for (const history of [{}, {inputReceipts: [{runId: 'previous'}]},
    {sessionInfo: {hasActiveRun: true, activeRunIds: ['current']}},
    {messages: [{role: 'user', content: 'same text', __openclaw: {id: 'previous', runId: 'current'}}]}]) {
    assert.deepEqual(inputReceipt(history, 'current'), {accepted: false, user_message: ''});
  }
});

test('cancelled input still counted by OpenClaw settles before transcript promotion and after restart', () => {
  const history = {
    sessionInfo: {hasActiveRun: false}, messages: [],
    pendingInputs: {total: 1, items: [{runId: 'image', state: 'cancelled'}]},
    inputReceipts: [{runId: 'image', state: 'pending', cancelled: true}],
  };
  for (const processStarted of [100, 300]) {
    const result = observation(history, 'image', 200, processStarted, null);
    assert.equal(result.accepted, true);
    assert.equal(result.run, 'cancelled');
    assert.equal(result.stopped, true);
    assert.equal(result.saved, false);
    assert.equal(result.user_message, '');
  }
  // The bounded list can omit the row. The requested run's receipt still proves cancellation.
  history.pendingInputs.items = [];
  assert.equal(observation(history, 'image', 200, 100, null).run, 'cancelled');
  for (const info of [{}, {hasActiveRun:true}, {hasActiveRun:false, activeRunIds:['image']}]) {
    assert.equal(observation({...history, sessionInfo:info}, 'image', 200, 100, null).stopped, false);
  }
});

test('pending input status follows the original run and requires an idle gateway', () => {
  const history = {sessionInfo:{hasActiveRun:false}, pendingInputs:{items:[{runId:'this',state:'interrupted'}]},
    inputReceipts:[{runId:'this',state:'pending'}]};
  assert.equal(observation(history, 'this', 100, 200, null).run, 'interrupted');
  history.sessionInfo.hasActiveRun = true;
  assert.equal(observation(history, 'this', 100, 200, null).stopped, false);
  history.sessionInfo.hasActiveRun = false;
  history.pendingInputs.items = [];
  history.inputReceipts = [{runId:'other',idempotencyKey:'this',state:'pending',cancelled:true}];
  const result = observation(history, 'this', 200, 100, null);
  assert.equal(result.stopped, false);
  assert.equal(result.accepted, false);
});

test('an older cancelled input cannot block a later answer or cancel a queued turn', () => {
  const history = {
    sessionInfo: {hasActiveRun:false},
    pendingInputs: {total:1, items:[{runId:'old', state:'cancelled'}]},
    inputReceipts: [{runId:'old', state:'pending', cancelled:true}],
  };
  const answer = {role:'assistant', stopReason:'stop', content:'reply', __openclaw:{id:'saved', runId:'next'}};
  const completed = observation({...history, messages:[answer]}, 'next', 200, 100, null);
  assert.equal(completed.run, 'completed');
  assert.equal(completed.stopped, true);
  assert.equal(completed.saved, true);
  assert.equal(observation(history, 'next', 200, 100, null).stopped, false);
  for (const state of ['queued','pending']) {
    const waiting = {...history, inputReceipts:[...history.inputReceipts, {runId:'next', state}]};
    assert.equal(observation(waiting, 'next', 100, 200, null).stopped, false);
  }
  history.pendingInputs.items.push({runId:'next', state:'queued'});
  assert.equal(observation(history, 'next', 100, 200, null).stopped, false);
});

test('outbox merges by identity, preserves distinct equal text, and separates delivery from generation', () => {
  const box = new ChatOutbox();
  box.begin('first','A','same'); box.begin('second','A','same'); box.begin('third','B','elsewhere');
  assert.equal(box.merge([], 'A').length, 2);
  box.observe({operation_id:'first',conversation_id:'A',id:'turn1',user_message_id:'native1',delivery:'accepted',run:'running'});
  const native={id:'native1',role:'user',turn_id:'turn1',blocks:[{type:'text',text:'same'}]};
  box.reconcile([native], 'A');
  const merged=box.merge([native], 'A');
  assert.equal(merged.length,2); assert.equal(merged[0].ui_id,'pending-first');
  assert.equal(merged[0].delivery_status,'');
  assert.equal(box.entries.get('first').text,'');
  box.observe({operation_id:'first',conversation_id:'A',id:'turn1',user_message_id:'native1',delivery:'accepted',run:'failed'});
  assert.match(box.merge([native],'A')[0].delivery_status,/回复失败/);
  box.fail('second',true,{});
  assert.match(box.merge([native],'A')[1].delivery_status,/送达待确认/);
  box.observe({operation_id:'second',conversation_id:'A',id:'turn2',delivery:'rejected',run:'failed'});
  assert.match(box.merge([native],'A')[1].delivery_status,/消息未送达/);
  assert.equal(box.merge([], 'B').length,1);
  for(let i=0;i<20;i++)box.begin('op'+i,'A','x'.repeat(16000));
  assert.equal(box.entries.size,16);
  assert.equal(box.entries.get('third').text,'elsewhere','unconfirmed snapshots must not be evicted');
  assert.ok(box.reservedBytes<=16*16000);
  assert.equal(box.begin('overflow','A','keep in composer'),false);
  const window=new ChatWindow();window.reserve(box.reservedBytes);
  window.apply({messages:Array.from({length:200},(_,i)=>message('large'+i,'x'.repeat(16000)))});
  assert.ok(window.messages.reduce((n,m)=>n+bodyBytes(m),0)+box.reservedBytes<=MAX_BODY_BYTES);
  assert.ok(box.merge(window.messages,'A').length<=200);
});

test('visible body completeness ignores hidden-field display caps and resolves segment boundaries', async () => {
  const make=(content,extra={})=>({role:'assistant',content,__openclaw:{id:'native',truncated:true,reason:'display-cap'},...extra});
  const short=make([{type:'thinking',thinking:'hidden preview'},{type:'text',text:'short answer'}]);
  const exact=make([{type:'text',text:'x'.repeat(1000)}]);
  const multiple=make([{type:'text',text:'x'.repeat(600)},{type:'text',text:'y'.repeat(600)}]);
  let reads=0;
  const page=await visibleHistory({messages:[short,exact,multiple]},()=>{reads++;throw Error('unexpected full read');});
  assert.ok(page.messages.every(m=>m.__openclaw.truncated===false));assert.equal(reads,0);
  const cut=make([{type:'text',text:'中'.repeat(1000)+'\n...(truncated)...'}]);
  assert.equal(visibleBodyState(cut,1000),'truncated');
  const segment=make([{type:'text',text:'x'.repeat(1000)}],{openclawStreamFallback:{source:'segment'}});
  const complete=await visibleHistory({messages:[segment]},async(id,limit)=>{assert.equal(limit,1002);return segment;});
  assert.equal(complete.messages[0].__openclaw.truncated,false);
  const incomplete=await visibleHistory({messages:[segment]},async()=>make([{type:'text',text:'x'.repeat(1001)}]));
  assert.equal(incomplete.messages[0].__openclaw.truncated,true);
  const ambiguousProbe=make([{type:'text',text:'x'.repeat(1000)},{type:'text',text:''}],{openclawStreamFallback:{source:'segment'}});
  const stillCut=await visibleHistory({messages:[segment]},async()=>ambiguousProbe);
  assert.equal(stillCut.messages[0].__openclaw.truncated,true,'equal text is not proof when the probe still exhausts its segment budget');
  const failed=await visibleHistory({messages:[segment]},async()=>{throw Error('offline');});
  assert.equal(failed.messages[0].__openclaw.truncated,true);
  assert.equal(visibleBodyState({...short,__openclaw:{truncated:true,reason:'oversized'}},1000),'truncated');
});

test('older delivery replies cannot downgrade accepted or terminal presentation',()=>{
  const box=new ChatOutbox();box.begin('op','A','body');box.dispatched('op');
  assert.equal(box.pending('A').operation_id,'op');
  box.observe({operation_id:'op',conversation_id:'A',id:'turn',delivery:'accepted',run:'failed',user_message_id:'native',updated_at:'2026-01-01T10:00:02Z'});
  box.observe({operation_id:'op',conversation_id:'A',id:'turn',delivery:'unknown',run:'running',updated_at:'2026-01-01T10:00:01Z'});
  assert.equal(box.entries.get('op').delivery,'accepted');assert.equal(box.entries.get('op').run,'failed');
  assert.equal(box.pending('A'),null);
  box.begin('preflight','A','not written');box.fail('preflight',true,{notDispatched:true});
  assert.equal(box.entries.has('preflight'),false);
});


import {newerTurn} from '../internal/quickinput/assets/chat-model.mjs';
test('shared turn ordering preserves a completed turn and accepts the next operation',()=>{
  const completed={operation_id:'op',conversation_id:'A',delivery:'accepted',run:'completed',updated_at:'2026-10-27T01:00:02Z'};
  assert.equal(newerTurn(completed,{...completed,run:'running',updated_at:'2026-10-27T01:00:01Z'}),completed);
  assert.equal(newerTurn(completed,{...completed,run:'unknown',updated_at:'2026-10-27T01:00:03Z'}),completed);
  assert.equal(newerTurn(completed,null),completed);
  const next={...completed,operation_id:'next',run:'running',updated_at:'2026-10-27T01:00:04Z'};
  assert.equal(newerTurn(completed,next),next);
});

test('late image in the same reply preserves its expanded fragment and paging cursor',()=>{
  const view=new ChatWindow();
  view.apply({messages:[message('reply','preview')],cursor:'original',next_offset:50,has_more:true});
  view.replace('reply','full text',true,30,70);
  const reply={...message('reply'),blocks:[{type:'image',image:{id:'asset'}},{type:'text',text:'preview'}]};
  assert.equal(view.mergeReplyImages([reply]),true);
  assert.equal(view.mergeReplyImages([reply]),false);
  assert.deepEqual(view.messages[0].blocks,[reply.blocks[0],{type:'text',text:'full text'}]);
  assert.equal(view.fragmentNext('reply'),70);
  assert.deepEqual([view.cursor,view.next,view.hasMore],['original',50,true]);
});

test('a finished tool survives a delayed history page until the same call arrives',()=>{
  const view=new ChatWindow(), turn={id:'turn-a'};
  const call={turn_id:turn.id,id:'call-a',state:'started'};
  view.mergeActivities([call],turn.id);
  const done={...call,state:'completed'};
  view.mergeActivities([done],turn.id);
  view.apply({messages:[]},false,turn);
  assert.equal(view.messages[0].blocks[0].tool.state,'completed');
  const row={id:'persisted',role:'assistant',turn_id:turn.id,blocks:[{type:'tool',tool:done}]};
  view.apply({messages:[row]},false,turn);
  assert.deepEqual(view.messages,[row]);
});

test('a live reply survives an incomplete history until text lands in its own turn',()=>{
  const view=new ChatWindow();
  const turn={id:'turn-a',run:'running'};
  const live={id:'streaming',role:'assistant',transient:true,turn_id:turn.id,blocks:[{type:'text',text:'stream'}]};
  const old={...live,id:'prior',turn_id:'previous',transient:false};
  view.live(live);
  view.apply({messages:[old]},false,turn);
  assert.equal(view.messages.at(-1),live);
  view.apply({messages:[{...old,turn_id:turn.id}]},false,turn);
  assert.deepEqual(view.messages.map(m=>m.id),['prior']);
  view.live(live);
  view.apply({messages:[]},false,{id:'turn-b'});
  assert.deepEqual(view.messages,[]);
});
