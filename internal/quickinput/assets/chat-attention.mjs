import {onLocaleChange, t} from './i18n.mjs';
import {approvalCard, approvalTitleKey} from './chat-approval.mjs';

function approvalList(button, panel, nodeName, assistant, choose, client) {
  let previous = {};
  const targetLabel = item => {
    const target = item.target?.node_id ? item.target : {node_id: client.local, role_id: 'default'};
    if (assistant) return assistant(target);
    return nodeName(target.node_id) || target.node_id.slice(0, 8);
  };
  return (items, opened, failed, force) => {
    if (!button || !panel) return;
    if (!force && previous.items === items && previous.opened === opened && previous.failed === failed) return;
    previous = {items, opened, failed};
    button.hidden = !items.length;
    button.textContent = items.length ? t('quickinput.approvals.count', {count:items.length}) : '';
    button.setAttribute('aria-expanded', String(opened && !button.hidden));
    panel.hidden = !opened;
    panel.replaceChildren();
    if (!opened) return;
    if (failed) {
      const hint = document.createElement('span');
      hint.textContent = t('quickinput.approvals.retry');
      panel.append(hint);
      return;
    }
    for (const [index, item] of items.entries()) {
      const row = document.createElement('button');
      row.className = 'chat-approval-item';
      row.type = 'button';
      const title = document.createElement('span'), details = document.createElement('small');
      const node = item.source_node_id;
      const remote = item.target?.node_id && item.target.node_id !== client.local;
      const label = targetLabel(item);
      title.textContent = remote ? t('quickinput.approvals.remote', {node:label})
        : node ? t('quickinput.approvals.from', {node:nodeName(node) || node.slice(0, 8)}) + ' → ' + label
        : label;
      details.textContent = (items.length > 1 ? (index + 1) + '. ' : '') + t(approvalTitleKey(item.kind));
      row.append(title, details);
      row.addEventListener('click', () => choose(item));
      panel.append(row);
    }
  };
}

// This inbox collects local and authorized remote navigation hints.
// A notification is only a wake-up hint. It never carries a command, grants
// permission, joins a conversation or changes a draft.
export function chatAttention({client, bridge, jump, changed, nodeName, assistant, expand, refreshInbox, approve, onItems}) {
  const button = document.getElementById('chat-approvals-button');
  const panel = document.getElementById('chat-approvals');
  let view, timer, review = false, opened = false, disposed = false;
  let items = [], failed = false;
  const render = approvalList(button, panel, nodeName, assistant, choose, client);
  const cards = remoteApprovalCards({client, approve, nodeName, assistant, current:() => view});
  const paint = force => render(items, opened, failed, force);

  function choose(item) {
    if (!view || !items.includes(item)) return;
    opened = false;
    paint();
    if (jump(item) !== false) cards.focus(item);
  }

  function schedule(delay) {
    clearTimeout(timer);
    if (view && panel && button) timer = setTimeout(() => read(view), delay);
  }

  async function read(current) {
    if (!current || current !== view || !panel || !button) return;
    clearTimeout(timer);
    if (current.running) { current.again = true; return; }
    current.running = true;
    try {
      const response = await client.pendingApprovals();
      if (current !== view || current.again) return;
      const next = response.pending_approvals ?? [];
      // Keep button listeners and keyboard focus while the list is unchanged.
      if (JSON.stringify(items) !== JSON.stringify(next)) {
        if (!client.remote && [...items, ...next].some(it => it.conversation_id === current.id)) changed(current.id);
        items = next;
        onItems?.(items);
      }
      failed = false;
      if (!items.length) opened = false;
      if (review) {
        review = false;
        if (items.length === 1) choose(items[0]);
        else opened = items.length > 1;
      }
      paint();
      await cards.show(current, items);
    } catch {
      if (current !== view) return;
      failed = true;
      cards.clear();
      if (review) opened = true;
      paint();
    } finally {
      current.running = false;
      if (current === view) {
        schedule(current.again ? 0 : failed || items.length ? 2500 : 30000);
        current.again = false;
      }
    }
  }

  function toggle() {
    if (!items.length) return;
    opened = !opened;
    review = false;
    paint();
    if (opened) void read(view);
  }
  button?.addEventListener('click', toggle);
  const unsubscribe = listenForAttention({bridge, client, changed, refreshInbox, read, current:() => view, review() {
    expand();
    review = true;
    void read(view);
  }});
  const relocalize = onLocaleChange(() => { paint(true); cards.relocalize(); });
  function pause(clearItems = true) {
    clearTimeout(timer);
    clearTimeout(view?.refresh);
    review = false;
    view = undefined;
    opened = false;
    if (clearItems && items.length) {
      items = [];
      onItems?.(items);
    }
    cards.clear();
    paint();
  }
  return {
    refresh:() => { if (view) void read(view); },
    show(id, generation) {
      if (disposed || view && view.id === id && view.generation === generation) return;
      if (view) pause(false);
      view = {id, generation};
      schedule(review ? 0 : 180);
    },
    pause,
    dispose() {
      disposed = true;
      pause();
      unsubscribe();
      relocalize();
      button?.removeEventListener('click', toggle);
    },
  };
}

