import {localizeMessage, t} from './i18n.mjs';

// Only an explicit refusal for lack of capacity is safe to retry. Other busy
// errors (notably an ambiguous send receipt) keep their original handling.
export function capacityError(error) {
  const key = error?.messageKey || error?.message_key;
  return key === 'quickinput.client.busy' || key === 'err.quickinput.chat_busy_retry';
}

const topicReads = new Set(['select','history','message']);
const directoryReads = new Set(['directory','inbox']);
const retryableReads = new Set(['hello','peer_hello','remember_role','probe_target','list','queue','queue_item',...topicReads]);
const switched = () => Object.assign(new Error(t('quickinput.client.closed')), {code:'switched'});

// An unsent attachment stays on this device even when addressed to a peer.
export function isDraftPreview(action, fields) {
  return action === 'image_read' && !fields.conversation_id && fields.transfer?.variant === 'preview';
}

/**
 * @param {AbortSignal} signal
 * @param {number} delay
 * @returns {Promise<void>}
 */
function waitForCapacity(signal, delay) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      signal.removeEventListener('abort', stop);
      resolve();
    }, delay);
    function stop() {
      clearTimeout(timer);
      reject(switched());
    }
    signal.addEventListener('abort', stop, {once:true});
  });
}

async function readWithRetry(send, signal) {
  let delay = 200;
  for (;;) {
    try { return await send(); }
    catch (error) {
      if (!capacityError(error)) throw error;
      if (signal.aborted) throw switched();
      await waitForCapacity(signal, delay);
      if (signal.aborted) throw switched();
      delay = Math.min(3000, delay * 2);
    }
  }
}

