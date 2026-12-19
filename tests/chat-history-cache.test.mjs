import test from 'node:test';
import assert from 'node:assert/strict';
import {A, B, flush, harness, message, target} from './chat-ui-fixture.mjs';
import {createHistoryCache, canReuseHistory} from '../internal/quickinput/assets/chat-history-cache.mjs';
import {ChatWindow} from '../internal/quickinput/assets/chat-model.mjs';
import {setLocale} from '../internal/quickinput/assets/i18n.mjs';

const peer = {node_id:'remote-node-00002', role_id:'default'};
const local = {id:A, title:'Home notes', state:'ready'};
const remote = {id:B, title:'Work notes', state:'ready', shared:true, source_node_id:target.node_id};
const offline = {error:{code:'unavailable',message:'offline'}};

async function workspace(t) {
  setLocale('zh-CN');
  const h = harness(true, (_, Node) => {
    const media = new Node();
    media.matches = true;
    window.matchMedia = () => media;
  });
  t.after(h.close);
  h.restore('');
  h.setRunning(false);
  h.get = id => h.elements.get('chat-' + id);
  h.calls = action => h.requests.filter(r => r.action === action && r.target.node_id === peer.node_id);
  h.peer = {...remote, activity_seq:5};
  h.scope = 'first';
  h.revision = 'v1';
  h.body = [message('original')];
  h.meta = r => ({target:r.target, conversation:r.conversation_id === A ? local : {...h.peer}});
  h.override('hello', () => ({nodes:[target, {...peer,history_scope:h.scope}]}));
  h.override('peer_hello', r => ({target:r.target}));
  h.override('list', r => ({target:r.target, conversations:r.target.node_id === target.node_id ? [local] : [{...h.peer}]}));
  h.override('select', h.meta);
  h.override('history', r => ({...h.meta(r), conversation_version:h.revision, turn:null,
    page:{messages:r.conversation_id === A ? [message('home')] : h.body, cursor:'p', has_more:false}}));
  h.override('results', r => ({results:{next:r.offset, items:[], conversation_version:h.revision}}));
  h.pick = async entry => {
    const row = h.get('conversations').children.find(item => item.textContent.includes(entry.title));
    assert.ok(row, entry.title);
    await row.fire('click');
    await flush();
  };
  await h.open();
  await h.pick(remote);
  assert.match(h.get('messages').textContent, /original/);
  return h;
}

test('a warm remote topic paints before hello, does not wait for a second list, and validates via results', async t => {
  const h = await workspace(t);
  h.setDraft('work draft');
  await h.pick(local);
  h.setDraft('local draft');
  h.hold('peer_hello');
  const lists = h.calls('list').length;
  await h.pick(remote);
  const messages = h.get('messages'), original = messages.children[0];
  assert.match(messages.textContent, /original/);
  assert.doesNotMatch(messages.textContent, /home/);
  assert.equal(h.get('connection').dataset.state, 'connecting');
  assert.equal(h.get('status').textContent, '');
  assert.equal(h.get('status').title, '');
  assert.equal(h.get('send').disabled,true);
  assert.equal(h.editor.snapshot().text, 'work draft');
  assert.equal(h.calls('history').length,1);
  assert.equal(h.calls('results').length,0);
  h.reply('peer_hello');
  await flush();
  assert.equal(h.get('status').textContent, '');
  await h.resultTick(0);
  assert.equal(h.calls('list').length,lists);
  assert.equal(h.calls('history').length,1);
  assert.equal(h.calls('results').length,1);
  assert.equal(h.get('send').disabled,false);
  assert.equal(messages.children[0],original);
  await h.get('refresh').fire('click');
  await flush();
  assert.equal(h.calls('history').length,2);
  assert.equal(messages.children[0],original);
  assert.equal(h.calls('mark_read').length,0);
});

test('changed revision refreshes once, keeping old messages until the new page is delivered', async t => {
  const h = await workspace(t);
  await h.pick(local);
  h.revision = 'v2';
  h.body = [message('latest')];
  h.hold('history');
  await h.pick(remote);
  await h.resultTick(0);
  assert.match(h.get('messages').textContent,/original/);
  assert.equal(h.calls('history').length,2);
  assert.equal(h.get('status').textContent,'');
  h.reply('history');
  await flush();
  assert.match(h.get('messages').textContent,/latest/);
  assert.doesNotMatch(h.get('messages').textContent,/original/);
});

