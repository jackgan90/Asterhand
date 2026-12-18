import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp, mkdir, readFile, writeFile, copyFile, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {pathToFileURL} from 'node:url';
import {createHash} from 'node:crypto';
import {StreamState} from '../internal/executor/chatbridge/projection.mjs';
import {PromptMonitor} from '../internal/executor/chatbridge/prompt-state.mjs';
import {ConnectionState} from '../internal/executor/chatbridge/connection.mjs';

test('StreamState protects active long turn across 25 short turns on another role', () => {
  const state = new StreamState();
  const sessA = 'agent:main:asterhand:conv_a_0123456789abcdef';
  const sessB = 'agent:role_r_0123456789abcdef:asterhand:conv_b_0123456789abcdef';

  // Long turn on Role A starts streaming
  state.event({event: 'chat', payload: {sessionKey: sessA, runId: 'long-a', seq: 1, state: 'delta', deltaText: 'working on A'}});
  assert.equal(state.get('long-a', sessA)?.text, 'working on A');

  // 25 short turns start and finish on Role B
  for (let i = 0; i < 25; i++) {
    const runId = `short-b-${i}`;
    state.event({event: 'chat', payload: {sessionKey: sessB, runId, seq: 1, state: 'delta', deltaText: `reply ${i}`}});
    state.event({event: 'chat', payload: {sessionKey: sessB, runId, seq: 2, state: 'final'}});
  }

  // Long turn on Role A MUST NOT have been evicted!
  assert.equal(state.get('long-a', sessA)?.text, 'working on A');
  // Even same runId on different sessions stays isolated
  state.event({event: 'chat', payload: {sessionKey: sessB, runId: 'long-a', seq: 1, state: 'delta', deltaText: 'other session'}});
  assert.equal(state.get('long-a', sessA)?.text, 'working on A');
  assert.equal(state.get('long-a', sessB)?.text, 'other session');
});

test('PromptMonitor protects active long turn across 25 short settled turns on another role', async () => {
  const app = {revision: 'default-chat-v2-0123456789abcdef', mode: 'append', state: 'pending'};
  const monitor = new PromptMonitor(app, 'inst-1', async ({run, session}) => ({
    instance: 'inst-1', run, session, application: {...app, state: 'applied'},
  }));
  monitor.begin('long-a', 'sess-a');
  for (let i = 0; i < 25; i++) {
    monitor.begin(`short-${i}`, 'sess-b');
    const res = await monitor.status(`short-${i}`, 'sess-b', true);
    assert.equal(res?.state, 'applied');
  }
  const longStatus = await monitor.status('long-a', 'sess-a', false);
  assert.equal(longStatus?.state, 'applied');
});

test('ConnectionState tracks model failures independently per role agent', () => {
  const conn = new ConnectionState();
  const gw = {socket: {readyState: 1}, authenticated: true};
  conn.event({event: 'chat', payload: {runId: 'r1', sessionKey: 'agent:role_r_0123456789abcdef:asterhand:conv1', state: 'error'}});
  assert.equal(conn.snapshot(gw, 'role_r_0123456789abcdef').state, 'unavailable');
  assert.equal(conn.snapshot(gw, 'main').state, 'connected');
  conn.event({event: 'chat', payload: {runId: 'r2', sessionKey: 'agent:role_r_0123456789abcdef:asterhand:conv1', state: 'final', message: {stopReason: 'stop'}}});
  assert.equal(conn.snapshot(gw, 'role_r_0123456789abcdef').state, 'connected');
});

