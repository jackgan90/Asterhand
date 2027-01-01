import test from 'node:test';
import assert from 'node:assert/strict';
import {access} from 'node:fs/promises';
import {browserSessionRoutes, operationRegistry, root, scanWeb, text, transportRoutes, webSources} from './automation-actions.mjs';

const manifest = JSON.parse(await text('contracts/automation-coverage.json'));
const sources = await webSources();
const observed = {
  ui: scanWeb(sources),
  sessions: await browserSessionRoutes(),
  desktop: await transportRoutes(),
  registry: operationRegistry(await text('internal/managementipc/operations.go')),
};

const browserOnly = {
  'POST /api/login': 'human',
  'GET /api/session': 'human',
  'GET /api/stream': 'node',
  'POST /api/automation/editor': 'drafts',
  'POST /api/settings': 'human',
};

// AUTO-19/20: a synchronized edit to the manifest and the registry must not
// silently make approvals, permissions or secrets public.
const humanRoutes = new Set([
  'GET /api/session', 'POST /api/login', 'POST /api/settings', 'POST /api/settings/credential',
  'POST /api/network/switch', 'POST /api/peers', 'GET /api/group',
  ...['discover', 'create', 'rename', 'join', 'join/cancel', 'join/decision', 'leave', 'remove']
    .map(action => 'POST /api/group/' + action),
  'POST /api/roles/{id}/unarchive', 'DELETE /api/roles/{id}',
  'POST /api/roles/{id}/workspace/permission', 'POST /api/roles/{id}/metadata-sync/resolve',
  'GET /api/workspace/permission', 'POST /api/workspace/permission',
  'GET /api/workspace/web-search', 'POST /api/workspace/web-search',
  'GET /api/harnesses/status', 'POST /api/harnesses/policy', 'POST /api/harnesses/turn-action',
  'POST /api/workers/interactions/decide', 'POST /api/workers/session-auto-approve',
]);

function compareKeys(actual, expected, description) {
  for (const key of actual) assert.ok(expected.has(key), description + ' has no entry for ' + key);
  for (const key of expected) assert.ok(actual.has(key), description + ' has a stale entry for ' + key);
}

function checkCoverage(contract, {ui, sessions, desktop, registry}) {
  const endpoints = contract.web_endpoints, actions = contract.management_operations;
  const classes = new Set([...contract.groups.map(group => group.id), ...Object.keys(contract.exceptions)]);
  const actionKeys = new Set(Object.keys(actions));
  compareKeys(new Set(Object.keys(registry)), actionKeys, 'managementipc');
  compareKeys(new Set(Object.keys(desktop)), actionKeys, 'frontend transport');
  const routes = new Set([...ui.routes, ...sessions]);
  for (const name of ui.requests) {
    assert.ok(Object.hasOwn(desktop, name), 'unregistered UI operation ' + name);
    if (desktop[name]) routes.add(desktop[name]);
  }
  // No standalone widget stops an individual run. Its registered request
  // still round-trips through browserRequest and viewClient.
  routes.add(desktop['commands.stop']);
  assert.ok(!routes.has('POST /api/settings'), 'legacy settings writes are forbidden in current UI code');
  routes.add('POST /api/settings');
  compareKeys(routes, new Set(Object.keys(endpoints)), 'HTTP coverage');

  const projected = new Set(Object.keys(browserOnly));
  for (const [route, group] of Object.entries(browserOnly)) assert.equal(endpoints[route], group, route);
  for (const [name, {endpoint, group}] of Object.entries(actions)) {
    assert.equal(desktop[name], endpoint, 'transport route for ' + name);
    assert.equal(registry[name].endpoint, endpoint, 'registry route for ' + name);
    assert.equal(registry[name].group, group, 'registry classification for ' + name);
    if (!endpoint) {
      assert.ok(name === 'files.pick' || name === 'shell.open_dir', name);
      assert.equal(group, 'display', name);
      continue;
    }
    assert.ok(!Object.hasOwn(browserOnly, endpoint), 'desktop cannot expose ' + endpoint);
    if (name === 'workers.interactions_list') {
      assert.equal(endpoint, 'GET /api/workers/list', name);
      assert.equal(group, 'human', name);
      continue;
    }
    assert.equal(group, endpoints[endpoint], 'HTTP classification for ' + name);
    projected.add(endpoint);
  }
  compareKeys(new Set(Object.keys(endpoints)), projected, 'HTTP to desktop mapping');
  for (const [route, classification] of Object.entries(endpoints)) {
    assert.ok(classes.has(classification), 'unknown class for ' + route);
    assert.equal(classification === 'human', humanRoutes.has(route), 'human-only boundary: ' + route);
  }
  for (const route of humanRoutes) assert.equal(endpoints[route], 'human', route);
  assert.equal(endpoints['GET /api/peers'], 'node');
  assert.equal(endpoints['POST /api/stop'], 'node');
  assert.equal(endpoints['GET /api/settings'], 'settings');
  assert.equal(endpoints['GET /api/workers/list'], 'workers');
  assert.equal(endpoints['POST /api/roles'], 'roles');
  assert.deepEqual(contract.human_conditions, {
    'roles.create': {tools_enabled: true},
    'workers.interactions_list': {interactions: '1'},
  }, 'field and query exceptions');
  assert.ok(contract.groups.find(group => group.id === 'node')?.operations.includes('node_stop'), 'node_stop');
}

