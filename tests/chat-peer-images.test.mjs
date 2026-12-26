import test from 'node:test';
import assert from 'node:assert/strict';
import {target, flush, A, B} from './chat-ui-fixture.mjs';
import {imageHarness, peer, image, file, byClass} from './chat-attachments-fixture.mjs';

test('local explicit originals, clipboard files and dropped files send without a vision model',async t=>{
  const h=imageHarness(t),get=id=>h.elements.get(id);
  await h.open();
  await get('file-add').fire('click');
  assert.equal(get('file-picker').clicked,true);
  get('file-picker').files=[file('as-file')];
  await get('file-picker').fire('change');
  await flush();
  await h.paste([new File(['clip'],'demo.mp4')]);
  await document.fire('drop',{preventDefault(){},dataTransfer:{files:[new File([],'empty.log')]}});
  await flush();
  assert.equal(get('image-quality').hidden,true);
  assert.equal(get('image-draft-count').textContent,'3 / 4');
  assert.equal(byClass(get('image-draft'),'file-card').length,3);
  assert.deepEqual(h.calls('file_upload').map(r=>r.transfer.name),['as-file.png','demo.mp4','empty.log']);
  assert.equal(h.calls('image_read').length,0);
  assert.equal(h.calls('file_sync').length,0);
  await h.editor.submit();
  assert.equal(h.calls('enqueue')[0].text,'');
  assert.deepEqual(h.calls('enqueue')[0].image_ids,['file_local_1','file_local_2','file_local_3']);
  assert.equal(h.calls('file_sync').length,0);
  assert.equal(get('image-draft').hidden,true);
});

test('peer file cancellation and an interrupted transfer leave one resumable draft and never queue a partial send',async t=>{
  const h=imageHarness(t), get=id=>h.elements.get(id);
  await h.open();
  h.override('peer_hello',()=>({target:peer,capabilities:{image_input:false}}));
  await h.switchNode(peer);
  const id='file_local_1';
  h.setDraft('my draft');
  await h.paste([new File(['clip'],'demo.mp4')]);
  assert.equal(h.calls('file_sync').length,0);
  h.hold('file_sync');
  const first=h.editor.submit();
  await flush();
  assert.equal(h.calls('file_sync')[0].conversation_id,B);
  assert.equal(h.calls('file_sync')[0].transfer.id,id);
  const progress=get('file-transfers').children[0];
  progress.children.at(-1).onclick();
  await first;
  assert.equal(get('file-transfers').children.length,0);
  assert.equal(h.editor.snapshot().text,'my draft');
  const second=h.editor.submit();
  await flush();
  assert.equal(h.calls('file_sync').length,2,'retry must not wait for the cancelled range');
  h.reply('file_sync',{media:{id,next:2,done:false}});
  await flush();
  assert.equal(h.calls('file_sync').length,2,'late reply must not start more ranges');
  h.reply('file_sync',{error:{code:'file_transfer_failed',message:'connection lost'}});
  await second;
  assert.equal(h.calls('enqueue').length,0);
  assert.equal(get('image-draft-count').textContent,'1 / 4');
  assert.equal(h.editor.snapshot().text,'my draft');
  const third=h.editor.submit();
  await flush();
  h.reply('file_sync',{media:{id,next:3,done:false}});
  await flush();
  assert.equal(h.calls('file_sync').at(-1).transfer.offset,3);
  assert.equal(get('file-transfers').children[0].children[3].textContent,'75%');
  h.reply('file_sync',{media:{id,next:4,done:true}});
  await third;
  assert.equal(h.calls('enqueue').length,1);
  assert.equal(h.calls('enqueue')[0].conversation_id,B);
  assert.equal(h.calls('enqueue')[0].text,'my draft');
  assert.deepEqual(h.calls('enqueue')[0].image_ids,[id]);
  assert.equal(get('image-draft').hidden,true);
});

