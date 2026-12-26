import {commandQuery} from './command-model.mjs';
import {capturePicker} from './chat-capture-picker.mjs';
import {conversationTitle} from './chat-history-view.mjs';
import {hasKey,t} from './i18n.mjs';

const chunkSize=24*1024;
const limit=128*1024*1024;
const changed='quickinput.capture.changed';
const failure=messageKey=>Object.assign(new Error(t(messageKey)),{messageKey});

// Each direction holds at most one copy in flight. The next chunk is only
// emitted after the other end has acknowledged the exact next offset.
export function captureTransfer(send,onFile) {
  let outgoing,incoming;
  function reset(id,code) {
    if (!id || outgoing?.id===id) {
      outgoing?.reject(failure(code || changed));
      outgoing=undefined;
    }
    if (!id || incoming?.id===id) incoming=undefined;
  }
  async function upload(op,id,file,active) {
    if (!file.size || file.size>limit) throw failure('err.chatimage.limit');
    for (let offset=0;offset<file.size;offset+=chunkSize) {
      const bytes=new Uint8Array(await file.slice(offset,offset+chunkSize).arrayBuffer());
      if (!active()) throw failure(changed);
      await /** @type {Promise<void>} */ (new Promise((resolve,reject)=>{
        const timer=setTimeout(()=>{outgoing=undefined;reject(failure('quickinput.capture.native.timeout'));},20000);
        outgoing={id,next:offset+bytes.length,resolve:()=>{clearTimeout(timer);resolve();},
          reject:error=>{clearTimeout(timer);reject(error);}};
        send({op,id,total:file.size,offset,data:btoa(String.fromCharCode(...bytes))});
      }));
    }
  }
  function receive({op,id,offset=0,total,data}) {
    if (op==='ack') {
      if (outgoing?.id!==id) return;
      if (offset===outgoing.next) outgoing.resolve();
      else outgoing.reject(failure('err.chatimage.invalid'));
      outgoing=undefined;
      return;
    }
    if (op!=='choose' && op!=='append') return;
    try {
      if (typeof data!=='string' || data.length>chunkSize*4/3 || !Number.isSafeInteger(total) || total<1 || total>limit) {
        throw failure('err.chatimage.limit');
      }
      const bytes=Uint8Array.from(atob(data),c=>c.charCodeAt(0));
      if (!incoming && !offset) incoming={op,id,total,next:0,parts:[]};
      if (!incoming || incoming.op!==op || incoming.id!==id || incoming.total!==total || offset!==incoming.next ||
          !bytes.length || offset+bytes.length>total) throw failure('err.chatimage.invalid');
      incoming.next+=bytes.length;
      incoming.parts.push(bytes);
      send({op:'ack',id,offset:incoming.next});
      if (incoming.next===total) {
        const file=new File(incoming.parts,'image.png',{type:'image/png'});
        incoming=undefined;
        void onFile(op,id,file);
      }
    } catch(error) {
      reset(id);
      send({op:'result',id,code:error.messageKey || 'err.chatimage.invalid'});
    }
  }
  return {receive,upload,reset};
}

function captureDrafts({query,editor,images,client,state,people,access,navigation,openAddress,connect,pending},picker) {
  let choosing=false;
  function snapshot() {
    return {
      selection:state.selection.epoch,generation:client.generation,local:client.local,node:client.node,role:client.role,
      scope:people.historyScope(people.current()),slot:images.slot,revision:editor.liveState()?.revision,
      images:images.revision,joined:Boolean(access.submission().join_shared),command:commandMode(),
    };
  }
  function unchanged(before) {
    const now=snapshot();
    return before && Object.keys(now).every(key=>before[key]===now[key]);
  }
  function commandMode() {
    return query('command-panel')?.hidden===false || commandQuery(editor.liveState()?.text)!==null;
  }
  function busy() {
    return !state.draft.ready || state.submission.sending || state.submission.creatingRequest || pending() || navigation.picking ||
      !editor.liveState() || commandMode() || query('chat-approvals')?.hidden===false;
  }
  async function append(file,before,active) {
    if (busy() || images.busy) throw failure('quickinput.node.busy');
    if (!active() || state.connection.denied || !unchanged(before) || (state.selection.selected && before.slot!==state.selection.selected) ||
        (client.remote && !before.scope)) throw failure(changed);
    if (access.locked()) throw failure(access.archived ? 'quickinput.people.role_archived' : 'quickinput.people.view');
    await images.appendCopy(file,{scope:before.scope,joined:before.joined,
      active:()=>active() && unchanged(before) && !state.connection.denied && !busy()});
    return true;
  }
  async function choose(file,active,source) {
    if (choosing) throw failure('quickinput.node.busy');
    choosing=true;
    try {
      if (!state.draft.started) await connect();
      if (!active() || !client.local) throw failure(changed);
      const selection=await picker.choose();
      if (!selection) return false;
      const {address,scope,row,current}=selection;
      let before=snapshot();
      if (!active() || (source && !await source.authorize()) || !active() || !unchanged(before)) throw failure(changed);
      if (scope!==people.historyScope(address) || images.busy || navigation.picking || !editor.liveState()) throw failure(changed);
      if (!current) {
        // openAddress installs the destination synchronously, then waits for
        // its handshake. Edits made during that wait require a fresh choice.
        const opened=openAddress(address,row.id ? row : null,'',{quick:Boolean(row.quick),wait:true});
        before=snapshot();
        if (!await opened) throw failure(changed);
      }
      if (!people.same(address) || state.selection.selected!==(row.id || '') || scope!==people.historyScope(address) ||
          Boolean(row.quick)!==state.selection.quick) throw failure(changed);
      return await append(file,before,active);
    } finally {choosing=false;}
  }
  return {append,choose,snapshot,busy,get choosing(){return choosing;}};
}

