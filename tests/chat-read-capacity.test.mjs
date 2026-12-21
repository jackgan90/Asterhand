import assert from 'node:assert/strict';
import test from 'node:test';
import {conversationClient} from '../internal/quickinput/assets/chat-client.mjs';

const local = {node_id:'local',role_id:'default'};
const peer = {node_id:'peer',role_id:'default'};
const draft = {conversation_id:'',transfer:{id:'draft',variant:'preview',offset:0}};

async function openClient(t) {
  let receive;
  const sent = [], denied = [];
  const client = conversationClient(
    {subscribe(fn) {receive=fn;return ()=>{};}},
    {post(kind,body) {sent.push(body);}}, ()=>{}, ()=>{}, address=>denied.push(address));
  t.after(()=>client.dispose());
  const reply = (entry,response={}) => receive({kind:'chat_result',id:entry.id,reply:{response}});
  const hello = client.call('hello');
  reply(sent.shift(),{target:local});
  await hello;
  return {client,sent,reply,denied};
}

test('reopening joins only matching pending directory and inbox reads, never completed results',async t=>{
  const {client,sent,reply} = await openClient(t);
  const page = () => client.listFor(peer,0,'','current');
  const first = page(), inbox = client.inbox(peer);
  const history = client.call('history',{conversation_id:'a'});
  for (let i=0;i<3;i++) {
    client.pause();
    client.resume();
    assert.equal(page(),first);
  }
  const nextInbox = client.inbox(peer);
  assert.equal(sent.length,3);
  const nextHistory = client.call('history',{conversation_id:'a'});
  assert.equal(sent.length,4);
  reply(sent[0],{conversations:[{id:'topic'}]});
  reply(sent[1],{inbox:{unread_count:2}});
  reply(sent[2]);
  reply(sent[3]);
  await Promise.all([history,nextHistory]);
  assert.equal((await first).conversations[0].id,'topic');
  assert.equal((await inbox).unread_count,2);
  assert.equal((await nextInbox).unread_count,2);
  const requests = [client.inbox(peer),page(),client.listFor(peer,50,'','current'),client.listFor(peer,0,'','former'),
    client.listFor({...peer,role_id:'other'},0,'','current')];
  assert.equal(sent.length,9);
  for (const entry of sent.slice(4)) reply(entry);
  await Promise.all(requests);
});

test('changed membership invalidates both reads and late denials, failures are not cached',async t=>{
  const {client,sent,reply,denied} = await openClient(t);
  const page = () => client.listFor(peer,0);
  const previous = [page(),client.inbox(peer)];
  client.pause();
  client.invalidateDirectory();
  client.resume();
  const fresh = [page(),client.inbox(peer)];
  assert.equal(sent.length,4);
  reply(sent[0],{error:{code:'forbidden'}});
  reply(sent[1],{inbox:{unread_count:9}});
  for (const old of previous) await assert.rejects(old,{code:'switched'});
  assert.deepEqual(denied,[]);
  assert.equal(page(),fresh[0]);
  reply(sent[2],{error:{code:'unavailable'}});
  reply(sent[3],{inbox:{unread_count:1}});
  await assert.rejects(fresh[0],{code:'unavailable'});
  assert.equal((await fresh[1]).unread_count,1);
  const retry = page();
  assert.equal(sent.length,5);
  client.choose(peer.node_id);
  await assert.rejects(retry,{code:'switched'});
  const switched = page();
  assert.equal(sent.length,6);
  reply(sent[5]);
  await switched;
});

test('denying a remote page invalidates its older inbox without affecting another node or a fresh read',async t=>{
  const {client,sent,reply,denied} = await openClient(t);
  const inbox = () => client.inbox({node_id:peer.node_id,role_id:''});
  const old = inbox(), page = client.listFor(peer,0), other = client.listFor(local,0);
  reply(sent[1],{error:{code:'forbidden'}});
  await assert.rejects(page,{code:'forbidden'});
  const fresh = inbox();
  assert.equal(client.listFor(local,0),other);
  assert.equal(sent.length,4);
  reply(sent[0],{inbox:{unread_count:9}});
  await assert.rejects(old,{code:'forbidden'});
  assert.deepEqual(denied,[peer]);
  reply(sent[2],{conversations:[{id:'allowed'}]});
  reply(sent[3],{inbox:{unread_count:1}});
  assert.equal((await other).conversations[0].id,'allowed');
  assert.equal((await fresh).unread_count,1);
});

test('an inaccessible topic does not dismiss a different role on the same node',async t=>{
  const {client,sent,reply,denied} = await openClient(t);
  client.choose(peer.node_id);
  const extra = {...peer,role_id:'extra'};
  const page = client.listFor(extra,0);
  const history = client.call('history',{conversation_id:'closed'});
  reply(sent[1],{error:{code:'forbidden',message_key:'err.peer.chat_denied'}});
  await assert.rejects(history,{code:'forbidden'});
  assert.deepEqual(denied,[peer]);
  assert.equal(client.listFor(extra,0),page);
  reply(sent[0],{conversations:[{id:'allowed'}]});
  assert.equal((await page).conversations[0].id,'allowed');
});

test('a draft preview gets one separate slot for every chunk even at full shared capacity',async t=>{
  const {client,sent,reply} = await openClient(t);
  const read = fields => client.call('image_read',fields);
  const busy = {notDispatched:true,messageKey:'quickinput.client.busy'};
  const shared = Array.from({length:4},()=>client.call('results'));
  for (const variant of ['thumbnail','original','pixel']) {
    await assert.rejects(read({transfer:{...draft.transfer,variant}}),busy);
  }
  await assert.rejects(read({...draft,conversation_id:'topic'}),busy);
  const first = read(draft);
  await assert.rejects(read(draft),busy);
  for (let i=0;i<4;i++) shared.push(client.call('cancel',{operation_id:String(i)}));
  await assert.rejects(client.call('cancel'),busy);
  assert.equal(sent.length,9);
  reply(sent[4],{media:{next:24576}});
  const offset = (await first).media.next;
  const second = read({transfer:{...draft.transfer,offset}});
  assert.equal(sent.at(-1).chat.transfer.offset,offset);
  reply(sent.at(-1),{error:{code:'invalid_image'}});
  await assert.rejects(second,{code:'invalid_image'});
  const retry = read(draft);
  reply(sent.at(-1),{media:{done:true}});
  assert.ok((await retry).media.done);
  for (const entry of sent.filter(m=>m.chat.action!=='image_read')) reply(entry);
  await Promise.all(shared);
});
