import test from 'node:test';
import assert from 'node:assert/strict';
import {fileClient, createTracker, callScope, normalizeReadFileArgs, toolsForTurn} from '../internal/executor/workspaceplugin/files.mjs';
import {createBatchCoordinator} from '../internal/executor/workspaceplugin/batch.mjs';
import {createAttachmentTool} from '../internal/executor/workspaceplugin/attachment.mjs';
import {summarizeToolCall, validateToolDisplaySpec} from '../internal/executor/chatbridge/tool-display.mjs';
import {createExecTools} from '../internal/executor/workspaceplugin/exec.mjs';
import {memoryFiles} from '../internal/executor/workspaceplugin/memory.mjs';
import {turnPrompt} from '../internal/executor/workspaceplugin/turn-prompt.mjs';

test('each prompt names exactly the current tools and only advertises available delegation', async () => {
  const direct = {chat:true, remote:true, execute:true};
  const context = {sessionKey:'agent:main:asterhand:fixture-conversation', runId:'run'};
  for (const policy of [direct, {...direct, delegation_depth:1}, {...direct, execute:false}, {chat:true}, {}]) {
    const client = {request:async action => action === 'chat/policy' ? policy : []};
    const {toolsAllow, appendSystemContext} = await turnPrompt(client, context);
    assert.deepEqual(toolsAllow, toolsForTurn(policy));
    if (policy.chat) {
      assert.ok(appendSystemContext.includes(JSON.stringify(toolsAllow)));
      if (policy.remote) assert.match(appendSystemContext, /long-term memory/);
    }
    for (const name of ['nodes_list', 'node_chat_send']) {
      assert.equal((appendSystemContext ?? '').includes(name), toolsAllow.includes(name));
    }
  }
  assert.deepEqual(await turnPrompt({}, {sessionKey:'agent:other:asterhand:fixture-conversation'}), {toolsAllow:[]});
});

test('chat tools depend on the current grant and delegation depth', () => {
  const direct = {chat: true, remote: true, execute: true};
  assert.deepEqual(toolsForTurn({}), []);
  assert.deepEqual(toolsForTurn({...direct, execute: false}), ['memory_search', 'memory_get', 'read_file', 'write_file', 'edit_file']);
  const delegated = toolsForTurn({...direct, delegation_depth: 1});
  assert.ok(delegated.includes('exec_command'));
  for (const policy of [direct, {chat: true}]) assert.ok(toolsForTurn(policy).includes('materialize_attachment'));
  for (const name of ['nodes_list', 'node_chat_send']) {
    assert.equal(delegated.includes(name), false);
    assert.ok(toolsForTurn(direct).includes(name));
    assert.ok(toolsForTurn({chat: true}).includes(name));
  }
});

test('the attachment tool accepts only an archived file ID and never interprets it as a filesystem path', () => {
  const tool = createAttachmentTool(null, null);
  assert.equal(tool.name, 'materialize_attachment');
  assert.deepEqual(tool.parameters.required, ['attachment_id']);
  assert.deepEqual(Object.keys(tool.parameters.properties), ['attachment_id']);
  assert.equal(tool.parameters.additionalProperties, false);
  assert.deepEqual(validateToolDisplaySpec(tool), {ok: true, errors: []});
  const params = {attachment_id: 'file_X-123456789'};
  const rejectPath = () => assert.fail('attachment ID passed to a path resolver');
  assert.deepEqual(callScope(tool.name, params, rejectPath), {
    path: params.attachment_id, targets: [], new_bytes: 0, progress: [],
  });
  for (const invalid of [
    {}, {attachment_id: ['file_X-123456789']}, {attachment_id: 'image_1234567890'},
    {attachment_id: 'file_short'}, {attachment_id: 'file_' + 'x'.repeat(124)},
    {attachment_id: 'file_../../other/file'}, {...params, conversation: 'other'}, {...params, path: 'target'},
  ]) {
    assert.throws(() => callScope(tool.name, invalid, rejectPath), {code: 'invalid_request'});
    assert.equal(summarizeToolCall(tool.name, invalid), '');
  }
});

