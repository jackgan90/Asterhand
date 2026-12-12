import {localizeMessage, t} from './i18n.mjs';

// The client speaks semantic conversation operations through the sealed bridge.
// No runtime address, credential, cookie, or browser storage is involved.
export function conversationClient(bridge, editor, onEnvelope) {
  const pending = new Map();
  const reads = new Map();
  let target = null;
  const unsubscribe = bridge.subscribe(message => {
    if (message.kind !== 'chat_result' || !message.reply) return;
    const envelope = message.reply;
    const entry = pending.get(message.id);
    const response = envelope.response ?? {};
    if (response.target?.node_id) target = response.target;
    if (!entry?.action.startsWith('image_') && envelope.response?.connection === undefined && !['connect', 'connection', 'activities', 'approve_tool'].includes(entry?.action)) onEnvelope(envelope);
    if (!entry) return;
    pending.delete(message.id);
    clearTimeout(entry.timer);
    if (response.error) {
      const err = response.error;
      const text = localizeMessage(err.message_key, err.message_args, err.message);
      entry.reject(Object.assign(new Error(text), {
        code: err.code,
        messageKey: err.message_key || '',
        messageArgs: err.message_args,
        rawMessage: err.message || '',
        response,
        envelope,
      }));
    } else entry.resolve({...response, envelope});
  });

  function dispatch(action, fields) {
    const priority = ['select','prepare','enqueue','queue','queue_item','cancel','approve_tool'].includes(action);
    if (pending.size >= (priority ? 8 : 4)) return Promise.reject(Object.assign(new Error(t('quickinput.client.busy')), {notDispatched: true, messageKey: 'quickinput.client.busy'}));
    if (action !== 'hello' && !target) return Promise.reject(Object.assign(new Error(t('quickinput.client.connect_first')), {notDispatched: true, messageKey: 'quickinput.client.connect_first'}));
    const id = crypto.randomUUID();
    const request = {action, target: action === 'hello' ? {} : target, ...fields};
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        pending.delete(id);
        reject(Object.assign(new Error(t('quickinput.client.timeout_unknown')), {code: 'unknown', messageKey: 'quickinput.client.timeout_unknown'}));
      }, 100000);
      pending.set(id, {resolve, reject, timer, action});
      editor.post('chat', {id, revision: fields.draft_revision ?? 0, chat: request});
    });
  }

  function call(action, fields = {}) {
    if (!['hello','list','history','message','queue','queue_item'].includes(action)) return dispatch(action, fields);
    const key = JSON.stringify([action, fields]);
    if (!reads.has(key)) reads.set(key, dispatch(action, fields).finally(() => reads.delete(key)));
    return reads.get(key);
  }

  function dispose() {
    unsubscribe();
    for (const entry of pending.values()) { clearTimeout(entry.timer); entry.reject(Object.assign(new Error(t('quickinput.client.closed')), {messageKey: 'quickinput.client.closed'})); }
    pending.clear();
  }
  return {call, dispose};
}
