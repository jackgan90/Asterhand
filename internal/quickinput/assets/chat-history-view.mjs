import {formatDateTime, getLocale, t} from './i18n.mjs';

const FALLBACK_MAX_WIDTH = 36;

function charDisplayWidth(ch) {
  const code = ch.codePointAt(0) ?? 0;
  if (code < 0x80) return 1;
  if (
    (code >= 0x3000 && code <= 0x303f) ||
    (code >= 0x3400 && code <= 0x4dbf) ||
    (code >= 0x4e00 && code <= 0x9fff) ||
    (code >= 0xac00 && code <= 0xd7af) ||
    (code >= 0xf900 && code <= 0xfaff) ||
    (code >= 0xff00 && code <= 0xffef)
  ) {
    return 2;
  }
  return 1;
}

function stripLineMarkdown(line) {
  let current = line.trim();
  for (;;) {
    if (current.startsWith('#')) {
      const rest = current.replace(/^#+/, '');
      if (rest && /^\s/.test(rest)) {
        current = rest.trim();
        continue;
      }
    }
    if (current.startsWith('>')) {
      current = current.slice(1).trim();
      continue;
    }
    if (/^(?:[-*+]\s+|\d{1,3}\.\s+)/.test(current)) {
      current = current.replace(/^(?:[-*+]\s+|\d{1,3}\.\s+)/, '').trim();
      continue;
    }
    break;
  }
  return current.replaceAll('`', '').replaceAll('**', '').trim();
}

export function fallbackTitlePreview(text) {
  const lines = String(text ?? '').replaceAll('\r\n', '\n').split('\n');
  const cleanedParts = [];
  for (const line of lines) {
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith('```')) continue;
    const stripped = stripLineMarkdown(trimmed);
    if (stripped) cleanedParts.push(stripped);
  }
  const collapsed = cleanedParts.join(' ').replace(/[\u0000-\u001f\u007f]/g, ' ').replace(/\s+/g, ' ').trim();
  if (!collapsed) return '';
  const chars = [...collapsed];
  let width = 0;
  let cut = 0;
  let exceeded = false;
  for (let i = 0; i < chars.length; i++) {
    const w = charDisplayWidth(chars[i]);
    if (width + w > FALLBACK_MAX_WIDTH) {
      exceeded = true;
      break;
    }
    width += w;
    cut = i + 1;
  }
  if (!exceeded) return collapsed;
  while (cut > 0 && width + 1 > FALLBACK_MAX_WIDTH) {
    cut--;
    width -= charDisplayWidth(chars[cut]);
  }
  if (cut > 0 && cut < chars.length && (chars[cut - 1].codePointAt(0) ?? 0x80) < 0x80 && (chars[cut].codePointAt(0) ?? 0x80) < 0x80 && !/\s/.test(chars[cut])) {
    for (let s = cut - 1; s > 0 && cut - s <= 8; s--) {
      if (/\s/.test(chars[s])) {
        cut = s;
        break;
      }
    }
  }
  const out = chars.slice(0, cut).join('').trim();
  return (out || chars[0]) + '…';
}

export function conversationTitle(entry, localTitle = '') {
  const explicit = entry?.title || localTitle || '';
  if (explicit) return explicit;
  const id = entry?.id ? entry.id.slice(0, 8) : '';
  return id ? t('quickinput.conversation_label', {id}) : t('quickinput.new_chat');
}

export function conversationHeaderState({selected, meta, localTitle = '', pendingPreview = '', inNewDraft = false, ready = false}) {
  if (selected) {
    const title = meta?.title || localTitle || pendingPreview || '';
    const shortID = selected.slice(0, 8);
    if (title) {
      return {
        text: title,
        tooltip: t('quickinput.ui.conversation_tooltip', {title, id: shortID}),
      };
    }
    return {
      text: t('quickinput.conversation_label', {id: shortID}),
      tooltip: '',
    };
  }
  if (pendingPreview) {
    return {text: pendingPreview, tooltip: pendingPreview};
  }
  if (inNewDraft || ready) {
    return {text: t('quickinput.new_chat'), tooltip: ''};
  }
  return {text: t('quickinput.default_assistant'), tooltip: ''};
}

// Bind the click to the latest data for a stable button. A refresh can
// change the topic's permissions or activity without changing its label.
function conversationRow(key, onSelect, onClose) {
  const button = document.createElement('button');
  button.type = 'button';
  button.className = 'chat-conv-item';
  button.dataset.key = key;
  const row = {button, current:false};
  button.addEventListener('click', () => {
    if (row.current && !row.entry.unread) onClose?.();
    else onSelect?.(row.entry);
  });
  return row;
}

