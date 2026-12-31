import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {defaultPlatformAction, normalizePlatformArgs, platformToolSpec, platformTools} from '../internal/executor/workspaceplugin/platform-normalize.mjs';
import {createBatchCoordinator} from '../internal/executor/workspaceplugin/batch.mjs';
import {createPlatformTools} from '../internal/executor/workspaceplugin/platform.mjs';
import {validateToolDisplaySpec, summarizeToolCall} from '../internal/executor/chatbridge/tool-display.mjs';
import {allowedTools, fileClient} from '../internal/executor/workspaceplugin/files.mjs';

const vectors = JSON.parse(readFileSync(new URL('./platform-normalize-vectors.json', import.meta.url), 'utf8'));

test('platform arguments match the shared normalized digest vectors', async t => {
  for (const [i, {tool, args, action, digest, longTimeout, error}] of vectors.entries()) {
    await t.test(tool + ' ' + i, () => {
      if (error) assert.throws(() => normalizePlatformArgs(tool, args), {code:error});
      else assert.deepEqual(normalizePlatformArgs(tool, args), {action, digest, longTimeout});
    });
  }
  assert.equal(vectors[8].digest, vectors[9].digest, 'answers insertion order does not affect the seal');
});

test('all platform tools have closed schemas and valid display parameters', () => {
  assert.equal(allowedTools.length, 26);
  assert.equal(platformTools.length, 10);
  for (const tool of createPlatformTools(null,null)) {
    assert.equal(platformToolSpec(tool.name).parameters.additionalProperties, false);
    assert.deepEqual(validateToolDisplaySpec(tool), {ok:true,errors:[]});
    assert.ok(allowedTools.includes(tool.name));
  }
});

test('multi-action tool descriptions document the exact required and optional parameters', () => {
  const schema = JSON.parse(readFileSync(new URL('../internal/executor/workspaceplugin/platform-schema.json', import.meta.url), 'utf8'));
  const multiAction = Object.entries(schema.tools).filter(([, spec]) => spec.actions);
  assert.deepEqual(multiAction.map(([tool]) => tool),
    ['local_command_run_status', 'coding_worker_send', 'coding_worker_wait']);
  for (const [tool, spec] of multiAction) {
    const {description} = platformToolSpec(tool);
    const actionLines = description.split('\n').filter(line => line.startsWith('- action='));
    assert.equal(actionLines.length, Object.keys(spec.actions).length);
    for (const [action, entry] of Object.entries(spec.actions)) {
      const required = (spec.required + ' ' + entry.required).trim().split(/\s+/).filter(Boolean);
      const optional = (spec.fields + ' ' + entry.fields).split(/\s+/).filter(key => key !== 'action' && !required.includes(key));
      const line = actionLines.find(line => line.startsWith('- action="' + action + '".'));
      assert.ok(line, action);
      assert.ok(line.includes(required.length ? 'Required parameters are ' + required.join(', ') + '.' : 'No required parameters.'));
      assert.ok(line.includes(optional.length ? 'Optional parameters are ' + optional.join(', ') + '.' : 'No optional parameters.'));
      assert.doesNotMatch(line, /Optional parameters are [^.]*\baction\b/);
      if (entry.rule) assert.ok(line.endsWith(entry.rule));
    }
  }
  const commands = platformToolSpec('local_command_run_status').description;
  assert.match(commands, /action="status"[^\n]+wait_seconds=0/);
  assert.match(commands, /action="wait"[^\n]+wait_seconds>=1/);
  assert.match(commands, /action="logs"\. Required parameters are command_id, run_id\. Optional parameters are step_id, stream, encoding, cursor\./);
});

test('each multi-action tool documents exactly how omitted action is inferred', () => {
  const lead = 'Set action explicitly to choose a branch other than the default. When omitted, action defaults to ';
  const cases = [
    ['local_command_run_status',
      '"list" when run_id is missing or empty, "wait" when run_id is provided and wait_seconds is at least 1, "status" otherwise',
      [[{}, 'list'], [{run_id: '', wait_seconds: 2}, 'list'], [{run_id: 'run', wait_seconds: 1}, 'wait'],
        [{run_id: 'run'}, 'status'], [{run_id: 'run', wait_seconds: 0}, 'status']]],
    ['coding_worker_send', '"send"', [[{}, 'send'], [{turn_id: 'turn', text: 'reply'}, 'send']]],
    ['coding_worker_wait', '"wait"', [[{}, 'wait'], [{worker_id: 'worker'}, 'wait']]],
  ];
  for (const [tool, note, inputs] of cases) {
    const lines = platformToolSpec(tool).description.split('\n').filter(line => line.startsWith(lead));
    assert.deepEqual(lines, [lead + note + '.']);
    for (const [args, action] of inputs) assert.equal(defaultPlatformAction(tool, args), action, tool);
  }
});

