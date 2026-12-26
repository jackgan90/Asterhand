import {conversationHeaderState} from './chat-history-view.mjs';
import {t} from './i18n.mjs';

/**
 * Manages chat transcript scrolling, title/mode header rendering, fragment expansion, and copy actions.
 * @param {{
 *   query: (id: string) => HTMLElement | null,
 *   scroll: any,
 *   state: import('../../../types/chat.d.ts').ChatState,
 *   windowState: import('./chat-model.mjs').ChatWindow,
 *   outbox: any,
 *   results: any,
 *   client: any,
 *   editor: import('../../../types/chat.d.ts').ChatEditorAdapter,
 *   titles: any,
 *   render: any,
 *   updateButtons: () => void,
 *   sayKey: (key: string, args?: Record<string, unknown>) => any,
 *   sayError: (err: any, fallbackKey?: string) => any,
 *   sayTurn: (suffixKey?: string) => any,
 * }} deps
 */
export function createChatViewport({
  query, scroll, state, windowState, outbox, results, client, editor,
  titles, render, updateButtons, sayKey, sayError, sayTurn,
}) {
  const atBottom = () => scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight < 48;
  const followsLatest = () => !state.history.readingOlder && atBottom();

  function updateConversationName() {
    const headerName = query('chat-conversation-name');
    if (!headerName) return;
    headerName.removeAttribute?.('data-i18n');
    const selected = state.selection.selected;
    const header = conversationHeaderState({
      selected,
      meta: titles.meta,
      localTitle: selected ? titles.localTitles.get(selected) || '' : '',
      pendingPreview: state.history.pendingPreview,
      inNewDraft: state.draft.inNewDraft,
      ready: state.draft.ready,
    });
    headerName.textContent = header.text;
    if (header.tooltip) headerName.setAttribute?.('title', header.tooltip);
    else headerName.removeAttribute?.('title');
  }

  function updateExecutionMode(mode) {
    if (!mode) return;
    state.submission.executionMode = mode;
    const badge = query('chat-turbo-badge');
    if (badge) badge.hidden = state.submission.executionMode !== 'turbo';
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
    const nodes = /** @type {HTMLElement[]} */ ([...(query('chat-messages')?.children ?? [])]);
    const anchor = nodes.find(node => node.getBoundingClientRect().bottom > edge);
    const offset = anchor ? anchor.getBoundingClientRect().top - edge : 0;
    update();
    const retained = anchor && /** @type {HTMLElement[]} */ ([...(query('chat-messages')?.children ?? [])])
      .find(node => node.dataset.messageId === anchor.dataset.messageId);
    if (retained) scroll.scrollTop += retained.getBoundingClientRect().top - scroll.getBoundingClientRect().top - offset;
    else scroll.scrollTop = top;
  }

  function focusPendingApproval() {
    if (!state.selection.focusApproval) return;
    const cards = /** @type {HTMLElement[]} */ (Array.from(query('chat-messages')?.querySelectorAll?.('[data-approval-id]') ?? []));
    const card = cards.find(el => el.dataset.approvalId === state.selection.focusApproval);
    if (!card) return;
    state.selection.clearFocusApproval();
    card.scrollIntoView({block: 'center'});
    card.focus({preventScroll: true});
  }

  function paint(older = false) {
    if (!state.draft.visible || !state.draft.expanded) return;
    if (state.connection.denied) return;
    preserveReading(() => {
      render(results.merge(outbox.merge(windowState.messages, state.selection.selected), state.history.readingOlder));
    }, older);
    focusPendingApproval();
    updateButtons();
  }

  async function expandMessage(messageID, restart = false) {
    if (!state.draft.ready || state.connection.denied) return;
    const id = state.selection.selected, version = state.selection.epoch;
    const budget = windowState.makeRoom(messageID, 1024 * 1024);
    const encoder = new TextEncoder();
    const start = restart ? 0 : windowState.fragmentNext(messageID);
    let text = '', offset = start, more = true, bytes = 0;
    sayKey('quickinput.ui.reading_full');
    try {
      while (more && state.selection.matchesEpoch(version)) {
        const response = await client.call('message', {conversation_id: id, message_id: messageID, offset});
        if (!state.selection.matchesEpoch(version)) return;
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
