import test from 'node:test';
import assert from 'node:assert/strict';
import {domFixture,tick,deferred} from './web-fixture.mjs';
import {toolSettings} from '../web/tool-settings.mjs';
import {setLocale} from '../web/sharedweb/i18n.mjs';
setLocale('en-US');

function fixture(t,{read,write}={}){
 const dom=domFixture(),previous=globalThis.document;
 globalThis.document=dom.document;t.after(()=>{globalThis.document=previous;});
 const calls=[];
 const state={workspace_id:'workspace',authorized:true,supported:true,ready:true,policy_revision:'policy'};
 const scope={active:true};
 const controller=toolSettings({api:read??(async()=>state),post:async(path,body)=>{calls.push({path,body});return write?.(path,body)??{...state,authorized:body.enabled,policy_revision:'saved'};},listen:(el,event,fn)=>el.addEventListener(event,fn),session:()=>scope});
 const input=dom.select('#assistant-tools-enabled'),status=dom.select('#assistant-tools-status'),dialog=dom.select('#settings');
 return {...dom,calls,input,status,controller,scope,open:()=>{dialog.showModal();return controller.open();},close:()=>dialog.close(),toggle:async value=>{input.checked=value;input.fire('change');await tick();}};
}

test('tool settings display effective permission and save only the dedicated policy',async t=>{
 const ui=fixture(t);await ui.open();
 assert.equal(ui.input.checked,true);assert.equal(ui.calls.length,0);
 await ui.toggle(false);
 assert.deepEqual(ui.calls,[{path:'/api/workspace/permission',body:{enabled:false,expected_revision:'policy'}}]);
 assert.equal(ui.input.checked,false);assert.equal(ui.input.disabled,false);
 await ui.toggle(true);
 assert.equal(ui.calls[1].body.expected_revision,'saved');
});

test('tool settings preserve explicit disabled permission without a write',async t=>{
 const ui=fixture(t,{read:async()=>({authorized:false,supported:true,ready:false,policy_revision:'off'})});await ui.open();
 assert.equal(ui.input.checked,false);assert.equal(ui.input.disabled,false);assert.equal(ui.calls.length,0);
});

test('reopening settings ignores an older permission response',async t=>{
 const first=deferred(),second=deferred();let count=0;
 const ui=fixture(t,{read:()=>++count===1?first.promise:second.promise});
 const old=ui.open();ui.close();const reopened=ui.open();
 second.resolve({workspace_id:'new',authorized:true,supported:true,ready:true,policy_revision:'new-policy'});await tick();
 first.resolve({workspace_id:'old',authorized:false,supported:true,ready:false,policy_revision:'old-policy'});await tick();
 await Promise.all([old,reopened]);
 assert.equal(ui.input.checked,true);await ui.toggle(false);
 assert.equal(ui.calls.at(-1).body.expected_revision,'new-policy');
});

test('busy and conflict failures restore server state and use readable messages',async t=>{
 for(const [messageKey,expected] of [['err.conv.busy_before_model_settings',/reply|stop/i],['err.workspace.conflict',/changed|again/i]]){
  const ui=fixture(t,{write:async()=>{throw {messageKey};}});await ui.open();await ui.toggle(false);
  assert.equal(ui.input.checked,true);assert.equal(ui.input.disabled,false);assert.match(ui.status.textContent,expected);
  assert.doesNotMatch(ui.status.textContent,/err\.|not_authorized/);
 }
});

test('lost save response reads authoritative state; failed reconciliation leaves permission unknown',async t=>{
 let changed=false,readFails=false;
 const ui=fixture(t,{read:async()=>{if(readFails)throw Error('offline');return {authorized:!changed,supported:true,ready:true,policy_revision:changed?'changed':'policy'};},write:async()=>{changed=true;throw Error('lost response');}});
 await ui.open();await ui.toggle(false);
 assert.equal(ui.input.checked,false);assert.equal(ui.input.indeterminate,false);assert.equal(ui.status.dataset.tone,undefined);
 readFails=true;await ui.toggle(true);
 assert.equal(ui.input.indeterminate,true);assert.equal(ui.input.disabled,true);assert.match(ui.status.textContent,/confirm/i);
});

test('failed initial read stays unknown and does not accept writes',async t=>{
 const ui=fixture(t,{read:async()=>{throw Error('offline');}});await ui.open();await ui.toggle(true);
 assert.equal(ui.input.indeterminate,true);assert.equal(ui.input.disabled,true);assert.equal(ui.calls.length,0);
});

