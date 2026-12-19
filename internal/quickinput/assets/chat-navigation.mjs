import {conversationTitle} from './chat-history-view.mjs';
import {targetKey} from './chat-participants.mjs';
import {t} from './i18n.mjs';
import {shortcutQuery} from './input-model.mjs';

// The launcher has its own draft. Opening it never borrows the destination
// from an earlier conversation. Only a deliberate Resume reopens a thread.
export function chatNavigation({query, listen, editor, client, people, historyList, view, openAddress,
  setExpanded, connect, updateButtons, preserveReading, submit, refreshDirectory, isArchived = () => people.targetArchived?.()}) {
  const menu = query('chat-roles'), choices = query('chat-role-list'), search = query('chat-role-search');
  const input = query('input'), destination = query('chat-destination');
  const asText = query('chat-role-as-text');
  const recent = new Map(), positions = new Map();
  let beforeMention = '', mentionQuery = '';
  let last, mode = '', index = 0, generation = 0, activation = '', temporary = false;
  let preferredLocalRole = 'default';
  const local = () => {
    const activeLocal = people.targets().filter(a => a.node_id === client.local);
    const matched = activeLocal.find(a => a.role_id === preferredLocalRole);
    return {node_id: client.local, role_id: matched ? matched.role_id : 'default'};
  };
  const key = (address, id) => JSON.stringify([targetKey(address),id]);
  function remember(address, entry) {
    if (!entry?.id) return;
    last = {address, entry:{...entry, address}};
    const name = targetKey(address);
    if (!entry.shared || address.node_id !== client.local) recent.set(name, last.entry);
    if (recent.size > 64) recent.delete(recent.keys().next().value);
  }
  function savePosition(address, id, scroll, groups) {
    if (!id || !view().expanded) return;
    const name = key(address, id);
    positions.delete(name);
    const away = scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight > 48;
    if (away || groups.length) {
      const top = scroll.getBoundingClientRect().top;
      const message = [...query('chat-messages').children].find(row => row.getBoundingClientRect().bottom > top);
      positions.set(name, {away,groups,top:scroll.scrollTop, id:message?.dataset.messageId, delta:message?.getBoundingClientRect().top - top});
      if (positions.size > 64) positions.delete(positions.keys().next().value);
    }
  }
  function restorePosition(address, id, scroll, latest) {
    const position = positions.get(key(address, id));
    if (!position?.away || latest) {scroll.scrollTop = scroll.scrollHeight;return;}
    const anchor = [...query('chat-messages').children].find(row => row.dataset.messageId === position.id);
    scroll.scrollTop = anchor ? scroll.scrollTop + anchor.getBoundingClientRect().top - scroll.getBoundingClientRect().top - position.delta : position.top;
  }
  function changePicker(update) {
    if (mode === 'mention' && view().expanded) preserveReading(update);
    else update();
  }
  function close() {
    generation++;
    if (!mode) return;
    const original = mode === 'mention' ? beforeMention : undefined;
    changePicker(() => {menu.hidden = true;});
    delete menu.dataset.layoutPending;
    choices.replaceChildren();
    mode = '';
    beforeMention = mentionQuery = '';
    updateButtons();
    input?.removeAttribute('aria-activedescendant');
    input?.setAttribute('aria-controls', 'command-list');
    input?.setAttribute('aria-expanded', 'false');
    search.removeAttribute('aria-activedescendant');
    return original;
  }
  function cancel() {
    const original = close();
    if (original !== undefined && editor.liveState()) editor.restoreDraft(original);
  }
  function update() {
    const state = view();
    if (destination) {
      destination.hidden = state.expanded;
      const name = client.local ? people.assistant(people.current()) : t('quickinput.nav.fresh');
      const archived = Boolean(client.local && isArchived());
      destination.dataset.archived = String(archived);
      destination.textContent = '@ ' + name;
      destination.title = archived ? name + ' · ' + t('quickinput.people.role_archived') + ' · ' + t('quickinput.people.choose')
        : name + ' · ' + t('quickinput.people.choose');
    }
    if (input && !input.readOnly) input.placeholder = state.expanded ? '' : t('quickinput.nav.prompt');
    const resume = query('chat-expand');
    resume.textContent = t(state.expanded ? 'quickinput.collapse' : 'quickinput.expand');
    resume.title = !state.expanded && last ? t('quickinput.nav.continue', {title:conversationTitle(last.entry)}) : resume.textContent;
    if (mode) paint();
  }
  function resume() {
    cancel();
    if (!view().started) activation = 'open_workspace';
    temporary = false;
    if (last && (view().quick || view().id !== last.entry.id || !people.same(last.address))) {
      openAddress(last.address, last.entry.id ? last.entry : null);
    } else {
      setExpanded(true);
      if (!view().ready) void connect();
    }
    input?.focus();
  }
  function quick(toggle = false) {
    if (toggle && !view().expanded) {
      if (temporary) resume();
      else editor.post('hide');
      return;
    }
    temporary = toggle && view().expanded;
    cancel();
    if (!client.local || !view().started) {
      // Desktop navigation must still work while hello is pending or unavailable.
      if (view().expanded) setExpanded(false);
      return;
    }
    const currentActive = people.targets().some(people.same);
    if (!view().quick || view().id || client.remote || (!currentActive && !view().hasPendingOrImages && !(input?.value || '').trim())) openAddress(local(), null, '', {quick:true});
    else setExpanded(false);
    input?.focus();
  }
  function applyActivation(kind, toggle) {
    if (!client.local || !view().started) {
      activation = kind;
      if (kind === 'open_workspace') setExpanded(true);
      if (kind === 'quick_input') quick(toggle);
      return;
    }
    activation = '';
    if (kind === 'new') create();
    else if (kind === 'quick_input') quick(toggle);
    else resume();
  }
  function choose(address, entry) {
    const quick = !entry && !view().expanded && mode !== 'new';
    const rememberLocalRole = address.node_id === client.local;
    if (rememberLocalRole) preferredLocalRole = address.role_id || 'default';
    openAddress(address, entry, '', {quick, rememberLocalRole});
    input?.focus();
  }
  function mark() {
    const rows = Array.from(choices.children);
    const active = rows[index]?.children[0];
    for (const row of rows) row.children[0]?.setAttribute('aria-pressed', String(row.children[0] === active));
    const field = mode === 'mention' ? input : search;
    if (active) {
      field?.setAttribute('aria-activedescendant', active.id);
      // Keep keyboard navigation inside the list. Scrolling the whole
      // launcher while it grows would move both the input and the choices.
      if (choices.scrollHeight > choices.clientHeight) {
        const list = choices.getBoundingClientRect(), item = active.getBoundingClientRect();
        if (item.top < list.top) choices.scrollTop += item.top - list.top;
        else if (item.bottom > list.bottom) choices.scrollTop += item.bottom - list.bottom;
      }
    } else field?.removeAttribute('aria-activedescendant');
  }
  function appendRecent(row, address, latest) {
    const open = document.createElement('button');
    open.type = 'button';
    open.title = open.textContent = t('quickinput.nav.continue', {title:conversationTitle(latest)});
    open.addEventListener('click', () => choose(address, latest));
    row.append(open);
  }
  function paint() {
    const queryText = (mode === 'mention' ? mentionQuery : search.value.trim()).toLocaleLowerCase();
    const rows = people.targets().filter(a => {
      const label = people.assistant(a).toLocaleLowerCase();
      const desc = (people.roleDescription?.(a) || '').toLocaleLowerCase();
      return label.includes(queryText) || desc.includes(queryText);
    });
    choices.replaceChildren();
    for (const [i, address] of rows.entries()) {
      const row = document.createElement('div'), ask = document.createElement('button');
      row.className = 'chat-role-row';
      ask.id = 'role-' + i;
      ask.dataset.address = targetKey(address);
      ask.type = 'button';
      const label = people.assistant(address);
      const desc = people.roleDescription?.(address) || '';
      ask.title = desc ? `${label} — ${desc}` : label;
      ask.textContent = label;
      const action = document.createElement('small');
      action.textContent = t(mode === 'new' ? 'quickinput.new_chat' : 'quickinput.nav.ask');
      ask.append(action);
      if (desc) {
        const sub = document.createElement('span');
        sub.className = 'chat-role-desc';
        sub.textContent = desc;
        ask.append(sub);
      }
      ask.addEventListener('click', () => choose(address));
      row.append(ask);
      const latest = recent.get(targetKey(address));
      if (latest) appendRecent(row, address, latest);
      choices.append(row);
    }
    if (!rows.length) choices.textContent = t(client.local ? 'quickinput.nav.no_role' : 'quickinput.nav.unavailable');
    index = Math.min(index, Math.max(0, rows.length-1));
    mark();
  }
  async function loadRecent(version) {
    const targets = people.targets().filter(a => !recent.has(targetKey(a)));
    async function read() {
      while (version === generation && targets.length) {
        const address = targets.shift();
        try {
          const response = await client.listFor(address, 0, address.node_id === client.local ? client.local : '');
          if (version !== generation) return;
          const candidate = response.conversations?.find(row => !row.access_closed && (!row.shared || address.node_id !== client.local));
          if (!candidate) continue;
          const key = targetKey(address), latest = {...candidate,address};
          recent.set(key, latest);
          // A delayed response must not replace a pressed or focused button.
          const row = Array.from(choices.children).find(item => item.children[0].dataset.address === key);
          if (row && row.children.length === 1) appendRecent(row, address, latest);
        } catch { /* An offline role can still be selected, and retried. */ }
      }
    }
    await Promise.all([read(),read()]);
  }
  function show(next, text = '', prior = '') {
    if (!menu) return;
    if (mode === next) {
      mentionQuery = text;
      return changePicker(paint);
    }
    cancel();
    mode = next;
    const mention = mode === 'mention';
    updateButtons();
    index = 0;
    // Keep the header's New Chat picker near its trigger. Inline choices
    // follow the editor instead, including when a thread is open above it.
    menu.parentNode?.insertBefore(menu, mention ? input : query('chat-panel'));
    if (asText) asText.hidden = !mention;
    search.hidden = mention;
    search.value = '';
    search.placeholder = t('quickinput.nav.picker');
    if (mention) {
      mentionQuery = text;
      beforeMention = prior;
      if (!view().expanded) menu.dataset.layoutPending = 'true';
      input.setAttribute('aria-controls', 'chat-role-list');
      input.setAttribute('aria-expanded', 'true');
    }
    changePicker(() => {menu.hidden = false; paint();});
    if (!mention) search.focus();
    refreshDirectory?.();
    void loadRecent(generation);
  }
  function keydown(event) {
    if (event.isComposing || event.keyCode === 229) return false;
    if (!mode) {
      if (event.key === 'Escape' && temporary && !view().expanded) {resume();return true;}
      return false;
    }
    if (event.key === 'Escape') {
      cancel();
      input?.focus();
    } else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      const n = choices.children.length;
      index = n ? (n + index + (event.key === 'ArrowDown' ? 1 : -1)) % n : 0;
      mark();
    } else if (event.key === 'Enter') {
      if (mode === 'mention' && (event.shiftKey || event.altKey || event.metaKey)) return false;
      if (!event.repeat) choices.children[index]?.children[0]?.click();
    } else return false;
    return true;
  }
  if (menu) {
    listen(search, 'input', () => {index = 0;paint();});
    listen(search, 'keydown', event => {if (keydown(event)) event.preventDefault();});
    listen(query('chat-role-cancel'), 'click', () => keydown({key:'Escape'}));
    if (asText) listen(asText, 'click', () => {
      if (mode !== 'mention' || !editor.liveState() || shortcutQuery(input.value, '@') === null) return;
      close();
      input.focus();
      return submit();
    });
    listen(destination, 'click', () => show('destination'));
  }
  editor.onNavigate?.(keydown, (value, prior) => {
    const text = shortcutQuery(value, '@');
    if (text !== null && !input.readOnly) show('mention', text, prior);
    else if (mode) close();
  });
  function create() {
    if (!client.local || !view().started) {activation = 'new';return;}
    if (people.targets().length === 1) openAddress(people.targets()[0]);
    else show('new');
  }
  listen(query('chat-new'), 'click', create);
  listen(query('chat-history'), 'click', () => {
    cancel();
    historyList.toggle({...view(),connect});
  });
  listen(query('chat-expand'), 'click', () => view().expanded ? quick(true) : resume());
  return {
    remember, update, close, savePosition, restorePosition,
    forget(address, id) {
      const matches = (target, topic) => target.node_id === address.node_id &&
        (!address.role_id || targetKey(address) === targetKey(target)) && (!id || topic === id);
      for (const [key, entry] of recent) if (matches(entry.address, entry.id)) recent.delete(key);
      if (last && matches(last.address, last.entry.id)) last = undefined;
    },
    setPreferredLocalRole(roleId) {
      if (roleId) preferredLocalRole = roleId;
    },
    reconcileLocalTarget(preferredRole, isFullLocalDir) {
      if (preferredRole) preferredLocalRole = preferredRole;
      if (!isFullLocalDir || !client.local) return;
      const active = new Set(people.targets().map(targetKey));
      for (const k of [...recent.keys()]) if (!active.has(k)) recent.delete(k);
      if (last && last.address?.node_id !== client.local && !active.has(targetKey(last.address))) last = undefined;
      const state = view();
      if (!state.quick || state.expanded || state.id || state.hasPendingOrImages) return;
      if ((input?.value || '').trim()) return;
      if (people.targets().some(people.same)) return;
      openAddress(local(), null, '', {quick:true});
    },
    activate({kind, toggle, id}) {
      applyActivation(kind, toggle);
      // Measure the actual draft, including when a guarded switch was refused.
      if (id) editor.prepareReveal(id);
    },
    // Keep a typed query and its keyboard handling together on window hide.
    suspend() {if (mode !== 'mention' || input.readOnly) cancel();},
    rememberDraft(address) {last = {address,entry:{id:'',title:people.assistant(address)}};},
    groups:(address,id) => positions.get(key(address,id))?.groups ?? [],
    ready() {
      const restoreTemporary = activation === 'quick_input' && temporary;
      if (activation) applyActivation(activation);
      if (restoreTemporary) temporary = true;
      update();
    },
    get picking() {return Boolean(mode);},
  };
}
