import test from 'node:test';
import assert from 'node:assert/strict';
import {harness, flush, target, A, B} from './chat-ui-fixture.mjs';
import {setLocale} from '../internal/quickinput/assets/i18n.mjs';

const localNode = {...target, name:'家中客厅PC', roles:[{role_id:'default', name:'灵素', default:true}]};
const remoteA = {node_id:'peer-work-pc', name:"Jack's working PC", roles:[{role_id:'default', name:'默认助手', default:true}]};
const remoteB = {node_id:'peer-lab-pc', name:'Lab PC', roles:[{role_id:'default', name:'实验助手', default:true}]};
const localChat = {id:A, title:'本地话题', updated_at:'2026-12-27T08:00:00Z'};
const sharedIncoming = {id:'shared-in-1', title:'跨机协同', shared:true, source_node_id:remoteA.node_id, updated_at:'2026-12-26T10:00:00Z'};
const remoteChat = {id:B, title:'公司电脑任务', shared:true, source_node_id:localNode.node_id, updated_at:'2026-12-27T09:00:00Z'};

function setup(t, {nodes = [localNode, remoteA], wide = true} = {}) {
  setLocale('zh-CN');
  const h = harness(true, (elements, Node) => {
    const unread = new Node();
    unread.hidden = true;
    elements.set('chat-unread', unread);
    if (wide) {
      const media = new Node();
      media.matches = true;
      window.matchMedia = () => media;
    }
  });
  t.after(() => h.close());
  h.restore('');
  h.setRunning(false);
  h.get = id => h.elements.get(id);
  h.click = async id => { await h.get(id).fire('click'); await flush(); };
  h.filter = async (id, value) => { h.get(id).value = value; await h.get(id).fire('change'); await flush(); };
  h.calls = action => h.requests.filter(r => r.action === action);
  h.override('hello', () => ({nodes}));
  h.override('peer_hello', req => ({target:req.target}));
  h.override('list', req => ({
    target:req.target,
    conversations: req.target.node_id === localNode.node_id
      ? (req.relation_node_id === remoteA.node_id ? [sharedIncoming] : req.relation_node_id === remoteB.node_id ? [] : [localChat, sharedIncoming])
      : [remoteChat],
  }));
  h.override('inbox', () => ({inbox:{unread_count:0}}));
  return h;
}

test('Tailscale offline hint skips passive list, @ recent, and inbox dials while showing a calm footer', async t => {
  const h = setup(t, {nodes:[localNode, {...remoteA, reachable:'offline'}]});
  await h.open();
  await h.resultTick(120);

  // Zero network calls should hit the peer marked offline by the network layer.
  const remoteListCalls = h.calls('list').filter(r => r.target?.node_id === remoteA.node_id);
  const remoteInboxCalls = h.calls('inbox').filter(r => r.target?.node_id === remoteA.node_id);
  assert.equal(remoteListCalls.length, 0);
  assert.equal(remoteInboxCalls.length, 0);

  // Local rows render immediately; compact footer indicates offline peer.
  assert.equal(h.get('chat-conversations').children.length, 2);
  assert.equal(h.get('chat-list-footer').hidden, false);
  assert.equal(h.get('chat-list-footer').dataset.tone, 'offline');
  assert.equal(h.get('chat-list-status').textContent, "Jack's working PC 离线");
  assert.equal(h.get('chat-list-retry').hidden, false);
  assert.equal(h.get('chat-list-retry').title, '重新检查');

  // Filter dropdown labels the offline peer, and @ picker skips loadRecent for it.
  const offlineOpt = h.get('chat-relation').children.find(opt => opt.value === remoteA.node_id);
  assert.equal(offlineOpt?.textContent, "与 Jack's working PC 的对话（离线）");

  await h.click('chat-new');
  const remoteRow = h.get('chat-role-list').children.find(row => row.children[0].dataset.address === remoteA.node_id);
  assert.equal(remoteRow?.dataset.offline, 'true');
  assert.match(remoteRow?.textContent || '', /离线/);
  assert.equal(h.calls('list').filter(r => r.target?.node_id === remoteA.node_id).length, 0);

  // Relocalizing to English updates footer, retry tooltip, filter option, and role tag in place.
  setLocale('en-US');
  h.panel.relocalize();
  assert.equal(h.get('chat-list-status').textContent, "Jack's working PC offline");
  assert.equal(h.get('chat-list-retry').title, 'Check again');
  assert.equal(h.get('chat-relation').children.find(opt => opt.value === remoteA.node_id)?.textContent, "Chats with Jack's working PC (offline)");
  assert.match(h.get('chat-role-list').children.find(row => row.children[0].dataset.address === remoteA.node_id)?.textContent || '', /Offline/);
});

test('hide and restore refreshes quietly without re-hitting cooling offline peers or resetting scroll', async t => {
  const h = setup(t);
  h.override('list', req => req.target.node_id === localNode.node_id
    ? {target:req.target, conversations:[localChat]}
    : {error:{code:'unavailable'}});
  await h.open();
  assert.equal(h.calls('list').filter(r => r.target?.node_id === remoteA.node_id).length, 1);
  assert.equal(h.get('chat-list-footer').dataset.tone, 'offline');

  const list = h.get('chat-conversations');
  list.scrollTop = 42;
  h.bridge.emit({kind:'visibility', visible:false});
  h.bridge.emit({kind:'focus'});
  await flush();

  // Scroll stays intact, local refreshes silently, and cooling offline peer is skipped.
  assert.equal(list.scrollTop, 42);
  assert.equal(h.calls('list').filter(r => r.target?.node_id === remoteA.node_id).length, 1);
  assert.equal(h.get('chat-list-status').textContent, "Jack's working PC 离线");
});