// The native sender owns the recording and enqueues it independently. Only a
// confirmed destination and the optional caption cross this page's bridge.
function recordingDelivery({client,connect,state,people,openAddress},picker,send) {
  /** @type {{id: any, token: any, total: any, choice?: any, selection?: number} | undefined} */
  let active;
  const matches=({id,token})=>active && id===active.id && token===active.token;
  function end(id) {
    if (!active || id && id!==active.id) return;
    active=undefined;
    picker.closeRecording();
  }
  async function offer({id,token,format,total},busy) {
    if (matches({id,token})) return;
    const cancel=()=>send({op:'record_cancel',id,token});
    if (active || busy || !state.draft.visible) return cancel();
    /** @type {{id: any, token: any, total: any, choice?: any, selection?: number}} */
    const request=active={id,token,total};
    send({op:'record_ready',id,token});
    try {
      const loading=!state.draft.started;
      const opened=picker.record({format,total,cancel,
        send(choice,text) {
          if (active!==request || request.choice) return;
          request.choice=choice;
          request.selection=state.selection.epoch;
          const {address,scope,row}=choice;
          send({op:'record_send',id,token,node_id:address.node_id,role_id:address.role_id,
            conversation_id:row.id || '',scope:address.node_id===client.local ? '' : scope,text});
        },
      },loading);
      if (!opened) return cancel();
      if (loading) {
        // Keep cancellation accessible during the very first desktop handshake.
        await connect();
        if (active!==request) return;
        if (client.local) picker.connected();
        else picker.cancel();
      }
    } catch {
      if (active===request) cancel();
    }
  }
  function receive(packet) {
    if (!active || !matches(packet)) return;
    if (packet.op==='record_progress') {
      if (packet.total===active.total) picker.progress(packet.offset ?? 0);
      return;
    }
    const {choice,selection}=active;
    end(packet.id);
    if (packet.code || !choice || !packet.conversation_id || !state.draft.visible || selection!==state.selection.epoch) return;
    const {address,scope,row}=choice;
    if (scope!==people.historyScope(address) || row.id && row.id!==packet.conversation_id) return;
    openAddress(address,{...row,id:packet.conversation_id},'',{expand:true,latest:true});
  }
  return {offer,receive,end,get busy(){return Boolean(active);}};
}

