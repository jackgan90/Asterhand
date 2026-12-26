import assert from 'node:assert/strict';
import {harness, target, flush, A} from './chat-ui-fixture.mjs';
import {setLocale} from '../internal/quickinput/assets/i18n.mjs';

const peer = {node_id:'paired-image-node-0001',role_id:'default',history_scope:'abcdef0123456789'};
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
    window.ResizeObserver=class { observe() {} disconnect() {} };
    document.body=new Node();
    elements.set('resize-grips',new Node());
    document.body.append(elements.get('resize-grips'));
    globalThis.IntersectionObserver=class {
      constructor(update) { this.update=update; }
      observe(target) { queueMicrotask(()=>this.update([{isIntersecting:true,target}])); }
      unobserve() {}
      disconnect() {}
    };
    for (const id of ['input','image-add','image-picker','image-draft','image-quality','image-draft-count',
      'file-add','file-picker','file-transfers',
      'image-generate','image-channel','image-viewer','image-stage','image-full','image-caption','image-zoom',
      'image-feedback','image-copy','image-save','image-views','image-attach-view','image-prev','image-next',
      'image-fit','image-close','image-rotate','image-pin','image-edit','image-forward',
      'capture-start','capture-menu','capture-options','capture-hide','capture-take','capture-picker','capture-assistant',
      'capture-picker-title','capture-record-info','capture-caption','capture-topic','capture-notice',
      'capture-accept','capture-more','capture-cancel']) elements.set(id,new ImageNode());
    elements.get('capture-menu').hidden=true;
    elements.get('image-draft').append(elements.get('image-draft-count'),elements.get('image-quality'));
    document.createElement=tag=>new ImageNode(tag);
    document.querySelectorAll=selector=>selector==='img[data-thumbnail-failed]' ?
      ['chat-messages','image-draft'].flatMap(id=>byClass(elements.get(id),'image-tile')
        .map(tile=>tile.querySelector('img')).filter(img=>img.dataset.thumbnailFailed)) : [];
    const root=new Node();
    document.addEventListener=root.addEventListener.bind(root);
    document.removeEventListener=root.removeEventListener.bind(root);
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
  const post=h.editor.post.bind(h.editor);
  h.capture=[];
  h.editor.post=(kind,value)=>kind==='capture'?h.capture.push(value.capture):post(kind,value);
  h.editor.liveState=h.editor.snapshot;
  h.receive=packet=>h.bridge.emit({kind:'capture',capture:packet});
  h.override('image_draft',r=>r.image_append ? {
    draft_images:[...r.image_append.previous,...r.image_ids].map(image),draft_quality:r.image_append.quality,
  }:{});
  h.override('hello',()=>({nodes:[target,peer],generation_enabled:true}));
  h.override('peer_hello',r=>({target:r.target,generation_enabled:true,capabilities:{image_input:true}}));
  h.override('history',r=>({target:r.target,page:{messages:[]}}));
  let n=0;
  h.override('image_upload',r=>{
    const id='staged-'+(++n);
    return {target:r.target,media:{id,next:1,image:image(id)}};
  });
  h.override('image_read',r=>({target:r.target,media:{id:r.transfer.id,next:1,data:'Kg==',done:true}}));
  let files=0;
  h.override('file_upload',({transfer:{name,size}})=>{
    const id='file_local_'+(++files);
    const image={id,kind:'file',format:'file',name,size};
    return {media:{id,next:size,done:true,image}};
  });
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

export {imageHarness, peer, image, file, byClass};
