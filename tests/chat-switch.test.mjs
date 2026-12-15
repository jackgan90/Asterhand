import test from 'node:test';
import assert from 'node:assert/strict';
import {harness, target, A, B, flush, message} from './chat-ui-fixture.mjs';
import {conversationClient} from '../internal/quickinput/assets/chat-client.mjs';

const busy = {error:{code:'busy',message_key:'err.quickinput.chat_busy_retry'}};
const conversation = id => ({id,title:id,state:'ready'});
const page = i => ({page:{messages:[message(i)]}});
function workspace(t) {
  const h = harness(true, () => {
    window.matchMedia = () => ({matches:true,addEventListener(){},removeEventListener(){}});
  });
  t.after(h.close);
  h.setRunning(false);
  h.restore('');
  h.override('list', () => ({conversations:[conversation(A), conversation(B)]}));
  h.get = id => h.elements.get('chat-' + id);
  h.requestsFor = name => h.requests.filter(r => r.action === name);
  h.pick = async id => {
    const item = h.get('conversations').children.find(item => item.textContent.includes(id));
    await item.fire('click');
    await flush();
  };
  return h;
}

test('local A → B → A does not join the abandoned history or let an old error change the current visit', async t => {
  const h = workspace(t);
  h.hold('history');
  await h.open();
  await h.pick(A);
  await h.pick(B);
  await h.pick(A);
  assert.deepEqual(h.requestsFor('history').map(r => r.conversation_id), [A,B,A]);
  h.setDraft('keep editing');
  h.reply('history',page(1));
  h.reply('history',{error:{code:'unavailable',message:'stale error'}});
  await flush();
  assert.doesNotMatch(h.get('messages').textContent,/row 1/);
  assert.doesNotMatch(h.get('status').textContent,/stale error/);
  h.reply('history',page(3));
  await flush();
  assert.match(h.get('messages').textContent,/row 3/);
  assert.equal(h.editor.snapshot().text,'keep editing');
  assert.equal(h.get('connection').dataset.state,'connected');
  assert.equal(h.get('send').disabled,false);
});

test('saturated history backs off, retries only the current topic and stops on hide', async t => {
  const h = workspace(t);
  h.override('history',()=>busy);
  await h.open();
  await h.pick(A);
  await h.resultTick(200);
  await h.resultTick(400);
  await h.pick(B);
  await assert.rejects(h.resultTick(800), /expected scheduled/);
  await h.resultTick(200);
  assert.deepEqual(h.requestsFor('history').map(r=>r.conversation_id), [A,A,A,B,B]);
  assert.equal(h.get('send').disabled,false);
  h.bridge.emit({kind:'visibility',visible:false});
  await assert.rejects(h.resultTick(400), /expected scheduled/);
  h.override('history',()=>page(7));
  h.bridge.emit({kind:'visibility',visible:true});
  await flush();
  assert.match(h.get('messages').textContent,/row 7/);
  assert.equal(h.requestsFor('enqueue').length,0);
});

test('busy hello and connect preserve connecting and recover without a manual refresh',async t=>{
  const h = workspace(t);
  h.override('hello',()=>busy);
  h.override('connect',()=>busy);
  await h.open();
  const state = () => h.get('connection').dataset.state;
  assert.equal(state(),'connecting');
  h.override('hello',()=>({target}));
  await h.resultTick(200);
  assert.equal(state(),'connecting');
  h.override('connect',()=>({connection:'connected'}));
  await h.resultTick(200);
  assert.equal(state(),'connected');
  assert.equal(h.requestsFor('connect').length,2);
  h.override('connection',()=>busy);
  await h.connectionTick();
  assert.equal(state(),'connected');
  h.override('connection',()=>({connection:'unavailable'}));
  await h.resultTick(200);
  assert.equal(state(),'unavailable');
  assert.equal(h.get('send').disabled,false);
});

test('a history error from the destination is reported once without taking the connection offline',async t=>{
  const h = workspace(t);
  h.restore(A);
  h.override('history',()=>({error:{code:'forbidden',message:'permission revoked'}}));
  await h.open();
  assert.match(h.get('status').textContent,/permission revoked/);
  assert.equal(h.get('connection').dataset.state,'connected');
  assert.equal(h.requestsFor('history').length,1);
  await assert.rejects(h.resultTick(200),/expected scheduled/);
});

test('the newest hello resumes when the launcher reopens before the suspended retry has settled',async t=>{
  const h = workspace(t);
  h.override('hello',()=>busy);
  await h.open();
  h.override('hello',()=>({target}));
  h.bridge.emit({kind:'visibility',visible:false});
  h.bridge.emit({kind:'visibility',visible:true});
  await flush();
  assert.equal(h.get('connection').dataset.state,'connected');
  assert.equal(h.get('send').disabled,false);
  assert.equal(h.requestsFor('hello').length,2);
  assert.equal(h.requestsFor('connect').length,1);
});

test('client congestion retries reads when capacity returns and never retries commands', async t=>{
  const h=workspace(t);
  const posted=[];
  const client=conversationClient(h.bridge,{post(kind,value){posted.push(value);}},()=>{});
  t.after(()=>client.dispose());
  const reply=(i,response)=>h.bridge.emit({kind:'chat_result',id:posted[i].id,reply:{response}});
  const hello=client.call('hello');
  reply(0,{target}); await hello;
  const pending=Array.from({length:4},()=>client.call('results'));
  const history=client.call('history',{conversation_id:A});
  await flush();
  assert.equal(posted.length,5);
  for(let i=1;i<5;i++)reply(i,{target});
  await Promise.all(pending);
  await h.resultTick(200);
  reply(5,{target,...page(1)});
  await history;
  for(const action of ['enqueue','submit','approve_tool','cancel','prepare','create']) {
    const call=client.call(action,{conversation_id:A});
    reply(posted.length-1,busy);
    await assert.rejects(call,{code:'busy'});
  }
  await assert.rejects(h.resultTick(200),/expected scheduled/);
  assert.equal(posted.length,12);
});