// The client speaks semantic conversation operations through the sealed bridge.
// No runtime address, credential, cookie, or browser storage is involved.
export function conversationClient(bridge, editor, onEnvelope, onReceipt, onDenied) {
  const pending = new Map();
  const reads = new Map();
  let target = null, local = '', generation = 0, rememberNext = false;
  let topic = new AbortController(), session = new AbortController();
  // A permission change can arrive on a different request while an earlier
  // page is still travelling. Keep its capacity charged until the host replies.
  function invalidateDirectory(address, error = switched()) {
    for (const [key, {directory}] of reads) {
      if (!directory || (address && !matches(directory.target, address))) continue;
      directory.invalid = error;
      reads.delete(key);
    }
  }
  function matches(target, address) {
    // An inbox spans every role on the node.
    return target.node_id === address.node_id &&
      (!target.role_id || !address.role_id || target.role_id === address.role_id);
  }
  const unsubscribe = bridge.subscribe(message => {
    if (message.kind !== 'chat_result' || !message.reply) return;
    const envelope = message.reply;
    const entry = pending.get(message.id);
    const response = envelope.response ?? {};
    // An invalidated read is stale even after A → B → A. Native receipts
    // survive a cancelled view and are reconciled by operation ID on return.
    if (!entry) return;
    if (entry.directory?.invalid) {
      pending.delete(message.id);
      clearTimeout(entry.timer);
      entry.reject(entry.directory.invalid);
      return;
    }
    if (entry.action === 'hello' && response.target?.node_id) {
      const first = !local;
      local = response.target.node_id;
      target = response.target;
      const restoredNode = envelope.selected_node_id || envelope.pending?.node_id || local;
      const hasExplicitRestore = Boolean(envelope.selected_node_id || envelope.selected_role_id || envelope.selected || envelope.pending);
      const localActiveRoles = response.nodes?.find(n => n.node_id === local)?.roles ?? [];
      const prefRole = response.last_local_role_id && localActiveRoles.some(r => r.role_id === response.last_local_role_id)
        ? response.last_local_role_id : '';
      const restoredRole = envelope.selected_role_id || envelope.pending?.role_id || (!hasExplicitRestore && prefRole) || 'default';
      if (first && (restoredNode !== local || restoredRole !== (target.role_id || 'default'))) {
        // The host was rebuilt with a peer/role draft, or opens blank with last_local_role_id.
        pending.delete(message.id);
        clearTimeout(entry.timer);
        choose(restoredNode, restoredRole);
        entry.resolve({
          restoreTarget: true,
          nodes: response.nodes,
          history_targets: response.history_targets,
          last_local_role_id: response.last_local_role_id,
          role_sync_alerts: response.role_sync_alerts,
        });
        return;
      }
    }
    if (entry.action === 'probe_target') {
      pending.delete(message.id);
      clearTimeout(entry.timer);
      if (response.error) {
        const err = response.error;
        entry.reject(Object.assign(new Error(localizeMessage(err.message_key, err.message_args, err.message)), {
          code: err.code, messageKey: err.message_key || '', messageArgs: err.message_args, rawMessage: err.message || '',
        }));
      } else {
        entry.resolve({
          target: response.target,
          role_archived: Boolean(response.role_archived),
          can_send: response.can_send !== false,
          probeTarget: true,
        });
      }
      return;
    }
    if (entry.action === 'remember_role') {
      pending.delete(message.id);
      clearTimeout(entry.timer);
      if (response.error) {
        const err = response.error;
        entry.reject(Object.assign(new Error(localizeMessage(err.message_key, err.message_args, err.message)), {
          code: err.code, messageKey: err.message_key || '', messageArgs: err.message_args, rawMessage: err.message || '',
        }));
      } else entry.resolve({last_local_role_id: response.last_local_role_id || ''});
      return;
    }
    if (entry.action === 'nodes' && !response.error) {
      pending.delete(message.id);
      clearTimeout(entry.timer);
      entry.resolve({
        nodes: response.nodes ?? [],
        history_targets: response.history_targets ?? [],
        last_local_role_id: response.last_local_role_id || '',
        role_sync_alerts: response.role_sync_alerts ?? [],
        localDirectory: true,
      });
      return;
    }
    // A status poll may carry an acknowledgement, but its partial response
    // must not replace the foreground turn or connection state.
    if (!capacityError(response.error) && !['directory', 'pending_approvals', 'approval_details', 'inbox', 'mark_read'].includes(entry.action)) {
      if (envelope.clear_image_ids?.length || envelope.clear_sequence !== undefined) onReceipt?.(envelope);
      const media = entry.action.startsWith('image_') || entry.action.startsWith('file_');
      if (!media && response.connection === undefined && !['connect', 'connection', 'activities', 'approve_tool', 'results'].includes(entry.action)) onEnvelope(envelope);
    }
    pending.delete(message.id);
    clearTimeout(entry.timer);
    if (response.error) {
      const err = response.error;
      const text = localizeMessage(err.message_key, err.message_args, err.message);
      if (['forbidden','not_found'].includes(err.code) && entry.target?.node_id !== local &&
          ['peer_hello','list','directory','inbox','select','history','results'].includes(entry.action)) {
        // Chat permission spans all roles. A single inaccessible topic can
        // also return chat_denied, so only widen a refusal without a topic.
        const nodeDenied = !entry.conversation && err.code === 'forbidden' && err.message_key === 'err.peer.chat_denied';
        const address = nodeDenied ? {node_id:entry.target.node_id} : entry.target;
        invalidateDirectory(address, entry.conversation ? switched() : Object.assign(new Error(text), {code:err.code}));
        onDenied?.(address, entry.conversation, err);
      }
      entry.reject(Object.assign(new Error(text), {
        code: err.code,
        messageKey: err.message_key || '',
        messageArgs: err.message_args,
        rawMessage: err.message || '',
        response,
        envelope,
      }));
    } else entry.resolve({...response, envelope, ...(entry.directory?.changed ? {refreshAfter:true} : {})});
  });

  function dispatch(action, fields, directory) {
    const priority = ['nodes','peer_hello','remember_role','probe_target','list','directory','select','prepare','enqueue','queue','queue_item','cancel','approve_tool'].includes(action);
    const draftPreview = isDraftPreview(action, fields);
    // Derive both counts from pending so timeout, target switch and disposal
    // release the reservation through the same paths as an ordinary reply.
    const previewActive = [...pending.values()].some(entry => entry.draftPreview);
    const shared = pending.size - Number(previewActive);
    if (draftPreview ? previewActive : shared >= (priority ? 8 : 4)) {
      return Promise.reject(Object.assign(new Error(t('quickinput.client.busy')), {notDispatched: true, messageKey: 'quickinput.client.busy'}));
    }
    if (action !== 'hello' && !target) return Promise.reject(Object.assign(new Error(t('quickinput.client.connect_first')), {notDispatched: true, messageKey: 'quickinput.client.connect_first'}));
    const id = crypto.randomUUID();
    const request = action === 'nodes' ? {action:'hello', target:{}} :
      action === 'remember_role' ? {action:'peer_hello', target:{node_id: local, role_id: fields.role_id || 'default'}, remember_role: true} :
      action === 'probe_target' ? {action:'peer_hello', target: fields.target || target} :
      {action: action === 'directory' ? 'list' : action, target: action === 'hello' ? {} : target, ...fields};
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        pending.delete(id);
        reject(Object.assign(new Error(t('quickinput.client.timeout_unknown')), {code: 'unknown', messageKey: 'quickinput.client.timeout_unknown'}));
      // wire.ChatTimeout plus five seconds for the host to return the receipt.
      }, action === 'enqueue' && fields.image_ids?.length ? 65000 + Math.min(4, fields.image_ids.length) * 90000 : 100000);
      pending.set(id, {resolve, reject, timer, action, draftPreview, directory, target:request.target, conversation:request.conversation_id});
      editor.post('chat', {id, revision: fields.draft_revision ?? 0, chat: request});
    });
  }

  function call(action, fields = {}) {
    // After a choice, handshakes always name the destination. This also
    // distinguishes switching back to this node from a directory refresh.
    if (action === 'hello' && generation) {
      action = 'peer_hello';
      if (rememberNext) {
        fields = {...fields, remember_role: true};
        rememberNext = false;
      }
    }
    const directory = directoryReads.has(action) ? {action, target:fields.target || target} : undefined;
    const send = () => dispatch(action, fields, directory);
    const signal = (topicReads.has(action) ? topic : session).signal;
    const run = () => retryableReads.has(action) ? readWithRetry(send, signal) : send();
    if (!['hello','nodes','peer_hello','probe_target','list','history','message','queue','queue_item','directory','pending_approvals','approval_details','inbox'].includes(action)) return run();
    // Visibility changes replace the session signal, but the host is still
    // fetching the same directory page or inbox. Each view checks its own age.
    const scope = directory ? undefined : signal;
    const key = JSON.stringify([generation, action, fields]);
    const previous = reads.get(key);
    if (previous && previous.scope === scope) return previous.promise;
    const promise = run().finally(() => {
      if (reads.get(key)?.promise === promise) reads.delete(key);
    });
    reads.set(key, {promise,scope,directory});
    return promise;
  }

  function leaveTopic() {
    topic.abort();
    topic = new AbortController();
    for (const [id, entry] of pending) {
      if (!topicReads.has(entry.action)) continue;
      pending.delete(id);
      clearTimeout(entry.timer);
      entry.reject(switched());
    }
  }
  function pause() {
    topic.abort();
    session.abort();
  }
  function resume() {
    if (topic.signal.aborted) topic = new AbortController();
    if (session.signal.aborted) session = new AbortController();
  }
  function dispose() {
    pause();
    unsubscribe();
    for (const entry of pending.values()) { clearTimeout(entry.timer); entry.reject(Object.assign(new Error(t('quickinput.client.closed')), {messageKey: 'quickinput.client.closed'})); }
    pending.clear();
  }
  function choose(node, role = 'default', remember = false) {
    if (!local || !node) return;
    if (node === target?.node_id && role === (target.role_id || 'default')) {
      if (remember && node === local) { rememberNext = true; if (!generation) generation++; }
      return;
    }
    generation++;
    rememberNext = Boolean(remember && node === local);
    pause();
    resume();
    for (const entry of pending.values()) {
      clearTimeout(entry.timer);
      entry.reject(switched());
    }
    pending.clear();
    reads.clear();
    target = {node_id:node, role_id:role};
  }
  return {call, dispose, choose, leaveTopic, pause, resume, get generation(){return generation;},
    rememberLocalRole(role = 'default') {
      if (!local) return Promise.resolve();
      return call('remember_role', {role_id: role || 'default'}).catch(() => {});
    },
    probeTarget() {
      if (!local || !target) return Promise.resolve(null);
      return call('probe_target', {target}).catch(() => null);
    },
    invalidateDirectory,
    markDirectoryChanged(address) {
      for (const {directory} of reads.values()) {
        if (directory?.action === 'directory' && (!address || matches(directory.target, address))) directory.changed = true;
      }
    },
    listFor(address, offset, relation, membership) {
      return call('directory', {target:address, offset, ...(relation ? {relation_node_id:relation} : {}),
        ...(membership ? {membership} : {})});
    },
    pendingApprovals: () => call('pending_approvals', {target:{node_id:local, role_id:''}}),
    inbox: async address => (await call('inbox', {target:address})).inbox ?? {unread_count:0},
    markRead: (address,id,seq) => call('mark_read', {target:address, conversation_id:id, activity_seq:seq}),
    get local(){return local;}, get role(){return target?.role_id || 'default';},
    get node(){return target?.node_id;}, get remote(){return !!local && local !== target?.node_id;}};
}
