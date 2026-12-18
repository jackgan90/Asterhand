import {normalizePlatformArgs, platformTools} from './platform-normalize.mjs';
import {createHash} from 'node:crypto';
import {allowedTools, callScope, coded, createTracker, errorCode} from './files.mjs';
import {summarizeToolCall} from './tool-display.mjs';
import {conversationKey} from './role.mjs';
import {normalizeWebSearchArgs, normalizeWebFetchArgs, webDigestInput} from './web-normalize.mjs';

function abortError(signal) {
  const reason = signal?.reason;
  if (reason instanceof Error) return Object.assign(reason, {code: 'cancelled'});
  return coded('cancelled', typeof reason === 'string' && reason ? reason : 'Workspace tool call cancelled');
}

function prepareRecordSealItem(client, record, toolName, params) {
  const summary = summarizeToolCall(toolName, params, client.workspace ?? '') || record.summary || '';
  if (summary) record.summary = summary;
  try {
    const scope = callScope(toolName, params, client.relative, client.resolveReadPath);
    const normalize = toolName === 'web_search' ? normalizeWebSearchArgs : toolName === 'web_fetch' ? normalizeWebFetchArgs : null;
    const platform = platformTools.includes(toolName) ? normalizePlatformArgs(toolName, params) : null;
    const digestInput = normalize
      ? webDigestInput(toolName, normalize(params))
      : JSON.stringify([toolName, scope.mediaArgs ?? params, scope.path, scope.targets, scope.new_bytes, scope.progress]);
    const execFp = platform?.digest ?? createHash('sha256').update(digestInput).digest('hex');
    record.executionFingerprint = execFp;
    record.sealItem = {
      id: record.id,
      tool: toolName,
      fingerprint: execFp,
      ...(normalize ? {web_digest: execFp} : {}),
      ...(platform ? {platform_action: platform.action, platform_digest: platform.digest} : {}),
      path: scope.path,
      targets: scope.targets,
      new_bytes: scope.new_bytes,
      progress: scope.progress,
      ...(summary ? {summary} : {}),
    };
  } catch (err) {
    record.localError = err;
    record.sealItem = {
      id: record.id,
      tool: toolName,
      aborted: true,
      reason: errorCode(err),
      ...(summary ? {summary} : {}),
    };
  }
}

async function waitForGrantOrReplay(client, record, signal) {
  for (;;) {
    if (signal?.aborted) throw abortError(signal);
    const acq = await client.request('acquire', {
      id: record.id,
      run: record.run,
      conversation: record.conversation,
      fingerprint: record.executionFingerprint,
      wait_ms: 3500,
    }, 10000);
    if (acq.granted) return null;
    if (acq.terminal) {
      const detail = acq.operation?.detail || acq.operation?.state || 'failed';
      if (acq.operation?.state === 'completed') {
        return {content: [{type: 'text', text: JSON.stringify({replayed: true})}]};
      }
      if (detail === 'conflicting_batch_write') {
        throw coded(
          detail,
          'Workspace conflicting_batch_write: write_file cannot overwrite a path already modified earlier in the same tool batch; combine the edits or read and write in the next turn.',
        );
      }
      throw coded(detail, `Workspace: ${detail}`);
    }
  }
}

async function executeGrantedCall(client, record, signal, executeFn) {
  const tracker = createTracker();
  const bridge = client.createBridge(record.id, tracker);
  let endState = 'completed';
  let endDetail = '';
  let committedPlatform = false;
  try {
    const sealedPath = record.sealItem?.path;
    const readBridge = record.tool === 'read_file' || record.tool === 'list_dir'
      ? client.createReadBridge?.(record.id, tracker, sealedPath)
      : undefined;
    const result = await executeFn({
      id: record.id,
      run: record.run,
      conversation: record.conversation,
      sessionKey: record.sessionKey,
      tracker,
      bridge,
      readBridge,
      sealedPath,
      signal,
    });
    committedPlatform = result?.platformCommitted === true;
    if (committedPlatform) {
      const {platformCommitted, ...output} = result;
      return output;
    }
    if (signal?.aborted) {
      endState = 'cancelled';
      endDetail = 'cancelled';
      throw abortError(signal);
    }
    if (result?.isError) {
      endState = 'failed';
      endDetail = 'native_tool_failed';
    } else if (typeof result?.endDetail === 'string' && result.endDetail) {
      endDetail = result.endDetail;
    }
    return result;
  } catch (err) {
    if (signal?.aborted || err?.code === 'cancelled' || err?.name === 'AbortError') {
      endState = 'cancelled';
      endDetail = 'cancelled';
    } else {
      endState = 'failed';
      endDetail = errorCode(err, 'native_tool_failed');
    }
    throw err;
  } finally {
    tracker.close();
    await tracker.drain();
    const end = {id: record.id, state: endState, detail: endDetail};
    try {
      await client.request('end', end);
    } catch (err) {
      if (!committedPlatform) throw err;
      // A lost journal acknowledgement cannot undo the platform operation.
      if (err?.code === 'busy') await client.request('end', end).catch(() => {});
    }
  }
}

