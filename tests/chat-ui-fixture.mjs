import assert from 'node:assert/strict';
import {chatPanel} from '../internal/quickinput/assets/chat-ui.mjs';

export const target = {node_id:'reviewer-node-0001', role_id:'default'};
export const A = 'conversation-aaaa', B = 'conversation-bbbb';
export const message = index => ({id:`message-${index}`, role:'assistant', blocks:[{type:'text', text:`row ${index}`} ]});
export const flush = async () => { for (let index=0;index<30;index++) await Promise.resolve(); };

class Node {
  constructor(tag='div') {
    this.tagName=tag; this.children=[]; this.listeners=new Map(); this.attributes={}; this.dataset={};
    this.classList={toggle(){}}; this.hidden=false; this.scrollTop=0; this.clientHeight=100;
    this._text='';
  }
  get textContent() { return this._text + this.children.map(child=>child.textContent).join(''); }
  set textContent(value) { this._text=String(value); this.children=[]; }
  append(...children) { for (const child of children) { if (child.fragment) this.append(...[...child.children]); else { child.remove(); child.parent=this; this.children.push(child); } } }
  replaceChildren(...children) { this.children.forEach(child=>child.parent=null); this.children=[]; this._text=''; this.append(...children); }
  insertBefore(child, next) { child.remove(); const index=next?this.children.indexOf(next):-1; child.parent=this; this.children.splice(index<0?this.children.length:index,0,child); }
  remove() { if (this.parent) { const at=this.parent.children.indexOf(this); if(at>=0)this.parent.children.splice(at,1); this.parent=null; } }
  addEventListener(name, listener) { if(!this.listeners.has(name))this.listeners.set(name,[]); this.listeners.get(name).push(listener); }
  removeEventListener(name, listener) { this.listeners.set(name,(this.listeners.get(name)||[]).filter(value=>value!==listener)); }
  setAttribute(name, value) { this.attributes[name]=String(value); }
  getAttribute(name) { return this.attributes[name]??null; }
  removeAttribute(name) { delete this.attributes[name]; }
  focus() {}
  getBoundingClientRect() {
    const index=this.parent?.children.indexOf(this)??0;
    const top=this.dataset.messageId ? index*10-document.getElementById('chat-scroll').scrollTop : 0;
    return {top,bottom:top+10};
  }
  async fire(name) { await Promise.all((this.listeners.get(name)||[]).map(listener=>listener({}))); }
}

