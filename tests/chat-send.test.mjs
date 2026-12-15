import test from 'node:test';
import assert from 'node:assert/strict';

import {setLocale} from '../internal/quickinput/assets/i18n.mjs';
import {harness, A, B, flush} from './chat-ui-fixture.mjs';

setLocale('zh-CN');

test('pre-send bubble appears before receipt and merges with native history without duplicate or node replacement',async()=>{
  const h=harness();
  try {
    h.setRunning(false);await h.open();h.setDraft('visible immediately');h.hold('submit');
    const submitted=h.editor.submit();await flush();
    const rows=h.elements.get('chat-messages');
    const preview=rows.children.find(row=>row.textContent.includes('visible immediately'));
    assert.ok(preview,'no local bubble while waiting for receipt');
    assert.equal(h.editor.snapshot().text,'','submitted text is still visible in the composer');
    const operation=h.requests.find(request=>request.action==='submit').operation_id;
    const accepted={id:'sent-turn',operation_id:operation,conversation_id:A,delivery:'accepted',run:'running',user_message_id:'native-user'};
    h.override('history',()=>({turn:accepted,page:{messages:[{id:'native-user',role:'user',turn_id:'sent-turn',blocks:[{type:'text',text:'visible immediately'}]}]}}));
    h.reply('submit',{turn:accepted});await submitted;await flush();
    assert.equal(rows.children.filter(row=>row.textContent.includes('visible immediately')).length,1);
    assert.equal(rows.children[0],preview,'native confirmation replaced the bubble DOM identity');
    assert.doesNotMatch(rows.textContent,/发送成功|发送失败|待确认/);
  } finally {h.close();}
});

test('sending keeps one reply status across old history, receipt, preparation and generation', async () => {
  const h = harness();
  try {
    h.setRunning(false); await h.open(); h.setDraft('one stable wait');
    h.hold('submit'); h.hold('history');
    const submitted = h.editor.submit(); await flush();
    const status = h.elements.get('chat-status');
    assert.equal(status.textContent, '正在回复...');
    const refreshing = h.elements.get('chat-refresh').fire('click'); await flush();
    h.reply('history'); await refreshing; await flush(); // Previous completed turn arrives during this send.
    assert.equal(status.textContent, '正在回复...');
    const operation = h.requests.find(request => request.action === 'submit').operation_id;
    const next = {id: 'next-turn', operation_id: operation, conversation_id: A,
      delivery: 'accepted', run: 'pending', persistence: 'pending'};
    h.reply('submit', {turn: next}); await flush();
    assert.equal(status.textContent, '正在回复...');
    h.reply('history', {turn: next}); await submitted;
    assert.equal(status.textContent, '正在回复...');
    h.override('reconcile', () => ({turn: {...next, run: 'running'}}));
    await h.tick(); assert.equal(status.textContent, '正在回复...');
    h.override('reconcile', () => ({turn: {...next, run: 'completed', persistence: 'saved'}}));
    const finished = h.tick(); await flush();
    h.reply('history', {turn: {...next, run: 'completed', persistence: 'saved'}});
    await finished; assert.equal(status.textContent, '');
  } finally { h.close(); }
});

test('durable receipt before transcript insertion keeps the same bubble without a delivery warning', async () => {
  const h = harness();
  try {
    h.setRunning(false); await h.open(); h.setDraft('pending native transcript'); h.hold('submit');
    const submitted = h.editor.submit(); await flush();
    const rows = h.elements.get('chat-messages'), status = h.elements.get('chat-status');
    const preview = rows.children.at(-1);
    const operation = h.requests.find(request => request.action === 'submit').operation_id;
    const accepted = {id: 'queued-turn', operation_id: operation, conversation_id: A,
      delivery: 'accepted', run: 'running', persistence: 'pending'};
    h.override('history', () => ({turn: accepted, page: {messages: []}}));
    h.reply('submit', {turn: accepted}); await submitted;
    assert.equal(status.textContent, '正在回复...');
    assert.deepEqual(rows.children, [preview]);
    assert.equal(preview.children.length, 2, 'receipt inserted a temporary delivery-status row');
    assert.doesNotMatch(rows.textContent, /核对|待确认|失败/);
    const confirmed = {...accepted, user_message_id: 'native-user'};
    h.override('history', () => ({turn: confirmed, page: {messages: [{id: 'native-user', role: 'user',
      turn_id: accepted.id, blocks: [{type: 'text', text: 'pending native transcript'}]}]}}));
    await h.elements.get('chat-refresh').fire('click');
    assert.equal(status.textContent, '正在回复...');
    assert.deepEqual(rows.children, [preview]);
    assert.equal(preview.children.length, 2);
  } finally { h.close(); }
});