test('sending while a version check is pending keeps the new bubble and refreshes the history', async t => {
  const h = await workspace(t);
  await h.pick(local);
  h.hold('results');
  await h.pick(remote);
  const check = h.resultTick(0);
  await flush();
  h.setDraft('new message');
  await h.get('send').fire('click');
  await flush();
  assert.equal(h.calls('enqueue').length,1);
  h.reply('results');
  await check;
  assert.equal(h.calls('history').length,2);
  assert.match(h.get('messages').textContent,/original.*new message/);
  assert.equal(h.calls('enqueue').length,1);
});

test('switching out before the late media check forces a fresh page on return', async t => {
  const h = await workspace(t);
  const turn = {id:'turn',operation_id:'image',conversation_id:B,delivery:'accepted',run:'running'};
  h.override('history', r => ({...h.meta(r),turn,conversation_version:h.revision,
    capabilities:{image_output:true},page:{messages:h.body}}));
  await h.get('refresh').fire('click');
  const done = {...turn,run:'completed',persistence:'saved'};
  h.override('history', r => ({...h.meta(r),turn:done,conversation_version:h.revision,
    capabilities:{image_output:true},page:{messages:h.body}}));
  await h.get('refresh').fire('click');
  await h.pick(local);
  assert.equal(await h.mediaTick(),false);
  h.override('select', r => ({...h.meta(r),turn:done}));
  h.body = [{...message('late photo'),turn_id:turn.id,blocks:[{type:'text',text:'late photo'},{type:'image'}]}];
  await h.pick(remote);
  assert.match(h.get('messages').textContent,/late photo/);
});

test('unread preview and cached result cannot mark the new activity read before the new history and results', async t => {
  const h = await workspace(t);
  const item = {id:'build', sequence:1, conversation_id:B, text:'report'};
  h.override('results', r => ({results:{next:1, items:r.offset ? [] : [item], conversation_version:h.revision}}));
  await h.resultTick(250);
  await h.pick(local);
  h.peer.unread = true;
  h.peer.activity_seq = 6;
  h.body = [message('new answer')];
  h.hold('history');
  h.hold('results');
  await h.pick(remote);
  assert.match(h.get('messages').textContent,/original.*report/);
  assert.equal(h.calls('mark_read').length,0);
  h.reply('history');
  await flush();
  assert.match(h.get('messages').textContent,/new answer.*report/);
  const read = h.resultTick(0);
  await flush();
  assert.equal(h.calls('results').at(-1).offset,1);
  assert.equal(h.calls('mark_read').length,0);
  h.reply('results');
  await read;
  assert.deepEqual(h.calls('mark_read').map(r=>r.activity_seq),[6]);
  assert.equal(h.calls('enqueue').length,0);
});

test('cached peer recovers from a failed hello without replaying a send or discarding the draft', async t => {
  const h = await workspace(t);
  h.setDraft('do not send');
  await h.pick(local);
  h.override('peer_hello', () => offline);
  await h.pick(remote);
  assert.equal(h.get('connection').dataset.state,'unavailable');
  assert.match(h.get('messages').textContent,/original/);
  assert.match(h.get('status').textContent,/暂时离线/);
  h.override('peer_hello', r => ({target:r.target}));
  await h.resultTick(2000);
  await h.resultTick(0);
  assert.equal(h.get('connection').dataset.state,'connected');
  assert.doesNotMatch(h.get('status').textContent,/暂时离线/);
  assert.equal(h.editor.snapshot().text,'do not send');
  assert.equal(h.calls('enqueue').length,0);
});

test('reopening a hidden workspace keeps selectable peer summaries until the directory arrives', async t => {
  const h = await workspace(t);
  await h.pick(local);
  h.hold('list');
  h.hold('peer_hello');
  h.bridge.emit({kind:'visibility',visible:false});
  h.bridge.emit({kind:'visibility',visible:true});
  await flush();
  await h.pick(remote);
  assert.match(h.get('messages').textContent,/original/);
  h.reply('peer_hello');
  await flush();
  assert.equal(h.get('send').disabled,false);
});

