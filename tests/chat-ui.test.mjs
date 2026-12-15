import test from 'node:test';
import assert from 'node:assert/strict';

import {setLocale} from '../internal/quickinput/assets/i18n.mjs';
import {harness, A, message, flush} from './chat-ui-fixture.mjs';

setLocale('zh-CN');

test('connection label is independent of queue, reply status and conversation selection', async () => {
  const h = harness(true);
  try {
    h.override('connect', () => ({connection:'connecting'}));
    await h.open();
    const label = h.elements.get('chat-connection');
    assert.equal(label.textContent, '连接中');
    assert.equal(label.dataset.state, 'connecting');
    await h.connectionTick();
    assert.equal(label.textContent, '已连接');
    h.setDraft('hello'); await h.editor.submit(); await flush();
    const reply = h.elements.get('chat-status').textContent;
    h.override('connection', () => ({connection:'unavailable', busy:false}));
    await h.connectionTick();
    assert.equal(label.textContent, '无法连接');
    assert.equal(label.dataset.state, 'unavailable');
    assert.equal(h.elements.get('chat-status').textContent, reply);
    assert.equal(h.elements.get('chat-send').disabled, false);
    await h.elements.get('chat-stop').fire('click'); await flush();
    assert.equal(label.textContent, '无法连接');
    await h.elements.get('chat-new').fire('click'); await flush();
    assert.equal(label.textContent, '无法连接');
  } finally { h.close(); }
});

test('expanding before hello finishes connects with the resolved target and no credential failure detail', async () => {
  const h = harness(true);
  try {
    h.hold('hello');
    h.override('connect', () => ({connection:'unavailable'}));
    await h.open();
    assert.equal(h.elements.get('chat-connection').textContent, '连接中');
    h.reply('hello', {can_send:false}); await flush();
    assert.equal(h.requests.filter(request => request.action === 'connect').length, 1);
    assert.equal(h.elements.get('chat-connection').textContent, '无法连接');
    assert.equal(h.elements.get('chat-connection').getAttribute('title'), null);
  } finally { h.close(); }
});

test('empty expanded chat connects once; visibility stops polling and discards delayed snapshots', async () => {
  const h = harness(true);
  try {
    h.setRunning(false);
    h.restore('');
    h.override('list', () => ({conversations:[]}));
    await h.open();
    assert.equal(h.elements.get('chat-connection').textContent, '已连接');
    assert.equal(h.requests.filter(request => request.action === 'connect').length, 1);
    assert.ok(!h.requests.some(request => ['create','prepare','submit','enqueue'].includes(request.action)));
    h.hold('connection');
    const pending = h.connectionTick(); await flush();
    h.bridge.emit({kind:'visibility', visible:false});
    assert.equal(h.connectionTimers, 0);
    h.reply('connection', {connection:'unavailable'}); await pending;
    assert.equal(h.elements.get('chat-connection').textContent, '已连接');
    h.bridge.emit({kind:'focus'}); await flush();
    assert.equal(h.elements.get('chat-connection').textContent, '已连接');
    assert.equal(h.connectionTimers, 1);
    await h.elements.get('chat-expand').fire('click');
    assert.equal(h.connectionTimers, 0);
  } finally { h.close(); }
});

test('quick input stays independent of a previous active reply and reads its history only on resume', async () => {
  const h = harness();
  try {
    await h.open();
    await h.elements.get('chat-expand').fire('click'); await flush();
    const historyReads = h.requests.filter(request => request.action === 'history').length;
    h.bridge.emit({kind:'visibility', visible:false});
    await assert.rejects(h.tick(), /expected scheduled reconciliation/);
    h.setRunning(false);
    h.bridge.emit({kind:'visibility', visible:true});
    await assert.rejects(h.tick(), /expected scheduled reconciliation/);
    assert.equal(h.panel.liveTarget().conversation_id,'');
    assert.equal(h.panel.liveTarget().remote,false);
    assert.equal(h.requests.filter(request => request.action === 'history').length, historyReads);
    await h.elements.get('chat-expand').fire('click'); await flush();
    assert.equal(h.requests.filter(request => request.action === 'history').length, historyReads + 1);
  } finally { h.close(); }
});

