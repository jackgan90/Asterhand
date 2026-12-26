import {createHash} from 'node:crypto';
import {failure} from './gateway.mjs';
import {fileBody, nativeTurn} from './files.mjs';
import {combineDisplayRows, contentSections, textSegmentID, toolBlock, toolResults} from './timeline.mjs';

export const HISTORY_MAX_CHARS = 1000;
export const FULL_MESSAGE_MAX_CHARS = 8000000;
const encoder = new TextEncoder();
const decoder = new TextDecoder('utf-8', {fatal: true});
export const textOf = message => typeof message?.content === 'string' ? message.content :
  (Array.isArray(message?.content) ? message.content : []).filter(block => block.type === 'text').map(block => block.text ?? '').join('');
// Account for Go's HTML-safe JSON encoding as well as UTF-8 and JSON escapes.
const byteSize = value => encoder.encode(JSON.stringify(value).replace(/[<>&\u2028\u2029]/g,
  character => '\\u' + character.charCodeAt(0).toString(16).padStart(4, '0'))).length;

export function textPrefix(text, maxBytes) {
  const bytes = encoder.encode(text);
  let end = Math.min(maxBytes, bytes.length);
  while (end < bytes.length && end > 0 && (bytes[end] & 0xc0) === 0x80) end--;
  return decoder.decode(bytes.subarray(0, end));
}

// OpenClaw display-cap covers every content field, including hidden reasoning.
// In the locked runtime, truncated visible fields have a suffix beyond maxChars;
// segment commentary instead shares one budget across text blocks.
export function visibleBodyState(native, maxChars) {
  if (!native?.__openclaw?.truncated) return 'complete';
  if (native.__openclaw.reason !== 'display-cap') return 'truncated';
  const texts = typeof native.content === 'string' ? [native.content] :
    (native.content ?? []).filter(block => block?.type === 'text').map(block => block.text ?? '');
  const segment = native.openclawStreamFallback?.source === 'segment';
  let remaining = maxChars;
  for (const text of texts) {
    const limit = segment ? remaining : maxChars;
    if (text.length > limit) return 'truncated';
    if (segment) remaining -= text.length + 1;
  }
  // A segment may omit a whole later block after exhausting the shared budget.
  return segment && remaining <= 0 ? 'ambiguous' : 'complete';
}

export async function visibleHistory(history, readMessage) {
  const source = [...(history.messages ?? [])];
  const first = source[0];
  if (first?.role === 'assistant' && first.__openclaw?.id && contentSections(first).some(section => section.type === 'tool')) {
    // A native limit may start between a commentary row and its tool row even
    // though both share a transcript ID. Recover that one boundary message.
    const complete = await readMessage(first.__openclaw.id, HISTORY_MAX_CHARS);
    if (!complete || complete.__openclaw?.id !== first.__openclaw.id) {
      throw failure('unavailable', 'err.chatbridge.runtime_unavailable', 'Session history is temporarily unavailable.');
    }
    let count = 1;
    while (source[count]?.__openclaw?.id === first.__openclaw.id) count++;
    source.splice(0, count, complete);
  }
  const messages = [];
  for (const native of source) {
    let state = visibleBodyState(native, HISTORY_MAX_CHARS);
    if (state === 'ambiguous') {
      try {
        // Segment budgets also consume a separator per text block. Require the
        // probe itself to prove completeness, even when visible text is equal.
        const probeLimit = HISTORY_MAX_CHARS + 2;
        const probe = await readMessage(native.__openclaw.id, probeLimit);
        state = probe && textOf(probe) === textOf(native) && visibleBodyState(probe, probeLimit) === 'complete' ? 'complete' : 'truncated';
      } catch { state = 'truncated'; }
    }
    messages.push({...native, __openclaw: {...native.__openclaw, truncated: state !== 'complete'}});
  }
  return {...history, messages: combineDisplayRows(messages)};
}