test('only platform lists with a 25-item cap advertise that limit', () => {
  for (const tool of ['local_command_run_status', 'nodes_list']) {
    assert.deepEqual(platformToolSpec(tool).parameters.properties.limit, {type: 'integer', minimum: 1, maximum: 25});
  }
  assert.equal(platformToolSpec('local_commands_list').parameters.properties.limit.maximum, 50);
});

test('platform argument errors identify the parameter and the permitted action or value', () => {
  const log = {action: 'logs', command_id: 'cmd', run_id: 'run'};
  const allowedLogFields = 'Allowed parameters are command_id, action, run_id, step_id, stream, encoding, cursor.';
  const cases = [
    ['unknown_tool', {}, /Unknown platform tool. Choose one of local_commands_list/],
    ['nodes_list', [], /Pass a JSON object as parameters for nodes_list/],
    ['local_command_run_status', {action: 'bogus'}, /Choose one of list, status, wait, logs, stop/],
    ['local_command_run_status', {...log, include_logs: true, limit: 50}, 'Parameter "include_logs" is not accepted by local_command_run_status action "logs". ' + allowedLogFields],
    ['local_command_run_status', {...log, limit: 50}, 'Parameter "limit" is not accepted by local_command_run_status action "logs". ' + allowedLogFields],
    ['local_command_run_status', {...log, action: 'stop', run_id: '  '}, /non-blank "run_id".+Required parameters are command_id, run_id/],
    ['coding_worker_send', {worker_id: 'worker'}, /non-blank "prompt".+Required parameters are worker_id, prompt/],
    ['local_command_run_status', {...log, stream: 'other'}, /"stream".+one of "", "stdout", "stderr"/],
    ['local_command_run_status', {...log, cursor: '🚀'.repeat(6145)}, /"cursor".+at most 24576 UTF-8 bytes/],
    ['local_command_run_status', {...log, action: 'status', include_logs: 1}, /"include_logs".+boolean/],
    ['local_command_run_status', {command_id: 'cmd', limit: 50}, /"limit".+integer between 1 and 25/],
    ['nodes_list', {limit: 0}, /"limit".+integer between 1 and 25/],
    ['node_chat_send', {text: 'hello'}, /"target_node_id".+Required parameters are target_node_id, text/],
    ['node_chat_send', {target_node_id: 'node', text: '问'.repeat(5334)}, /"text".+at most 16000 UTF-8 bytes/],
    ['node_chat_send', {target_node_id: 'node', text: 'hello', mode: 'execute'}, /Allowed parameters are target_node_id, role_id, conversation_id, text/],
    ['node_chat_send', {target_node_id: 'node', role_id: 'teacher', text: 'hello'}, /"role_id".+"default"/],
    ['nodes_list', {step_id: 'step'}, /"step_id".+Allowed parameters are limit, cursor, refresh/],
  ];
  for (const [tool, args, expected] of cases) {
    assert.throws(() => normalizePlatformArgs(tool, args), {code: 'invalid_request', message: expected});
  }
});

test('platform cross-field errors explain how to correct the action', () => {
  const command = {command_id: 'cmd', run_id: 'run'};
  const worker = {worker_id: 'worker', prompt: 'prompt'};
  const reply = {action: 'reply', turn_id: 'turn'};
  const cases = [
    ['local_command_run_status', {...command, encoding: 'ascii'}, /Unsupported encoding.+utf-8/],
    ['local_command_run_status', {...command, action: 'status', wait_seconds: 1}, /status.+wait_seconds=0/],
    ['local_command_run_status', {...command, action: 'wait', wait_seconds: 0}, /wait.+wait_seconds>=1/],
    ['coding_harnesses_list', {include_models: true}, /Provide harness_id when include_models=true/],
    ['coding_harnesses_list', {models_cursor: 'cursor', refresh_models: false}, /include_models=true.+harness_id.+models_cursor, refresh_models/],
    ['coding_workers_list', {worker_id: ' '}, /non-blank worker_id/],
    ['coding_workers_list', {worker_id: 'worker', include_closed: false, limit: 1}, /Remove include_closed, limit.+single worker/],
    ['coding_worker_create', {harness_id: 'codex', workspace_root: '//server/share'}, /workspace_root must be a local absolute path/],
    ['coding_worker_create', {harness_id: 'codex', workspace_root: 'C:/workspace', approval_mode: 'ask_human'}, /approval_mode=ask_human requires access_mode=workspace_write/],
    ['coding_worker_send', {...worker, artifact_paths: ['//server/share']}, /local artifact_paths.+UNC and Windows device paths/],
    ['coding_worker_send', {...worker, artifact_paths: ['x'.repeat(4097)]}, /"artifact_paths".+array.+UTF-8 bytes/],
    ['coding_worker_send', {...reply, text: 'text', defer_seconds: 30}, /exactly one of text, answers, defer_seconds, or escalate_to_human/],
    ['coding_worker_send', {...reply, text: ' '}, /non-blank text/],
    ['coding_worker_send', {...reply, escalate_to_human: false}, /escalate_to_human=true/],
    ['coding_worker_wait', {turn_id: 'turn', wait_seconds: 0}, /wait_seconds>=1/],
    ['coding_worker_wait', {action: 'logs', turn_id: 'turn', after_seq: 1, before_seq: 2}, /at most one of after_seq and before_seq/],
  ];
  for (const [tool, args, message] of cases) {
    assert.throws(() => normalizePlatformArgs(tool, args), {code: 'invalid_request', message});
  }
});