test('an edit during prepare or sync keeps the new text, precludes further peer writes and preserves mixed order',async t=>{
  const h=imageHarness(t);
  await h.open();
  await h.switchNode(peer);
  await h.paste([new File(['clip'],'demo.mp4'),file('picture'),new File(['log'],'test.log')]);
  h.hold('prepare');
  const stale=h.editor.submit();
  await flush();
  h.setDraft('new draft');
  h.reply('prepare');
  await stale;
  assert.equal(h.calls('file_sync').length,0);
  h.hold('file_sync');
  const changed=h.editor.submit();
  await flush();
  h.setDraft('newer draft');
  h.reply('file_sync',{media:{id:'file_local_1',next:2,done:false}});
  await changed;
  assert.equal(h.calls('file_sync').length,1);
  assert.equal(h.calls('enqueue').length,0);
  assert.equal(h.editor.snapshot().text,'newer draft');
  assert.deepEqual(h.calls('image_draft').at(-1).image_ids,['file_local_1','staged-1','file_local_2']);
  await h.switchNode(target);
  await h.openPeerHistory();
  assert.equal(h.elements.get('image-draft').hidden,true);
});

test('failed peer file is cancelled before removing its draft and other images are retained',async t=>{
  const h=imageHarness(t);
  await h.open();
  await h.switchNode(peer);
  await h.paste([new File(['test'],'archive.zip'),file('picture')]);
  assert.equal(h.elements.get('image-quality').hidden,false);
  assert.equal(h.calls('image_read').length,1);
  h.override('file_sync',()=>({error:{code:'file_transfer_failed',message:'connection lost'}}));
  await h.editor.submit();
  const draft=h.elements.get('image-draft');
  const removal=draft.children[0].children.at(-1);
  await removal.onclick();
  await flush();
  assert.deepEqual(h.calls('file_cancel')[0].transfer,{id:'file_local_1'});
  assert.deepEqual(h.calls('image_draft').at(-1).image_ids,['staged-1']);
  assert.equal(h.calls('enqueue').length,0);
});

test('peer history file cards save the selected original with no image thumbnail read',async t=>{
  const h=imageHarness(t),raw=[];
  const attachment={id:'file_history',kind:'file',format:'file',size:1,name:'log.txt'};
  h.override('history',r=>({target:r.target,page:{messages:[
    {id:'persisted',role:'user',blocks:[{type:'file',image:attachment}]},
  ]}}));
  h.override('file_read',()=>({media:{id:attachment.id,next:1,done:true,data:'Kg=='}}));
  window.showSaveFilePicker=async ({suggestedName})=>{
    assert.equal(suggestedName,attachment.name);
    return {createWritable:()=>({async write(data){raw.push(...data);},async close(){}})};
  };
  await h.open();
  await h.openPeerHistory();
  const [card]=byClass(h.elements.get('chat-messages'),'file-card');
  assert.ok(card.textContent.includes(attachment.name));
  await card.children[1].onclick();
  assert.equal(h.calls('file_read')[0].conversation_id,A);
  assert.equal(h.calls('file_read')[0].target.node_id,peer.node_id);
  assert.equal(h.calls('image_read').length,0);
  assert.deepEqual(raw,[42]);
});

