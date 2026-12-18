// Bounded observation of the optional plugin through the existing private Gateway.
// Active runs (one per session) are never evicted while in flight; settled runs
// enter the bounded LRU keyed by (session, run).
export class PromptMonitor {
  constructor(application, instance, readStatus, roleApplications = null) {
    this.application = application ?? {mode: 'unsupported', state: 'degraded', reason: 'unsupported'};
    this.roleApplications = roleApplications && typeof roleApplications === 'object' ? roleApplications : null;
    this.instance = instance;
    this.readStatus = readStatus;
    this.active = new Map();          // `${session}\0${run}` -> {session, roleId}
    this.activeBySession = new Map(); // session -> `${session}\0${run}`
    this.settled = new Map();         // `${session}\0${run}` -> {session, roleId} (LRU)
  }

  get runs() {
    const out = new Map();
    for (const [k, v] of this.settled) out.set(k, v.session);
    for (const [k, v] of this.active) out.set(k, v.session);
    return out;
  }

  _applicationFor(roleId) {
    if (roleId && this.roleApplications && Object.prototype.hasOwnProperty.call(this.roleApplications, roleId) && this.roleApplications[roleId]) {
      return this.roleApplications[roleId];
    }
    return this.application;
  }

  _key(run, session) {
    return `${session}\0${run}`;
  }

  _settleKey(key, entry) {
    this.active.delete(key);
    if (this.activeBySession.get(entry.session) === key) {
      this.activeBySession.delete(entry.session);
    }
    if (this.settled.has(key)) this.settled.delete(key);
    this.settled.set(key, entry);
    this._trimSettled();
  }

  _trimSettled() {
    const maxSettled = Math.max(0, 16 - this.active.size);
    while (this.settled.size > maxSettled) {
      this.settled.delete(this.settled.keys().next().value);
    }
  }

  begin(run, session, roleId = '') {
    const key = this._key(run, session);
    if (this.active.has(key) || this.settled.has(key)) return;
    const prevKey = this.activeBySession.get(session);
    if (prevKey && prevKey !== key) {
      const prevEntry = this.active.get(prevKey);
      if (prevEntry) this._settleKey(prevKey, prevEntry);
    }
    this.active.set(key, {session, roleId});
    this.activeBySession.set(session, key);
    this._trimSettled();
  }

  async status(run, session, terminal = false, roleId = '') {
    const key = this._key(run, session);
    const tracked = this.active.get(key) ?? this.settled.get(key);
    if (!tracked || tracked.session !== session) return null;
    const expected = this._applicationFor(roleId || tracked.roleId);
    let application = {...expected};
    try {
      const record = await this.readStatus({instance: this.instance, run, session, settle: Boolean(terminal)});
      const observed = record?.application;
      if (record?.instance === this.instance && record.run === run && record.session === session &&
          observed?.revision === expected.revision && observed.mode === expected.mode &&
          ['applied', 'degraded'].includes(observed.state)) {
        application = {...expected, state: observed.state,
          ...(observed.state === 'degraded' ? {reason: 'unconfirmed'} : {})};
      }
    } catch { /* Optional status lookup never affects model execution. */ }
    if (terminal && application.state === 'pending') application = {...application, state: 'degraded', reason: 'unconfirmed'};
    if (terminal && this.active.has(key)) {
      this._settleKey(key, tracked);
    }
    return application;
  }
}
