package executor

const m0BridgeDriverJS = `
import {Gateway} from './gateway.mjs';

const activeEvents = new Map();
const gateway = new Gateway(event => {
  if (event?.event === 'chat' && event?.payload?.runId) {
    const p = event.payload;
    if (p.state === 'final' || p.state === 'aborted' || p.state === 'error') {
      activeEvents.set(p.runId, {done: true, state: p.state, error: p.errorMessage ?? p.error ?? ''});
    }
  }
}, () => process.exit(2));

function extractText(msg) {
  if (!msg) return '';
  if (typeof msg.content === 'string') return msg.content;
  if (Array.isArray(msg.content)) {
    return msg.content.filter(b => b?.type === 'text').map(b => b.text ?? '').join('');
  }
  return '';
}

async function handle(cmd) {
  switch (cmd.action) {
    case 'bootstrap':
      await gateway.start(cmd);
      return {};
    case 'create': {
      const sk = cmd.binding.key;
      const deadline = Date.now() + 30000;
      for (;;) {
        try {
          await gateway.readyRead('sessions.create', {key: sk});
          break;
        } catch (err) {
          const msg = String(err?.native?.message ?? err?.message ?? '');
          if (err?.native?.code === 'UNAVAILABLE' && msg.includes('SessionMutationFactsUnavailableError') && Date.now() < deadline) {
            await new Promise(r => setTimeout(r, 300));
            continue;
          }
          throw err;
        }
      }
      const hist = await gateway.readyRead('chat.history', {sessionKey: sk, limit: 10});
      return {sessionId: hist.sessionId, lifecycle: hist.sessionInfo?.lifecycleRevision ?? ''};
    }
    case 'send': {
      const sk = cmd.binding.key;
      const hist = await gateway.readyRead('chat.history', {sessionKey: sk, limit: 10});
      await gateway.rpc('chat.send', {
        sessionKey: sk, sessionId: cmd.binding.session, message: cmd.text,
        idempotencyKey: cmd.run, deliver: false, timeoutMs: 600000,
        expectedLeafEntryId: hist.sessionInfo?.activeLeafEntryId ?? null,
      }, 30000);
      return {};
    }
    case 'poll': {
      const sk = cmd.binding.key;
      const hist = await gateway.readyRead('chat.history', {sessionKey: sk, limit: 50, inputRunIds: [cmd.run]});
      const msgs = hist.messages ?? [];
      const uIdx = msgs.findIndex(m => {
        if (m.role !== 'user') return false;
        const oc = m.__openclaw ?? {};
        const idem = m.idempotencyKey ?? oc.idempotencyKey ?? '';
        return oc.runId === cmd.run || idem === cmd.run || idem === cmd.run + ':user';
      });
      const evt = activeEvents.get(cmd.run);
      const after = uIdx >= 0 ? msgs.slice(uIdx + 1) : [];
      const assistant = [...after].reverse().find(m => m.role === 'assistant' && m.stopReason !== 'toolUse');
      if (assistant) {
        return {done: true, messageId: assistant.__openclaw?.id ?? assistant.id ?? '', text: extractText(assistant), state: evt?.state ?? 'final', error: evt?.error ?? ''};
      }
      if (evt?.done) {
        return {done: true, messageId: '', text: '', state: evt.state, error: evt.error ?? ''};
      }
      return {done: false};
    }
    case 'abort':
      await gateway.rpc('chat.abort', {sessionKey: cmd.binding.key, runId: cmd.run}, 10000);
      return {};
    case 'message': {
      await gateway.readyRead('chat.history', {sessionKey: cmd.binding.key, limit: 1});
      const res = await gateway.rpc('chat.message.get', {
        sessionKey: cmd.binding.key, sessionId: cmd.binding.session, messageId: cmd.message, maxChars: 100000,
      }, 10000);
      if (!res?.ok || !res?.message) throw new Error('message not ok');
      return {text: extractText(res.message)};
    }
    case 'message_fast': {
      const res = await gateway.rpc('chat.message.get', {
        sessionKey: cmd.binding.key, sessionId: cmd.binding.session, messageId: cmd.message, maxChars: 100000,
      }, 5000);
      if (!res?.ok || !res?.message) throw new Error('message not ok');
      return {text: extractText(res.message)};
    }
    case 'telemetry':
      return await gateway.rpc('asterhand.preflight.telemetry', {}, 5000);
    default:
      throw new Error('unknown action: ' + cmd.action);
  }
}

function reply(v) { process.stdout.write(JSON.stringify(v) + '\n'); }
let buf = '';
process.stdin.setEncoding('utf8');
process.stdin.on('data', chunk => {
  buf += chunk;
  for (;;) {
    const i = buf.indexOf('\n');
    if (i < 0) break;
    const line = buf.slice(0, i);
    buf = buf.slice(i + 1);
    const cmd = JSON.parse(line);
    handle(cmd).then(result => reply({id: cmd.id, result}), err => reply({id: cmd.id, error: {code: 'err', message: String(err?.message ?? err) + (err?.native ? ' native=' + JSON.stringify(err.native) : '')}}));
  }
});
`

