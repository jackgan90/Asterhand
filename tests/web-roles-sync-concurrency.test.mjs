import test from 'node:test';
import assert from 'node:assert/strict';
import {tick, descendants} from './web-fixture.mjs';
import {setupRolesUI} from './web-roles-fixture.mjs';

test('roles settings renders hostile runtime drift name strictly as plain text and resolves via CAS fields', async t => {
  const hostile = '<img src=x onerror=alert(1)>';
  const ui = setupRolesUI(t, {
    initialRoles: [
      {
        role_id: 'default',
        name: '助手',
        name_default: true,
        revision: 'rev-def-1',
        tools: {enabled: true},
        effective_tools_enabled: true,
        archived: false,
        metadata_sync: {
          status: 'backend_changed',
          observed_backend: {kind: 'literal', value: hostile},
          observed_source_hash: 'sha256:abc123',
          sync_revision: 'sync-1',
        },
        workspace_status: {authorized: true, supported: true, policy_revision: 'pol-1', execution_mode: 'standard', allowed_items: []},
      },
    ],
  });
  await ui.controller.open();
  await tick();

  const banner = ui.dom.select('#roles-sync-banner');
  const textEl = ui.dom.select('#roles-sync-text');
  assert.equal(banner.hidden, false);
  assert.match(textEl.textContent, /<img src=x onerror=alert\(1\)>/);
  assert.equal(descendants(textEl).length, 0);

  ui.dom.select('#roles-sync-keep').fire('click');
  await tick(); await tick();
  const resolveCall = ui.calls.find(c => c.path === '/api/roles/default/metadata-sync/resolve');
  assert.ok(resolveCall);
  assert.deepEqual(resolveCall.body, {
    action: 'keep_host',
    expected_role_revision: 'rev-def-1',
    expected_source_hash: 'sha256:abc123',
    expected_sync_revision: 'sync-1',
  });
  assert.equal(banner.hidden, true);
  assert.equal(ui.dom.select('#role-name').disabled, false);
});

test('archived role with drift shows banner hint and hides Adopt/Keep buttons', async t => {
  const ui = setupRolesUI(t, {
    initialRoles: [
      {
        role_id: 'r_archived_drift1',
        name: '旧助教',
        revision: 'rev-arch-1',
        tools: {enabled: false},
        effective_tools_enabled: false,
        archived: true,
        metadata_sync: {
          status: 'backend_changed',
          observed_backend: {kind: 'literal', value: '改名后的助教'},
          observed_source_hash: 'sha256:def456',
          sync_revision: 'sync-arch-1',
        },
        workspace_status: {authorized: false, supported: true, policy_revision: 'pol-1', execution_mode: 'standard', allowed_items: []},
      },
    ],
  });
  await ui.controller.open();
  await tick();

  assert.equal(ui.dom.select('#roles-sync-banner').hidden, false);
  assert.match(ui.dom.select('#roles-sync-text').textContent, /归档/);
  assert.equal(ui.dom.select('#roles-sync-adopt').hidden, true);
  assert.equal(ui.dom.select('#roles-sync-keep').hidden, true);
  assert.equal(ui.dom.select('#role-advanced-actions').hidden, true);
});

