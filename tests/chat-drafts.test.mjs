import test from 'node:test';
import assert from 'node:assert/strict';

import {setLocale} from '../internal/quickinput/assets/i18n.mjs';
import {harness, A, B, flush} from './chat-ui-fixture.mjs';

setLocale('zh-CN');

test('a new draft has no durable conversation until the first message',async()=>{
  const h=harness();
  try {
    h.setRunning(false); await h.open();h.setDraft('draft intended for conversation A');
    await h.elements.get('chat-new').fire('click');await flush();
    const created=h.requests.filter(request=>request.action==='create');
    assert.equal(created.length,0,'new conversation was created without asking to keep/discard the existing draft');
  } finally {h.close();}
});

test('switching between new and existing conversations leaves each draft with its own chat',async t=>{
  const h=harness();
  t.after(h.close);
  h.setRunning(false);await h.open();h.setDraft('original');
  await h.elements.get('chat-new').fire('click');await flush();
  assert.equal(h.editor.snapshot().text,'');
  assert.equal(h.elements.get('chat-conversation-name').textContent,'新对话');
  assert.equal(h.requests.filter(request=>request.action==='create').length,0);
  h.setDraft('in new chat');
  await h.elements.get('chat-history').fire('click');await flush();
  const list = h.elements.get('chat-conversations');
  await list.children.find(item=>item.textContent.includes('排查网络延迟')).fire('click');await flush();
  assert.equal(h.editor.snapshot().text,'original');
  await h.elements.get('chat-new').fire('click');await flush();
  assert.equal(h.editor.snapshot().text,'in new chat');
  await h.editor.submit();await flush();
  assert.equal(h.requests.filter(request=>request.action==='create').length,1);
});

test('history selection preserves an unsent draft and reports it in the list',async t=>{
  const h=harness();
  t.after(h.close);
  h.setRunning(false);await h.open();h.setDraft('keep here');
  const history = h.elements.get('chat-history'), list = h.elements.get('chat-conversations');
  await history.fire('click');await flush();
  await list.children[1].fire('click');await flush();
  assert.equal(h.editor.snapshot().text,'');
  assert.ok(h.requests.some(request=>request.action==='history' && request.conversation_id===B));
  await history.fire('click');await flush();
  assert.match(list.children[0].textContent,/草稿.*keep here/);
  await list.children[0].fire('click');await flush();
  assert.equal(h.editor.snapshot().text,'keep here');
});

test('failed conversation creation leaves the composer intact without an unsent bubble',async()=>{
  const h=harness();
  try {
    h.restore('');h.setRunning(false);h.override('list',()=>({conversations:[]}));h.hold('create');
    h.bridge.emit({kind:'focus'});await flush();h.setDraft('first conversation');
    const submitted=h.editor.submit();await flush();
    assert.equal(h.editor.snapshot().text,'first conversation');
    assert.doesNotMatch(h.elements.get('chat-messages').textContent,/first conversation/);
    assert.equal(h.requests.filter(r=>r.action==='submit').length,0);
    h.reply('create',{error:{code:'rejected',message:'creation failed'}});await submitted;
    assert.equal(h.editor.snapshot().text,'first conversation');
    assert.doesNotMatch(h.elements.get('chat-messages').textContent,/消息未送达/);
    assert.match(h.elements.get('chat-status').textContent,/creation failed/);
  } finally {h.close();}
});

test('rejected sends and late accepted receipts preserve a newer composer draft',async()=>{
  for(const accepted of [false,true]) {
    const h=harness();
    try {
      h.setRunning(false);await h.open();h.setDraft('original');h.hold('submit');
      const revision=h.editor.snapshot().revision;
      const submitted=h.editor.submit();await flush();
      assert.equal(h.editor.snapshot().text,'');h.setDraft('new draft');
      h.reply('submit',accepted?{}:{error:{code:'rejected',message:'rejected'},turn:undefined},accepted?{clear_sequence:revision}:{});
      await submitted;
      assert.equal(h.editor.snapshot().text,'new draft');
    } finally {h.close();}
  }
});

test('unknown delivery restores the untouched composer only after authoritative rejection',async()=>{
  const h=harness();
  try {
    h.setRunning(false);await h.open();h.setDraft('recover on rejection');h.hold('submit');
    const submitted=h.editor.submit();await flush();
    const op=h.requests.find(r=>r.action==='submit').operation_id;
    const unknown={id:'unknown-turn',operation_id:op,conversation_id:A,delivery:'unknown',run:'unknown'};
    h.reply('submit',{error:{code:'unavailable',message:'confirmation lost'},turn:unknown});await submitted;
    assert.equal(h.editor.snapshot().text,'');
    h.override('reconcile',()=>({turn:{...unknown,delivery:'rejected',run:'failed'}}));
    await h.tick();
    assert.equal(h.editor.snapshot().text,'recover on rejection');
    assert.equal(h.requests.filter(r=>r.action==='submit').length,1);
  } finally {h.close();}
});

test('external chat commit keeps the conversation it was instructed to use', async () => {
  const h = harness(true);
  try {
    await h.open();
    await h.elements.get('chat-new').fire('click');
    await flush();
    assert.equal(h.panel.liveTarget().conversation_id, '');
    h.hold('prepare');
    h.setDraft('for new conversation');
    const pendingCommit = h.panel.submitLive('agent-operation-000001', '');
    await flush();
    assert.equal(h.panel.liveTarget().ready, false);
    await assert.rejects(h.panel.submitLive('agent-operation-000002', A), {code:'busy'});
    h.reply('prepare', {conversation:{id:B, state:'creating'}});
    await pendingCommit;
    await flush();
    assert.equal(h.panel.liveTarget().conversation_id, B);
    await assert.rejects(h.panel.submitLive('agent-operation-000003', A), {code:'conflict'});
    assert.equal(h.requests.filter(r => r.action === 'enqueue').length, 1);
    assert.equal(h.requests.find(r => r.action === 'enqueue').automation, true);
  } finally { h.close(); }
});