test('a capture appends once at the end of the original compact draft after confirmation',async t=>{
  const h=imageHarness(t);
  h.restore('');
  h.bridge.emit({kind:'focus'});
  await flush();
  await h.paste([file('old'),file('second')]);
  h.setDraft('// do not send yet\nlet x = 1;');
  const quality=h.elements.get('image-quality');
  quality.value='high';
  await quality.fire('change');
  await flush();
  const old=byClass(h.elements.get('image-draft'),'image-tile')[0];
  // Compact view, no fresh conversation or forced expansion on capture.
  h.bridge.emit({kind:'quick_input'});
  await flush();
  await h.elements.get('capture-start').fire('click');
  const {id}=h.capture[0];
  h.bridge.emit({kind:'visibility',visible:false,capture:true});
  h.hold('image_draft');
  h.receive({op:'append',id,total:1,data:'Kg=='});
  await flush();
  assert.deepEqual(h.capture.at(-1),{op:'ack',id,offset:1});
  assert.equal(h.elements.get('chat-panel').hidden,true);
  assert.equal(h.elements.get('input').readOnly,true);
  assert.equal(h.panel.liveTarget().imagesBusy,true);
  const request=h.calls('image_draft').at(-1);
  assert.deepEqual(request.image_append.previous,['staged-1','staged-2']);
  assert.equal(request.image_append.slot,'');
  assert.equal(request.image_append.quality,'high');
  assert.equal(h.elements.get('image-draft-count').textContent,'2 / 4');
  h.reply('image_draft',{error:{code:'unknown'}});
  await flush();
  const probe=h.calls('image_draft').at(-1);
  assert.deepEqual(probe.image_append,{...request.image_append,receipt:true});
  assert.deepEqual(probe.image_ids,['staged-3']);
  h.reply('image_draft');
  await flush();
  assert.equal(h.capture.at(-1).op,'result');
  assert.equal(h.capture.at(-1).code,undefined);
  assert.equal(h.calls('image_upload').length,3);
  assert.equal(h.elements.get('image-draft-count').textContent,'3 / 4');
  assert.equal(h.elements.get('input').readOnly,false);
  assert.equal(byClass(h.elements.get('image-draft'),'image-tile')[0],old);
  assert.equal(h.editor.snapshot().text,'// do not send yet\nlet x = 1;');
  assert.equal(h.calls('prepare').length+h.calls('enqueue').length,0);
});

test('temporary hiding keeps explicit shared join, ordinary hiding revokes it',async t=>{
  const h=imageHarness(t);
  const meta={id:A,shared:true,source_node_id:peer.node_id};
  h.override('history',()=>({conversation:meta,page:{messages:[]}}));
  h.override('select',()=>({conversation:meta}));
  await h.open();
  await h.elements.get('chat-join').fire('click');
  await h.elements.get('capture-start').fire('click');
  const {id}=h.capture[0];
  h.bridge.emit({kind:'visibility',visible:false,capture:true});
  h.receive({op:'append',id,total:1,data:'Kg=='});
  await flush();
  const draft=h.calls('image_draft').at(-1);
  assert.equal(draft.image_append.slot,A);
  assert.equal(draft.image_append.joined,true);
  h.receive({op:'end',id});
  h.bridge.emit({kind:'visibility',visible:true});
  await flush();
  assert.equal(h.elements.get('input').readOnly,false);
  h.bridge.emit({kind:'visibility',visible:false});
  assert.equal(h.elements.get('input').readOnly,true);
});

test('a changed draft, a different destination or a closed request cannot reuse a capture',async t=>{
  const h=imageHarness(t);
  await h.open();
  for (const change of [()=>h.setDraft('other text'),()=>h.switchNode(peer),id=>h.receive({op:'end',id})]) {
    await h.elements.get('capture-start').fire('click');
    const {id}=h.capture.at(-1);
    await change(id);
    h.receive({op:'append',id,total:1,data:'Kg=='});
    await flush();
    assert.equal(h.capture.at(-1).code,'quickinput.capture.changed');
    h.receive({op:'end',id});
  }
  assert.equal(h.calls('image_upload').length,0);
});

test('capture failure drops only its reservation and discards on the same peer scope',async t=>{
  const h=imageHarness(t);
  await h.open();
  await h.switchNode(peer);
  await h.paste([file('kept')]);
  h.override('image_draft',()=>({error:{code:'conflict',message_key:'quickinput.capture.changed'}}));
  await h.elements.get('capture-start').fire('click');
  const {id}=h.capture[0];
  h.receive({op:'append',id,total:1,data:'Kg=='});
  await flush();
  assert.equal(h.capture.at(-1).code,'quickinput.capture.changed');
  assert.equal(h.elements.get('image-draft-count').textContent,'1 / 4');
  assert.equal(byClass(h.elements.get('image-draft'),'draft-tile').length,1);
  const discard=h.calls('image_discard')[0];
  assert.equal(discard.image_append.scope,peer.history_scope);
  assert.equal(discard.target.node_id,peer.node_id);
  assert.deepEqual(discard.image_ids,['staged-2']);
});