test('toggling tools after another client edited role fields does not advance form revision or overwrite peer edits (R2-P1-4)', async t => {
  const ui = setupRolesUI(t, {
    onCall: async (method, path) => {
      if (method === 'POST' && path.endsWith('/workspace/permission')) {
        return {
          role: {
            role_id: 'default',
            default: true,
            name: '另一窗口的新名称',
            name_default: false,
            description: '',
            persona: '另一窗口的新人设',
            model_override: '',
            tools: {enabled: false},
            effective_tools_enabled: false,
            archived: false,
            revision: 'rev-other-client-9',
            workspace_status: {authorized: false, supported: true, policy_revision: 'pol-2', execution_mode: 'standard', allowed_items: []},
          },
        };
      }
      return undefined;
    },
  });
  await ui.controller.open();
  await tick();

  ui.dom.select('#role-description').value = '窗口一的简介修改';
  ui.dom.select('#role-description').fire('input');
  ui.dom.select('#role-tools-enabled').checked = false;
  ui.dom.select('#role-tools-enabled').fire('change');
  await tick(); await tick();

  ui.dom.select('#role-advanced-save-btn').fire('click');
  await tick(); await tick();

  const patchCall = ui.calls.find(c => c.method === 'PATCH');
  assert.ok(patchCall);
  assert.deepEqual(patchCall.body, {
    expected_revision: 'rev-def-1',
    description: '窗口一的简介修改',
  });
});

test('toggling tools on a role archived by another client refreshes detail to read-only (R2-P1-3)', async t => {
  let archivedOnServer = false;
  const ui = setupRolesUI(t, {
    initialRoles: [
      {
        role_id: 'r_stale_tab_0001',
        name: '旧标签页角色',
        revision: 'rev-1',
        tools: {enabled: true},
        effective_tools_enabled: true,
        archived: false,
        workspace_status: {authorized: true, supported: true, policy_revision: 'pol-1', execution_mode: 'standard', allowed_items: []},
      },
    ],
    onCall: async (method, path) => {
      if (method === 'POST' && path.endsWith('/workspace/permission')) {
        archivedOnServer = true;
        throw Object.assign(new Error('role archived'), {code: 'role_archived', messageKey: 'err.conv.role_archived'});
      }
      if (method === 'GET' && path.startsWith('/api/roles/r_stale_tab_0001') && archivedOnServer) {
        return {
          role_id: 'r_stale_tab_0001',
          name: '旧标签页角色',
          revision: 'rev-arch-2',
          tools: {enabled: true},
          effective_tools_enabled: false,
          archived: true,
          workspace_status: {authorized: false, supported: true, policy_revision: 'pol-1', execution_mode: 'standard', allowed_items: []},
        };
      }
      return undefined;
    },
  });
  await ui.controller.open();
  await tick();

  ui.dom.select('#role-tools-mode-turbo').checked = true;
  ui.dom.select('#role-tools-mode-turbo').fire('change');
  await tick(); await tick();

  assert.equal(ui.dom.select('#role-tools-section').hidden, true);
  assert.equal(ui.dom.select('#role-name').disabled, true);
});

test('duplicate-name archived roles disambiguate labels and clear delete confirmation on switch (R3-P1-2)', async t => {
  const ui = setupRolesUI(t, {
    initialRoles: [
      {
        role_id: 'r_0000000000000001',
        name: '编辑',
        revision: 'rev1',
        archived: true,
        tools: {enabled: false},
        effective_tools_enabled: false,
        workspace_status: {authorized: false, supported: true, policy_revision: 'p1', execution_mode: 'standard', allowed_items: []},
      },
      {
        role_id: 'r_0000000000000002',
        name: '编辑',
        revision: 'rev2',
        archived: true,
        tools: {enabled: false},
        effective_tools_enabled: false,
        workspace_status: {authorized: false, supported: true, policy_revision: 'p2', execution_mode: 'standard', allowed_items: []},
      },
    ],
  });
  await ui.controller.open();
  await tick();

  const items = ui.dom.select('#roles-archived-list').children;
  assert.equal(items.length, 2);
  const label0 = descendants(items[0]).map(n => n.textContent || '').join(' ');
  const label1 = descendants(items[1]).map(n => n.textContent || '').join(' ');
  assert.match(label0, /000001/);
  assert.match(label1, /000002/);

  const hint = ui.dom.select('#role-delete-hint').textContent;
  assert.match(hint, /000001/);
  assert.match(hint, /「编辑」/);
  assert.doesNotMatch(hint, /「编辑 · 000001」/);
  ui.dom.select('#role-delete-confirm-input').value = '编辑 · 000001';
  ui.dom.select('#role-delete-confirm-input').fire('input');
  assert.equal(ui.dom.select('#role-delete-btn').disabled, true);

  ui.dom.select('#role-delete-confirm-input').value = '编辑';
  ui.dom.select('#role-delete-confirm-input').fire('input');
  assert.equal(ui.dom.select('#role-delete-btn').disabled, false);

  items[1].children[0].fire('click');
  await tick();
  assert.equal(ui.dom.select('#role-delete-confirm-input').value, '');
  assert.equal(ui.dom.select('#role-delete-btn').disabled, true);
});

