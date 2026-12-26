import {MAX_MESSAGES, MAX_BODY_BYTES, bodyBytes, messageText} from './chat-model.mjs';
import {t} from './i18n.mjs';

// Native history may be replaced after a cursor reset. Result IDs and the
// sequence are independent; never inject a synthetic row into the outbox.
export function mergeResults(messages, items, older = false) {
  if (!items.length) return messages;
  const users = new Map();
  for (const message of messages) {
    if (message.role === 'user' && message.turn_id) users.set(message.turn_id, message);
  }
  const merged = [];
  let index = 0;
  for (const item of items) {
    const time = Date.parse(item.created_at);
    while (index < messages.length) {
      const message = messages[index];
      if (Date.parse(message.timestamp) > time || message.transient) break;
      merged.push(message);
      index++;
    }
    const original = users.get(item.turn_id);
    const preview = original && [...messageText(original).replace(/\s+/gu, ' ').trim()].slice(0, 60).join('');
    const reference = preview ? '↪ ' + preview :
      item.turn_id ? t('quickinput.result.ref', {id: item.turn_id.slice(0, 8)}) : '';
    merged.push({
      id: 'result_' + item.id, role: 'result', timestamp: item.created_at,
      blocks: [{type: 'text', text: item.text}], delivery_status: reference,
    });
  }
  merged.push(...messages.slice(index));
  const rows = older ? merged.slice(0, MAX_MESSAGES) : merged.slice(-MAX_MESSAGES);
  let size = rows.reduce((n, item) => n + bodyBytes(item), 0);
  while (rows.length && size > MAX_BODY_BYTES) size -= bodyBytes(older ? rows.pop() : rows.shift());
  return rows;
}

/**
 * @param {any} client
 * @param {() => void} changed
 * @param {() => boolean} [isBusy]
 * @param {(id: string) => void} [conversationChanged]
 * @param {(id: string, version: number, seq: number) => void} [caughtUp]
 */
export function backgroundResults(client, changed, isBusy = () => false, conversationChanged = () => {}, caughtUp = () => {}) {
  let timer, current, initial, expected;
  const clear = () => { clearTimeout(timer); current = initial = expected = undefined; };
  // Detach the in-flight read as well as the timer. Keep only this selection's
  // last contiguous page so showing the window again never replays the stream.
  const pause = () => {
    clearTimeout(timer);
    if (current && !current.paused) current = {...current, paused:true, reading:false};
  };
  function schedule(view, delay) {
    if (current !== view) return;
    clearTimeout(timer);
    timer = setTimeout(() => read(view), delay);
  }
  function activityChanged() {
    if (!current?.paused && current?.idle && isBusy()) {
      current.idle = 0;
      schedule(current, 2000);
    }
  }
  function invalidPage(view) {
    const verify = view.verify;
    view.verify = undefined;
    verify?.();
    schedule(view, 5000);
  }
  async function read(view) {
    if (view !== current || view.paused || view.reading) return;
    view.reading = true;
    const captured = expected;
    try {
      const response = await client.call('results', {conversation_id: view.id, offset: view.after});
      const page = response.results;
      if (current !== view) return;
      if (!page) return invalidPage(view);
      const batch = page.items ?? [];
      if (batch.some((item, i) => item.conversation_id !== view.id || item.sequence !== view.after + i + 1) ||
          page.next !== view.after + batch.length) {
        return invalidPage(view);
      }
      if (batch.length) {
        view.items = view.items.concat(batch).slice(-MAX_MESSAGES);
        view.after = page.next;
        changed();
      }
      // Only follow a changed conversation. Idle polling never asks the model
      // for history, and the result cursor stays independent of foreground turns.
      const revision = page.conversation_version;
      const verify = view.verify;
      view.verify = undefined;
      if (revision) {
        const previous = view.revision;
        view.revision = revision;
        if (!verify && previous && previous !== revision) conversationChanged(view.id);
      }
      // Result-only activity may advance the unread sequence without changing
      // the foreground turn version. Request a new history baseline in that case.
      verify?.(batch.length ? undefined : revision);
      if (!page.has_more && captured && captured === expected) {
        expected = undefined;
        caughtUp(view.id, view.version, captured.seq);
      }
      view.failures = 0;
      view.idle = batch.length || isBusy() ? 0 : Math.min(view.idle + 1, client.remote ? 2 : 4);
      schedule(view, page.has_more && batch.length ? 50 : [2000,2000,5000,10000,30000][view.idle]);
    } catch (error) {
      if (current !== view) return;
      const verify = view.verify;
      view.verify = undefined;
      verify?.();
      if (error.code === 'forbidden') {
        view.items = []; view.after = 0;
        changed();
      }
      // A busy client or disconnection never advances the read cursor.
      schedule(view, Math.min(30000, 5000 * 2 ** Math.min(view.failures++,3)));
    } finally {
      view.reading = false;
      if (current === view && expected && captured !== expected) schedule(view,0);
    }
  }
  return {
    activityChanged,
    snapshot(id, version) {
      if (current?.id === id && current.version === version) return {items:current.items, after:current.after};
    },
    restore(id, version, snapshot) {
      clear();
      current = {id, version, items:snapshot?.items ?? [], after:snapshot?.after ?? 0,
        failures:0, idle:0, paused:true};
    },
    verifyNext(callback) {
      current.verify = callback;
      if (!current.reading) schedule(current, 0);
    },
    confirm(id, version, seq) {
      if (!seq || current?.id !== id || current.version !== version || current.paused) return;
      // A newer assistant message may follow an unseen result. Confirm only
      // after a request started after history has reached the last result page.
      expected = {seq};
      if (!current.reading) schedule(current,0);
    },
    seed(id, revision) {
      if (current?.id === id) current.verify = undefined;
      if (!revision) return;
      if (current?.id === id) current.revision = revision;
      else initial = {id, revision};
    },
    show(id, version, ready = true) {
      // A restored conversation can finish its first history read before
      // connect() publishes the selection. Retain that baseline until show.
      if (!id) { if (current) clear(); return; }
      if (!ready) return;
      if (current?.id === id && current.version === version) {
        if (current.paused) {
          current.paused = false;
          current.idle = current.failures = 0;
          schedule(current, 0);
        } else activityChanged();
        return;
      }
      const revision = initial?.id === id ? initial.revision : undefined;
      clear();
      current = {id, version, revision, after: 0, items: [], failures:0, idle:0};
      schedule(current, 250);
    },
    merge(messages, older) {
      return mergeResults(messages, current?.items ?? [], older);
    },
    clear, pause,
  };
}
