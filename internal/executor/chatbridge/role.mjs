import {existsSync, readFileSync} from 'node:fs';

const agentByRole = new Map();
const roleByAgent = new Map();
const entryByRole = new Map();
const entryByAgent = new Map();
let currentEpoch = 0;

function resetMaps() {
  agentByRole.clear();
  roleByAgent.clear();
  entryByRole.clear();
  entryByAgent.clear();
  currentEpoch = 0;
}

function registerEntry(entry) {
  if (!entry || typeof entry.role_id !== 'string' || !entry.role_id || typeof entry.agent_id !== 'string' || !entry.agent_id) {
    return;
  }
  agentByRole.set(entry.role_id, entry.agent_id);
  roleByAgent.set(entry.agent_id, entry.role_id);
  entryByRole.set(entry.role_id, entry);
  entryByAgent.set(entry.agent_id, entry);
}

export function loadRoleMap(filePath) {
  if (!filePath || !existsSync(filePath)) return false;
  const parsed = JSON.parse(readFileSync(filePath, 'utf8'));
  if (!parsed || typeof parsed !== 'object' || !parsed.roles || typeof parsed.roles !== 'object') {
    return false;
  }
  resetMaps();
  currentEpoch = Number.isInteger(parsed.gateway_epoch) ? parsed.gateway_epoch : 0;
  for (const entry of Object.values(parsed.roles)) {
    registerEntry(entry);
  }
  return entryByRole.size > 0;
}

function initDefaultRoles() {
  const envMap = process.env.ASTERHAND_ROLE_MAP_PATH;
  if (envMap && loadRoleMap(envMap)) return;
  const legacy = JSON.parse(readFileSync(new URL('./role.json', import.meta.url), 'utf8'));
  registerEntry({role_id: legacy.role_id, agent_id: legacy.agent_id, tools_enabled: true});
}

initDefaultRoles();

export function gatewayEpoch() {
  return currentEpoch;
}

export function roleEntryForRole(role = 'default') {
  return entryByRole.get(role) ?? null;
}

export function roleEntryForAgent(agentId) {
  return entryByAgent.get(agentId) ?? null;
}

export function allRoleEntries() {
  return [...entryByRole.values()];
}

export function agentForRole(role = 'default') {
  return agentByRole.get(role);
}

export function roleForAgent(agentId) {
  return roleByAgent.get(agentId);
}

export function sessionKey(binding) {
  const roleId = binding?.role_id || 'default';
  const agentId = agentForRole(roleId);
  if (!agentId) throw new Error('Unknown conversation role');
  return `agent:${agentId}:asterhand:${binding.key}`;
}

export function parseSessionKey(session) {
  if (typeof session !== 'string') return null;
  const match = session.match(/^agent:([A-Za-z0-9_-]+):asterhand:([a-zA-Z0-9_-]{1,128})$/);
  if (!match) return null;
  const [, agentId, key] = match;
  const roleId = roleByAgent.get(agentId);
  if (!roleId) return null;
  return {agentId, roleId, conversationKey: key};
}

export function conversationKey(session) {
  return parseSessionKey(session)?.conversationKey ?? null;
}
