// This guard also runs in build-application.ps1 before npm development tools
// are installed. Exercise the request builders with local clients, not a node.
import assert from 'node:assert/strict';
import {readFile, readdir} from 'node:fs/promises';
import {apiClient} from '../web/api-client.mjs';
import {browserRequest, operations} from '../web/platform/admin-transport.mjs';
import {viewClient} from '../web/platform/view-client.mjs';

export const root = new URL('../', import.meta.url);
export const text = path => readFile(new URL(path, root), 'utf8');

export async function webSources() {
  const sources = new Map();
  for (const path of await readdir(new URL('web/', root), {recursive: true})) {
    const file = path.replaceAll('\\', '/');
    if (!/\.(mjs|js)$/.test(file) || file.split('/').includes('node_modules')) continue;
    sources.set(file, await text('web/' + file));
  }
  return sources;
}

export function operationRegistry(source) {
  const table = source.match(/var operations\s*=\s*\[\]Operation\s*\{([\s\S]*?)\n\}/);
  assert.ok(table, 'managementipc operation registry is missing');
  const rows = {};
  for (const line of table[1].split('\n')) {
    if (!line.trim() || line.trim().startsWith('//')) continue;
    const fields = line.match(/^\s*\{"([^"]+)",\s*"([^"]*)",\s*"([^"]*)",\s*"([^"]+)",\s*(?:true|false)\},\s*$/);
    assert.ok(fields, 'unrecognized operation row: ' + line);
    const [, name, method, path, group] = fields;
    assert.equal(Object.hasOwn(rows, name), false, 'duplicate operation: ' + name);
    assert.equal(Boolean(method), Boolean(path), name);
    rows[name] = {endpoint: method ? method + ' ' + path : '', group};
  }
  return rows;
}

// Verify the actual serialized requests in both directions. In particular the
// two commands reads and the two workers reads share URLs, not semantics.
export async function transportRoutes() {
  const routes = {};
  const client = {api: (url, options) => ({method: options.method ?? 'GET', url})};
  const desktop = viewClient({request: name => name});
  const send = {GET: desktop.api, POST: desktop.post, DELETE: desktop.del, PATCH: desktop.patch};
  for (const [name, [method, path]] of Object.entries(operations)) {
    if (!method) {
      assert.equal(path, '', name);
      assert.throws(() => browserRequest(client, name, {}));
      routes[name] = '';
      continue;
    }
    const input = path.includes('{id}') ? {role_id: 'role_123'} : {};
    if (name === 'commands.get') input.id = 'command_1';
    if (name === 'commands.state') input.ids = ['command_1'];
    const request = await browserRequest(client, name, input);
    const [raw, params] = request.url.split('?');
    const route = request.method + ' ' + raw.replace('/roles/role_123', '/roles/{id}');
    assert.equal(route, method + ' ' + path, name);
    assert.equal(await send[method](request.url), name, 'reverse route: ' + name);
    if (path === '/api/workers/list') {
      assert.equal(new URLSearchParams(params).get('interactions'), name === 'workers.interactions_list' ? '1' : null, name);
    }
    routes[name] = route;
  }
  return routes;
}

export async function browserSessionRoutes() {
  const actions = new Set();
  const client = apiClient({
    async fetch(path, options) {
      actions.add((options.method ?? 'GET') + ' ' + path);
      return {ok: true, json: async () => ({})};
    },
    EventSource: class { constructor(path) { actions.add('GET ' + path.split('?')[0]); } },
  });
  await client.authenticate();
  await client.authenticate('test');
  client.stream('');
  client.stream('page');
  return actions;
}

const methods = {post: 'POST', patch: 'PATCH', del: 'DELETE', delete: 'DELETE', put: 'PUT', get: 'GET',
  api: 'GET', fetch: 'GET', requestJSON: 'GET', EventSource: 'GET', submit: 'POST'};

