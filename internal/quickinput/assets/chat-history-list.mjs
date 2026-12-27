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
  const sidebar = query('chat-sidebar');
  const search = /** @type {HTMLInputElement | null} */ (query('chat-search'));
  const unread = query('chat-unread-only');
  const wide = window.matchMedia?.('(min-width: 620px)');
  let suspended = false, workspace = false, approvals = [], unreadOnly = false, searchText = '';
  const filters = query('chat-filters');
  const byNode = /** @type {HTMLSelectElement | null} */ (query('chat-relation'));
  const byRole = /** @type {HTMLSelectElement | null} */ (query('chat-role'));
  /** @type {Array<[string, HTMLInputElement | null]>} */
  const membershipOptions = ['', 'current', 'former'].map(value => [value, /** @type {HTMLInputElement | null} */ (query('chat-membership-' + (value || 'all')))]);
  let membership = '', participantNames = new Map();
  const footer = query('chat-list-footer');
  const status = query('chat-list-status');
  const retry = /** @type {HTMLButtonElement | null} */ (query('chat-list-retry'));
  // A folded sidebar keeps its pages and pending reads. Leaving the workspace
  // ends that list's lifetime without changing the user's wide-window choice.
  let generation = 0, mounted = false, collapsed = false, sources = [], relation = '', role = '';
  const shown = () => mounted && !(wide?.matches && collapsed);
  const active = version => mounted && version === generation && isVisible();
  const related = address => address.node_id === client.local ||
    (membership !== 'former' && (!relation || address.node_id === relation));
  const scope = address => address.node_id === client.local ? relation : '';
  const membershipFor = address => address.node_id === client.local ? membership : '';
  const cacheScope = address => membershipFor(address) ? [relation, membership] : scope(address);
  const remember = source => cache.rememberList(source.address, cacheScope(source.address), source.entries.slice(0, pageSize));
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
    for (const s of sources) { s.loading = ''; s.refreshAfter = false; }
    list.hidden = true;
    if (filters) filters.hidden = true;
    if (footer) footer.hidden = true;
    if (reveal) onReveal?.();
  }

  function syncFilter() {
    for (const [value, radio] of membershipOptions) if (radio) radio.checked = membership === value;
    if (!filter) return;
    filter.setAttribute('aria-pressed',String(!!relation || !!role || !!membership));
    filter.textContent = !options?.hidden || !membership ? t('quickinput.nav.filter') :
      membership === 'former' ? t('quickinput.membership.former') : t('quickinput.membership.current');
  }

  function participantChoices(rows) {
    const names = new Map();
    const add = (id, name) => {
      if (id && id !== client.local && !names.has(id)) names.set(id, people.nodeName(id, name));
    };
    if (membership !== 'former') for (const row of rows) add(row.node_id);
    for (const source of sources) {
      // The local first page also knows about participants on older pages.
      for (const [id, name] of Object.entries(source.formerSources ?? {})) add(id, name);
      for (const entry of source.entries) add(entry.source_node_id, entry.source_node_name);
    }
    add(relation, participantNames.get(relation));
    participantNames = names;
    return Array.from(names, ([id, node]) => option(id, t(
      people.nodeOffline?.(id) ? 'quickinput.people.with_offline' : 'quickinput.people.with', {node}
    )));
  }

  function choices() {
    if (!filters || !shown() || !byNode || !byRole) return;
    const rows = people.historyTargets ? people.historyTargets() : people.targets();
    byNode.replaceChildren(option('', t('quickinput.people.all')),
      ...(membership === 'former' ? [] : [option(client.local, t('quickinput.people.private'))]),
      ...participantChoices(rows));
    byNode.value = relation;
    const recipients = rows.filter(related);
    byRole.replaceChildren(option('', t('quickinput.people.roles')), ...recipients.map(a => option(targetKey(a), people.assistant(a))));
    byRole.value = role;
    byRole.hidden = recipients.length < 2;
    syncFilter();
    filters.hidden = false;
  }

  function rows() {
    const pending = drafts?.items() ?? [];
    const matches = (a, b) => targetKey(a) === targetKey(b);
    const rows = sources.flatMap(source => {
      const {address} = source;
      const draft = pending.filter(d => matches(d.address, address));
      const newChats = draft.filter(d => membership !== 'former' && !d.id && (!relation || relation === address.node_id))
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

  function footerState(entries, pageLoading, localFailed, offlineSources, offlineNodes, focusedNode, filteredOffline) {
    if (localFailed.length) {
      const names = [...new Set(localFailed.map(s => people.nodeName(s.address.node_id)))].join(', ');
      const text = t('quickinput.people.failed', {nodes:names});
      return {tone:'error', hint:text, tooltip:text, showRetry:true};
    }
    if (pageLoading.length && !unreadOnly) {
      const names = [...new Set(pageLoading.map(s => people.nodeName(s.address.node_id)))].join(', ');
      const text = t('quickinput.people.loading', {nodes:names});
      return {tone:'syncing', hint:text, tooltip:text, showRetry:offlineSources.length > 0};
    }
    if (!offlineNodes.length) return {tone:'', hint:'', tooltip:'', showRetry:false};
    if (filteredOffline && entries.length) {
      const hasCachedRemote = offlineSources.some(s => s.address.node_id === focusedNode && s.entries.length > 0);
      const text = t(hasCachedRemote ? 'quickinput.people.offline_cached' : 'quickinput.people.offline_local_only', {
        node:people.nodeName(focusedNode),
      });
      return {tone:'offline', hint:text, tooltip:text, showRetry:true};
    }
    const offlineNames = offlineNodes.map(id => people.nodeName(id));
    if (offlineNodes.length === 1) {
      const text = t('quickinput.people.offline_one', {node:offlineNames[0]});
      return {tone:'offline', hint:text, tooltip:text, showRetry:true};
    }
    return {
      tone:'offline',
      hint:t('quickinput.people.offline_many', {count:offlineNodes.length}),
      tooltip:t('quickinput.people.offline_one', {node:offlineNames.join(', ')}),
      showRetry:true,
    };
  }

  function render() {
    if (!shown()) return;
    const entries = rows();
    if (search) search.placeholder = t('quickinput.nav.find');
    unread?.setAttribute('aria-pressed', String(unreadOnly));
    // A background refresh or manual retry must not insert temporary text
    // above the list, collapse the empty state or remove the pagination button.
    const pageLoading = sources.filter(s => s.loading === 'page');
    const retrying = sources.filter(s => s.loading === 'retry');
    const localFailed = sources.filter(s => s.address.node_id === client.local && s.failed);
    const offlineSources = sources.filter(s => s.address.node_id !== client.local && s.failed === 'offline');
    const forbiddenSources = sources.filter(s => s.address.node_id !== client.local && s.failed === 'forbidden');
    const offlineNodes = [...new Set(offlineSources.map(s => s.address.node_id))];
    const focusedNode = role ? sources.find(s => targetKey(s.address) === role)?.address.node_id : relation;
    const filteredOffline = Boolean(focusedNode && focusedNode !== client.local && offlineNodes.includes(focusedNode));
    const filteredForbidden = Boolean(focusedNode && focusedNode !== client.local &&
      !offlineNodes.includes(focusedNode) && forbiddenSources.some(s => s.address.node_id === focusedNode));
    unread?.setAttribute('aria-busy', String(unreadOnly && pageLoading.length > 0));
    const hasMore = !pageLoading.length && sources.some(s => s.more && !s.failed);
    const focused = /** @type {HTMLElement | null} */ (document.activeElement?.closest?.('.chat-conv-item') ?? null);
    const empty = pageLoading.length || localFailed.length ? ''
      : filteredOffline && !searchText && !unreadOnly ? t('quickinput.people.offline_empty', {node:people.nodeName(focusedNode)})
      : filteredForbidden && !searchText && !unreadOnly ? t('quickinput.people.forbidden_empty')
      : membership === 'former' ? t('quickinput.membership.empty')
      : t(searchText || unreadOnly ? 'quickinput.nav.no_match' : 'quickinput.ui.no_conversations');
    renderList({entries, hasMore, busy:sources.some(s => s.more && s.loading), empty}, getView());
    if (focused && focused.parentElement === list && document.activeElement !== focused) focused.focus({preventScroll:true});
    const {tone, hint, tooltip, showRetry} = footerState(entries, pageLoading, localFailed, offlineSources, offlineNodes, focusedNode, filteredOffline);
    const spinning = retrying.length > 0;
    if (status) {
      if (status.textContent !== hint) status.textContent = hint;
      if (status.title !== tooltip) status.title = tooltip;
    }
    if (retry) {
      const retryLabel = t('quickinput.people.retry');
      retry.hidden = !showRetry;
      retry.disabled = spinning;
      retry.setAttribute('aria-busy', String(spinning));
      retry.dataset.spinning = String(spinning);
      if (retry.title !== retryLabel) {
        retry.title = retryLabel;
        retry.setAttribute('aria-label', retryLabel);
      }
    }
    if (footer) {
      footer.hidden = !hint && !showRetry;
      if (tone) footer.dataset.tone = tone;
      else delete footer.dataset.tone;
    }
    list.hidden = !entries.length && pageLoading.length > 0;
  }

  function markRead({address, id, seq}) {
    if (!mounted) {
      const known = cache.list(address, cacheScope(address));
      const entry = known.find(item => item.id === id);
      if (entry && !(entry.activity_seq > seq)) {
        entry.unread = false;
        cache.rememberList(address, cacheScope(address), known);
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
    if (source.address.node_id === client.local && (refresh || !source.offset)) {
      source.formerSources = response.former_sources;
    }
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
    source.failed = '';
    remember(source);
  }

  /**
   * @param {any[]} batch
   * @param {boolean | {refresh?: boolean, force?: boolean}} [options={}]
   */
  function read(batch, options = {}) {
    const refresh = typeof options === 'boolean' ? options : Boolean(options.refresh);
    const force = typeof options === 'object' && Boolean(options?.force);
    const mode = force ? 'retry' : refresh ? 'background' : 'page';
    const version = generation;
    if (refresh) for (const source of batch) if (source.loading) source.refreshAfter = true;
    const pending = batch.filter(s => !s.loading);
    const toFetch = [];
    let skippedChanged = false;
    for (const s of pending) {
      const nodeID = s.address.node_id;
      if (!force && nodeID !== client.local) {
        if (people.nodeForbidden?.(nodeID) && people.shouldSkipAutoRead?.(nodeID)) {
          if (s.failed !== 'forbidden' || s.entries.length) skippedChanged = true;
          s.failed = 'forbidden';
          s.refreshAfter = false;
          s.entries = [];
          s.readThrough.clear();
          continue;
        }
        if (people.shouldSkipAutoRead?.(nodeID)) {
          if (s.failed !== 'offline') skippedChanged = true;
          s.failed = 'offline';
          continue;
        }
      }
      if (force && nodeID !== client.local) people.resetNodeRetry?.(nodeID);
      s.loading = mode;
      if (mode === 'page') s.failed = '';
      toFetch.push(s);
    }
    if (mode !== 'background' || skippedChanged || toFetch.some(s => s.more)) render();
    if (!toFetch.length) return;
    // Known-online and local nodes can fetch sibling roles across workers;
    // unknown or offline remote nodes probe one role first and short-circuit
    // sibling roles if the node itself is unreachable or chat-denied.
    const queue = [];
    const deferredByNode = new Map();
    const sorted = [...toFetch].sort((a, b) => Number(b.address.node_id === client.local) - Number(a.address.node_id === client.local));
    for (const s of sorted) {
      const nodeID = s.address.node_id;
      const probeFirst = nodeID !== client.local && people.nodeState?.(nodeID) !== 'online';
      if (probeFirst) {
        if (!deferredByNode.has(nodeID)) {
          deferredByNode.set(nodeID, []);
          queue.push(s);
        } else {
          deferredByNode.get(nodeID).push(s);
        }
      } else {
        queue.push(s);
      }
    }
    function settleDeferred(nodeID, failure) {
      const rest = deferredByNode.get(nodeID);
      if (!rest?.length) return;
      deferredByNode.delete(nodeID);
      if (!failure) {
        queue.push(...rest);
        return;
      }
      for (const s of rest) {
        s.failed = failure;
        s.loading = '';
        if (failure === 'forbidden') {
          s.refreshAfter = false;
          s.entries = [];
          s.readThrough.clear();
        }
      }
    }
    async function worker() {
      while (active(version) && queue.length) {
        const source = queue.shift();
        const {address} = source;
        let failure = '';
        try {
          const response = await client.listFor(address, refresh || force ? 0 : source.offset, scope(address), membershipFor(address));
          if (!active(version)) return;
          if (response.refreshAfter) source.refreshAfter = true;
          if (address.node_id !== client.local) people.markNodeOnline?.(address.node_id);
          applyPage(source, response, refresh || (force && source.offset > 0));
          settleDeferred(address.node_id, '');
        } catch (error) {
          if (!active(version)) return;
          if (error.code === 'switched') {
            source.refreshAfter = true;
            settleDeferred(address.node_id, '');
          } else if (address.node_id === client.local) {
            source.failed = 'error';
          } else if (error.code === 'forbidden' || error.code === 'not_found') {
            source.failed = 'forbidden';
            source.refreshAfter = false;
            source.entries = [];
            source.readThrough.clear();
            if (error.code === 'forbidden' && error.messageKey === 'err.peer.chat_denied') {
              people.markNodeForbidden?.(address.node_id);
              failure = 'forbidden';
            }
            settleDeferred(address.node_id, failure);
          } else {
            source.failed = 'offline';
            people.markNodeOffline?.(address.node_id);
            failure = 'offline';
            settleDeferred(address.node_id, failure);
          }
        }
        source.loading = '';
        choices();
        if (source.refreshAfter) {
          source.refreshAfter = false;
          read([source], {refresh: true});
        }
        // Publish this page even if a newer refresh is already queued.
        render();
      }
    }
    // Leave room in the host for foreground commands and reply polling.
    const workers = Math.min(2, sorted.length);
    for (let n = 0; n < workers; n++) void safely(worker);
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
    if (!targets.some(a => targetKey(a) === role && related(a))) role = '';
    // A wider directory can display the known subset while its own first
    // page loads. Never reuse the narrower query's offset or pending reads.
    const known = new Map(previous.map(s => [targetKey(s.address), s]));
    sources = targets.filter(a => (!role || targetKey(a) === role) && related(a))
      .map(address => {
        const old = known.get(targetKey(address));
        // Widening the unread filter preserves only matches from the live
        // directory. Do not resurrect stale unread badges from another query.
        const entries = old?.entries ?? (previous.length ? [] : cache.list(address, cacheScope(address)));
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
  if (filter && options) listen(filter,'click', () => {
    options.hidden = !options.hidden;
    filter.setAttribute('aria-expanded',String(!options.hidden));
    syncFilter();
  });
  for (const [value, radio] of membershipOptions) if (radio) listen(radio, 'change', () => {
    if (!radio.checked || membership === value) return;
    membership = value;
    if (membership === 'former' && relation === client.local) relation = '';
    show();
  });
  if (filters) {
    if (byNode) listen(byNode, 'change', () => {relation = byNode.value; role = ''; show();});
    if (byRole) listen(byRole, 'change', () => {role = byRole.value; show();});
  }
  if (retry) listen(retry, 'click', () => {
    const targets = sources.filter(s => s.failed === 'offline' || s.failed === 'error');
    if (targets.length) read(targets, {force: true});
  });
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
      for (const s of sources) { s.loading = ''; s.refreshAfter = false; }
    },
    workspace(value) {
      workspace = value;
      const resume = suspended && isVisible();
      if (resume || !value) suspended = false;
      if (!value) close(true);
      else if (resume && mounted) {
        // Refresh existing sources quietly on window restore so offline peers
        // never trigger a full reload flash or push the conversation list.
        if (sources.length) read(sources, {refresh: true});
        else show();
      }
      else if (wide?.matches && !collapsed && !mounted) mount();
    },
    approvals(items) {approvals = items; render();},
    inbox({showList}) {
      const widen = mounted && (relation || role || membership);
      const resetScroll = searchText || unreadOnly !== showList;
      if (search) search.value = '';
      searchText = relation = role = membership = '';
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
      // Quick input has no mounted list, but expanding it can join an
      // earlier page. Preserve the notification for that page's next view.
      client.markDirectoryChanged(address);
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
          recipients.some(a => !sources.some(s => targetKey(s.address) === targetKey(a)))) return show();
      const recovered = sources.filter(s => s.failed === 'offline' && !s.loading && !people.shouldSkipAutoRead?.(s.address.node_id));
      if (recovered.length) read(recovered, {refresh: true});
      choices();
      render();
    },
    syncReachability() {
      if (!mounted) return;
      let changed = false;
      for (const s of sources) {
        const nodeID = s.address.node_id;
        if (nodeID === client.local || s.loading) continue;
        if (people.nodeForbidden?.(nodeID) && s.failed !== 'forbidden') {
          s.failed = 'forbidden';
          s.entries = [];
          s.readThrough.clear();
          changed = true;
        } else if (people.nodeOffline?.(nodeID) && !s.failed) {
          s.failed = 'offline';
          changed = true;
        }
      }
      if (changed) { choices(); render(); }
    },
    relocalize() {syncVisibility(); choices(); render();},
  };
}
