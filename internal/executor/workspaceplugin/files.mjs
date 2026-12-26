import {platformTools} from './platform-normalize.mjs';
import path from 'node:path';
import {attachmentIDPattern} from './attachment.mjs';
import {normalizePDFArgs, normalizeImageArgs} from './media-normalize.mjs';
import {normalizeWebSearchArgs, normalizeWebFetchArgs} from './web-normalize.mjs';

export const allowedTools = Object.freeze([
  'read_file',
  'write_file',
  'edit_file',
  'apply_file_patch',
  'list_dir',
  'search_files',
  'memory_search',
  'memory_get',
  'progress_card',
  'exec_command',
  'process_control',
  'web_search',
  'web_fetch',
  'read_pdf',
  'read_image',
  'materialize_attachment',
  ...platformTools,
]);

export function toolsForTurn(policy) {
  if (!policy.chat) return [];
  if (policy.remote && !policy.execute) return ['memory_search', 'memory_get', 'read_file', 'write_file', 'edit_file'];
  if (policy.delegation_depth) return allowedTools.filter(tool => !['nodes_list', 'node_chat_send'].includes(tool));
  return [...allowedTools];
}

export function coded(code, message) {
  return Object.assign(new Error(message), {code});
}

export function errorCode(error, fallback = 'invalid_request') {
  const code = error?.code;
  if (code === 'ENOENT') return 'not_found';
  if (typeof code === 'string' && /^[a-z0-9_]+$/.test(code)) return code;
  return fallback;
}

export function createTracker() {
  const pending = new Set();
  let closed = false;
  return {
    track(promise) {
      if (closed) throw coded('call_closed', 'Workspace call is already closing');
      const tracked = Promise.resolve(promise).finally(() => pending.delete(tracked));
      pending.add(tracked);
      return tracked;
    },
    close() {
      closed = true;
    },
    async drain() {
      while (pending.size > 0) {
        await Promise.allSettled([...pending]);
      }
    },
  };
}

const driveAbsolute = /^[a-z]:\//i;
const reservedReadName = /^(?:con|prn|aux|nul|conin\$|conout\$|(?:com|lpt)[1-9¹²³])(?:\.|$)/i;

