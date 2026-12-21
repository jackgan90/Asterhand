import test from 'node:test';
import assert from 'node:assert/strict';
import {harness, flush, target} from './chat-ui-fixture.mjs';
import {setLocale} from '../internal/quickinput/assets/i18n.mjs';

const peer = {node_id:'peer-node-0002', role_id:'default', name:'Studio'};
const incoming = {shared:true, source_node_id:peer.node_id, updated_at:'2026-12-15T10:00:00Z'};
const before = {...incoming, id:'before', title:'Previous project', past_membership:true, access_closed:true, unread:true};
const after = {...incoming, id:'after', title:'Current project', access_closed:true};
const other = {...before, id:'other', title:'Other team', source_node_id:'former-peer-002', source_node_name:'Garden', unread:false};
const privateChat = {id:'private', title:'Local notes'};
const outgoing = {id:'remote', title:'Outbound', shared:true, source_node_id:target.node_id};

async function sidebar(t) {
  setLocale('zh-CN');
  const h = harness(true, (elements, Node) => {
    elements.set('chat-unread', new Node());
    const media = new Node();
    media.matches = true;
    window.matchMedia = () => media;
  });
  t.after(h.close);
  h.restore('');
  h.setRunning(false);
  h.get = id => h.elements.get('chat-' + id);
  h.click = async id => {await h.get(id).fire('click'); await flush();};
  h.select = async (id, value) => {h.get(id).value = value; await h.get(id).fire('change'); await flush();};
  h.mode = async mode => {
    const radio = h.get('membership-' + mode);
    radio.checked = true;
    await radio.fire('change');
    await flush();
  };
  h.list = h.get('conversations');
  h.reads = () => h.requests.filter(r => r.action === 'list');
  h.override('hello', () => ({nodes:[target,peer]}));
  h.override('inbox', () => ({inbox:{unread_count:1}}));
  h.override('list', r => ({target:r.target, conversations:r.target.node_id !== target.node_id ? [outgoing] :
    [before, after, other, privateChat].filter(row =>
      (!r.relation_node_id || (row.source_node_id || target.node_id) === r.relation_node_id) &&
      (!r.membership || Boolean(row.past_membership) === (r.membership === 'former')))}));
  await h.open();
  await h.click('filter');
  return h;
}

test('membership and device filters separate two memberships without changing the draft', async t => {
  const h = await sidebar(t);
  assert.match(h.list.textContent, /退组前/);
  h.setDraft('draft still here');
  await h.select('relation', peer.node_id);
  assert.equal(h.list.children.length, 3);
  const start = h.reads().length;
  await h.mode('former');
  assert.deepEqual(h.reads().slice(start).map(r => [r.target.node_id,r.membership,r.relation_node_id]),
    [[target.node_id,'former',peer.node_id]]);
  assert.equal(h.list.children.length, 1);
  assert.match(h.list.textContent, /Previous project.*退组前/);
  assert.match(h.list.children[0].getAttribute('aria-label'), /退组前/);
  await h.click('filter');
  assert.equal(h.get('filter').textContent,'只看退组');
  await h.click('filter');
  await h.mode('current');
  assert.equal(h.get('relation').value,peer.node_id);
  assert.equal(h.list.children.length, 2);
  assert.match(h.list.textContent, /Current project/);
  assert.match(h.list.textContent, /Outbound/);
  assert.ok(!h.reads().some(r => r.target.node_id === peer.node_id && r.membership));
  await h.mode('all');
  assert.equal(h.list.children.length, 3);
  assert.equal(h.editor.snapshot().text,'draft still here');
  assert.equal(h.panel.liveTarget().conversation_id,'');
  assert.ok(!h.requests.some(r => ['mark_read','enqueue'].includes(r.action)));
});

test('former chats clear incompatible choices, preserve search and unread, and skip new drafts', async t => {
  const h = await sidebar(t);
  await h.select('relation', target.node_id);
  await h.mode('former');
  assert.equal(h.get('relation').value, '');
  assert.ok(!h.get('relation').children.some(option => option.value === target.node_id));
  assert.match(h.get('relation').textContent,/Garden/);
  assert.equal(h.list.children.length, 2);
  await h.click('unread-only');
  h.get('search').value = 'project';
  await h.get('search').fire('input');
  assert.equal(h.list.children.length, 1);
  await h.mode('current');
  assert.equal(h.list.children.length, 0);
  await h.select('role', peer.node_id);
  await h.mode('former');
  assert.equal(h.get('role').value, '');
  assert.equal(h.get('search').value, 'project');
  assert.equal(h.get('unread-only').getAttribute('aria-pressed'), 'true');
  assert.equal(h.list.children.length, 1);
  await h.select('relation', other.source_node_id);
  assert.match(h.list.textContent,/本机没有符合条件的退组前会话/);
});

