import test from 'node:test';
import assert from 'node:assert/strict';
import {harness, target, flush, A, B, message} from './chat-ui-fixture.mjs';
import {setLocale} from '../internal/quickinput/assets/i18n.mjs';

const peer = {node_id:'remote-node-012345678', role_id:'default'};
const pending = () => ({connection:'connecting', error:{code:'unavailable', message_key:'err.conv.runtime.starting_draft_kept'}});
const failed = () => ({error:{code:'unavailable', message_key:'err.conv.runtime.recovery_failed'}});
const reads = h => h.requests.filter(r => r.action === 'history').length;

async function open(t, remote, history) {
  setLocale('zh-CN');
  const h = harness(true);
  t.after(() => h.close());
  h.setRunning(false);
  h.override('history', history);
  if (remote) {
    h.hold('hello');
    h.override('peer_hello', () => ({target:peer}));
  }
  await h.open();
  if (remote) {
    h.reply('hello', {nodes:[target, peer]}, {selected_node_id:peer.node_id});
    await flush();
  }
  assert.equal(h.panel.liveTarget().remote, remote);
  assert.equal(h.panel.liveTarget().conversation_id, A);
  return h;
}

for (const remote of [false, true]) {
  const recipient = remote ? 'peer' : 'local';
  test(recipient + ' history restoration keeps the visible page and draft across polls and language changes', async t => {
    const h = await open(t, remote, () => ({page:{messages:[message(1)]}}));
    const label = h.elements.get('chat-connection'), rows = h.elements.get('chat-messages');
    h.setDraft('unsent');
    h.override('history', pending);
    await h.elements.get('chat-refresh').click();
    await h.connectionTick();
    assert.equal(label.dataset.state, 'connecting');
    assert.equal(label.textContent, '正在恢复会话…');
    assert.match(rows.textContent, /row 1/);
    setLocale('en-US');
    assert.equal(label.textContent, 'Restoring chat…');
    h.override('history', () => ({page:{messages:[message(2)]}}));
    await h.resultTick(1500);
    assert.match(rows.textContent, /row 2/);
    assert.equal(label.dataset.state, 'connected');
    assert.equal(h.editor.snapshot().text, 'unsent');
    assert.ok(!h.requests.some(r => ['enqueue','prepare','create','submit'].includes(r.action)));
  });

  test(recipient + ' terminal recovery failure waits for an explicit reconnect before retrying history', async t => {
    const h = await open(t, remote, pending);
    const label = h.elements.get('chat-connection'), status = h.elements.get('chat-status');
    h.setDraft('unsent');
    h.override('history', failed);
    await h.resultTick(1500);
    assert.equal(label.dataset.state, 'unavailable');
    assert.match(status.textContent, /会话恢复失败.*刷新/);
    assert.equal(reads(h), 2);
    await assert.rejects(h.resultTick(1500), /expected scheduled result read/);
    await assert.rejects(h.resultTick(2000), /expected scheduled result read/);
    h.hold('connection');
    const oldPoll = h.connectionTick();
    await flush();
    h.hold('connect');
    h.override('history', () => ({page:{messages:[message(3)]}}));
    const retry = h.elements.get('chat-refresh').click();
    await flush();
    assert.equal(label.textContent, '正在恢复会话…');
    assert.doesNotMatch(status.textContent, /恢复失败/);
    h.reply('connection');
    await oldPoll;
    assert.equal(reads(h), 2);
    h.reply('connect', {connection:'connected'});
    await retry;
    assert.equal(reads(h), 3);
    assert.equal(label.dataset.state, 'connected');
    assert.match(h.elements.get('chat-messages').textContent, /row 3/);
    assert.equal(h.editor.snapshot().text, 'unsent');
    assert.ok(!h.requests.some(r => ['enqueue','prepare','create','submit'].includes(r.action)));
  });
}

test('leaving a recovering topic discards its pending history retry and status', async t => {
  const h = await open(t, false, pending);
  await h.elements.get('chat-expand').click();
  await flush();
  assert.equal(h.panel.liveTarget().conversation_id, '');
  assert.doesNotMatch(h.elements.get('chat-connection').textContent, /恢复会话/);
  await assert.rejects(h.resultTick(1500), /expected scheduled result read/);
  assert.equal(reads(h), 1);
});

test('another topic polling its active turn preserves the recovery error', async t => {
  setLocale('zh-CN');
  const h = harness(true);
  t.after(() => h.close());
  h.queueState.active = {operation_id:'another-operation', conversation_id:B, delivery:'accepted', run:'running', persistence:'pending'};
  h.override('history', failed);
  await h.open();
  await h.tick();
  assert.match(h.elements.get('chat-status').textContent, /会话恢复失败.*刷新/);
  assert.equal(reads(h), 1);
});

test('refresh waits for a new connection after a cached startup failure', async t => {
  const h = await open(t, false, () => ({error:{code:'unavailable', message_key:'err.conv.runtime.startup_failed'}}));
  const status = h.elements.get('chat-status');
  assert.match(status.textContent, /启动失败/);
  h.hold('connection');
  const stale = h.connectionTick();
  await flush();
  h.hold('connect');
  h.override('history', () => ({page:{messages:[message(5)]}}));
  const retry = h.elements.get('chat-refresh').click();
  await flush();
  assert.equal(reads(h), 1);
  h.reply('connection', {connection:'unavailable'});
  await stale;
  assert.equal(reads(h), 1);
  h.reply('connect', {connection:'connected'});
  await retry;
  assert.equal(reads(h), 2);
  assert.doesNotMatch(status.textContent, /启动失败/);
  assert.match(h.elements.get('chat-messages').textContent, /row 5/);
});

test('a capacity retry keeps history behind explicit reconnect and reports a second failure', async t => {
  const h = await open(t, false, failed);
  let attempts = 0;
  h.override('connect', () => ++attempts === 1 ? {error:{message_key:'err.quickinput.chat_busy_retry'}} : {connection:'connecting'});
  const retry = h.elements.get('chat-refresh').click();
  await flush();
  assert.equal(reads(h), 1);
  await h.resultTick(200);
  await retry;
  assert.equal(attempts, 2);
  assert.equal(reads(h), 2);
  assert.equal(h.elements.get('chat-connection').dataset.state, 'unavailable');
  assert.match(h.elements.get('chat-status').textContent, /恢复失败/);
});

test('a hidden retry waits for a fresh connect on the next reveal', async t => {
  const h = await open(t, true, failed);
  h.hold('connect');
  const retry = h.elements.get('chat-refresh').click();
  await flush();
  h.bridge.emit({kind:'visibility', visible:false});
  await retry;
  h.reply('connect');
  await flush();
  assert.equal(reads(h), 1);
  h.override('history', () => ({page:{messages:[message(4)]}}));
  h.bridge.emit({kind:'focus'});
  await flush();
  assert.equal(reads(h), 1);
  h.reply('connect');
  await flush();
  assert.equal(reads(h), 2);
  assert.match(h.elements.get('chat-messages').textContent, /row 4/);
});