test('a save finishing after close and reopen refreshes permission and its revision',async t=>{
 const pending=deferred();let saved=false,reads=0;
 const ui=fixture(t,{read:async()=>{reads++;return {authorized:!saved,supported:true,ready:true,policy_revision:saved?'new':'old'};},write:async()=>{await pending.promise;saved=true;return {authorized:false,supported:true,ready:true,policy_revision:'new'};}});
 await ui.open();await ui.toggle(false);assert.equal(ui.input.disabled,false);
 ui.close();await ui.open();assert.equal(ui.input.disabled,false);
 pending.resolve();await tick();await tick();
 assert.equal(reads,3);assert.equal(ui.input.checked,false);assert.equal(ui.input.disabled,false);
 await ui.toggle(true);assert.equal(ui.calls.at(-1).body.expected_revision,'new');
});

test('tool permission localization keeps current value',async t=>{
 const ui=fixture(t);await ui.open();setLocale('zh-CN');ui.controller.relocalize();
 assert.equal(ui.input.checked,true);assert.match(ui.status.textContent,/下一条消息/);
 setLocale('en-US');ui.controller.relocalize();assert.equal(ui.input.checked,true);
});

test('confirmation mode and always-allowed list update live and hide when empty',async t=>{
 let server={
  workspace_id:'workspace',authorized:true,supported:true,ready:true,policy_revision:'policy',
  execution_mode:'standard',allowed_items:[{id:'tr_1',kind:'folder',label:'D:\\Reports'}],
 };
 const ui=fixture(t,{
  read:async()=>structuredClone(server),
  write:async(_path,body)=>{
   if(body.execution_mode)server={...server,execution_mode:body.execution_mode};
   if(body.remove_rule_id)server={...server,allowed_items:server.allowed_items.filter(item=>item.id!==body.remove_rule_id)};
   return structuredClone(server);
  },
 });
 const trust=ui.select('#assistant-tools-trust');
 const modeStd=ui.select('#assistant-tools-mode-standard');
 const modeTurbo=ui.select('#assistant-tools-mode-turbo');
 const allowedBox=ui.select('#assistant-tools-allowed');
 const allowedList=ui.select('#assistant-tools-allowed-list');
 await ui.open();

 assert.equal(trust.hidden,false);
 assert.equal(modeStd.checked,true);
 assert.equal(allowedBox.hidden,false);
 assert.equal(allowedList.children.length,1);

 modeStd.checked=false;modeTurbo.checked=true;modeTurbo.fire('change');await tick();
 assert.deepEqual(ui.calls.at(-1),{path:'/api/workspace/permission',body:{execution_mode:'turbo'}});
 assert.equal(modeTurbo.checked,true);

 const removeBtn=allowedList.children[0].children[1];
 removeBtn.fire('click');
 await tick();
 assert.deepEqual(ui.calls.at(-1),{path:'/api/workspace/permission',body:{remove_rule_id:'tr_1'}});
 assert.equal(allowedBox.hidden,true);
});

test('removing always-allowed rules one by one keeps trust panel visible and master switch checked while saving',async t=>{
 let server={
  workspace_id:'workspace',authorized:true,supported:true,ready:true,policy_revision:'policy',
  execution_mode:'standard',
  allowed_items:[
   {id:'tr_1',kind:'folder',label:'C:\\Users\\Public\\Pictures'},
   {id:'tr_2',kind:'command',label:'git.exe (C:\\Program Files\\Git\\cmd)'},
  ],
 };
 const inFlight=[];
 const ui=fixture(t,{
  read:async()=>structuredClone(server),
  write:async(_path,body)=>{
   const p=deferred();
   inFlight.push({body,resolve:()=>{
    if(body.remove_rule_id)server={...server,allowed_items:server.allowed_items.filter(item=>item.id!==body.remove_rule_id)};
    p.resolve(structuredClone(server));
   }});
   return p.promise;
  },
 });
 const trust=ui.select('#assistant-tools-trust');
 const allowedBox=ui.select('#assistant-tools-allowed');
 const allowedList=ui.select('#assistant-tools-allowed-list');
 await ui.open();

 assert.equal(ui.input.checked,true);
 assert.equal(trust.hidden,false);
 assert.equal(allowedBox.hidden,false);
 assert.equal(allowedList.children.length,2);
 const secondRowBefore=allowedList.children[1];

 // Remove first item: while POST is in flight, trustBox/allowedBox must NOT hide and unrelated controls stay enabled.
 allowedList.children[0].children[1].fire('click');
 assert.equal(ui.input.checked,true);
 assert.equal(trust.hidden,false);
 assert.equal(allowedBox.hidden,false);
 assert.equal(allowedList.children[1],secondRowBefore);
 assert.equal(Boolean(secondRowBefore.children[1].disabled),false);

 inFlight.shift().resolve();
 await tick();
 assert.equal(trust.hidden,false);
 assert.equal(allowedBox.hidden,false);
 assert.equal(allowedList.children.length,1);
 assert.equal(allowedList.children[0],secondRowBefore);
 assert.equal(Boolean(secondRowBefore.children[1].disabled),false);

 // Remove remaining item: while POST is in flight, trustBox/allowedBox still stay visible.
 allowedList.children[0].children[1].fire('click');
 assert.equal(ui.input.checked,true);
 assert.equal(trust.hidden,false);
 assert.equal(allowedBox.hidden,false);

 inFlight.shift().resolve();
 await tick();
 assert.equal(ui.input.checked,true);
 assert.equal(trust.hidden,false);
 assert.equal(allowedBox.hidden,true);
});