function updateRow(row, entry, {selected, localTitles, activeDelivery}, people) {
  const same = people.same(entry.address);
  const current = !!entry.id && entry.id === selected && same;
  row.entry = entry;
  if (row.current !== current) {
    row.current = current;
    if (current) row.button.setAttribute('aria-current', 'true');
    else row.button.removeAttribute('aria-current');
  }
  const display = {
    locale:getLocale(), title:conversationTitle(entry, same && localTitles?.get(entry.id) || ''),
    time:entry.last_activity_at || entry.updated_at,
    unread:entry.unread, preview:entry.preview, former:entry.past_membership,
    badge:entry.approval ? 'quickinput.nav.pending' : entry.draft ? 'quickinput.nav.draft' : '',
    activity:entry.active ? (same && activeDelivery === 'unknown' ? 'quickinput.ui.list_badge_unknown' : 'quickinput.ui.list_badge_replying') : '',
    summary:people.summary(entry, entry.address), route:people.route(entry, entry.address),
    audience:people.audience(entry, entry.address),
  };
  if (row.display && Object.keys(display).every(field => display[field] === row.display[field])) return;
  row.display = display;
  paintRow(row.button, entry.id, display);
}

function paintRow(button, id, {title, time, unread, preview, badge, activity, summary, route, audience, former}) {
  const formattedTime = time ? formatDateTime(time) : '';
  button.setAttribute('title', t('quickinput.ui.list_item_tooltip', {title,time:formattedTime,id:id.slice(0,8)}));
  if (unread) {
    button.dataset.unread = 'true';
    button.setAttribute('aria-label', t('quickinput.nav.unread', {count:1}) + ' · ' + title + ' · ' + route +
      (former ? ' · ' + t('quickinput.membership.badge') : ''));
  } else {
    delete button.dataset.unread;
    button.removeAttribute('aria-label');
  }
  const titleEl = document.createElement('span');
  titleEl.className = 'chat-conv-title';
  const topic = document.createElement('strong');
  topic.textContent = title;
  titleEl.append(topic);
  if (badge) {
    const state = document.createElement('span');
    state.className = 'chat-conv-state';
    state.textContent = t(badge);
    titleEl.append(state);
  }
  const routeEl = document.createElement('span');
  routeEl.className = 'chat-conv-route';
  routeEl.textContent = summary;
  routeEl.title = route + ' · ' + audience;
  titleEl.append(routeEl);
  if (preview) {
    const previewEl = document.createElement('span');
    previewEl.className = 'chat-conv-preview';
    previewEl.textContent = preview;
    titleEl.append(previewEl);
  }
  const meta = document.createElement('span');
  meta.className = 'chat-conv-meta';
  if (activity) {
    const status = document.createElement('span');
    status.className = 'chat-conv-badge';
    status.textContent = t(activity);
    meta.append(status);
  }
  const timeEl = document.createElement('time');
  timeEl.className = 'chat-conv-time';
  if (time) timeEl.dateTime = time;
  timeEl.textContent = timeEl.title = formattedTime;
  meta.append(timeEl);
  if (former) {
    const label = document.createElement('span');
    label.className = 'chat-conv-former';
    label.textContent = t('quickinput.membership.badge');
    label.title = t('quickinput.membership.former_hint');
    meta.append(label);
  }
  button.replaceChildren(titleEl, meta);
}

export function createConversationListView(list, {people, onSelect, onClose, onMore}) {
  const more = document.createElement('button');
  more.id = 'chat-list-more';
  more.type = 'button';
  more.className = 'chat-conv-more';
  more.addEventListener('click', onMore);
  let rows = new Map();
  return ({entries, hasMore, busy, empty}, view) => {
    const next = new Map();
    for (const entry of entries) {
      const key = JSON.stringify([entry.address.node_id, entry.address.role_id || 'default', entry.id, !!entry.quick]);
      const row = rows.get(key) ?? conversationRow(key, onSelect, onClose);
      updateRow(row, entry, view, people);
      next.set(key, row);
    }
    // Remove missing rows before reconciling order. Reading one item then
    // requires one removal and no moves for any of its neighbours.
    for (const [key, row] of rows) if (!next.has(key)) row.button.remove();
    rows = next;
    if (!hasMore) more.remove();
    if (!rows.size && !hasMore) {
      if (list.textContent !== empty) list.textContent = empty;
      return;
    }
    if (!list.children.length && list.textContent) list.textContent = '';
    let index = 0;
    for (const {button} of rows.values()) {
      const existing = list.children[index++];
      if (existing !== button) list.insertBefore(button, existing ?? null);
    }
    if (hasMore) {
      const label = t('quickinput.ui.more_conversations');
      if (label !== more.textContent) more.textContent = label;
      more.disabled = busy;
      if (list.children[index] !== more) list.append(more);
    }
  };
}
