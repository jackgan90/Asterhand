import path from 'node:path';

export const MAX_SUMMARY_UNITS = 96;
export const MAX_SUMMARY_BYTES = 240;

const encoder = new TextEncoder();
const validKinds = new Set(['path', 'patch', 'query', 'url', 'command', 'process', 'platform', 'none']);

export const toolDisplaySpecs = Object.freeze({
  read_file: Object.freeze({
    kind: 'path',
    pathParams: Object.freeze(['path']),
    aliasParams: Object.freeze(['file_path']),
    rangeParams: Object.freeze(['offset', 'limit']),
  }),
  read_pdf: Object.freeze({
    kind: 'path',
    pathParams: Object.freeze(['path']),
    aliasParams: Object.freeze(['file_path']),
    pagesParam: 'pages',
  }),
  read_image: Object.freeze({
    kind: 'path',
    pathParams: Object.freeze(['path']),
    aliasParams: Object.freeze(['file_path']),
    pathsParam: 'paths',
    maxTargets: 3,
  }),
  materialize_attachment: Object.freeze({kind: 'none'}),
  write_file: Object.freeze({
    kind: 'path',
    pathParams: Object.freeze(['path']),
    aliasParams: Object.freeze(['file_path']),
  }),
  edit_file: Object.freeze({
    kind: 'path',
    pathParams: Object.freeze(['path']),
    aliasParams: Object.freeze(['file_path']),
  }),
  apply_file_patch: Object.freeze({
    kind: 'patch',
    patchParam: 'input',
    maxTargets: 3,
  }),
  list_dir: Object.freeze({
    kind: 'path',
    pathParams: Object.freeze(['path']),
    aliasParams: Object.freeze(['file_path']),
    defaultPath: '.',
  }),
  search_files: Object.freeze({
    kind: 'query',
    queryParam: 'query',
    pathParam: 'path',
  }),
  memory_search: Object.freeze({
    kind: 'query',
    queryParam: 'query',
    scopeParam: 'corpus',
    defaultScope: 'memory',
  }),
  memory_get: Object.freeze({
    kind: 'path',
    pathParams: Object.freeze(['path']),
    rangeParams: Object.freeze(['from', 'lines']),
  }),
  web_search: Object.freeze({kind: 'query', queryParam: 'query'}),
  web_fetch: Object.freeze({kind: 'url', urlParam: 'url'}),
  local_commands_list: Object.freeze({kind: 'platform', queryParam: 'query'}),
  local_command_run: Object.freeze({kind: 'platform', primaryParam: 'command_id'}),
  local_command_run_status: Object.freeze({kind: 'platform', primaryParam: 'command_id', secondaryParam: 'run_id', actionParam: 'action'}),
  coding_harnesses_list: Object.freeze({kind: 'platform', primaryParam: 'harness_id'}),
  coding_workers_list: Object.freeze({kind: 'platform', primaryParam: 'worker_id', pathParam: 'workspace_root'}),
  coding_worker_create: Object.freeze({kind: 'platform', primaryParam: 'harness_id', secondaryParam: 'alias', pathParam: 'workspace_root'}),
  coding_worker_send: Object.freeze({kind: 'platform', primaryParam: 'worker_id', secondaryParam: 'turn_id', actionParam: 'action'}),
  coding_worker_wait: Object.freeze({kind: 'platform', primaryParam: 'turn_id', secondaryParam: 'worker_id', actionParam: 'action'}),
  nodes_list: Object.freeze({kind: 'platform'}),
  node_chat_send: Object.freeze({kind: 'platform', primaryParam: 'target_node_id'}),
  progress_card: Object.freeze({kind: 'none'}),
  exec_command: Object.freeze({
    kind: 'command',
    commandParam: 'command',
  }),
  process_control: Object.freeze({
    kind: 'process',
    actionParam: 'action',
    sessionParam: 'sessionId',
  }),
});

export const legacyToolAliases = Object.freeze({
  read: 'read_file',
  write: 'write_file',
  edit: 'edit_file',
  apply_patch: 'apply_file_patch',
  ls: 'list_dir',
});