export function visibleMessage(native, budget = 8192, results = new Map()) {
  if (!['user', 'assistant'].includes(native?.role) || !native.__openclaw?.id) return null;
  const body = textOf(native);
  const files = fileBody(native, body);
  const original = files ?? body;
  let text = textPrefix(original, Math.max(0, budget - 256));
  const message = {id: native.__openclaw.id, role: native.role, blocks: [{type: 'text', text}],
    truncated: native.__openclaw.truncated === true || text.length < original.length};
  const turn = nativeTurn(native);
  if (turn) message.turn_id = turn;
  if (native.timestamp != null) {
    const date = new Date(native.timestamp);
    if (Number.isFinite(date.getTime())) message.timestamp = date.toISOString();
  }
  const sections = contentSections(native);
  if (native.role === 'user') {
    const media = native.__openclaw.media;
    if (message.truncated && (Array.isArray(media) || files !== null)) message.blocks[0].truncated = true;
    if (files !== null) message.blocks.unshift({type: 'file'});
    if (Array.isArray(media)) {
      const images = media.filter(v => v?.kind === 'image').slice(0,4);
      if (images.length) message.blocks.unshift(...images.map(() => ({type: 'image'})));
    }
  }
  if (native.role === 'assistant' && sections.some(section => section.type === 'tool' || section.type === 'image')) {
    message.blocks = sections.flatMap(section => section.type === 'tool' ? [toolBlock(section, turn, results)] :
      section.type === 'image' ? [section.image ? {type: 'image', image: section.image} : {type: 'image'}] :
      section.text.trim() ? [{type: 'text', id: textSegmentID(message.id, section.index), text: section.text,
        truncated: native.__openclaw.truncated === true}] : []);
    delete message.truncated;
    return message;
  }
  if (!original.trim() && !(files !== null && message.truncated)) {
    if (message.blocks.length === 1) return null;
    message.blocks.pop();
    return message;
  }
  while (byteSize(message) > budget && text.length) {
    text = textPrefix(text, Math.max(0, Math.floor(encoder.encode(text).length * 0.75)));
    message.blocks.at(-1).text = text;
    message.truncated = true;
  }
  return message;
}

export function historyCursor(history) {
  return createHash('sha256').update(JSON.stringify([history.sessionId, history.deltaCursor ?? null,
    history.sessionInfo?.lifecycleRevision ?? null, history.sessionInfo?.activeLeafEntryId ?? null,
    history.messages ?? []])).digest('hex');
}

export function historyPage(history, cursor = historyCursor(history)) {
  const native = combineDisplayRows(history.messages ?? []);
  const messages = [];
  const results = toolResults(history);
  const budget = 54 * 1024;
  for (let index = 0; index < native.length; index++) {
    const message = visibleMessage(native[index], 24 * 1024, results);
    if (message) messages.push(message);
  }
  let size = byteSize(messages);
  while (size > budget) {
    let reduced = false;
    const largest = Math.max(0, ...messages.flatMap(message => message.blocks.filter(block => block.type === 'text').map(block => encoder.encode(block.text).length)));
    for (const message of messages) {
      for (const block of message.blocks) {
        if (block.type !== 'text' || !block.text.length) continue;
        if (encoder.encode(block.text).length < largest * .75) continue;
        block.text = textPrefix(block.text, Math.floor(encoder.encode(block.text).length * .75));
        if (block.id) block.truncated = true; else message.truncated = true;
        reduced = true;
      }
    }
    if (!reduced) {
      for (const message of messages) {
        for (const block of message.blocks) {
          if (block.type === 'tool' && block.tool?.summary) {
            delete block.tool.summary;
            reduced = true;
          }
        }
      }
    }
    if (!reduced) throw failure('unavailable', 'err.chatbridge.page_oversized', 'Conversation result exceeds pagination limit.');
    size = byteSize(messages);
  }
  return {messages, cursor, next_offset: history.nextOffset ?? 0, has_more: history.hasMore === true,
    reset: history.windowReset === true};
}

export function messageFragment(native, id, offset) {
  return fragmentBytes(messageBytes(native), id, offset);
}

export const messageBytes = native => {
  const text = textOf(native);
  return encoder.encode(fileBody(native, text) ?? text);
};

export function fragmentBytes(bytes, id, offset) {
  if (!Number.isInteger(offset) || offset < 0 || offset > bytes.length || offset < bytes.length && (bytes[offset] & 0xc0) === 0x80) {
    throw failure('invalid_request', 'err.chatbridge.invalid_fragment_offset', 'Invalid message fragment offset.');
  }
  let end = Math.min(bytes.length, offset + 8192);
  while (end < bytes.length && end > offset && (bytes[end] & 0xc0) === 0x80) end--;
  return {message_id: id, text: decoder.decode(bytes.subarray(offset, end)), offset, next_offset: end, has_more: end < bytes.length};
}

// Stream snapshots replace each other; no token queue grows while the UI is
// hidden. Active runs (one per session) are never evicted while in flight;
// settled runs are evicted first to keep total retained runs bounded at 16
// (or active.size when more than 16 distinct sessions run concurrently).
export class StreamState {
  constructor() {
    this.active = new Map();          // `${session}\0${runId}` -> run
    this.activeBySession = new Map(); // session -> `${session}\0${runId}`
    this.settled = new Map();         // `${session}\0${runId}` -> run (LRU)
  }

  get runs() {
    return new Map([...this.settled, ...this.active]);
  }

  _key(runId, sessionKey) {
    return `${sessionKey}\0${runId}`;
  }

  _settleKey(key, run) {
    this.active.delete(key);
    if (this.activeBySession.get(run.session) === key) {
      this.activeBySession.delete(run.session);
    }
    if (this.settled.has(key)) this.settled.delete(key);
    this.settled.set(key, run);
    this._trimSettled();
  }