test('switching execution mode and reopening settings keeps master switch enabled and status text stable without flicker',async t=>{
 const pending=deferred();
 const server={workspace_id:'workspace',authorized:true,supported:true,ready:true,policy_revision:'policy',execution_mode:'standard',allowed_items:[]};
 const ui=fixture(t,{
  read:async()=>structuredClone(server),
  write:async(_path,body)=>{await pending.promise;server.execution_mode=body.execution_mode;return structuredClone(server);},
 });
 const modeTurbo=ui.select('#assistant-tools-mode-turbo');
 const trust=ui.select('#assistant-tools-trust');
 await ui.open();
 const hintBefore=ui.status.textContent;
 modeTurbo.checked=true;modeTurbo.fire('change');
 assert.equal(ui.input.disabled,false);
 assert.equal(ui.status.textContent,hintBefore);
 assert.equal(trust.getAttribute('aria-busy'),'true');
 pending.resolve();await tick();
 assert.equal(ui.status.textContent,hintBefore);
 assert.equal(trust.getAttribute('aria-busy'),'false');

 const reopenRead=deferred();
 const ui2=fixture(t,{read:()=>reopenRead.promise});
 const firstOpen=ui2.open();
 reopenRead.resolve(structuredClone(server));
 await firstOpen;
 const steadyStatus=ui2.status.textContent;
 const secondOpen=ui2.open();
 assert.equal(ui2.status.textContent,steadyStatus);
 assert.equal(ui2.input.disabled,false);
 reopenRead.resolve(structuredClone(server));
 await secondOpen;
 assert.equal(ui2.status.textContent,steadyStatus);
});

test('R3-6: master toggle clicked while execution mode save is in flight queues and uses latest policy_revision',async t=>{
 let server={workspace_id:'workspace',authorized:true,supported:true,ready:true,policy_revision:'rev-1',execution_mode:'standard',allowed_items:[]};
 const modeGate=deferred();
 let writeNum=0;
 const ui=fixture(t,{
  read:async()=>structuredClone(server),
  write:async(_path,body)=>{
   writeNum+=1;
   if(writeNum===1){
    await modeGate.promise;
    server={...server,execution_mode:body.execution_mode,policy_revision:'rev-2'};
    return structuredClone(server);
   }
   server={...server,authorized:body.enabled,policy_revision:'rev-3'};
   return structuredClone(server);
  },
 });
 const trust=ui.select('#assistant-tools-trust');
 const modeTurbo=ui.select('#assistant-tools-mode-turbo');
 await ui.open();

 modeTurbo.checked=true;modeTurbo.fire('change');
 assert.equal(ui.input.disabled,false);
 ui.input.checked=false;ui.input.fire('change');
 assert.equal(ui.input.checked,false);
 assert.equal(trust.hidden,true);
 assert.equal(ui.calls.length,1);

 modeGate.resolve();
 for(let i=0;i<6;i++)await tick();
 assert.equal(ui.calls.length,2);
 assert.deepEqual(ui.calls[1],{path:'/api/workspace/permission',body:{enabled:false,expected_revision:'rev-2'}});
 assert.equal(ui.input.checked,false);
 assert.equal(trust.hidden,true);
});