test('browser controllers, transport and managementipc agree in both directions by HTTP method and action', async () => {
  checkCoverage(manifest, observed);
  assert.equal(Object.keys(observed.registry).length, 70);
  assert.equal(Object.keys(manifest.web_endpoints).length, 71);
  assert.deepEqual(observed.sessions, new Set(['POST /api/login', 'GET /api/session', 'GET /api/stream']));
  // The old write route exists on the server for browser compatibility only.
  assert.match(await text('internal/app/api.go'), /case "\/api\/settings":\s*a\.settings\(w, r\)/);
  const settings = await text('internal/app/settings_api.go');
  assert.match(settings, /func \(a \*App\) settings\([^]*?r\.Method != http\.MethodPost/);
  const roleInputs = await text('internal/app/automation_roles.go');
  for (const input of ['rolesCreateInput', 'rolesPatchInput']) {
    const fields = roleInputs.match(new RegExp('type ' + input + ' struct \\{([^}]+)\\}'));
    assert.ok(fields, input);
    assert.doesNotMatch(fields[1], /tools_enabled/);
  }
  assert.match(sources.get('roles-actions.mjs'), /tools_enabled:\s*Boolean\(ui\.createToolsCheck/);
});

test('recursive source scan distinguishes method overrides, role suffixes, queries and command actions', () => {
  assert.ok(sources.has('platform/admin-transport.mjs'));
  assert.ok(sources.has('sharedassets/live-editors.mjs'));
  assert.ok(sources.has('shell/workbench.mjs'));
  assert.ok(observed.ui.routes.has('POST /api/automation/editor'));
  assert.ok(observed.ui.routes.has('POST /api/automation/human-call'));
  assert.ok(observed.ui.routes.has('POST /api/local-commands/browse'));
  assert.ok(observed.ui.routes.has('POST /api/local-commands/stop-all'));
  for (const name of ['commands.open_logs', 'commands.stop_all', 'commands.delete', 'commands.save']) {
    assert.ok(observed.ui.requests.has(name), name);
  }
  assert.ok(!observed.ui.routes.has('GET /api/local-commands/browse'));
  assert.ok(!observed.ui.routes.has('POST /api/local-commands/'));
  const sample = scanWeb(new Map([['nested/deeper/ui.mjs', [
    '// post("/api/skipped")',
    "const help = 'post(\"/api/example\")';",
    'const path = "/api/peers";',
    'api(path); client.post(path, {});',
    'api("/api/roles?include_archived=1");',
    'client.api("/api/settings/credential", { headers: {}, method: "POST", body });',
    'fetch("/api/local-commands/stop", {method: "POST"});',
    'patch(`/api/roles/${id}`, body);',
    'post(`/api/roles/${id}/archive`, body);',
    'admin.request("workers.interactions_list");',
  ].join('\n')]]));
  assert.deepEqual(sample.routes, new Set([
    'GET /api/peers', 'POST /api/peers', 'GET /api/roles', 'POST /api/settings/credential',
    'POST /api/local-commands/stop', 'PATCH /api/roles/{id}', 'POST /api/roles/{id}/archive',
  ]));
  assert.deepEqual(sample.requests, new Set(['workers.interactions_list']));
});

function reject(edit, expected) {
  const input = structuredClone(manifest), actual = structuredClone(observed);
  edit(input, actual);
  assert.throws(() => checkCoverage(input, actual), expected);
}

test('unlisted UI calls and missing or stale coverage on either side are rejected', () => {
  for (const [code, expected] of [
    ['post("/api/unlisted")', /no entry for POST \/api\/unlisted/],
    ['fetch("/api/peers", {method: "DELETE"})', /no entry for DELETE \/api\/peers/],
    ['admin.request("workers.grant")', /unregistered UI operation workers.grant/],
    ['post("/api/settings")', /legacy settings writes/],
  ]) {
    reject((_, actual) => {
      actual.ui = scanWeb(new Map([...sources, ['future/nested/view.mjs', code]]));
    }, expected);
  }
  reject(c => delete c.web_endpoints['POST /api/peers'], /no entry for POST \/api\/peers/);
  reject(c => { c.web_endpoints['GET /api/stale'] = 'node'; }, /stale entry for GET \/api\/stale/);
  reject(c => delete c.management_operations['commands.get'], /no entry for commands.get/);
  reject((_, actual) => delete actual.registry['commands.get'], /stale entry for commands.get/);
  reject((_, actual) => delete actual.desktop['workers.interactions_list'], /stale entry for workers.interactions_list/);
  reject((_, actual) => { actual.registry['commands.clone'] = {endpoint: '', group: 'commands'}; }, /no entry for commands.clone/);
  reject(c => {
    const group = c.groups.find(item => item.id === 'node');
    group.operations = group.operations.filter(name => name !== 'node_stop');
  }, /node_stop/);
});

test('known yet wrong classifications, method swaps and jointly weakened human approvals are rejected', () => {
  reject(c => { c.web_endpoints['GET /api/peers'] = 'human'; }, /HTTP classification for peers.list/);
  reject(c => { c.web_endpoints['POST /api/settings'] = 'settings'; }, /POST \/api\/settings/);
  reject(c => { c.management_operations['workers.interactions_list'].group = 'workers'; }, /classification for workers.interactions_list/);
  reject((_, actual) => { actual.registry['commands.stop'].group = 'runs'; }, /classification for commands.stop/);
  reject((_, actual) => { actual.registry['peers.update_access'].endpoint = 'GET /api/peers'; }, /registry route for peers.update_access/);
  reject((_, actual) => { actual.desktop['commands.stop'] = 'POST /api/local-commands/stop-all'; }, /stale entry for POST \/api\/local-commands\/stop/);
  reject(c => delete c.human_conditions['roles.create'], /field and query exceptions/);
  for (const name of ['peers.update_access', 'group.remove', 'roles.delete', 'harnesses.policy_save', 'workers.interaction_decide']) {
    reject((c, actual) => {
      const action = c.management_operations[name];
      c.web_endpoints[action.endpoint] = action.group = actual.registry[name].group = 'settings';
    }, /human-only boundary/);
  }
});

test('every closed native action and editor channel has an explicit classification', async () => {
  const known = new Set([...manifest.groups.map(group => group.id), ...Object.keys(manifest.exceptions)]);
  for (const [file, mapping] of Object.entries(manifest.native_actions)) {
    const source = await text(file);
    const table = source.match(/var\s+actionRegistry\s*=\s*map\[string\]ActionMeta\{([\s\S]*?)\n\}/);
    const actions = table
      ? new Set([...table[1].matchAll(/\n\t"([^"]+)":\s*\{/g)].map(match => match[1]))
      : new Set([...source.matchAll(/case ((?:"[^"\n]+"\s*,?\s*)+):/g)]
        .flatMap(match => [...match[1].matchAll(/"([^"]+)"/g)].map(key => key[1])));
    compareKeys(actions, new Set(Object.keys(mapping)), file);
    for (const classification of Object.values(mapping)) assert.ok(known.has(classification), file);
  }
  const conversation = manifest.native_actions['internal/conversation/wire/actions.go'];
  for (const action of ['pending_approvals', 'approval_details', 'approve_tool']) assert.equal(conversation[action], 'human');
  const notification = 'internal/noticehost/worker_action_surface_windows.go';
  assert.equal(manifest.native_actions[notification].decide, 'human');
  assert.match(await text(notification), /case "decide":\s*if m\.RequestID == ""/);
  assert.match(await text('internal/app/command_notifications.go'), /a\.decideInteractionHuman\(workerDecisionRequest\{\s*RequestID:\s*act\.RequestID/);
  assert.deepEqual(manifest.management_channels, {
    editor_request: 'drafts', editor_reply: 'drafts', window_action: 'display', native_drag: 'display', file_pick: 'display',
  });
  const protocol = await text('internal/managementipc/protocol.go');
  for (const channel of Object.keys(manifest.management_channels)) assert.ok(protocol.includes('"' + channel + '"'), channel);
});

test('public operations keep their coverage and validation evidence', async () => {
  const names = new Set();
  for (const group of manifest.groups) {
    assert.ok(group.ui && group.operations.length && group.tests.length, group.id);
    for (const name of group.operations) {
      assert.ok(!names.has(name), 'duplicate operation: ' + name);
      names.add(name);
    }
    for (const file of group.tests) await access(new URL(file, root));
  }
  for (const [name, {group}] of Object.entries(manifest.management_operations)) {
    if (group === 'human') assert.ok(!names.has(name.replaceAll('.', '_')), name);
  }
  for (const name of ['desktop_open', 'node_stop', 'drafts_list', 'drafts_get', 'drafts_update', 'drafts_commit']) {
    assert.ok(names.has(name), name);
  }
});

test('private platform bridge reuses existing public operations and preserves human approval', async () => {
  const plugin = JSON.parse(await text('internal/executor/workspaceplugin/openclaw.plugin.json'));
  const operationNames = new Set(manifest.groups.flatMap(group => group.operations));
  assert.equal(plugin.contracts.tools.length, 26);
  assert.ok(plugin.contracts.tools.includes('materialize_attachment'));
  assert.ok(plugin.contracts.tools.includes('node_chat_send') && operationNames.has('node_chat_send'));
  for (const op of ['local_command_run', 'coding_worker_create', 'coding_worker_send', 'coding_worker_wait']) {
    assert.ok(plugin.contracts.tools.includes(op));
    assert.ok(!operationNames.has(op), op);
  }
  assert.ok(!plugin.contracts.tools.some(op => /node_task_|approve|resolve|settings|pair$|group/.test(op)));
  assert.match(await text('docs/automation/coverage.md'), /持续会话.*平台桥/);
});