function createBatchQueue(client) {
  const openBatches = new Map();
  let nextBatchSeq = 0;
  const pendingByNative = new Map();
  const recordsByKey = new Map();

  const enqueueNative = (nativeID, record) => {
    const key = record.sessionKey ? `${record.sessionKey}\0${nativeID}` : nativeID;
    const queue = pendingByNative.get(key) ?? [];
    queue.push(record);
    pendingByNative.set(key, queue);
  };
  const dequeueNative = (nativeID, toolName, sessionKey = '') => {
    if (sessionKey) {
      const exactKey = `${sessionKey}\0${nativeID}`;
      const queue = pendingByNative.get(exactKey);
      if (queue?.length) {
        const index = queue.findIndex(item => item.tool === toolName && !item.enteredExecute);
        if (index >= 0) {
          const [record] = queue.splice(index, 1);
          if (!queue.length) pendingByNative.delete(exactKey);
          return record;
        }
      }
      return null;
    }
    // Single-role/unit-test compatibility when runtime sessionKey is omitted.
    for (const [key, queue] of pendingByNative.entries()) {
      if (key !== nativeID && !key.endsWith(`\0${nativeID}`)) continue;
      const index = queue.findIndex(item => item.tool === toolName && !item.enteredExecute);
      if (index < 0) continue;
      const [record] = queue.splice(index, 1);
      if (!queue.length) pendingByNative.delete(key);
      return record;
    }
    return null;
  };
  const sealBatch = batchState => {
    if (batchState.sealPromise) return batchState.sealPromise;
    if (openBatches.get(batchState.run) === batchState) openBatches.delete(batchState.run);
    const items = batchState.records.map(r => r.sealItem ?? {
      id: r.id,
      tool: r.tool,
      aborted: true,
      reason: 'cancelled',
      ...(r.summary ? {summary: r.summary} : {}),
    });
    batchState.sealPromise = client.request('seal', {
      batch: batchState.id,
      run: batchState.run,
      conversation: batchState.conversation,
      items,
    });
    return batchState.sealPromise;
  };
  const maybeSeal = batchState => {
    if (batchState.sealPromise) return batchState.sealPromise;
    if (batchState.records.length > 0 && batchState.records.every(item => item.arrived)) return sealBatch(batchState);
    if (batchState.executionStarted && !batchState.fallbackScheduled) {
      batchState.fallbackScheduled = true;
      setImmediate(() => {
        if (!batchState.sealPromise) void sealBatch(batchState).catch(() => {});
      });
    }
    return null;
  };
  const ensureBatch = (run, conversation) => {
    let batchState = openBatches.get(run);
    if (!batchState) {
      const next = ++nextBatchSeq;
      batchState = {
        id: createHash('sha256').update(`${run}:batch:${next}`).digest('hex'),
        run,
        conversation,
        records: [],
        sealPromise: null,
        executionStarted: false,
        fallbackScheduled: false,
      };
      openBatches.set(run, batchState);
    }
    return batchState;
  };
  return {openBatches, recordsByKey, enqueueNative, dequeueNative, sealBatch, maybeSeal, ensureBatch};
}

