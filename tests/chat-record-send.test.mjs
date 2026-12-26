import test from 'node:test';
import assert from 'node:assert/strict';
import {target, flush, A, B} from './chat-ui-fixture.mjs';
import {imageHarness, peer, file} from './chat-attachments-fixture.mjs';

const recording = {id:'screen-record',token:'current-offer'};
const offer = {...recording,op:'record_offer',format:'mp4',total:1024};

test('cold compact input opens the picker before the handshake and offers a fresh topic after it',async t=>{
  const h=imageHarness(t), get=id=>h.elements.get('capture-'+id);
  h.restore('');
  h.hold('hello');
  h.bridge.emit({kind:'focus'});
  h.receive(offer);
  assert.equal(get('picker').open,true);
  assert.equal(get('accept').disabled,true);
  h.reply('hello');
  await flush();
  assert.equal(get('topic').value,'new');
  assert.equal(get('accept').disabled,false);
  await get('accept').fire('click');
  assert.deepEqual(h.capture.at(-1),{op:'record_send',...recording,...target,scope:'',conversation_id:'',text:''});
});

test('a cold input window acknowledges promptly and does not reopen a cancelled picker after connecting',async t=>{
  const h=imageHarness(t);
  h.hold('hello');
  h.bridge.emit({kind:'visibility',visible:true});
  h.receive(offer);
  assert.deepEqual(h.capture,[{op:'record_ready',...recording}]);
  assert.equal(h.elements.get('capture-picker').open,true);
  assert.equal(h.elements.get('capture-accept').disabled,true);
  assert.equal(h.elements.get('capture-cancel').disabled,false);
  h.bridge.emit({kind:'visibility',visible:false});
  h.receive({...recording,op:'record_result',code:'cancel'});
  h.bridge.emit({kind:'visibility',visible:true});
  h.reply('hello');
  await flush();
  assert.equal(h.capture.length,2);
  assert.deepEqual(h.capture.at(-1),{op:'record_cancel',...recording});
  assert.ok(!h.elements.get('capture-picker').open);
  h.receive({...offer,token:'next'});
  assert.equal(h.elements.get('capture-picker').open,true);
});