test('materialization sends only the sealed call identity and returns only workspace metadata', async () => {
  const params = {attachment_id: 'file_aB_1234-56789'};
  const expected = {path: 'attachments/' + params.attachment_id + '/中文 (1).zip', size: 52, sha256: 'a'.repeat(64)};
  const context = {sessionKey: 'agent:main:asterhand:conv-zip', runId: 'run-zip'};
  const requests = [];
  const signal = new AbortController().signal;
  const client = {
    createBridge: () => ({}),
    async request(action, payload, timeout, requestSignal) {
      requests.push({action, payload});
      if (action === 'acquire') return {granted: true};
      if (action === 'attachment/materialize') {
        assert.equal(requestSignal, signal);
        return {...expected, source: 'private-archive', data: 'private-data'};
      }
    },
  };
  const coordinator = createBatchCoordinator(client).forContext(context);
  const tool = createAttachmentTool(client, coordinator);
  const event = {toolName: tool.name, toolCallId: 'call-zip', params};
  assert.equal(await coordinator.beforeToolCall(event, context), undefined);
  const result = await tool.execute(event.toolCallId, params, signal);
  assert.deepEqual(requests.map(item => item.action), ['register', 'seal', 'acquire', 'attachment/materialize', 'end']);
  const [sealed] = requests[1].payload.items;
  assert.equal(sealed.path, params.attachment_id);
  assert.deepEqual(sealed.targets, []);
  assert.deepEqual(requests[3].payload, {id: sealed.id, run: context.runId, conversation: 'conv-zip'});
  assert.equal(requests[4].payload.state, 'completed');
  assert.deepEqual(result, {content: [{type: 'text', text: JSON.stringify(expected)}], details: expected});
  await assert.rejects(tool.execute(event.toolCallId, params, signal), {code: 'not_authorized'});
});

