import path from 'node:path';
import {registerSandboxBackend} from 'openclaw/plugin-sdk/sandbox';
import {declareAgentWorkspaceAccess, registerAgentWorkspaceAccess} from 'openclaw/plugin-sdk/agent-workspace-runtime';
import {buildImageResizeSideGrid, getImageMetadata} from 'openclaw/plugin-sdk/media-runtime';
import {optimizeImageToJpeg, optimizeImageToPng} from 'openclaw/plugin-sdk/web-media';
import {allowedTools, fileClient} from './files.mjs';
import {turnPrompt} from './turn-prompt.mjs';
import {memoryFiles} from './memory.mjs';
import {createBatchCoordinator} from './batch.mjs';
import {createWorkspaceTools} from './tools.mjs';
import {allRoleEntries, gatewayEpoch, loadRoleMap, parseSessionKey} from './role.mjs';

function normalizeDir(p) {
  if (typeof p !== 'string' || !p) return '';
  const resolved = path.resolve(p);
  return process.platform === 'win32' ? resolved.toLowerCase() : resolved;
}

export default {
  id: 'asterhand-workspace',
  register(api) {
    const lifetime = new AbortController();
    const cfg = api.pluginConfig ?? {};
    const denied = async () => {
      throw new Error('Process execution is disabled');
    };

    const multiRoleLoaded = typeof cfg.roleMapPath === 'string' && loadRoleMap(cfg.roleMapPath);
    const epoch = multiRoleLoaded ? gatewayEpoch() : 0;

    const bundlesByAgent = new Map();
    const bundlesByWorkspace = new Map();
    const workspaceReleases = [];

    const registerRoleBundle = roleCfg => {
      const client = fileClient(roleCfg);
      const memory = memoryFiles(client, lifetime.signal);
      const coordinator = createBatchCoordinator(client, {
        gatewayEpoch: roleCfg.gatewayEpoch,
        agentId: roleCfg.agentId,
      });
      const bundle = {
        roleId: roleCfg.roleId ?? 'default',
        agentId: roleCfg.agentId ?? 'main',
        policy: roleCfg.policy,
        modelHasVision: roleCfg.modelHasVision === true,
        client,
        memory,
        coordinator,
      };
      bundlesByAgent.set(bundle.agentId, bundle);
      bundlesByWorkspace.set(normalizeDir(client.workspace), bundle);
      declareAgentWorkspaceAccess(client.workspace);
      const release = registerAgentWorkspaceAccess(client.workspace, {
        bridge: client.bootstrapBridge,
        memoryFiles: memory,
        loadSkills: async () => ({entries: [], executionEntries: [], runtime: {platform: process.platform, bins: []}}),
        installSkillDependencies: denied,
      });
      workspaceReleases.push(release);
      return bundle;
    };

    if (multiRoleLoaded) {
      for (const entry of allRoleEntries()) {
        if (!entry.tools_enabled || entry.archived) continue;
        registerRoleBundle({
          workspace: entry.workspace,
          workspaceId: entry.workspace_id,
          roleId: entry.role_id,
          agentId: entry.agent_id,
          gatewayEpoch: epoch,
          endpoint: cfg.endpoint,
          token: cfg.token,
          policy: entry.policy,
          modelHasVision: entry.model_has_vision === true,
          userHome: cfg.userHome,
        });
      }
    } else {
      registerRoleBundle({
        ...cfg,
        roleId: 'default',
        agentId: 'main',
      });
    }

    const resolveBundle = ctx => {
      const agentId = ctx?.agentId ?? parseSessionKey(ctx?.sessionKey)?.agentId;
      if (agentId) return bundlesByAgent.get(agentId) ?? null;
      const wsDir = normalizeDir(ctx?.workspaceDir ?? ctx?.agentWorkspaceDir);
      if (wsDir) return bundlesByWorkspace.get(wsDir) ?? null;
      if (!multiRoleLoaded) return bundlesByAgent.get('main') ?? null;
      return null;
    };

    const releaseBackend = registerSandboxBackend('asterhand-files', {
      resolveWorkdir: ctx => {
        const bundle = resolveBundle(ctx);
        if (!bundle) throw new Error('Workspace sandbox is not authorized for this agent');
        return bundle.client.workspace;
      },
      factory: async ctx => {
        const bundle = resolveBundle(ctx);
        if (!bundle) throw new Error('Workspace sandbox is not authorized for this agent');
        return {
          id: 'asterhand-files',
          runtimeId: `asterhand-${bundle.agentId}-${bundle.policy}`,
          runtimeLabel: 'Asterhand workspace files',
          workdir: bundle.client.workspace,
          buildExecSpec: denied,
          runShellCommand: denied,
          createFsBridge: () => bundle.client.bootstrapBridge,
        };
      },
    });

    const mediaSDK = {buildImageResizeSideGrid, getImageMetadata, optimizeImageToJpeg, optimizeImageToPng};
    // M0-5 verified OpenClawPluginToolFactory with static names list:
    // every role gets its own isolated client, memory adapter, and session-scoped coordinator.
    api.registerTool(ctx => {
      const bundle = resolveBundle(ctx);
      if (!bundle) return [];
      const scopedCoordinator = bundle.coordinator.forContext({
        agentId: bundle.agentId,
        sessionKey: ctx?.sessionKey ?? '',
      });
      return createWorkspaceTools({
        api,
        client: bundle.client,
        memory: bundle.memory,
        coordinator: scopedCoordinator,
        mediaSDK,
        agentId: bundle.agentId,
        modelHasVision: bundle.modelHasVision,
      });
    }, {names: [...allowedTools]});

    api.on('before_prompt_build', (_event, context) => {
      const bundle = resolveBundle(context);
      if (!bundle) return {toolsAllow: []};
      return turnPrompt(bundle.client, context);
    });
    api.on('before_tool_call', (event, context) => {
      const bundle = resolveBundle(context);
      if (!bundle) return {block: true, blockReason: 'Workspace tool is not authorized'};
      return bundle.coordinator.beforeToolCall(event, context);
    });
    api.on('after_tool_call', (event, context) => {
      const bundle = resolveBundle(context);
      if (!bundle) return;
      return bundle.coordinator.afterToolCall(event, context);
    });
    api.on('gateway_stop', () => {
      lifetime.abort();
      releaseBackend();
      for (const release of workspaceReleases) release();
    });
  },
};