function normalizeReadPath(raw, workspace, userHome, allowEmpty) {
  const invalidPath = () => coded('invalid_path', 'Invalid read path');
  if (typeof raw !== 'string' || !raw.isWellFormed() || Buffer.byteLength(raw) > 1024 || /[\x00-\x1f\x7f]/u.test(raw)) {
    throw invalidPath();
  }
  if (raw === '' || raw === '.') {
    if (allowEmpty) return '';
    throw invalidPath();
  }
  const slashed = raw.replaceAll('\\', '/');
  const drive = driveAbsolute.test(slashed);
  const tail = drive ? slashed.slice(3) : slashed;
  if (slashed.startsWith('//') || tail.includes(':') ||
      (path.sep === '\\' && slashed.startsWith('/')) ||
      tail.split('/').some(part => part !== '.' && part !== '..' &&
        (reservedReadName.test(part) || /[. ]$|[<>"|?*]/u.test(part)))) {
    throw invalidPath();
  }
  let absolute;
  if (slashed.startsWith('~')) {
    if ((slashed !== '~' && !slashed.startsWith('~/')) || typeof userHome !== 'string' || !path.isAbsolute(userHome)) {
      throw invalidPath();
    }
    absolute = path.join(userHome, slashed.slice(2));
  } else {
    absolute = path.resolve(workspace, slashed);
  }
  const rel = path.relative(workspace, absolute).replaceAll('\\', '/');
  if (rel === '' && !allowEmpty) throw invalidPath();
  return rel === '..' || rel.startsWith('../') || path.isAbsolute(rel)
    ? absolute.replaceAll('\\', '/')
    : rel;
}

export function normalizeReadFileArgs(params, sealedPath) {
  const normalized = {...params, path: sealedPath || '.'};
  delete normalized.file_path;
  return normalized;
}

const deniedWrite = async () => {
  throw coded('missing_call_identity', 'Unscoped workspace write is disabled');
};

const toDirectoryEntry = item => ({
  name: path.basename(item.path),
  type: item.type,
  isDirectory: item.type === 'directory',
  isFile: item.type === 'file',
  size: item.size,
  mtimeMs: item.mtimeMs,
});

function createSealedReadBridge(workspace, request, callId, tracker, sealedPath) {
  if (!callId || !tracker || typeof sealedPath !== 'string') throw coded('missing_call_identity', 'Missing call identity');
  const hostPath = path.resolve(workspace, sealedPath);
  const relativePath = path.isAbsolute(sealedPath) ? '' : sealedPath;
  // SDK path normalization must not widen or rewrite a single-target call.
  const params = {id: callId, path: sealedPath};
  const readFile = () => tracker.track(request('read', params).then(b64 => Buffer.from(b64, 'base64')));
  return {
    pathMappings: [{hostRoot: workspace, containerRoot: workspace}],
    resolvePath: () => ({hostPath, containerPath: hostPath, relativePath}),
    readFile,
    readFileWithSource: async () => ({data: await readFile(), canonicalPath: hostPath, workspaceRelativePath: relativePath}),
    stat: () => tracker.track(request('stat', params)),
    readDirectory: () => tracker.track(request('list', params).then(items => items.map(toDirectoryEntry))),
    writeFile: deniedWrite,
    createFileExclusive: deniedWrite,
    remove: deniedWrite,
    mkdirp: deniedWrite,
  };
}

function requestErrorHint({error, hint}) {
  if (error === 'worktree_busy' && typeof hint === 'string' && /^dev_node_[ABC]$/.test(hint)) {
    return ` Development node ${hint.at(-1)} holds this worktree for writing. Tell the user which node holds it. Do not retry automatically.`;
  }
  if (hint === 'searxng_json_required') return ' Enable search.formats: [json] in the SearXNG instance.';
  if (['missing_api_key', 'endpoint_not_configured'].includes(error)) return ' Configure the web search provider in Settings → Assistant.';
  return '';
}

export function fileClient(config) {
  const workspace = path.resolve(config.workspace);
  const endpoint = new URL(config.endpoint);
  const rawToken = typeof config.token === 'string' ? config.token.trim() : '';
  const tokenEnvMatch = rawToken.match(/^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$/);
  const token = tokenEnvMatch
    ? String(process.env[tokenEnvMatch[1]] ?? '').trim()
    : rawToken && !rawToken.startsWith('${')
      ? rawToken
      : String(process.env.ASTERHAND_WORKSPACE_TOKEN ?? '').trim();
  if (endpoint.protocol !== 'http:' || endpoint.hostname !== '127.0.0.1' || !token || !config.policy) {
    throw new Error('Invalid private workspace service');
  }
  const envelope = {};
  if (Number.isInteger(config.gatewayEpoch) && config.gatewayEpoch > 0) envelope.gateway_epoch = config.gatewayEpoch;
  if (typeof config.roleId === 'string' && config.roleId) envelope.role_id = config.roleId;
  if (typeof config.agentId === 'string' && config.agentId) envelope.agent_id = config.agentId;
  if (typeof config.workspaceId === 'string' && config.workspaceId) envelope.workspace_id = config.workspaceId;
  const request = async (action, payload = {}, timeoutMs = 12000, signal = undefined) => {
    const timeoutSignal = AbortSignal.timeout(timeoutMs);
    const fetchSignal = signal ? AbortSignal.any([signal, timeoutSignal]) : timeoutSignal;
    const response = await fetch(endpoint, {
      method: 'POST',
      headers: {'Content-Type': 'application/json', Authorization: `Bearer ${token}`},
      body: JSON.stringify({...envelope, action, ...payload}),
      signal: fetchSignal,
    });
    if (response.status === 429) throw coded('busy', 'Workspace bridge is busy');
    if (!response.ok) throw coded('service_unavailable', 'Workspace service unavailable');
    const result = await response.json();
    if (result.error) {
      const hint = requestErrorHint(result);
      throw Object.assign(new Error(`Workspace: ${result.error}${hint}`), {
        code: result.error === 'not_found' ? 'ENOENT' : result.error,
      });
    }
    return result.value;
  };
  const resolvePath = ({filePath, cwd}) => {
    if (typeof filePath !== 'string' || /[\x00-\x1f]/u.test(filePath)) {
      throw coded('invalid_path', 'Invalid workspace path');
    }
    const hostPath = path.resolve(cwd ?? workspace, filePath);
    const relativePath = path.relative(workspace, hostPath).replaceAll('\\', '/');
    if (relativePath === '..' || relativePath.startsWith('../') || path.isAbsolute(relativePath)) {
      throw coded('outside_workspace', 'Path outside workspace');
    }
    // Go rechecks each component and pins real directory/file identities.
    return {hostPath, containerPath: hostPath, relativePath};
  };
  const location = params => resolvePath(params).relativePath;
  const resolveReadPath = (rawPath, {allowEmpty = false} = {}) => normalizeReadPath(rawPath, workspace, config.userHome, allowEmpty);
  const bootstrapBridge = {
    pathMappings: [{hostRoot: workspace, containerRoot: workspace}],
    resolvePath,
    readFile: async params => Buffer.from(await request('read', {id: '', bootstrap: true, path: location(params)}), 'base64'),
    readFileWithSource: async params => ({
      data: await bootstrapBridge.readFile(params),
      canonicalPath: resolvePath(params).hostPath,
      workspaceRelativePath: location(params),
    }),
    stat: params => request('stat', {id: '', bootstrap: true, path: location(params)}),
    readDirectory: async params => (await request('list', {id: '', bootstrap: true, path: location(params)})).map(toDirectoryEntry),
    writeFile: deniedWrite,
    createFileExclusive: deniedWrite,
    remove: deniedWrite,
    mkdirp: deniedWrite,
  };
  const createBridge = (callId, tracker) => {
    if (!callId || !tracker) throw coded('missing_call_identity', 'Missing call identity');
    const readFile = params => tracker.track(
      request('read', {id: callId, path: location(params)}).then(b64 => Buffer.from(b64, 'base64')),
    );
    return {
      pathMappings: [{hostRoot: workspace, containerRoot: workspace}],
      resolvePath,
      readFile,
      readFileWithSource: async params => ({
        data: await readFile(params),
        canonicalPath: resolvePath(params).hostPath,
        workspaceRelativePath: location(params),
      }),
      stat: params => tracker.track(request('stat', {id: callId, path: location(params)})),
      readDirectory: params => tracker.track(
        request('list', {id: callId, path: location(params)}).then(items => items.map(toDirectoryEntry)),
      ),
      writeFile: params => tracker.track(
        request('write', {id: callId, path: location(params), data: Buffer.from(params.data).toString('base64')}),
      ),
      createFileExclusive: params => tracker.track(
        request('create', {id: callId, path: location(params), data: Buffer.from(params.data).toString('base64')}),
      ),
      remove: params => tracker.track(request('remove', {id: callId, path: location(params)})),
      mkdirp: params => tracker.track(request('mkdir', {id: callId, path: location(params)})),
    };
  };
  const createReadBridge = (callId, tracker, sealedPath) => createSealedReadBridge(workspace, request, callId, tracker, sealedPath);
  return {workspace, request, bootstrapBridge, createBridge, createReadBridge, resolveReadPath, relative: filePath => location({filePath})};
}

export function callScope(tool, params, relative, resolveReadPath = relative) {
  const raw = params && typeof params === 'object' ? params : {};
  if (platformTools.includes(tool)) return {path: '', targets: [], new_bytes: 0, progress: []};
  if (tool === 'web_search' || tool === 'web_fetch') {
    (tool === 'web_search' ? normalizeWebSearchArgs : normalizeWebFetchArgs)(raw);
    return {path: '', targets: [], new_bytes: 0, progress: []};
  }
  if (tool === 'read_pdf') {
    const mediaArgs = normalizePDFArgs(raw, resolveReadPath);
    return {path: mediaArgs.path, targets: [], new_bytes: 0, progress: [], mediaArgs};
  }
  if (tool === 'read_image') {
    const mediaArgs = normalizeImageArgs(raw, resolveReadPath);
    const targets = mediaArgs.paths.map(path => ({path}));
    return {path: '', targets, new_bytes: 0, progress: [], mediaArgs};
  }
  if (tool === 'materialize_attachment') {
    if (Object.keys(raw).length !== 1 || !Object.hasOwn(raw, 'attachment_id') ||
        typeof raw.attachment_id !== 'string' || !attachmentIDPattern.test(raw.attachment_id)) {
      throw coded('invalid_request', 'Expected a single attachment_id from the file metadata');
    }
    return {path: raw.attachment_id, targets: [], new_bytes: 0, progress: []};
  }
  if (tool === 'read_file') {
    const file = resolveReadPath(raw.path ?? raw.file_path);
    if (!file) throw coded('invalid_path', 'Missing file path');
    return {path: file, targets: [], new_bytes: 0, progress: []};
  }
  if (tool === 'list_dir') {
    return {path: resolveReadPath(raw.path ?? raw.file_path ?? '.', {allowEmpty: true}), targets: [], new_bytes: 0, progress: []};
  }
  if (tool === 'search_files') {
    if (typeof raw.query !== 'string' || !raw.query) throw coded('invalid_request', 'Missing search query');
    return {path: resolveReadPath(raw.path ?? '.', {allowEmpty: true}), targets: [], new_bytes: 0, progress: []};
  }
  if (tool === 'memory_get') {
    const file = relative(raw.path);
    if (!/^(?:MEMORY\.md|USER\.md|memory\/[^\r\n]+\.md)$/i.test(file)) {
      throw coded('invalid_path', 'Memory path is not authorized');
    }
    return {path: file, targets: [], new_bytes: 0, progress: []};
  }
  if (tool === 'memory_search') {
    if (typeof raw.query !== 'string' || !raw.query.trim()) throw coded('invalid_request', 'Missing memory query');
    return {path: '', targets: [], new_bytes: 0, progress: []};
  }
  if (tool === 'progress_card') {
    const progress = Array.isArray(raw.plan)
      ? raw.plan.map(item => ({step: String(item?.step ?? ''), status: String(item?.status ?? '')}))
      : [];
    return {path: '', targets: [], new_bytes: 0, progress};
  }
  if (tool === 'exec_command') {
    const command = typeof raw.command === 'string' ? raw.command.trim() : '';
    if (!command) throw coded('invalid_command', 'Command is required');
    return {path: '', targets: [], new_bytes: 0, progress: []};
  }
  if (tool === 'process_control') {
    const action = typeof raw.action === 'string' ? raw.action.trim() : '';
    if (!['poll', 'status', 'log', 'list', 'kill'].includes(action)) {
      throw coded('invalid_action', `Unsupported process action: ${action}`);
    }
    const rawSessionId = raw.sessionId ?? raw.session_id;
    const sessionId = typeof rawSessionId === 'string' ? rawSessionId.trim() : '';
    if (action !== 'list' && !sessionId) {
      throw coded('invalid_session', 'Session ID is required');
    }
    return {path: '', targets: [], new_bytes: 0, progress: []};
  }
  const targets = [];
  let newBytes = 0;
  if (tool === 'write_file') {
    const file = relative(raw.path ?? raw.file_path);
    if (!file) throw coded('invalid_path', 'Missing file path');
    targets.push({path: file});
    newBytes = Buffer.byteLength(String(raw.content ?? ''));
  } else if (tool === 'edit_file') {
    const file = relative(raw.path ?? raw.file_path);
    if (!file) throw coded('invalid_path', 'Missing file path');
    targets.push({path: file});
    newBytes = Buffer.byteLength(JSON.stringify(raw));
  } else if (tool === 'apply_file_patch') {
    if (typeof raw.input !== 'string' || Buffer.byteLength(raw.input) > 2 * 1024 * 1024) {
      throw coded('batch_limit', 'Patch limit');
    }
    const lines = raw.input.replaceAll('\r\n', '\n').trim().split('\n');
    if (lines[0] !== '*** Begin Patch' || lines.at(-1) !== '*** End Patch') {
      throw coded('invalid_patch', 'Invalid patch envelope');
    }
    for (const line of lines) {
      const match = /^\*\*\* (Add File|Update File|Delete File|Move to): (.+)$/.exec(line);
      if (match) {
        if (match[1] === 'Move to' && targets.length) targets.at(-1).remove = true;
        const target = relative(match[2]);
        if (!target) throw coded('invalid_path', 'Invalid patch target');
        targets.push({path: target, ...(match[1] === 'Delete File' ? {remove: true} : {})});
      }
    }
    if (!targets.length) throw coded('invalid_patch', 'Patch has no targets');
    newBytes = Buffer.byteLength(raw.input);
  } else {
    throw coded('unsupported_tool', `Unsupported workspace tool: ${tool}`);
  }
  if (targets.length > 32 || new Set(targets.map(value => value.path.toLowerCase())).size !== targets.length) {
    throw coded('duplicate_target', 'Invalid target set');
  }
  return {path: '', targets, new_bytes: newBytes, progress: []};
}
