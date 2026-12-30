# Antigravity 作为本机编程协作者

节点可通过本机官方 Antigravity CLI（`agy`）接收其他 Harness 委派的任务。发起与被调用是两项独立授权：在「设置 → 编程智能体」为 Antigravity 开启被调用权限后，即可用 `workers_create` 选择 `harness_id="antigravity"`；旧安装沿用原有授权，新增的被调用权限默认关闭。

本功能覆盖全局需求 R10、R19，执行器 `EXEC-HARNESS-01`—`14`，自动化 `AUTO-HARNESS-01`—`09` 和 Web `WEB-HARNESS-01`—`06`。功能能力按与 Claude Code 对齐的标准基于官方 ACP v1 协议实现。[执行器需求](../../../executors/requirements.md) · [自动化契约](../../../automation/requirements.md) · [Web 需求](../../../web/requirements.md) · [执行器决策](../../../executors/adr/010-antigravity-worker.md)

## 调用方式与合规边界

1. **标准发现与登录归属**：在运行 Worker 的节点安装官方 `agy` CLI 并由用户在 CLI 中自行登录。Asterhand 沿用与 Codex / Claude Code / DeepSeek 一致的发现与只读 `--version` 探针流程（手工路径覆盖 → `PATH` → 已知安装路径，Windows 优先 `agy.exe`），启动与模型探测阶段拒绝桌面 GUI `Antigravity.exe`。Google 登录、账号权益与配额均由官方 CLI 管理，Asterhand 不读取、复制、刷新或代理任何 OAuth 凭据，也不直接调用模型推理端点。
2. **官方接口与 ToS 边界**：委派通过 `agy acp --stdio --process-per-session`（官方 ACP v1）完成，模型目录通过 `agy models` 获取。Google 附加条款第 6 条允许第三方 Harness 通过受支持接口调用未修改的官方运行时；企业账号适用管理员接受的对应协议。[Google 附加条款](https://antigravity.google/terms) · [Google FAQ](https://antigravity.google/docs/faq) · [ACP 接入](https://antigravity.google/docs/ide/extensions/acp)
3. **工作目录与配置**：只读与可写两种档位均从实际项目启动、使用普通用户令牌并复用用户的 `~/.gemini`（与 Codex / Claude Code 保持一致，不创建按 Worker 隔离的 `--gemini-dir`）。

## 能力矩阵与验收条件

[统一只读协作者计划](../unified-readonly-workers/plan.md)说明跨 Harness 共享的受限只读命令执行层、会话级 HTTP MCP 接入与 Windows 只读 Git 信任。AGY 只读支持在同一条命令中使用多个查询、管道和 `git -C` 并可跨仓读取；宿主敏感路径或第三方写 MCP 拒绝可按 `read_only_permission_denied` 中的调用 ID 查 `workers_logs`，Windows 写入拒绝由 `readonly_exec` 返回。

| 能力 | 行为与核查方式 |
| --- | --- |
| 生命周期、授权与工作区 | 从 CLI、MCP 创建 Worker 并用原 `worker_id` 追问；验证列表、稳定别名、关闭、幂等收据、敏感路径拦截、工作树写互斥与开关撤权。轮次前后快照复用全仓统一的 `CaptureVCSSnapshot`，真实记录 HEAD、分支、工作树与暂存区变更。 |
| 访问档位与原生工具 | Windows 只读档位声明 `os_sandbox_enforced`：`--agent asterhand-ro` 仅保留 `read_file`、`ask_question`、`search_web`（移除原生写工具与 `run_command`），通过会话级本机 HTTP MCP 注入由 Windows 写受限令牌驱动的 `readonly_exec`。可写档位声明 `harness_tool_restricted` 并开放完整原生工具。 |
| 审批模式（与 Claude Code 对齐） | `supports_auto_approval=true`。`workspace_write` 下：`auto`（默认）切入 ACP `auto` 模式（若账号/版本不提供 `auto`，自动回落 `accept-edits`/`default` 并发射 `approval_mode` 事件）；`ask_human` 切入 ACP `accept-edits` 模式（工作区编辑与只读 `git status/diff/log` 自动放行，其余命令进入 Asterhand 人工审批队列）；`strict_deny` 保持 ACP `default` 模式，遇策略 `DecisionCancelTurn` 回复 `cancelled`、发送 `session/cancel` 并标记 `TurnBlockedApproval`。 |
| 角色注入与业务提问 | 通过 `initialize.agentCapabilities._meta.antigravity.systemPrompt.append` 协商，在 `session/new` 原生附加 `role_hint`（不污染首轮用户消息前缀）。`initialize` 声明 `clientCapabilities.elicitation.form = {}`，将原生 `ask_question` 触发的 `elicitation/create`（单选/多选/`*_other` 自由输入/`required` 与 `explicit_required` 全可选语义/取消）完整桥接至 `InteractionInput`（同步至 `workers_reply`、Web 面板与桌面交互浮窗）。 |
| 同轮插话（原生 RPC） | `supports_steer=true`。`workers_steer` 在写帧前同步复核原轮发起人、当次插话调用方（`CheckCaller`）与目标 Harness 授权，并向运行中轮次发送并发 ACP `session/prompt`；适配器通过单一 FIFO 回执通道按真实收帧顺序完成交接后返回 `steered=true`、`delivery_mode="native_rpc"`；若当前轮正等待权限审批或提问回答，官方接口返回 JSON-RPC `-32603` 拒绝而不中断原轮。 |
| 会话、上下文与追问 | 通过 `session/new`、`session/prompt`、`session/resume` 绑定原生会话；支持接收同工作区 `caller_session` 或 `worker` 点时上下文快照（首轮合并发送，追问与重启恢复凭原原生会话 ID 续聊）。Antigravity 作为发起方时，MCP 需逐请求 `_meta.conversationId`，CLI 读取 `ANTIGRAVITY_CONVERSATION_ID`。[上下文设计](../../../executors/adr/009-cross-harness-context-sharing.md) |
| 模型目录与推理强度 | `supports_model_catalog=true`。`harnesses_models` 在空临时目录执行官方 `agy models` 并保留完整变体 ID 与显示名，复用缓存、刷新、撤权与停机准入。会话覆盖通过 `session/set_config_option` 协商基础模型与 `thought_level`（精确基础模型名优先于变体后缀，切至无思考档位模型时跳过 `thought_level`，省略参数时恢复默认配置）。 |
| 防递归隔离 | 受管子进程注入 `ASTERHAND_MANAGED_WORKER=1` 与 `ASTERHAND_MANAGED_HARNESS=antigravity`：新版稳定 `asterhand-mcp` 与直连 `mcp` 入口返回空 `tools/list` 并拒绝 `tools/call`，`asterhand-cli` 返回 `forbidden`（退出码 3）；同时在 ACP `session/request_permission` 中对 `mcp_asterhand_*` 与 `call_mcp_tool(ServerName="asterhand")` 实施硬拒绝兜底。宿主其他第三方 MCP 与独立 Caller 不受影响。 |
| 中断、重启与未知结果 | `workers_cancel` 发送 `session/cancel`，超时、撤权及停机通过 Windows 具名 `JobObject` 终止并核验进程树，同时联动取消在途 `readonly_exec` 子进程并注销会话令牌。主进程统一使用 `OrdinaryToken`。未登录（`-32000` / auth 错误）统一映射为 `login_required`。原生 `session/load` 缺少与本地派发唯一对应的轮次键，断线且未确认接纳时保持 `reconciliation_required`，恢复时不自动重发。 |

### 原生多选题验收

`EXEC-HARNESS-09` 的提问桥接由 [Antigravity 表单适配器](../../../../internal/workers/agy_elicitation.go) 实现。多选题读取数组元素的 `anyOf` 选项，保留原有 `oneOf` 和 `enum` 支持。面板、Web、浮窗和自动化调用方共用题目模型与回传逻辑。单选、必填校验、审批与提问转人工规则保持不变。

运行 `go test -count=1 -run '^TestAgyElicitation' ./internal/workers`，核对三项的显示顺序、选择两项后的编号数组以及自定义回答的独立字段。桌面验收时让只读 AGY 用 `ask_question` 提供三项可多选的选项，选中第一和第三项，确认 AGY 回显两项。再将选项和自定义文本一起提交，核对两类答案。

### 诚实边界与已知取舍

| 项目 | 当前行为与风险说明 |
| --- | --- |
| 单 Worker 禁用跨会话记忆 | `supports_memory_control=false`；显式传 `memory_mode="disabled"` 返回 `unsupported_memory_mode`（`agy 1.5.21` 尚无按 Worker 禁用记忆的官方开关）。 |
| 终端保护 | 只读命令通过宿主 `readonly_exec` HTTP MCP 在单次 Windows `WRITE_RESTRICTED` 令牌下执行，不依赖原生终端沙箱，也不修改项目 ACL。 |
| 配置归属 | 只读与可写会话统一复用官方 `~/.gemini` 用户目录与原生对话历史；只读模式在 ACP 权限回调中仅放行 `asterhand_ro/readonly_exec`、`read_file` 与 `search_web`，拒绝其他第三方写 MCP；两种档位均阻断递归委派。 |
| 系统 `%TEMP%` 目录特例 | 官方 `agy` 对系统 `%TEMP%` 内的原生文件写入不发送 `session/request_permission`（常规项目目录不受影响）；`read_only` 通过 Schema 层剥离写工具规避此特例。 |
| 平台范围 | 仅 Windows 支持受管 Worker 进程。其他平台编译保留，不降级到普通进程。 |
| 按历史自动认领未知轮次 | `session/load` 缺少唯一本地关联键，不凭正文猜测认领历史轮次。 |

## 实施与验证

1. **离线工程验证**：
   - `go vet ./...`
   - `go test -count=1 ./...`（覆盖 `internal/harnesses`、`internal/workers`、`internal/automation`、`internal/app`、`cmd/*` 等全仓包）
   - 前端与国际化守卫：`node --test tests/*.test.mjs`、`node scripts/verify-frontend-assets.mjs`、`pwsh -NoProfile -File scripts/check-i18n.ps1 -Go go`
   - 跨平台编译：`GOOS=linux GOARCH=amd64 go build ./...`、`GOOS=darwin GOARCH=arm64 go build ./...`
2. **本机实机集成验证**（需在已登录官方 `agy` 的 Windows 节点执行）：
   - 模型目录探测：`$env:ASTERHAND_LIVE_AGY_MODEL_CATALOG='1'; go test -v -count=1 -run '^TestAntigravityModelCatalogLive$' ./internal/workers`
   - 端到端协作闭环：`$env:ASTERHAND_LIVE_AGY='1'; go test -v -count=1 -run '^TestAntigravityWorker(ModelDefaults|Service|Approval|QuestionAndCancel|Steer)Live$' ./internal/workers`
   - 详细协议实测数据与集成结果记录见[协议预检与实测记录](preflight.md)。

**文件与函数规模。** 进程生命周期、轮次和通信由[共用 ACP 会话](../../../executors/design.md#deepseek-与-antigravity-的-acp-会话)维护。Antigravity 分别维护[进程启动](../../../../internal/workers/agy_adapter.go)、[会话与模型配置](../../../../internal/workers/agy_config.go)、[同轮插话](../../../../internal/workers/agy_steer.go)、[权限处理](../../../../internal/workers/agy_interactions.go)、[命令分类](../../../../internal/workers/agy_commands.go)、[提问表单](../../../../internal/workers/agy_elicitation.go)、[模型目录探测](../../../../internal/workers/agy_model_probe.go)。长场景测试的保留理由见[适配器规模评估](../conversation-worker-maintainability/plan.md#规模与拆分评估)。

统一只读协作者与受限命令沙箱的验证步骤见[统一只读协作者计划](../unified-readonly-workers/plan.md#验证方式)。