test('resolveSync and late check_sync preserve unsaved persona edits, no-op skips PATCH, and Unicode rune length allows 40-rune emoji names (R3-P2-5, R3-P3-1, R3-P3-2)', async t => {
  let resolveDeferredDetail;
  let detailCalls = 0;
  const ui = setupRolesUI(t, {
    initialRoles: [
      {
        role_id: 'default',
        default: true,
        name: '助手',
        name_default: true,
        description: '',
        persona: '',
        model_override: '',
        tools: {enabled: true},
        effective_tools_enabled: true,
        archived: false,
        revision: 'rev-def-1',
        metadata_sync: {
          status: 'backend_changed',
          observed_backend: {kind: 'literal', value: '改名后端'},
          observed_source_hash: 'sha256:abc',
          sync_revision: 'sync-1',
        },
        workspace_status: {authorized: true, supported: true, policy_revision: 'pol-1', execution_mode: 'standard', allowed_items: []},
      },
    ],
    onCall: async (method, path) => {
      if (method === 'GET' && path === '/api/roles/default?check_sync=1') {
        detailCalls++;
        if (detailCalls === 1) {
          return await new Promise(resolve => { resolveDeferredDetail = resolve; });
        }
      }
      return undefined;
    },
  });
  await ui.controller.open();
  await tick();

  // 1. R3-P3-1: No-op blur / save sends ZERO PATCH requests.
  const patchesBefore = ui.calls.filter(c => c.method === 'PATCH').length;
  ui.dom.select('#role-name').fire('blur');
  ui.dom.select('#role-advanced-save-btn').fire('click');
  await tick();
  assert.equal(ui.calls.filter(c => c.method === 'PATCH').length, patchesBefore);

  // 2. R3-P2-5: User edits persona BEFORE deferred check_sync=1 returns -> late refresh preserves unsaved persona!
  ui.dom.select('#role-persona').value = 'new persona';
  ui.dom.select('#role-persona').fire('input');
  resolveDeferredDetail({
    role_id: 'default',
    default: true,
    name: '助手',
    name_default: true,
    description: '',
    persona: '',
    model_override: '',
    tools: {enabled: true},
    effective_tools_enabled: true,
    archived: false,
    revision: 'rev-def-1',
    metadata_sync: {
      status: 'backend_changed',
      observed_backend: {kind: 'literal', value: '改名后端'},
      observed_source_hash: 'sha256:abc',
      sync_revision: 'sync-1',
    },
    workspace_status: {authorized: true, supported: true, policy_revision: 'pol-1', execution_mode: 'standard', allowed_items: []},
  });
  await tick();
  assert.equal(ui.dom.select('#role-persona').value, 'new persona');
  assert.equal(ui.dom.select('#role-advanced-actions').hidden, false);

  // Clicking Keep Host Name resolves drift while STILL keeping unsaved persona!
  ui.dom.select('#roles-sync-keep').fire('click');
  await tick(); await tick();
  assert.equal(ui.dom.select('#roles-sync-banner').hidden, true);
  assert.equal(ui.dom.select('#role-persona').value, 'new persona');
  assert.equal(ui.dom.select('#role-advanced-actions').hidden, false);

  // 3. R3-P3-2: 41-rune emoji name rejected inline without PATCH; 40-rune surrogate-pair emoji name accepted on Enter!
  ui.dom.select('#role-name').value = 'a'.repeat(40) + '🦊';
  ui.dom.select('#role-name').fire('blur');
  await tick();
  assert.equal(ui.calls.filter(c => c.method === 'PATCH').length, patchesBefore);
  assert.match(ui.dom.select('#role-name-status').textContent, /40/);

  ui.dom.select('#role-name').value = 'a'.repeat(39) + '🦊';
  const enter = new Event('keydown', {cancelable: true});
  enter.key = 'Enter';
  ui.dom.select('#role-name').dispatchEvent(enter);
  await tick(); await tick();
  // Name commit preserves unsaved persona in Advanced Settings!
  assert.equal(ui.dom.select('#role-persona').value, 'new persona');
  assert.equal(ui.dom.select('#role-advanced-actions').hidden, false);

  // Saving advanced settings afterwards sends ONLY persona using the updated revision.
  ui.dom.select('#role-advanced-save-btn').fire('click');
  await tick(); await tick();
  const patches = ui.calls.filter(c => c.method === 'PATCH');
  assert.equal(patches.length, 2);
  assert.equal(patches[0].body.name, 'a'.repeat(39) + '🦊');
  assert.equal('persona' in patches[0].body, false);
  assert.equal(patches[1].body.persona, 'new persona');
  assert.equal('name' in patches[1].body, false);
});