test('finishing a reply preserves the old page currently being read',async()=>{
  const h=harness();
  try {
    await h.open();await h.elements.get('chat-older').fire('click');await flush();
    const rows=h.elements.get('chat-messages');
    assert.ok(rows.children.some(child=>child.dataset.messageId==='message-20'),'older page was not loaded');
    h.elements.get('chat-scroll').scrollTop=200;
    h.setRunning(false);await h.tick();
    assert.ok(rows.children.some(child=>child.dataset.messageId==='message-20'),'completion replaced the reader\'s older page with the latest page');
  } finally {h.close();}
});

test('collapsed focus restores metadata without loading native history',async()=>{
  const h=harness();
  try {
    h.bridge.emit({kind:'focus'});await flush();
    assert.equal(h.requests.filter(request=>request.action==='history').length,0);
    await h.elements.get('chat-expand').fire('click');await flush();
    assert.equal(h.requests.filter(request=>request.action==='history').length,1);
  } finally {h.close();}
});

test('older-page eviction preserves message identity and pixel anchor at 200 rows',async()=>{
  const h=harness();
  try {
    h.setRunning(false);h.setTotal(300);await h.open();
    for(let i=0;i<3;i++){await h.elements.get('chat-older').fire('click');await flush();}
    const rows=h.elements.get('chat-messages'),scroll=h.elements.get('chat-scroll');
    assert.equal(rows.children.length,200);
    scroll.scrollTop=200;
    const anchor=rows.children[20];
    const before=anchor.getBoundingClientRect().top;
    await h.elements.get('chat-older').fire('click');await flush();
    assert.equal(rows.children.length,200);
    assert.ok(rows.children.includes(anchor));
    assert.equal(anchor.getBoundingClientRect().top,before);
    assert.equal(scroll.scrollTop,700);
    h.setReset(true);
    await h.elements.get('chat-older').fire('click');await flush();
    assert.equal(rows.children.length,50);
    assert.equal(rows.children[0].dataset.messageId,'message-250');
    assert.ok(h.elements.get('chat-status').textContent.includes('历史已变化'));
  } finally {h.close();}
});

test('delayed history cannot undo completion or replace its page, and refreshes once released',async()=>{
  const h=harness();
  try {
    await h.open(); h.hold('history');
    const refresh=h.elements.get('chat-refresh').fire('click');await flush();
    h.setRunning(false);await h.tick();
    assert.equal(h.elements.get('chat-status').textContent,'');
    h.reply('history');await refresh;await flush();
    assert.equal(h.elements.get('chat-status').textContent,'');
    assert.equal(h.elements.get('chat-stop').hidden,true);
    assert.equal(h.elements.get('chat-send').disabled,false);
    const next=h.tick();await flush();
    h.reply('history',{page:{messages:[{...message(101),id:'final-message'}],has_more:false}});
    await next;
    assert.ok(h.elements.get('chat-messages').children.some(row=>row.dataset.messageId==='final-message'));
  } finally {h.close();}
});

