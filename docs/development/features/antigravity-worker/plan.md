# Antigravity 作为本机编程协作者

节点可通过本机官方 Antigravity CLI（`agy`）接收其他 Harness 委派的任务。发起与被调用是两项独立授权：在「设置 → 编程智能体」为 Antigravity 开启被调用权限后，即可用 `workers_create` 选择 `harness_id="antigravity"`；旧安装沿用原有授权，新增的被调用权限默认关闭。

本功能覆盖全局需求 R10、R19，执行器 `EXEC-HARNESS-01`—`14`，自动化 `AUTO-HARNESS-01`—`09` 和 Web `WEB-HARNESS-01`—`06`。功能能力按与 Claude Code 对齐的标准基于官方 ACP v1 协议实现。[执行器需求](../../../executors/requirements.md) · [自动化契约](../../../automation/requirements.md) · [Web 需求](../../../web/requirements.md) · [执行器决策](../../../executors/adr/010-antigravity-worker.md)

## 调用方式与合规边界

1. **标准发现与登录归属**：在运行 Worker 的节点安装官方 `agy` CLI 并由用户在 CLI 中自行登录。Asterhand 沿用与 Codex / Claude Code / DeepSeek 一致的发现与只读 `--version` 探针流程（手工路径覆盖 → `PATH` → 已知安装路径，Windows 优先 `agy.exe`），启动与模型探测阶段拒绝桌面 GUI `Antigravity.exe`。Google 登录、账号权益与配额均由官方 CLI 管理，Asterhand 不读取、复制、刷新或代理任何 OAuth 凭据，也不直接调用模型推理端点。
2. **官方接口与 ToS 边界**：委派通过 `agy acp --stdio --process-per-session`（官方 ACP v1）完成，模型目录通过 `agy models` 获取。Google 附加条款第 6 条允许第三方 Harness 通过受支持接口调用未修改的官方运行时；企业账号适用管理员接受的对应协议。[Google 附加条款](https://antigravity.google/terms) · [Google FAQ](https://antigravity.google/docs/faq) · [ACP 接入](https://antigravity.google/docs/ide/extensions/acp)
3. **直连真实工作区与配置继承**：受管 Worker 直接以活动项目的绝对 `workspace_root` 作为工作目录启动（Windows 不传 `--sandbox` 以避开 AppContainer `STATUS_DLL_INIT_FAILED` 崩溃），不传 `--gemini-dir`，自然继承用户默认 `~/.gemini` 中的第三方 MCP、全局 skills、rules 与 plugins（与 Codex / Claude Code 对齐）。

## 能力矩阵与验收条件

| 能力 | 行为与核查方式 |
| --- | --- |
| 生命周期、授权与工作区 | 从 CLI、MCP 创建 Worker 并用原 `worker_id` 追问；验证列表、稳定别名、关闭、幂等收据、敏感路径拦截、工作树写互斥与开关撤权。轮次前后快照复用全仓统一的 `CaptureVCSSnapshot`，真实记录 HEAD、分支、工作树与暂存区变更。 |
| 访问档位与原生工具 | `read_only_level` 与 `workspace_write_level` 均为 `harness_tool_restricted`，`has_native_file_tools=true`。`read_only` 通过临时 `--add-dir <ephemeral> --agent asterhand-ro` 将代理可见工具在 Schema 层裁剪为 `[read_file, run_command, ask_question, search_web]`，并在 `session/request_permission` 放行只读读取与安全只读命令白名单（`git status/diff/log/show/rev-parse/...`、`rg`、`Select-String`、`Get-ChildItem`、`dir`、`ls`、`go list` 等，拦截写工具、重定向、链接符与硬底线路径），退出时清理临时目录。`workspace_write` 开放完整原生文件、终端与搜索工具。 |
| 审批模式（与 Claude Code 对齐） | `supports_auto_approval=true`。`workspace_write` 下：`auto`（默认）切入 ACP `auto` 模式（若账号/版本不提供 `auto`，自动回落 `accept-edits`/`default` 并发射 `approval_mode` 事件）；`ask_human` 切入 ACP `accept-edits` 模式（工作区编辑与只读 `git status/diff/log` 自动放行，其余命令进入 Asterhand 人工审批队列）；`strict_deny` 保持 ACP `default` 模式，遇策略 `DecisionCancelTurn` 回复 `cancelled`、发送 `session/cancel` 并标记 `TurnBlockedApproval`。 |
| 角色注入与业务提问 | 通过 `initialize.agentCapabilities._meta.antigravity.systemPrompt.append` 协商，在 `session/new` 原生附加 `role_hint`（不污染首轮用户消息前缀）。`initialize` 声明 `clientCapabilities.elicitation.form = {}`，将原生 `ask_question` 触发的 `elicitation/create`（单选/多选/`*_other` 自由输入/`required` 与 `explicit_required` 全可选语义/取消）完整桥接至 `InteractionInput`（同步至 `workers_reply`、Web 面板与桌面交互浮窗）。 |
| 同轮插话（原生 RPC） | `supports_steer=true`。`workers_steer` 在写帧前同步复核原轮发起人、当次插话调用方（`CheckCaller`）与目标 Harness 授权，并向运行中轮次发送并发 ACP `session/prompt`；适配器通过单一 FIFO 回执通道按真实收帧顺序完成交接后返回 `steered=true`、`delivery_mode="native_rpc"`；若当前轮正等待权限审批或提问回答，官方接口返回 JSON-RPC `-32603` 拒绝而不中断原轮。 |
| 会话、上下文与追问 | 通过 `session/new`、`session/prompt`、`session/resume` 绑定原生会话；支持接收同工作区 `caller_session` 或 `worker` 点时上下文快照（首轮合并发送，追问与重启恢复凭原原生会话 ID 续聊）。Antigravity 作为发起方时，MCP 需逐请求 `_meta.conversationId`，CLI 读取 `ANTIGRAVITY_CONVERSATION_ID`。[上下文设计](../../../executors/adr/009-cross-harness-context-sharing.md) |
| 模型目录与推理强度 | `supports_model_catalog=true`。`harnesses_models` 在空临时目录执行官方 `agy models` 并保留完整变体 ID 与显示名，复用缓存、刷新、撤权与停机准入。会话覆盖通过 `session/set_config_option` 协商基础模型与 `thought_level`（精确基础模型名优先于变体后缀，切至无思考档位模型时跳过 `thought_level`，省略参数时恢复默认配置）。 |
| 防递归隔离 | 受管子进程注入 `ASTERHAND_MANAGED_WORKER=1` 与 `ASTERHAND_MANAGED_HARNESS=antigravity`：新版稳定 `asterhand-mcp` 与直连 `mcp` 入口返回空 `tools/list` 并拒绝 `tools/call`，`asterhand-cli` 返回 `forbidden`（退出码 3）；同时在 ACP `session/request_permission` 中对 `mcp_asterhand_*` 与 `call_mcp_tool(ServerName="asterhand")` 实施硬拒绝兜底。宿主其他第三方 MCP 与独立 Caller 不受影响。 |
| 中断、重启与未知结果 | `workers_cancel` 发送 `session/cancel`，超时、撤权及停机经 Windows `OrdinaryToken` + 具名 `JobObject` 进程树收尾与核验。未登录（`-32000` / auth 错误）统一映射为 `login_required`。原生 `session/load` 缺少与本地派发唯一对应的轮次键，断线且未确认接纳时保持 `reconciliation_required`，恢复时不自动重发。 |

### 原生多选题验收

`EXEC-HARNESS-09` 的提问桥接由 [Antigravity 表单适配器](../../../../internal/workers/agy_elicitation.go) 实现。多选题读取数组元素的 `anyOf` 选项，保留原有 `oneOf` 和 `enum` 支持。面板、Web、浮窗和自动化调用方共用题目模型与回传逻辑。单选、必填校验、审批与提问转人工规则保持不变。

运行 `go test -count=1 -run '^TestAgyElicitation' ./internal/workers`，核对三项的显示顺序、选择两项后的编号数组以及自定义回答的独立字段。桌面验收时让只读 AGY 用 `ask_question` 提供三项可多选的选项，选中第一和第三项，确认 AGY 回显两项。再将选项和自定义文本一起提交，核对两类答案。

### 诚实边界与已知取舍

| 项目 | 当前行为与风险说明 |
| --- | --- |
| 单 Worker 禁用跨会话记忆 | `supports_memory_control=false`；显式传 `memory_mode="disabled"` 返回 `unsupported_memory_mode`（`agy 1.5.21` 尚无按 Worker 禁用记忆的官方开关）。 |
| Windows 不启用 `--sandbox` | 实测 `agy --sandbox` 在 Windows 下因 AppContainer 导致 `run_command` 首次执行稳定报 `-1073741502`（`STATUS_DLL_INIT_FAILED`）；不传 `--sandbox` 依赖 ACP 模式、人工审批与硬底线规则，防护级别与 Claude Code / DeepSeek 一致声明为 `harness_tool_restricted`。 |
| 复用 `~/.gemini` 配置 | Worker 会话会出现在用户本机 `agy /resume` 列表（与 Codex `~/.codex` / Claude `~/.claude` 相同），且受信任工作区中的 `.agents/hooks.json` 会按原生规则执行；第三方 MCP 副作用由对应服务端承担。防递归 MCP 拦截要求节点已安装新版 `asterhand-mcp.exe`（旧版由 `session/request_permission` 兜底拒绝）。 |
| 系统 `%TEMP%` 目录特例 | 官方 `agy` 对系统 `%TEMP%` 内的原生文件写入不发送 `session/request_permission`（常规项目目录不受影响）；`read_only` 通过 Schema 层剥离写工具规避此特例。 |
| 只读命令白名单与非 Windows 平台 | `read_only` 终端命令过滤属于合作型常用只读命令白名单；受管进程启动当前仅支持 Windows（非 Windows 平台构建通过但运行时返回不支持）。 |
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

**交付状态。** 本功能已完成实现、离线全仓工程验证、三轮独立代码审查修复收敛、本机 Windows（`agy 1.5.21`）全套 6 项实机集成验证及用户验收；非 Windows 平台受管进程启动仍为不支持状态。
