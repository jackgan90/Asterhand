import {t} from './i18n.mjs';

export const MAX_MESSAGES = 200;
export const MAX_BODY_BYTES = 2 * 1024 * 1024;
const encoder = new TextEncoder();

export const messageText = message => (message.blocks ?? []).filter(block => block.type === 'text').map(block => block.text).join('');
export const bodyBytes = message => encoder.encode(messageText(message)).length +
  (message.blocks ?? []).filter(block => block.type !== 'text').reduce((bytes, block) => bytes + encoder.encode(JSON.stringify(block)).length, 0);

// A finished call can still be ahead of the persisted history for this turn.
const keepLiveTool = (tool, turnID) => tool &&
  (['awaiting_approval','started','queued'].includes(tool.state) || (turnID && tool.turn_id === turnID));

export class ChatWindow {
  constructor() {
    /** @type {import('../../../types/chat.d.ts').ChatMessage[]} */
    this.messages = [];
    this.cursor = '';
    this.next = 0;
    this.hasMore = false;
    this.reservedBytes = 0;
    this.restored = false;
  }
  clear() {
    this.messages = [];
    this.cursor = '';
    this.next = 0;
    this.hasMore = false;
    this.reservedBytes = 0;
    this.restored = false;
  }

  reserve(bytes) {
    const grew = bytes > this.reservedBytes;
    this.reservedBytes = bytes;
    if (grew) this.trim(false);
  }

  snapshot() {
    // Never restore an actionable approval or a live tool from a previous visit.
    const messages = this.messages.filter(m => m.transient !== 'tool').map(message => {
      if (!message.blocks.some(block => block.tool?.approval)) return message;
      const blocks = message.blocks.map(block => {
        if (!block.tool?.approval) return block;
        const {approval, ...tool} = block.tool;
        return {...block, tool};
      });
      return {...message, blocks};
    });
    return {messages, cursor:this.cursor, next:this.next, hasMore:this.hasMore};
  }

  restore(snapshot) {
    this.restored = true;
    this.messages = snapshot.messages;
    this.cursor = snapshot.cursor;
    this.next = snapshot.next;
    this.hasMore = snapshot.hasMore;
  }

  /**
   * @param {any} page
   * @param {boolean} [older=false]
   * @param {import('../../../types/chat.d.ts').ChatTurn | null} [currentTurn=null]
   */
  apply(page, older = false, currentTurn = null) {
    if (page.reset) older = false;
    const transientTools = older ? [] : this.messages.filter(item => item.transient === 'tool');
    const incoming = page.messages ?? [];
    const persisted = older ? [...incoming, ...this.messages.filter(item => !item.transient)] : incoming;
    const seen = new Set();
    const base = persisted.filter(message => !seen.has(message.id) && seen.add(message.id));
    const persistedToolIDs = new Set();
    for (const msg of base) {
      for (const block of msg.blocks ?? []) {
        if (block.type === 'tool' && block.tool?.id) persistedToolIDs.add(block.tool.id);
      }
    }
    const live = !older ? this.messages.find(m => m.transient === true && m.turn_id && m.turn_id === currentTurn?.id) : undefined;
    const retainLive = Boolean(live && (!this.restored || unsettled(currentTurn)) && !base.some(m => m.role === 'assistant' &&
      (m.turn_id === live.turn_id || m.id === currentTurn?.assistant_message_id) && messageText(m).trim()));
    this.restored = false;
    this.messages = [
      ...base,
      ...transientTools.filter(item => {
        const tool = item.blocks?.[0]?.tool;
        return Boolean(tool) && keepLiveTool(tool, currentTurn?.id) && !persistedToolIDs.has(/** @type {import('../../../types/chat.d.ts').ChatActivity} */ (tool).id);
      }),
      ...(retainLive && live ? [live] : []),
    ];
    this.cursor = page.cursor;
    this.next = page.next_offset ?? 0;
    this.hasMore = page.has_more;
    this.trim(older);
  }

  // Merge only new reply attachments. Keep expanded fragments and the cursor
  // belonging to the page that the reader is actually viewing.
  mergeReplyImages(replies) {
    let changed = false;
    for (const reply of replies) {
      const existing = this.messages.find(m => m.id === reply.id);
      if (!existing) {
        this.messages.push(reply);
      } else {
        if (existing.blocks.some(b => b.type === 'image')) continue;
        for (const [i, block] of reply.blocks.entries()) {
          if (block.type === 'image') existing.blocks.splice(i, 0, block);
        }
      }
      changed = true;
    }
    if (changed) this.trim(false);
    return changed;
  }

  live(message) {
    const liveTools = this.messages.filter(item => item.transient === 'tool');
    this.messages = [...this.messages.filter(item => !item.transient), ...liveTools];
    if (message) this.messages.push(message);
    this.trim(false);
  }

