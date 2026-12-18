import test from 'node:test';
import assert from 'node:assert/strict';
import {harness, flush, target, A, B} from './chat-ui-fixture.mjs';
import {setLocale} from '../internal/quickinput/assets/i18n.mjs';
import {participants, targetKey} from '../internal/quickinput/assets/chat-participants.mjs';
import {conversationClient} from '../internal/quickinput/assets/chat-client.mjs';

const local = {...target, name:'Dev B', roles:[{role_id:'default', name:'', default:true}]};
const peer = {node_id:'peer-node-0002', name:'Dev A', roles:local.roles};
const received = {id:A, title:'Incoming CI', shared:true, source_node_id:peer.node_id, updated_at:'2026-12-13T09:00:00Z'};
const outgoing = {id:B, title:'Other direction', shared:true, source_node_id:local.node_id, updated_at:'2026-12-13T08:00:00Z'};
const personal = {id:'private-chat', title:'Private', updated_at:'2026-12-13T07:00:00Z'};
const message = (id, role, author_kind, author_node_id) => ({id, role, author_kind, author_node_id, blocks:[{type:'text', text:id}]});
const history = [
  message('from-a', 'user', 'user', peer.node_id),
  message('from-b', 'user', 'user', local.node_id),
  message('b-reply', 'assistant', 'assistant', local.node_id),
  message('delegation', 'user', 'agent', peer.node_id),
  message('legacy', 'user', 'unknown'),
  message('legacy-node', 'user', 'unknown', peer.node_id),
];

function dialog(t, {initial = '', incoming = received} = {}) {
  setLocale('zh-CN');
  const h = harness(true);
  t.after(() => h.close());
  h.restore(initial);
  h.setRunning(false);
  h.get = id => h.elements.get(id);
  h.click = async id => {await h.get(id).fire('click'); await flush();};
  h.filter = async (id, value) => {h.get(id).value = value; await h.get(id).fire('change'); await flush();};
  h.override('hello', () => ({nodes:[local,peer]}));
  h.override('peer_hello', req => ({target:req.target}));
  h.override('list', req => ({target:req.target, conversations:req.target.node_id === peer.node_id ? [outgoing] :
    req.relation_node_id === local.node_id ? [personal] : req.relation_node_id ? [incoming] : [incoming,personal]}));
  const meta = req => req.conversation_id === incoming.id ? incoming : req.conversation_id === personal.id ? personal : outgoing;
  h.override('select', req => req.conversation_id ? {conversation:meta(req)} : {});
  h.override('history', req => ({conversation:meta(req), page:{messages:history}, turn:null}));
  return h;
}

test('fresh sessions ignore recent incoming chats; relation filters cover both hosts without changing the draft', async t => {
  const h = dialog(t);
  await h.open();
  assert.equal(h.panel.liveTarget().conversation_id, '');
  assert.equal(h.requests.some(r => r.action === 'history'), false);
  h.setDraft('mine only');
  await h.click('chat-history');
  const list = h.get('chat-conversations');
  assert.equal(list.children.length, 3);
  assert.match(list.children[0].textContent, /^Incoming CI/);
  assert.match(list.children[1].textContent, /^Other direction/);
  assert.doesNotMatch(list.textContent, /共享/);
  assert.match(list.children[2].textContent, /^Private/);
  await h.filter('chat-relation', peer.node_id);
  assert.equal(list.children.length, 2);
  assert.match(list.children[0].textContent, /Dev A.*Dev B/);
  assert.match(list.children[1].textContent, /Dev B.*Dev A/);
  const requests = h.requests.filter(r => r.action === 'list').slice(-2);
  assert.deepEqual(requests.map(r => [r.target.node_id, r.relation_node_id]), [[local.node_id,peer.node_id],[peer.node_id,undefined]]);
  assert.equal(h.requests.some(r => r.action === 'peer_hello'), false);
  await list.children[0].fire('click'); await flush();
  assert.equal(h.editor.snapshot().text,'');
  assert.equal(h.panel.liveTarget().conversation_id, A);
  await h.click('chat-history');
  await h.filter('chat-relation', local.node_id);
  assert.equal(list.children.length, 2);
  assert.match(list.textContent, /Private.*仅本机/);
  await list.children[0].fire('click');await flush();
  assert.equal(h.get('chat-panel').hidden, false);
  assert.equal(h.get('chat-sidebar').hidden, true);
  assert.equal(h.editor.snapshot().text,'mine only');
  assert.equal(h.panel.liveTarget().conversation_id, '');
});