test('forward waits for explicit choice and preserves the original composition',async t=>{
  const h=imageHarness(t);
  await h.open();
  await h.paste([file('original')]);
  h.setDraft('original text');
  for (const decision of ['cancel','accept']) {
    h.receive({op:'choose',id:'screen-copy-'+decision,total:1,data:'Kg=='});
    await flush();
    const target=h.elements.get('capture-assistant');
    target.value=peer.node_id;
    await target.fire('change');
    await flush();
    assert.equal(h.elements.get('capture-topic').value,'new');
    assert.equal(h.calls('image_upload').length,1);
    assert.equal(h.editor.snapshot().text,'original text');
    await h.elements.get('capture-'+decision).fire('click');
    await flush();
    if (decision==='cancel') {
      assert.equal(h.capture.at(-1).code,'cancel');
      assert.equal(h.panel.liveTarget().conversation_id,A);
    }
  }
  assert.equal(h.capture.at(-1).code,undefined);
  assert.equal(h.panel.liveTarget().remote,true);
  assert.equal(h.editor.snapshot().text,'');
  const copy=h.calls('image_upload')[1];
  assert.equal(copy.image_append.slot,'new');
  assert.equal(copy.image_append.scope,peer.history_scope);
  assert.deepEqual(copy.image_append.previous,[]);
  assert.equal(copy.transfer.name,'image.png');
  assert.equal(h.calls('enqueue').length+h.calls('prepare').length,0);
  await h.elements.get('chat-history').fire('click');
  await flush();
  const item=h.elements.get('chat-conversations').children.find(n=>n.dataset.key===JSON.stringify([target.node_id,target.role_id,A,false]));
  await item.fire('click');
  await flush();
  assert.equal(h.editor.snapshot().text,'original text');
  assert.equal(h.elements.get('image-draft-count').textContent,'1 / 4');
});

test('a peer thumbnail reappears before the next handshake without another image transfer',async t=>{
  const h=imageHarness(t);
  await h.open();
  const messages=[{role:'assistant',id:'photo',blocks:[{type:'image',image:image('photo')}]}];
  h.override('history',r=>({target:r.target,page:{messages}}));
  await h.openPeerHistory();
  assert.equal(h.calls('image_read').length,1);
  await h.switchNode(target);
  h.hold('peer_hello');
  await h.openPeerHistory();
  const tile=byClass(h.elements.get('chat-messages'),'image-tile')[0];
  assert.match(tile.querySelector('img').src,/^blob:/);
  assert.equal(h.calls('image_read').length,1);
  h.reply('peer_hello');
  await flush();
  assert.equal(h.calls('image_read').length,1);
});

test('a transient thumbnail failure gets one retry while the same target is visible',async t=>{
  const h=imageHarness(t);
  await h.open();
  await h.switchNode(peer);
  h.override('image_read',r=>h.calls('image_read').length===1
    ? {target:r.target,error:{code:'unavailable',message:'try later'}}
    : {target:r.target,media:{id:r.transfer.id,next:1,data:'Kg==',done:true}});
  await h.paste([file('retry')]);
  const tile=byClass(h.elements.get('image-draft'),'image-tile')[0].querySelector('img');
  assert.ok(tile.alt);
  await h.resultTick(1500);
  assert.equal(tile.alt,'');
  assert.equal(h.calls('image_read').length,2);
});

test('refresh retries only failed thumbnails after automatic retries run out',async t=>{
  const h=imageHarness(t);
  await h.open();
  const messages=[{role:'assistant',id:'reply',blocks:['broken','ok'].map(id=>({type:'image',image:image(id)}))}];
  h.override('history',r=>({target:r.target,page:{messages}}));
  let online=false;
  h.override('image_read',r=>r.transfer.id==='ok' || online
    ? {target:r.target,media:{id:r.transfer.id,next:1,data:'Kg==',done:true}}
    : {target:r.target,error:{code:'unavailable',message:'try later'}});
  await h.openPeerHistory();
  await h.paste([file('draft')]);
  await h.resultTick(1500);
  await h.resultTick(1500);
  const failed=['chat-messages','image-draft'].map(id=>byClass(h.elements.get(id),'image-tile')[0].querySelector('img'));
  assert.ok(failed.every(img=>img.alt));
  online=true;
  const refresh=h.elements.get('chat-refresh');
  await refresh.fire('click');
  await flush();
  assert.ok(failed.every(img=>img.alt===''));
  await refresh.fire('click');
  await flush();
  const reads=id=>h.calls('image_read').filter(r=>r.transfer.id===id).length;
  assert.deepEqual(['broken','ok','staged-1'].map(reads),[3,1,3]);
});