test('promptplugin injects host literal name + persona per role and omits default placeholder name', async () => {
  const root = await mkdtemp(join(tmpdir(), 'asterhand-prompt-multi-'));
  try {
    const pluginDir = join(root, 'plugin');
    await mkdtemp(join(root, 'p-')); // ensure root writable
    const {mkdir} = await import('node:fs/promises');
    await mkdir(pluginDir, {recursive: true});
    await copyFile(new URL('../internal/executor/promptplugin/index.mjs', import.meta.url), join(pluginDir, 'index.mjs'));
    for (const name of ['role.mjs', 'role.json']) {
      await copyFile(new URL('../internal/executor/chatbridge/' + name, import.meta.url), join(pluginDir, name));
    }

    const baseText = 'Base host policy';
    const plan = {
      version: 1,
      instance: 'inst_0123456789abcdef',
      text: baseText,
      digest: createHash('sha256').update(baseText).digest('hex'),
      application: {revision: 'default-chat-v2-0123456789abcdef', mode: 'append', state: 'pending'},
    };
    const policyPath = join(root, 'prompt-policy.json');
    const roleMapPath = join(root, 'role-map.json');
    const rolePromptsPath = join(root, 'role-prompts.json');
    await writeFile(policyPath, JSON.stringify(plan));
    await writeFile(roleMapPath, JSON.stringify({
      version: 1,
      gateway_epoch: 1,
      roles: {
        default: {role_id: 'default', agent_id: 'main', tools_enabled: true},
        r_0123456789abcdef: {role_id: 'r_0123456789abcdef', agent_id: 'role_r_0123456789abcdef', tools_enabled: false},
      },
    }));
    await writeFile(rolePromptsPath, JSON.stringify({
      version: 1,
      roles: {
        default: {role_id: 'default', name: '助手', name_default: true, persona: '', persona_revision: 'p0'},
        r_0123456789abcdef: {role_id: 'r_0123456789abcdef', name: '英语教练', name_default: false, persona: '只用英文回复', persona_revision: 'p1'},
      },
    }));

    const mod = await import(pathToFileURL(join(pluginDir, 'index.mjs')).href);
    const hooks = new Map();
    let statusHandler;
    mod.default.register({
      pluginConfig: {
        policyPath,
        roleMapPath,
        rolePromptsPath,
        toolsAllow: ['read_file'],
        roleToolsAllow: {default: ['read_file'], r_0123456789abcdef: []},
      },
      on(name, fn) { hooks.set(name, fn); },
      registerGatewayMethod(_name, fn) { statusHandler = fn; },
    });

    // Default role with name_default=true MUST NOT inject localized "助手"
    const defRes = hooks.get('before_prompt_build')({}, {sessionKey: 'agent:main:asterhand:conv_def_01234567', runId: 'run_def_0123456789'});
    assert.equal(defRes.appendSystemContext, baseText);
    assert.deepEqual(defRes.toolsAllow, ['read_file']);

    // Custom role gets literal host name + persona + empty toolsAllow
    const enSess = 'agent:role_r_0123456789abcdef:asterhand:conv_en_012345678';
    const enRun = 'run_en_0123456789ab';
    const enRes = hooks.get('before_prompt_build')({}, {sessionKey: enSess, runId: enRun});
    assert.ok(enRes.appendSystemContext.includes('英语教练'));
    assert.ok(enRes.appendSystemContext.includes('只用英文回复'));
    assert.deepEqual(enRes.toolsAllow, []);

    // Hot-updating role-prompts.json mid-turn MUST NOT break llm_input validation for already-started enRun!
    await writeFile(rolePromptsPath, JSON.stringify({
      version: 1,
      roles: {
        default: {role_id: 'default', name: '助手', name_default: true, persona: '', persona_revision: 'p0'},
        r_0123456789abcdef: {role_id: 'r_0123456789abcdef', name: '新名字', name_default: false, persona: '新人设', persona_revision: 'p2'},
      },
    }));
    hooks.get('llm_input')({runId: enRun, sessionId: 'sess-en', systemPrompt: 'Native\n' + enRes.appendSystemContext, tools: []}, {sessionKey: enSess});
    let observed;
    statusHandler({params: {instance: plan.instance, run: enRun, session: 'sess-en'}, respond(_ok, res) { observed = res.record; }});
    assert.equal(observed?.application?.state, 'applied');
  } finally {
    await rm(root, {recursive: true, force: true});
  }
});

