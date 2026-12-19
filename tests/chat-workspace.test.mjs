import test from 'node:test';
import assert from 'node:assert/strict';
import {harness, flush, target, A, B} from './chat-ui-fixture.mjs';

const remote = {node_id:'remote-node-00002', role_id:'default'};
const base = {activity_seq:4, activity_kind:'assistant', unread:true, state:'ready'};
const local = {...base,id:A,title:'Notes',updated_at:'2026-10-03T10:00:00Z',unread:false};
const outgoing = {...base,id:B,title:'CI',shared:true,source_node_id:target.node_id,updated_at:'2026-10-01T00:00:00Z',
  last_activity_at:'2026-10-04T10:00:00Z',preview:'CI passed'};

function workspace(t, wide = false) {
  const h = harness(true,(elements,Node)=>{
    if (wide) {
      const media = new Node();
      media.matches = true;
      window.matchMedia = () => media;
    }
    const unread = new Node();
    unread.hidden=true;
    elements.set('chat-unread',unread);
  });
  t.after(h.close);
  h.setRunning(false);
  h.get=id=>h.elements.get(id);
  h.click=async id=>{await h.get(id).fire('click');await flush();};
  h.calls=action=>h.requests.filter(r=>r.action===action);
  h.override('hello',()=>({nodes:[{...target,name:'Studio'},{...remote,name:'Workstation'}]}));
  h.override('peer_hello',r=>({target:r.target}));
  h.override('list',r=>({target:r.target,conversations:r.target.node_id===target.node_id ? [local] : [outgoing]}));
  const meta = r => ({target:r.target,conversation:r.conversation_id===B ? outgoing : local});
  h.override('history',meta);
  h.override('select',meta);
  h.override('inbox',r=>({inbox:r.target.node_id===remote.node_id ? {unread_count:1,
    latest:{id:B,target:remote,activity_seq:5,unread:true}} : {unread_count:0}}));
  h.override('results',r=>({results:{next:r.offset,items:[]}}));
  return h;
}

test('a remote answer is visible from another draft and read at the rendered sequence only after all results', async t=>{
  const h=workspace(t);
  await h.open();
  h.setDraft('do not send');
  await h.resultTick(120);
  assert.match(h.get('chat-unread').textContent,/1/);
  assert.match(h.get('chat-unread').title,/Workstation/);
  assert.equal(h.panel.liveTarget().conversation_id,A);
  assert.equal(h.editor.snapshot().text,'do not send');
  assert.equal(h.calls('mark_read').length,0);
  await h.click('chat-history');
  const list=h.get('chat-conversations');
  assert.match(list.children[0].textContent,/CI passed/);
  assert.equal(list.children[0].dataset.unread,'true');
  h.get('chat-search').value='studio';
  await h.get('chat-search').fire('input');
  assert.equal(list.children.length,2);
  h.get('chat-search').value='workstation';
  await h.get('chat-search').fire('input');
  assert.equal(list.children.length,1);
  assert.equal(h.calls('mark_read').length,0);
  await h.click('chat-unread');
  assert.equal(h.get('chat-search').value,'');
  assert.equal(h.panel.liveTarget().conversation_id,B);
  assert.equal(h.panel.liveTarget().remote,true);
  assert.equal(h.editor.snapshot().text,'');
  h.override('results',r=>({results:r.offset===0 ?
    {items:[{id:'build',sequence:1,conversation_id:B,text:'CI passed'}],next:1,has_more:true} :
    {items:[],next:1,has_more:false}}));
  await h.resultTick(0);
  assert.equal(h.calls('mark_read').length,0);
  await h.resultTick(50);
  assert.deepEqual(h.calls('mark_read').map(r=>[r.target,r.conversation_id,r.activity_seq]),[[remote,B,4]]);
  assert.equal(h.calls('enqueue').length,0);
});

test('the unread shortcut filters loaded rows without restarting reads or resetting an already filtered list', async t=>{
  const h = workspace(t,true);
  h.override('inbox',()=>({inbox:{unread_count:1}}));
  h.override('list',r=>({target:r.target, conversations:r.target.node_id===target.node_id ?
    [local,{...local,id:B,title:'Other inbox',unread:true}] : [outgoing]}));
  await h.open();
  await h.resultTick(120);
  const list=h.get('chat-conversations'), [first,,last]=list.children;
  const before=h.calls('list').length;
  await h.click('chat-unread');
  assert.equal(list.children.length,2);
  assert.equal(list.children[0],first);
  assert.equal(list.children[1],last);
  list.scrollTop=36;
  await h.click('chat-unread');
  assert.equal(list.scrollTop,36);
  assert.equal(h.calls('list').length,before);
  assert.equal(h.calls('mark_read').length,0);
});