test('the footer cannot offer participation while a restored chat is still resolving', async t => {
  const h = dialog(t, {initial:A});
  h.hold('select');
  h.hold('history');
  await h.open();
  assert.equal(h.get('chat-participants').hidden, true);
  assert.equal(h.get('chat-join').hidden, true);
  assert.equal(h.get('chat-send').disabled, true);
  h.reply('select');
  await flush();
  assert.equal(h.get('chat-join').hidden, false);
  assert.equal(h.get('chat-send').disabled, true);
});

test('viewing incoming chat identifies writers and requires explicit participation on each visit', async t => {
  const h = dialog(t, {initial:A});
  await h.open();
  assert.equal(h.get('chat-send').disabled, true);
  assert.equal(h.get('chat-join').hidden, false);
  assert.equal(h.get('chat-audience').textContent, '由 Dev B 执行 · 查看与审批');
  const labels = h.get('chat-messages').children.map(article => article.children[0].textContent);
  assert.deepEqual(labels, ['你（Dev A）', '你（Dev B）', '助手(Dev B)', '助手(Dev A)', '来源未记录', 'Dev A']);
  h.setDraft('pending');
  await h.editor.submit();
  assert.equal(h.requests.some(r => r.action === 'enqueue'), false);
  await h.click('chat-join');
  assert.equal(h.get('chat-send').disabled, false);
  assert.equal(h.get('chat-join').hidden, true);
  assert.match(h.get('chat-audience').textContent, /以你（Dev B）身份发言/);
  assert.equal(h.panel.liveTarget().ready, false, 'automation cannot inherit the operator’s join');
  await assert.rejects(h.panel.submitLive('external-agent', A), {code:'busy'});
  assert.equal(h.requests.some(r => r.action === 'enqueue'), false);
  await h.editor.submit(); await flush();
  const req = h.requests.find(r => r.action === 'enqueue');
  assert.equal(req.join_shared, true);
  assert.equal(req.automation, undefined);
  assert.equal(req.target.node_id, local.node_id);
  assert.equal(req.conversation_id, A);
  h.bridge.emit({kind:'visibility', visible:false});
  h.bridge.emit({kind:'focus'}); await flush();
  assert.equal(h.get('chat-send').disabled, true);
  await h.choose(local.node_id);
  assert.equal(h.panel.liveTarget().conversation_id, '');
  assert.equal(h.get('chat-join').hidden, true);
  assert.equal(h.get('chat-audience').textContent, '仅本机');
  assert.equal(h.get('chat-send').disabled, false);
});

test('switching to a chat on the other host binds its exact recipient and never joins as a local reviewer', async t => {
  const h = dialog(t);
  await h.open();
  await h.click('chat-history');
  await h.get('chat-conversations').children[1].fire('click'); await flush();
  assert.equal(h.panel.liveTarget().remote, true);
  assert.equal(h.panel.liveTarget().conversation_id, B);
  assert.match(h.get('chat-route').textContent, /Dev A/);
  assert.equal(h.get('chat-audience').textContent, '由 Dev A 执行');
  assert.equal(h.get('chat-join').hidden, true);
  h.setDraft('for Dev A');
  await h.editor.submit(); await flush();
  const req = h.requests.find(r => r.action === 'enqueue');
  assert.deepEqual(req.target, {node_id:peer.node_id,role_id:'default'});
  assert.equal(req.conversation_id, B);
  assert.equal(req.join_shared, undefined);
});

