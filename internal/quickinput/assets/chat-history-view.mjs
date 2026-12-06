import {formatDateTime, t} from './i18n.mjs';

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
  if (cut > 0 && cut < chars.length && chars[cut - 1].codePointAt(0) < 0x80 && chars[cut].codePointAt(0) < 0x80 && !/\s/.test(chars[cut])) {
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

export function renderConversationList(list, state, {selected, localTitles, activeDelivery, onSelect, onClose, onMore}) {
  if (!state) return;
  const {entries, activeConversation, hasMore} = state;
  list.replaceChildren();
  for (const entry of entries) {
    const button = document.createElement('button');
    button.type = 'button';
    button.className = 'chat-conv-item';
    if (entry.id === selected) button.setAttribute('aria-current', 'true');
    const title = conversationTitle(entry, localTitles?.get(entry.id) || '');
    const formattedTime = formatDateTime(entry.updated_at);
    button.setAttribute('title', t('quickinput.ui.list_item_tooltip', {
      title,
      time: formattedTime,
      id: entry.id.slice(0, 8),
    }));

    const titleEl = document.createElement('span');
    titleEl.className = 'chat-conv-title';
    titleEl.textContent = title;

    const metaEl = document.createElement('span');
    metaEl.className = 'chat-conv-meta';
    if (entry.id === activeConversation) {
      const badgeEl = document.createElement('span');
      badgeEl.className = 'chat-conv-badge';
      badgeEl.textContent = t(activeDelivery === 'unknown' ? 'quickinput.ui.list_badge_unknown' : 'quickinput.ui.list_badge_replying');
      metaEl.append(badgeEl);
    }
    const timeEl = document.createElement('time');
    timeEl.className = 'chat-conv-time';
    if (entry.updated_at) timeEl.dateTime = entry.updated_at;
    timeEl.textContent = formattedTime;
    metaEl.append(timeEl);

    button.append(titleEl, metaEl);
    button.addEventListener('click', () => {
      if (entry.id === selected) onClose?.();
      else onSelect?.(entry);
    });
    list.append(button);
  }
  if (hasMore) {
    const moreButton = document.createElement('button');
    moreButton.id = 'chat-list-more';
    moreButton.type = 'button';
    moreButton.className = 'chat-conv-more';
    moreButton.textContent = t('quickinput.ui.more_conversations');
    moreButton.addEventListener('click', () => onMore?.());
    list.append(moreButton);
  }
  if (!list.children.length) list.textContent = t('quickinput.ui.no_conversations');
}