test('the unread shortcut widens a restricted directory once and keeps known matches until the unfiltered page arrives',async t=>{
  const h=workspace(t,true);
  const mine={...local,id:B,unread:true,title:'Local unread'};
  h.override('inbox',()=>({inbox:{unread_count:1}}));
  h.override('list',r=>({target:r.target,conversations:r.target.node_id===target.node_id ? [local,mine] : [outgoing]}));
  await h.open();
  await h.resultTick(120);
  const list=h.get('chat-conversations'), relation=h.get('chat-relation');
  relation.value=target.node_id;
  await relation.fire('change');await flush();
  const known=list.children[1];
  h.get('chat-search').value='Local';
  await h.get('chat-search').fire('input');
  const before=h.calls('list').length;
  h.hold('list');
  await h.click('chat-unread');
  await h.click('chat-unread');
  assert.equal(relation.value,'');
  assert.equal(h.get('chat-search').value,'');
  assert.equal(h.get('chat-list-status').textContent,'');
  assert.equal(list.children.length,1);
  assert.equal(list.children[0],known);
  assert.deepEqual(h.calls('list').slice(before).map(r=>[r.target.node_id,r.offset,r.relation_node_id]),
    [[target.node_id,0,undefined],[remote.node_id,0,undefined]]);
  h.reply('list');await flush();
  assert.equal(list.children[0],known);
  h.reply('list');await flush();
  assert.equal(list.children.length,2);
  assert.equal(list.children[1],known);
});

async function pendingRead(t) {
  const h = workspace(t,true);
  // A local topic with the same ID makes a node-blind removal visible.
  const other = {...local, id:B, unread:true, title:'Personal notes'};
  h.override('list', r=>({target:r.target, conversations:r.target.node_id===target.node_id ? [local,other] : [outgoing]}));
  await h.open();
  await h.click('chat-unread-only');
  const list = h.get('chat-conversations');
  const [topic, neighbour] = list.children;
  assert.match(topic.textContent,/CI passed/);
  assert.match(neighbour.textContent,/Personal notes/);
  h.hold('mark_read');
  await topic.fire('click'); await flush();
  await h.resultTick(0); await flush();
  assert.equal(h.calls('mark_read').length,1);
  assert.equal(list.children[0],topic);
  assert.equal(topic.getAttribute('aria-current'),'true');
  assert.equal(neighbour.getAttribute('aria-current'),null);
  return {h,list,topic,neighbour};
}

test('an acknowledged row disappears once, even when an older directory arrives late',async t=>{
  const {h,list,neighbour} = await pendingRead(t);
  h.hold('list');
  await h.resultTick(120); await flush();
  assert.equal(h.get('chat-list-status').textContent,'');
  const before = h.calls('list').length;
  h.reply('mark_read',{target:remote}); await flush();
  assert.equal(h.calls('list').length,before);
  assert.equal(list.children.length,1);
  assert.equal(list.children[0],neighbour);
  h.reply('list',{target:remote,conversations:[outgoing]}); await flush();
  assert.equal(list.children.length,1);
  assert.equal(list.children[0],neighbour);
  await h.click('chat-unread-only');
  assert.match(list.children[0].textContent,/CI passed/);
  assert.equal(list.children[0].dataset.unread,undefined);
  assert.equal(list.children[0].getAttribute('aria-label'),null);
  assert.equal(neighbour.dataset.unread,'true');
  await h.click('chat-unread-only');
  h.override('inbox',r=>({inbox:r.target.node_id===remote.node_id ? {unread_count:1,latest:{id:B,activity_seq:6}} : {unread_count:0}}));
  await h.resultTick(120); await flush();
  assert.deepEqual(h.calls('list').at(-1).target,remote);
  h.reply('list',{target:remote,conversations:[{...outgoing,activity_seq:6,preview:'New reply'}]}); await flush();
  assert.match(list.children[0].textContent,/New reply/);
  assert.equal(list.children[1],neighbour);
});

test('an older receipt cannot clear a newer unread activity on the same button',async t=>{
  const {h,list,topic,neighbour} = await pendingRead(t);
  h.override('list',r=>({target:r.target,conversations:[{...outgoing,activity_seq:5,preview:'Later reply'}]}));
  await h.resultTick(120); await flush();
  assert.match(topic.textContent,/Later reply/);
  h.reply('mark_read',{target:remote}); await flush();
  assert.equal(list.children[0],topic);
  assert.equal(list.children[1],neighbour);
  assert.equal(topic.dataset.unread,'true');
});

