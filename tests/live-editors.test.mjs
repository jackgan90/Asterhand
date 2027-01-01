import test from 'node:test';
import assert from 'node:assert/strict';
import {liveEditors} from '../web/sharedassets/live-editors.mjs';
import {domFixture} from './web-fixture.mjs';
import {connectLiveInput} from '../internal/quickinput/assets/live-input.mjs';

test('window identity, target and revision guard unsaved ordinary edits without UI controls',async()=>{
  const bridge=liveEditors();let object='first',text='unfinished',saves=0;
  const slot=bridge.register({target:()=>({kind:'command',node_id:'node',command_id:object}),read:()=>({text}),apply:v=>{text=v.text;},commit:async()=>{saves++;return 'saved';}});
  const [ref]=await bridge.execute({action:'list'}),first=await bridge.execute({action:'get',editor:ref.draft_id});
  const updated=await bridge.execute({action:'update',editor:ref.draft_id,expected_revision:first.revision,content:{text:'finished'}});
  assert.equal(text,'finished');assert.equal(saves,0);
  await assert.rejects(bridge.execute({action:'commit',editor:ref.draft_id,expected_revision:first.revision}),{code:'conflict'});
  const saved=await bridge.execute({action:'commit',editor:ref.draft_id,expected_revision:updated.revision});
  assert.equal(saved.state,'saved');assert.equal(saves,1);
  object='second';await assert.rejects(bridge.execute({action:'get',editor:ref.draft_id}),{code:'editor_closed'});
  const [second]=await bridge.execute({action:'list'});slot.invalidate();
  await assert.rejects(bridge.execute({action:'get',editor:second.draft_id}),{code:'editor_closed'});
});

test('quick input reads unfinished text before chat is connected and commits without a handoff control',async t=>{
  const dom=domFixture(),previous={document:globalThis.document,window:globalThis.window};
  globalThis.document=dom.document;globalThis.window=new EventTarget();
  let listener,deliver,text='unfinished chat',sends=0;
  const bridge={subscribe(fn){listener=fn;return()=>{};}};
  const editor={liveState:()=>({text,revision:1}),replaceLive:v=>{text=v;},post:(kind,m)=>deliver({kind,reply:m.editor_reply})};
  const target={conversation_id:'local-chat',ready:false,imageRevision:0,imagesBusy:false};
  connectLiveInput(bridge,editor,{liveTarget:()=>target,submitLive:async()=>{sends++;return 'queued';}});
  t.after(()=>{window.dispatchEvent(new Event('pagehide'));Object.assign(globalThis,previous);});
  listener({kind:'init'});
  async function ask(action,extra={},error){
    const request={id:crypto.randomUUID(),action,...extra};
    // Revision digests finish asynchronously, independently of event-loop turns.
    const response=Promise.withResolvers();
    deliver=response.resolve;
    const timeout=setTimeout(()=>response.reject(new Error(`No editor reply for ${action} (${request.id})`)),5000);
    try {
      listener({kind:'editor_request',node_id:'local-node',request});
      const {kind,reply}=await response.promise;
      assert.equal(kind,'editor_reply');
      assert.equal(reply.id,request.id);
      assert.equal(reply.error,error);
      return reply.data;
    } finally {
      clearTimeout(timeout);
    }
  }
  const [row]=await ask('list'), before=await ask('get',{editor:row.draft_id});
  assert.equal(before.content.text,'unfinished chat');
  const stale={editor:row.draft_id,expected_revision:before.revision,content:{text:'stale caption'}};
  target.restricted=true;
  await ask('get',{editor:row.draft_id},'busy');
  await ask('update',stale,'busy');
  await ask('commit',stale,'busy');
  target.restricted=false;
  target.imagesBusy=true;
  await ask('update',stale,'busy');
  target.imageRevision++;
  await ask('commit',stale,'busy');
  target.imagesBusy=false;
  target.imageRevision++;
  await ask('update',stale,'conflict');
  assert.equal(text,'unfinished chat');assert.equal(sends,0);
  const current=await ask('get',{editor:row.draft_id});
  const edit=await ask('update',{editor:row.draft_id,expected_revision:current.revision,content:{text:'edited',mode:'message'}});
  assert.equal(text,'edited');assert.equal(sends,0);
  assert.equal((await ask('commit',{editor:row.draft_id,expected_revision:edit.revision,operation_id:'test-commit'})).state,'queued');
  assert.equal(sends,1);
});