test('changing membership while the list loads never paints rows cached or returned for another scope', async t => {
  const h = await sidebar(t);
  h.hold('list');
  await h.mode('former');
  assert.equal(h.list.children.length, 0);
  await h.mode('current');
  h.reply('list');
  await flush();
  assert.doesNotMatch(h.list.textContent, /Previous project|Other team/);
  h.reply('list');
  h.reply('list');
  await flush();
  assert.match(h.list.textContent, /Current project/);
  assert.doesNotMatch(h.list.textContent, /退组前/);
});

test('the header unread shortcut widens a former membership search to both hosts', async t => {
  const h = await sidebar(t);
  await h.resultTick(120);
  await h.mode('former');
  await h.select('relation', peer.node_id);
  h.get('search').value = 'previous';
  await h.get('search').fire('input');
  const start = h.reads().length;
  await h.click('unread');
  assert.equal(h.get('membership-all').checked, true);
  assert.equal(h.get('relation').value, '');
  assert.equal(h.get('search').value, '');
  assert.equal(h.get('unread-only').getAttribute('aria-pressed'), 'true');
  assert.deepEqual(h.reads().slice(start).map(r => [r.target.node_id, r.membership]),
    [[target.node_id, undefined], [peer.node_id, undefined]]);
});

test('reopening the sidebar shares pending pages and unread polls, then refreshes after completion', async t => {
  const h = await sidebar(t);
  h.hold('list');
  h.hold('inbox');
  const start = h.reads().length;
  const polls = [];
  async function reopen() {
    h.bridge.emit({kind:'visibility',visible:false});
    h.bridge.emit({kind:'visibility',visible:true});
    h.bridge.emit({kind:'focus'});
    await flush();
    polls.push(h.resultTick(120));
    await flush();
  }
  await reopen();
  await reopen();
  await reopen();
  assert.deepEqual(h.reads().slice(start).map(r=>r.target.node_id),[target.node_id,peer.node_id]);
  assert.deepEqual(h.requests.filter(r=>r.action==='inbox').map(r=>r.target.node_id),[target.node_id,peer.node_id]);
  h.reply('list',{conversations:[{...privateChat,title:'Fresh result'}]});
  h.reply('list');
  h.reply('inbox',{inbox:{unread_count:0}});
  h.reply('inbox',{inbox:{unread_count:0}});
  await Promise.all(polls);
  assert.match(h.list.textContent,/Fresh result/);
  await reopen();
  assert.equal(h.reads().length,start+4);
  assert.equal(h.requests.filter(r=>r.action==='inbox').length,4);
  h.reply('list');
  h.reply('list');
  h.reply('inbox');
  h.reply('inbox');
  await Promise.all(polls);
});

for (const compact of [false,true]) test(`a slow list catches up after an unread change in ${compact ? 'quick input' : 'chat'} and a reopen`, async t => {
  const h = await sidebar(t);
  h.override('inbox',()=>({inbox:{unread_count:0}}));
  await h.resultTick(120);
  h.hold('list');
  const peerReads = () => h.reads().filter(r=>r.target.node_id===peer.node_id).length;
  const start = peerReads();
  async function reopen() {
    h.bridge.emit({kind:'visibility',visible:false});
    h.bridge.emit({kind:'visibility',visible:true});
    await flush();
  }
  await reopen();
  h.reply('list'); // local page
  await flush();
  if (compact) await h.click('expand');
  const latest = {...outgoing,id:'new-topic',title:'New topic',activity_seq:2,unread:true,target:peer};
  h.override('inbox',r=>({inbox:r.target.node_id===peer.node_id ?
    {unread_count:1,latest} : {unread_count:0}}));
  await h.resultTick(120);
  await reopen();
  if (compact) await h.click('expand');
  assert.equal(peerReads(),start+1);
  h.reply('list'); // old remote snapshot
  h.reply('list'); // new local page
  await flush();
  assert.equal(peerReads(),start+2);
  h.reply('list',{conversations:[latest,outgoing]});
  await flush();
  assert.match(h.list.textContent,/New topic/);
  await h.resultTick(120);
  assert.equal(peerReads(),start+2);
});

