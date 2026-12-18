// Only native lifecycle fields are used. Message text and model output cannot
// declare connectivity or clear a failed request. No extra provider request.
// Model failures are tracked independently per agent so one role's model/quota
// failure never poisons another role's connection status.
function agentFromSessionKey(sessionKey) {
  if (typeof sessionKey === 'string') {
    const match = sessionKey.match(/^agent:([^:]+):/);
    if (match) return match[1];
  }
  return 'main';
}

export class ConnectionState {
  failedByAgent = new Map();

  event(frame) {
    const event = frame.payload;
    if (frame.event !== 'chat' || !event?.runId || !event.sessionKey) return;
    const agent = agentFromSessionKey(event.sessionKey);
    if (event.state === 'error' || event.state === 'final' && event.message?.stopReason === 'error') {
      this.failedByAgent.set(agent, true);
    } else if (event.state === 'final') {
      this.failedByAgent.set(agent, false);
    }
  }

  snapshot(gateway, agentId) {
    if (gateway.reconnecting) return {state: 'connecting'};
    const failed = agentId
      ? this.failedByAgent.get(agentId) === true
      : this.failedByAgent.get('main') === true;
    return {state: !failed && gateway.authenticated && gateway.socket?.readyState === 1 ? 'connected' : 'unavailable'};
  }
}