test('a failed read receipt keeps the clicked topic unread and it can be opened again',async t=>{
  const {h,list,topic} = await pendingRead(t);
  h.reply('mark_read',{target:remote,error:{code:'unavailable',message:'offline'}}); await flush();
  assert.equal(list.children[0],topic);
  assert.equal(topic.dataset.unread,'true');
  await topic.fire('click'); await flush();
  await h.resultTick(0); await flush();
  assert.equal(h.calls('mark_read').length,2);
  h.reply('mark_read',{target:remote}); await flush();
  assert.equal(list.children.length,1);
});

test('folding the sidebar keeps the current reader and survives incoming activity, hide and Resume',async t=>{
  const h = workspace(t,true);
  await h.open();
  h.setDraft('keep writing');
  const sidebar = h.get('chat-sidebar');
  assert.equal(sidebar.hidden,false);
  const before = h.requests.length;
  for (let i=0; i<3; i++) await h.click('chat-history');
  assert.equal(h.requests.length,before);
  await h.resultTick(120);
  assert.equal(h.get('chat-unread').hidden,false);
  assert.equal(sidebar.hidden,true);
  assert.equal(h.calls('mark_read').length,0);
  h.bridge.emit({kind:'visibility',visible:false});
  h.bridge.emit({kind:'focus'});await flush();
  assert.equal(sidebar.hidden,true);
  await h.click('chat-expand');
  await h.click('chat-expand');
  assert.equal(sidebar.hidden,true);
  assert.equal(h.panel.liveTarget().conversation_id,A);
  assert.equal(h.editor.snapshot().text,'keep writing');
  await h.click('chat-unread');
  assert.equal(h.panel.liveTarget().conversation_id,B);
  assert.equal(sidebar.hidden,true);
  await h.click('chat-expand');
  await h.click('chat-history');
  assert.equal(sidebar.hidden,false);
  assert.equal(h.calls('enqueue').length,0);
});

test('narrow list navigation keeps the wide preference and opening multiple unread chats reveals the list',async t=>{
  const h = workspace(t,true);
  h.override('inbox',()=>({inbox:{unread_count:1}}));
  await h.open();
  await h.click('chat-history');
  const media = window.matchMedia(), sidebar = h.get('chat-sidebar');
  media.matches = false;
  await media.fire('change');
  await h.click('chat-history');
  assert.equal(sidebar.hidden,false);
  await h.get('chat-conversations').children[0].fire('click');await flush();
  assert.equal(sidebar.hidden,true);
  media.matches = true;
  await media.fire('change');
  assert.equal(sidebar.hidden,true);
  await h.resultTick(120);
  assert.equal(sidebar.hidden,true);
  await h.click('chat-unread');
  assert.equal(sidebar.hidden,false);
  assert.equal(h.get('chat-unread-only').getAttribute('aria-pressed'),'true');
});

test('tray quick input starts locally and Resume returns to the original remote topic without moving drafts',async t=>{
  const h=workspace(t);
  await h.open();
  await h.click('chat-history');
  await h.get('chat-conversations').children[0].fire('click');await flush();
  h.setDraft('on workstation');
  h.bridge.emit({kind:'visibility',visible:false});
  const reveals=[];
  h.editor.prepareReveal=id=>reveals.push([id,h.get('chat-panel').hidden,h.panel.liveTarget().remote,h.editor.snapshot().text]);
  h.bridge.emit({kind:'quick_input',id:'tray'});
  assert.deepEqual(reveals,[['tray',true,false,'']]);
  h.bridge.emit({kind:'focus'});await flush();
  assert.equal(h.panel.liveTarget().remote,false);
  assert.equal(h.panel.liveTarget().conversation_id,'');
  assert.equal(h.editor.snapshot().text,'');
  assert.match(h.get('chat-destination').textContent,/Studio/);
  h.setDraft('here only');
  await h.click('chat-expand');
  assert.equal(h.panel.liveTarget().conversation_id,B);
  assert.equal(h.panel.liveTarget().remote,true);
  assert.equal(h.editor.snapshot().text,'on workstation');
  h.bridge.emit({kind:'quick_input'});await flush();
  assert.equal(h.editor.snapshot().text,'here only');
  await h.click('chat-expand');
  assert.equal(h.editor.snapshot().text,'on workstation');
  assert.equal(h.calls('enqueue').length,0);
  assert.equal(reveals.length,1);
});

