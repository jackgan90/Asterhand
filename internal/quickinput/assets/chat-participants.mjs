import {t} from './i18n.mjs';

export const targetKey = ({node_id, role_id = 'default'}) =>
  role_id === 'default' ? node_id : JSON.stringify([node_id, role_id]);

export function option(value, label) {
  const el = document.createElement('option');
  el.value = value;
  el.textContent = label;
  return el;
}

function cleanDisplay(value) {
  return String(value ?? '').replace(/[\u0000-\u001f\u007f\u200e\u200f\u061c\u202a-\u202e\u2066-\u2069]/g, '').trim();
}

// A node owns access and execution. Its role identifies the recipient; it
// does not tell us who wrote any particular message in that conversation.
export function participants(client) {
  let nodes = [], historyNodes = [];
  /** @type {Map<string, {state: '' | 'online' | 'offline' | 'forbidden', hintOffline: boolean, attempts: number, retryAfter: number}>} */
  const reachability = new Map();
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
  function historyTargets() {
    const active = targets(), seen = new Set(active.map(targetKey));
    const merged = [...active];
    for (const n of historyNodes) {
      for (const role of n.roles ?? []) {
        const addr = {node_id:n.node_id, role_id:role.role_id};
        const k = targetKey(addr);
        if (!seen.has(k)) { seen.add(k); merged.push(addr); }
      }
    }
    return merged;
  }
  function nodeName(id, fallback) {
    if (!id) return t('quickinput.people.unknown');
    const name = cleanDisplay(nodes.find(n => n.node_id === id)?.name || historyNodes.find(n => n.node_id === id)?.name || fallback);
    if (!name) return id === client.local ? t('quickinput.node.local') : id.slice(0, 8);
    return nodes.some(n => n.node_id !== id && cleanDisplay(n.name) === name) ? name + ' · ' + id.slice(-6) : name;
  }
  function allRolesOnNode(node_id) {
    const seen = new Map();
    for (const src of [nodes, historyNodes]) {
      const node = src.find(n => n.node_id === node_id);
      for (const r of node?.roles ?? []) if (!seen.has(r.role_id)) seen.set(r.role_id, r);
    }
    return [...seen.values()];
  }
  function rawRoleLabel(role, role_id, fallbackRole = '') {
    const explicit = cleanDisplay(role?.name || fallbackRole);
    if (explicit) return explicit;
    if (role_id === 'default') return t('quickinput.role.default_name');
    return cleanDisplay(role_id) || t('quickinput.role.default_name');
  }
  function roleName({node_id, role_id = 'default'}, fallbackRole = '') {
    const list = allRolesOnNode(node_id);
    const role = list.find(r => r.role_id === role_id);
    const label = rawRoleLabel(role, role_id, fallbackRole);
    const isArchived = Boolean(role_id && role_id !== 'default'
      && !nodes.find(n => n.node_id === node_id)?.roles?.some(r => r.role_id === role_id)
      && historyNodes.find(n => n.node_id === node_id)?.roles?.some(r => r.role_id === role_id));
    if (isArchived && list.some(r => r.role_id !== role_id && rawRoleLabel(r, r.role_id) === label)) {
      return label + ' · ' + role_id.slice(-6);
    }
    return label;
  }
  function roleDescription({node_id, role_id = 'default'}) {
    const role = nodes.find(n => n.node_id === node_id)?.roles?.find(r => r.role_id === role_id)
      || historyNodes.find(n => n.node_id === node_id)?.roles?.find(r => r.role_id === role_id);
    return cleanDisplay(role?.description || '');
  }
  function assistant({node_id, role_id = 'default'}, fallback, fallbackRole) {
    return t('quickinput.people.assistant', {role: roleName({node_id, role_id}, fallbackRole), node: nodeName(node_id, fallback)});
  }
  function syncReachability(choices) {
    const valid = new Set(choices.map(n => n.node_id));
    for (const id of reachability.keys()) if (!valid.has(id)) reachability.delete(id);
    const now = Date.now();
    for (const n of choices) {
      if (!n.node_id || n.node_id === client.local) continue;
      const prev = reachability.get(n.node_id) ?? {state:'', hintOffline:false, attempts:0, retryAfter:0};
      if (n.reachable === 'offline') {
        reachability.set(n.node_id, {...prev, hintOffline:true, state: prev.state === 'forbidden' ? 'forbidden' : 'offline'});
      } else if (n.reachable === 'unreachable') {
        if (prev.state !== 'forbidden' && prev.state !== 'online') {
          const attempts = Math.max(1, prev.attempts);
          reachability.set(n.node_id, {
            state:'offline', hintOffline:false, attempts,
            retryAfter: Math.max(prev.retryAfter, now + 3000 * 2 ** attempts),
          });
        }
      } else if (n.reachable === 'online') {
        if (prev.state !== 'forbidden') {
          reachability.set(n.node_id, {state:'online', hintOffline:false, attempts:0, retryAfter:0});
        }
      } else if (prev.hintOffline) {
        reachability.set(n.node_id, {
          state: prev.state === 'forbidden' ? 'forbidden' : '',
          hintOffline:false, attempts:0, retryAfter:0,
        });
      }
    }
  }
  function nodeState(node_id) {
    if (!node_id || node_id === client.local) return '';
    return reachability.get(node_id)?.state ?? '';
  }
  const nodeOffline = node_id => nodeState(node_id) === 'offline';
  const nodeForbidden = node_id => nodeState(node_id) === 'forbidden';
  const nodeHintOffline = node_id => Boolean(node_id && node_id !== client.local && reachability.get(node_id)?.hintOffline);
  const nodeRetryAfter = node_id => (node_id && node_id !== client.local ? (reachability.get(node_id)?.retryAfter ?? 0) : 0);
  function shouldSkipAutoRead(node_id, now = Date.now()) {
    if (!node_id || node_id === client.local) return false;
    const entry = reachability.get(node_id);
    if (!entry) return false;
    if (entry.state === 'forbidden') return entry.retryAfter > now;
    return entry.state === 'offline' && Boolean(entry.hintOffline || entry.retryAfter > now);
  }
  function markNodeOnline(node_id) {
    if (!node_id || node_id === client.local) return false;
    const prev = reachability.get(node_id);
    const recovered = Boolean(prev && (prev.state === 'offline' || prev.state === 'forbidden' || prev.hintOffline));
    reachability.set(node_id, {state:'online', hintOffline:false, attempts:0, retryAfter:0});
    return recovered;
  }
  function markNodeOffline(node_id, now = Date.now()) {
    if (!node_id || node_id === client.local) return;
    const prev = reachability.get(node_id);
    const attempts = Math.min(4, (prev?.attempts || 0) + 1);
    reachability.set(node_id, {
      state:'offline', hintOffline:Boolean(prev?.hintOffline), attempts,
      retryAfter: now + 3000 * 2 ** attempts,
    });
  }
  function markNodeForbidden(node_id, now = Date.now()) {
    if (!node_id || node_id === client.local) return;
    reachability.set(node_id, {state:'forbidden', hintOffline:false, attempts:0, retryAfter: now + 48_000});
  }
  function resetNodeRetry(node_id) {
    if (!node_id || node_id === client.local) return;
    const prev = reachability.get(node_id);
    if (prev) reachability.set(node_id, {...prev, hintOffline:false, attempts:0, retryAfter:0});
  }
  function forgetNodeReachability(node_id) {
    if (node_id) reachability.delete(node_id);
  }
  function populate(choices, archivedChoices) {
    if (choices?.length) {
      nodes = choices;
      if (!client.local || choices.some(n => n.node_id === client.local)) syncReachability(choices);
    }
    if (Array.isArray(archivedChoices)) historyNodes = archivedChoices;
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
  function summary(meta, address) {
    const target = assistant(address);
    if (meta?.delegated && !meta?.shared) return source(meta, address) + ' → ' + target;
    if (!meta.shared) return target + ' · ' + audience(meta, address);
    const origin = meta.delegated || meta.source_kind === 'automation' ? source(meta, address) :
      nodeName(meta.source_node_id || (address.node_id === client.local ? '' : client.local), meta.source_node_name);
    return origin + ' → ' + target;
  }
  function audience(meta, address = current()) {
    if (meta?.role_archived) return t('quickinput.people.role_archived');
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
  function targetArchived(address = current()) {
    if (!address?.node_id || !address.role_id || address.role_id === 'default') return false;
    const activeNode = nodes.find(n => n.node_id === address.node_id);
    if (activeNode?.roles?.some(r => r.role_id === address.role_id)) return false;
    if (historyNodes.some(n => n.node_id === address.node_id && n.roles?.some(r => r.role_id === address.role_id))) return true;
    return Boolean(address.node_id === client.local && activeNode?.roles?.length);
  }
  const historyScope = address => nodes.find(node=>node.node_id===address.node_id)?.history_scope || '';
  return {
    current, same, targets, historyTargets, targetArchived, historyScope,
    nodeName, roleName, roleDescription, assistant, populate, user, route, summary, audience, author, incoming, hasSharedAudience,
    nodeState, nodeOffline, nodeForbidden, nodeHintOffline, nodeRetryAfter,
    shouldSkipAutoRead, markNodeOnline, markNodeOffline, markNodeForbidden, resetNodeRetry, forgetNodeReachability,
  };
}

export function conversationAccess(people, client, query, onDirectoryDrift, onRemoteProbe) {
  const bar = query('chat-participants'), join = query('chat-join');
  let joined = false, meta, loading = false;
  let helloArchived = null, helloTargetKey = '', lastDriftKey = '', probeSeq = 0;
  const viewing = () => people.incoming(meta) && !joined;
  const targetKeyNow = () => targetKey(people.current());
  const roleArchived = () => {
    // 1. An opened conversation's authoritative server state always wins over a stale directory cache.
    if (meta) return Boolean(meta.role_archived);
    // 2. A draft uses the current target's latest live handshake when available, falling back to directory.
    if (helloArchived !== null && helloTargetKey === targetKeyNow()) return helloArchived;
    return Boolean(people.targetArchived?.());
  };
  function maybeRefreshDirectory(authoritativeArchived) {
    if (!onDirectoryDrift || !client.local) return;
    if (Boolean(authoritativeArchived) === Boolean(people.targetArchived?.())) return;
    const key = targetKeyNow() + ':' + String(Boolean(authoritativeArchived));
    if (key === lastDriftKey) return;
    lastDriftKey = key;
    onDirectoryDrift();
  }
  function probeRemote() {
    if (!client.local || !client.remote || meta || !client.probeTarget) return;
    const gen = client.generation;
    const tk = targetKeyNow();
    const seq = ++probeSeq;
    void client.probeTarget().then(res => {
      if (!res || gen !== client.generation || tk !== targetKeyNow() || seq !== probeSeq || meta) return;
      helloTargetKey = tk;
      helloArchived = Boolean(res.role_archived);
      maybeRefreshDirectory(helloArchived);
      onRemoteProbe?.(res);
    });
  }
  const locked = () => Boolean(loading || meta?.access_closed || roleArchived() || viewing());
  function show() {
    if (!bar) return;
    const archived = roleArchived();
    bar.hidden = !client.local || loading;
    join.hidden = bar.hidden || !viewing() || Boolean(meta?.access_closed || archived);
    if (bar.hidden) return;
    const shared = people.hasSharedAudience(meta);
    bar.dataset.shared = String(shared);
    const route = query('chat-route'), visibility = query('chat-audience');
    const details = [];
    if (archived) {
      details.push(t('quickinput.people.role_archived'));
    } else if (shared && !meta?.access_closed) {
      details.push(t('quickinput.people.exec', {target:people.nodeName(client.node)}));
      if (viewing()) details.push(t('quickinput.people.view'));
      if (joined) details.push(t('quickinput.people.joined', {user:people.user(client.local)}));
    } else details.push(people.audience(meta));
    route.title = route.textContent = people.route(meta);
    visibility.title = visibility.textContent = details.join(' · ');
    const input = query('input');
    if (input) input.placeholder = archived ? t('quickinput.people.role_archived')
      : meta?.access_closed ? t('quickinput.people.closed') : viewing() ? t('quickinput.people.join_hint') : '';
  }
  return {
    locked, show, probeRemote,
    get archived() {return roleArchived();},
    author:message => people.author(message, meta),
    syncDirectory(data, isFullLocalDir) {
      if (isFullLocalDir && !client.remote) {
        helloArchived = null;
        helloTargetKey = '';
      } else if (isFullLocalDir && client.remote && !meta) {
        const inActive = people.targets().some(people.same);
        const dirArchived = !inActive || Boolean(people.targetArchived?.());
        if (helloArchived !== null && helloTargetKey === targetKeyNow() && dirArchived !== helloArchived) {
          probeRemote();
        }
      }
      if (data && !Array.isArray(data) && !data.localDirectory && !data.restoreTarget && data.target?.node_id) {
        const respKey = targetKey({node_id: data.target.node_id, role_id: data.target.role_id || 'default'});
        if (respKey === targetKeyNow()) {
          helloTargetKey = respKey;
          helloArchived = Boolean(data.role_archived);
          maybeRefreshDirectory(helloArchived);
        }
      }
    },
    reset(entry, waiting = false) {
      joined = false;
      loading = waiting;
      meta = entry;
      show();
    },
    sync(entry) {
      if (!entry || entry.id !== meta?.id) return;
      loading = false;
      meta = {...meta, ...entry, role_archived: Boolean(entry.role_archived)};
      if (meta.access_closed || meta.role_archived) joined = false;
      if (helloTargetKey === targetKeyNow()) helloArchived = meta.role_archived;
      maybeRefreshDirectory(meta.role_archived);
      show();
    },
    leave() {joined = false; show();},
    join() {
      if (viewing() && !meta?.access_closed && !roleArchived() && !loading) joined = true;
      show();
    },
    submission:() => joined && !locked() ? {join_shared:true} : {},
    get shared() {return people.hasSharedAudience(meta);},
  };
}