export function harness(queued = false) {
  const elements = new Map();
  const ids=['chat-panel','chat-scroll','chat-status','chat-conversations','chat-send','chat-stop','chat-older','chat-messages',
    'chat-draft-decision','chat-draft-cancel','chat-draft-discard','chat-expand','chat-conversation-name','chat-history','chat-new','chat-refresh','chat-latest','chat-pin','chat-connection'];
  for(const id of ids) elements.set(id,new Node());
  Object.defineProperty(elements.get('chat-scroll'),'scrollHeight',{get:()=>elements.get('chat-messages').children.length*10});
  globalThis.document={getElementById:id=>elements.get(id),createElement:tag=>new Node(tag),
    createDocumentFragment(){const node=new Node();node.fragment=true;return node;},createTextNode(text){const node=new Node('#text');node.textContent=text;return node;}};
  globalThis.window=new Node('window');
  let confirmations=0;
  window.confirm=()=>{confirmations++;return false;};
  const timers=new Map(); let timerID=0;
  const originalSetTimeout=globalThis.setTimeout, originalClearTimeout=globalThis.clearTimeout;
  globalThis.setTimeout=(fn,ms)=>{timers.set(++timerID,{fn,ms});return timerID;};
  globalThis.clearTimeout=id=>timers.delete(id);
  const subscribers=new Set();
  const bridge={subscribe(fn){subscribers.add(fn);return()=>subscribers.delete(fn);},emit(value){for(const fn of [...subscribers])fn(value);}};
  const requests=[], held=[];
  const holdActions=new Set(), overrides=new Map();
  let running=true, draft='', revision=1, total=100, reset=false;
  let queueRevision=0;
  const queueState={entries:[],failures:[],paused:false,limit:8};
  const turn=()=>({id:'turn-00000000001',operation_id:'operation-000001',conversation_id:A,delivery:'accepted',
    run:running?'running':'completed',persistence:running?'pending':'saved',assistant_message_id:running?'':'final-message'});
  let staged=null;
  const editor={stageSubmission(operation,snapshot){staged={operation,...snapshot};draft='';return true;},
    restoreSubmission(operation){if(staged?.operation!==operation||staged.revision!==revision)return false;draft=staged.text;staged=null;return true;},
    snapshot:()=>({text:draft,revision}),clearIfRevision:expected=>{if(expected===revision){staged=null;draft='';revision++;return true;}return false;},setExpanded(){},onSubmit(fn){this.submit=fn;},
    post(kind,value){
      if(kind!=='chat')return;
      const request=value.chat;requests.push(request);
      const response={target,can_send:true,busy:running};
      switch(request.action){
        case 'hello': break;
        case 'connect': case 'connection': response.connection='connected'; break;
        case 'list': response.conversations=[{id:A,updated_at:'2026-10-27T00:00:00Z',state:'ready',title:'排查网络延迟',title_source:'generated'},{id:B,updated_at:'2026-10-26T00:00:00Z',state:'ready',title:'整理周报摘要',title_source:'fallback'}];break;
        case 'create': response.conversation={id:B,state:'ready'};break;
        case 'select': if(request.conversation_id)response.conversation={id:request.conversation_id,state:'ready'};break;
        case 'prepare':
          response.conversation={id:B,state:'creating'};
          queueState.entries.push({kind:'create',state:'queued',operation_id:request.operation_id,conversation_id:B});break;
        case 'enqueue': {
          response.turn={id:request.operation_id,operation_id:request.operation_id,conversation_id:request.conversation_id,delivery:'queued',run:'queued'};
          queueState.entries.push({kind:'send',state:'queued',operation_id:request.operation_id,conversation_id:request.conversation_id,text:request.text,turn:response.turn});break;
        }
        case 'queue_item': response.queue_item=[...queueState.entries,...queueState.failures].find(item=>item.operation_id===request.operation_id);break;
        case 'cancel':
          response.turn={...queueState.active,run:'cancelled'};queueState.active=null;break;
        case 'history':
          response.conversation={id:request.conversation_id,state:'ready'};
          response.turn=request.conversation_id===A?turn():null;
          { const offset=reset?0:request.offset??0;
            response.page={messages:request.conversation_id===A?Array.from({length:50},(_,i)=>message(total-offset-50+i)):[],cursor:'cursor',next_offset:offset+50,has_more:request.conversation_id===A && offset+50<total,reset}; }
          break;
        case 'reconcile': response.turn=turn();break;
        case 'submit': response.turn={...turn(),conversation_id:request.conversation_id,operation_id:request.operation_id};break;
      }
      if(queued)response.queue={...queueState,entries:queueState.entries.map(({text,...item})=>item),
        failures:queueState.failures.map(({text,...item})=>item),revision:++queueRevision};
      Object.assign(response, overrides.get(request.action)?.(request, response));
      const send = (extra={}, envelope={}) => bridge.emit({kind:'chat_result',id:value.id,reply:{...(queued && request.action==='enqueue' && !response.error ? {clear_sequence:request.draft_revision} : {}),...envelope,response:{...response,...extra}}});
      if(holdActions.has(request.action)) held.push({request,send});
      else queueMicrotask(()=>send());
    }};
  const panel=chatPanel(bridge,editor);
  return {elements,requests,bridge,editor,queueState,panel,
    hold(action){holdActions.add(action);}, override(action,fn){overrides.set(action,fn);},
    reply(action,response={},envelope={}){const index=held.findIndex(item=>item.request.action===action);assert.ok(index>=0);held.splice(index,1)[0].send(response,envelope);},
    get confirmations(){return confirmations;},setDraft(value){draft=value;revision++;},setRunning(value){running=value;},setTotal(value){total=value;},setReset(value){reset=value;},
    async open(){bridge.emit({kind:'focus'});await flush();await elements.get('chat-expand').fire('click');await flush();},
    async tick(){const entry=[...timers].find(([,value])=>value.ms===500);assert.ok(entry,'expected scheduled reconciliation');timers.delete(entry[0]);await entry[1].fn();await flush();},
    async mediaTick(){
      const entry=[...timers].find(([,value])=>value.ms===1400);
      if (!entry) return false;
      timers.delete(entry[0]);await entry[1].fn();await flush();return true;
    },
    async connectionTick(){const entry=[...timers].find(([,value])=>value.ms===1000);assert.ok(entry,'expected connection poll');timers.delete(entry[0]);await entry[1].fn();await flush();},
    async titleTick(){const entry=[...timers].find(([,value])=>value.ms>=1500);assert.ok(entry,'expected scheduled title refresh');timers.delete(entry[0]);await entry[1].fn();await flush();},
    async backfillTick(){const entry=[...timers].find(([,value])=>[300,1200,2500].includes(value.ms));assert.ok(entry,'expected scheduled backfill title refresh');timers.delete(entry[0]);await entry[1].fn();await flush();},
    get connectionTimers(){return [...timers.values()].filter(value=>value.ms===1000).length;},
    get titleTimers(){return [...timers.values()].filter(value=>value.ms>=1500).length;},
    get backfillTimers(){return [...timers.values()].filter(value=>[300,1200,2500].includes(value.ms)).length;},
    close(){panel.dispose();globalThis.setTimeout=originalSetTimeout;globalThis.clearTimeout=originalClearTimeout;}};
}