test('readDirectory maps directory and file metadata and marks bootstrap requests', async () => {
  const originalFetch = globalThis.fetch;
  try {
    globalThis.fetch = async (_url, req) => {
      const body = JSON.parse(req.body);
      assert.equal(body.action, 'list');
      assert.equal(body.bootstrap, true);
      return {
        ok: true,
        json: async () => ({
          value: [
            {path: 'sub/nested', type: 'directory', size: 0, mtimeMs: 1700000000000},
            {path: 'sub/alpha.txt', type: 'file', size: 10, mtimeMs: 1700000000100},
          ],
        }),
      };
    };
    const client = fileClient({
      workspace: 'F:/synthetic-workspace',
      endpoint: 'http://127.0.0.1:19876/',
      token: 'secret-token',
      policy: 'policy-rev-1',
    });
    const bootstrapItems = await client.bootstrapBridge.readDirectory({filePath: 'sub'});
    assert.deepEqual(bootstrapItems, [
      {name: 'nested', type: 'directory', isDirectory: true, isFile: false, size: 0, mtimeMs: 1700000000000},
      {name: 'alpha.txt', type: 'file', isDirectory: false, isFile: true, size: 10, mtimeMs: 1700000000100},
    ]);
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test('read-only bridge expands the supplied user home and always sends the sealed path', async () => {
  const disk = process.platform === 'win32' ? 'C:' : '';
  const client = fileClient({
    workspace: disk + '/workspace', userHome: disk + '/user', endpoint: 'http://127.0.0.1/', token: 'fixture', policy: 'fixture',
  });
  const args = {file_path: '~\\docs\\report.doccodex', limit: 4};
  const sealed = disk + '/user/docs/report.doccodex';
  assert.equal(callScope('read_file', args, client.relative, client.resolveReadPath).path, sealed);
  assert.deepEqual(normalizeReadFileArgs(args, sealed), {path: sealed, limit: 4});
  assert.equal(client.resolveReadPath(disk + '/workspace/inside.txt'), 'inside.txt');
  assert.equal(client.resolveReadPath('.', {allowEmpty: true}), '');
  assert.throws(() => client.resolveReadPath('C:private'), {code: 'invalid_path'});
  const tracker = createTracker();
  const bridge = client.createReadBridge('call', tracker, sealed);
  const originalFetch = globalThis.fetch;
  const actions = [];
  try {
    globalThis.fetch = async (_url, req) => {
      const body = JSON.parse(req.body);
      assert.equal(body.id, 'call');
      assert.equal(body.path, sealed);
      actions.push(body.action);
      const value = {read: 'dGV4dA==', stat: {type: 'file'}, list: []}[body.action];
      return {ok: true, json: async () => ({value})};
    };
    const rewritten = {filePath: 'report.docx'};
    assert.equal((await bridge.readFile(rewritten)).toString(), 'text');
    assert.deepEqual(await bridge.stat(rewritten), {type: 'file'});
    assert.deepEqual(await bridge.readDirectory(rewritten), []);
    await assert.rejects(bridge.writeFile(rewritten), {code: 'missing_call_identity'});
    await assert.rejects(bridge.remove(rewritten), {code: 'missing_call_identity'});
    assert.deepEqual(actions, ['read', 'stat', 'list']);
  } finally {
    globalThis.fetch = originalFetch;
  }
});
test('batch coordinator differentiates equal-length write fingerprints and surfaces conflicting_batch_write', async () => {
  const registered = [];
  const sealedBatches = [];
  const client = {
    relative: p => p.replaceAll('\\', '/'),
    createBridge: () => ({}),
    request: async (action, payload) => {
      if (action === 'register') {
        registered.push(payload);
        return {id: payload.id};
      }
      if (action === 'seal') {
        sealedBatches.push(payload);
        return {sealed: true};
      }
      if (action === 'acquire') {
        if (payload.id === sealedBatches[0].items[1].id) {
          return {
            granted: false,
            terminal: true,
            operation: {id: payload.id, state: 'failed', detail: 'conflicting_batch_write'},
          };
        }
        return {granted: true, operation: {id: payload.id, state: 'started'}};
      }
      if (action === 'end') return {state: payload.state};
      throw new Error(`unexpected action: ${action}`);
    },
  };
  const coord = createBatchCoordinator(client);
  const ctx = {runId: 'run-1', sessionKey: 'agent:main:asterhand:conv-1'};
  await coord.beforeToolCall({toolName: 'write_file', toolCallId: 'c0', params: {path: 'race.txt', content: 'WRITER_A'}}, {...ctx, toolCallId: 'c0'});
  await coord.beforeToolCall({toolName: 'write_file', toolCallId: 'c1', params: {path: 'race.txt', content: 'WRITER_B'}}, {...ctx, toolCallId: 'c1'});

  const [r0, r1] = await Promise.allSettled([
    coord.runTool('write_file', 'c0', {path: 'race.txt', content: 'WRITER_A'}, undefined, async () => ({content: [{type: 'text', text: 'ok'}]})),
    coord.runTool('write_file', 'c1', {path: 'race.txt', content: 'WRITER_B'}, undefined, async () => ({content: [{type: 'text', text: 'clobber'}]})),
  ]);

  assert.equal(r0.status, 'fulfilled');
  assert.equal(r1.status, 'rejected');
  assert.equal(r1.reason.code, 'conflicting_batch_write');
  assert.match(r1.reason.message, /conflicting_batch_write/);
  assert.notEqual(sealedBatches[0].items[0].fingerprint, sealedBatches[0].items[1].fingerprint);
  assert.deepEqual(registered.map(p => p.summary), ['race.txt', 'race.txt']);
  assert.deepEqual(sealedBatches[0].items.map(i => i.summary), ['race.txt', 'race.txt']);
  assert.equal(JSON.stringify({registered, sealedBatches}).includes('WRITER_'), false);
});

test('batch coordinator does not prematurely seal valid tools when middle tool is hook-blocked during async prepare', async () => {
  const sealedBatches = [];
  const client = {
    relative: p => p.replaceAll('\\', '/'),
    createBridge: () => ({}),
    request: async (action, payload) => {
      if (action === 'register') {
        await new Promise(resolve => setTimeout(resolve, 15));
        return {id: payload.id};
      }
      if (action === 'seal') {
        sealedBatches.push(payload);
        return {sealed: true};
      }
      if (action === 'acquire') {
        return {granted: true, operation: {id: payload.id, state: 'started'}};
      }
      if (action === 'end') return {state: payload.state};
      throw new Error(`unexpected action: ${action}`);
    },
  };
  const coord = createBatchCoordinator(client);
  const ctx = {runId: 'run-mid-block', sessionKey: 'agent:main:asterhand:conv-mid'};

  await coord.beforeToolCall({toolName: 'read_file', toolCallId: 't0', params: {path: 'a.txt'}}, {...ctx, toolCallId: 't0'});
  await coord.beforeToolCall({toolName: 'read_file', toolCallId: 't1', params: {path: 'b.txt'}}, {...ctx, toolCallId: 't1'});
  coord.afterToolCall({toolName: 'read_file', toolCallId: 't1', error: 'blocked by policy'}, {...ctx, toolCallId: 't1'});
  await coord.beforeToolCall({toolName: 'read_file', toolCallId: 't2', params: {path: 'c.txt'}}, {...ctx, toolCallId: 't2'});

  const [res0, res2] = await Promise.all([
    coord.runTool('read_file', 't0', {path: 'a.txt'}, undefined, async () => ({content: [{type: 'text', text: 'A'}]})),
    coord.runTool('read_file', 't2', {path: 'c.txt'}, undefined, async () => ({content: [{type: 'text', text: 'C'}]})),
  ]);

  assert.equal(res0.content[0].text, 'A');
  assert.equal(res2.content[0].text, 'C');
  assert.equal(sealedBatches.length, 1);
  assert.equal(sealedBatches[0].items.length, 3);
  assert.equal(Boolean(sealedBatches[0].items[0].aborted), false);
  assert.equal(sealedBatches[0].items[1].aborted, true);
  assert.equal(sealedBatches[0].items[1].reason, 'hook_blocked');
  assert.equal(Boolean(sealedBatches[0].items[2].aborted), false);
});

test('memoryFiles requires active call context and tracks supervised calls', async () => {
  const seen = [];
  const client = {
    workspace: 'F:/synthetic-workspace',
    relative: p => p.replaceAll('\\', '/').replace(/^F:\/synthetic-workspace\/?/i, ''),
    request: async (action, payload) => {
      seen.push({action, id: payload.id});
      if (action === 'stat') return {type: 'file', size: 5, mtimeMs: 100};
      if (action === 'search') return {items: [], next: ''};
      if (action === 'read') return Buffer.from('hello').toString('base64');
      throw new Error(`unexpected ${action}`);
    },
  };
  const controller = new AbortController();
  const mem = memoryFiles(client, controller.signal);

  await assert.rejects(() => mem.listFiles('F:/synthetic-workspace'), {code: 'missing_call_identity'});
  await assert.rejects(() => mem.readFile({relPath: 'MEMORY.md'}), {code: 'missing_call_identity'});

  const tracker = createTracker();
  const files = await mem.withCall({id: 'call-mem-1', tracker}, () => mem.listFiles('F:/synthetic-workspace'));
  assert.equal(files.length, 2);
  assert.ok(seen.every(entry => entry.id === 'call-mem-1'));
});

test('batch coordinator registers and seals allowlisted display summaries without leaking private bodies', async () => {
  const registered = [];
  const sealedBatches = [];
  const client = {
    workspace: 'F:/synthetic-workspace',
    relative: p => p.replaceAll('\\', '/').replace(/^F:\/synthetic-workspace\/?/i, ''),
    createBridge: () => ({}),
    request: async (action, payload) => {
      if (action === 'register') {
        registered.push(payload);
        return {id: payload.id};
      }
      if (action === 'seal') {
        sealedBatches.push(payload);
        return {sealed: true};
      }
      if (action === 'acquire') return {granted: true, operation: {id: payload.id, state: 'started'}};
      if (action === 'end') return {state: payload.state};
      throw new Error(`unexpected ${action}`);
    },
  };
  const coord = createBatchCoordinator(client);
  const ctx = {runId: 'run-summary', sessionKey: 'agent:main:asterhand:conv-sum'};
  const patchText = '*** Begin Patch\n*** Update File: old.md\n*** Move to: sub/new.md\n@@\n-SECRET_OLD\n+SECRET_NEW\n*** End Patch';

  await coord.beforeToolCall({toolName: 'memory_search', toolCallId: 's0', params: {query: 'deploy plan', corpus: 'sessions'}}, {...ctx, toolCallId: 's0'});
  await coord.beforeToolCall({toolName: 'read_file', toolCallId: 's1', params: {path: 'F:\\synthetic-workspace\\docs\\a.md', offset: 10, limit: 20}}, {...ctx, toolCallId: 's1'});
  await coord.beforeToolCall({toolName: 'apply_file_patch', toolCallId: 's2', params: {input: patchText}}, {...ctx, toolCallId: 's2'});
  await coord.beforeToolCall({toolName: 'progress_card', toolCallId: 's3', params: {markdown: 'SECRET_PROGRESS', plan: [{step: 'one', status: 'pending'}]}}, {...ctx, toolCallId: 's3'});
  await coord.beforeToolCall({toolName: 'exec_command', toolCallId: 's4', params: {command: 'node run.mjs --api-key=SECRET_KEY'}}, {...ctx, toolCallId: 's4'});
  await coord.beforeToolCall({toolName: 'process_control', toolCallId: 's5', params: {action: 'poll', sessionId: 'sess-9'}}, {...ctx, toolCallId: 's5'});

  await Promise.all([
    coord.runTool('memory_search', 's0', {query: 'deploy plan', corpus: 'sessions'}, undefined, async () => ({content: [{type: 'text', text: 'ok'}]})),
    coord.runTool('read_file', 's1', {path: 'F:\\synthetic-workspace\\docs\\a.md', offset: 10, limit: 20}, undefined, async () => ({content: [{type: 'text', text: 'ok'}]})),
    coord.runTool('apply_file_patch', 's2', {input: patchText}, undefined, async () => ({content: [{type: 'text', text: 'ok'}]})),
    coord.runTool('progress_card', 's3', {markdown: 'SECRET_PROGRESS', plan: [{step: 'one', status: 'pending'}]}, undefined, async () => ({content: [{type: 'text', text: 'ok'}]})),
    coord.runTool('exec_command', 's4', {command: 'node run.mjs --api-key=SECRET_KEY'}, undefined, async () => ({content: [{type: 'text', text: 'ok'}]})),
    coord.runTool('process_control', 's5', {action: 'poll', sessionId: 'sess-9'}, undefined, async () => ({content: [{type: 'text', text: 'ok'}]})),
  ]);

  assert.deepEqual(registered.map(r => r.summary ?? ''), ['"deploy plan" · sessions', 'docs/a.md:10-29', 'old.md → sub/new.md', '', 'node run.mjs --api-key=[REDACTED]', 'poll sess-9']);
  assert.equal(registered[3].summary, undefined);
  assert.deepEqual(sealedBatches[0].items.map(i => i.summary ?? ''), ['"deploy plan" · sessions', 'docs/a.md:10-29', 'old.md → sub/new.md', '', 'node run.mjs --api-key=[REDACTED]', 'poll sess-9']);
  assert.equal(sealedBatches[0].items[3].summary, undefined);
  assert.equal(JSON.stringify({registered, sealedBatches}).includes('SECRET_'), false);
});

test('fileClient resolves ASTERHAND_WORKSPACE_TOKEN placeholder and rejects empty env token', async () => {
  const originalFetch = globalThis.fetch;
  const hadEnv = Object.hasOwn(process.env, 'ASTERHAND_WORKSPACE_TOKEN');
  const prevToken = process.env.ASTERHAND_WORKSPACE_TOKEN;
  try {
    delete process.env.ASTERHAND_WORKSPACE_TOKEN;
    assert.throws(
      () => fileClient({workspace: 'F:/synthetic-workspace', endpoint: 'http://127.0.0.1:19876/', token: '${ASTERHAND_WORKSPACE_TOKEN}', policy: 'rev-1'}),
      /Invalid private workspace service/,
    );
    process.env.ASTERHAND_WORKSPACE_TOKEN = 'env-resolved-token';
    globalThis.fetch = async (_url, req) => {
      assert.equal(req.headers.Authorization, 'Bearer env-resolved-token');
      return {ok: true, json: async () => ({value: {ok: true}})};
    };
    const client = fileClient({workspace: 'F:/synthetic-workspace', endpoint: 'http://127.0.0.1:19876/', token: '${ASTERHAND_WORKSPACE_TOKEN}', policy: 'rev-1'});
    assert.deepEqual(await client.request('status', {}), {ok: true});
  } finally {
    globalThis.fetch = originalFetch;
    if (hadEnv) process.env.ASTERHAND_WORKSPACE_TOKEN = prevToken;
    else delete process.env.ASTERHAND_WORKSPACE_TOKEN;
  }
});

test('callScope validates exec_command and process_control arguments', () => {
  const relative = p => p;
  assert.throws(() => callScope('exec_command', {command: '   '}, relative), {code: 'invalid_command'});
  assert.deepEqual(callScope('exec_command', {command: 'echo hi'}, relative), {path: '', targets: [], new_bytes: 0, progress: []});
  assert.throws(() => callScope('process_control', {action: 'restart'}, relative), {code: 'invalid_action'});
  assert.throws(() => callScope('process_control', {action: 'poll'}, relative), {code: 'invalid_session'});
  assert.deepEqual(callScope('process_control', {action: 'list'}, relative), {path: '', targets: [], new_bytes: 0, progress: []});
  assert.deepEqual(callScope('process_control', {action: 'poll', session_id: 's1'}, relative), {path: '', targets: [], new_bytes: 0, progress: []});
});

test('exec_command sends best-effort exec/kill without aborted signal when cancelled', async () => {
  const calls = [];
  let releaseStart;
  const client = {
    workspace: 'F:/synthetic-workspace',
    relative: p => p.replaceAll('\\', '/'),
    createBridge: () => ({}),
    request: async (action, payload, _timeoutMs, signal) => {
      calls.push({action, payload, signalAborted: signal?.aborted, hasSignal: Boolean(signal)});
      if (action === 'register') return {id: payload.id};
      if (action === 'seal') return {sealed: true};
      if (action === 'acquire') return {granted: true, operation: {id: payload.id, state: 'started'}};
      if (action === 'exec/start') {
        return await new Promise((_resolve, reject) => {
          releaseStart = () => reject(Object.assign(new Error('Aborted'), {name: 'AbortError'}));
          signal?.addEventListener('abort', releaseStart, {once: true});
        });
      }
      if (action === 'cancel' || action === 'exec/kill') return {killed: true};
      if (action === 'end') return {state: payload.state};
      throw new Error(`unexpected ${action}`);
    },
  };
  const coord = createBatchCoordinator(client);
  const [execTool] = createExecTools(client, coord);
  const ctx = {runId: 'run-abort', sessionKey: 'agent:main:asterhand:conv-abort', toolCallId: 'a1'};
  await coord.beforeToolCall({toolName: 'exec_command', toolCallId: 'a1', params: {command: 'node slow.mjs'}}, ctx);

  const ac = new AbortController();
  const pending = execTool.execute('a1', {command: 'node slow.mjs'}, ac.signal);
  await new Promise(resolve => setImmediate(resolve));
  await new Promise(resolve => setImmediate(resolve));
  ac.abort();

  await assert.rejects(pending, err => err?.name === 'AbortError');
  const cancelCall = calls.find(c => c.action === 'cancel');
  const killCall = calls.find(c => c.action === 'exec/kill');
  const endCall = calls.find(c => c.action === 'end');
  assert.ok(cancelCall && !cancelCall.hasSignal);
  assert.ok(killCall && !killCall.hasSignal && killCall.payload.detail === 'cancelled');
  assert.equal(endCall?.payload?.state, 'cancelled');
});

test('exec_command normalizes escalation parameters, passes external workdir, and loops exec/approval_wait', async () => {
  const calls = [];
  let waitCount = 0;
  const client = {
    workspace: 'F:/synthetic-workspace',
    relative: p => {
      if (p.includes('D:/Data')) throw Object.assign(new Error('outside'), {code: 'outside_workspace'});
      return p.replaceAll('\\', '/');
    },
    createBridge: () => ({}),
    request: async (action, payload) => {
      calls.push({action, payload});
      if (action === 'register') return {id: payload.id};
      if (action === 'seal') return {sealed: true};
      if (action === 'acquire') return {granted: true, operation: {id: payload.id, state: 'started'}};
      if (action === 'exec/start') return {status: 'approval_required', approval_id: 'ap_1234567890123456'};
      if (action === 'exec/approval_wait') {
        waitCount++;
        return waitCount === 1
          ? {status: 'approval_required', approval_id: 'ap_1234567890123456'}
          : {status: 'completed', output: 'done', exit_code: 0};
      }
      if (action === 'end') return {state: payload.state};
      throw new Error(`unexpected ${action}`);
    },
  };
  const coord = createBatchCoordinator(client);
  const [execTool] = createExecTools(client, coord);
  const ctx = {runId: 'run-esc', sessionKey: 'agent:main:asterhand:conv-esc', toolCallId: 'e1'};
  const prepared = execTool.prepareArguments({
    command: 'dir',
    workdir: 'D:/Data',
    escalated: true,
    escalation_reason: 'Need to inspect export folder',
    external_paths: ['D:/Data'],
  });
  await coord.beforeToolCall({toolName: 'exec_command', toolCallId: 'e1', params: prepared}, ctx);
  const res = await execTool.execute('e1', prepared);
  const startCall = calls.find(c => c.action === 'exec/start');
  assert.equal(startCall?.payload?.escalated, true);
  assert.equal(startCall?.payload?.workdir, 'D:/Data');
  assert.equal(startCall?.payload?.escalation_reason, 'Need to inspect export folder');
  assert.deepEqual(startCall?.payload?.external_paths, ['D:/Data']);
  assert.equal(waitCount, 2);
  assert.deepEqual(JSON.parse(res.content[0].text), {status: 'completed', output: 'done', exit_code: 0});
});

test('exec_command sends exec/kill if cancelled while looping exec/approval_wait', async () => {
  const calls = [];
  const client = {
    workspace: 'F:/synthetic-workspace',
    relative: p => p.replaceAll('\\', '/'),
    createBridge: () => ({}),
    request: async (action, payload) => {
      calls.push({action, payload});
      if (action === 'register') return {id: payload.id};
      if (action === 'seal') return {sealed: true};
      if (action === 'acquire') return {granted: true, operation: {id: payload.id, state: 'started'}};
      if (action === 'exec/start') return {status: 'approval_required', approval_id: 'ap_abort_123456789'};
      if (action === 'exec/approval_wait') return {status: 'approval_required', approval_id: 'ap_abort_123456789'};
      if (action === 'cancel' || action === 'exec/kill') return {killed: true};
      if (action === 'end') return {state: payload.state};
      throw new Error(`unexpected ${action}`);
    },
  };
  const coord = createBatchCoordinator(client);
  const [execTool] = createExecTools(client, coord);
  const ctx = {runId: 'run-wait-abort', sessionKey: 'agent:main:asterhand:conv-esc', toolCallId: 'e2'};
  await coord.beforeToolCall({toolName: 'exec_command', toolCallId: 'e2', params: {command: 'dir', escalated: true, escalationReason: 'list'}}, ctx);
  const ac = new AbortController();
  let waits = 0;
  const origReq = client.request;
  client.request = async (action, payload) => {
    if (action === 'exec/approval_wait' && ++waits === 1) ac.abort();
    return origReq(action, payload);
  };
  await assert.rejects(execTool.execute('e2', {command: 'dir', escalated: true, escalationReason: 'list'}, ac.signal), err => err?.code === 'cancelled' || err?.name === 'AbortError');
  assert.ok(calls.some(c => c.action === 'exec/kill'));
});

test('exec_command forwards denied_by_user endDetail without failing model return and rejects oversized reason', async () => {
  const endCalls = [];
  const client = {
    workspace: 'F:/synthetic-workspace',
    relative: p => p.replaceAll('\\', '/'),
    createBridge: () => ({}),
    request: async (action, payload) => {
      if (action === 'register') return {id: payload.id};
      if (action === 'seal') return {sealed: true};
      if (action === 'acquire') return {granted: true, operation: {id: payload.id, state: 'started'}};
      if (action === 'exec/start') return {status: 'denied_by_user', escalation_denied: true};
      if (action === 'end') {
        endCalls.push(payload);
        return {state: payload.state, detail: payload.detail};
      }
      throw new Error(`unexpected ${action}`);
    },
  };
  const coord = createBatchCoordinator(client);
  const [execTool] = createExecTools(client, coord);
  await coord.beforeToolCall(
    {toolName: 'exec_command', toolCallId: 'e-deny', params: {command: 'dir', escalated: true, escalationReason: 'list'}},
    {runId: 'run-deny', sessionKey: 'agent:main:asterhand:conv-esc', toolCallId: 'e-deny'},
  );
  const res = await execTool.execute('e-deny', {command: 'dir', escalated: true, escalationReason: 'list'});
  assert.deepEqual(JSON.parse(res.content[0].text), {status: 'denied_by_user', escalation_denied: true});
  assert.equal(Object.hasOwn(res, 'endDetail') && res.propertyIsEnumerable('endDetail'), false);
  assert.deepEqual(endCalls, [{id: endCalls[0].id, state: 'completed', detail: 'denied_by_user'}]);

  const bigReason = 'r'.repeat(65 * 1024);
  await coord.beforeToolCall(
    {toolName: 'exec_command', toolCallId: 'e-big', params: {command: 'dir', escalated: true, escalationReason: bigReason}},
    {runId: 'run-big', sessionKey: 'agent:main:asterhand:conv-esc', toolCallId: 'e-big'},
  );
  await assert.rejects(
    execTool.execute('e-big', {command: 'dir', escalated: true, escalationReason: bigReason}),
    err => err?.code === 'invalid_request',
  );
});