export function createBatchCoordinator(client, options = {}) {
  const q = createBatchQueue(client);
  const recordKeyPrefix = options.gatewayEpoch && options.agentId ? `${options.gatewayEpoch}:${options.agentId}:` : '';
  const recordKeyFor = (run, nativeID) => `${recordKeyPrefix}${run}:${nativeID}`;

  async function beforeToolCall(event, context) {
    const run = context.runId ?? event.runId;
    const nativeID = context.toolCallId ?? event.toolCallId;
    const conversation = conversationKey(context.sessionKey);
    if (!allowedTools.includes(event.toolName) || !run || !nativeID || !conversation) {
      return {block: true, blockReason: 'Workspace tool is not authorized'};
    }
    if (context.abortSignal?.aborted) return {block: true, blockReason: 'Workspace check failed: cancelled'};
    const batchState = q.ensureBatch(run, conversation);
    // Keep operation ID aligned with chatbridge/timeline.mjs (`sha256(run:nativeID)`) so
    // persisted history enrichment and UI live-to-history deduplication stay restart-stable;
    // multi-role and epoch isolation are enforced by the bridge envelope and per-role services.
    const id = createHash('sha256').update(`${run}:${nativeID}`).digest('hex');
    const recordKey = recordKeyFor(run, nativeID);
    const inputFingerprint = createHash('sha256').update(JSON.stringify([event.toolName, event.params])).digest('hex');
    const summary = summarizeToolCall(event.toolName, event.params, client.workspace ?? '');
    const record = {
      id, run, conversation, sessionKey: context.sessionKey, nativeID, tool: event.toolName,
      batch: batchState, order: batchState.records.length, inputFingerprint, executionFingerprint: '',
      summary, enteredExecute: false, arrived: false, sealItem: null, localError: null,
    };
    batchState.records.push(record);
    q.recordsByKey.set(recordKey, record);
    q.enqueueNative(nativeID, record);
    try {
      await client.request('register', {
        id, batch: batchState.id, order: record.order, run, conversation, tool: event.toolName,
        input_fingerprint: inputFingerprint, ...(summary ? {summary} : {}),
      });
      return undefined;
    } catch (error) {
      const idx = batchState.records.indexOf(record);
      if (idx >= 0) batchState.records.splice(idx, 1);
      q.recordsByKey.delete(recordKey);
      q.dequeueNative(nativeID, event.toolName, context.sessionKey);
      if (!batchState.records.length && q.openBatches.get(run) === batchState) q.openBatches.delete(run);
      return {block: true, blockReason: `Workspace check failed: ${errorCode(error)}`};
    }
  }

  function afterToolCall(event, context) {
    const run = context.runId ?? event.runId;
    const nativeID = context.toolCallId ?? event.toolCallId;
    if (!run || !nativeID) return;
    const recordKey = recordKeyFor(run, nativeID);
    const record = q.recordsByKey.get(recordKey);
    q.recordsByKey.delete(recordKey);
    if (!record || record.enteredExecute) return;
    q.dequeueNative(nativeID, record.tool, record.sessionKey);
    record.arrived = true;
    record.sealItem = {
      id: record.id,
      tool: record.tool,
      aborted: true,
      reason: event.error ? 'hook_blocked' : 'cancelled',
      ...(record.summary ? {summary: record.summary} : {}),
    };
    void q.maybeSeal(record.batch)?.catch(() => {});
  }

  async function runTool(toolName, nativeID, params, signal, executeFn, runtimeCtx) {
    const record = q.dequeueNative(nativeID, toolName, runtimeCtx?.sessionKey ?? '');
    if (!record) throw coded('not_authorized', 'Missing authorized workspace tool registration');
    q.recordsByKey.delete(recordKeyFor(record.run, record.nativeID));
    record.enteredExecute = true;
    record.arrived = true;
    record.batch.executionStarted = true;
    if (q.openBatches.get(record.run) === record.batch) q.openBatches.delete(record.run);
    prepareRecordSealItem(client, record, toolName, params);
    q.maybeSeal(record.batch);
    if (!record.batch.sealPromise) {
      await new Promise(resolve => setImmediate(resolve));
      await q.sealBatch(record.batch);
    } else {
      await record.batch.sealPromise;
    }
    if (record.localError) throw record.localError;
    if (signal?.aborted) {
      await client.request('cancel', {id: record.id, detail: 'cancelled'}).catch(() => {});
      throw abortError(signal);
    }
    const onAbort = () => void client.request('cancel', {id: record.id, detail: 'cancelled'}).catch(() => {});
    signal?.addEventListener('abort', onAbort, {once: true});
    try {
      const replayed = await waitForGrantOrReplay(client, record, signal);
      if (replayed) return replayed;
      return await executeGrantedCall(client, record, signal, executeFn);
    } finally {
      signal?.removeEventListener('abort', onAbort);
    }
  }

  function forContext(runtimeCtx) {
    return {
      beforeToolCall,
      afterToolCall,
      runTool: (toolName, nativeID, params, signal, executeFn) =>
        runTool(toolName, nativeID, params, signal, executeFn, runtimeCtx),
    };
  }

  return {beforeToolCall, afterToolCall, runTool, forContext};
}