test('peer picker, pasted and dropped images stay ordered and use local previews until the peer accepts them',async t=>{
  const h=imageHarness(t);
  const get=id=>h.elements.get(id);
  await h.open();
  assert.equal(get('image-generate').hidden,false);
  await h.switchNode(peer);
  assert.equal(get('image-add').hidden,false);
  assert.equal(get('image-generate').hidden,true);
  await get('image-generate').fire('click');
  assert.equal(h.calls('image_generate').length,0);
  await get('image-add').fire('click');
  assert.equal(get('image-picker').clicked,true);
  get('image-picker').files=[file('first')];
  await get('image-picker').fire('change');
  await flush();
  await h.paste([file('second'),file('third')]);
  await document.fire('drop',{preventDefault(){},dataTransfer:{files:[file('fourth')]}});
  await flush();
  await h.paste([file('too-many')]);
  assert.deepEqual(h.calls('image_upload').map(r=>r.transfer.name),['first.png','second.png','third.png','fourth.png']);
  assert.equal(get('image-draft-count').textContent,'4 / 4');
  assert.equal(h.calls('image_read').length,4);
  assert.ok(h.calls('image_read').every(r=>!r.conversation_id));
  await h.switchNode(target);
  assert.equal(h.panel.liveTarget().remote,false);
  assert.equal(get('image-draft').hidden,true);
  await h.switchNode(peer);
  assert.equal(h.panel.liveTarget().remote,true);
  assert.equal(get('image-draft-count').textContent,'4 / 4');
  get('image-quality').value='high';
  await get('image-quality').fire('change');
  await flush();
  assert.equal(h.calls('image_draft').at(-1).quality,'high');
  h.setDraft('compare these');
  h.hold('enqueue');
  const sending=h.editor.submit();
  await flush();
  const request=h.calls('enqueue')[0];
  assert.deepEqual(request.image_ids,['staged-1','staged-2','staged-3','staged-4']);
  assert.equal(request.quality,'high');
  assert.equal(request.text,'compare these');
  assert.ok(h.calls('image_read').every(r=>!r.conversation_id));
  const sent=request.image_ids.map(id=>image('peer-'+id));
  h.reply('enqueue',{target:peer,queue_item:{...h.queueState.entries.at(-1),images:sent}});
  await sending;
  await flush();
  assert.equal(get('image-draft').hidden,true);
  assert.equal(request.conversation_id,B);
  assert.deepEqual(h.calls('image_read').filter(r=>r.conversation_id===request.conversation_id).map(r=>r.transfer.id),sent.map(i=>i.id));
  assert.ok(h.requests.filter(r=>r.action.startsWith('image_') || r.action==='enqueue')
    .every(r=>r.target.node_id===peer.node_id));
});

test('peer image-only draft reconnects on its owner, survives a text model and sends after a model change',async t=>{
  const h=imageHarness(t);
  h.restore('');
  h.hold('hello');
  h.override('peer_hello',r=>({target:r.target,draft_images:[image('restored')],draft_quality:'low',capabilities:{history:true}}));
  await h.open();
  h.reply('hello',{nodes:[target,peer],draft_images:[image('local-only')]},{selected_node_id:peer.node_id});
  await flush();
  assert.equal(h.elements.get('image-quality').value,'low');
  assert.deepEqual(h.calls('image_read').map(r=>r.transfer.id),['restored']);
  await h.editor.submit();
  assert.equal(h.calls('enqueue').length,0);
  assert.equal(h.calls('prepare').length,0);
  assert.match(h.elements.get('chat-status').textContent,/无法看图/);
  assert.equal(h.elements.get('image-draft').hidden,false);
  h.override('queue',()=>({target:peer,capabilities:{image_input:true}}));
  await h.editor.submit();
  await flush();
  const request=h.calls('enqueue')[0];
  assert.equal(request.conversation_id,B);
  assert.equal(request.text,'');
  assert.equal(request.quality,'low');
  assert.deepEqual(request.image_ids,['restored']);
  assert.equal(h.elements.get('image-draft').hidden,true);
});