test('active tool results refresh at their original position and leave an older page untouched', async () => {
  const h = harness();
  let state = 'started';
  const row = () => ({id:'mixed-message', role:'assistant', blocks:[
    {type:'text', id:'mixed-message_text_0', text:'before the tool'},
    {type:'tool', tool:{id:'call-00000000001', tool:'read', state}},
    {type:'text', id:'mixed-message_text_2', text:'after the tool'},
  ]});
  try {
    h.override('history', request => ({page:{messages:request.offset ? [message(0)] : [row()],
      cursor:'stable', next_offset:50, has_more:!request.offset}}));
    await h.open();
    const rows = h.elements.get('chat-messages');
    const body = rows.children[0].children[1], tool = body.children[1], before = body.children[0];
    state = 'completed';
    await h.tick();
    assert.equal(rows.children[0].children[1], body);
    assert.equal(body.children[0], before);
    assert.equal(body.children[1], tool);
    assert.equal(tool.dataset.state, 'completed');
    assert.ok(!h.requests.some(request => request.action === 'activities'));
    state = 'started';
    await h.elements.get('chat-refresh').fire('click'); await flush();
    await h.elements.get('chat-older').fire('click'); await flush();
    const olderRows = [...rows.children];
    const count = h.requests.filter(request => request.action === 'history').length;
    state = 'failed';
    await h.tick();
    assert.deepEqual(rows.children, olderRows);
    assert.equal(h.requests.filter(request => request.action === 'history').length, count);
    assert.equal(tool.dataset.state, 'started');
  } finally { h.close(); }
});

test('queue snapshots with a new assistant message still refresh the displayed tool history', async () => {
  const h = harness(true);
  const active = id => ({id:'queued-tool-turn',operation_id:'queued-tool-operation',conversation_id:A,
    delivery:'accepted',run:'running',persistence:'pending',assistant_message_id:id});
  try {
    h.queueState.active = active('first-tool-message');
    h.override('reconcile', () => ({turn:h.queueState.active}));
    h.override('history', () => ({turn:h.queueState.active,page:{messages:[{
      id:h.queueState.active.assistant_message_id,role:'assistant',blocks:[{
        type:'tool',tool:{id:h.queueState.active.assistant_message_id,tool:'ls',state:'completed'}}]}]}}));
    await h.open();
    assert.equal(h.elements.get('chat-messages').children[0].dataset.messageId, 'first-tool-message');
    h.queueState.active = active('second-tool-message');
    await h.tick();
    assert.equal(h.elements.get('chat-messages').children[0].dataset.messageId, 'second-tool-message');
  } finally { h.close(); }
});

function withImageOutput(h) {
  h.override('history',(_,response)=>({
    capabilities:{image_output:true},
    page:{messages:[{...message(1),turn_id:response.turn.id,truncated:true,blocks:[{type:'text',text:'preview'}]}]},
  }));
  h.override('message',()=>({fragment:{text:'full body after expansion',has_more:false}}));
}

async function readFullText(h) {
  const nodes=node=>[node,...node.children.flatMap(nodes)];
  const body=h.elements.get('chat-messages');
  const button=nodes(body).find(node=>node.tagName==='button' && node.textContent==='读取完整消息');
  assert.ok(button,body.textContent);
  await button.fire('click');await flush();
  assert.match(body.textContent,/full body after expansion/);
  return body;
}

test('opening a settled text conversation never schedules a gallery refresh',async()=>{
  const h=harness(true);
  try {
    h.setRunning(false);withImageOutput(h);
    await h.open();
    const body=await readFullText(h);
    await h.mediaTick();
    assert.match(body.textContent,/full body after expansion/);
    assert.equal(h.requests.filter(r=>r.action==='history').length,1);
  } finally { h.close(); }
});

test('a just-completed turn can receive a late image without resetting expanded text',async()=>{
  const h=harness();
  try {
    withImageOutput(h);
    await h.open();
    h.setRunning(false);await h.tick();
    const body=await readFullText(h);
    h.override('history',(_,response)=>({page:{messages:[
      {...message(1),turn_id:response.turn.id,truncated:true,blocks:[{type:'text',text:'preview'}]},
      {...message(2),turn_id:response.turn.id,blocks:[{type:'text',text:'late photo'},{type:'image'}]},
    ]}}));
    assert.ok(await h.mediaTick());
    assert.match(body.textContent,/late photo/);
    assert.match(body.textContent,/full body after expansion/);
    assert.equal(await h.mediaTick(),false);
  } finally { h.close(); }
});
