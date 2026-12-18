import {existsSync, readFileSync, statSync} from 'node:fs';
import {createHash} from 'node:crypto';
import {isAbsolute} from 'node:path';
import {loadRoleMap, parseSessionKey} from './role.mjs';

const validID = value => typeof value === 'string' && /^[A-Za-z0-9_-]{16,128}$/.test(value);

function validPlanBody(body) {
  return Boolean(body && typeof body.text === 'string' && body.text.length <= 16384 &&
    ['replace', 'append'].includes(body.application?.mode) &&
    /^default-chat-v[12]-[a-f0-9]{16}$/.test(body.application?.revision) &&
    createHash('sha256').update(body.text).digest('hex') === body.digest);
}

function readPlan(planURL) {
  if (statSync(planURL).size > 256 * 1024) return null;
  const plan = JSON.parse(readFileSync(planURL, 'utf8'));
  if (plan.version !== 1 || !validID(plan.instance) || !validPlanBody(plan)) return null;
  if (plan.roles !== undefined) {
    if (!plan.roles || typeof plan.roles !== 'object' || Array.isArray(plan.roles)) return null;
    for (const rp of Object.values(plan.roles)) {
      if (!validPlanBody(rp)) return null;
    }
  }
  return plan;
}

function resolveRolePlan(plan, roleId) {
  if (!plan) return null;
  const entry = roleId && plan.roles && Object.prototype.hasOwnProperty.call(plan.roles, roleId)
    ? plan.roles[roleId]
    : plan;
  return {instance: plan.instance, application: entry.application, text: entry.text, digest: entry.digest};
}

function readRolePrompts(promptsPath) {
  if (!promptsPath || !isAbsolute(promptsPath) || !existsSync(promptsPath)) return null;
  if (statSync(promptsPath).size > 512 * 1024) return null;
  const parsed = JSON.parse(readFileSync(promptsPath, 'utf8'));
  if (!parsed || parsed.version !== 1 || typeof parsed.roles !== 'object' || !parsed.roles) return null;
  return parsed.roles;
}

function buildRoleOverlay(rolePrompt) {
  if (!rolePrompt || typeof rolePrompt !== 'object') return '';
  const parts = [];
  // Per ADR-AST-023: when name_default is true, do NOT force-inject the
  // localized fallback "助手" so native placeholder behavior stays intact.
  if (rolePrompt.name_default === false && typeof rolePrompt.name === 'string' && rolePrompt.name.trim()) {
    parts.push(`Your registered display name in Asterhand is ${JSON.stringify(rolePrompt.name.trim())}.`);
  }
  if (typeof rolePrompt.persona === 'string' && rolePrompt.persona.trim()) {
    parts.push(`Role persona configured by the user:\n${rolePrompt.persona.trim()}`);
  }
  return parts.join('\n\n');
}