test('cold connection and new conversation never flash internal stages after send', async () => {
  const h = harness();
  try {
    h.setRunning(false); h.setDraft('first send');
    h.restore('');
    h.override('list', () => ({conversations: []}));
    h.hold('hello'); h.hold('create'); h.hold('submit');
    h.bridge.emit({kind: 'focus'}); await flush();
    const status = h.elements.get('chat-status'), label = status.children[0], changes = [];
    Object.defineProperty(label, 'textContent', {
      get() { return this._text; },
      set(value) { this._text = String(value); this.children = []; changes.push(this._text); },
    });
    await h.editor.submit();
    h.reply('hello'); await flush();
    assert.equal(h.editor.snapshot().text, 'first send');
    assert.equal(h.requests.some(request => request.action === 'create'), false);
    changes.length = 0;
    const submitted = h.editor.submit(); await flush();
    assert.equal(status.textContent, '正在回复...');
    h.reply('create'); await flush();
    assert.equal(status.textContent, '正在回复...');
    const operation = h.requests.find(request => request.action === 'submit').operation_id;
    const completed = {id: 'new-turn', operation_id: operation, conversation_id: B,
      delivery: 'accepted', run: 'completed', persistence: 'saved'};
    h.override('history', () => ({turn: completed, page: {messages: []}}));
    h.reply('submit', {turn: completed}); await submitted;
    assert.deepEqual(changes, ['正在回复', '']);
    assert.equal(status.textContent, '');
  } finally { h.close(); }
});

test('rejected sends attach an error to the local bubble and keep the draft',async()=>{
  const h=harness();
  try {
    h.setRunning(false);await h.open();h.setDraft('keep my text');h.hold('submit');
    const submitted=h.editor.submit();await flush();
    h.reply('submit',{error:{code:'rejected',message:'request rejected'},turn:undefined});await submitted;
    assert.match(h.elements.get('chat-messages').textContent,/keep my text[\s\S]*消息未送达/);
    assert.equal(h.editor.snapshot().text,'keep my text');
  } finally {h.close();}
});

test('Enter and Send preserve a cold draft until the target has been restored',async()=>{
  const h=harness();
  try {
    h.setRunning(false);h.hold('hello');h.hold('submit');h.setDraft('cold startup');
    h.bridge.emit({kind:'focus'});
    await h.editor.submit();await flush();
    assert.equal(h.elements.get('chat-send').disabled,true);
    assert.doesNotMatch(h.elements.get('chat-messages').textContent,/cold startup/);
    assert.equal(h.editor.snapshot().text,'cold startup');
    assert.equal(h.requests.filter(r=>r.action==='hello').length,1);
    assert.equal(h.requests.filter(r=>r.action==='submit').length,0);
    h.reply('hello');await flush();
    assert.equal(h.requests.filter(r=>r.action==='submit').length,0);
    const submitted=h.editor.submit();await flush();
    assert.equal(h.requests.filter(r=>r.action==='submit').length,1);
    h.reply('submit');await submitted;
  } finally {h.close();}
});

test('unknown delivery keeps its original identity through reconciliation and does not permit duplicate send',async()=>{
  const h=harness();
  try {
    h.setRunning(false);await h.open();h.setDraft('confirm original');h.hold('submit');
    const submitted=h.editor.submit();await flush();
    const op=h.requests.find(r=>r.action==='submit').operation_id;
    const unknown={id:'unknown-turn',operation_id:op,conversation_id:A,delivery:'unknown',run:'unknown'};
    h.reply('submit',{error:{code:'unavailable',message:'confirmation lost'},turn:unknown});await submitted;
    assert.match(h.elements.get('chat-messages').textContent,/送达待确认/);
    assert.equal(h.editor.snapshot().text,'');
    await h.editor.submit();
    assert.equal(h.requests.filter(r=>r.action==='submit').length,1);
    const accepted={...unknown,delivery:'accepted',run:'completed',user_message_id:'confirmed-user',assistant_message_id:'confirmed-assistant'};
    const page={messages:[{id:'confirmed-user',role:'user',turn_id:'unknown-turn',blocks:[{type:'text',text:'confirm original'}]}]};
    h.override('reconcile',()=>({turn:accepted}));h.override('history',()=>({turn:accepted,page}));
    await h.tick();
    assert.equal(h.requests.find(r=>r.action==='reconcile').operation_id,op);
    assert.equal(h.elements.get('chat-messages').children.length,1);
    assert.doesNotMatch(h.elements.get('chat-messages').textContent,/待确认|失败/);
  } finally {h.close();}
});
