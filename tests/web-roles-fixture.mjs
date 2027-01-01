import {domFixture} from './web-fixture.mjs';
import {rolesSettings} from '../web/roles-settings.mjs';
import {setLocale} from '../web/sharedweb/i18n.mjs';

export function setupRolesUI(t, {initialRoles, models = ['deepseek/deepseek-flash', 'deepseek/deepseek-v4-pro'], defaultModel = 'deepseek/deepseek-flash', onCall} = {}) {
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