test('a draft for a peer opens while a previous history preview is still waiting on that peer',async t=>{
  const h=imageHarness(t);
  await h.open();
  h.override('history',r=>({target:r.target,page:{messages:[
    {role:'assistant',id:'peer-message',blocks:[{type:'image',image:image('remote')}]}
  ]}}));
  await h.openPeerHistory();
  await h.paste([file('local')]);
  const get=id=>h.elements.get(id);
  h.hold('image_read');
  byClass(get('chat-messages'),'image-tile')[0].onclick();
  await flush();
  assert.equal(h.calls('image_read').at(-1).conversation_id,A);
  get('image-close').onclick();
  byClass(get('image-draft'),'image-tile')[0].onclick();
  await flush();
  const reads=h.calls('image_read').filter(r=>r.transfer.variant==='preview');
  assert.deepEqual(reads.map(r=>[r.conversation_id,r.transfer.id]),[[A,'remote'],['','staged-1']]);
  h.reply('image_read');
  await flush();
  assert.equal(get('image-full').alt,'');
  h.reply('image_read');
  await flush();
  assert.equal(get('image-full').alt,'staged-1.png');
});

test('peer history previews use the owning conversation and drop late reads when switching nodes',async t=>{
  const h=imageHarness(t);
  await h.open();
  h.override('history',r=>({target:r.target,page:{messages:r.target.node_id===peer.node_id
    ? [{role:'assistant',id:'peer-message',blocks:[{type:'image',image:image('remote-1')},{type:'image',image:image('remote-2')}]}] : []}}));
  await h.openPeerHistory();
  await flush();
  const tiles=byClass(h.elements.get('chat-messages'),'image-tile');
  assert.equal(tiles.length,2);
  tiles[0].onclick();
  await flush();
  assert.equal(h.elements.get('image-viewer').open,true);
  assert.equal(h.elements.get('resize-grips').parent,h.elements.get('image-viewer'));
  assert.equal(h.calls('image_read').at(-1).transfer.variant,'preview');
  assert.ok(h.calls('image_read').every(r=>r.conversation_id===A && r.target.node_id===peer.node_id));
  h.hold('image_read');
  h.elements.get('image-next').onclick();
  h.elements.get('image-next').onclick();
  await flush();
  const count=h.calls('image_read').length;
  const pending=h.calls('image_read').at(-1);
  assert.equal(pending.transfer.id,'remote-2');
  await h.switchNode(target);
  h.reply('image_read',{target:peer});
  tiles[0].onclick();
  await flush();
  assert.equal(h.calls('image_read').length,count);
  assert.equal(h.elements.get('image-viewer').open,false);
  assert.equal(h.elements.get('resize-grips').parent,document.body);
  assert.equal(h.elements.get('image-generate').hidden,false);
  assert.equal(byClass(h.elements.get('chat-messages'),'image-tile').length,0);
});

test('failure before dispatch restores text and images without a second bubble or a replay',async t=>{
  const h=imageHarness(t);
  await h.open();
  await h.switchNode(peer);
  h.setDraft('compare these');
  await h.paste([file('first')]);
  h.override('enqueue',(_r,response)=>{
    h.queueState.entries.length=0;
    return {target:peer,turn:undefined,queue:{...response.queue,entries:[]},
      error:{code:'image_transfer_failed',message:'upload interrupted'}};
  });
  await h.editor.submit();
  await flush();
  assert.equal(h.editor.snapshot().text,'compare these');
  assert.equal(h.elements.get('image-draft-count').textContent,'1 / 4');
  assert.equal(byClass(h.elements.get('chat-messages'),'image-tile').length,0);
  assert.equal(h.elements.get('chat-status').textContent,'upload interrupted');
  assert.equal(h.calls('enqueue').length,1);
});