test('a slash-prefixed recording caption stays editable before any transfer',async t=>{
  const h=imageHarness(t), get=id=>h.elements.get('capture-'+id);
  await h.open();
  h.receive(offer);
  await flush();
  for (const text of ['/api/reports 页面会闪烁',' \n\u3000/test']) {
    get('caption').value=text;
    await get('caption').fire('input');
    await get('accept').fire('click');
    assert.equal(get('accept').disabled,true);
    assert.match(get('notice').textContent,/\//);
    assert.equal(get('caption').value,text);
    assert.equal(get('picker').open,true);
    assert.deepEqual(h.capture,[{op:'record_ready',...recording}]);
  }
  get('caption').value='看看 /api/reports';
  await get('caption').fire('input');
  assert.equal(get('accept').disabled,false);
  assert.equal(get('notice').textContent,'');
  await get('accept').fire('click');
  assert.equal(h.capture.at(-1).text,'看看 /api/reports');
});

test('recording sends only confirmed caption to the local conversation and retains unrelated files',async t=>{
  const h=imageHarness(t), get=id=>h.elements.get('capture-'+id);
  await h.open();
  await h.paste([new File(['original'],'notes.zip')]);
  h.setDraft('not the caption');
  const before=h.editor.snapshot();
  h.receive(offer);
  h.receive(offer);
  await flush();
  assert.deepEqual(h.capture,[{op:'record_ready',...recording}]);
  assert.equal(get('record-info').textContent,'MP4 · 1.0 KiB');
  assert.equal(get('topic').value,A);
  assert.equal(get('caption').value,'');
  assert.equal(get('topic').children.some(node=>node.value===''),false);
  await document.fire('drop',{preventDefault(){},dataTransfer:{files:[new File([],'extra.log')]}});
  get('caption').value='中'.repeat(5334);
  await get('caption').fire('input');
  assert.equal(get('accept').disabled,true);
  await get('accept').fire('click');
  assert.equal(h.capture.length,1);
  get('caption').value='检查第二秒的闪烁';
  await get('caption').fire('input');
  await get('accept').fire('click');
  await get('accept').fire('click');
  assert.deepEqual(h.capture.slice(1),[{op:'record_send',...recording,...target,
    scope:'',conversation_id:A,text:'检查第二秒的闪烁'}]);
  assert.equal(get('assistant').disabled,true);
  h.receive({...recording,op:'record_progress',offset:512,total:1024});
  assert.match(get('notice').textContent,/50%/);
  h.receive({...recording,op:'record_progress',offset:100,total:1024});
  assert.match(get('notice').textContent,/50%/);
  h.receive({...recording,op:'record_progress',offset:1024,total:1024});
  assert.equal(get('cancel').disabled,true);
  await get('picker').fire('cancel',{preventDefault(){}});
  h.receive({...recording,op:'record_result',token:'old',code:'cancel'});
  assert.equal(get('picker').open,true);
  h.receive({...recording,op:'record_result',conversation_id:A});
  await flush();
  assert.equal(get('picker').open,false);
  assert.equal(get('caption').value,'');
  assert.equal(h.capture.length,2);
  assert.equal(h.calls('file_upload').length,1);
  assert.equal(h.calls('enqueue').length+h.calls('prepare').length,0);
  assert.deepEqual(h.editor.snapshot(),before);
  assert.equal(h.elements.get('image-draft-count').textContent,'1 / 4');
});

test('recording chooses a new paired conversation without binding or submitting the original draft',async t=>{
  const h=imageHarness(t), get=id=>h.elements.get('capture-'+id);
  await h.open();
  await h.paste([file('original')]);
  h.setDraft('unsent');
  h.receive({...offer,format:'gif'});
  await flush();
  assert.match(get('record-info').textContent,/GIF/);
  get('assistant').value=peer.node_id;
  await get('assistant').fire('change');
  await flush();
  assert.equal(get('topic').value,'new');
  await get('accept').fire('click');
  assert.deepEqual(h.capture.at(-1),{op:'record_send',...recording,node_id:peer.node_id,
    role_id:peer.role_id,scope:peer.history_scope,conversation_id:'',text:''});
  assert.equal(h.panel.liveTarget().remote,false);
  h.receive({...recording,op:'record_result',conversation_id:B});
  await flush();
  assert.equal(h.panel.liveTarget().remote,true);
  assert.equal(h.panel.liveTarget().conversation_id,B);
  assert.equal(h.editor.snapshot().text,'');
  await h.elements.get('chat-history').fire('click');
  await flush();
  const item=h.elements.get('chat-conversations').children.find(n=>n.dataset.key===JSON.stringify([target.node_id,target.role_id,A,false]));
  await item.fire('click');
  await flush();
  assert.equal(h.editor.snapshot().text,'unsent');
  assert.equal(h.elements.get('image-draft-count').textContent,'1 / 4');
});

test('cancel, stale receipts and attachment failure close only the matching recording picker',async t=>{
  const h=imageHarness(t), get=id=>h.elements.get('capture-'+id);
  await h.open();
  h.setDraft('keep');
  h.receive(offer);
  await flush();
  await get('picker').fire('cancel',{preventDefault(){}});
  await get('cancel').fire('click');
  assert.deepEqual(h.capture,[{op:'record_ready',...recording},{op:'record_cancel',...recording}]);
  h.receive({...recording,op:'record_result',code:'cancel'});
  assert.equal(get('picker').open,false);
  h.receive({...offer,token:'next-offer'});
  await flush();
  h.receive({...recording,op:'record_result',conversation_id:B});
  assert.equal(get('picker').open,true);
  await get('accept').fire('click');
  assert.equal(h.capture.at(-1).op,'record_send');
  await get('cancel').fire('click');
  assert.equal(h.capture.at(-1).op,'record_cancel');
  h.receive({...recording,op:'record_result',token:'next-offer',code:'err.chatfile.invalid'});
  assert.equal(get('picker').open,false);
  assert.equal(h.editor.snapshot().text,'keep');
  assert.equal(h.panel.liveTarget().conversation_id,A);
});

test('recording picker cannot implicitly join local shared conversations or send to archived topics',async t=>{
  const h=imageHarness(t), get=id=>h.elements.get('capture-'+id);
  await h.open();
  h.override('list',()=>({conversations:[{id:A,shared:true},{id:B,role_archived:true}]}));
  h.receive(offer);
  await flush();
  for (const id of [A,B]) {
    get('topic').value=id;
    await get('topic').fire('change');
    assert.equal(get('accept').disabled,true);
    await get('accept').fire('click');
  }
  assert.deepEqual(h.capture,[{op:'record_ready',...recording}]);
  h.receive({id:offer.id,op:'end'});
  assert.equal(get('picker').open,false);
});