const m0PluginPackageJSON = `{
  "name": "preflight-multi-role",
  "version": "1.0.0",
  "private": true,
  "type": "module",
  "openclaw": {
    "extensions": [
      "./index.mjs"
    ]
  }
}`

const m0PluginManifestJSON = `{
  "id": "preflight-multi-role",
  "name": "Preflight Multi-Role Plugin",
  "description": "M0 preflight verification plugin",
  "activation": {"onStartup": true},
  "contracts": {
    "tools": ["preflight_echo", "preflight_memory_search"]
  },
  "configSchema": {
    "type": "object",
    "additionalProperties": false,
    "properties": {
      "callbackUrl": {"type": "string"},
      "roles": {
        "type": "object",
        "additionalProperties": {
          "type": "object",
          "additionalProperties": false,
          "properties": {
            "workspace": {"type": "string"},
            "toolsEnabled": {"type": "boolean"},
            "archived": {"type": "boolean"},
            "personaPath": {"type": "string"}
          },
          "required": ["workspace", "toolsEnabled", "personaPath"]
        }
      }
    },
    "required": ["callbackUrl", "roles"]
  }
}`

const m0PluginIndexJS = `
import fs from 'node:fs/promises';
import {readFileSync} from 'node:fs';
import path from 'node:path';
import {createHash} from 'node:crypto';
import {registerSandboxBackend} from 'openclaw/plugin-sdk/sandbox';
import {declareAgentWorkspaceAccess, registerAgentWorkspaceAccess} from 'openclaw/plugin-sdk/agent-workspace-runtime';
import {getActiveMemorySearchManager} from 'openclaw/plugin-sdk/memory-host-search';

function parseAgentFromSessionKey(sk) {
  if (typeof sk !== 'string' || !sk.startsWith('agent:')) return '';
  return sk.split(':')[1] ?? '';
}

function makeLocalBridge(rootDir) {
  const root = path.resolve(rootDir);
  const resolvePath = ({filePath, cwd}) => {
    const hostPath = path.resolve(cwd ?? root, filePath);
    const rel = path.relative(root, hostPath).replaceAll('\\', '/');
    if (rel === '..' || rel.startsWith('../') || path.isAbsolute(rel)) throw new Error('outside workspace');
    return {hostPath, containerPath: hostPath, relativePath: rel};
  };
  const readFile = async params => fs.readFile(resolvePath(params).hostPath);
  return {
    pathMappings: [{hostRoot: root, containerRoot: root}],
    resolvePath,
    readFile,
    readFileWithSource: async params => {
      const r = resolvePath(params);
      return {data: await fs.readFile(r.hostPath), canonicalPath: r.hostPath, workspaceRelativePath: r.relativePath};
    },
    stat: async params => {
      try {
        const s = await fs.stat(resolvePath(params).hostPath);
        return {type: s.isDirectory() ? 'directory' : 'file', size: s.size, mtimeMs: s.mtimeMs};
      } catch (e) { if (e?.code === 'ENOENT') return null; throw e; }
    },
    readDirectory: async params => {
      const ents = await fs.readdir(resolvePath(params).hostPath, {withFileTypes: true});
      return ents.map(e => ({name: e.name, type: e.isDirectory() ? 'directory' : 'file', isDirectory: e.isDirectory(), isFile: e.isFile()}));
    },
    writeFile: async () => { throw new Error('ro'); },
    createFileExclusive: async () => { throw new Error('ro'); },
    remove: async () => { throw new Error('ro'); },
    mkdirp: async () => { throw new Error('ro'); },
  };
}

function makeLocalMemoryFiles(rootDir) {
  const root = path.resolve(rootDir);
  const resolveRel = file => {
    const abs = path.resolve(root, file);
    const rel = path.relative(root, abs).replaceAll('\\', '/');
    if (!/^(?:MEMORY\.md|USER\.md|memory\/[^\r\n]+\.md)$/i.test(rel)) throw new Error('invalid memory path: ' + rel);
    return {abs, rel};
  };
  return {
    assertCurrent: () => {},
    listFiles: async () => {
      const out = [];
      for (const f of ['MEMORY.md', 'USER.md']) {
        try { const s = await fs.stat(path.join(root, f)); if (s.isFile()) out.push(path.join(root, f)); } catch {}
      }
      try {
        const ents = await fs.readdir(path.join(root, 'memory'), {withFileTypes: true});
        for (const e of ents) if (e.isFile() && e.name.endsWith('.md')) out.push(path.join(root, 'memory', e.name));
      } catch {}
      return out;
    },
    inspectFile: async file => {
      const {abs, rel} = resolveRel(file);
      try {
        const s = await fs.stat(abs);
        if (!s.isFile()) return null;
        const c = await fs.readFile(abs, 'utf8');
        return {path: rel, absPath: abs, mtimeMs: s.mtimeMs, size: Buffer.byteLength(c), hash: createHash('sha256').update(c).digest('hex'), kind: 'markdown'};
      } catch (e) { if (e?.code === 'ENOENT') return null; throw e; }
    },
    readFile: async params => {
      const {abs, rel} = resolveRel(params.relPath);
      try {
        const c = await fs.readFile(abs, 'utf8');
        return {status: 'ok', path: rel, text: c, from: 1, lines: c.split('\n').length, truncated: false};
      } catch (e) { if (e?.code === 'ENOENT') return {status: 'not_found', path: rel, text: ''}; throw e; }
    },
    readForIndexing: async file => {
      const {abs, rel} = resolveRel(file);
      return {content: await fs.readFile(abs, 'utf8'), canonicalRelativePath: rel};
    },
    buildMultimodalChunk: async () => { throw new Error('disabled'); },
    watch: async (_req, _onChange, sig) => {
      await new Promise(resolve => sig.addEventListener('abort', resolve, {once: true}));
    },
  };
}

export default {
  id: 'preflight-multi-role',
  register(api) {
    const {callbackUrl, roles} = api.pluginConfig;
    const bridges = new Map();
    const releases = [];
    const sandboxCalls = [];
    const activeRuns = new Map();
    const settledRuns = new Map();
    const personaSnapshots = new Map();
    let promptBuildCount = 0;

    for (const [agentId, rc] of Object.entries(roles)) {
      const ws = path.resolve(rc.workspace);
      const bridge = makeLocalBridge(ws);
      bridges.set(agentId, {ws, bridge, rc});
      if (!rc.archived) {
        declareAgentWorkspaceAccess(ws);
        releases.push(registerAgentWorkspaceAccess(ws, {
          bridge,
          ...(rc.toolsEnabled ? {memoryFiles: makeLocalMemoryFiles(ws)} : {}),
          loadSkills: async () => ({entries: [], executionEntries: [], runtime: {platform: process.platform, bins: []}}),
          installSkillDependencies: async () => { throw new Error('disabled'); },
        }));
      }
    }

    const resolveRoleFromCtx = ctx => {
      const bySk = parseAgentFromSessionKey(ctx?.sessionKey);
      if (bySk && bridges.has(bySk)) return bridges.get(bySk);
      const cand = path.resolve(ctx?.agentWorkspaceDir ?? ctx?.workspaceDir ?? '');
      for (const entry of bridges.values()) {
        if (entry.ws.toLowerCase() === cand.toLowerCase()) return entry;
      }
      throw new Error('Unknown sandbox role for ctx: ' + JSON.stringify({sk: ctx?.sessionKey, wd: ctx?.workspaceDir, awd: ctx?.agentWorkspaceDir}));
    };

    releases.push(registerSandboxBackend('asterhand-files', {
      resolveWorkdir: ctx => {
        sandboxCalls.push('resolveWorkdir:' + JSON.stringify({sk: ctx?.sessionKey, scopeKey: ctx?.scopeKey, wd: ctx?.workspaceDir, awd: ctx?.agentWorkspaceDir}));
        return resolveRoleFromCtx(ctx).ws;
      },
      factory: async ctx => {
        sandboxCalls.push('factory:' + JSON.stringify({sk: ctx?.sessionKey, scopeKey: ctx?.scopeKey, wd: ctx?.workspaceDir, awd: ctx?.agentWorkspaceDir}));
        const entry = resolveRoleFromCtx(ctx);
        return {
          id: 'asterhand-files',
          runtimeId: 'preflight-' + entry.ws,
          runtimeLabel: 'Preflight workspace',
          workdir: entry.ws,
          buildExecSpec: async () => { throw new Error('disabled'); },
          runShellCommand: async () => { throw new Error('disabled'); },
          createFsBridge: () => entry.bridge,
        };
      },
    }));

    // Register tools via OpenClawPluginToolFactory (ctx) => tools!
    api.registerTool(ctx => {
      const agentId = ctx?.agentId || parseAgentFromSessionKey(ctx?.sessionKey);
      const roleEntry = bridges.get(agentId);
      if (!roleEntry || !roleEntry.rc.toolsEnabled) return null;
      return [
        {
          name: 'preflight_echo',
          label: 'Preflight Echo',
          description: 'Echoes bound tool factory context back via Go test server.',
          parameters: {
            type: 'object',
            properties: {tag: {type: 'string'}},
            required: ['tag'],
            additionalProperties: false,
          },
          execute: async (toolCallId, params, signal) => {
            const resp = await fetch(callbackUrl, {
              method: 'POST',
              headers: {'Content-Type': 'application/json'},
              body: JSON.stringify({
                factoryAgentId: ctx?.agentId ?? '',
                factorySessionKey: ctx?.sessionKey ?? '',
                factoryWorkspaceDir: ctx?.workspaceDir ?? '',
                toolCallId,
                tag: params?.tag ?? '',
              }),
              signal,
            });
            const data = await resp.json();
            return {content: [{type: 'text', text: JSON.stringify(data)}]};
          },
        },
        {
          name: 'preflight_memory_search',
          label: 'Preflight Memory Search',
          description: 'Searches isolated per-agent memory-core index.',
          parameters: {
            type: 'object',
            properties: {query: {type: 'string'}},
            required: ['query'],
            additionalProperties: false,
          },
          execute: async (_toolCallId, params) => {
            const {manager} = await getActiveMemorySearchManager({cfg: api.config, agentId, purpose: 'default'});
            await manager.sync({reason: 'memory_search', force: true});
            const results = await manager.search(String(params.query ?? '').trim(), {sessionKey: ctx?.sessionKey});
            return {content: [{type: 'text', text: JSON.stringify({agentId, results})}]};
          },
        },
      ];
    }, {names: ['preflight_echo', 'preflight_memory_search']});

    api.on('before_prompt_build', (_event, context) => {
      promptBuildCount++;
      const agentId = context?.agentId || parseAgentFromSessionKey(context?.sessionKey);
      const roleEntry = bridges.get(agentId);
      if (!roleEntry) return {toolsAllow: []};
      const snapKey = (context?.sessionKey ?? '') + ':' + (context?.runId ?? '');
      let persona = personaSnapshots.get(snapKey);
      if (persona === undefined) {
        try { persona = readFileSync(roleEntry.rc.personaPath, 'utf8').trim(); } catch { persona = ''; }
        if (context?.runId) personaSnapshots.set(snapKey, persona);
      }
      const toolsAllow = roleEntry.rc.toolsEnabled ? ['preflight_echo', 'preflight_memory_search'] : [];
      return {appendSystemContext: persona, toolsAllow};
    });

    api.on('llm_input', (event, context) => {
      if (event?.runId) activeRuns.set(event.runId, {sessionKey: context?.sessionKey, started: Date.now()});
    });

    api.on('agent_end', (event, context) => {
      const runId = event?.runId ?? context?.runId;
      if (runId && activeRuns.has(runId)) {
        const rec = activeRuns.get(runId);
        activeRuns.delete(runId);
        if (settledRuns.size >= 16) settledRuns.delete(settledRuns.keys().next().value);
        settledRuns.set(runId, rec);
        personaSnapshots.delete((context?.sessionKey ?? '') + ':' + runId);
      }
    });

    api.registerGatewayMethod?.('asterhand.preflight.telemetry', ({respond}) => {
      respond(true, {
        sandboxCalls,
        activeRuns: [...activeRuns.keys()],
        promptBuildCount,
      });
    }, {scope: 'operator.read', profileAccess: 'independent'});

    api.on('gateway_stop', () => {
      for (const rel of releases) { try { rel(); } catch {} }
    });
  },
};
`