export function resolveToolDisplaySpec(toolName) {
  if (typeof toolName !== 'string' || !toolName) return null;
  if (Object.hasOwn(toolDisplaySpecs, toolName)) return toolDisplaySpecs[toolName];
  if (Object.hasOwn(legacyToolAliases, toolName)) return toolDisplaySpecs[legacyToolAliases[toolName]] ?? null;
  return null;
}

export function validateToolDisplaySpec(tool) {
  const errors = [];
  if (!tool || typeof tool !== 'object' || typeof tool.name !== 'string' || !tool.name) {
    return {ok: false, errors: ['missing tool name']};
  }
  const display = tool.display;
  if (!display || typeof display !== 'object' || Array.isArray(display)) {
    errors.push(`missing display spec on ${tool.name}`);
    return {ok: false, errors};
  }
  if (!validKinds.has(display.kind)) {
    errors.push(`invalid display kind "${String(display.kind)}" on ${tool.name}`);
  }
  const expected = Object.hasOwn(toolDisplaySpecs, tool.name) ? toolDisplaySpecs[tool.name] : null;
  if (!expected) {
    errors.push(`unregistered display spec for ${tool.name}`);
  } else if (JSON.stringify(display) !== JSON.stringify(expected)) {
    errors.push(`display spec mismatch for ${tool.name}`);
  }
  const props = tool.parameters?.properties;
  if (!props || typeof props !== 'object' || Array.isArray(props)) {
    errors.push(`missing schema properties for ${tool.name}`);
    return {ok: false, errors};
  }
  const schemaParams = [
    ...(Array.isArray(display.pathParams) ? display.pathParams : []),
    ...(Array.isArray(display.rangeParams) ? display.rangeParams : []),
    display.pagesParam,
    display.pathsParam,
    display.patchParam,
    display.queryParam,
    display.urlParam,
    display.pathParam,
    display.scopeParam,
    display.commandParam,
    display.actionParam,
    display.sessionParam,
    display.primaryParam,
    display.secondaryParam,
  ].filter(name => typeof name === 'string' && name.length > 0);
  for (const paramName of schemaParams) {
    if (!Object.hasOwn(props, paramName)) {
      errors.push(`unknown display param "${paramName}" on ${tool.name}`);
    }
  }
  if (display.pathsParam && (props[display.pathsParam]?.type !== 'array' ||
      !Number.isInteger(display.maxTargets) || display.maxTargets < 1)) {
    errors.push(`invalid path list display on ${tool.name}`);
  }
  if (display.pagesParam && props[display.pagesParam]?.type !== 'string') {
    errors.push(`invalid page display on ${tool.name}`);
  }
  return {ok: errors.length === 0, errors};
}

function charUnits(ch) {
  return ch.codePointAt(0) > 0x2e7f ? 2 : 1;
}

function measureUnits(text) {
  let total = 0;
  for (const ch of text) total += charUnits(ch);
  return total;
}

function truncateText(text, maxUnits = MAX_SUMMARY_UNITS, maxBytes = MAX_SUMMARY_BYTES) {
  if (measureUnits(text) <= maxUnits && encoder.encode(text).length <= maxBytes) return text;
  const suffix = '…';
  const suffixBytes = encoder.encode(suffix).length;
  let units = 0;
  let out = '';
  for (const ch of text) {
    const nextUnits = units + charUnits(ch);
    const next = out + ch;
    if (nextUnits + 1 > maxUnits || encoder.encode(next).length + suffixBytes > maxBytes) {
      return out + suffix;
    }
    out = next;
    units = nextUnits;
  }
  return out;
}

function clampPath(text, maxUnits = MAX_SUMMARY_UNITS, maxBytes = MAX_SUMMARY_BYTES) {
  if (measureUnits(text) <= maxUnits && encoder.encode(text).length <= maxBytes) return text;
  const rangeMatch = /(:(?:\d+-\d+|\d+\+))$/.exec(text);
  const range = rangeMatch ? rangeMatch[1] : '';
  const body = range ? text.slice(0, -range.length) : text;
  const slash = body.lastIndexOf('/');
  if (slash > 0) {
    const tail = body.slice(slash + 1) + range;
    const bridge = '…/';
    const tailUnits = measureUnits(bridge + tail);
    const tailBytes = encoder.encode(bridge + tail).length;
    if (tailUnits < maxUnits && tailBytes < maxBytes) {
      const availUnits = maxUnits - tailUnits;
      const availBytes = maxBytes - tailBytes;
      let head = '';
      let headUnits = 0;
      for (const ch of body.slice(0, slash)) {
        const nextUnits = headUnits + charUnits(ch);
        const next = head + ch;
        if (nextUnits > availUnits || encoder.encode(next).length > availBytes) break;
        head = next;
        headUnits = nextUnits;
      }
      if (head) return `${head}${bridge}${tail}`;
    }
  }
  return truncateText(text, maxUnits, maxBytes);
}

