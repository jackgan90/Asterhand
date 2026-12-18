import {conversationHeaderState} from './chat-history-view.mjs';
import {t} from './i18n.mjs';

export function createChatViewport({
  query, scroll, state, windowState, outbox, results, client, editor,
  titles, render, attention, updateButtons, sayKey, sayError, sayTurn,
}) {
  const atBottom = () => scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight < 48;
  const followsLatest = () => !state.readingOlder && atBottom();

  function updateConversationName() {
    const headerName = query('chat-conversation-name');
    if (!headerName) return;
    headerName.removeAttribute?.('data-i18n');
    const header = conversationHeaderState({
      selected: state.selected,
      meta: titles.meta,
      localTitle: state.selected ? titles.localTitles.get(state.selected) || '' : '',
      pendingPreview: state.pendingPreview,
      inNewDraft: state.inNewDraft,
      ready: state.ready,
    });
    headerName.textContent = header.text;
    if (header.tooltip) headerName.setAttribute?.('title', header.tooltip);
    else headerName.removeAttribute?.('title');
  }

  function updateExecutionMode(mode) {
    if (!mode) return;
    state.executionMode = mode;
    const badge = query('chat-turbo-badge');
    if (badge) badge.hidden = state.executionMode !== 'turbo';
  }

  function relocalizeTurboBadge() {
    const turboBadge = query('chat-turbo-badge');
    if (!turboBadge) return;
    turboBadge.textContent = t('quickinput.turbo_badge');
    turboBadge.title = t('quickinput.turbo_badge_hint');
  }

  function preserveReading(update, older = false) {
    const top = scroll.scrollTop, follow = !older && followsLatest();
    if (follow) { update(); scroll.scrollTop = scroll.scrollHeight; return; }
    const edge = scroll.getBoundingClientRect().top;
    const nodes = [...query('chat-messages').children];
    const anchor = nodes.find(node => node.getBoundingClientRect().bottom > edge);
    const offset = anchor?.getBoundingClientRect().top - edge;
    update();
    const retained = anchor && [...query('chat-messages').children].find(node => node.dataset.messageId === anchor.dataset.messageId);
    if (retained) scroll.scrollTop += retained.getBoundingClientRect().top - scroll.getBoundingClientRect().top - offset;
    else scroll.scrollTop = top;
  }

  function focusPendingApproval() {
    if (!state.focusApproval) return;
    const cards = query('chat-messages').querySelectorAll?.('[data-approval-id]') ?? [];
    const card = Array.from(cards).find(el => el.dataset.approvalId === state.focusApproval);
    if (!card) return;
    state.focusApproval = '';
    card.scrollIntoView({block: 'center'});
    card.focus({preventScroll: true});
  }

  function paint(older = false) {
    if (!state.visible) return;
    if (client.local) attention.show(state.expanded ? state.selected : '', client.generation);
    if (!state.expanded) return;
    results.show(state.ready ? state.selected : '', state.selection);
    preserveReading(() => {
      outbox.reconcile(windowState.messages, state.selected);
      windowState.reserve(outbox.reservedBytes);
      render(results.merge(outbox.merge(windowState.messages, state.selected), state.readingOlder));
    }, older);
    focusPendingApproval();
    updateButtons();
  }

  async function expandMessage(messageID, restart = false) {
    const id = state.selected, version = state.selection;
    const budget = windowState.makeRoom(messageID, 1024 * 1024);
    const encoder = new TextEncoder();
    const start = restart ? 0 : windowState.fragmentNext(messageID);
    let text = '', offset = start, more = true, bytes = 0;
    sayKey('quickinput.ui.reading_full');
    try {
      while (more && version === state.selection) {
        const response = await client.call('message', {conversation_id: id, message_id: messageID, offset});
        if (version !== state.selection) return;
        const fragment = response.fragment;
        const size = encoder.encode(fragment.text).length;
        if (bytes + size > budget) break;
        text += fragment.text;
        bytes += size;
        more = fragment.has_more;
        if (more && fragment.next_offset <= offset) {
          throw Object.assign(new Error(t('quickinput.ui.fragment_stalled')), {messageKey: 'quickinput.ui.fragment_stalled'});
        }
        offset = fragment.next_offset;
      }
      windowState.replace(messageID, text, more, start, more ? offset : 0);
      paint();
      if (more) sayKey('quickinput.ui.fragment_window_cap');
      else sayTurn();
    } catch (error) { sayError(error); }
  }

  function copy(text) {
    const payload = {text};
    if (new TextEncoder().encode(text).length > 64 * 1024 || new TextEncoder().encode(JSON.stringify(payload)).length > 120 * 1024) {
      sayKey('quickinput.ui.copy_limit');
      return;
    }
    editor.post('copy', payload);
  }

  return {
    atBottom,
    followsLatest,
    updateConversationName,
    updateExecutionMode,
    relocalizeTurboBadge,
    preserveReading,
    paint,
    expandMessage,
    copy,
  };
}