  mergeActivities(items = [], activeTurnID = '') {
    let changed = false;
    const byID = new Map();
    for (const act of items) {
      if (act?.id) byID.set(act.id, act);
    }
    const persistedIDs = new Set();
    for (const msg of this.messages) {
      if (msg.transient) continue;
      for (const block of msg.blocks ?? []) {
        if (block.type === 'tool' && block.tool?.id) {
          persistedIDs.add(block.tool.id);
          const next = byID.get(block.tool.id);
          if (next) {
            block.tool = {...block.tool, ...next};
            changed = true;
          }
        }
      }
    }
    const nextMessages = [];
    for (const msg of this.messages) {
      if (msg.transient !== 'tool') {
        nextMessages.push(msg);
        continue;
      }
      const id = msg.blocks?.[0]?.tool?.id;
      if (id && persistedIDs.has(id)) { changed = true; continue; }
      const updated = id ? byID.get(id) : null;
      const curTool = updated ?? msg.blocks?.[0]?.tool;
      if (!keepLiveTool(curTool, activeTurnID)) { changed = true; continue; }
      if (updated) {
        msg.blocks = [{type: 'tool', tool: updated}];
        changed = true;
      }
      nextMessages.push(msg);
    }
    const existingLiveIDs = new Set(nextMessages.filter(m => m.transient === 'tool').map(m => m.blocks?.[0]?.tool?.id).filter(Boolean));
    // A fast tool can finish between polls. Its first observed state may
    // already be terminal, and multiple updates can share one response.
    for (const act of byID.values()) {
      if (persistedIDs.has(act.id) || existingLiveIDs.has(act.id)) continue;
      if (act.state === 'awaiting_approval' || (activeTurnID && act.turn_id === activeTurnID)) {
        const liveTextIdx = nextMessages.findIndex(m => m.transient === true);
        /** @type {import('../../../types/chat.d.ts').ChatMessage} */
        const liveToolMsg = {id: 'live-tool-' + act.id, role: 'assistant', turn_id: act.turn_id, transient: 'tool', blocks: [{type: 'tool', tool: act}]};
        if (liveTextIdx >= 0) nextMessages.splice(liveTextIdx, 0, liveToolMsg);
        else nextMessages.push(liveToolMsg);
        changed = true;
      }
    }
    this.messages = nextMessages;
    this.trim(false);
    return changed;
  }

  replace(id, text, truncated, start = 0, next = 0) {
    const {message, block} = this.findText(id);
    if (message) {
      if (block) Object.assign(block, {text, truncated, fragmentStart: start, fragmentNext: next});
      else {
        message.blocks = [...message.blocks.filter(b=>b.type==='image'||b.type==='file'), {type: 'text', text}]; message.truncated = truncated;
        message.fragmentStart = start; message.fragmentNext = next;
      }
    }
    this.trim(false);
  }

  /**
   * @param {string} id
   * @returns {{message?: import('../../../types/chat.d.ts').ChatMessage, block?: import('../../../types/chat.d.ts').ChatContentBlock}}
   */
  findText(id) {
    for (const message of this.messages) {
      if (message.id === id) return {message};
      const block = message.blocks?.find(item => item.type === 'text' && item.id === id);
      if (block) return {message, block};
    }
    return {};
  }

  fragmentNext(id) { const {message, block} = this.findText(id); return (block ?? message)?.fragmentNext ?? 0; }

  pendingTools() {
    return this.messages.some(message => message.blocks?.some(block => block.type === 'tool' &&
      ['queued', 'started', 'awaiting_approval', 'unknown'].includes(block.tool?.state ?? '')));
  }

  makeRoom(id, requestedBytes) {
    const {message: owner, block} = this.findText(id);
    const replaced = block ? encoder.encode(block.text ?? '').length : owner ? bodyBytes(owner) : 0;
    let others = this.messages.reduce((sum, message) => sum + bodyBytes(message), 0) - replaced;
    while (others > MAX_BODY_BYTES - this.reservedBytes - requestedBytes) {
      const index = this.messages.findIndex(message => message !== owner);
      if (index < 0) break;
      others -= bodyBytes(this.messages[index]);
      this.messages.splice(index, 1);
    }
    return Math.max(0, MAX_BODY_BYTES - this.reservedBytes - others);
  }

  trim(older) {
    let bytes = this.messages.reduce((sum, message) => sum + bodyBytes(message), 0);
    while (this.messages.length > MAX_MESSAGES || bytes > MAX_BODY_BYTES - this.reservedBytes) {
      const removed = older ? this.messages.pop() : this.messages.shift();
      if (!removed) break;
      bytes -= bodyBytes(removed);
    }
  }
}

// Keep each operation's confirmed delivery/terminal state monotonic across replies.
export function newerTurn(current, incoming) {
  if (!current) return incoming ?? null;
  if (!incoming) return current;
  if (current.conversation_id !== incoming.conversation_id) return incoming;
  if (current.updated_at && incoming.updated_at && Date.parse(incoming.updated_at) < Date.parse(current.updated_at)) return current;
  const same = current.operation_id === incoming.operation_id;
  if (same && ['accepted', 'rejected'].includes(current.delivery) && !['accepted', 'rejected'].includes(incoming.delivery)) return current;
  if (same && ['completed', 'cancelled', 'failed', 'interrupted'].includes(current.run) && unsettled(incoming)) return current;
  return incoming;
}

export const awaitingReply = turn => Boolean(turn && (turn.delivery === 'queued' || turn.delivery === 'pending' ||
  turn.delivery === 'accepted' && ['pending', 'running'].includes(turn.run)));

const turnStateKeys = {
  cancelled: 'quickinput.turn.cancelled',
  failed: 'quickinput.turn.failed',
  interrupted: 'quickinput.turn.interrupted',
  unknown: 'quickinput.turn.run_unknown',
};

export function turnStatus(turn, submitting = false) {
  if (submitting) return t('quickinput.turn.replying');
  if (!turn) return t('quickinput.chat_hint');
  if (turn.delivery === 'unknown') return t('quickinput.turn.delivery_unknown');
  if (turn.delivery === 'rejected') return t('quickinput.turn.rejected');
  const state = awaitingReply(turn)
    ? t('quickinput.turn.replying')
    : turn.run === 'completed'
      ? ''
      : t(turnStateKeys[turn.run] ?? 'quickinput.turn.checking');
  return [state, turn.persistence === 'unknown' ? t('quickinput.turn.persistence_unknown') : ''].filter(Boolean).join(' · ');
}

export const unsettled = turn => Boolean(turn && ['pending', 'running', 'unknown'].includes(turn.run));
