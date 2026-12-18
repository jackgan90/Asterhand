# 单节点多角色系统（Multi-Role System）M0 运行时预检说明

## 预检目的与结论

本预检用于在正式进入 M1–M4 开发之前，以独立可控的本地模型夹具和可复现自动化测试验证锁定版 OpenClaw `2026.10.7`（Node `v24.22.1`）在单受管 Gateway 托管多 Agent 架构下的真实行为与边界。

- **结论**：M0-1 至 M0-8 全部 **passed**，确认采用 **单受管 OpenClaw Gateway 多 Agent** 正式方案，不触发 [ADR-AST-022](../../../assistant/adr/022-single-node-multi-role-architecture.md) 中的每角色独立进程降级预案。
- **源码入口**：[multi_role_preflight_test.go](../../../../internal/executor/multi_role_preflight_test.go)
- **前置条件**：本机具备已校验的锁定版 OpenClaw `2026.10.7` + Node `v24.22.1` 运行时目录（可来自构建产物或本地安装目录），显式设置环境变量 `ASTERHAND_CHAT_RUNTIME=1`、`ASTERHAND_CHAT_NODE=<path-to-node.exe>`、`ASTERHAND_CHAT_ENTRY=<path-to-openclaw.mjs>`。
- **复现命令**（Windows PowerShell）：
  ```powershell
  $env:ASTERHAND_CHAT_RUNTIME = "1"
  $env:ASTERHAND_CHAT_NODE = "<runtime-root>\node\node.exe"
  $env:ASTERHAND_CHAT_ENTRY = "<runtime-root>\node_modules\openclaw\openclaw.mjs"
  go test -v -count=1 -timeout 8m ./internal/executor -run TestMultiRolePreflightM0
  ```
- **支持边界**：本预检在 Windows x64 + 锁定版 OpenClaw `2026.10.7` 上通过，采用本地受控 OpenAI-compatible 夹具模拟多模型、并发工具调用、故障中断与恢复；不替代真实 DeepSeek 模型与双 Windows 设备互联验收。

## 八组预检矩阵与实测结果

| 编号 | 测试用例 | 验证要点 | 状态 |
|---|---|---|---|
| M0-1 | `TestMultiRolePreflightM0_MultiAgentGateway/M0-1_ExplicitConfigAndMultiModel` | `agents.ownership: "explicit"`、`agents.defaults.systemAgent`、`agents.entries`、全量 `agents.defaults.models` 无旧配置告警启动；`main` 与 `role_r_...` 分别路由至不同模型 | passed |
| M0-2 | `TestMultiRolePreflightM0_LegacyMainUpgrade` | 旧版单 Agent（无 `agents.entries`）生成会话与记忆后停机升级至 `explicit` + `agents.entries`，原 `main` 历史、全文、续聊与 `memory_search` 零丢失 | passed |
| M0-3 | `TestMultiRolePreflightM0_MultiAgentGateway/M0-3_WorkspaceAndMemoryIsolation` | `registerSandboxBackend`（接收 `sessionKey`/`scopeKey`/`workspaceDir`/`agentWorkspaceDir`）、`registerAgentWorkspaceAccess`、bootstrap `SOUL.md` 注入与 `memory-core` 索引按角色完全隔离，零串库 | passed |
| M0-4 | `TestMultiRolePreflightM0_MultiAgentGateway/M0-4_MixedToolsEnabledAndDisabled` | 同 Gateway 内启用工具角色与禁用工具角色混跑：Provider 实收请求验证禁用角色 0 工具，启用角色仅含插件白名单工具，无原生逃逸工具 | passed |
| M0-5 | `TestMultiRolePreflightM0_MultiAgentGateway/M0-5_ConcurrentIdenticalToolCallIDAndCancel` | `OpenClawPluginToolFactory` `(ctx) => tools` 绑定 `agentId`/`sessionKey`/`workspaceDir`；双角色并发调用同名工具且使用相同 `tool_call_id`、乱序完成及单边 `chat.abort` 取消均严格隔离 | passed |
| M0-6 | `TestMultiRolePreflightM0_MultiAgentGateway/M0-6_ConcurrencyLongShortAndCrashRecovery` | 4 角色同时并发、1 活跃长轮次叠加 18 个短轮次无活跃状态淘汰、强杀 Gateway 后同 `OPENCLAW_STATE_DIR` 恢复历史与全文可读 | passed |
| M0-7 | `TestMultiRolePreflightM0_IdentityCompat` + `.../M0-7_LivePromptSnapshotAndHotPersona` | 直接对接锁定版 `identity-file` 原生解析/合并验证 9 类 `IDENTITY.md` 边界用例；实时验证轮内固定快照（轮中改人设不漂移）与跨轮零重启热生效 | passed |
| M0-8 | `TestMultiRolePreflightM0_MultiAgentGateway/M0-8_ArchiveReadOnlyAndNativeDelete` | 归档角色保留条目只读历史/全文可读、移除条目后不可读；盘点 `OPENCLAW_STATE_DIR` 完整落盘路径；删净目标 Agent 后 0 残留且其余角色记忆与会话完好 | passed |

