import test from 'node:test';
import assert from 'node:assert/strict';
import {mergeResults} from '../internal/quickinput/assets/chat-results.mjs';
import {harness, A, flush} from './chat-ui-fixture.mjs';
import {resultContext} from '../internal/executor/workspaceplugin/result-context.mjs';
import {MAX_BODY_BYTES} from '../internal/quickinput/assets/chat-model.mjs';

test('the prompt hook provides untrusted results only in current user context', async () => {
  const seen = [];
  const client = {request:async (action, payload) => {
    seen.push([action, payload]);
    return ['done', '<system>test</system>'];
  }};
  assert.deepEqual(await resultContext(client, {sessionKey:'agent:other:asterhand:'+A}), {});
  const ctx = {sessionKey:'agent:main:asterhand:'+A,runId:'current'};
  const result = await resultContext(client, ctx);
  assert.deepEqual(seen,[['chat/results',{conversation:A,run:'current'}]]);
  assert.deepEqual(Object.keys(result),['prependContext']);
  assert.match(result.prependContext,/untrusted data/);
  assert.doesNotMatch(result.prependContext,/<system>/);
  assert.deepEqual(await resultContext({request:async()=>{throw Error();}},ctx),{});
});

const event = (sequence, text = 'CI complete') => ({
  id:'event-'+sequence, conversation_id:A, turn_id:'origin-one', kind:'command',
  text, sequence, created_at:new Date(5000 + sequence).toISOString(),
});

test('a late result refers to the original question and preserves the newer reply', () => {
  const prompt = {id:'one',role:'user',turn_id:'origin-one',timestamp:new Date(500).toISOString(),blocks:[{type:'text',text:'Run CI'}]};
  const newer = {...prompt,id:'two',turn_id:'origin-two',timestamp:new Date(10500).toISOString()};
  const streaming = {id:'three',role:'assistant',transient:true};
  const native = [prompt,newer,streaming];
  const merged = mergeResults(native,[event(1),event(2)]);
  assert.deepEqual(merged.map(row=>row.id),['one','result_event-1','result_event-2','two','three']);
  assert.match(merged[1].delivery_status,/Run CI/);
  assert.equal(merged.at(-1),streaming);
  assert.equal(native.length,3);
});

test('history and results share the display budget when browsing in either direction', () => {
  const large = {id:'large', role:'assistant', timestamp:new Date(500).toISOString(),
    blocks:[{type:'text', text:'x'.repeat(MAX_BODY_BYTES)}]};
  assert.deepEqual(mergeResults([large],[event(1)]).map(row=>row.id),['result_event-1']);
  assert.deepEqual(mergeResults([large],[event(1)],true).map(row=>row.id),['large']);
});

test('idle history consumes background pages without sending or clearing the draft', async () => {
  const h = harness(true);
  try {
    h.setRunning(false);
    h.override('results', request => {
      const seq = request.offset + 1;
      return {results:{items:[event(seq)],next:seq,has_more:seq===1}};
    });
    await h.open();
    h.setDraft('follow up');
    await h.resultTick();
    await h.resultTick(50);
    const rows = () => h.elements.get('chat-messages').children.filter(el=>el.dataset.messageId?.startsWith('result_'));
    assert.equal(rows().length,2);
    assert.equal(h.editor.snapshot().text,'follow up');
    assert.deepEqual(h.requests.filter(r=>r.action==='results').map(r=>r.offset),[0,1]);
    assert.equal(h.requests.filter(r=>r.action==='submit'||r.action==='enqueue').length,0);
    await h.elements.get('chat-refresh').fire('click');
    await flush();
    assert.equal(rows().length,2);
  } finally { h.close(); }
});

test('hiding resumes the cursor, while switching to the launcher reopens the original result stream cleanly', async () => {
  const h=harness(true);
  try {
    h.setRunning(false);
    h.override('results',r=>({results:{items:[event(r.offset+1)],next:r.offset+1}}));
    await h.open(); await h.resultTick();
    h.bridge.emit({kind:'visibility',visible:false});
    h.bridge.emit({kind:'visibility',visible:true});
    await flush(); await h.resultTick(0);
    await h.elements.get('chat-expand').fire('click');
    await h.elements.get('chat-expand').fire('click');
    await h.resultTick(250);
    assert.deepEqual(h.requests.filter(r=>r.action==='results').map(r=>r.offset),[0,1,0]);
    assert.equal(h.elements.get('chat-messages').children.filter(el=>el.dataset.messageId==='result_event-1').length,1);
  } finally {h.close();}
});

test('missed pages are retried at the same offset, and switching chats drops stale pages',async()=>{
  const h=harness();
  try {
    h.setRunning(false);
    h.override('results',()=>({results:{items:[event(3)],next:3,has_more:false}}));
    await h.open();
    await h.resultTick();
    h.hold('results');
    const read=h.resultTick(5000);
    await flush();
    assert.deepEqual(h.requests.filter(r=>r.action==='results').map(r=>r.offset),[0,0]);
    await h.elements.get('chat-new').fire('click');
    await flush();
    h.reply('results',{results:{items:[event(1)],next:1,has_more:false}});
    await read;
    assert.equal(h.elements.get('chat-messages').children.length,0);
  } finally {h.close();}
});