test('a delayed hello respects the final explicit return to quick input across hide and recall',async t=>{
  const h=workspace(t);
  h.hold('hello');
  h.bridge.emit({kind:'focus'});
  await h.click('chat-expand');
  assert.equal(h.get('chat-panel').hidden,false);
  await h.click('chat-expand');
  assert.equal(h.get('chat-panel').hidden,true);
  h.bridge.emit({kind:'visibility',visible:false});
  h.bridge.emit({kind:'visibility',visible:true});
  h.bridge.emit({kind:'focus'});
  h.reply('hello');await flush();
  assert.equal(h.get('chat-panel').hidden,true);
});

test('narrow recall preserves the conversation list over the thread',async t=>{
  const h=workspace(t);
  await h.open();
  await h.click('chat-history');
  const list=h.get('chat-sidebar');
  assert.equal(list.hidden,false);
  h.bridge.emit({kind:'visibility',visible:false});
  h.bridge.emit({kind:'visibility',visible:true});
  h.bridge.emit({kind:'focus'});await flush();
  assert.equal(list.hidden,false);
  assert.equal(h.calls('mark_read').length,0);
  await h.click('chat-history');
  assert.equal(list.hidden,true);
});

test('a pending handshake cannot trap the user in the launcher',async t=>{
  const h=workspace(t);
  h.hold('hello');
  h.bridge.emit({kind:'focus'});
  h.bridge.emit({kind:'open_workspace'});
  h.bridge.emit({kind:'quick_input'});
  assert.equal(h.get('chat-panel').hidden,true);
  h.bridge.emit({kind:'open_workspace'});
  assert.equal(h.get('chat-panel').hidden,false);
  h.bridge.emit({kind:'visibility',visible:false});
  h.bridge.emit({kind:'focus'});
  h.reply('hello');await flush();
  assert.equal(h.get('chat-panel').hidden,false);
});

test('a tray request arriving before the remote handshake preserves the old draft and keeps a fresh local question',async t=>{
  const h=workspace(t);
  h.setDraft('remote before restart');
  h.hold('hello');
  h.bridge.emit({kind:'quick_input'});
  h.bridge.emit({kind:'focus'});
  h.reply('hello', {}, {selected_node_id:remote.node_id});
  await flush();
  assert.equal(h.panel.liveTarget().remote,false);
  assert.equal(h.editor.snapshot().text,'');
  await h.click('chat-expand');
  assert.equal(h.panel.liveTarget().remote,true);
  assert.equal(h.editor.snapshot().text,'remote before restart');
});

test('late results cannot mark a chat read after it is hidden',async t=>{
  const h=workspace(t);
  await h.open();await h.resultTick(120);await h.click('chat-unread');
  h.hold('results');
  const pending=h.resultTick(0);await flush();
  h.bridge.emit({kind:'visibility',visible:false});
  h.reply('results');
  await pending;
  assert.equal(h.calls('mark_read').length,0);
});

test('returning to a chat restores the reader anchor without borrowing another topic’s position',async t=>{
  const h=workspace(t);
  await h.open();
  const scroll=h.get('chat-scroll');
  scroll.scrollTop=120;
  h.bridge.emit({kind:'quick_input'});await flush();
  scroll.scrollTop=0;
  h.bridge.emit({kind:'open_workspace'});await flush();
  assert.equal(h.panel.liveTarget().conversation_id,A);
  assert.equal(scroll.scrollTop,120);
});

test('Resume returns to an unsent new conversation even when another thread has history',async t=>{
  const h=workspace(t);
  await h.open();
  await h.choose(remote.node_id);
  h.setDraft('for the next CI run');
  h.bridge.emit({kind:'quick_input'});await flush();
  assert.equal(h.editor.snapshot().text,'');
  assert.equal(h.panel.liveTarget().remote,false);
  h.bridge.emit({kind:'open_workspace'});await flush();
  assert.equal(h.panel.liveTarget().remote,true);
  assert.equal(h.panel.liveTarget().conversation_id,'');
  assert.equal(h.editor.snapshot().text,'for the next CI run');
  assert.equal(h.calls('prepare').length,0);
});