test('platform display includes safe identities and default actions only', () => {
  const privateText = 'private text never in a tool activity';
  for (const [tool,args,summary] of [
    ['coding_worker_send',{worker_id:'wkr_123',prompt:privateText},'send · wkr_123'],
    ['coding_worker_send',{action:'reply',turn_id:'turn_123',text:privateText,answers:{q:[privateText]}},'reply · turn_123'],
    ['local_command_run_status',{command_id:'svc',run_id:'run',wait_seconds:3},'wait · svc · run'],
    ['coding_worker_wait',{turn_id:'turn_123',action:'password=leak'},'turn_123'],
    ['coding_worker_create',{harness_id:'codex',workspace_root:'C:/repo',alias:'Bearer invisible'},'codex · Bearer [REDACTED] · repo'],
    ['coding_worker_create',{harness_id:'codex',workspace_root:'./https://fixture.invalid?token=secret'},'codex'],
    ['local_commands_list',{query:'status token=secret'},'"status token=[REDACTED]"'],
  ]) {
    assert.equal(summarizeToolCall(tool,args),summary);
  }
});

test('platform tool execution surfaces action-specific validation without a platform RPC', async () => {
  const requests = [];
  const client = {
    workspace: 'C:/repo',
    request: async (rpc, body) => {
      requests.push(rpc);
      if (rpc === 'seal') {
        assert.equal(body.items[0].aborted, true);
        assert.equal(body.items[0].reason, 'invalid_request');
      }
      return {};
    },
  };
  const coordinator = createBatchCoordinator(client);
  const tool = createPlatformTools(client, coordinator).find(item => item.name === 'local_command_run_status');
  const args = {action: 'logs', command_id: 'command', run_id: 'run', include_logs: true, limit: 50};
  await coordinator.beforeToolCall({toolName: tool.name, toolCallId: 'native', params: args}, {
    runId: 'run-fixture', sessionKey: 'agent:main:asterhand:conv-fixture',
  });
  await assert.rejects(tool.execute('native', args), {
    code: 'invalid_request',
    message: /Parameter "include_logs".+action "logs".+Allowed parameters are command_id, action, run_id, step_id, stream, encoding, cursor/,
  });
  assert.deepEqual(requests, ['register', 'seal']);
});

test('batch seals the platform action and digest and preserves a committed RPC on late abort', async () => {
  const records = [];
  const controller = new AbortController();
  const client = {
    workspace:'C:/repo',
    createBridge: () => ({}),
    request: async (action, body, timeout) => {
      records.push({action,body,timeout});
      if (action === 'acquire') return {granted:true};
      if (action === 'platform/call') {
        controller.abort();
        return {turn_id:'fixture',state:'running'};
      }
      return {};
    },
  };
  const coordinator = createBatchCoordinator(client);
  const name = 'coding_worker_wait';
  const args = {turn_id:'fixture'};
  await coordinator.beforeToolCall({toolName:name,toolCallId:'native',params:args},{
    runId:'run-fixture',sessionKey:'agent:main:asterhand:conv-fixture',
  });
  const tool = createPlatformTools(client,coordinator).find(t => t.name === name);
  const reply = await tool.execute('native',args,controller.signal);
  assert.deepEqual(JSON.parse(reply.content[0].text),{turn_id:'fixture',state:'running'});
  const {body:{items:[seal]}} = records.find(r => r.action === 'seal');
  const rpc = records.find(r => r.action === 'platform/call');
  assert.equal(seal.platform_action,'wait');
  assert.equal(seal.platform_digest,rpc.body.platform_digest);
  assert.equal(rpc.timeout,35000);
  assert.equal(records.find(r => r.action === 'end').body.state,'completed');
});

