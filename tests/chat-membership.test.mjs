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
