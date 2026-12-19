import {failure} from './gateway.mjs';

// A missing session is a read-only empty page. This key is
// shorter than any product conversation ID and cannot address a user turn.
function probeParams(agent) {
  return {sessionKey: `agent:${agent}:asterhand:probe`, limit: 1};
}

async function probe(gateway, agent, timeout) {
  try {
    await gateway.rpc('chat.history', probeParams(agent), timeout);
    return 'ready';
  } catch (error) {
    // Match the pinned runtime's structured refusal, never a chat message,
    // generic timeout, database corruption or unrelated provider failure.
    const details = error.native?.details;
    if (error.message_key === 'err.chatbridge.response_timeout') return 'timeout';
    if (error.native?.code !== 'UNAVAILABLE') return 'unavailable';
    if (details?.code === 'agent-database-inspection-pending') return 'connecting';
    if (details?.code === 'agent-database-inspection-failed' &&
        details.agentId === agent && typeof details.reason === 'string' &&
        details.reason.startsWith('prepared model runtime publication was superseded for ')) {
      return 'conflict';
    }
    return 'unavailable';
  }
}

// Preparation can outlast a business RPC. Poll in rounds within the original
// startup budget, leaving room in the bridge's 16 outstanding RPC slots.
export async function checkAdmission(gateway, roles, deadline) {
  const blocked = new Map(roles.map(role => [role.agent_id, 'connecting']));
  let conflict = false;
  while (Date.now() < deadline) {
    const pending = [...blocked.keys()].filter(agent => blocked.get(agent) === 'connecting');
    if (!pending.length) break;
    for (let i = 0; i < pending.length && Date.now() < deadline; i += 4) {
      await Promise.all(pending.slice(i, i + 4).map(async agent => {
        const state = await probe(gateway, agent, Math.max(1, Math.min(15000, deadline - Date.now())));
        if (state === 'ready') blocked.delete(agent);
        else blocked.set(agent, state);
        if (state === 'conflict') conflict = true;
      }));
    }
    if (blocked.size < roles.length || ![...blocked.values()].includes('connecting')) break;
    await nextCheck(deadline);
  }
  return {blocked, conflict, deadline};
}

function nextCheck(deadline) {
  return new Promise(resolve => setTimeout(resolve, Math.max(0, Math.min(500, deadline - Date.now()))));
}

// Published Gateways may serve other roles. Recheck a slow role separately,
// never restart the process or repeat the operation that prompted the check.
export async function roleState(gateway, admission, agent, action) {
  const {blocked, deadline} = admission;
  if (!blocked.has(agent)) return 'ready';
  const pending = () => blocked.get(agent) === 'connecting' && Date.now() < deadline;
  if (action === 'connection' && !pending()) return 'unavailable';
  const limit = action === 'connect' || action === 'connection' ? 800 : 5000;
  // A role may have finished preparing while nobody was watching it. Always
  // allow one fresh read on demand. Only the read-only queue preparation may
  // wait; no creation or submission is held here for later dispatch.
  do {
    const left = deadline - Date.now();
    const state = await probe(gateway, agent, left > 0 ? Math.min(limit, left) : limit);
    if (state === 'ready') blocked.delete(agent);
    if (!blocked.has(agent)) return 'ready';
    if (state !== 'timeout') blocked.set(agent, state);
    if (action !== 'prepare' || !pending()) break;
    await nextCheck(deadline);
  } while (pending());
  if (!blocked.has(agent)) return 'ready';
  return pending() ? 'connecting' : 'unavailable';
}

export function admissionFailure(action, state) {
  if (action === 'submit') {
    return failure('rejected', 'err.chatbridge.preflight_failed', 'Session verification failed before sending.');
  }
  if (state === 'connecting') {
    return failure('unavailable', 'err.conv.runtime.starting_draft_kept', 'Chat is still starting.');
  }
  return failure('unavailable', 'err.conv.runtime.recovery_failed', 'Could not restore this assistant’s conversations.');
}