test('mixed Gateway promptplugin and PromptMonitor enforce distinct per-role model/tools facts and revisions (R4-P2-6)', async () => {
  const root = await mkdtemp(join(tmpdir(), 'asterhand-mixed-prompt-'));
  try {
    const pluginDir = join(root, 'plugin');
    await mkdir(pluginDir, {recursive: true});
    await copyFile(new URL('../internal/executor/promptplugin/index.mjs', import.meta.url), join(pluginDir, 'index.mjs'));
    for (const name of ['role.mjs', 'role.json']) {
      await copyFile(new URL('../internal/executor/chatbridge/' + name, import.meta.url), join(pluginDir, name));
    }

    const defText = 'Base\n{"model":{"provider":"deepseek","model":"deepseek/deepseek-v4-pro"},"capabilities":{"tools_enabled":true}}\nMEDIA:./relative-name.png';
    const bText = 'Base\n{"model":{"provider":"deepseek","model":"deepseek/deepseek-flash"},"capabilities":{"tools_enabled":false}}';
    const defDigest = createHash('sha256').update(defText).digest('hex');
    const bDigest = createHash('sha256').update(bText).digest('hex');
    const defApp = {revision: 'default-chat-v2-' + defDigest.slice(0, 16), mode: 'append', state: 'pending'};
    const bApp = {revision: 'default-chat-v2-' + bDigest.slice(0, 16), mode: 'append', state: 'pending'};
    const instance = 'inst_mixed_0123456789';
    const policyPath = join(root, 'prompt-policy.json');
    const roleMapPath = join(root, 'role-map.json');
    await writeFile(policyPath, JSON.stringify({
      version: 1,
      instance,
      application: defApp,
      text: defText,
      digest: defDigest,
      roles: {
        default: {application: defApp, text: defText, digest: defDigest},
        r_0123456789abcdef: {application: bApp, text: bText, digest: bDigest},
      },
    }));
    await writeFile(roleMapPath, JSON.stringify({
      version: 1,
      gateway_epoch: 1,
      roles: {
        default: {role_id: 'default', agent_id: 'main', tools_enabled: true},
        r_0123456789abcdef: {role_id: 'r_0123456789abcdef', agent_id: 'role_r_0123456789abcdef', tools_enabled: false},
      },
    }));

    const mod = await import(pathToFileURL(join(pluginDir, 'index.mjs')).href);
    const hooks = new Map();
    let statusHandler;
    mod.default.register({
      pluginConfig: {
        policyPath,
        roleMapPath,
        toolsAllow: ['read_file'],
        roleToolsAllow: {default: ['read_file'], r_0123456789abcdef: []},
      },
      on(name, fn) { hooks.set(name, fn); },
      registerGatewayMethod(_name, fn) { statusHandler = fn; },
    });

    const monitor = new PromptMonitor(defApp, instance, async params => {
      let rec;
      statusHandler({params, respond(_ok, res) { rec = res.record; }});
      return rec;
    }, {default: defApp, r_0123456789abcdef: bApp});

    // Role B gets Model B, tools_enabled=false, NO MEDIA guidance, empty toolsAllow, and bApp revision applied!
    const bSess = 'agent:role_r_0123456789abcdef:asterhand:conv_b_0123456789';
    const bRun = 'run_b_mixed_012345678';
    monitor.begin(bRun, 'sess-b', 'r_0123456789abcdef');
    const bOut = hooks.get('before_prompt_build')({}, {sessionKey: bSess, runId: bRun});
    assert.ok(bOut.appendSystemContext.includes('deepseek/deepseek-flash'));
    assert.ok(bOut.appendSystemContext.includes('"tools_enabled":false'));
    assert.ok(!bOut.appendSystemContext.includes('MEDIA:./relative-name.png'));
    assert.deepEqual(bOut.toolsAllow, []);
    hooks.get('llm_input')({runId: bRun, sessionId: 'sess-b', systemPrompt: 'Native\n' + bOut.appendSystemContext, tools: []}, {sessionKey: bSess});
    const bStatus = await monitor.status(bRun, 'sess-b', true, 'r_0123456789abcdef');
    assert.equal(bStatus.state, 'applied');
    assert.equal(bStatus.revision, bApp.revision);

    // Default role gets Model A, tools_enabled=true, MEDIA guidance, and defApp revision applied!
    const defSess = 'agent:main:asterhand:conv_def_01234567';
    const defRun = 'run_def_mixed_0123456';
    monitor.begin(defRun, 'sess-def', 'default');
    const defOut = hooks.get('before_prompt_build')({}, {sessionKey: defSess, runId: defRun});
    assert.ok(defOut.appendSystemContext.includes('deepseek/deepseek-v4-pro'));
    assert.ok(defOut.appendSystemContext.includes('"tools_enabled":true'));
    assert.ok(defOut.appendSystemContext.includes('MEDIA:./relative-name.png'));
    assert.deepEqual(defOut.toolsAllow, ['read_file']);
    hooks.get('llm_input')({runId: defRun, sessionId: 'sess-def', systemPrompt: 'Native\n' + defOut.appendSystemContext, tools: [{name: 'read_file'}]}, {sessionKey: defSess});
    const defStatus = await monitor.status(defRun, 'sess-def', true, 'default');
    assert.equal(defStatus.state, 'applied');
    assert.equal(defStatus.revision, defApp.revision);
  } finally {
    await rm(root, {recursive: true, force: true});
  }
});
