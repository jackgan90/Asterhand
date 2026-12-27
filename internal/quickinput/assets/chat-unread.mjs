import {t} from './i18n.mjs';

// Counts come from each host once per node (aggregate inbox across all roles).
// Reading a directory, selecting a role, or receiving a notification never
// advances a conversation's read position.
export function chatUnread({client, people, button, historyList, current, changed, openAddress, listen, refreshDirectory}) {
  const snapshots = new Map();
  const ticks = new Map();
  let timer, generation = 0, running = false, queued = false;
  let pendingRead, marking, opening = false;
  let lastDirectoryCheck = Date.now();
  const total = () => [...snapshots.values()].reduce((n, item) => n + (item.unread_count || 0), 0);
  const jumpAddress = item => item?.latest?.target?.node_id
    ? item.latest.target : {node_id: item.node_id, role_id: 'default'};
  function render() {
    if (!button) return;
    const count = total();
    button.hidden = !count;
    button.textContent = t('quickinput.nav.unread', {count});
    button.title = [...snapshots.values()].filter(item => item.latest)
      .map(item => people.assistant(jumpAddress(item)) + ' · ' + t('quickinput.nav.unread', {count:item.unread_count})).join('\n');
  }
  function open() {
    if (!client.local || !current().visible) {opening = true; return;}
    opening = false;
    const item = [...snapshots.values()].find(row => row.latest);
    const direct = total() === 1 && item?.latest && !item.failed;
    historyList.inbox({showList:!direct});
    if (direct) {
      const addr = jumpAddress(item);
      return openAddress(addr, {...item.latest, address:addr}, '', {latest:true});
    }
  }
  if (button) listen(button, 'click', open);
  function schedule(delay = 120) {
    if (!button || !current().visible || !client.local) return;
    clearTimeout(timer);
    timer = setTimeout(poll, delay);
  }
  async function poll() {
    if (running) {queued = true; return;}
    const version = generation;
    const nodeIDs = [...new Set(people.targets().map(a => a.node_id))];
    const keys = new Set(nodeIDs);
    for (const key of snapshots.keys()) if (!keys.has(key)) snapshots.delete(key);
    render();
    running = true;
    // A slow or disconnected recipient must not block this node's inbox.
    nodeIDs.sort((a,b) => Number(b === client.local) - Number(a === client.local));
    if (nodeIDs.some(id => id !== client.local && people.nodeHintOffline?.(id)) && Date.now() - lastDirectoryCheck >= 15_000) {
      lastDirectoryCheck = Date.now();
      refreshDirectory?.();
    }
    async function worker() {
      while (version === generation && nodeIDs.length) {
        const node_id = nodeIDs.shift();
        const last = snapshots.get(node_id);
        if (node_id !== client.local) {
          if (people.nodeForbidden?.(node_id) && (people.nodeRetryAfter?.(node_id) || 0) > Date.now()) {
            if (snapshots.delete(node_id)) render();
            continue;
          }
          if (people.nodeHintOffline?.(node_id)) {
            if (!last?.failed) snapshots.set(node_id, {...(last || {}), node_id, failed:true});
            continue;
          }
          if ((people.nodeRetryAfter?.(node_id) || 0) > Date.now()) continue;
        }
        if (ticks.get(node_id) > Date.now()) continue;
        try {
          const inbox = await client.inbox({node_id, role_id:''});
          if (version !== generation) return;
          const recovered = node_id !== client.local && Boolean(people.markNodeOnline?.(node_id));
          const next = {...inbox, node_id};
          snapshots.set(node_id, next);
          ticks.delete(node_id);
          const delta = recovered || last?.failed || last?.unread_count !== next.unread_count ||
            last?.latest?.id !== next.latest?.id || last?.latest?.activity_seq !== next.latest?.activity_seq;
          if (delta && (recovered || last || next.unread_count)) {
            historyList.refresh({node_id, role_id:''});
            const latestAddr = next.latest ? jumpAddress(next) : null;
            if (latestAddr && people.same(latestAddr) && next.latest?.id === current().id) changed(next.latest.id);
          }
          render();
        } catch (error) {
          if (version !== generation || error.code === 'switched') return;
          if (error.code === 'forbidden' || error.code === 'not_found') {
            if (error.code === 'forbidden' && error.messageKey === 'err.peer.chat_denied' && node_id !== client.local) {
              people.markNodeForbidden?.(node_id);
            }
            const attempts = Math.min(4, (last?.attempts || 0) + 1);
            ticks.set(node_id, Date.now() + 3000 * 2 ** attempts);
            snapshots.set(node_id, {node_id, failed:true, attempts});
            historyList.syncReachability?.();
            render();
            continue;
          }
          const attempts = Math.min(4, (last?.attempts || 0) + 1);
          ticks.set(node_id, Date.now() + 3000 * 2 ** attempts);
          if (node_id !== client.local) people.markNodeOffline?.(node_id);
          const previous = snapshots.get(node_id);
          snapshots.set(node_id, {...previous, node_id, failed:true, attempts});
          historyList.syncReachability?.();
          render();
        }
      }
    }
    await Promise.all([worker(), worker()]);
    if (version !== generation) return;
    running = false;
    if (opening) open();
    schedule(queued ? 120 : 4500);
    queued = false;
  }
  function visible() {
    if (!current().visible) return;
    if (opening && client.local) open();
    schedule();
  }
  function readySequence() {
    if (!pendingRead || pendingRead.armed) return;
    const state = current();
    if (!state.reading || state.selection !== pendingRead.selection) return;
    pendingRead.armed = true;
    return pendingRead.seq;
  }
  async function commit(read) {
    const state = current();
    if (!read || state.id !== read.id || state.selection !== read.selection || marking === read) return;
    if (!state.reading) {read.armed = false;return;}
    marking = read;
    try {
      await client.markRead(read.address, read.id, read.seq);
      if (read === pendingRead) pendingRead = null;
      historyList.markRead(read);
      schedule();
    } catch {
      // No optimistic clearing. A later visible read may confirm the same page.
    } finally {
      if (marking === read) marking = null;
    }
  }
  return {
    render, open, visible, readySequence,
    forget(node) {
      if (snapshots.delete(node)) render();
    },
    membersChanged(nodes) {
      generation++;
      running = queued = false;
      for (const node of nodes) {
        snapshots.delete(node);
        ticks.delete(node);
        people.forgetNodeReachability?.(node);
      }
      render();
    },
    viewed(conversation) {
      if (!conversation?.unread || !conversation.activity_seq) return;
      const state = current();
      if (state.id !== conversation.id || !state.visible) return;
      if (marking?.seq === conversation.activity_seq && marking.selection === state.selection) return;
      pendingRead = {id:state.id, selection:state.selection, address:people.current(), seq:conversation.activity_seq};
      return readySequence();
    },
    results(id, selection, seq) {
      if (pendingRead?.id === id && pendingRead.selection === selection && pendingRead.seq === seq) void commit(pendingRead);
    },
    pause() {
      clearTimeout(timer);
      generation++;
      pendingRead = null;
      queued = running = false;
    },
  };
}