test('late queue confirmation recovers peer IDs and clears only the confirmed images',async t=>{
  const h=imageHarness(t);
  await h.open();
  await h.openPeerHistory();
  await h.paste([file('first')]);
  h.hold('enqueue');
  const sending=h.editor.submit();
  await flush();
  const request=h.calls('enqueue')[0];
  const queued=h.queueState.entries.at(-1);
  h.reply('enqueue',{target:peer,error:{code:'unknown',message:'lost reply'},turn:undefined,queue:undefined},
    {pending:{operation_id:request.operation_id,conversation_id:A},clear_sequence:undefined});
  await sending;
  await flush();
  assert.equal(h.elements.get('image-draft-count').textContent,'1 / 4');
  h.setDraft('new draft');
  await h.paste([file('second')]);
  assert.equal(h.elements.get('image-draft-count').textContent,'2 / 4');
  h.hold('queue_item');
  const tick=h.tick();
  await flush();
  h.reply('queue_item',{target:peer,queue_item:{...queued,images:[image('confirmed')]}},{clear_image_ids:request.image_ids});
  await tick;
  assert.equal(h.calls('enqueue').length,1);
  assert.equal(h.editor.snapshot().text,'new draft');
  assert.deepEqual(h.calls('image_draft').at(-1).image_ids,['staged-2']);
  assert.ok(h.calls('image_read').some(r=>r.conversation_id===A && r.transfer.id==='confirmed'));
});

test('unconfirmed images are not attached to a new message sent before reconciliation',async t=>{
  const h=imageHarness(t);
  await h.open();
  await h.switchNode(peer);
  await h.paste([file('first')]);
  h.hold('enqueue');
  const first=h.editor.submit();
  await flush();
  const request=h.calls('enqueue')[0];
  h.queueState.entries=[];
  h.reply('enqueue',{target:peer,error:{code:'unknown',message:'lost'},turn:undefined,queue:undefined},
    {pending:{operation_id:request.operation_id,conversation_id:A},clear_sequence:undefined});
  await first; await flush();
  h.setDraft('unrelated question');
  const second=h.editor.submit();
  await flush();
  const next=h.calls('enqueue')[1];
  assert.equal(next.text,'unrelated question');
  assert.equal(next.image_ids,undefined);
  h.reply('enqueue',{target:peer});
  await second;
  assert.equal(h.elements.get('image-draft-count').textContent,'1 / 4');
});

test('returning to this node restores its own images, model capabilities and generation controls',async t=>{
  const h=imageHarness(t);
  h.restore('');
  h.override('hello',()=>({nodes:[target,peer],draft_images:[image('local')],draft_quality:'high',generation_enabled:true}));
  await h.open();
  await h.switchNode(peer);
  h.override('peer_hello',r=>({target:r.target,draft_images:[image('unrelated')],draft_quality:'low',generation_enabled:true}));
  await h.switchNode(target);
  assert.equal(h.elements.get('image-draft').hidden,true,'another slot must not inherit global images');
  h.bridge.emit({kind:'quick_input'});
  await flush();
  assert.equal(h.elements.get('image-generate').hidden,false);
  assert.equal(h.elements.get('image-quality').value,'high');
  assert.ok(h.calls('image_read').length > 0);
  assert.ok(h.calls('image_read').every(r => r.target.node_id === target.node_id && r.transfer.id === 'local'));
  await h.editor.submit();
  assert.equal(h.calls('enqueue').length,0);
  assert.match(h.elements.get('chat-status').textContent,/无法看图/);
  h.override('queue',()=>({capabilities:{image_input:true}}));
  await h.editor.submit();
  await flush();
  assert.deepEqual(h.calls('enqueue').map(r=>[r.target.node_id,r.image_ids]),[[target.node_id,['local']]]);
  assert.equal(h.elements.get('image-draft').hidden,true);
});

