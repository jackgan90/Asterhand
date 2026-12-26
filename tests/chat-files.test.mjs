import test from 'node:test';
import assert from 'node:assert/strict';
import {asImage, checkAttachments, uploadFile, syncFile, downloadFile} from '../internal/quickinput/assets/chat-files.mjs';
import {ChatWindow} from '../internal/quickinput/assets/chat-model.mjs';
import {ChatOutbox} from '../internal/quickinput/assets/chat-outbox.mjs';

const original = (size,name='capture.mp4') => ({name,size,id:'file_example',kind:'file',format:'file'});
const monitor = () => ({
  positions:[], retries:0,
  update(offset){this.positions.push(offset);}, check(){},
  wait:promise=>promise, async retry(){this.retries++;},
});
const chunk = 60*1024;
const mib = 1024*1024;

test('image detection and independent original/decode quotas include mixed and empty files',()=>{
  assert.equal(asImage({name:'capture.MP4'}),false);
  assert.equal(asImage({name:'figure.DDS'}),true);
  assert.equal(asImage({name:'diagram.SVG'}),false);
  assert.equal(asImage({name:'anim.GIF'}),true);
  const large=original(1024*mib);
  checkAttachments([large,large,{size:80*mib},{size:80*mib}]);
  assert.throws(()=>checkAttachments([large,large,original(1)]),{messageKey:'err.chatfile.limit'});
  assert.throws(()=>checkAttachments([original(1024*mib+1)]),{messageKey:'err.chatfile.limit'});
  assert.throws(()=>checkAttachments([large,{size:80*mib+1}]),{messageKey:'err.chatimage.limit'});
  assert.throws(()=>checkAttachments(Array(5).fill(original(0))),{messageKey:'quickinput.file.count'});
});

test('an empty file uses a single final chunk and can be saved as zero bytes',async()=>{
  const file = original(0,'empty.log');
  const staged = [];
  const result = await uploadFile(async (action,{transfer})=>{
    assert.equal(action,'file_upload');
    assert.deepEqual(transfer,{offset:0,name:file.name,size:0,data:'',final:true});
    return {media:{id:file.id,next:0,done:true,image:file}};
  },new File([],file.name),staged,monitor());
  assert.deepEqual(result,file);
  assert.deepEqual(staged,[file.id]);
  let closed = false;
  const handle={createWritable:()=>({async close(){closed=true;}})};
  await downloadFile(async()=>({media:{id:file.id,next:0,done:true}}),'example',file,handle,monitor());
  assert.equal(closed,true);
});

for (const received of [true,false]) test('local interrupted file upload checks the authoritative offset before continuing, received='+received,async()=>{
  const file = original(2*chunk+19);
  const bytes = Uint8Array.from({length:file.size},(_,i)=>i%251);
  const chunks=[], staged=[], progress=monitor();
  let loseAck=true, saved=0;
  const reply = () => ({media:{id:file.id,next:saved,done:saved===file.size,image:saved===file.size?file:undefined}});
  await uploadFile(async (_,{transfer})=>{
    if (!transfer.data) {assert.deepEqual(transfer,{id:file.id});return reply();}
    const data=Buffer.from(transfer.data,'base64');
    assert.ok(data.length<=chunk);
    assert.equal(transfer.offset,saved);
    const interrupt = saved===chunk && loseAck;
    if (!interrupt || received) {
      chunks.push(data);
      saved+=data.length;
    }
    if (interrupt) {loseAck=false;throw {code:'unknown'};}
    return reply();
  },new File([bytes],file.name),staged,progress);
  assert.equal(progress.retries,1);
  assert.deepEqual(staged,[file.id]);
  assert.deepEqual(Buffer.concat(chunks),Buffer.from(bytes));
});

test('peer sync accepts a resumed prefix and rejects stalled or mismatched operations',async()=>{
  const file=original(90*mib);
  const progress=monitor(), offsets=[];
  await syncFile(async(action,request)=>{
    assert.equal(action,'file_sync');
    assert.equal(request.conversation_id,'topic');
    offsets.push(request.transfer.offset);
    const next=offsets.length===1?88*mib:file.size;
    return {media:{id:file.id,next,done:next===file.size}};
  },'topic',file,progress);
  assert.deepEqual(offsets,[0,88*mib]);
  for (const media of [{id:file.id,next:0,done:false},{id:'file_other',next:1,done:false},{id:file.id,next:1,done:true}]) {
    await assert.rejects(syncFile(async()=>({media}),'topic',file,progress),{messageKey:'err.chatfile.invalid'});
  }
});

test('save writes each range before requesting more and aborts partial contents on malformed data',async()=>{
  const file=original(4),progress=monitor();
  const events=[];
  const handle={createWritable:async()=>({
    async write(data){events.push('write '+data.length);},
    async close(){events.push('close');},
    async abort(){events.push('abort');},
  })};
  let fail=true;
  await downloadFile(async(action,{transfer,conversation_id})=>{
    assert.equal(action,'file_read');
    assert.equal(transfer.variant,'file');
    assert.equal(conversation_id,'topic');
    events.push('read '+transfer.offset);
    if (transfer.offset===2 && fail) {fail=false;throw {code:'unavailable'};}
    return {media:{id:file.id,next:transfer.offset+2,data:'AQI=',done:transfer.offset===2}};
  },'topic',file,handle,progress);
  assert.deepEqual(events,['read 0','write 2','read 2','read 2','write 2','close']);
  assert.equal(progress.retries,1);
  events.length=0;
  await assert.rejects(downloadFile(async()=>({media:{id:file.id,next:4,data:'AQI=',done:true}}),'topic',file,handle,progress));
  assert.deepEqual(events,['abort']);
});

test('outbox files require both target attachment IDs and accepted delivery for download',()=>{
  const box=new ChatOutbox();
  const ref={operation_id:'op',conversation_id:'chat'};
  const turn={...ref,id:'turn',delivery:'queued',run:'queued'};
  const receipt={...ref,kind:'send',state:'queued',images:[{...original(0),id:'file_receiver'}],turn};
  const card=()=>box.merge([],'chat')[0].blocks[0];
  box.begin('op','chat','',[original(0)],true);
  assert.equal(card().unarchived,true);
  box.queued(receipt);
  assert.equal(card().image.id,'file_receiver');
  assert.equal(card().unarchived,true);
  box.observe({...turn,delivery:'accepted',run:'running'});
  assert.equal(card().unarchived,false);
  box.begin('op','chat','',[original(0)],true);
  box.observe({...turn,delivery:'accepted',run:'running'});
  assert.equal(card().unarchived,true);
  box.queued(receipt);
  assert.equal(card().unarchived,false);
});

test('queued mixed attachment order survives message expansion and a safe preflight refusal drops the unsent bubble',()=>{
  const outbox=new ChatOutbox();
  outbox.begin('op','conversation','text',[original(0),{id:'image'}]);
  const page = new ChatWindow();
  page.messages = outbox.merge([],'conversation');
  page.replace(page.messages[0].id,'more text',false);
  assert.deepEqual(page.messages[0].blocks.map(block=>block.type),['file','image','text']);
  assert.equal(outbox.fail('op',true,{code:'file_transfer_failed'}),'rejected');
  assert.equal(outbox.merge([],'conversation').length,0);
});
