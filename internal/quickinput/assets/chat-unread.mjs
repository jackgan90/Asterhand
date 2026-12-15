import {t} from './i18n.mjs';
import {targetKey} from './chat-participants.mjs';

// Counts come from each host. Reading a directory, selecting a role, or
// receiving a notification cannot advance a conversation's read position.
export function chatUnread({client, people, button, historyList, current, changed, openAddress, listen}) {
  const snapshots = new Map();
  const ticks = new Map();
  let timer, generation = 0, running = false, queued = false;
  let pendingRead, marking, opening = false;
  const total = () => [...snapshots.values()].reduce((n, item) => n + (item.unread_count || 0), 0);
  function render() {
    if (!button) return;
    const count = total();
    button.hidden = !count;
    button.textContent = t('quickinput.nav.unread', {count});
    button.title = [...snapshots.values()].filter(item => item.latest)
      .map(item => people.assistant(item.address) + ' · ' + t('quickinput.nav.unread', {count:item.unread_count})).join('\n');
  }
  function open() {
    if (!client.local || !current().visible) {opening = true; return;}
    opening = false;
    const item = [...snapshots.values()].find(row => row.latest);
    const direct = total() === 1 && item?.latest && !item.failed;
    historyList.inbox({showList:!direct});
    if (direct) {
      return openAddress(item.address, {...item.latest, address:item.address}, '', {latest:true});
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
    const targets = people.targets(), keys = new Set(targets.map(targetKey));
    for (const key of snapshots.keys()) if (!keys.has(key)) snapshots.delete(key);
    render();
    running = true;
    // A slow or disconnected recipient must not block this node's inbox.
    targets.sort((a,b) => Number(b.node_id === client.local) - Number(a.node_id === client.local));
    async function worker() {
      while (version === generation && targets.length) {
        const address = targets.shift(), key = targetKey(address);
        const last = snapshots.get(key);
        if (ticks.get(key) > Date.now()) continue;
        try {
          const inbox = await client.inbox(address);
          if (version !== generation) return;
          const next = {...inbox, address};
          snapshots.set(key, next);
          ticks.delete(key);
          const delta = last?.failed || last?.unread_count !== next.unread_count ||
            last?.latest?.id !== next.latest?.id || last?.latest?.activity_seq !== next.latest?.activity_seq;
          if (delta && (last || next.unread_count)) {
            historyList.refresh(address);
            if (people.same(address) && next.latest?.id === current().id) changed(next.latest.id);
          }
          render();
        } catch (error) {
          if (version !== generation || error.code === 'switched') return;
          const attempts = Math.min(4, (last?.attempts || 0) + 1);
          ticks.set(key, Date.now() + 3000 * 2 ** attempts);
          snapshots.set(key, {...(error.code === 'forbidden' || error.code === 'not_found' ? {} : last), address, failed:true, attempts});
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
