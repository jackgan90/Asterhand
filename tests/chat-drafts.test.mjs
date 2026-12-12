import test from 'node:test';
import assert from 'node:assert/strict';

import {setLocale} from '../internal/quickinput/assets/i18n.mjs';
import {harness, A, B, flush} from './chat-ui-fixture.mjs';

setLocale('zh-CN');

test('new conversation requires a decision before carrying an unsent draft to its target',async()=>{
  const h=harness();
  try {
    h.setRunning(false); await h.open();h.setDraft('draft intended for conversation A');
    await h.elements.get('chat-new').fire('click');await flush();
    const created=h.requests.filter(request=>request.action==='create');
    assert.equal(created.length,0,'new conversation was created without asking to keep/discard the existing draft');
  } finally {h.close();}
});

test('draft switch cancellation and stale discard preserve text and target',async()=>{
  const h=harness();
  try {
    h.setRunning(false);await h.open();h.setDraft('original');
    await h.elements.get('chat-new').fire('click');await flush();
    assert.equal(h.elements.get('chat-draft-decision').hidden,false);
    await h.elements.get('chat-draft-cancel').fire('click');await flush();
    assert.equal(h.editor.snapshot().text,'original');
    await h.elements.get('chat-new').fire('click');await flush();h.setDraft('newer');
    await h.elements.get('chat-draft-discard').fire('click');await flush();
    assert.equal(h.editor.snapshot().text,'newer');
    assert.equal(h.requests.filter(request=>request.action==='create').length,0);
    await h.elements.get('chat-new').fire('click');await flush();
    await h.elements.get('chat-draft-discard').fire('click');await flush();
    assert.equal(h.editor.snapshot().text,'');
    assert.equal(h.elements.get('chat-conversation-name').textContent,'新对话');
    assert.equal(h.requests.filter(request=>request.action==='create').length,0);
    h.setDraft('send after discard');await h.editor.submit();await flush();
    assert.equal(h.requests.filter(request=>request.action==='create').length,1);
  } finally {h.close();}
});

test('history selection also requires a draft decision',async()=>{
  const h=harness();
  try {
    h.setRunning(false);await h.open();h.setDraft('keep here');
    await h.elements.get('chat-history').fire('click');await flush();
    await h.elements.get('chat-conversations').children[1].fire('click');await flush();
    assert.equal(h.elements.get('chat-draft-decision').hidden,false);
    assert.equal(h.requests.filter(request=>request.action==='history' && request.conversation_id===B).length,0);
  } finally {h.close();}
});

test('first conversation creation consumes the composer and restores it on explicit creation failure',async()=>{
  const h=harness();
  try {
    h.setRunning(false);h.override('list',()=>({conversations:[]}));h.hold('create');
    h.bridge.emit({kind:'focus'});await flush();h.setDraft('first conversation');
    const submitted=h.editor.submit();await flush();
    assert.equal(h.editor.snapshot().text,'');
    assert.match(h.elements.get('chat-messages').textContent,/first conversation/);
    assert.equal(h.requests.filter(r=>r.action==='submit').length,0);
    h.reply('create',{error:{code:'rejected',message:'creation failed'}});await submitted;
    assert.equal(h.editor.snapshot().text,'first conversation');
    assert.match(h.elements.get('chat-messages').textContent,/消息未送达/);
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
  } finally { h.close(); }
});