export default {
  id: 'asterhand-chat-policy',
  name: 'Asterhand chat policy',
  register(api) {
    if (typeof api.on !== 'function') return;
    // OpenClaw captures plugin source into a separate immutable directory.
    // Mutable policy/role paths therefore come only from trusted host config.
    const cfg = api.pluginConfig ?? {};
    const {policyPath: planURL, roleMapPath, rolePromptsPath} = cfg;
    if (typeof roleMapPath === 'string' && isAbsolute(roleMapPath)) {
      try { loadRoleMap(roleMapPath); } catch {}
    }
    const defaultToolsAllow = Array.isArray(cfg.toolsAllow) ? cfg.toolsAllow : [];
    const roleToolsAllow = cfg.roleToolsAllow && typeof cfg.roleToolsAllow === 'object' ? cfg.roleToolsAllow : null;
    if (typeof planURL !== 'string' || !isAbsolute(planURL)) return;

    // Separate active snapshots & observations from bounded 16-item settled LRU
    // so concurrent short turns across roles never evict an active long turn.
    const MAX_ACTIVE_OBS = 128;
    const MAX_SETTLED_OBS = 16;
    const turnSnapshots = new Map();   // sessionKey[\0runId] -> pinned snapshot
    const activeObs = new Map();       // `${session}\0${run}` -> record
    const activeBySession = new Map(); // session -> `${session}\0${run}`
    const settledObs = new Map();      // `${session}\0${run}` -> record (LRU <= 16)
    const runKeyIndex = new Map();     // runId -> `${session}\0${run}`

    const settleKey = key => {
      if (!key) return;
      const rec = activeObs.get(key);
      if (!rec) return;
      activeObs.delete(key);
      if (rec.session && activeBySession.get(rec.session) === key) {
        activeBySession.delete(rec.session);
      }
      if (settledObs.has(key)) settledObs.delete(key);
      else if (settledObs.size >= MAX_SETTLED_OBS) {
        const oldest = settledObs.keys().next().value;
        const oldRec = settledObs.get(oldest);
        settledObs.delete(oldest);
        if (oldRec?.run && runKeyIndex.get(oldRec.run) === oldest) runKeyIndex.delete(oldRec.run);
      }
      settledObs.set(key, rec);
      if (rec.run) runKeyIndex.set(rec.run, key);
    };

    const deleteObs = (session, run) => {
      const key = `${session ?? ''}\0${run}`;
      activeObs.delete(key);
      if (session && activeBySession.get(session) === key) activeBySession.delete(session);
      settledObs.delete(key);
      if (runKeyIndex.get(run) === key) runKeyIndex.delete(run);
    };

    const rememberActiveObs = (session, run, record) => {
      const key = `${session ?? ''}\0${run}`;
      if (record === null) {
        deleteObs(session, run);
        return;
      }
      if (session) {
        const prevKey = activeBySession.get(session);
        if (prevKey && prevKey !== key) settleKey(prevKey);
      }
      settledObs.delete(key);
      activeObs.delete(key);
      while (activeObs.size >= MAX_ACTIVE_OBS) {
        settleKey(activeObs.keys().next().value);
      }
      activeObs.set(key, record);
      if (session) activeBySession.set(session, key);
      runKeyIndex.set(run, key);
    };

    const toolsForRole = roleId => {
      if (roleToolsAllow && Object.prototype.hasOwnProperty.call(roleToolsAllow, roleId) && Array.isArray(roleToolsAllow[roleId])) {
        return roleToolsAllow[roleId];
      }
      return defaultToolsAllow;
    };

    // Private metadata only, behind Gateway authentication and operator.read.
    // No transcript, tool, policy mutation, or public UI method is exposed.
    api.registerGatewayMethod?.('asterhand.chat.promptStatus', ({params, respond}) => {
      let record = null;
      let matchedKey = '';
      if (validID(params.run)) {
        const directKey = `${params.session ?? ''}\0${params.run}`;
        if (activeObs.has(directKey)) { record = activeObs.get(directKey); matchedKey = directKey; }
        else if (settledObs.has(directKey)) { record = settledObs.get(directKey); matchedKey = directKey; }
        if (!record) {
          const indexedKey = runKeyIndex.get(params.run);
          if (indexedKey) {
            record = activeObs.get(indexedKey) ?? settledObs.get(indexedKey) ?? null;
            matchedKey = indexedKey;
          }
        }
      }
      const matched = record && record.instance === params.instance && record.session === params.session ? record : null;
      if (matched && params.settle === true && matchedKey && activeObs.has(matchedKey)) {
        settleKey(matchedKey);
        if (matched.sessionKey) {
          turnSnapshots.delete(`${matched.sessionKey}\0${matched.run}`);
          if (turnSnapshots.get(matched.sessionKey)?.runId === matched.run) {
            turnSnapshots.delete(matched.sessionKey);
          }
        }
      }
      respond(true, {record: matched});
    }, {scope: 'operator.read', profileAccess: 'independent'});

    let initialPlan = null;
    try { initialPlan = readPlan(planURL); } catch {}

    api.on('before_prompt_build', (_event, context) => {
      try {
        const parsed = parseSessionKey(context.sessionKey);
        if (!parsed) return;
        const plan = readPlan(planURL);
        if (!plan) return;
        const rolePlan = resolveRolePlan(plan, parsed.roleId);
        context.hookInvocation?.assertActive();
        const roleTools = toolsForRole(parsed.roleId);
        let overlay = '';
        let personaRevision = '';
        try {
          const prompts = readRolePrompts(rolePromptsPath);
          const rolePrompt = prompts?.[parsed.roleId];
          overlay = buildRoleOverlay(rolePrompt);
          personaRevision = rolePrompt?.persona_revision ?? '';
        } catch {}
        const combinedText = overlay ? `${rolePlan.text}\n\n${overlay}` : rolePlan.text;
        const snapshot = {
          plan: rolePlan,
          roleId: parsed.roleId,
          runId: context.runId ?? '',
          personaRevision,
          expectedText: combinedText,
          expectedTools: roleTools,
        };
        if (context.runId) {
          turnSnapshots.set(`${context.sessionKey}\0${context.runId}`, snapshot);
        }
        turnSnapshots.set(context.sessionKey, snapshot);
        return rolePlan.application.mode === 'replace'
          ? {systemPrompt: combinedText, toolsAllow: roleTools}
          : {appendSystemContext: combinedText, toolsAllow: roleTools};
      } catch { /* Optional prompt customization never blocks a turn. */ }
    });

    api.on('llm_input', (event, context) => {
      const parsed = parseSessionKey(context.sessionKey);
      if (!validID(event.runId) || !parsed) return;
      rememberActiveObs(event.sessionId, event.runId, null);
      try {
        const snapKey = `${context.sessionKey}\0${event.runId}`;
        const snapshot = turnSnapshots.get(snapKey) ?? turnSnapshots.get(context.sessionKey) ?? null;
        turnSnapshots.delete(snapKey);
        let rolePlan = snapshot?.plan ?? null;
        if (!rolePlan) {
          let rawPlan = initialPlan;
          try { rawPlan = readPlan(planURL) ?? initialPlan; } catch {}
          rolePlan = resolveRolePlan(rawPlan, parsed.roleId);
        }
        if (!rolePlan) return;
        const expectedText = snapshot?.expectedText ?? rolePlan.text;
        const expectedTools = snapshot?.expectedTools ?? toolsForRole(parsed.roleId);
        const effective = event.systemPrompt ?? '';
        const applied = rolePlan.application.mode === 'replace'
          ? effective.startsWith(expectedText)
          : effective.includes(expectedText);
        const safeTools = Array.isArray(event.tools) &&
          event.tools.every(tool => expectedTools.includes(tool.name ?? tool.function?.name));
        const application = {
          ...rolePlan.application,
          state: applied && safeTools ? 'applied' : 'degraded',
          ...(applied && safeTools ? {} : {reason: 'unconfirmed'}),
        };
        rememberActiveObs(event.sessionId, event.runId, {
          instance: rolePlan.instance,
          run: event.runId,
          session: event.sessionId,
          sessionKey: context.sessionKey,
          application,
        });
      } catch { /* Missing observations remain unconfirmed; chat continues. */ }
    });

    api.on('agent_end', (event, context) => {
      const sessionKey = context?.sessionKey ?? event?.sessionKey;
      const runId = context?.runId ?? event?.runId;
      const sessionId = context?.sessionId ?? event?.sessionId;
      if (sessionKey) {
        if (runId) turnSnapshots.delete(`${sessionKey}\0${runId}`);
        turnSnapshots.delete(sessionKey);
      }
      if (validID(runId)) {
        const key = (sessionId ? `${sessionId}\0${runId}` : '') || runKeyIndex.get(runId);
        if (key && activeObs.has(key)) settleKey(key);
        else {
          const indexed = runKeyIndex.get(runId);
          if (indexed && activeObs.has(indexed)) settleKey(indexed);
        }
      } else if (sessionId) {
        const activeKey = activeBySession.get(sessionId);
        if (activeKey) settleKey(activeKey);
      }
    });
  },
};