function normalizeDisplayPath(rawValue, workspaceRoot = '', defaultPath = '') {
  if (typeof rawValue !== 'string') return defaultPath;
  const cleaned = rawValue.replace(/[\x00-\x1f\x7f]/g, '').trim();
  if (!cleaned) return defaultPath;
  const rawSlashed = cleaned.replaceAll('\\', '/');
  if (/^[a-z][a-z\d+.-]*:\/\//i.test(rawSlashed)) return '';
  const slashed = rawSlashed.replace(/\/+/g, '/');
  const tail = /^[a-z]:(?:\/|$)/i.test(slashed) ? slashed.slice(2) : slashed;
  if (/[<>:"|?*]/u.test(tail)) return '';
  if (slashed === '~') return defaultPath;
  if (slashed.startsWith('~/')) {
    const base = path.posix.basename(path.posix.normalize(slashed.slice(2)));
    return base && base !== '.' && base !== '..' ? base : defaultPath;
  }
  const isWinAbs = /^[a-zA-Z]:(?:\/|$)/.test(slashed);
  if (isWinAbs || slashed.startsWith('/')) {
    const rootNorm = typeof workspaceRoot === 'string'
      ? workspaceRoot.trim().replaceAll('\\', '/').replace(/\/+/g, '/').replace(/\/+$/, '')
      : '';
    const slashedTrim = slashed.replace(/\/+$/, '');
    if (rootNorm) {
      const rootWin = /^[a-zA-Z]:(?:\/|$)/.test(rootNorm);
      const eq = rootWin ? slashedTrim.toLowerCase() === rootNorm.toLowerCase() : slashedTrim === rootNorm;
      if (eq) return '.';
      const prefix = rootWin
        ? slashedTrim.toLowerCase().startsWith(rootNorm.toLowerCase() + '/')
        : slashedTrim.startsWith(rootNorm + '/');
      if (prefix) {
        const sub = path.posix.normalize(slashedTrim.slice(rootNorm.length + 1).replace(/^(?:\.\/)+/, ''));
        if (!sub || sub === '.') return '.';
        if (sub !== '..' && !sub.startsWith('../')) return sub;
      }
    }
    if (!slashedTrim || /^[a-zA-Z]:$/.test(slashedTrim)) return defaultPath;
    const base = path.posix.basename(slashedTrim);
    return base && base !== '.' && base !== '..' ? base : defaultPath;
  }
  const trimmed = slashed.replace(/^(?:\.\/)+/, '').replace(/\/+$/, '');
  if (!trimmed) return '.';
  const norm = path.posix.normalize(trimmed);
  if (norm === '..' || norm.startsWith('../')) {
    const base = path.posix.basename(norm);
    return base && base !== '.' && base !== '..' ? base : defaultPath;
  }
  return norm || defaultPath;
}

function parseArgs(rawArgs) {
  if (typeof rawArgs === 'string') {
    try {
      const parsed = JSON.parse(rawArgs);
      return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? parsed : {};
    } catch {
      return {};
    }
  }
  return rawArgs && typeof rawArgs === 'object' && !Array.isArray(rawArgs) ? rawArgs : {};
}

function formatLineRange(args, rangeParams) {
  if (!Array.isArray(rangeParams) || rangeParams.length < 2) return '';
  const startRaw = args[rangeParams[0]];
  const countRaw = args[rangeParams[1]];
  const hasStart = typeof startRaw === 'number' && Number.isInteger(startRaw) && startRaw >= 1;
  const hasCount = typeof countRaw === 'number' && Number.isInteger(countRaw) && countRaw >= 1;
  if (hasStart && hasCount) return `:${startRaw}-${startRaw + countRaw - 1}`;
  if (hasStart && startRaw > 1) return `:${startRaw}+`;
  if (!hasStart && hasCount) return `:1-${countRaw}`;
  return '';
}

// Validate every segment before expanding at most maxPages distinct page numbers.
export function parsePdfPageSpec(value, maxPages = 20, limits = null) {
  const minMaxPages = limits?.minMaxPages ?? 1;
  const maxMaxPages = limits?.maxMaxPages ?? 20;
  const maxInputLength = limits?.maxInputLength ?? 1024;
  const maxSegments = limits?.maxSegments ?? 50;
  const minPage = limits?.minPage ?? 1;
  const maxPage = limits?.maxPage ?? 100000;
  if (typeof value !== 'string' || value.length > maxInputLength ||
      !Number.isInteger(maxPages) || maxPages < minMaxPages || maxPages > maxMaxPages) return null;
  const segments = value.split(',');
  if (segments.length > maxSegments) return null;
  const ranges = [];
  for (const segment of segments) {
    const match = /^([0-9]{1,6})(?:[ \t]*-[ \t]*([0-9]{1,6}))?$/.exec(segment.trim());
    if (!match) return null;
    const first = Number(match[1]);
    const last = Number(match[2] ?? match[1]);
    if (!Number.isSafeInteger(first) || !Number.isSafeInteger(last) ||
        first < minPage || last > maxPage || first > last) return null;
    ranges.push([first, last]);
  }
  const label = ranges.map(([first, last]) => first === last ? String(first) : `${first}-${last}`).join(',');
  const pages = new Set();
  for (const [first, last] of ranges) {
    for (let page = first; page <= last; page++) {
      if (pages.has(page)) continue;
      if (pages.size === maxPages) return {pages: [...pages], pagesTruncated: true, label};
      pages.add(page);
    }
  }
  return {pages: [...pages], pagesTruncated: false, label};
}

function summarizePathList(spec, args, workspaceRoot, chosen) {
  const values = Array.isArray(args[spec.pathsParam]) ? args[spec.pathsParam] : [];
  const paths = new Map();
  for (const value of [chosen, ...values]) {
    const relative = normalizeDisplayPath(value, workspaceRoot);
    const key = relative.toLowerCase();
    if (relative && relative !== '.' && !paths.has(key)) paths.set(key, relative);
  }
  const extra = paths.size - spec.maxTargets;
  const suffix = extra > 0 ? ` (+${extra})` : '';
  const shown = Array.from(paths.values()).slice(0, spec.maxTargets).join(', ');
  return truncateText(shown, MAX_SUMMARY_UNITS - measureUnits(suffix), MAX_SUMMARY_BYTES - encoder.encode(suffix).length) + suffix;
}

function summarizePathSpec(spec, args, workspaceRoot) {
  const keys = [...(spec.pathParams ?? []), ...(spec.aliasParams ?? [])];
  let chosen = '';
  for (const key of keys) {
    if (typeof args[key] === 'string' && args[key].replace(/[\x00-\x1f\x7f]/g, '').trim()) {
      chosen = args[key];
      break;
    }
  }
  if (spec.pathsParam) return summarizePathList(spec, args, workspaceRoot, chosen);
  const normalized = normalizeDisplayPath(chosen, workspaceRoot, spec.defaultPath ?? '');
  if (!normalized) return '';
  if (spec.pagesParam) {
    const pageSpec = parsePdfPageSpec(args[spec.pagesParam]);
    return pageSpec ? clampPath(`${normalized} (p.${pageSpec.label})`) : clampPath(normalized);
  }
  return clampPath(normalized + formatLineRange(args, spec.rangeParams));
}

function summarizePatchSpec(spec, args, workspaceRoot) {
  const input = args[spec.patchParam];
  if (typeof input !== 'string' || !input) return '';
  const entries = [];
  let pos = 0;
  while (pos < input.length) {
    const end = input.indexOf('\n', pos);
    const lineEnd = end < 0 ? input.length : end;
    const line = input.slice(pos, lineEnd).replace(/\r$/, '');
    const match = /^\*\*\* (Add File|Update File|Delete File|Move to): (.+)$/.exec(line);
    if (match) {
      const target = normalizeDisplayPath(match[2], workspaceRoot);
      if (match[1] === 'Move to' && entries.length && !entries.at(-1).dst) {
        if (target) entries.at(-1).dst = target;
      } else if (target) {
        entries.push({src: target, dst: ''});
      }
    }
    if (end < 0) break;
    pos = end + 1;
  }
  const labels = [];
  const seen = new Set();
  for (const entry of entries) {
    const label = entry.dst && entry.dst !== entry.src ? `${entry.src} → ${entry.dst}` : entry.src;
    if (label && !seen.has(label)) {
      seen.add(label);
      labels.push(label);
    }
  }
  if (!labels.length) return '';
  const maxTargets = spec.maxTargets ?? 3;
  const shown = labels.slice(0, maxTargets).join(', ');
  const combined = labels.length > maxTargets ? `${shown} (+${labels.length - maxTargets})` : shown;
  return truncateText(combined, MAX_SUMMARY_UNITS, MAX_SUMMARY_BYTES);
}

function summarizeQuerySpec(spec, args, workspaceRoot) {
  const rawQuery = args[spec.queryParam];
  if (typeof rawQuery !== 'string') return '';
  const cleanedQuery = rawQuery.replace(/[\x00-\x1f\x7f]/g, ' ').replace(/\s+/g, ' ').trim();
  if (!cleanedQuery) return '';
  const parts = [`"${truncateText(cleanedQuery, 56, 128)}"`];
  if (spec.pathParam) {
    const scopePath = normalizeDisplayPath(args[spec.pathParam], workspaceRoot);
    if (scopePath && scopePath !== '.') parts.push(clampPath(scopePath, 32, 96));
  }
  if (spec.scopeParam && typeof args[spec.scopeParam] === 'string') {
    const scope = args[spec.scopeParam].trim();
    if (scope && /^[a-z0-9_-]+$/i.test(scope) && scope !== spec.defaultScope) parts.push(scope);
  }
  return truncateText(parts.join(' · '), MAX_SUMMARY_UNITS, MAX_SUMMARY_BYTES);
}

export function redactCommandSummary(raw) {
  if (typeof raw !== 'string') return '';
  let text = raw.replace(/[\x00-\x1f\x7f]+/g, ' ').replace(/\s+/g, ' ').trim();
  if (!text) return '';
  text = text.replace(/\bBearer\s+[^\s"';&|]+/gi, 'Bearer [REDACTED]');
  text = text.replace(/([a-z0-9_.-]*(?:token|password|passwd|secret|api[_-]?key|apikey|access[_-]?key|auth)[a-z0-9_.-]*\s*[:=]\s*)(?!Bearer\s+\S)(?:"[^"]*"|'[^']*'|[^\s"';&|]+)/gi, '$1[REDACTED]');
  text = text.replace(/((?:^|[\s"'(\[;|&])--?[a-z0-9_.-]*(?:token|password|passwd|secret|api[_-]?key|apikey|access[_-]?key|auth(?:orization)?)\s+)(?!Bearer\s+\S)(?:"[^"]*"|'[^']*'|[^\s"';&|]+)/gi, '$1[REDACTED]');
  text = text.replace(/((?:^|[\s"'(\[;|&])(?:-u|--user)(?:=|\s+))(?:"([^":\r\n]+):[^"]*"|'([^':\r\n]+):[^']*'|([^\s"':;&|]+):[^\s"';&|]+)/gi, (_m, prefix, qUser, sUser, bUser) => {
    const user = qUser ?? sUser ?? bUser ?? '';
    return `${prefix}${user}:[REDACTED]`;
  });
  text = text.replace(/([a-z][a-z0-9+.-]*:\/\/[^/\s:@]+:)[^@\s/]+@/gi, '$1[REDACTED]@');
  return truncateText(text, MAX_SUMMARY_UNITS, MAX_SUMMARY_BYTES);
}

function summarizeCommandSpec(spec, args) {
  return redactCommandSummary(args[spec.commandParam]);
}

function summarizeProcessSpec(spec, args) {
  const actionRaw = typeof args[spec.actionParam] === 'string' ? args[spec.actionParam] : '';
  const action = actionRaw.replace(/[\x00-\x1f\x7f]+/g, ' ').trim();
  if (!action) return '';
  const sessionRaw = typeof args[spec.sessionParam] === 'string'
    ? args[spec.sessionParam]
    : (typeof args.session_id === 'string' ? args.session_id : '');
  const session = sessionRaw.replace(/[\x00-\x1f\x7f]+/g, ' ').trim();
  return truncateText(session ? `${action} ${session}` : action, MAX_SUMMARY_UNITS, MAX_SUMMARY_BYTES);
}

function summarizeURL(raw) {
  if (typeof raw !== 'string') return '';
  try {
    const url = new URL(raw);
    if (!['http:', 'https:'].includes(url.protocol)) return '';
    const decodedParts = url.pathname.split('/').map(part => {
      try { return decodeURIComponent(part); } catch { return part; }
    });
    const path = decodedParts.map((decoded, index) => {
      if (/^(?:token|password|passwd|secret|api[_-]?key|access[_-]?key|auth)$/i.test(decodedParts[index - 1] ?? '')) {
        return '[REDACTED]';
      }
      return redactCommandSummary(decoded).replace(/[?#/]/g, ch => encodeURIComponent(ch));
    }).join('/');
    return truncateText(url.host + path);
  } catch {
    return '';
  }
}

const platformActions = {
  local_command_run_status: ['list', 'status', 'wait', 'logs', 'stop'],
  coding_worker_send: ['send', 'steer', 'reply'],
  coding_worker_wait: ['wait', 'result', 'logs', 'cancel', 'close'],
};

function summarizePlatformSpec(toolName, spec, args, workspaceRoot) {
  let action = args[spec.actionParam];
  if (action === undefined) {
    action = platformActions[toolName]?.[0];
    if (toolName === 'local_command_run_status' && args.run_id) action = args.wait_seconds > 0 ? 'wait' : 'status';
  }
  const parts = [];
  if (platformActions[toolName]?.includes(action)) parts.push(action);
  for (const key of [spec.primaryParam, spec.secondaryParam]) {
    const value = args[key];
    if (key === 'alias') {
      if (typeof value === 'string' && !value.includes('://')) parts.push(redactCommandSummary(value));
    } else if (typeof value === 'string' && /^[a-z0-9_.-]{1,96}$/i.test(value)) {
      parts.push(value);
    }
  }
  const rawPath = args[spec.pathParam];
  if (typeof rawPath === 'string' && !rawPath.replaceAll('\\', '/').includes('://')) {
    parts.push(redactCommandSummary(normalizeDisplayPath(rawPath, workspaceRoot)));
  }
  const rawQuery = args[spec.queryParam];
  if (typeof rawQuery === 'string') {
    const query = redactCommandSummary(rawQuery.replace(/\S+:\/\/\S+/g, '[REDACTED]'));
    if (query) parts.push('"' + truncateText(query, 56, 128) + '"');
  }
  return truncateText(parts.filter(Boolean).join(' · '));
}

export function summarizeToolCall(toolName, rawArgs, workspaceRoot = '') {
  const spec = resolveToolDisplaySpec(toolName);
  if (!spec || spec.kind === 'none') return '';
  const args = parseArgs(rawArgs);
  if (spec.kind === 'path') return summarizePathSpec(spec, args, workspaceRoot);
  if (spec.kind === 'patch') return summarizePatchSpec(spec, args, workspaceRoot);
  if (spec.kind === 'query') {
    if (toolName === 'web_search') {
      const query = redactCommandSummary(args[spec.queryParam]);
      return query ? '"' + truncateText(query, 56, 128) + '"' : '';
    }
    return summarizeQuerySpec(spec, args, workspaceRoot);
  }
  if (spec.kind === 'url') return summarizeURL(args[spec.urlParam]);
  if (spec.kind === 'command') return summarizeCommandSpec(spec, args);
  if (spec.kind === 'process') return summarizeProcessSpec(spec, args);
  if (spec.kind === 'platform') return summarizePlatformSpec(toolName, spec, args, workspaceRoot);
  return '';
}
