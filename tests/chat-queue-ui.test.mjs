import test from 'node:test';
import assert from 'node:assert/strict';

import {setLocale} from '../internal/quickinput/assets/i18n.mjs';
import {harness, A, B, flush} from './chat-ui-fixture.mjs';

setLocale('zh-CN');

test('startup queue accepts successive sends lazily creating the conversation without waiting for history',async()=>{
  const h=harness(true);
  try {
    h.setRunning(false);await h.open();
    h.hold('history');
    const refreshing=h.elements.get('chat-refresh').fire('click');await flush();
    await h.elements.get('chat-new').fire('click');await flush();
    assert.equal(h.elements.get('chat-conversation-name').textContent,'新对话');
    assert.equal(h.requests.filter(request=>request.action==='prepare').length,0);
    for(const text of ['first queued','second queued']){
      h.setDraft(text);await h.editor.submit();await flush();
      assert.equal(h.elements.get('chat-send').disabled,false);
      assert.equal(h.editor.snapshot().text,'');
    }
    const prepares=h.requests.filter(request=>request.action==='prepare');
    assert.equal(prepares.length,1);
    const sends=h.requests.filter(request=>request.action==='enqueue');
    assert.equal(sends.length,2);
    assert.ok(sends.every(request=>request.conversation_id===B));
    assert.notEqual(sends[0].operation_id,sends[1].operation_id);
    assert.match(h.elements.get('chat-messages').textContent,/first queued/);
    assert.match(h.elements.get('chat-messages').textContent,/second queued/);
    assert.equal(h.elements.get('chat-status').textContent,'正在回复...');
    assert.doesNotMatch(h.elements.get('chat-messages').textContent,/待发送|取回编辑|取消发送/);
    h.reply('history');await refreshing;await flush();
    assert.equal(h.elements.get('chat-conversation-name').textContent,'first queued');
  } finally {h.close();}
});

test('startup, preparation and accepted generation keep one ordinary bubble and reply status',async()=>{
  const h=harness(true);
  try {
    h.setRunning(false);await h.open();h.setDraft('one smooth message');await h.editor.submit();await flush();
    const rows=h.elements.get('chat-messages'),status=h.elements.get('chat-status');
    const bubble=rows.children.find(row=>row.textContent.includes('one smooth message'));
    const entry=h.queueState.entries.find(item=>item.kind==='send');
    const assertWaiting=()=>{
      assert.ok(rows.children.includes(bubble),'stage transition replaced the message bubble');
      assert.equal(status.textContent,'正在回复...');
      assert.equal(status.children[1].hidden,false);
      assert.doesNotMatch(bubble.textContent,/待发送|取回编辑|取消发送|正在准备/);
      assert.equal(h.elements.has('chat-queue-resume'),false);
    };
    for(const phase of ['queued','preparing','sending']) {
      entry.state=phase;
      await h.tick();assertWaiting();
      assert.equal(h.elements.get('chat-stop').hidden,true);
    }
    const accepted={...entry.turn,id:'native-turn',delivery:'accepted',run:'running',user_message_id:'native-user'};
    h.queueState.entries=[];h.queueState.active=accepted;
    h.override('queue_item',()=>({queue_item:{...entry,state:'settled',turn:accepted}}));
    h.override('reconcile',()=>({turn:accepted}));
    h.override('history',()=>({turn:accepted,page:{messages:[{id:'native-user',role:'user',blocks:[{type:'text',text:'one smooth message'}]}]}}));
    await h.tick();assertWaiting();
    assert.equal(h.elements.get('chat-stop').hidden,false);
    assert.equal(rows.children.filter(row=>row.textContent.includes('one smooth message')).length,1);
    assert.equal(h.requests.filter(request=>request.action==='enqueue').length,1);
  } finally {h.close();}
});

test('a new empty conversation does not inherit another conversation startup status',async()=>{
  const h=harness(true);
  try {
    h.setRunning(false);await h.open();h.setDraft('message for A');await h.editor.submit();await flush();
    await h.elements.get('chat-new').fire('click');await flush();
    assert.doesNotMatch(h.elements.get('chat-status').textContent,/正在回复|待发送|正在准备/);
    assert.equal(h.elements.get('chat-status').children[1].hidden,true);
    assert.doesNotMatch(h.elements.get('chat-messages').textContent,/message for A/);
  } finally {h.close();}
});

test('startup failure stays on the message without recall controls and new sends remain available',async()=>{
  const h=harness(true);
  try {
    h.setRunning(false);await h.open();await h.elements.get('chat-new').fire('click');await flush();
    h.setDraft('retain on actual failure');await h.editor.submit();await flush();
    const rows=h.elements.get('chat-messages'),status=h.elements.get('chat-status');
    assert.doesNotMatch(rows.textContent,/取回编辑|取消发送/);
    const failed=h.queueState.entries.find(item=>item.kind==='send');
    failed.state='failed';failed.turn={...failed.turn,delivery:'rejected',run:'failed'};
    h.queueState.failures=[failed];h.queueState.entries=[];
    await h.tick();
    assert.equal(status.textContent,'消息未送达');
    assert.equal(status.children[1].hidden,true);
    assert.match(rows.textContent,/retain on actual failure[\s\S]*消息未送达/);
    assert.doesNotMatch(rows.textContent,/取回编辑|取消发送|继续发送|移出队列/);
    h.setDraft('new message after failure');await h.editor.submit();await flush();
    assert.equal(status.textContent,'正在回复...');
    assert.doesNotMatch(rows.textContent,/取回编辑|取消发送/);
    assert.equal(h.requests.filter(request=>request.action==='enqueue').length,2);
  } finally {h.close();}
});