test('late GET check_sync after successful PATCH cannot revert saved form or revision, and description trims before 200-rune check (R4-P2-5, R4-P3-4)', async t => {
  let resolveStaleGet;
  const ui = setupRolesUI(t, {
    onCall: async (method, path) => {
      if (method === 'GET' && path === '/api/roles/default?check_sync=1') {
        return await new Promise(resolve => { resolveStaleGet = resolve; });
      }
      return undefined;
    },
  });
  await ui.controller.open();
  await tick();

  // 1. R4-P3-4: 200-char description padded with leading & trailing spaces trims cleanly and submits PATCH.
  const padded200 = ' ' + 'x'.repeat(200) + ' ';
  ui.dom.select('#role-description').value = padded200;
  ui.dom.select('#role-persona').value = 'updated persona';
  ui.dom.select('#role-persona').fire('input');
  ui.dom.select('#role-advanced-save-btn').fire('click');
  await tick(); await tick();
  const patch1 = ui.calls.find(c => c.method === 'PATCH');
  assert.ok(patch1, 'trimmed 200-rune description should submit PATCH');
  assert.equal(patch1.body.description, 'x'.repeat(200));
  assert.equal(patch1.body.persona, 'updated persona');

  // 2. R4-P2-5: Old GET ?check_sync=1 resolves LATE with stale pre-PATCH values -> MUST be ignored!
  resolveStaleGet({
    role_id: 'default',
    default: true,
    name: '助手',
    name_default: true,
    description: '',
    persona: '',
    model_override: '',
    tools: {enabled: true},
    effective_tools_enabled: true,
    archived: false,
    revision: 'rev-def-1',
    workspace_status: {authorized: true, supported: true, policy_revision: 'pol-1', execution_mode: 'standard', allowed_items: []},
  });
  await tick();
  assert.equal(ui.dom.select('#role-persona').value, 'updated persona');
  assert.equal(ui.dom.select('#role-description').value, 'x'.repeat(200));

  // A subsequent edit submits the post-PATCH revision, NOT stale rev-def-1!
  ui.dom.select('#role-persona').value = 'second edit';
  ui.dom.select('#role-persona').fire('input');
  ui.dom.select('#role-advanced-save-btn').fire('click');
  await tick(); await tick();
  const patches = ui.calls.filter(c => c.method === 'PATCH');
  assert.equal(patches.length, 2);
  assert.notEqual(patches[1].body.expected_revision, 'rev-def-1');
});