function listenForAttention({bridge, client, changed, refreshInbox, read, current, review}) {
  return bridge.subscribe(message => {
    const view = current();
    if (message.kind === 'review_approvals') return review();
    if (!view || message.kind !== 'chat_changed') return;
    clearTimeout(view.refresh);
    const id = message.conversation_id;
    if (!id) view.allChanged = true;
    if (!client.remote && (!id || id === view.id)) view.changed = true;
    view.refresh = setTimeout(() => {
      if (current() !== view) return;
      const allChanged = Boolean(view.allChanged);
      view.allChanged = false;
      refreshInbox(allChanged);
      if (view.changed && !client.remote) changed(view.id);
      view.changed = false;
      void read(view);
    }, 100);
  });
}

function remoteApprovalCards({client, approve, nodeName, assistant, current}) {
  const host = document.getElementById('chat-remote-approvals');
  let key = '', requested;
  function focus(item) {
    requested = item?.target?.node_id !== client.local ? item : undefined;
    if (!host || !requested) return;
    const card = /** @type {(HTMLElement & {relocalize?: () => void}) | undefined} */ (
      Array.from(host.children).find(el => /** @type {HTMLElement} */ (el).dataset.approvalId === item.approval_id)
    );
    if (card) {
      requested = undefined;
      card.scrollIntoView?.({block:'nearest'});
      card.focus({preventScroll:true});
    }
  }
  function clear() {
    key = '';
    if (!host) return;
    host.hidden = true;
    host.replaceChildren();
  }

  async function show(view, items) {
    if (!host || current() !== view || view.again) return;
    if (!approve || !client.remote || !view.id) return clear();
    const {node, role} = client;
    const matches = item => item.target?.node_id === node && item.target?.role_id === role &&
      item.conversation_id === view.id && item.source_node_id === client.local;
    const pending = items.filter(matches);
    if (!pending.length) return clear();
    const nextKey = JSON.stringify(pending);
    if (key === nextKey) return;
    clear();
    const response = await client.call('approval_details', {conversation_id:view.id});
    const live = () => current() === view && client.generation === view.generation && client.node === node && client.role === role;
    if (!live() || view.again) return;
    for (const item of response.pending_approvals ?? []) {
      if (!matches(item) || !pending.some(p => p.operation_id === item.operation_id && p.approval_id === item.approval_id) ||
          !item.details || item.details.id !== item.approval_id || item.details.status !== 'pending') continue;
      const card = approvalCard(item.details, async (id, decision) => {
        if (!live() || key !== nextKey || !['allow_once','deny'].includes(decision)) return;
        await approve(id, decision, item.operation_id);
      }, assistant ? assistant(item.target) : (nodeName(node) || node.slice(0, 8)));
      host.append(card);
    }
    host.hidden = !host.children.length;
    if (host.children.length !== pending.length) return clear();
    key = nextKey;
    if (requested && matches(requested)) focus(requested);
  }

  return {show, clear, focus, relocalize() {
    if (host) for (const card of /** @type {HTMLCollectionOf<HTMLElement & {relocalize: () => void}>} */ (host.children)) card.relocalize();
  }};
}