test('multi-role offline peer short-circuits sibling roles and manual retry recovers cleanly', async t => {
  const multiRolePeer = {
    node_id: remoteA.node_id,
    name: remoteA.name,
    roles: [
      {role_id:'default', name:'默认助手', default:true},
      {role_id:'r_0000000000000001', name:'架构师'},
      {role_id:'r_0000000000000002', name:'审校员'},
    ],
  };
  let remoteOnline = false;
  const h = setup(t, {nodes:[localNode, multiRolePeer]});
  h.override('list', req => {
    if (req.target.node_id === localNode.node_id) return {target:req.target, conversations:[localChat]};
    if (!remoteOnline) return {error:{code:'unavailable'}};
    return {target:req.target, conversations:req.target.role_id === 'default' ? [remoteChat] : []};
  });
  await h.open();

  // Only the first role probed the node; the remaining two roles short-circuited.
  assert.equal(h.calls('list').filter(r => r.target?.node_id === remoteA.node_id).length, 1);
  assert.equal(h.get('chat-list-footer').hidden, false);

  // Manual retry bypasses cooldown, spins while checking, and hides footer once recovered.
  remoteOnline = true;
  h.hold('list');
  const retryClick = h.click('chat-list-retry');
  await flush();
  assert.equal(h.get('chat-list-retry').disabled, true);
  assert.equal(h.get('chat-list-retry').dataset.spinning, 'true');
  h.reply('list'); await flush();
  h.reply('list'); await flush();
  h.reply('list'); await flush();
  await retryClick;

  assert.equal(h.get('chat-list-footer').hidden, true);
  assert.equal(h.get('chat-list-status').textContent, '');
  assert.equal(h.get('chat-list-retry').hidden, true);
  assert.equal(h.get('chat-list-retry').disabled, false);
  assert.equal(h.get('chat-conversations').children.length, 2);
});

test('filtering an offline peer shows contextual footer or calm empty state; multiple offline nodes summarize cleanly', async t => {
  const h = setup(t, {nodes:[localNode, {...remoteA, reachable:'offline'}, {...remoteB, reachable:'offline'}]});
  await h.open();

  // Multiple offline peers summarize cleanly in the footer with full list in tooltip.
  assert.equal(h.get('chat-list-status').textContent, '2 台设备离线');
  assert.match(h.get('chat-list-status').title, /Jack's working PC/);
  assert.match(h.get('chat-list-status').title, /Lab PC/);

  // Filtering remoteA keeps local shared rows and explains local-only history in footer.
  await h.filter('chat-relation', remoteA.node_id);
  assert.equal(h.get('chat-conversations').children.length, 1);
  assert.equal(h.get('chat-list-status').textContent, "Jack's working PC 离线 · 仅本机记录");

  // Filtering remoteB (which has zero local shared rows) displays a calm offline empty message.
  await h.filter('chat-relation', remoteB.node_id);
  assert.equal(h.get('chat-conversations').children.length, 0);
  assert.equal(h.get('chat-conversations').textContent, 'Lab PC 当前不在线');
  assert.equal(h.get('chat-list-footer').hidden, false);
  assert.equal(h.get('chat-list-retry').hidden, false);
});

test('Tailscale online transition via directory refresh auto-recovers sidebar without manual retry', async t => {
  let nodes = [localNode, {...remoteA, reachable:'offline'}];
  const h = setup(t, {nodes});
  h.override('hello', () => ({nodes}));
  await h.open();
  assert.equal(h.get('chat-list-footer').hidden, false);
  assert.equal(h.calls('list').filter(r => r.target?.node_id === remoteA.node_id).length, 0);

  // Remote PC boots up -> Tailscale drops offline hint -> focus directory refresh auto-loads remote history.
  nodes = [localNode, {...remoteA}];
  h.bridge.emit({kind:'visibility', visible:false});
  h.bridge.emit({kind:'focus'});
  await flush();

  assert.equal(h.calls('list').filter(r => r.target?.node_id === remoteA.node_id).length, 1);
  assert.equal(h.get('chat-list-footer').hidden, true);
  assert.equal(h.get('chat-conversations').children.length, 3);
});

test('forbidden remote peer does not show retry button and displays permission empty state when filtered', async t => {
  const h = setup(t);
  h.override('list', req => req.target.node_id === localNode.node_id
    ? {target:req.target, conversations: req.relation_node_id ? [] : [localChat]}
    : {error:{code:'forbidden', message_key:'err.peer.chat_denied'}});
  await h.open();

  assert.equal(h.get('chat-list-footer').hidden, true);
  assert.equal(h.get('chat-list-retry').hidden, true);

  // Inbox poll also skips forbidden peer.
  await h.resultTick(120);
  assert.equal(h.calls('inbox').filter(r => r.target?.node_id === remoteA.node_id).length, 0);

  // Explicitly filtering that node explains permission rather than offline.
  await h.filter('chat-relation', remoteA.node_id);
  assert.equal(h.get('chat-conversations').textContent, '对方未开放聊天历史访问');
  assert.equal(h.get('chat-list-retry').hidden, true);
});

test('local history failure keeps error tone and visible retry button', async t => {
  const h = setup(t, {nodes:[localNode]});
  h.override('list', () => ({error:{code:'unavailable'}}));
  await h.open();

  assert.equal(h.get('chat-list-footer').hidden, false);
  assert.equal(h.get('chat-list-footer').dataset.tone, 'error');
  assert.match(h.get('chat-list-status').textContent, /家中客厅PC/);
  assert.equal(h.get('chat-list-retry').hidden, false);
});
