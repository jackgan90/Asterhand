import test from 'node:test';
import assert from 'node:assert/strict';
import {tick, deferred} from './web-fixture.mjs';
import {setupRolesUI} from './web-roles-fixture.mjs';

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

test('name blur-save completes after dialog close, Enter+blur deduplicates, duplicate name rolls back, and conflict reloads latest', async t => {
  const enterGate = deferred();
  let mode = 'enter-gate';
  const ui = setupRolesUI(t, {
    onCall: async (method, path) => {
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