test('coding worker conflicts name only a known development node in the model error', async t => {
  let hint = 'dev_node_A';
  t.mock.method(globalThis, 'fetch', async () => Response.json({error: 'worktree_busy', hint}));
  const client = fileClient({workspace:'C:/repo',endpoint:'http://127.0.0.1:1234',token:'fixture',policy:'p'});
  await assert.rejects(client.request('platform/call', {}), {code:'worktree_busy', message:/Development node A holds/});
  hint = 'dev_node_B/internal';
  await assert.rejects(client.request('platform/call', {}), {code:'worktree_busy', message:'Workspace: worktree_busy'});
});

test('429 on the private bridge remains a retryable busy error', async t => {
  t.mock.method(globalThis,'fetch',async () => new Response('busy',{status:429}));
  const client = fileClient({workspace:'C:/repo',endpoint:'http://127.0.0.1:1234',token:'fixture',policy:'p'});
  await assert.rejects(client.request('platform/call',{}), {code:'busy'});
});

test('a busy end RPC retains the committed command run result', async t => {
  const endRequests = [];
  const value = {run_id: 'committed-fixture', phase: 'starting'};
  t.mock.method(globalThis, 'fetch', async (_url, init) => {
    const request = JSON.parse(init.body);
    switch (request.action) {
      case 'acquire': return Response.json({value: {granted: true}});
      case 'platform/call': return Response.json({value});
      case 'end':
        endRequests.push(request);
        return new Response('busy', {status: 429});
      default: return Response.json({value: {}});
    }
  });
  const client = fileClient({workspace: 'C:/repo', endpoint: 'http://127.0.0.1:1234', token: 'fixture', policy: 'p'});
  const coordinator = createBatchCoordinator(client);
  const name = 'local_command_run';
  const tool = createPlatformTools(client, coordinator).find(item => item.name === name);
  const params = {command_id: 'fixture-command'};
  await coordinator.beforeToolCall({toolName: name, toolCallId: 'native', params}, {
    runId: 'fixture-run', sessionKey: 'agent:main:asterhand:fixture-conversation',
  });
  const reply = await tool.execute('native', params);
  assert.deepEqual(reply, {content: [{type: 'text', text: JSON.stringify(value)}]});
  assert.equal(endRequests.length, 2);
  assert.equal(endRequests[0].state, 'completed');
  assert.deepEqual(endRequests[0], endRequests[1]);
});

test('only command status cursors use the larger byte cap', () => {
  const tool = 'local_command_run_status';
  const max = platformToolSpec(tool).parameters.properties.cursor.maxLength;
  const args = {command_id: 'fixture', run_id: 'run', action: 'logs', cursor: 'é'.repeat(max / 2)};
  assert.equal(max, 24576);
  assert.equal(normalizePlatformArgs(tool, args).action, 'logs');
  assert.throws(() => normalizePlatformArgs(tool, {...args, cursor: args.cursor + 'a'}), {code: 'invalid_request'});
  assert.throws(() => normalizePlatformArgs('local_commands_list', {cursor: args.cursor}), {code: 'invalid_request'});
});

test('coding worker service_tier normalization accepts valid values and rejects invalid values or steer/reply', () => {
  for (const [tool, base] of [
    ['coding_worker_create', {harness_id: 'codex', workspace_root: 'C:/repo'}],
    ['coding_worker_send', {action: 'send', worker_id: 'w1', prompt: 'review'}],
  ]) {
    const digests = new Set();
    for (const tier of [undefined, 'inherit', 'standard', 'fast']) {
      const args = tier === undefined ? {...base} : {...base, service_tier: tier};
      const res = normalizePlatformArgs(tool, args);
      assert.equal(digests.has(res.digest), false, `${tool} tier=${tier} must produce a distinct digest`);
      digests.add(res.digest);
    }
    for (const bad of [null, '', 'FAST', 'fast ', 'priority', 'turbo', true, 1]) {
      assert.throws(() => normalizePlatformArgs(tool, {...base, service_tier: bad}), {code: 'invalid_request'});
    }
  }
  assert.throws(() => normalizePlatformArgs('coding_worker_send', {
    action: 'steer', turn_id: 't1', text: 'more', service_tier: 'fast',
  }), {code: 'invalid_request'});
  assert.throws(() => normalizePlatformArgs('coding_worker_send', {
    action: 'reply', turn_id: 't1', text: 'yes', service_tier: 'standard',
  }), {code: 'invalid_request'});
});
