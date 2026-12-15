import {t} from './i18n.mjs';

export const targetKey = ({node_id, role_id = 'default'}) =>
  role_id === 'default' ? node_id : JSON.stringify([node_id, role_id]);

export function option(value, label) {
  const el = document.createElement('option');
  el.value = value;
  el.textContent = label;
  return el;
}

// A node owns access and execution. Its role identifies the recipient; it
// does not tell us who wrote any particular message in that conversation.
export function participants(client) {
  let nodes = [];
  const current = () => ({node_id:client.node, role_id:client.role});
  const same = address => targetKey(address) === targetKey(current());
  const hasSharedAudience = meta => Boolean(meta?.shared || client.remote);
  const incoming = meta => Boolean(meta?.shared && !client.remote);
  function targets() {
    const all = nodes.flatMap(n => (n.roles?.length ? n.roles : [{role_id:'default'}])
      .map(role => ({node_id:n.node_id, role_id:role.role_id})));
    if (client.local && !all.some(a => a.node_id === client.local)) all.unshift({node_id:client.local, role_id:'default'});
    return all;
  }
  function nodeName(id, fallback) {
    if (!id) return t('quickinput.people.unknown');
    const name = nodes.find(n => n.node_id === id)?.name || fallback;
    if (!name) return id === client.local ? t('quickinput.node.local') : id.slice(0, 8);
    return nodes.some(n => n.node_id !== id && n.name === name) ? name + ' · ' + id.slice(-6) : name;
  }
  function assistant({node_id, role_id = 'default'}, fallback) {
    const name = nodeName(node_id, fallback);
    const role = nodes.find(n => n.node_id === node_id)?.roles?.find(r => r.role_id === role_id);
    const roleName = role?.name || (role_id !== 'default' && role_id);
    return roleName ? roleName + ' · ' + name : t('quickinput.people.assistant', {node:name});
  }
  function populate(choices) {
    if (choices?.length) nodes = choices;
  }
  function user(id, fallback) {
    return t(id === client.local ? 'quickinput.people.you' : 'quickinput.people.other', {node:nodeName(id, fallback)});
  }
  function source(meta, address) {
    const id = meta?.source_node_id || (address.node_id !== client.local || !meta?.shared ? client.local : '');
    if (!id) return t('quickinput.people.unknown');
    if (meta?.source_kind === 'unknown') return nodeName(id, meta.source_node_name);
    if (meta?.source_kind === 'automation') return t('quickinput.people.automation', {node:nodeName(id, meta.source_node_name)});
    return meta?.delegated ? assistant({node_id:id, role_id:meta.source_role_id || 'default'}, meta.source_node_name)
      : user(id, meta?.source_node_name);
  }
  function route(meta, address = current()) {
    return source(meta, address) + ' → ' + assistant(address);
  }
  function summary(meta,address) {
    const target = address.role_id === 'default' ? nodeName(address.node_id) : assistant(address);
    if (!meta.shared) return target + ' · ' + audience(meta,address);
    const origin = meta.delegated || meta.source_kind === 'automation' ? source(meta,address) :
      nodeName(meta.source_node_id || (address.node_id === client.local ? '' : client.local),meta.source_node_name);
    return origin + ' → ' + target;
  }
  function audience(meta, address = current()) {
    if (meta?.access_closed) return t('quickinput.people.closed');
    if (address.node_id === client.local && !meta?.shared) return t('quickinput.people.private');
    return t('quickinput.people.visible', {
      source:nodeName(meta?.source_node_id || (address.node_id === client.local ? '' : client.local), meta?.source_node_name),
      target:nodeName(address.node_id),
    });
  }
  function author(message, meta) {
    if (message.role === 'result') return '';
    const id = message.author_node_id;
    const fallback = id && id === meta?.source_node_id ? meta.source_node_name : '';
    if (message.author_kind === 'unknown') return nodeName(id, fallback);
    if (message.author_kind === 'automation') return t('quickinput.people.automation', {node:nodeName(id, fallback)});
    if (message.author_kind === 'agent' && id) return assistant({node_id:id, role_id:message.author_role_id || 'default'}, fallback);
    if (!hasSharedAudience(meta)) return '';
    if (message.role === 'assistant') {
      const label = assistant({node_id:id || client.node, role_id:message.author_role_id || client.role}, fallback);
      return message.transient ? t('quickinput.people.streaming', {assistant:label}) : label;
    }
    if (message.author_kind === 'user' && id) return user(id, fallback);
    if (message.pending_local) return user(client.local);
    return t('quickinput.people.unknown');
  }
  return {current, same, targets, nodeName, assistant, populate, user, route, summary, audience, author, incoming, hasSharedAudience};
}

export function conversationAccess(people, client, query) {
  const bar = query('chat-participants'), join = query('chat-join');
  let joined = false, meta, loading = false;
  const viewing = () => people.incoming(meta) && !joined;
  const locked = () => Boolean(loading || meta?.access_closed || viewing());
  function show() {
    if (!bar) return;
    bar.hidden = !client.local || loading;
    join.hidden = bar.hidden || !viewing() || Boolean(meta?.access_closed);
    if (bar.hidden) return;
    const shared = people.hasSharedAudience(meta);
    bar.dataset.shared = String(shared);
    const route = query('chat-route'), visibility = query('chat-audience');
    const details = [];
    if (shared && !meta?.access_closed) {
      details.push(t('quickinput.people.exec', {target:people.nodeName(client.node)}));
      if (viewing()) details.push(t('quickinput.people.view'));
      if (joined) details.push(t('quickinput.people.joined', {user:people.user(client.local)}));
    } else details.push(people.audience(meta));
    route.title = route.textContent = people.route(meta);
    visibility.title = visibility.textContent = details.join(' · ');
    const input = query('input');
    if (input) input.placeholder = meta?.access_closed ? t('quickinput.people.closed') : viewing() ? t('quickinput.people.join_hint') : '';
  }
  return {
    locked, show,
    author:message => people.author(message, meta),
    reset(entry, waiting = false) {
      joined = false;
      loading = waiting;
      meta = entry;
      show();
    },
    sync(entry) {
      if (!entry || entry.id !== meta?.id) return;
      loading = false;
      meta = {...meta, ...entry};
      if (meta.access_closed) joined = false;
      show();
    },
    leave() {joined = false; show();},
    join() {
      if (viewing() && !meta?.access_closed && !loading) joined = true;
      show();
    },
    submission:() => joined && !locked() ? {join_shared:true} : {},
    get shared() {return people.hasSharedAudience(meta);},
  };
}
