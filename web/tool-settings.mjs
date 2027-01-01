import {$} from './sharedweb/ui.mjs';
import {webSearchSettings} from './web-search-settings.mjs';
import {t} from './sharedweb/i18n.mjs';
import {createRequestGuard, isRevisionConflict, settingsAttached} from './settings-async.mjs';
import {setText, setTone} from './settings-feedback.mjs';

// Permission has its own revision and applies immediately.
export function toolSettings({api,post,listen,session,confirm}) {
  const webSearch=webSearchSettings({api,post,listen,session,confirm});
  const input = /** @type {HTMLInputElement} */ ($('#assistant-tools-enabled'));
  const status = $('#assistant-tools-status');
  const dialog = /** @type {HTMLDialogElement} */ ($('#settings'));
  const trustBox = $('#assistant-tools-trust');
  const modeStandard = /** @type {HTMLInputElement | null} */ ($('#assistant-tools-mode-standard'));
  const modeTurbo = /** @type {HTMLInputElement | null} */ ($('#assistant-tools-mode-turbo'));
  const allowedBox = $('#assistant-tools-allowed'), allowedList = $('#assistant-tools-allowed-list');
  const toggleRow=input?.closest?.('.toggle-row');
  const viewGuard=createRequestGuard(session),queueGuard=createRequestGuard(session);
  let state=null,writeEpoch=0,loading=false,saving=false,toggling=false,desired=false,savingMode='',removingRuleId='';
  let queuedToggle=null,queuedMode='',activeSaveToken=0;
  let message='web.settings.tools.hint';
  const rows=new Map(),queuedRemovals=[];
  const qAlive=(scope,qGen)=>queueGuard.isAlive(scope,qGen);
  const effectiveAuthorized=()=>queuedToggle!==null?queuedToggle:(toggling?desired:state?.authorized===true);
  const stateMessage=()=>!state?.supported?'web.settings.tools.unsupported':
    state.authorized&&!state.ready?(state.unavailable_reason==='reconciliation_required'?
      'web.settings.tools.reconciliation':'web.settings.tools.unavailable'):'web.settings.tools.hint';
  function clearQueue(){queuedToggle=null;queuedMode='';queuedRemovals.length=0;}
  function rowNode(item){
    let row=rows.get(item.id);
    if(!row){
      const li=document.createElement('li');
      li.className='tools-allowed-item';
      const label=document.createElement('span');
      const btn=document.createElement('button');
      btn.type='button';
      btn.className='secondary';
      btn.dataset.removeRule=item.id;
      btn.addEventListener('click',()=>void setTrust({remove_rule_id:item.id}));
      li.append(label,btn);
      row={li,label,btn};
      rows.set(item.id,row);
    }
    const labelText=t(item.kind==='folder'?'web.settings.tools.allowed_folder':'web.settings.tools.allowed_command',{label:item.label});
    setText(row.label,labelText);
    setText(row.btn,t('web.settings.tools.remove_rule'));
    return row.li;
  }
  function renderAllowed(authorized){
    if(!allowedBox||!allowedList)return;
    const items=Array.isArray(state?.allowed_items)?state.allowed_items:[];
    const ids=new Set(items.map(item=>item.id));
    for(const id of [...rows.keys()])if(!ids.has(id))rows.delete(id);
    allowedBox.hidden=!authorized||items.length===0;
    const nodes=items.map(rowNode);
    const sameOrder=allowedList.children.length===nodes.length&&nodes.every((el,idx)=>allowedList.children[idx]===el);
    if(!sameOrder)allowedList.replaceChildren(...nodes);
  }
  function paint(){
    const authorized=effectiveAuthorized();
    input.checked=authorized;
    input.indeterminate=!state&&!saving;
    input.disabled=!state||!state.supported;
    const mode=(queuedMode||savingMode||state?.execution_mode)==='turbo'?'turbo':'standard';
    if(trustBox){
      trustBox.hidden=!state?.supported||!authorized;
      trustBox.setAttribute?.('aria-busy',String(saving));
    }
    toggleRow?.setAttribute?.('aria-busy',String(saving));
    if(modeStandard){
      modeStandard.checked=mode==='standard';
      modeStandard.disabled=!state?.supported||!authorized;
    }
    if(modeTurbo){
      modeTurbo.checked=mode==='turbo';
      modeTurbo.disabled=!state?.supported||!authorized;
    }
    renderAllowed(authorized);
    webSearch.show(state?.supported===true);
    const key=(!state&&loading)?'web.settings.tools.loading':message;
    setText(status,t(key));
    setTone(status,(!loading&&!saving&&key!=='web.settings.tools.hint')?'error':'');
  }
  function hasPendingQueue(){
    if(queuedRemovals.length>0)return true;
    if(queuedToggle!==null)return true;
    if(!state?.authorized)return false;
    return Boolean(queuedMode);
  }
  async function performToggle(nextEnabled,scope,vGen,qGen){
    desired=nextEnabled;toggling=true;savingMode='';
    if(viewGuard.isAlive(scope,vGen))paint();
    writeEpoch++;
    try{
      const latest=await post('/api/workspace/permission',{enabled:nextEnabled,expected_revision:state.policy_revision??''});
      writeEpoch++;
      if(qAlive(scope,qGen)){state=latest;message=stateMessage();}
    }catch(error){
      try{
        const latest=await api('/api/workspace/permission');
        writeEpoch++;
        if(qAlive(scope,qGen)){
          state=latest;
          message=(state.authorized===nextEnabled||hasPendingQueue())?stateMessage():failureMessage(error);
        }
      }catch{
        if(qAlive(scope,qGen)){state=null;clearQueue();message='web.settings.tools.unconfirmed';}
      }
    }finally{
      toggling=false;
    }
  }
  async function performTrust(payload,nextMode,scope,vGen,qGen){
    toggling=false;savingMode=nextMode;removingRuleId=payload.remove_rule_id||'';
    if(viewGuard.isAlive(scope,vGen))paint();
    writeEpoch++;
    try{
      const latest=await post('/api/workspace/permission',payload);
      writeEpoch++;
      if(qAlive(scope,qGen)){state=latest;message=stateMessage();}
    }catch(error){
      try{
        const latest=await api('/api/workspace/permission');
        writeEpoch++;
        if(qAlive(scope,qGen)){
          state=latest;
          message=hasPendingQueue()?stateMessage():failureMessage(error);
        }
      }catch{
        if(qAlive(scope,qGen)){clearQueue();message='web.settings.tools.unconfirmed';}
      }
    }finally{
      savingMode='';
      removingRuleId='';
    }
  }
  async function drainQueue(scope,vGen,qGen){
    while(qAlive(scope,qGen)&&state?.supported){
      if(state.authorized&&queuedRemovals.length>0){
        const nextRuleId=queuedRemovals.shift();
        const stillPresent=Array.isArray(state.allowed_items)&&state.allowed_items.some(item=>item.id===nextRuleId);
        if(stillPresent){
          await performTrust({remove_rule_id:nextRuleId},'',scope,vGen,qGen);
        }
        continue;
      }
      if(queuedToggle!==null){
        const nextEnabled=queuedToggle;
        queuedToggle=null;
        if(nextEnabled!==Boolean(state.authorized)){
          await performToggle(nextEnabled,scope,vGen,qGen);
        }
        continue;
      }
      if(state.authorized&&queuedMode){
        const nextMode=queuedMode;
        queuedMode='';
        if(nextMode!==state.execution_mode){
          await performTrust({execution_mode:nextMode},nextMode,scope,vGen,qGen);
        }
        continue;
      }
      break;
    }
  }
  async function runSerialized(scope,vGen,qGen,initialFn){
    const token=++activeSaveToken;
    saving=true;
    try{
      await initialFn();
      await drainQueue(scope,vGen,qGen);
    }finally{
      if(activeSaveToken===token){saving=false;toggling=false;savingMode='';removingRuleId='';}
      if(viewGuard.isAlive(scope,vGen))paint();
      else if(session()?.active&&settingsAttached(dialog))void open();
    }
  }
  async function open(){
    const scope=session(),vGen=viewGuard.next(),epochAtStart=writeEpoch;
    loading=true;paint();
    try{
      const latest=await api('/api/workspace/permission');
      if(!viewGuard.isAlive(scope,vGen))return;
      if(epochAtStart!==writeEpoch)return;
      state=latest;message=stateMessage();
    }catch{
      if(!viewGuard.isAlive(scope,vGen))return;
      state=null;message='web.settings.tools.load_failed';
    }finally{
      if(viewGuard.isAlive(scope,vGen)){
        loading=false;
        if(!saving&&hasPendingQueue())void runSerialized(scope,vGen,queueGuard.current(),async()=>{});
        else paint();
      }
    }
  }
  function failureMessage(error){
    if(error.code==='busy'||error.messageKey==='err.workspace.busy'||error.messageKey==='err.conv.busy_before_model_settings')return 'web.settings.tools.busy';
    if(isRevisionConflict(error,['err.workspace.conflict']))return 'web.settings.tools.conflict';
    return 'web.settings.tools.save_failed';
  }
  async function toggle(){
    const scope=session();
    if(!scope?.active||!state?.supported){paint();return;}
    const nextEnabled=Boolean(input.checked);
    if(saving||loading){
      queuedToggle=nextEnabled;
      if(!nextEnabled)queuedMode='';
      paint();
      return;
    }
    const vGen=viewGuard.next(),qGen=queueGuard.current();
    await runSerialized(scope,vGen,qGen,()=>performToggle(nextEnabled,scope,vGen,qGen));
  }
  async function setTrust(payload,nextMode=''){
    const scope=session();
    if(!scope?.active||!state?.supported||!effectiveAuthorized()){paint();return;}
    if(saving||loading){
      if(nextMode)queuedMode=nextMode;
      if(payload.remove_rule_id&&payload.remove_rule_id!==removingRuleId&&!queuedRemovals.includes(payload.remove_rule_id)){
        queuedRemovals.push(payload.remove_rule_id);
      }
      paint();
      return;
    }
    const vGen=viewGuard.next(),qGen=queueGuard.current();
    await runSerialized(scope,vGen,qGen,()=>performTrust(payload,nextMode,scope,vGen,qGen));
  }
  function stop(){webSearch.stop();viewGuard.invalidate();queueGuard.invalidate();loading=false;toggling=false;savingMode='';removingRuleId='';clearQueue();}
  listen(input,'change',()=>void toggle());
  if(modeStandard)listen(modeStandard,'change',()=>{if(modeStandard.checked)void setTrust({execution_mode:'standard'},'standard');});
  if(modeTurbo)listen(modeTurbo,'change',()=>{if(modeTurbo.checked)void setTrust({execution_mode:'turbo'},'turbo');});
  listen(dialog,'close',()=>{viewGuard.invalidate();loading=false;});
  return {
    open(){void webSearch.open();return open();}, stop, relocalize:paint,
    refresh(){return Promise.all([open(),webSearch.refresh()]);},
    closeState() {
      const search = webSearch.closeState?.();
      return {...search, pending: Boolean(search?.pending || saving || toggling || hasPendingQueue())};
    },
  };
}
