# 010 · 使用官方 Antigravity CLI 原生 ACP 运行本机协作者

- 状态：accepted
- 所属领域与需求：执行器与工具（[执行器需求](../requirements.md) `EXEC-HARNESS-01`—`14`）、自动化（[自动化需求](../../automation/requirements.md) `AUTO-HARNESS-01`—`09`）
- 替代 / 被替代记录：取代 [ADR-008](008-multi-harness-broker-and-native-adapters.md) 与 [自动化 ADR-005](../../automation/adr/005-harness-mcp-lifecycle-and-dynamic-toolsets.md) 中将 Antigravity 静态限定为仅发起方（`collab_worker_enabled = false`）的限制；受管会话沿用[点时上下文共享](009-cross-harness-context-sharing.md)的权限、投递和恢复规则。

## 接入边界与合规依据

Google Antigravity 附加条款第 6 条允许第三方 Harness 通过受支持接口调用未修改的官方运行时；官方 FAQ 亦说明可从其他 Harness 调用 CLI。Asterhand 通过与 Codex / Claude Code / DeepSeek 一致的发现与版本探针定位本机官方 `agy`（Windows 优先 `agy.exe`，拒绝桌面 GUI `Antigravity.exe`），经标准输入输出运行 `agy acp --stdio --process-per-session`，模型目录查询走独立的 `agy models`。登录态、账号权益与配额完全由当前节点用户自己的官方 CLI 管理；Asterhand 不配置、读取、复制、刷新或传递 Google OAuth 凭据，也不直接请求推理端点或充当裸模型代理。企业账号适用管理员接受的对应协议。[Google 附加条款](https://antigravity.google/terms) · [官方 FAQ](https://antigravity.google/docs/faq) · [Google ACP 文档](https://antigravity.google/docs/ide/extensions/acp)

## 决策：原生 ACP 直连工作区（与 Claude Code 能力对齐）

1. **直接在真实工作区运行原生工具，不自建替代 MCP**：
   - 受管 Worker 以真实 `workspace_root` 为 `cwd` 直接启动 `agy acp --stdio --process-per-session`，向模型开放官方原生文件、终端与搜索工具，而非在空临时目录自建 `agy_project` / `read_project_git` 等私有替代工具。
   - 不对 Windows 传入 `--sandbox`：实测在 Windows 上开启 `--sandbox` 会导致 AppContainer 触发 `STATUS_DLL_INIT_FAILED`（`-1073741502`）使每次 `run_command` 首次执行失败。不传入 `--sandbox` 时原生工具一次执行成功，且 ACP 仍正常提供 `auto` / `accept-edits` / `default` 模式协商。
   - 轮次前后工作树快照复用全仓统一的 `CaptureVCSSnapshot`，与 Codex / Claude Code / DeepSeek 一致。

2. **默认继承宿主 `~/.gemini` 配置 + 双层防递归隔离**：
   - 与 Codex（复用 `~/.codex`）和 Claude Code（复用 `~/.claude`，仅屏蔽 `asterhand`）保持一致：启动时不传 `--gemini-dir`，自然继承用户已配置的第三方 MCP、全局 skills、rules 与 plugins。
   - 防止受管 Worker 递归回调 Asterhand：子进程环境变量注入 `ASTERHAND_MANAGED_WORKER=1` 与 `ASTERHAND_MANAGED_HARNESS=antigravity`，使新版 `asterhand-mcp` 返回空 `tools/list` 并拒绝 `tools/call`、`asterhand-cli` 返回 `forbidden`；同时在 ACP `session/request_permission` 回调中对 `mcp_asterhand_*` 与 `call_mcp_tool(ServerName="asterhand")` 实施硬拒绝兜底。

3. **与 Claude Code 对齐的访问档位、审批模式与交互协议**：
   - `read_only`：通过临时目录 `--add-dir <ephemeral> --agent asterhand-ro` 将代理可见工具在 Schema 层裁剪为 `[read_file, run_command, ask_question, search_web]`，会话置于 `default` 模式，并在 `session/request_permission` 放行只读文件读取与安全只读命令白名单（如 `git status/diff/log/show`、`rg`、`Select-String`、`Get-ChildItem`、`go list` 等，拦截重定向、链接符、写工具及硬底线敏感路径）；会话结束清理临时目录。
   - `workspace_write`：使用完整原生工具集，按 `approval_mode` 映射官方 ACP 模式（与 Claude Code 完全一致）：
     - `auto`（默认，声明 `supports_auto_approval=true`）：切入 ACP `auto` 模式；若目标账号/版本未提供 `auto`，自动回落 `accept-edits`/`default` 并经 `approval_mode` 事件向服务同步实际生效模式。
     - `ask_human`：切入 ACP `accept-edits` 模式（自动放行工作区文件编辑及只读 `git status/diff/log`，其余终端命令进入 Asterhand 人工审批队列）。
     - `strict_deny`：保持 ACP `default` 模式；策略返回 `DecisionCancelTurn` 时回传 `cancelled`、发送 `session/cancel` 并标记 `TurnBlockedApproval`。
   - 角色提示注入：通过 `initialize.agentCapabilities._meta.antigravity.systemPrompt.append` 协商，在 `session/new` 的 `_meta.antigravity.systemPrompt.append` 原生附加 `RoleHint`，不再拼入首轮用户消息前缀。
   - 业务提问桥接：`initialize` 声明 `clientCapabilities.elicitation.form = {}`，将原生 `ask_question` 触发的 `elicitation/create`（单选/多选/`*_other` 自由输入/取消）完整桥接至 Asterhand `InteractionInput`（`workers_reply` 与人工队列）。

4. **原生同轮插话（`native_rpc`）、会话恢复与已知边界**：
   - `workers_steer`（声明 `supports_steer=true`）：向运行中会话并发发送 ACP `session/prompt`，由 `agy acp` 原生将当前轮完成归属从旧 RPC 交接至新 RPC，返回 `delivery_mode="native_rpc"`；若当前轮正在等待权限或提问审批，`agy acp` 返回 JSON-RPC `-32603` 拒绝插话而不中断原轮。
   - 会话生命周期沿用 `session/new`、`session/resume`、`session/prompt`、`session/cancel` 与 `OrdinaryToken` + 具名 `JobObject` 进程树收尾；按 `session/set_config_option` 协商基础模型与 `thought_level`（精确模型名优先于变体后缀，切至无思考档位模型时跳过 `thought_level`）。
   - `memory_mode="disabled"`：官方 CLI 尚未提供按 Worker 隔离跨会话记忆开关，因此继续声明 `supports_memory_control=false`，显式传 `disabled` 返回 `unsupported_memory_mode`。
   - 历史回放 `session/load` 缺少可唯一对应本地派发的关联键，断线且未确认接纳时保持 `reconciliation_required`，恢复时不自动重发。

## 备选方案与取舍

- **备选方案：在空临时工作目录运行受管 `agy`，屏蔽全部原生终端/文件工具和宿主 MCP，并由 Asterhand 自建 `agy_project` / `read_project_git` 私有 MCP 替代**：虽然收窄了本地同账户下的暴露面，但完全丧失了 Antigravity 原生终端编译测试、搜索、代码编辑、第三方 MCP 与自动审批能力，且额外引入 PowerShell 签名核验、私有管道和大量高维护成本代码，无法满足真实开发协作需求，因此否决。
- **已知安全与运行边界**：同 Windows 用户账户下遵循 Asterhand 一致的合作型托管信任边界（与 Codex / Claude Code / DeepSeek 一致）：关闭 Windows `--sandbox` 依赖 ACP 模式、人工审批队列与硬底线路径规则；复用 `~/.gemini` 意味着受管 Worker 会话会出现在本机 `agy /resume` 列表，且受信任项目中的 `.agents/hooks.json` 会按宿主配置执行；此外官方 CLI 对 OS `%TEMP%` 目录内的原生文件写入不发送 `session/request_permission` 回调（常规项目目录不受影响）。详细验证记录与验收边界见[功能说明](../../development/features/antigravity-worker/plan.md)与[协议预检](../../development/features/antigravity-worker/preflight.md)。