test('rebuilt host keeps new attachments and clears the lost submission only after a matching queue receipt',async t=>{
  const h=imageHarness(t);
  h.hold('hello');
  h.hold('peer_hello');
  h.hold('queue_item');
  h.setDraft('newer text');
  await h.open();
  h.reply('hello',{nodes:[target,peer]},{selected_node_id:peer.node_id});
  await flush();
  const pending={operation_id:'old-submission',conversation_id:A};
  h.reply('peer_hello',{target:peer,draft_images:[image('sent-local'),image('added-later')],draft_quality:'high'},
    {pending,selected:A});
  await flush();
  assert.equal(h.elements.get('image-draft-count').textContent,'2 / 4');
  assert.equal(h.calls('image_draft').length,0);
  assert.equal(h.calls('queue_item')[0].operation_id,pending.operation_id);
  assert.equal(h.calls('queue_item')[0].image_ids,undefined);
  const item={...pending,kind:'send',state:'settled',images:[image('received-peer')],
    turn:{...pending,id:'old-turn',delivery:'accepted',run:'completed'}};
  h.reply('queue_item',{target:peer,queue_item:item},{clear_image_ids:['sent-local']});
  await flush();
  assert.equal(h.editor.snapshot().text,'newer text');
  assert.equal(h.elements.get('image-draft-count').textContent,'1 / 4');
  assert.deepEqual(h.calls('image_draft').map(r=>[r.target.node_id,r.quality,r.image_ids]),[[peer.node_id,'high',['added-later']]]);
  assert.equal(h.calls('enqueue').length,0);
});

test('an accepted local receipt in hello also clears matching attachments after draft restoration',async t=>{
  const h=imageHarness(t);
  h.hold('hello');
  await h.open();
  h.reply('hello',{draft_images:[image('kept'),image('confirmed')]},{clear_image_ids:['confirmed']});
  await flush();
  assert.deepEqual(h.calls('image_draft').map(r=>[r.target.node_id,r.image_ids]),[[target.node_id,['kept']]]);
  assert.equal(h.elements.get('image-draft-count').textContent,'1 / 4');
});

test('archived role draft locks image removal and quality changes without sending image_draft and unlocks on restore (R4-P2-2)',async t=>{
  const h=imageHarness(t);
  const roleB='r_1111111111111111';
  let archived=false;
  const localWithRoles=()=>({
    node_id:target.node_id,
    name:'Local',
    roles:archived ? [{role_id:'default',name:'',default:true}] : [
      {role_id:'default',name:'',default:true},
      {role_id:roleB,name:'画师'},
    ],
  });
  h.restore('');
  h.override('hello',()=>({
    nodes:[localWithRoles()],
    history_targets:archived ? [{node_id:target.node_id,name:'Local',roles:[{role_id:roleB,name:'画师'}]}] : [],
    last_local_role_id:archived ? 'default' : roleB,
    generation_enabled:true,
    capabilities:{image_input:true},
  }));
  h.override('peer_hello',r=>({
    target:r.target,
    generation_enabled:true,
    capabilities:{image_input:true},
    role_archived:archived && r.target.role_id===roleB,
  }));

  await h.open();
  await flush();
  assert.equal(h.panel.liveTarget().role_id,roleB);
  await h.paste([file('draft-pic')]);
  assert.equal(h.elements.get('image-draft-count').textContent,'1 / 4');
  const draftCallsBefore=h.calls('image_draft').length;

  // Archive roleB and refocus -> remove button & quality select MUST be disabled and ignore interactions.
  archived=true;
  h.bridge.emit({kind:'focus'});
  await flush();
  const tile=byClass(h.elements.get('image-draft'),'draft-tile')[0];
  const removeBtn=tile.children[2];
  const qualitySel=h.elements.get('image-quality');
  assert.equal(removeBtn.disabled,true);
  assert.equal(qualitySel.disabled,true);

  removeBtn.onclick();
  qualitySel.value='high';
  await qualitySel.fire('change');
  await flush();
  assert.equal(h.elements.get('image-draft-count').textContent,'1 / 4');
  assert.equal(qualitySel.value,'auto');
  assert.equal(h.calls('image_draft').length,draftCallsBefore);

  // Restore roleB -> controls re-enable cleanly.
  archived=false;
  h.bridge.emit({kind:'focus'});
  await flush();
  assert.equal(removeBtn.disabled,false);
  assert.equal(qualitySel.disabled,false);
});