test('a late page cannot restore titles after an inbox denial on the same pairing', async t => {
  const h = await sidebar(t);
  await h.select('role',peer.node_id);
  h.hold('list');
  async function reopen() {
    h.bridge.emit({kind:'visibility',visible:false});
    h.bridge.emit({kind:'visibility',visible:true});
    await flush();
  }
  await reopen();
  const start = h.reads().length;
  assert.match(h.list.textContent,/Outbound/);
  h.override('inbox', r => r.target.node_id === peer.node_id ? {error:{code:'forbidden'}} : {inbox:{unread_count:0}});
  await reopen();
  await h.resultTick(120);
  assert.doesNotMatch(h.list.textContent,/Outbound/);
  h.reply('list');
  await flush();
  assert.doesNotMatch(h.list.textContent,/Outbound/);
  assert.equal(h.reads().length,start);
  await reopen();
  assert.doesNotMatch(h.list.textContent,/Outbound/);
  h.reply('list',{error:{code:'forbidden'}});
  await flush();
  assert.equal(h.reads().length,start+1);
});

test('revoking node chat invalidates all its roles even when only one role has replied', async t => {
  const h = await sidebar(t);
  h.override('hello', () => ({nodes:[target,{...peer,roles:[{role_id:'default'},{role_id:'extra'}]}]}));
  h.override('inbox', r => ({inbox:{unread_count:Number(r.target.node_id===peer.node_id)}}));
  h.bridge.emit({kind:'focus'});
  await flush();
  await h.resultTick(120);
  assert.equal(h.get('unread').hidden,false);
  h.hold('list');
  h.hold('inbox');
  h.bridge.emit({kind:'visibility',visible:false});
  h.bridge.emit({kind:'visibility',visible:true});
  await flush();
  h.reply('list'); // local page, allowing the second remote role to start
  await flush();
  assert.deepEqual(h.reads().slice(-2).map(r=>r.target.role_id),['default','extra']);
  const poll = h.resultTick(120);
  await flush();
  h.reply('inbox'); // local inbox
  const denied = {error:{code:'forbidden',message_key:'err.peer.chat_denied'}};
  h.reply('list',denied);
  await flush();
  assert.doesNotMatch(h.list.textContent,/Outbound/);
  assert.equal(h.get('unread').hidden,true);
  h.reply('list',{conversations:[{...outgoing,title:'Old extra title'}]});
  h.reply('inbox',denied);
  await poll;
  assert.doesNotMatch(h.list.textContent,/Outbound|Old extra title/);
  assert.match(h.list.textContent,/Local notes/);
});

test('a rejoin invalidates even an in-flight local page with the same filter', async t => {
  const h = await sidebar(t);
  h.hold('list');
  await h.mode('former');
  const start = h.reads().length;
  h.override('hello', () => ({nodes:[target,{...peer,history_scope:'new-membership'}]}));
  // Focus refreshes the directory without cancelling the earlier list read.
  h.bridge.emit({kind:'focus'});
  await flush();
  assert.equal(h.reads().length, start + 1);
  h.reply('list', {conversations:[other]});
  await flush();
  assert.doesNotMatch(h.list.textContent, /Other team/);
  h.reply('list', {conversations:[before]});
  await flush();
  assert.match(h.list.textContent, /Previous project/);
});

test('a former device on an older page remains selectable with an existing device filter', async t => {
  const h = await sidebar(t);
  const former = {node_id:'old-studio-0001', name:'Older studio'};
  h.override('list', r => ({
    target:r.target,
    former_sources:r.membership === 'current' ? undefined :
      {[former.node_id]:former.name, [other.source_node_id]:other.source_node_name},
    conversations:r.membership === 'current' ? [] : r.relation_node_id === former.node_id ?
      [{...before, source_node_id:former.node_id, source_node_name:former.name}] :
      Array.from({length:50}, (_,i) => ({...other, id:'item-' + i})),
  }));
  await h.mode('former');
  const devices = h.get('relation');
  assert.match(devices.textContent, /Older studio/);
  assert.ok(!devices.children.some(el => el.value === peer.node_id));
  await h.select('relation', former.node_id);
  assert.equal(h.list.children.length, 1);
  assert.match(h.list.textContent, /Previous project.*Older studio/);
  assert.match(devices.textContent, /Garden/);
  await h.mode('current');
  assert.equal(h.list.children.length, 0);
  assert.equal(devices.value, former.node_id);
  assert.match(devices.textContent, /Older studio/);
});
