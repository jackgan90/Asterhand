import {renderConversationList} from './chat-history-view.mjs';

// The list can be closed while the panel is connecting or fetching a page.
export function createHistoryList({list, button, client, getView, onSelect, setExpanded, isVisible, safely}) {
  let listOffset = 0, lastListState = null;
  let listGeneration = 0, listOpen = false;

  function closeList() {
    listOpen = false;
    listGeneration++;
    list.hidden = true;
    button?.setAttribute?.('aria-expanded', 'false');
  }

  function updateTitle(conversation) {
    if (lastListState?.entries) {
      let updated = false;
      for (const entry of lastListState.entries) {
        if (entry.id !== conversation.id) continue;
        if (conversation.title && entry.title !== conversation.title) {
          entry.title = conversation.title;
          entry.title_source = conversation.title_source || entry.title_source;
          updated = true;
        }
      }
      if (updated && !list.hidden) renderList();
    }
  }

  function renderList() {
    renderConversationList(list, lastListState, {
      ...getView(),
      onSelect,
      onClose: closeList,
      onMore: () => safely(() => showList(true)),
    });
  }

  async function showList(more = false) {
    if (!more) listOpen = true;
    const gen = ++listGeneration;
    setExpanded(true);
    if (!more) listOffset = 0;
    const response = await client.call('list', {offset: listOffset});
    if (gen !== listGeneration || !listOpen || !isVisible()) return;
    const entries = response.conversations ?? [];
    listOffset += entries.length;
    lastListState = {entries, activeConversation: response.active_conversation, hasMore: entries.length === 50};
    renderList();
    list.hidden = false;
    button?.setAttribute?.('aria-expanded', 'true');
  }

  function toggle({expanded, ready, connect}) {
    if (listOpen || (expanded && !list.hidden)) {
      closeList();
      return;
    }
    listOpen = true;
    void safely(() => ready ? showList() : connect().then(() => listOpen && showList()));
  }

  function relocalize() {
    if (!list.hidden && lastListState) renderList();
  }

  return {close: closeList, toggle, relocalize, updateTitle};
}
