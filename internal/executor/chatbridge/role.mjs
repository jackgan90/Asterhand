import {readFileSync} from 'node:fs';

// One product role is published today. Omitted IDs are legacy bindings.
const {role_id, agent_id} = JSON.parse(readFileSync(new URL('./role.json', import.meta.url), 'utf8'));
const prefix = `agent:${agent_id}:asterhand:`;

export function agentForRole(role = role_id) {
  return role === role_id ? agent_id : undefined;
}

export function sessionKey(binding) {
  if (!agentForRole(binding.role_id)) throw new Error('Unknown conversation role');
  return prefix + binding.key;
}

export function conversationKey(session) {
  if (typeof session !== 'string' || !session.startsWith(prefix)) return null;
  const key = session.slice(prefix.length);
  return /^[a-zA-Z0-9_-]{1,128}$/.test(key) ? key : null;
}
