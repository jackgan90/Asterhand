import {conversationTitle} from './chat-history-view.mjs';
import {fileSize} from './chat-files.mjs';
import {option,targetKey} from './chat-participants.mjs';
import {validDraft} from './input-model.mjs';
import {onLocaleChange,t} from './i18n.mjs';

// Browse with the same role directory and paged topic reads as the sidebar.
// Do not select a conversation, join one or move any draft until confirmation.
export function capturePicker({query,listen,client,people,state,access,title}) {
  const dialog=query('capture-picker');
  const assistant=query('capture-assistant'), topic=query('capture-topic');
  const notice=query('capture-notice'), accept=query('capture-accept');
  const more=query('capture-more'), cancelButton=query('capture-cancel');
  const heading=query('capture-picker-title'), info=query('capture-record-info'), caption=query('capture-caption');
  let pending, addresses, address, rows, scope, version=0, offset=0;
  const current=()=>people.same(address) && (state.selection.selected || (state.selection.quick ? '' : 'new'))===topic.value;

  function render() {
    if (!pending) return;
    const {recording,submitted,cancelling,offset}=pending;
    if (submitted || cancelling) {
      cancelButton.disabled=cancelling || offset===recording.total;
      notice.textContent=cancelling ? t('quickinput.record.cancelling') :
        t('quickinput.record.sending')+' '+Math.floor(offset*100/recording.total)+'%';
      return;
    }
    if (pending.loading) {
      notice.textContent=t('quickinput.conn.connecting');
      return;
    }
    const row=rows.get(topic.value);
    let reason='';
    if (!row || scope!==people.historyScope(address) ||
        !people.targets().some(a=>targetKey(a)===targetKey(address))) reason='quickinput.capture.changed';
    else if (row.role_archived || people.targetArchived(address)) reason='quickinput.people.role_archived';
    else if (row.access_closed) reason='quickinput.people.closed';
    else if (recording && address.node_id!==client.local && !scope) reason='quickinput.capture.changed';
    else if (recording && address.node_id===client.local && (row.shared || current() && access.shared)) reason='quickinput.people.view';
    else if (row.shared && address.node_id===client.local && !current()) reason='quickinput.people.join_hint';
    else if (current() && access.locked()) reason='quickinput.people.view';
    else if (recording && !validDraft(caption.value)) reason='quickinput.input_over_limit';
    else if (recording && /^\p{White_Space}*\//u.test(caption.value)) reason='quickinput.record.error.caption_slash';
    notice.textContent=reason ? t(reason) : '';
    accept.disabled=Boolean(reason);
    topic.title=topic.selectedOptions?.[0]?.textContent || '';
    assistant.title=people.assistant(address);
  }
  function put(row) {
    const id=row.id || (row.quick ? '' : 'new');
    const name=row.quick ? t('quickinput.capture.quick') : conversationTitle(row);
    const label=row.id ? name+' · '+row.id.slice(0,8) : name;
    if (!rows.has(id)) topic.append(option(id,label));
    else {
      const item=Array.from(topic.children).find(node=>node.value===id);
      item.textContent=label;
    }
    rows.set(id,row);
  }
  async function load() {
    const attempt=++version;
    more.hidden=true;
    try {
      const response=await client.listFor(address,offset);
      if (!pending || attempt!==version) return;
      const entries=response.conversations || [];
      for (const row of entries) put(row);
      offset+=entries.length;
      more.hidden=entries.length<50;
      render();
    } catch (error) {
      if (!pending || attempt!==version) return;
      notice.textContent=t(error.messageKey || 'quickinput.node.offline');
    }
  }
  function selectRole() {
    address=addresses.find(a=>targetKey(a)===assistant.value);
    scope=people.historyScope(address);
    rows=new Map();
    offset=0;
    topic.replaceChildren();
    put({});
    if (!pending.recording) put({quick:true});
    if (people.same(address)) {
      if (state.selection.selected) put({id:state.selection.selected,title:title()});
      topic.value=state.selection.selected || (state.selection.quick && !pending.recording ? '' : 'new');
    } else topic.value='new';
    render();
    void load();
  }
  function finish(value) {
    if (!pending) return;
    const {resolve}=pending;
    version++;
    pending=undefined;
    dialog.close();
    caption.value='';
    info.textContent='';
    rows?.clear();
    assistant.replaceChildren();
    topic.replaceChildren();
    resolve?.(value);
  }
  function lock() {
    version++;
    more.hidden=true;
    assistant.disabled=topic.disabled=caption.disabled=accept.disabled=true;
    render();
  }
  function cancel() {
    if (!pending?.recording) return finish(null);
    if (cancelButton.disabled) return;
    pending.cancelling=true;
    lock();
    pending.recording.cancel();
  }
  listen(assistant,'change',selectRole);
  listen(topic,'change',render);
  listen(more,'click',load);
  listen(caption,'input',render);
  listen(cancelButton,'click',cancel);
  listen(dialog,'cancel',event=>{event.preventDefault();cancel();});
  listen(accept,'click',()=>{
    if (!pending || pending.cancelling || pending.submitted) return;
    render();
    if (accept.disabled) return;
    const choice={address,scope,row:rows.get(topic.value),current:current()};
    if (!pending.recording) return finish(choice);
    pending.submitted=true;
    lock();
    pending.recording.send(choice,caption.value);
  });
  const unsubscribe=onLocaleChange(()=>{
    if (!pending) return;
    for (const [i,item] of Array.from(assistant.children).entries()) item.textContent=people.assistant(addresses[i]);
    if (rows) for (const row of rows.values()) put(row);
    render();
  });
  function populate() {
    if (!pending || pending.cancelling) return true;
    addresses=people.targets();
    if (!addresses.length) return false;
    pending.loading=false;
    assistant.disabled=topic.disabled=caption.disabled=false;
    for (const a of addresses) assistant.append(option(targetKey(a),people.assistant(a)));
    assistant.value=targetKey(addresses.find(people.same) || addresses[0]);
    selectRole();
    return true;
  }
  function open(request) {
    if (pending) return false;
    const {recording}=request;
    pending=request;
    heading.setAttribute('data-i18n',recording ? 'quickinput.record.choose' : 'quickinput.capture.choose');
    accept.setAttribute('data-i18n',recording ? 'quickinput.send' : 'quickinput.capture.add');
    heading.textContent=t(heading.getAttribute('data-i18n'));
    accept.textContent=t(accept.getAttribute('data-i18n'));
    info.textContent=recording ? recording.format.toUpperCase()+' · '+fileSize(recording.total) : '';
    caption.hidden=!recording;
    caption.value='';
    cancelButton.disabled=false;
    if (request.loading) lock();
    else if (!populate()) {pending=undefined;return false;}
    dialog.showModal();
    return true;
  }
  return {
    choose() {return new Promise(resolve=>{if (!open({resolve})) resolve(null);});},
    record(recording,loading) {return open({recording,loading,offset:0});},
    connected() {if (pending?.loading && !populate()) cancel();},
    progress(offset) {
      if (!pending?.submitted || offset<pending.offset || offset>pending.recording.total) return;
      pending.offset=offset;
      render();
    },
    closeRecording() {if (pending?.recording) finish(null);},
    cancel,
    dispose() {finish(null);unsubscribe();},
  };
}