test('closed shares cannot be joined; an unavailable endpoint never hides incoming history', async t => {
  const closed = {...received, access_closed:true};
  const h = dialog(t, {incoming:closed});
  await h.open();
  h.override('list', req => req.target.node_id === local.node_id ? {conversations:[closed]} : {error:{code:'unavailable'}});
  await h.click('chat-history');
  assert.match(h.get('chat-list-status').textContent, /Dev A/);
  assert.equal(h.get('chat-list-retry').hidden, false);
  const list = h.get('chat-conversations');
  assert.equal(list.children.length, 1);
  await list.children[0].fire('click'); await flush();
  assert.equal(h.get('chat-join').hidden, true);
  await h.click('chat-join');
  assert.equal(h.get('chat-send').disabled, true);
  assert.equal(h.get('chat-audience').textContent, '共享已结束，仅可查看历史');
  await h.choose(local.node_id);
  assert.equal(h.get('chat-audience').textContent, '仅本机');
  assert.equal(h.get('chat-send').disabled, false);
});

test('permission changes on refresh preserve the draft and require joining again after access resumes', async t => {
  const incoming = {...received, access_closed:false};
  const h = dialog(t, {initial:A, incoming});
  await h.open();
  await h.click('chat-join');
  h.setDraft('inbound only');
  incoming.access_closed = true;
  await h.click('chat-refresh');
  assert.equal(h.get('chat-send').disabled, true);
  assert.equal(h.get('chat-join').hidden, true);
  assert.equal(h.editor.snapshot().text, 'inbound only');
  incoming.access_closed = false;
  await h.click('chat-refresh');
  assert.equal(h.get('chat-join').hidden, false);
  await h.editor.submit();
  assert.equal(h.requests.some(r => r.action === 'enqueue'), false);
  await h.click('chat-join');
  await h.editor.submit(); await flush();
  assert.equal(h.requests.find(r => r.action === 'enqueue').join_shared, true);
});

for (const other of [true, false]) test('remote replies can only be stopped by their initiating node, other=' + other, async t => {
  const h = dialog(t);
  await h.open();
  h.queueState.active = {conversation_id:B, operation_id:'op-stop', id:'turn-id', run:'running', delivery:'accepted',
    author_node_id:other ? peer.node_id : local.node_id};
  await h.click('chat-history');
  await h.get('chat-conversations').children[1].fire('click'); await flush();
  assert.equal(h.get('chat-stop').hidden, false);
  assert.equal(h.get('chat-stop').disabled, other);
  await h.click('chat-stop');
  assert.equal(h.requests.some(r => r.action === 'cancel'), !other);
});

test('offline target recovery can still select local shared conversations and never redirects text silently', async t => {
  const h = dialog(t);
  await h.open();
  h.override('peer_hello', r => r.target.node_id === peer.node_id ? {error:{code:'unavailable'}} : {target});
  await h.choose(peer.node_id);
  assert.equal(h.get('chat-send').disabled, true);
  h.setDraft('for the disconnected node');
  await h.click('chat-history');
  await h.get('chat-conversations').children.find(row => row.textContent.includes('Incoming CI')).fire('click'); await flush();
  assert.equal(h.editor.snapshot().text, '');
  assert.equal(h.panel.liveTarget().remote, false);
  assert.equal(h.panel.liveTarget().conversation_id, A);
  assert.equal(h.editor.snapshot().text, '');
  assert.equal(h.get('chat-join').hidden, false);
  assert.equal(h.get('chat-send').disabled, true);
});

test('directory reads do not apply clear receipts or replace the foreground queue; role is part of the address', async () => {
  let receive;
  const requests=[], envelopes=[], receipts=[];
  const client=conversationClient({subscribe(fn){receive=fn;return ()=>{};}},{post(_kind,body){requests.push(body);}},
    msg => envelopes.push(msg), msg => receipts.push(msg));
  const resolve = extras => receive({kind:'chat_result',id:requests.at(-1).id,reply:{response:{target},...extras}});
  const hello=client.call('hello');
  resolve(); await hello;
  const directory=client.listFor({node_id:peer.node_id,role_id:'default'}, 0);
  resolve({clear_sequence:999,clear_image_ids:['keep']}); await directory;
  assert.equal(envelopes.length, 1);
  assert.equal(receipts.length, 0);
  assert.equal(client.node, local.node_id);
  const people=participants(client);
  people.populate([local,peer]);
  assert.equal(people.targets().length, 2);
  client.choose(local.node_id,'future');
  assert.notEqual(targetKey(people.current()),targetKey(target));
  assert.equal(client.remote, false);
  assert.equal(client.role, 'future');
  client.dispose();
});
