import {conversationTitle} from './chat-history-view.mjs';
import {option,targetKey} from './chat-participants.mjs';
import {onLocaleChange,t} from './i18n.mjs';

// Browse with the same role directory and paged topic reads as the sidebar.
// Do not select a conversation, join one or move any draft until confirmation.
export function capturePicker({query,listen,client,people,state,access,title}) {
  const dialog=query('capture-picker');
  const assistant=query('capture-assistant'), topic=query('capture-topic');
  const notice=query('capture-notice'), accept=query('capture-accept');
  const more=query('capture-more');
  let pending, addresses, address, rows, scope, version=0, offset=0;
  const current=()=>people.same(address) && (state.selected || (state.quick ? '' : 'new'))===topic.value;

  function render() {
    if (!pending) return;
    const row=rows.get(topic.value);
    let reason='';
    if (!row || scope!==people.historyScope(address)) reason='quickinput.capture.changed';
    else if (row.role_archived || people.targetArchived(address)) reason='quickinput.people.role_archived';
    else if (row.access_closed) reason='quickinput.people.closed';
    else if (row.shared && address.node_id===client.local && !current()) reason='quickinput.people.join_hint';
    else if (current() && access.locked()) reason='quickinput.people.view';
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
    put({quick:true});
    if (people.same(address)) {
      if (state.selected) put({id:state.selected,title:title()});
      topic.value=state.selected || (state.quick ? '' : 'new');
    } else topic.value='new';
    render();
    void load();
  }
  function finish(value) {
    if (!pending) return;
    const resolve=pending;
    version++;
    pending=undefined;
    dialog.close();
    rows.clear();
    assistant.replaceChildren();
    topic.replaceChildren();
    resolve(value);
  }
  const cancel=()=>finish(null);
  listen(assistant,'change',selectRole);
  listen(topic,'change',render);
  listen(more,'click',load);
  listen(query('capture-cancel'),'click',cancel);
  listen(dialog,'cancel',event=>{event.preventDefault();cancel();});
  listen(accept,'click',()=>{
    render();
    if (accept.disabled) return;
    finish({address,scope,row:rows.get(topic.value),current:current()});
  });
  const unsubscribe=onLocaleChange(()=>{
    if (!pending) return;
    for (const [i,item] of Array.from(assistant.children).entries()) item.textContent=people.assistant(addresses[i]);
    for (const row of rows.values()) put(row);
    render();
  });
  return {
    choose() {
      addresses=people.targets();
      if (!addresses.length || pending) return Promise.resolve(null);
      for (const a of addresses) assistant.append(option(targetKey(a),people.assistant(a)));
      assistant.value=targetKey(addresses.find(people.same) || addresses[0]);
      return new Promise(resolve=>{
        pending=resolve;
        selectRole();
        dialog.showModal();
      });
    },
    cancel,
    dispose() {cancel();unsubscribe();},
  };
}