test('queued sends have no stop control and preserve delivery after hiding and new sends',async()=>{
  const h=harness(true);
  try {
    h.setRunning(false);await h.open();h.setDraft('keep while hidden');await h.editor.submit();await flush();
    assert.equal(h.elements.get('chat-stop').hidden,true);
    await h.elements.get('chat-stop').fire('click');await flush();
    assert.equal(h.requests.some(request=>request.action==='cancel'),false);
    assert.equal(h.elements.get('chat-status').textContent,'正在回复...');
    assert.doesNotMatch(h.elements.get('chat-messages').textContent,/取回编辑|取消发送/);
    h.bridge.emit({kind:'visibility',visible:false});
    h.bridge.emit({kind:'visibility',visible:true});await h.tick();
    assert.equal(h.queueState.paused,false);
    assert.match(h.elements.get('chat-messages').textContent,/keep while hidden/);
    h.setDraft('new message');await h.editor.submit();await flush();
    assert.equal(h.requests.filter(request=>request.action==='enqueue').length,2);
    assert.equal(h.requests.some(request=>['queue_pause','queue_resume','queue_cancel'].includes(request.action)),false);
  } finally {h.close();}
});

test('queue admission failure restores only the submitted draft',async()=>{
  const h=harness(true);
  try {
    h.setRunning(false);await h.open();
    h.override('enqueue',()=>({turn:null,error:{code:'queue_full',message:'待发队列已满，当前草稿已保留'}}));
    h.setDraft('overflow draft');await h.editor.submit();await flush();
    assert.equal(h.editor.snapshot().text,'overflow draft');
    assert.match(h.elements.get('chat-status').textContent,/队列已满/);
  } finally {h.close();}
});

test('stop reply targets only the accepted turn and leaves subsequent sends active',async()=>{
  const h=harness(true);
  try {
    h.setRunning(false);await h.open();h.setDraft('preserve this user message');await h.editor.submit();await flush();
    const entry=h.queueState.entries[0];
    const active={...entry.turn,delivery:'accepted',run:'running',user_message_id:'stop-user'};
    h.queueState.entries=[];h.queueState.active=active;
    h.override('queue_item',()=>({queue_item:{...entry,state:'settled',turn:active}}));
    h.override('reconcile',()=>({turn:active}));
    await h.tick();
    assert.equal(h.elements.get('chat-stop').hidden,false);
    h.hold('cancel');
    const stopped=h.elements.get('chat-stop').fire('click');await flush();
    assert.equal(h.elements.get('chat-stop').disabled,true);
    h.reply('cancel');await stopped;await flush();
    assert.equal(h.requests.find(request=>request.action==='cancel').operation_id,active.operation_id);
    assert.match(h.elements.get('chat-messages').textContent,/preserve this user message/);
    h.setDraft('next message after stop');await h.editor.submit();await flush();
    assert.equal(h.elements.get('chat-status').textContent,'正在回复...');
    assert.equal(h.elements.get('chat-stop').hidden,true);
    assert.equal(h.requests.filter(request=>request.action==='enqueue').length,2);
    assert.equal(h.requests.some(request=>['queue_pause','queue_resume','queue_cancel'].includes(request.action)),false);
  } finally {h.close();}
});

test('a running reply in another conversation does not expose its stop button',async()=>{
  const h=harness(true);
  try {
    h.setRunning(false);await h.open();
    h.queueState.active={operation_id:'other-running',conversation_id:B,delivery:'accepted',run:'running'};
    h.setDraft('message in A');await h.editor.submit();await flush();
    assert.equal(h.elements.get('chat-stop').hidden,true);
    await h.elements.get('chat-stop').fire('click');await flush();
    assert.equal(h.requests.some(request=>request.action==='cancel'),false);
  } finally {h.close();}
});

test('queue completion between polls still loads native reply history',async()=>{
  const h=harness(true);
  try {
    h.setRunning(false);await h.open();h.setDraft('fast queue');await h.editor.submit();await flush();
    const request=h.requests.find(item=>item.action==='enqueue');
    const completed={operation_id:request.operation_id,conversation_id:A,id:'fast-native-turn',delivery:'accepted',run:'completed',persistence:'saved',user_message_id:'fast-user'};
    h.queueState.entries=[];
    h.override('queue_item',()=>({queue_item:{operation_id:request.operation_id,conversation_id:A,kind:'send',state:'settled',turn:completed}}));
    h.override('history',()=>({turn:completed,page:{messages:[{id:'fast-user',role:'user',blocks:[{type:'text',text:'fast queue'}]},{id:'fast-reply',role:'assistant',blocks:[{type:'text',text:'fast reply received'}]}]}}));
    await h.tick();
    assert.match(h.elements.get('chat-messages').textContent,/fast reply received/);
    assert.equal(h.elements.get('chat-messages').children.filter(row=>row.textContent.includes('fast queue')).length,1);
    assert.equal(h.requests.filter(item=>item.action==='enqueue').length,1);
  } finally {h.close();}
});