export function chatCapture(options) {
  const {query,listen,bridge,editor,images}=options;
  if (!query('capture-start') || !images) return {dispose() {}};
  const picker=capturePicker(options);
  const drafts=captureDrafts(options,picker);
  const {append,choose,snapshot,busy}=drafts;
  const send=capture=>editor.post('capture',{capture});
  const recording=recordingDelivery(options,picker,send);
  const transfer=captureTransfer(send,deliver);
  let origin,delivery,disposed=false;
  async function deliver(op,id,file) {
    if (delivery || drafts.choosing || recording.busy) return send({op:'result',id,code:'quickinput.node.busy'});
    const request=delivery={id};
    const active=()=>delivery===request && !disposed;
    let code;
    try {
      if (op==='append') {
        if (origin?.id!==id || !origin.draft) throw failure(changed);
        if (origin.blocked) throw failure('quickinput.node.busy');
        await append(file,origin.draft,active);
      } else if (!await choose(file,active,origin?.id===id && origin.source)) code='cancel';
    } catch(error) {
      const key=error.messageKey;
      code=hasKey(key) && key.length<=100 ? key : 'err.chatimage.invalid';
    } finally {
      if (active()) {
        delivery=undefined;
        send({op:'result',id,code});
      }
    }
  }
  async function viewAction(op,file,source) {
    if (origin || delivery || drafts.choosing || recording.busy) throw failure('quickinput.capture.native.busy');
    if (op==='attach') return append(file,snapshot(),source.active);
    if (op==='forward') return choose(file,()=>!disposed,source);
    const id=crypto.randomUUID();
    // The last ACK means that all bytes arrived. Pin creation and editor
    // startup can still fail, so keep feedback inside the modal viewer.
    const completion=new Promise(resolve=>{origin={id,source,resolve};});
    try {
      await transfer.upload(op,id,file,()=>origin?.id===id && source.active());
      const code=await completion;
      if (code) throw failure(code);
    } catch(error) {
      if (origin?.id===id) {
        origin=undefined;
        send({op:'cancel',id});
      }
      throw error;
    }
  }

  function end(id,code) {
    recording.end(id);
    transfer.reset(id,code);
    if (!id || origin?.id===id) {
      origin?.resolve?.(code);
      origin=undefined;
    }
    if (!id || delivery?.id===id) {
      delivery=undefined;
      picker.cancel();
    }
  }
  const menu=captureMenu(options,send,()=>{
    if (origin || delivery || drafts.choosing || recording.busy) return;
    const id=crypto.randomUUID();
    origin={id,draft:snapshot(),blocked:busy() || images.busy};
    return id;
  });
  const unsubscribe=bridge.subscribe(message=>{
    if (message.kind==='visibility' && !message.visible) {
      menu.close();
      if (!message.capture) picker.cancel();
    }
    if (message.kind==='init') end();
    if (message.kind!=='capture' || !message.capture) return;
    const packet=message.capture;
    if (packet.op==='prefs') menu.saved(packet);
    else if (packet.op==='record_offer') {
      menu.close();
      void recording.offer(packet,delivery || drafts.choosing || origin?.source);
    } else if (packet.op==='record_progress' || packet.op==='record_result') recording.receive(packet);
    else if (packet.op==='end' || packet.op==='error') {
      const viewer=origin?.id===packet.id && origin.source?.active();
      end(packet.id,packet.code);
      if (packet.code && !viewer) options.report(packet.code);
    } else transfer.receive(packet);
  });
  return {
    viewAction,
    get choosing(){return drafts.choosing || recording.busy;},
    dispose(){disposed=true;unsubscribe();menu.close();end();picker.dispose();},
  };
}

function captureMenu({query,listen,state,people,title,report},send,beginRequest) {
  const menu=query('capture-menu'), toggle=query('capture-options'), hide=query('capture-hide');
  let preference,revision,frame;
  function setMenu(open) {
    if (frame) {window.cancelAnimationFrame(frame);frame=undefined;}
    toggle.setAttribute('aria-expanded',String(open));
    menu.hidden=!open;
    if (open) {
      requestPreference('prefs');
      query('capture-take').focus();
    }
  }
  function requestPreference(op) {
    preference=crypto.randomUUID();
    hide.disabled=true;
    send({op,id:preference,...(op==='set_hide'?{hide:hide.checked,revision}:{})});
  }
  function begin() {
    const fromMenu=!menu.hidden;
    setMenu(false);
    query('input').focus({preventScroll:true});
    const start=()=>{
      if (!state.draft.visible) return;
      const id=beginRequest();
      if (!id) return report('quickinput.capture.native.busy');
      const topic=conversationTitle({id:state.selection.selected,title:state.selection.selected && title()});
      const label=people.assistant(people.current())+' · '+topic;
      send({op:'start',id,label:[...label.replace(/[\x00-\x1f]/g,' ')].slice(0,256).join('')});
    };
    // With auto-hide off the compositor needs one paint without the menu.
    if (fromMenu && window.requestAnimationFrame) frame=window.requestAnimationFrame(()=>{frame=window.requestAnimationFrame(start);});
    else start();
  }
  listen(query('capture-start'),'click',begin);
  listen(query('capture-take'),'click',begin);
  listen(toggle,'click',()=>setMenu(menu.hidden));
  listen(hide,'change',()=>requestPreference('set_hide'));
  listen(document,'pointerdown',event=>{
    if (!menu.hidden && !query('capture-tools').contains(event.target)) setMenu(false);
  });
  listen(document,'keydown',event=>{
    if (menu.hidden || event.key!=='Escape') return;
    event.preventDefault();
    setMenu(false);
    toggle.focus();
  });
  return {
    close:()=>setMenu(false),
    saved(packet) {
      if (packet.id!==preference) return;
      revision=packet.revision;
      hide.checked=Boolean(packet.hide);
      hide.disabled=false;
      if (packet.code) report(packet.code);
    },
  };
}