test('clicking a saved quick-input draft from the sidebar keeps the workspace and list expanded',async t=>{
  const h=workspace(t,true);
  h.get('chat-panel').hidden=true;
  h.restore('');
  h.bridge.emit({kind:'focus'});await flush();
  assert.equal(h.get('chat-panel').hidden,true);
  h.setDraft('/');
  await h.click('chat-history');
  const list=h.get('chat-conversations');
  assert.equal(h.get('chat-panel').hidden,false);
  assert.equal(h.get('chat-sidebar').hidden,false);
  await list.children.find(row=>row.textContent.includes('Notes')).fire('click');await flush();
  const draftRow=list.children.find(row=>row.textContent.includes('Studio') && row.textContent.includes('/'));
  assert.ok(draftRow);
  await draftRow.fire('click');await flush();
  assert.equal(h.get('chat-panel').hidden,false);
  assert.equal(h.get('chat-sidebar').hidden,false);
  assert.equal(h.editor.snapshot().text,'/');
  assert.equal(h.panel.liveTarget().conversation_id,'');
  assert.equal(h.panel.liveTarget().remote,false);
  await h.choose(target.node_id);
  assert.equal(h.editor.snapshot().text,'');
  assert.ok(list.children.some(row=>row.textContent.includes('Studio') && row.textContent.includes('/')));
  await h.click('chat-expand');
  assert.equal(h.get('chat-panel').hidden,true);
  assert.equal(h.editor.snapshot().text,'/');
});

test('clicking a saved remote quick-input draft from the sidebar keeps the workspace expanded',async t=>{
  const h=workspace(t,true);
  h.restore('');
  h.bridge.emit({kind:'focus'});await flush();
  await h.click('chat-destination');
  const pick=h.get('chat-role-list').children.find(row=>row.children[0].dataset.address===remote.node_id)?.children[0];
  assert.ok(pick);
  await pick.fire('click');await flush();
  assert.equal(h.get('chat-panel').hidden,true);
  assert.equal(h.panel.liveTarget().remote,true);
  h.setDraft('/deploy');
  await h.click('chat-history');
  const list=h.get('chat-conversations');
  await list.children.find(row=>row.textContent.includes('Notes')).fire('click');await flush();
  assert.equal(h.panel.liveTarget().remote,false);
  const draftRow=list.children.find(row=>row.textContent.includes('Workstation') && row.textContent.includes('/deploy'));
  assert.ok(draftRow);
  await draftRow.fire('click');await flush();
  assert.equal(h.get('chat-panel').hidden,false);
  assert.equal(h.get('chat-sidebar').hidden,false);
  assert.equal(h.editor.snapshot().text,'/deploy');
  assert.equal(h.panel.liveTarget().remote,true);
  assert.equal(h.panel.liveTarget().conversation_id,'');
  await h.click('chat-expand');
  assert.equal(h.get('chat-panel').hidden,true);
  assert.equal(h.panel.liveTarget().remote,false);
});

test('leaving a group refreshes collapsed quick input targets, drops stale recent entries, and returns blank remote drafts locally',async t=>{
  const h=workspace(t,true);
  let activeNodes=[{...target,name:'Studio'},{...remote,name:'Workstation'}];
  h.override('hello',()=>({nodes:activeNodes}));
  h.get('chat-panel').hidden=true;
  h.restore('');
  h.bridge.emit({kind:'focus'});await flush();
  await h.click('chat-destination');
  assert.equal(h.get('chat-role-list').children.length,2);
  const pick=h.get('chat-role-list').children.find(row=>row.children[0].dataset.address===remote.node_id)?.children[0];
  assert.ok(pick);
  await pick.fire('click');await flush();
  assert.equal(h.panel.liveTarget().remote,true);
  // Leave the group while collapsed on a blank remote draft.
  activeNodes=[{...target,name:'Studio'}];
  h.bridge.emit({kind:'chat_changed',conversation_id:''});
  await h.resultTick(100);
  await flush();
  assert.equal(h.panel.liveTarget().remote,false);
  await h.click('chat-destination');
  const rows=h.get('chat-role-list').children;
  assert.equal(rows.length,1);
  assert.equal(rows[0].children[0].dataset.address,target.node_id);
  assert.equal(rows[0].textContent.includes('Workstation'),false);
});

test('opening the @ target picker refreshes the node directory even without a prior visibility or chat_changed event',async t=>{
  const h=workspace(t,true);
  let activeNodes=[{...target,name:'Studio'},{...remote,name:'Workstation'}];
  h.override('hello',()=>({nodes:activeNodes}));
  h.get('chat-panel').hidden=true;
  h.restore('');
  h.bridge.emit({kind:'focus'});await flush();
  await h.click('chat-destination');
  assert.equal(h.get('chat-role-list').children.length,2);
  await h.click('chat-role-cancel');
  activeNodes=[{...target,name:'Studio'}];
  await h.click('chat-destination');
  const rows=h.get('chat-role-list').children;
  assert.equal(rows.length,1);
  assert.equal(rows[0].children[0].dataset.address,target.node_id);
});
