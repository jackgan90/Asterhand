import {createConversationListView} from './chat-history-view.mjs';
import {option, targetKey} from './chat-participants.mjs';
import {t} from './i18n.mjs';

const pageSize = 50;

// Each recipient owns its history. A relationship includes both incoming
// chats hosted here and chats hosted by the other node; never change the
// editor's target or wait for a disconnected peer to show the local rows.
export function createHistoryList({list, button, client, people, getView, onSelect, setExpanded, isVisible, safely, listen, onReveal, preserveReading, drafts, cache}) {
  const query = id => document.getElementById(id);
  const filter = query('chat-filter'), options = query('chat-options');
  const sidebar = query('chat-sidebar'), search = query('chat-search'), unread = query('chat-unread-only');
  const wide = window.matchMedia?.('(min-width: 620px)');
  let suspended = false, workspace = false, approvals = [], unreadOnly = false, searchText = '';
  const filters = query('chat-filters'), byNode = query('chat-relation'), byRole = query('chat-role');
  const status = query('chat-list-status'), retry = query('chat-list-retry');
  // A folded sidebar keeps its pages and pending reads. Leaving the workspace
  // ends that list's lifetime without changing the user's wide-window choice.
  let generation = 0, mounted = false, collapsed = false, sources = [], relation = '', role = '';
  const shown = () => mounted && !(wide?.matches && collapsed);
  const active = version => mounted && version === generation && isVisible();
  const related = address => !relation || address.node_id === client.local || address.node_id === relation;
  const scope = address => address.node_id === client.local ? relation : '';
  const remember = source => cache.rememberList(source.address, scope(source.address), source.entries.slice(0, pageSize));
  const renderList = createConversationListView(list, {
    people, onSelect, onClose:() => close(), onMore:() => read(sources.filter(s => s.more && !s.failed)),
  });

  function syncVisibility() {
    const open = shown();
    if (sidebar) sidebar.hidden = !open;
    const label = t(open ? 'quickinput.nav.hide_list' : 'quickinput.nav.show_list');
    button.setAttribute('aria-expanded', String(open));
    button.setAttribute('aria-label', label);
    button.title = label;
  }
  syncVisibility();

  function close(force = false) {
    if (!force && wide?.matches && workspace) {
      if (mounted) render();
      else if (!collapsed) mount();
      return;
    }
    const reveal = shown() && !force && workspace;
    mounted = false;
    syncVisibility();
    generation++;
    list.hidden = true;
    if (filters) filters.hidden = true;
    if (reveal) onReveal?.();
  }

  function choices() {
    if (!filters || !shown()) return;
    const rows = people.historyTargets ? people.historyTargets() : people.targets();
    const names = new Map(rows.map(a => [a.node_id, people.nodeName(a.node_id)]));
    for (const source of sources) for (const entry of source.entries) {
      const id = entry.source_node_id;
      if (id && !names.has(id)) names.set(id, people.nodeName(id, entry.source_node_name));
    }
    if (relation && !names.has(relation)) names.set(relation, people.nodeName(relation));
    const peers = Array.from(names).filter(([id]) => id !== client.local);
    byNode.replaceChildren(option('', t('quickinput.people.all')), option(client.local, t('quickinput.people.private')),
      ...peers.map(([id, node]) => option(id, t('quickinput.people.with', {node}))));
    byNode.value = relation;
    const recipients = rows.filter(related);
    byRole.replaceChildren(option('', t('quickinput.people.roles')), ...recipients.map(a => option(targetKey(a), people.assistant(a))));
    byRole.value = role;
    byRole.hidden = recipients.length < 2;
    filter?.setAttribute('aria-pressed',String(!!relation || !!role));
    filters.hidden = false;
  }

  function rows() {
    const pending = drafts?.items() ?? [];
    const matches = (a, b) => targetKey(a) === targetKey(b);
    const rows = sources.flatMap(source => {
      const {address} = source;
      const draft = pending.filter(d => matches(d.address, address));
      const newChats = draft.filter(d => !d.id && (!relation || relation === address.node_id))
        .map(d => ({...d, title:d.quick ? people.assistant(d.address) : t('quickinput.new_chat'),
          preview:d.text || '', shared:address.node_id !== client.local, draft:true}));
      const entries = source.entries.map(entry => {
        const unsent = draft.find(d => d.id && d.id === entry.id);
        const approval = approvals.some(a => a.conversation_id === entry.id && matches(a.target || {node_id:client.local}, address));
        return {...entry, approval, draft:!!unsent, preview:unsent?.text || entry.preview};
      });
      return [...newChats, ...entries];
    });
    const time = entry => entry.id ? Date.parse(entry.last_activity_at || entry.updated_at) || 0 : Infinity;
    return rows.filter(entry => !unreadOnly || entry.unread)
      .filter(entry => !searchText || [entry.title, entry.preview, people.route(entry, entry.address),
        people.audience(entry, entry.address)].some(label => label?.toLocaleLowerCase().includes(searchText)))
      .sort((a, b) => time(b) - time(a));
  }

  function render() {
    if (!shown()) return;
    const entries = rows();
    if (search) search.placeholder = t('quickinput.nav.find');
    unread?.setAttribute('aria-pressed', String(unreadOnly));
    // A background refresh must not insert a temporary status line above
    // the list, collapse the empty state or remove the pagination button.
    const loading = sources.filter(s => s.loading === 'page'), failed = sources.filter(s => s.failed);
    unread?.setAttribute('aria-busy', String(unreadOnly && loading.length > 0));
    const hasMore = !loading.length && sources.some(s => s.more && !s.failed);
    const incomplete = Boolean(loading.length || failed.length);
    const focused = document.activeElement?.closest?.('.chat-conv-item');
    const empty = incomplete ? '' : t(searchText || unreadOnly ? 'quickinput.nav.no_match' : 'quickinput.ui.no_conversations');
    renderList({entries, hasMore, busy:sources.some(s => s.more && s.loading), empty}, getView());
    if (focused?.parentElement === list && document.activeElement !== focused) focused.focus({preventScroll:true});
    if (status) {
      const names = rows => [...new Set(rows.map(s => people.nodeName(s.address.node_id)))].join(', ');
      const hint = [
        loading.length && !unreadOnly ? t('quickinput.people.loading', {nodes:names(loading)}) : '',
        failed.length ? t('quickinput.people.failed', {nodes:names(failed)}) : '',
      ].filter(Boolean).join(' · ');
      if (status.textContent !== hint) status.title = status.textContent = hint;
      retry.hidden = !failed.length;
    }
    list.hidden = !entries.length && loading.length > 0;
  }

  function markRead({address, id, seq}) {
    if (!mounted) {
      const known = cache.list(address, scope(address));
      const entry = known.find(item => item.id === id);
      if (entry && !(entry.activity_seq > seq)) {
        entry.unread = false;
        cache.rememberList(address, scope(address), known);
      }
      return;
    }
    const source = sources.find(s => targetKey(s.address) === targetKey(address));
    if (!source) return;
    const entry = source.entries.find(e => e.id === id);
    if (entry?.activity_seq > seq) return;
    // A list already in flight may still describe this activity as unread.
    if (entry || source.loading) source.readThrough.set(id, Math.max(seq, source.readThrough.get(id) ?? 0));
    if (!entry?.unread) return;
    entry.unread = false;
    remember(source);
    render();
  }

  function applyPage(source, response, refresh) {
    const rows = response.conversations ?? [];
    const next = rows.map(entry => {
      const confirmed = source.readThrough.get(entry.id);
      const item = {...entry, address:source.address, active:entry.id === response.active_conversation};
      if (confirmed && entry.activity_seq <= confirmed) item.unread = false;
      return item;
    });
    // Deduplicate within this recipient only. A refresh keeps loaded older pages.
    const seen = new Set(next.map(entry => entry.id));
    const previous = source.offset ? source.entries.filter(entry => !seen.has(entry.id)) : [];
    source.entries = refresh ? [...next, ...previous.slice(0, Math.max(0, source.offset - pageSize))] : [...previous, ...next];
    if (source.readThrough.size) {
      const retained = new Map();
      for (const entry of source.entries) {
        const seq = source.readThrough.get(entry.id);
        if (seq && entry.activity_seq <= seq) retained.set(entry.id,seq);
      }
      source.readThrough = retained;
    }
    if (!refresh || source.offset <= pageSize) {
      source.offset = refresh ? rows.length : source.offset + rows.length;
      source.more = rows.length === pageSize;
    }
    source.failed = false;
    remember(source);
  }

  function read(batch, refresh = false) {
    const version = generation;
    if (refresh) for (const source of batch) if (source.loading) source.refreshAfter = true;
    const pending = batch.filter(s => !s.loading);
    for (const s of pending) {
      s.loading = refresh ? 'background' : 'page';
      if (!refresh) s.failed = false;
    }
    if (!refresh || pending.some(s => s.more)) render();
    async function worker() {
      while (active(version) && pending.length) {
        const source = pending.shift();
        const {address} = source;
        try {
          const response = await client.listFor(address, refresh ? 0 : source.offset, scope(address));
          if (!active(version)) return;
          applyPage(source, response, refresh);
        } catch (error) {
          if (!active(version)) return;
          if (error.code === 'switched') source.refreshAfter = true;
          else {
            source.failed = true;
            if (error.code === 'forbidden' || error.code === 'not_found') {
              source.entries = [];
              source.readThrough.clear();
            }
          }
        }
        source.loading = '';
        choices();
        if (source.refreshAfter) {
          source.refreshAfter = false;
          read([source], true);
        }
        // Publish this page even if a newer refresh is already queued.
        render();
      }
    }
    // Leave room in the host for foreground commands and reply polling.
    for (let n = 0; n < Math.min(2, batch.length); n++) void safely(worker);
  }

  function mount() {
    mounted = true;
    show();
  }

  function show(previous = []) {
    if (!mounted || !isVisible()) return;
    syncVisibility();
    if (!client.local) return;
    generation++;
    const targets = people.historyTargets ? people.historyTargets() : people.targets();
    if (!targets.some(a => targetKey(a) === role)) role = '';
    // A wider directory can display the known subset while its own first
    // page loads. Never reuse the narrower query's offset or pending reads.
    const known = new Map(previous.map(s => [targetKey(s.address), s]));
    sources = targets.filter(a => (!role || targetKey(a) === role) && related(a))
      .map(address => {
        const old = known.get(targetKey(address));
        // Widening the unread filter preserves only matches from the live
        // directory. Do not resurrect stale unread badges from another query.
        const entries = old?.entries ?? (previous.length ? [] : cache.list(address, scope(address)));
        return {address, entries, offset:0, readThrough:old?.readThrough ?? new Map()};
      });
    sources.sort((a,b) => Number(b.address.node_id === client.local) - Number(a.address.node_id === client.local));
    list.scrollTop = 0;
    choices();
    read(sources);
  }

  function toggle({expanded, ready, connect}) {
    if (expanded && wide?.matches) {
      preserveReading(() => {
        collapsed = shown();
        if (!mounted) mount();
        else {syncVisibility(); choices(); render();}
      });
      (collapsed ? query('input') : search)?.focus({preventScroll:true});
      return;
    }
    if (expanded && mounted) return close();
    if (wide?.matches) collapsed = false;
    mounted = true;
    if (!expanded) setExpanded(true);
    if (ready || client.local) show();
    else void safely(() => connect().then(() => show()));
  }

  function updateTitle(conversation) {
    if (!mounted || !conversation.title) return;
    const source = sources.find(s => people.same(s.address));
    const entry = source?.entries.find(e => e.id === conversation.id);
    if (!entry || entry.title === conversation.title) return;
    entry.title = conversation.title;
    entry.title_source = conversation.title_source || entry.title_source;
    remember(source);
    render();
  }

  if (search) {
    listen(search, 'input', () => {searchText = search.value.trim().toLocaleLowerCase(); render();});
    listen(search, 'keydown', event => {
      if (event.isComposing || event.keyCode === 229) return;
      if (event.key === 'Enter') list.children[0]?.click?.();
      else if (event.key === 'ArrowDown') list.children[0]?.focus();
    });
    listen(list, 'keydown', event => {
      if (event.key === 'ArrowDown') event.target.nextElementSibling?.focus();
      else if (event.key === 'ArrowUp') (event.target.previousElementSibling || search).focus();
      else return;
      event.preventDefault();
    });
  }
  if (unread) listen(unread, 'click', () => {unreadOnly = !unreadOnly; render();});
  if (wide) listen(wide, 'change', () => {
    if (!workspace) return;
    close();
    syncVisibility();
  });
  if (filter) listen(filter,'click', () => {
    options.hidden = !options.hidden;
    filter.setAttribute('aria-expanded',String(!options.hidden));
  });
  if (filters) {
    listen(byNode, 'change', () => {relation = byNode.value; role = ''; show();});
    listen(byRole, 'change', () => {role = byRole.value; show();});
    listen(retry, 'click', () => read(sources.filter(s => s.failed)));
  }
  return {close, toggle, updateTitle, markRead,
    forget(address, id) {
      for (const source of sources) {
        if (address.node_id !== source.address.node_id || address.role_id && targetKey(address) !== targetKey(source.address)) continue;
        source.entries = id ? source.entries.filter(row => row.id !== id) : [];
        if (id) source.readThrough.delete(id);
        else source.readThrough.clear();
      }
      render();
    },
    get covering() {return mounted && !wide?.matches;},
    get open() {return shown();},
    suspend() {
      // Invalidate in-flight reads but keep the narrow list covering the
      // thread. Otherwise a visibility change can mark it read.
      suspended = true;
      generation++;
    },
    workspace(value) {
      workspace = value;
      const resume = suspended && isVisible();
      if (resume || !value) suspended = false;
      if (!value) close(true);
      else if (resume && mounted) {
        const top = list.scrollTop;
        show(sources);
        list.scrollTop = top;
      }
      else if (wide?.matches && !collapsed && !mounted) mount();
    },
    approvals(items) {approvals = items; render();},
    inbox({showList}) {
      const widen = mounted && (relation || role);
      const resetScroll = searchText || unreadOnly !== showList;
      if (search) search.value = '';
      searchText = relation = role = '';
      unreadOnly = showList;
      if (!showList && !mounted) return;
      const cold = !mounted || !sources.length;
      if (showList) {
        if (wide?.matches) collapsed = false;
        mounted = true;
        if (!workspace) setExpanded(true);
      }
      if (cold || widen) return show(widen ? sources : []);
      // Already in scope, including while a page is in flight. Filter it in
      // place without invalidating read confirmations or restarting a query.
      syncVisibility();
      if (resetScroll) list.scrollTop = 0;
      render();
    },
    refresh(address) {
      if (!mounted) return;
      if (!sources.length) return show();
      if (!address) return read(sources, true);
      const matched = address.role_id === ''
        ? sources.filter(s => s.address.node_id === address.node_id)
        : sources.filter(s => targetKey(s.address) === targetKey(address));
      read(matched, true);
    },
    directoryChanged(membershipChanged = false) {
      if (!mounted) return;
      if (membershipChanged) return show();
      const all = people.historyTargets ? people.historyTargets() : people.targets();
      const recipients = all.filter(a => (!role || targetKey(a) === role) && related(a));
      if (!recipients.length || recipients.length !== sources.length ||
          recipients.some(a => !sources.some(s => targetKey(s.address) === targetKey(a)))) show();
      else {choices(); render();}
    },
    relocalize() {syncVisibility(); choices(); render();},
  };
}