test('lost access evicts the visible preview and summary', async t => {
  const h = await workspace(t);
  await h.pick(local);
  h.override('peer_hello', () => ({error:{code:'forbidden',message:'access closed'}}));
  await h.pick(remote);
  assert.equal(h.get('messages').textContent,'');
  assert.doesNotMatch(h.get('conversations').textContent,/Work notes/);
  assert.equal(h.get('send').disabled,true);
  assert.equal(h.calls('mark_read').length,0);
  await assert.rejects(h.resultTick(2000),/expected scheduled/);
});

test('a new membership cannot reuse a previous visit even with the same node and topic ids', async t => {
  const h = await workspace(t);
  await h.pick(local);
  h.scope = 'rejoined';
  h.bridge.emit({kind:'visibility',visible:false});
  h.bridge.emit({kind:'visibility',visible:true});
  await flush();
  h.hold('peer_hello');
  h.bridge.emit({kind:'visibility',visible:false});
  h.bridge.emit({kind:'visibility',visible:true});
  await flush();
  await h.pick(remote);
  assert.equal(h.get('messages').textContent,'');
});

test('same target switches reuse the selected topic and never borrow another result stream', async t => {
  const h = await workspace(t);
  const second = {...remote,id:'next',title:'Another note'};
  h.override('list',r=>({conversations:r.target.node_id === peer.node_id ? [remote,second] : [local]}));
  h.override('select',r=>({target:r.target,conversation:r.conversation_id === B ? remote : second}));
  h.override('history',()=>({conversation:second,page:{messages:[message('other')]}}));
  h.bridge.emit({kind:'visibility',visible:false});
  h.bridge.emit({kind:'visibility',visible:true});
  await flush();
  await h.pick(second);
  assert.match(h.get('messages').textContent,/other/);
  h.hold('select');
  await h.pick(remote);
  assert.match(h.get('messages').textContent,/original/);
  assert.doesNotMatch(h.get('messages').textContent,/other/);
  assert.equal(h.get('status').textContent,'');
  h.reply('select');
  await flush();
  await h.resultTick(0);
  assert.equal(h.calls('history').length,2);
});

test('when a reader scrolls up during a slow update the cached anchor stays until Jump to latest', async t => {
  const h = await workspace(t);
  h.body = Array.from({length:60},(_,i)=>message(i));
  await h.get('refresh').fire('click');
  await flush();
  await h.pick(local);
  h.peer.unread = true;
  h.body = [message('fresh')];
  h.hold('history');
  await h.pick(remote);
  h.get('scroll').scrollTop = 100;
  h.reply('history');
  await flush();
  assert.match(h.get('messages').textContent,/row 10/);
  assert.equal(h.get('scroll').scrollTop,100);
  assert.equal(h.calls('mark_read').length,0);
  const jump = h.get('latest').fire('click');
  h.reply('history');
  await jump;
  assert.match(h.get('messages').textContent,/fresh/);
  assert.doesNotMatch(h.get('messages').textContent,/row 10/);
});

test('return retains older pages with their cursor, a reset replaces them with the new window', async t => {
  const h = await workspace(t);
  let reset = false;
  h.override('history',r=>({...h.meta(r), turn:null, page:{
    messages:reset ? [message('reset')] : Array.from({length:30},(_,i)=>message(i + (r.offset ? 0 : 30))),
    cursor:reset ? 'new' : 'old', has_more:!reset, next_offset:(r.offset ?? 0)+30, reset,
  }}));
  await h.get('refresh').fire('click');
  await h.get('older').fire('click');
  h.get('scroll').scrollTop = 80;
  await h.pick(local);
  await h.pick(remote);
  assert.match(h.get('messages').textContent,/row 0/);
  assert.equal(h.get('scroll').scrollTop,80);
  reset = true;
  await h.get('older').fire('click');
  const request = h.calls('history').at(-1);
  assert.equal(request.offset,60);
  assert.equal(request.cursor,'old');
  assert.match(h.get('messages').textContent,/reset/);
  assert.doesNotMatch(h.get('messages').textContent,/row 0/);
});