  _trimSettled() {
    const maxSettled = Math.max(0, 16 - this.active.size);
    while (this.settled.size > maxSettled) {
      this.settled.delete(this.settled.keys().next().value);
    }
  }

  event(frame) {
    const event = frame.payload;
    if (frame.event !== 'chat' || !event?.runId || !event.sessionKey) return;
    const key = this._key(event.runId, event.sessionKey);
    let run = this.active.get(key) ?? this.settled.get(key);
    if (!run) {
      const prevKey = this.activeBySession.get(event.sessionKey);
      if (prevKey && prevKey !== key) {
        const prevRun = this.active.get(prevKey);
        if (prevRun) this._settleKey(prevKey, prevRun);
      }
      run = {seq: -1, text: '', session: event.sessionKey, truncated: false};
      this.active.set(key, run);
      this.activeBySession.set(event.sessionKey, key);
      this._trimSettled();
    }
    if (event.seq <= run.seq) return;
    run.seq = event.seq;
    if (event.state === 'delta') {
      const text = typeof event.deltaText === 'string' ? run.text + event.deltaText : textOf(event.message);
      if (!run.truncated) {
        run.text = textPrefix(text, 8192);
        run.truncated = run.text.length < text.length;
      }
    }
    if (['final', 'error', 'aborted'].includes(event.state)) {
      run.terminal = event.state;
      this._settleKey(key, run);
    }
  }

  get(run, session) {
    const key = this._key(run, session);
    const value = this.active.get(key) ?? this.settled.get(key);
    return value?.session === session ? value : null;
  }
}

function forRun(items, runID) {
  return items?.find(item => (item.runId ?? item.idempotencyKey) === runID);
}

// Durable input custody may precede the visible transcript row. Submit and
// Observe must use the same run identity evidence, never the acknowledgement's
// started status or matching text alone.
export function inputReceipt(history, runID) {
  const messages = history.messages ?? [];
  const user = messages.find(message => message.role === 'user' &&
    (message.idempotencyKey === runID + ':user' || message.__openclaw?.idempotencyKey === runID + ':user'));
  const receipt = forRun(history.inputReceipts, runID);
  return {accepted: Boolean(user || receipt), user_message: user?.__openclaw?.id ?? ''};
}

// OpenClaw keeps cancelled and interrupted inputs in the pending page. Its
// total spans the session. The targeted receipt also covers rows off that page.
function inputDisposition(history, runID) {
  const receipt = forRun(history.inputReceipts, runID);
  if (receipt?.state === 'consumed') return 'consumed';
  if (receipt?.cancelled === true) return 'cancelled';
  const row = forRun(history.pendingInputs?.items, runID);
  return row?.state ?? receipt?.state;
}

export function observation(history, runID, startedAt, processStarted, stream) {
  const messages = history.messages ?? [];
  const assistant = messages.findLast(message => message.role === 'assistant' && message.__openclaw?.runId === runID);
  const info = history.sessionInfo ?? {};
  const input = inputDisposition(history, runID);
  const active = info.hasActiveRun === true || (info.activeRunIds ?? []).includes(runID) ||
    input === 'queued' || input === 'pending';
  const terminal = stream?.terminal;
  const cancelled = input === 'cancelled' || terminal === 'aborted' || assistant?.stopReason === 'aborted' ||
    (info.lastRunId === runID && (info.abortedLastRun || info.status === 'cancelled'));
  const nativeTerminal = info.lastRunId === runID && ['completed', 'done', 'error', 'failed', 'killed', 'cancelled'].includes(info.status);
  const finalAssistant = assistant && ['stop', 'endTurn', 'aborted', 'error'].includes(assistant.stopReason);
  const stopped = !active && info.hasActiveRun === false && (cancelled || input === 'interrupted' ||
    Boolean(terminal) || finalAssistant || nativeTerminal || startedAt < processStarted);
  let run = active ? 'running' : 'unknown';
  if (stopped) {
    if (cancelled) run = 'cancelled';
    else if (terminal === 'error' || assistant?.stopReason === 'error') run = 'failed';
    else if (assistant && (finalAssistant || terminal === 'final' || nativeTerminal)) run = 'completed';
    else run = 'interrupted';
  }
  const live = stream?.text && !assistant ? {
    id: 'live-' + runID, role: 'assistant', turn_id: runID, blocks: [{type: 'text', text: stream.text}],
    transient: true, truncated: stream.truncated,
  } : null;
  // Only final visible text belongs in the directory. Never include tool
  // arguments, reasoning, streams, command output or metadata in the snippet.
  const preview = run === 'completed' ? textOf(assistant).slice(0, 256) : '';
  return {...inputReceipt(history, runID), ...(preview ? {preview} : {}),
    assistant_message: assistant?.__openclaw?.id ?? '', stopped, run, saved: Boolean(assistant), live};
}

export {byteSize};
