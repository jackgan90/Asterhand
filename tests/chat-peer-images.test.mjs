import test from 'node:test';
import assert from 'node:assert/strict';
import {harness, target, flush, A, B} from './chat-ui-fixture.mjs';
import {setLocale} from '../internal/quickinput/assets/i18n.mjs';

const peer = {node_id:'paired-image-node-0001',role_id:'default'};
const image = id => ({id, name:id+'.png', size:1, width:1, height:1});
const file = name => new File([Uint8Array.of(42)],name+'.png',{type:'image/png'});
const byClass = (root, name) => root.children.flatMap(n =>
  n.className===name ? [n] : byClass(n,name));

// Keep the real conversation client, queue, draft controls, renderer and viewer.
// Only browser APIs absent from the text-only fixture are simulated here.
function imageHarness(t) {
  setLocale('zh-CN');
  const saved = ['Option','Image','IntersectionObserver'].map(name=>[name,globalThis[name]]);
  const h = harness(true, (elements, Node) => {
    class ImageNode extends Node {
      get isConnected() { return Boolean(this.parent); }
      querySelector(tag) { return this.children.find(n=>n.tagName===tag); }
      async decode() {}
      add(item) { this.append(item); }
      close() { this.open=false; }
      showModal() { this.open=true; }
      click() { this.clicked=true; }
    }
    globalThis.Option=globalThis.Image=ImageNode;
    globalThis.IntersectionObserver=class {
      constructor(update) { this.update=update; }
      observe(target) { queueMicrotask(()=>this.update([{isIntersecting:true,target}])); }
      unobserve() {}
      disconnect() {}
    };
    for (const id of ['input','image-add','image-picker','image-draft','image-quality','image-draft-count',
      'image-generate','image-channel','image-viewer','image-stage','image-full','image-caption','image-zoom',
      'image-feedback','image-copy','image-save','image-views','image-attach-view','image-prev','image-next',
      'image-fit','image-close']) elements.set(id,new ImageNode());
    elements.get('image-draft').append(elements.get('image-draft-count'),elements.get('image-quality'));
    document.createElement=tag=>new ImageNode(tag);
    document.querySelectorAll=selector=>selector==='img[data-thumbnail-failed]' ?
      ['chat-messages','image-draft'].flatMap(id=>byClass(elements.get(id),'image-tile')
        .map(tile=>tile.querySelector('img')).filter(img=>img.dataset.thumbnailFailed)) : [];
    const root=new Node();
    document.addEventListener=root.addEventListener.bind(root);
    document.fire=root.fire.bind(root);
  });
  t.after(()=>{
    h.close();
    for(const [name,value] of saved) {
      if(value===undefined) delete globalThis[name];
      else globalThis[name]=value;
    }
  });
  h.setRunning(false);
  h.override('hello',()=>({nodes:[target,peer],generation_enabled:true}));
  h.override('peer_hello',r=>({target:r.target,generation_enabled:true,capabilities:{image_input:true}}));
  h.override('history',r=>({target:r.target,page:{messages:[]}}));
  let n=0;
  h.override('image_upload',r=>{
    const id='staged-'+(++n);
    return {target:r.target,media:{id,next:1,image:image(id)}};
  });
  h.override('image_read',r=>({target:r.target,media:{id:r.transfer.id,next:1,data:'Kg==',done:true}}));
  h.switchNode=async to=>{
    await h.choose(to.node_id);
    await flush();
  };
  h.openPeerHistory=async ()=>{
    await h.elements.get('chat-history').fire('click');
    await flush();
    const role=h.elements.get('chat-role');
    role.value=peer.node_id;
    await role.fire('change');
    await flush();
    await h.elements.get('chat-conversations').children[0].fire('click');
    await flush();
    assert.equal(h.panel.liveTarget().conversation_id,A);
    assert.equal(h.panel.liveTarget().remote,true);
  };
  h.paste=async files=>{
    let prevented=false;
    await h.elements.get('input').fire('paste',{clipboardData:{files},
      preventDefault(){prevented=true;},stopImmediatePropagation(){}});
    assert.equal(prevented,true);
    await flush();
  };
  h.calls=action=>h.requests.filter(r=>r.action===action);
  return h;
}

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
