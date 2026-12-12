import {test} from 'node:test';
import assert from 'node:assert/strict';
import {uploadImage,imageBlob} from '../internal/quickinput/assets/chat-images.mjs';
import {visibleMessage} from '../internal/executor/chatbridge/projection.mjs';
import {ChatOutbox} from '../internal/quickinput/assets/chat-outbox.mjs';
import {groupMessageBlocks,buildTimelineEntries} from '../internal/quickinput/assets/chat-tool-group.mjs';

test('image bytes travel in offset-checked chunks separately from the prompt',async()=>{
  const bytes=Buffer.alloc(50000, 0xce);
  const image={id:'attachment_0123456789',name:'diffuse.tga'};
  let offset=0;
  const result=await uploadImage(async(action,{transfer:t})=>{
    assert.equal(action,'image_upload');
    assert.equal(t.offset,offset);
    if (!offset) assert.equal(t.name,image.name);
    else assert.equal(t.id,image.id);
    const chunk=Buffer.from(t.data,'base64');
    assert.ok(chunk.length<=24576);
    assert.deepEqual(chunk,bytes.subarray(offset,offset+chunk.length));
    offset+=chunk.length;
    return {media:{id:image.id,next:offset,image:t.final?image:null}};
  },new File([bytes],image.name));
  assert.equal(result.id,image.id);
  const blob=await imageBlob(async(action,{transfer:t,conversation_id})=>{
    assert.equal(action,'image_read');
    assert.equal(conversation_id,'conversation');
    const chunk=bytes.subarray(t.offset,t.offset+24576);
    const next=t.offset+chunk.length;
    return {media:{id:image.id,data:chunk.toString('base64'),next,done:next===bytes.length}};
  },'conversation',image.id,'original');
  assert.deepEqual(Buffer.from(await blob.arrayBuffer()),bytes);
});

test('image only messages stay visible and order survives tools and history',()=>{
  const id='ac48ff09-8be8-415d-9450-93ad2a4736ce';
  const user=visibleMessage({role:'user',content:'',__openclaw:{id,media:[{kind:'image',url:'private'}]}});
  assert.deepEqual(user.blocks,[{type:'image'}]);
  const reply=visibleMessage({role:'assistant',__openclaw:{id,runId:id},content:[
    {type:'toolCall',id:'abc',name:'read_image',arguments:{}},
    {type:'image',artifactId:'artifact_managed_image_'+id,url:'private'},
    {type:'text',text:'note'},
  ]});
  assert.ok(!JSON.stringify(reply).includes('private'));
  assert.deepEqual(groupMessageBlocks(reply.blocks).map(s=>s.type),['tool-group','image','text']);
  assert.deepEqual(buildTimelineEntries([reply]).map(e=>e.type),['tool-group','message']);
  assert.equal(visibleMessage({role:'assistant',__openclaw:{id},content:[{type:'image',url:'https://example.org/x.png'}]}),null);
});

test('image-only outbox merges by turn and survives queue recreation',()=>{
  const outbox=new ChatOutbox();
  outbox.queued({kind:'send',operation_id:'one',conversation_id:'x',images:[{id:'asset'}],state:'queued',
    turn:{operation_id:'one',id:'turn',conversation_id:'x',delivery:'queued'}});
  assert.equal(outbox.merge([],'x')[0].blocks[0].image.id,'asset');
  const persisted=[{role:'user',id:'msg',turn_id:'turn',blocks:[{type:'image',image:{id:'asset'}}]}];
  outbox.reconcile(persisted,'x');
  assert.equal(outbox.merge(persisted,'x').length,1);
  assert.equal(outbox.merge([],'x').length,0);
});

import {describeImage,saveOriginal,textureOptions} from '../internal/quickinput/assets/image-viewer.mjs';

test('channel selection is stable across chunks and original export uses a chosen file',async()=>{
  let metadata;
  const blob=await imageBlob(async(_,{transfer})=>{
    assert.equal(transfer.channel,'a');
    return {media:{id:'i',image:{name:'n.dds',format:'dds',texture:'BC5',width:8,height:8,mips:4},
      next:transfer.offset+1,done:transfer.offset===1,data:'QA=='}};
  },'conv','i','preview',()=>true,{channel:'a'},m=>{metadata=m;});
  assert.equal(blob.size,2);
  assert.match(describeImage(metadata),/BC5.*8 × 8.*4 MIP/);
  const order=[];
  await saveOriginal(async ({suggestedName})=>{
    order.push(suggestedName);
    return {createWritable:()=>({write:b=>order.push(b),close:()=>order.push('closed')})};
  },metadata,async()=>{order.push('read'); return 'source';});
  assert.deepEqual(order,['n.dds','read','source','closed']);
});

test('texture preview exposes only present cube faces and reduces depth per mip',()=>{
  const options=textureOptions({mips:4,depth:16,faces:33,layers:2,hdr:true},2);
  assert.deepEqual(options.mip,[0,1,2,3]);
  assert.deepEqual(options.face,['+X','-Z']);
  assert.deepEqual(options.layer,[0,1]);
  assert.deepEqual(options.slice,[0,1,2,3]);
  assert.equal(options.exposure[16],0);
  assert.deepEqual(textureOptions({},0).exposure,[]);
});

test('failed managed image delivery keeps a placeholder without runtime details',()=>{
  const id='ac48ff09-8be8-415d-9450-93ad2a4736ce';
  const failure={type:'attachment_error',attachment:{kind:'image',code:'delivery-failed',label:'private.png'}};
  const project=content=>visibleMessage({role:'assistant',__openclaw:{id},content});
  assert.deepEqual(project([failure])?.blocks,[{type:'image'}]);
  const mixed=project([{type:'text',text:'first'},failure,{type:'text',text:'last'}]);
  assert.deepEqual(mixed.blocks.map(b=>b.type),['text','image','text']);
  assert.ok(!JSON.stringify(mixed).includes('private'));
  assert.equal(project([{...failure,attachment:{kind:'audio'}}]),null);
});