test('R4-3: closing settings does not drop a queued tool permission revoke',async t=>{
 let server={workspace_id:'workspace',authorized:true,supported:true,ready:true,policy_revision:'rev-1',execution_mode:'standard',allowed_items:[]};
 const modeGate=deferred();
 const ui=fixture(t,{
  read:async()=>structuredClone(server),
  write:async(_path,body)=>{
   if(body.execution_mode){
    await modeGate.promise;
    server={...server,execution_mode:body.execution_mode,policy_revision:'rev-2'};
    return structuredClone(server);
   }
   server={...server,authorized:body.enabled,policy_revision:'rev-3'};
   return structuredClone(server);
  },
 });
 await ui.open();
 const modeTurbo=ui.select('#assistant-tools-mode-turbo');
 modeTurbo.checked=true;modeTurbo.fire('change');
 ui.input.checked=false;ui.input.fire('change');
 ui.close();

 modeGate.resolve();
 for(let i=0;i<6;i++)await tick();
 assert.equal(ui.calls.length,2);
 assert.deepEqual(ui.calls[1],{path:'/api/workspace/permission',body:{enabled:false,expected_revision:'rev-2'}});
 assert.equal(server.authorized,false);
});

test('R4-4: double-clicking rule remove while in flight does not duplicate removal or strand next rule',async t=>{
 let server={
  workspace_id:'workspace',authorized:true,supported:true,ready:true,policy_revision:'rev-1',execution_mode:'standard',
  allowed_items:[
   {id:'r1',kind:'folder',label:'D:\\One'},
   {id:'r2',kind:'folder',label:'D:\\Two'},
  ],
 };
 const firstGate=deferred();
 const ui=fixture(t,{
  read:async()=>structuredClone(server),
  write:async(_path,body)=>{
   if(body.remove_rule_id==='r1'&&ui.calls.length===1)await firstGate.promise;
   server={...server,allowed_items:server.allowed_items.filter(item=>item.id!==body.remove_rule_id)};
   return structuredClone(server);
  },
 });
 await ui.open();
 const list=ui.select('#assistant-tools-allowed-list');
 const btn1=list.children[0].children[1];
 const btn2=list.children[1].children[1];

 btn1.fire('click');
 btn1.fire('click');
 btn2.fire('click');
 assert.equal(ui.calls.length,1);

 firstGate.resolve();
 for(let i=0;i<6;i++)await tick();
 assert.deepEqual(ui.calls.map(c=>c.body.remove_rule_id),['r1','r2']);
 assert.equal(server.allowed_items.length,0);
 assert.equal(ui.select('#assistant-tools-allowed').hidden,true);
});

test('R5-2: disabling master toggle after queued rule removal executes removal before revoke',async t=>{
 let server={
  workspace_id:'workspace',authorized:true,supported:true,ready:true,policy_revision:'rev-1',execution_mode:'standard',
  allowed_items:[{id:'r1',kind:'folder',label:'D:\\One'}],
 };
 const modeGate=deferred();
 const ui=fixture(t,{
  read:async()=>structuredClone(server),
  write:async(_path,body)=>{
   if(body.execution_mode){
    await modeGate.promise;
    server={...server,execution_mode:body.execution_mode,policy_revision:'rev-2'};
    return structuredClone(server);
   }
   if(body.remove_rule_id){
    server={...server,allowed_items:server.allowed_items.filter(item=>item.id!==body.remove_rule_id),policy_revision:'rev-3'};
    return structuredClone(server);
   }
   server={...server,authorized:body.enabled,policy_revision:'rev-4'};
   return structuredClone(server);
  },
 });
 await ui.open();
 const modeTurbo=ui.select('#assistant-tools-mode-turbo');
 const removeBtn=ui.select('#assistant-tools-allowed-list').children[0].children[1];

 modeTurbo.checked=true;modeTurbo.fire('change');
 removeBtn.fire('click');
 ui.input.checked=false;ui.input.fire('change');
 assert.equal(ui.calls.length,1);

 modeGate.resolve();
 for(let i=0;i<8;i++)await tick();
 assert.equal(ui.calls.length,3);
 assert.deepEqual(ui.calls[1].body,{remove_rule_id:'r1'});
 assert.deepEqual(ui.calls[2].body,{enabled:false,expected_revision:'rev-3'});
 assert.equal(server.allowed_items.length,0);
 assert.equal(server.authorized,false);
});