test('a cached partial answer is replaced by the completed reply, without showing old stop controls', async t => {
  const h = await workspace(t);
  const turn = {id:'turn',operation_id:'operation',conversation_id:B,run:'running',delivery:'accepted'};
  const live = {...message('partial'),turn_id:turn.id,transient:true};
  h.queueState.active = turn;
  h.override('history', r => ({...h.meta(r),turn,page:{messages:[message('original')]}}));
  h.override('reconcile', () => ({turn,live}));
  await h.get('refresh').fire('click');
  await h.tick();
  assert.match(h.get('messages').textContent,/partial/);
  h.queueState.active = null;
  await h.pick(local);
  h.override('history',r=>({...h.meta(r),turn:{...turn,run:'completed',persistence:'saved'},
    page:{messages:[{...message('final'),turn_id:turn.id}]}}));
  h.hold('history');
  await h.pick(remote);
  assert.match(h.get('messages').textContent,/partial/);
  assert.equal(h.get('stop').hidden,true);
  h.reply('history');
  await flush();
  assert.match(h.get('messages').textContent,/final/);
  assert.doesNotMatch(h.get('messages').textContent,/partial/);
  assert.equal(h.get('messages').children.length,1);
});

test('a lost history response retains cached text and retries only while visible', async t => {
  const h = await workspace(t);
  await h.pick(local);
  h.peer.unread = true;
  h.override('history', () => offline);
  await h.pick(remote);
  assert.match(h.get('messages').textContent,/original/);
  assert.match(h.get('status').textContent,/暂时离线/);
  h.bridge.emit({kind:'visibility',visible:false});
  await assert.rejects(h.resultTick(2000),/expected scheduled/);
  h.override('history',r=>({...h.meta(r),page:{messages:[message('online')]}}));
  h.bridge.emit({kind:'visibility',visible:true});
  await flush();
  assert.match(h.get('messages').textContent,/online/);
  assert.equal(h.calls('enqueue').length,0);
});

test('cache isolates roles and nodes, evicts by recency, idle time and total bytes', () => {
  let now = 1;
  const cache = createHistoryCache(() => now);
  const second = {...peer, role_id:'r_other'};
  for (const address of [target, peer, second]) cache.save(address,A,{address});
  for (const address of [peer, second, target]) assert.deepEqual(cache.take(address,A),{address});
  for (let id = 0; id < 32; id++) cache.save(peer, String(id), {id});
  cache.save(peer,'0',cache.take(peer,'0'));
  cache.save(peer,'32',{id:32});
  assert.equal(cache.take(peer,'1'),undefined);
  assert.equal(cache.take(peer,'0').id,0);
  cache.rememberThumbnail(peer, A, 'img', new Blob(['pixels']));
  cache.rememberList(peer,'',[remote]);
  assert.equal(cache.thumbnail(second,A,'img'),undefined);
  assert.equal(cache.thumbnail(peer,A,'img').size,6);
  now += 24 * 60 * 60 * 1000;
  assert.equal(cache.take(peer,'32'),undefined);
  assert.equal(cache.thumbnail(peer,A,'img'),undefined);
  assert.deepEqual(cache.list(peer,''),[]);
  const text = 'a'.repeat(1024*1024);
  for (let id = 0; id < 17; id++) cache.save(peer,String(id),{text});
  assert.equal(cache.take(peer,'0'),undefined);
  assert.equal(cache.take(peer,'16').text.length,text.length);
});

test('short reuse is absolute, excludes unread, new activity and changes to the latest operation', () => {
  const stamp = {at:0,stable:true,revision:'v1',seq:7};
  assert.equal(canReuseHistory(stamp,remote,null,29_999),true);
  assert.equal(canReuseHistory(stamp,remote,null,30_000),false);
  assert.equal(canReuseHistory(stamp,{...remote,unread:true},null,1),false);
  assert.equal(canReuseHistory(stamp,{...remote,activity_seq:8},null,1),false);
  assert.equal(canReuseHistory(stamp,remote,{operation_id:'new'},1),false);
  assert.equal(canReuseHistory({...stamp,revision:''},remote,null,1),false);
});

test('preview does not resurrect a live tool or an approval card', () => {
  const window = new ChatWindow();
  const tool = {id:'file',state:'awaiting_approval',approval:{id:'ticket',status:'pending'}};
  window.apply({messages:[{id:'tool',blocks:[{type:'tool',tool}]}]});
  window.mergeActivities([{...tool,id:'live'}]);
  assert.equal(window.messages.length,2);
  const snapshot = window.snapshot();
  assert.equal(snapshot.messages.length,1);
  assert.equal(snapshot.messages[0].blocks[0].tool.approval,undefined);
  assert.equal(window.messages[0].blocks[0].tool.approval.id,'ticket');
});