function methodAt(fn, suffix, file) {
  if (!['api', 'fetch', 'requestJSON'].includes(fn)) return methods[fn];
  const options = suffix.match(/^\s*,\s*\{((?:[^{}]|\{[^{}]*\})*)/);
  const fields = options?.[1].replace(/\{[^{}]*\}/g, '');
  if (!fields || !/\bmethod\b/.test(fields)) return 'GET';
  const method = fields.match(/['"]?\bmethod\b['"]?\s*:\s*['"\x60]([A-Za-z]+)['"\x60]/);
  assert.ok(method, file + ': dynamic HTTP method needs explicit coverage');
  return method[1].toUpperCase();
}

function pathOf(raw, file) {
  const path = raw.split('?')[0].replace(/^(\/api\/roles\/)\$\{[^}]+\}/, '$1{id}');
  assert.doesNotMatch(path, /\$\{/, file + ': unknown dynamic path ' + raw);
  return path;
}

// Scan call sites separately from the transport table. A URL in a condition,
// comment or message is not a request. Follow the small number of shared URL
// constants and wrappers used by browser controllers.
function directCalls(file, source, toggles, commandActions, result) {
  const aliases = new Map();
  for (const [, name, , path] of source.matchAll(/\bconst\s+(\w+)\s*=\s*(['"\x60])(\/api\/[^'"\x60]+)\2/g)) {
    aliases.set(name, [path]);
  }
  if (file === 'desktop-toggle.mjs') aliases.set('endpoint', toggles);
  const calls = /\b(api|post|patch|del|delete|put|get|fetch|requestJSON|EventSource|submit)\s*\(\s*(?:(\w+)\s*\?\s*)?(?:(['"\x60])(\/api\/[^'"\x60]*)\3|(\w+))/g;
  for (const match of source.matchAll(calls)) {
    const [, fn, conditional, , literal, variable] = match;
    const paths = literal ? [literal] : aliases.get(variable)?.slice();
    if (!paths) continue;
    // The paired login/session ternaries choose both URL and HTTP method.
    // Their behavior is checked by calling authenticate() above.
    if (conditional && fn === 'requestJSON' && file === 'api-client.mjs') continue;
    let suffix = source.slice(match.index + match[0].length);
    if (conditional) {
      const alternate = suffix.match(/^\s*:\s*(['"\x60])(\/api\/[^'"\x60]+)\1/);
      assert.ok(alternate, file + ': unresolved alternative route');
      paths.push(alternate[2]);
      suffix = suffix.slice(alternate[0].length);
    }
    const method = methodAt(fn, suffix, file);
    for (const raw of paths) {
      if (/^\s*\+/.test(suffix) && !raw.includes('?')) {
        assert.ok(file === 'local-commands-data.mjs' && raw === '/api/local-commands/' && /^\s*\+\s*action\b/.test(suffix),
          file + ': unresolved route suffix ' + raw);
        for (const action of commandActions) result.routes.add(method + ' ' + raw + action);
      } else result.routes.add(method + ' ' + pathOf(raw, file));
    }
  }
  // The command editor picks operations in save/delete and log/stop ternaries.
  const choices = /(?:\brequest\s*\(|\bconst\s+op\s*=)[^?;,\n()]+\?\s*['"\x60]([\w.]+)['"\x60]\s*:\s*['"\x60]([\w.]+)['"\x60]/g;
  for (const [, left, right] of source.matchAll(choices)) {
    result.requests.add(left);
    result.requests.add(right);
  }
  for (const [, , op] of source.matchAll(/\brequest\s*\(\s*(['"\x60])([^'"\x60]+)\1/g)) result.requests.add(op);
}

export function scanWeb(sources) {
  const code = new Map(), toggles = [], commandActions = [];
  for (const [file, body] of sources) {
    const source = body.replace(/(['"\x60])(?:\\.|(?!\1)[^\\])*?\1|\/\/[^\n]*|\/\*[\s\S]*?\*\//g,
      item => item.startsWith('/') || /\b\w+\s*\(/.test(item) && !item.slice(1).startsWith('/api/') ? ' ' : item);
    code.set(file, source);
    if (source.includes('createDesktopToggleController(')) {
      for (const [, url] of source.matchAll(/endpoint:\s*['"](\/api\/[^'"]+)['"]/g)) toggles.push(url);
    }
    for (const [, action] of source.matchAll(/runAction\(\s*view,\s*['"]([^'"]+)['"]\)/g)) commandActions.push(action);
  }
  const result = {routes: new Set(), requests: new Set()};
  for (const [file, source] of code) directCalls(file, source, toggles, commandActions, result);
  return result;
}
