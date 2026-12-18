import test from 'node:test';
import assert from 'node:assert/strict';
import {domFixture, tick, descendants, deferred} from './web-fixture.mjs';
import {rolesSettings} from '../web/roles-settings.mjs';
import {setLocale} from '../web/i18n.mjs';

function setupRolesUI(t, {initialRoles, models = ['deepseek/deepseek-flash', 'deepseek/deepseek-v4-pro'], defaultModel = 'deepseek/deepseek-flash', onCall} = {}) {
  setLocale('zh-CN');
  const dom = domFixture();
  const prevDoc = globalThis.document;
  globalThis.document = dom.document;
  t.after(() => { globalThis.document = prevDoc; });

  for (const id of [
    '#roles-settings', '#settings',
    '#roles-active-list', '#roles-archived-list', '#roles-archived-details', '#roles-archived-summary',
    '#roles-new-btn', '#roles-form',
    '#role-name', '#role-name-saved', '#role-name-status',
    '#role-model-override', '#role-model-saved', '#role-model-status',
    '#role-create-tools-row', '#role-create-tools-enabled',
    '#role-create-actions', '#role-create-submit-btn', '#role-create-cancel-btn',
    '#role-advanced-details', '#role-description', '#role-persona',
    '#role-advanced-actions', '#role-advanced-save-btn', '#role-advanced-cancel-btn',
    '#role-advanced-saved', '#role-advanced-status', '#role-status',
    '#roles-sync-banner', '#roles-sync-text', '#roles-sync-adopt', '#roles-sync-keep',
    '#role-tools-section', '#role-tools-enabled', '#role-tools-trust',
    '#role-tools-mode-standard', '#role-tools-mode-turbo',
    '#role-tools-allowed', '#role-tools-allowed-list', '#role-tools-status',
    '#role-lifecycle-section', '#role-archive-btn', '#role-unarchive-btn',
    '#role-delete-box', '#role-delete-hint', '#role-delete-confirm-input', '#role-delete-btn',
  ]) {
    const el = dom.select(id);
    if (id === '#role-model-override') el.tagName = 'SELECT';
    if (['#role-name', '#role-description', '#role-delete-confirm-input'].includes(id)) el.tagName = 'INPUT';
    if (id === '#role-persona') el.tagName = 'TEXTAREA';
  }

  let roles = structuredClone(initialRoles ?? [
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
      workspace_status: {
        authorized: true,
        supported: true,
        policy_revision: 'pol-def-1',
        execution_mode: 'standard',
        allowed_items: [{id: 'tr_1', kind: 'folder', label: 'D:\\Notes'}],
      },
    },
  ]);

  let patchSeq = 1;
  const calls = [];
  const scope = {active: true};
  const api = async (path) => {
    calls.push({method: 'GET', path});
    if (onCall) {
      const override = await onCall('GET', path);
      if (override !== undefined) return override;
    }
    if (path.startsWith('/api/roles?')) {
      return {items: structuredClone(roles), models, default_model: defaultModel, tools_supported: true};
    }
    const id = decodeURIComponent(path.replace(/^\/api\/roles\//, '').split('?')[0]);
    const found = roles.find(r => r.role_id === id);
    if (!found) throw Object.assign(new Error('not found'), {status: 404});
    return structuredClone(found);
  };
  const post = async (path, body) => {
    calls.push({method: 'POST', path, body});
    if (onCall) {
      const override = await onCall('POST', path, body);
      if (override !== undefined) return override;
    }
    if (path === '/api/roles') {
      const created = {
        role_id: 'r_0123456789abcdef',
        name: body.name,
        description: body.description || '',
        persona: body.persona || '',
        model_override: body.model_override || '',
        tools: {enabled: Boolean(body.tools_enabled)},
        effective_tools_enabled: Boolean(body.tools_enabled),
        archived: false,
        revision: 'rev-new-1',
        workspace_status: {authorized: Boolean(body.tools_enabled), supported: true, policy_revision: 'pol-new-1', execution_mode: 'standard', allowed_items: []},
      };
      roles.push(created);
      return structuredClone(created);
    }
    if (path.endsWith('/workspace/permission')) {
      const id = decodeURIComponent(path.split('/')[3]);
      const found = roles.find(r => r.role_id === id);
      if (body.enabled !== undefined) {
        found.tools.enabled = body.enabled;
        found.effective_tools_enabled = body.enabled;
        found.workspace_status.authorized = body.enabled;
      }
      if (body.execution_mode) found.workspace_status.execution_mode = body.execution_mode;
      if (body.remove_rule_id) {
        found.workspace_status.allowed_items = found.workspace_status.allowed_items.filter(x => x.id !== body.remove_rule_id);
      }
      found.workspace_status.policy_revision = 'pol-updated';
      return {role: structuredClone(found)};
    }
    if (path.endsWith('/metadata-sync/resolve')) {
      const id = decodeURIComponent(path.split('/')[3]);
      const found = roles.find(r => r.role_id === id);
      if (body.action === 'adopt_backend') found.name = found.metadata_sync.observed_backend.value;
      found.metadata_sync = {status: 'in_sync', sync_revision: 'sync-2'};
      found.revision = 'rev-sync-2';
      return {role: structuredClone(found)};
    }
    if (path.endsWith('/archive') || path.endsWith('/unarchive')) {
      const id = decodeURIComponent(path.split('/')[3]);
      const found = roles.find(r => r.role_id === id);
      found.archived = path.endsWith('/archive');
      found.revision = found.archived ? 'rev-arch-2' : 'rev-unarch-3';
      return structuredClone(found);
    }
    throw new Error('unexpected POST ' + path);
  };
  const patch = async (path, body) => {
    calls.push({method: 'PATCH', path, body});
    if (onCall) {
      const override = await onCall('PATCH', path, body);
      if (override !== undefined) return override;
    }
    const id = decodeURIComponent(path.split('/')[3]);
    const found = roles.find(r => r.role_id === id);
    patchSeq += 1;
    Object.assign(found, {
      name: body.name ?? found.name,
      description: body.description ?? found.description,
      persona: body.persona ?? found.persona,
      model_override: body.model_override ?? found.model_override,
      revision: `rev-patched-${patchSeq}`,
    });
    return structuredClone(found);
  };
  const del = async (path, body) => {
    calls.push({method: 'DELETE', path, body});
    const id = decodeURIComponent(path.split('/')[3]);
    roles = roles.filter(r => r.role_id !== id);
    return {deleted: true, role_id: id};
  };

  let refreshCount = 0;
  const controller = rolesSettings({
    api, post, patch, del,
    listen: (el, ev, fn) => el.addEventListener(ev, fn),
    session: () => scope,
    refreshPeers: () => { refreshCount++; },
  });
  return {dom, calls, controller, getRefreshCount: () => refreshCount, setRoles: next => { roles = next; }};
}

test('roles settings creates, configures per-role tools, archives and deletes with exact name confirmation', async t => {
  const ui = setupRolesUI(t);
  await ui.controller.open();
  await tick();

  // Default role hides lifecycle archive/delete, create actions, and clean advanced actions.
  assert.equal(ui.dom.select('#role-lifecycle-section').hidden, true);
  assert.equal(ui.dom.select('#role-advanced-details').open, false);
  assert.equal(ui.dom.select('#role-advanced-actions').hidden, true);
  assert.equal(ui.dom.select('#role-create-actions').hidden, true);
  assert.equal(ui.dom.select('#role-tools-enabled').checked, true);

  // Switch to create mode: bottom create actions visible, blur/change do NOT trigger PATCH.
  ui.dom.select('#roles-new-btn').fire('click');
  assert.equal(ui.dom.select('#role-create-actions').hidden, false);
  assert.equal(ui.dom.select('#role-advanced-actions').hidden, true);
  ui.dom.select('#role-name').value = '英语老师';
  ui.dom.select('#role-name').fire('blur');
  ui.dom.select('#role-model-override').value = 'deepseek/deepseek-v4-pro';
  ui.dom.select('#role-model-override').fire('change');
  await tick();
  assert.equal(ui.calls.filter(c => c.method === 'PATCH').length, 0);

  // Cancel create mode returns cleanly to edit mode.
  ui.dom.select('#role-create-cancel-btn').fire('click');
  assert.equal(ui.dom.select('#role-create-actions').hidden, true);
  assert.equal(ui.dom.select('#role-name').value, '助手');

  // Re-enter create mode and submit a new role.
  ui.dom.select('#roles-new-btn').fire('click');
  ui.dom.select('#role-name').value = '英语老师';
  ui.dom.select('#role-description').value = '口语与写作';
  ui.dom.select('#role-persona').value = '使用英文对话并纠错。';
  ui.dom.select('#role-model-override').value = 'deepseek/deepseek-v4-pro';
  ui.dom.select('#role-create-tools-enabled').checked = true;
  ui.dom.select('#roles-form').fire('submit');
  await tick(); await tick();

  const createCall = ui.calls.find(c => c.method === 'POST' && c.path === '/api/roles');
  assert.ok(createCall);
  assert.equal(createCall.body.name, '英语老师');
  assert.equal(createCall.body.model_override, 'deepseek/deepseek-v4-pro');
  assert.equal(createCall.body.tools_enabled, true);

  // Selected role is now the newly created role with lifecycle visible and create actions hidden.
  assert.equal(ui.dom.select('#role-create-actions').hidden, true);
  assert.equal(ui.dom.select('#role-lifecycle-section').hidden, false);
  assert.equal(ui.dom.select('#role-archive-btn').hidden, false);
  assert.equal(ui.dom.select('#role-delete-box').hidden, true);

  // Toggle per-role tool permission -> hits /api/roles/{id}/workspace/permission.
  ui.dom.select('#role-tools-enabled').checked = false;
  ui.dom.select('#role-tools-enabled').fire('change');
  await tick(); await tick();
  const wsCall = ui.calls.find(c => c.path.endsWith('/workspace/permission'));
  assert.ok(wsCall);
  assert.equal(wsCall.body.enabled, false);
  assert.equal(wsCall.body.expected_revision, 'pol-new-1');

  // Archive role -> reveals 2-step delete confirmation box.
  ui.dom.select('#role-archive-btn').fire('click');
  await tick(); await tick();
  assert.equal(ui.dom.select('#role-delete-box').hidden, false);
  assert.equal(ui.dom.select('#role-delete-btn').disabled, true);

  // Wrong name keeps delete button disabled; exact name enables it.
  ui.dom.select('#role-delete-confirm-input').value = '英语';
  ui.dom.select('#role-delete-confirm-input').fire('input');
  assert.equal(ui.dom.select('#role-delete-btn').disabled, true);

  ui.dom.select('#role-delete-confirm-input').value = '英语老师';
  ui.dom.select('#role-delete-confirm-input').fire('input');
  assert.equal(ui.dom.select('#role-delete-btn').disabled, false);

  ui.dom.select('#role-delete-btn').fire('click');
  await tick(); await tick();
  const delCall = ui.calls.find(c => c.method === 'DELETE');
  assert.ok(delCall);
  assert.equal(delCall.path, '/api/roles/r_0123456789abcdef');
  assert.deepEqual(delCall.body, {confirm_name: '英语老师', expected_revision: 'rev-arch-2'});
});

test('role name and model override apply immediately with rollback, Escape revert, and queued revision chaining', async t => {
  let failModel = false;
  const firstPatchGate = deferred();
  let gateFirstName = true;
  const ui = setupRolesUI(t, {
    onCall: async (method, path, body) => {
      if (method === 'PATCH' && body?.model_override !== undefined && failModel) {
        throw Object.assign(new Error('busy'), {code: 'busy', messageKey: 'err.conv.busy_before_model_settings'});
      }
      if (method === 'PATCH' && body?.name === '灵素' && gateFirstName) {
        gateFirstName = false;
        await firstPatchGate.promise;
      }
      return undefined;
    },
  });
  await ui.controller.open();
  await tick();

  const nameInput = ui.dom.select('#role-name');
  const modelSelect = ui.dom.select('#role-model-override');

  // Empty name restores baseline and shows error with zero PATCH calls.
  nameInput.value = '   ';
  nameInput.fire('blur');
  await tick();
  assert.equal(nameInput.value, '助手');
  assert.equal(ui.dom.select('#role-name-status').dataset.tone, 'error');
  assert.equal(ui.calls.filter(c => c.method === 'PATCH').length, 0);

  // Escape reverts local edit and stops propagation so dialog stays open.
  nameInput.value = '临时名字';
  nameInput.fire('input');
  const esc = new Event('keydown', {cancelable: true});
  esc.key = 'Escape';
  nameInput.dispatchEvent(esc);
  assert.equal(nameInput.value, '助手');
  assert.equal(esc.defaultPrevented, true);

  // IME Enter does not commit.
  nameInput.value = '组字中';
  const imeEnter = new Event('keydown', {cancelable: true});
  imeEnter.key = 'Enter';
  imeEnter.isComposing = true;
  nameInput.dispatchEvent(imeEnter);
  await tick();
  assert.equal(ui.calls.filter(c => c.method === 'PATCH').length, 0);

  // Edit name (in-flight) and immediately change model override -> queued serially with updated revision!
  nameInput.value = '灵素';
  nameInput.fire('input');
  nameInput.fire('blur');
  modelSelect.value = 'deepseek/deepseek-v4-pro';
  modelSelect.fire('change');
  await tick();
  assert.equal(ui.calls.filter(c => c.method === 'PATCH').length, 1);

  firstPatchGate.resolve();
  await tick(); await tick(); await tick();
  const patches = ui.calls.filter(c => c.method === 'PATCH');
  assert.equal(patches.length, 2);
  assert.deepEqual(patches[0].body, {expected_revision: 'rev-def-1', name: '灵素'});
  assert.deepEqual(patches[1].body, {expected_revision: 'rev-patched-2', model_override: 'deepseek/deepseek-v4-pro'});
  assert.equal(ui.dom.select('#role-name-saved').hidden, false);
  assert.equal(ui.dom.select('#role-model-saved').hidden, false);

  // Model override failure rolls back select and displays inline error.
  failModel = true;
  modelSelect.value = '';
  modelSelect.fire('change');
  await tick(); await tick();
  assert.equal(modelSelect.value, 'deepseek/deepseek-v4-pro');
  assert.equal(ui.dom.select('#role-model-status').dataset.tone, 'error');
});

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

test('advanced settings reveals Save/Cancel only when dirty, preserves name_default on save, and supports Cancel', async t => {
  const ui = setupRolesUI(t);
  await ui.controller.open();
  await tick();

  assert.equal(ui.dom.select('#role-advanced-actions').hidden, true);
  ui.dom.select('#role-description').value = '临时简介';
  ui.dom.select('#role-description').fire('input');
  assert.equal(ui.dom.select('#role-advanced-actions').hidden, false);

  // Cancel reverts draft and hides action buttons.
  ui.dom.select('#role-advanced-cancel-btn').fire('click');
  assert.equal(ui.dom.select('#role-description').value, '');
  assert.equal(ui.dom.select('#role-advanced-actions').hidden, true);

  // Edit description and save via advanced Save button -> omits name to preserve name_default=true.
  ui.dom.select('#role-description').value = '日常工作与生活助理';
  ui.dom.select('#role-description').fire('input');
  assert.equal(ui.dom.select('#role-advanced-actions').hidden, false);
  ui.dom.select('#role-advanced-save-btn').fire('click');
  await tick(); await tick();

  const patchCall = ui.calls.find(c => c.method === 'PATCH');
  assert.ok(patchCall);
  assert.equal('name' in patchCall.body, false, 'unchanged name must be omitted to keep name_default=true');
  assert.equal('model_override' in patchCall.body, false);
  assert.equal(patchCall.body.description, '日常工作与生活助理');
  assert.equal(ui.dom.select('#role-advanced-actions').hidden, true);
  assert.equal(ui.dom.select('#role-advanced-saved').hidden, false);
  assert.equal(ui.dom.select('#role-name').disabled, false);
  assert.equal(ui.dom.select('#role-description').disabled, false);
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

test('name blur-save completes after dialog close, Enter+blur deduplicates, duplicate name rolls back, and conflict reloads latest', async t => {
  const enterGate = deferred();
  let mode = 'enter-gate';
  let serverName = '助手';
  let serverRev = 'rev-def-1';
  const ui = setupRolesUI(t, {
    onCall: async (method, path, body) => {
      if (method === 'GET' && path === '/api/roles/default?check_sync=1' && mode === 'conflict') {
        return {
          role_id: 'default', default: true, name: '远端已改名', name_default: false,
          description: '', persona: '', model_override: '',
          tools: {enabled: true}, effective_tools_enabled: true, archived: false,
          revision: 'rev-remote-9',
          workspace_status: {authorized: true, supported: true, policy_revision: 'pol-1', execution_mode: 'standard', allowed_items: []},
        };
      }
      if (method === 'PATCH') {
        if (mode === 'enter-gate') {
          await enterGate.promise;
          serverName = body.name;
          serverRev = 'rev-2';
          return undefined;
        }
        if (mode === 'duplicate') {
          throw Object.assign(new Error('dup'), {code: 'conflict', messageKey: 'err.role.name_duplicate'});
        }
        if (mode === 'conflict') {
          throw Object.assign(new Error('conflict'), {code: 'revision_conflict', messageKey: 'err.role.revision_conflict'});
        }
      }
      return undefined;
    },
  });
  await ui.controller.open();
  await tick();

  const nameInput = ui.dom.select('#role-name');

  // 1. Enter immediately followed by blur deduplicates identical in-flight name and still shows ✓ Saved.
  nameInput.value = '灵素';
  nameInput.fire('input');
  const enter = new Event('keydown', {cancelable: true});
  enter.key = 'Enter';
  nameInput.dispatchEvent(enter);
  nameInput.fire('blur');
  enterGate.resolve();
  await tick(); await tick(); await tick();
  assert.equal(ui.calls.filter(c => c.method === 'PATCH').length, 1);
  assert.equal(ui.dom.select('#role-name-saved').hidden, false);

  // 2. Duplicate name error rolls back input to server-confirmed name.
  mode = 'duplicate';
  nameInput.value = '重名角色';
  nameInput.fire('input');
  nameInput.fire('blur');
  await tick(); await tick();
  assert.equal(nameInput.value, '灵素');
  assert.equal(ui.dom.select('#role-name-status').dataset.tone, 'error');
  assert.match(ui.dom.select('#role-name-status').textContent, /同名/);

  // 3. Revision conflict reloads latest server name and shows conflict hint.
  mode = 'conflict';
  nameInput.value = '本地旧基线改名';
  nameInput.fire('input');
  nameInput.fire('blur');
  await tick(); await tick(); await tick();
  assert.equal(nameInput.value, '远端已改名');
  assert.equal(ui.dom.select('#role-name-status').dataset.tone, 'error');

  // 4. Editing name and immediately closing the dialog still completes the queued PATCH and refreshes peers.
  mode = 'normal';
  const patchesBeforeClose = ui.calls.filter(c => c.method === 'PATCH').length;
  const peersBeforeClose = ui.getRefreshCount();
  nameInput.value = '关窗前改名';
  nameInput.fire('input');
  nameInput.fire('blur');
  ui.dom.select('#settings').close();
  await tick(); await tick();
  const patchesAfterClose = ui.calls.filter(c => c.method === 'PATCH');
  assert.equal(patchesAfterClose.length, patchesBeforeClose + 1);
  assert.equal(patchesAfterClose.at(-1).body.name, '关窗前改名');
  assert.equal(ui.getRefreshCount(), peersBeforeClose + 1);
});