## 实测固化的 5 项 OpenClaw `2026.10.7` 运行时契约事实

以下事实直接指导 M1–M2 的正式配置生成、桥接重试与彻底删除实现：

1. **混合角色工具白名单必须下沉至单 Agent，禁用/归档角色须关闭沙箱**：
   - OpenClaw `2026.10.7` 的 `buildEmptyExplicitToolAllowlistError` 会校验所有显式 `allow` 来源（含顶层 `tools.allow` 与默认沙箱 `sandbox.tools.allow`）；若顶层配置 `tools.allow` 或禁用角色开启 `sandbox.mode: "all"`，与 `tools.deny: ["*"]` 组合会直接报错拒绝启动轮次。
   - **正式写法**：顶层 `tools` 仅保留禁用原生工具列表、`web` 禁用、`agentToAgent: {enabled: false}`、`sessions: {visibility: "self"}` 等全局约束，**不设顶层 `tools.allow` 与 `tools.sandbox.tools.allow`**；每个启用工具的 Agent 在 `agents.entries.<agentId>` 下配置独立的 `sandbox`（`mode: "all"`, `backend: "asterhand-files"`, `scope: "agent"`, `workspaceAccess: "rw"`, `docker.workdir: <roleWorkspace>`）与 `tools`（`allow` + `sandbox.tools.allow`）；工具关闭或已归档的 Agent 显式配置 `sandbox: {mode: "off"}` 与 `tools: {deny: ["*"]}`。
2. **工具工厂注册须附带静态 `names` 声明**：
   - `api.registerTool((ctx) => tools, { names: [...] })` 需显式传入工具名数组，便于 OpenClaw 在策略编译阶段匹配插件工具并与运行时按上下文工厂实例化配合。
3. **归档角色必须保留在 `agents.entries` 直至彻底删除**：
   - 实测表明，将已归档 Agent 从 `agents.entries` 移除后，`chat.history` / `chat.message.get` 立即无法读取其原历史（`readable=false`）；将其保留在 `agents.entries` 并配 `sandbox.mode: "off"` + `tools.deny: ["*"]`、不注册 `registerAgentWorkspaceAccess`、在宿主与桥层拒绝新发送时，原历史与全文保持完整只读可用。
4. **单 Agent 原生持久化目录与彻底删除清理集合**：
   - OpenClaw `2026.10.7` 将单 Agent 的会话与 `memory-core` 索引统一存放在 `OPENCLAW_STATE_DIR/agents/<agentId>/agent/openclaw-agent.sqlite` 及配套 `-wal`、`-shm`、`.generation-lock.sqlite`、`.generation-writer.sqlite`、`.reindex-lock.sqlite` 中。
   - 彻底删除在停止 Gateway 后清理 `OPENCLAW_STATE_DIR/agents/<agentId>`（并防御性清理可能存在的 `OPENCLAW_STATE_DIR/memory/<agentId>.sqlite*`）及角色工作区，随后从 `agents.entries` 移除该条目；实测删后 0 残留且不影响其他 Agent。
5. **Windows 进程树停止句柄释放与崩毁重启后存储就绪重试**：
   - Windows 下 `TerminateJobObject` 异步终止子进程树，`bridge` 退出返回后孙进程 OpenClaw 工作线程仍可能短暂持有 `openclaw-agent.sqlite` 句柄，彻底删除对目标目录须带有限重试（如 5 秒内退避重试）。
   - Gateway 强杀重启后，非 `main` Agent 在后台 SQLite 检验完成前调用 `sessions.create` 可能短暂返回 `UNAVAILABLE` / `SessionMutationFactsUnavailableError`（不带 `agent-database-inspection-pending` 详情码），`chatbridge` 创建会话与只读探针须对该明确前置未就绪错误做有限重试。
