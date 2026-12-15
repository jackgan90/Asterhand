# 持续会话自有平台窄工具桥接计划（Batch 2A / P1-4）

> 本文记录当时的设计。其中旧文件任务、路由和派单工具已[退役](../retire-job-service/plan.md)，下文相关源码名称仅作历史说明。当前跨节点交互见[助手网络](../agent-node-network/plan.md)。

## 1. 背景与目标

本计划对应 Wave 2 第一批（`P1-4`），将 Asterhand 已有的三大本机/跨节点平台能力——**本机预注册命令（脚本图）**、**编程协作者（多 Coding Harness Worker）**与**配对节点及跨设备任务**——以 11 个受控窄工具接入 Windows 默认聊天助手（`asterhand-workspace` 插件 + Go 私有认证桥），使用户在快捷聊天框即可直接编排平台能力，无需切换 Web 页面或向模型注入全量自动化凭据。

设计原则遵循 [ADR-AST-017](../../../assistant/adr/017-host-readonly-filesystem-access.md)：
- **最小摩擦**：用户预注册的本机命令与已配对节点的任务允许聊天助手直接触发；编程协作者直接沿用「设置 → 编程智能体」中为各 Harness 已配置的启用状态与 `allow_workspace_write` 开关，不在聊天中叠加额外确认弹窗。
- **清晰安全底线**：不向聊天运行时注入全量自动化凭据；不开放命令删除/改图、修改全局设置、停止节点、修改 Harness 全局权限/接入，也不开放代批人工审批（`waiting_approval` 与任务人工确认仍严格保留给人类桌面/Web 入口）；不自动重跑不明状态的命令或远端任务。
- **共享权威服务**：11 个工具全部在 Go 侧调用 `App` 既有权威领域服务（`a.Commands`、`a.Harnesses`、`a.Workers`、`a.Peers`、`a.Engine`），沿用既有并发锁、槽位、路径保护、幂等与状态机，零新增外部依赖。

## 2. 需求、领域与依赖边界

- **涉及需求**：`R03`、`R04`、`R23`、`R26`、`R27`、`AST-TOOLS-16`、`EXEC-TOOLS`、`AUTO-19`、`AUTO-20`。
- **同步文档**：
  - [助手需求](../../../assistant/requirements.md)
  - [docs/assistant/runtime-capabilities.md](../../../assistant/runtime-capabilities.md)
  - 新增 [docs/assistant/adr/018-chat-platform-narrow-tool-bridge.md](../../../assistant/adr/018-chat-platform-narrow-tool-bridge.md) 并更新 [docs/assistant/adr/README.md](../../../assistant/adr/README.md)
  - [docs/automation/coverage.md](../../../automation/coverage.md)（更新内置持续会话工具边界与只读能力/活动投影；不新增公共 CLI/MCP 写操作，不改变 `contracts/automation-coverage.json` 公共操作集合）
  - [internal/prompt/default-chat.txt](../../../../internal/prompt/default-chat.txt)
- **依赖约束**：不修改 `go.mod`、`go.sum`、`packaging/dependencies.json`、`packaging/runtime-lock.json`。

## 3. 架构设计与注入边界

```
App (Commands, Harnesses, Workers, Peers, Engine, Store, Config)
  └─ app.newPlatformBridge() 实现 workspace.PlatformBridge
        └─ executor.ConversationRuntime.SetPlatformBridge(bridge)
              └─ workspace.Service.ConfigurePlatformBridge(bridge)
                    └─ workspace.Transport ("platform/call" over 127.0.0.1 Bearer bridge)
                          └─ workspaceplugin (platform.mjs + platform-normalize.mjs + batch.mjs)
```

- **零循环依赖**：`internal/workspace/platform.go` 定义窄接口 `PlatformBridge` 与纯数据请求/响应类型；`internal/app/chat_platform_bridge.go` 实现该接口并在 `App.New()` 完成 `Commands`/`Harnesses`/`Workers`/`Peers`/`Engine` 初始化后注入 `ConversationRuntime`（早于 `App.Start()`）。
- **无锁能力查询**：`PlatformBridge.Capabilities()` 仅返回轻量无阻塞布尔结构体 `{ Commands, Workers, Tasks bool }`（例如 `Commands` 核对 `a.Commands != nil && a.Commands.ManagedAvailable()`，绝不在 `workspace.Service.Status()` 的 `s.mu` 锁内触发 Harness CLI 探测或网络 I/O）。`Status().Capabilities` 在 `platformSupported()` 下按就绪子系统宣告 `platform.commands`、`platform.workers`、`platform.tasks`，`Status().Limits["platform_calls"] = 4`。
- **未注入/降级行为**：11 个工具始终保留在 `workspace.AssistantToolNames()`（总数从 15 扩充为 **26**）、`workspaceplugin/files.mjs`（`allowedTools`）与 `workspaceplugin/openclaw.plugin.json`（`contracts.tools`）中，确保离线预检与 Gateway 配置确定性；未注入 `PlatformBridge` 时调用返回 `platform_unavailable`，本机命令运行器初始化降级（`ConfigureRuns` 失败）时命令执行/历史调用返回 `commands_unavailable`。

## 4. 11 个窄工具契约

### 4.1 公共预算、游标与参数规范

- **最终 JSON 预算**：所有平台工具返回给模型的最终 UTF-8 JSON 响应体（以实际 `json.Marshal` 编码字节计，覆盖 Unicode 与 JSON 转义膨胀）严格限制在 **`<= 32 KiB`（`32768` 字节）**；超限时按实际已交付项/UTF-8 字符边界裁剪，显式标记 `truncated: true`，并依据**实际交付位置**生成续读游标，保证翻页持续前进不丢失、不重复。
- **确定性规范化、动作封存与单次原子认领**：
  - `workspaceplugin/platform-normalize.mjs` 与 Go 侧 `internal/workspace/platform_service.go` 对每个工具参数执行同一套校验、默认值规范化与字段允许/互斥检查（Schema 均设 `additionalProperties: false`），并按规范化后的确定性字节序列计算 SHA-256 `platform_digest`（含键排序的 `answers` map 与显式零值）。
  - `SealItem` 除携带 `platform_digest` 外，同时携带规范化后的 `platform_action`（无 `action` 参数的工具为空串）；Go 在 `prepareSealPlans` 阶段据此判定 `PreparedPlan.Platform = true` 与 `PreparedPlan.PlatformReadOnly`，不再依赖事后从原始参数反推。
  - `BeginContext` 显式拒绝所有平台工具（返回 `invalid_call`），只有经 `register` → `seal` 成功封存的调用才能进入 `platform/call`。
  - `enterPlatformCall` 在单临界区内同时核对 turn、conversation、policy、cancelled、`!s.platformClosed`、call ID、tool、phase（`PhaseRunning`）、已封存的 `platform_action`、`platform_digest` 以及单次执行守卫 `!e.platformExecuted`，然后原子置位 `e.platformExecuted = true`、`e.inflight++`、`s.platformInflight++` 并登记 `e.cancelFn`；重复 `platform/call` 直接返回 `duplicate_execution`，确保至多执行一次领域调用。
- **不可分页响应字段预算**：对 `local_command_run`、`coding_worker_create`、`coding_worker_send`、`node_task_submit` 及控制类动作，始终无条件保留必填 ID、状态、错误码与告警字段，仅对自由文本预览/错误信息按 UTF-8 字符边界裁剪，保证最终 JSON 始终 `<= 32 KiB`。
- **文本长度上限**（与 Go 领域服务一致，按 UTF-8 字节计）：`alias <= 64 B`、`prompt <= 128 KiB`、`goal <= 16000 B`、`answer <= 4000 B`、`steer text <= 4000 B`、`query <= 200 B`。
- **领域错误显式映射**：`callPlatform` 将 `automation.Error`、`wire.Error`、`model.TaskRejection`、`store.ErrNotFound`/`ErrConflict`、`context.Canceled`/`DeadlineExceeded` 等显式映射为结构化 `workspace.Error` 码（如 `not_found`、`conflict`、`invalid_request`、`authorization_revoked`、`human_required`、`human_approval_pending`、`worktree_busy`、`record_expired`、`commands_unavailable`、`platform_unavailable`、`busy`、`timeout`、`cancelled`），不折成 `io_error`。`files.mjs` 将桥返回的 HTTP `429` 映射为可重试错误码 `busy`（不再折为 `service_unavailable`）。

### 4.2 本机预注册命令（3 个工具）

1. **`local_commands_list`**（纯只读，`PlatformReadOnly: true`）
   - 入参：`query?`（string，<=200 B，剥离前导 `/`）、`limit?`（1..50，默认 20）、`cursor?`（string，绑定 `query` + `revision` + `after` 的不透明游标）。
   - 后端：传非空白名单回调 `func(string) bool { return true }` 调 `a.Commands.Page(query, cursorRev, cursorAfter, limit, allowAll)`，在 `r.managed == nil` 时返回 `commands_unavailable`。
   - 返回：`{ revision, items: [{ id, name, aliases, description, revision, state, detail_key, allow_concurrent, running, last_result }], next_cursor?, truncated? }`（直接投影 `wire.Entry`，无 N+1 `Get`）。

2. **`local_command_run`**（仅启动，`PlatformReadOnly: false`）
   - 入参：`command_id`（必填 string）、`expected_revision?`（可选 string）。
   - 后端：提交前检查 `ctx.Err()`；未传 `expected_revision` 时先 `a.Commands.Get(command_id)` 取当前 revision（传入时严格校验一致，否则 `conflict`）；调 `a.Commands.LaunchOperation(ctx, id, rev, nil, nil)`（传 `nil` identity，与快捷输入/Web 路径一致，不留悬挂自动化收据）。
   - **发布后错误保留**：若 `LaunchOperation` 同时返回非空 `record` 与非空 `err`（run 已发布但历史落盘失败），必须返回已启动的 `run_id`/`phase` 并附 `warning: "history_save_failed"`，不丢失 `run_id`、避免模型误判失败而重复启动。
   - 返回：`{ command_id, command_name, revision, run_id, phase, result, started_at, steps[], warning? }`。

3. **`local_command_run_status`**（混合：`list/status/wait/logs` 为 `PlatformReadOnly: true`，`stop` 为 `PlatformReadOnly: false`）
   - 入参：
     - `command_id`（必填 string）
     - `action?`（枚举 `"list"|"status"|"wait"|"logs"|"stop"`；缺省推导：未传 `run_id` 时为 `"list"`，传了 `run_id` 且 `wait_seconds > 0` 时为 `"wait"`，否则 `"status"`）
     - `run_id?`（`status/wait/logs/stop` 必填；`list` 禁止传入）
     - `wait_seconds?`（仅 `wait` 可用，1..25，默认 15；`status` 时允许省略或 0）
     - `include_logs?`（bool，仅 `status/wait` 可用，默认 `true`；为真时附最新尾页日志）
     - `step_id?`、`stream?`（`""|"stdout"|"stderr"`）、`encoding?`（默认 `"auto"`，走 `localcommands.NormalizeLogEncoding`）
     - `cursor?`（`list` 传运行历史游标；`logs` 传不透明日志续读游标，绑定 `command_id/run_id/step_id/stream/encoding` 及 `{offset, fragment, before, pending}` 帧内偏移与解码状态，复用 [automation_logs.go](../../../../internal/app/automation_logs.go) 帧内续读契约；`status/wait` 不可传 `cursor`）
     - `limit?`（仅 `list` 可用，1..25，默认 10）
   - 后端语义（区分“新启动 / 实时运行 / 历史库”三类可用性；在 `localcommands` 新增只查内存活跃运行映射的轻量方法 `LiveRun(commandID, runID)`，不因发布后 `historyFailed` 挡住对实时运行中 `run_id` 的查询与停止，也不因 `Run` 的归档回退跳过 `Details` 过期判定）：
     - **`list`**：检查历史库可用性（不可用返回 `commands_unavailable`），调 `a.Commands.RunHistory(command_id, after, limit)`，解决启动回包丢失后的回查对账问题。
     - **`status`/`wait`**：优先查内存活跃表 `a.Commands.LiveRun(command_id, run_id)`（即使发生发布后 `historyFailed` 仍可观察和停止）；未命中再查历史 `a.Commands.RunDetails(command_id, run_id)` 与 `a.Commands.Run(command_id, run_id)`，准确区分 `not_found`、详情已过期（无论 `include_logs` 真假，只要 `meta.Details != "retained"` 即返回摘要 + `logs_expired: true`）、历史不可用（`commands_unavailable`）与已结束；`wait` 以 100ms 轮询至 `phase == "finished"`、`wait_seconds` 到期或 `ctx.Done()`（取消观察绝不停止命令）。
     - **日志解码（`logs` 及 `include_logs=true`）**：复用 `localcommands.LogPage`（尾读 `offset=-1`，续读按游标 `offset`/`fragment`/`before`）与 `localcommands.DecodeLogText`，按 `step_id:stream` 恢复 `LogPage.Context` 的解码状态。同一响应批量返回完整帧，并合并相邻且步骤、流相同的文本。最终 JSON 上限为 32 KiB，游标上限为 24 KiB。到达上限时从下一完整帧续读，首帧放不下时按 UTF-8 字符边界推进 `fragment`。真实 EOF 的残字节作为独立的 `final` 块返回，装不下时由下一次读取返回。按实际交付位置签发 `next_cursor` / `prev_cursor`。若历史日志不可用且无可读日志，在 `status`/`wait` 中保留运行状态并附 `logs_unavailable: true`。
     - **`stop`**：优先查 `a.Commands.LiveRun(command_id, run_id)`，运行中直接调 `a.Commands.StopRuns(command_id, []string{run_id})` 返回 `{ command_id, run_id, stop_requested: true }`；若非活跃则查 `RunDetails`，已结束返回 `{ command_id, run_id, phase: "finished", result, stop_requested: false, already_finished: true }`，不存在返回 `not_found`。
     - **向前翻日志页**：`prev_cursor` 的偏移是上一页的结束上界。若上一页超出响应预算，`next_cursor` 会保留该上界，直到续读抵达原页的起始位置。到达上界时返回 `truncated: false`，`at_end` 和 `finished` 都是 `false`。向前翻页期间保留解码状态，读到真实 EOF 时才刷新残字节。

### 4.3 编程协作者（5 个工具）

4. **`coding_harnesses_list`**（纯只读，`PlatformReadOnly: true`）
   - 入参：`detected_only?`（bool）、`harness_id?`（可选枚举 `codex|claude-code|antigravity|deepseek-harness`）、`include_models?`（bool，仅传 `harness_id` 时允许为 `true`）、`refresh_models?`（bool，仅 `include_models: true` 时允许）、`models_cursor?`（string，不透明游标，绑定 `harness_id` + 目录快照摘要 + 偏移，仅 `include_models: true` 时允许）、`models_limit?`（1..50，默认 30，仅 `include_models: true` 时允许）。
   - 后端：读无凭据 `HarnessView`；避免每次同步重复拉起外部 CLI 版本探测阻塞请求（对 `harnesses` 状态读取响应取消或走缓存快照）；当 `include_models=true` 时调 `a.Workers.ListHarnessModels(ctx, ...)`（走长超时档：Go 30s / 插件 35s；计算目录快照摘要，续页若快照修订变化返回 `conflict`；按实际 32 KiB JSON 编码预算分页裁剪 `models[]`，区分领域目录自身裁剪 `catalog_truncated` 与聊天分页字段 `models_truncated` + `models_next_cursor`；若探测超时，返回 `harness` 基础信息 + `models_error: "timeout"` 提示可重试）。

5. **`coding_workers_list`**（纯只读，`PlatformReadOnly: true`）
   - 入参：`workspace_root?`、`workspace_id?`、`worker_id?`（传 `worker_id` 时与 `workspace_root`/`include_closed`/`limit`/`cursor` 互斥）、`include_closed?`（bool，默认 `false`）、`limit?`（1..50，默认 20）、`cursor?`（绑定过滤条件与 revision）。
   - 后端：单 Worker 调 `a.Workers.Get` + `TurnSummary`；列表调 `a.Workers.ListPage`，结果严格压入 32 KiB JSON 预算。

6. **`coding_worker_create`**（执行，`PlatformReadOnly: false`）
   - 入参：`harness_id`（必填枚举）、`workspace_root`（必填本地绝对路径）、`alias?`（<=64 B）、`access_mode?`（`"read_only"|"workspace_write"`，默认 `"read_only"`）、`approval_mode?`（`"auto"|"ask_human"|"strict_deny"`，当 `access_mode=="read_only"` 时若传 `"ask_human"` 直接拒绝返回 `invalid_request`，其余统一规范为 `deny_escalation`）、`role_hint?`、`model?`、`reasoning_effort?`。
   - 后端：提交前检查 `ctx.Err()`；调 `a.Workers.Create(ctx, CreateInput{ OperationID: opID, OperationKey: opID, ActorID: "assistant:chat", CallerID: "", ... })`（`opID = "chat_" + callID[:32]`）。沿用 `workers.Service` 权威校验 `WorkerEnabled`、`AllowWorkspaceWrite` 与 `ResolveWorkspace`；不暴露 `context_source`。返回含 `effective_approval_mode`（`read_only` 下明确反映 `"deny_escalation"`）。

7. **`coding_worker_send`**（执行/控制，`PlatformReadOnly: false`）
   - 入参：`action?`（`"send"|"steer"|"reply"`，默认 `"send"`），各动作严格限制允许字段：
     - **`send`**：必填 `worker_id`、`prompt`（<=128 KiB）；可选 `workspace_id`、`model`、`reasoning_effort`、`artifact_paths`、`git_ref`、`diff_base`、`output_contract`、`wall_clock_seconds`（30..3600）。提交前校验 `ctx.Err()`，调 `a.Workers.Send`（`ActorID: "assistant:chat"`, `CallerID: ""`, 幂等 `opID`）。
     - **`steer`**：必填 `turn_id`、`text`（<=4000 B）；可选 `workspace_id`。调 `a.Workers.SteerTurn`（`CheckCaller` 校验 `ctx.Err()`）。
     - **`reply`**：必填 `turn_id`，且 `text`（<=4000 B） / `answers` / `escalate_to_human: true` / `defer_seconds`（30..300）四选一互斥；可选 `request_id`、`workspace_id`、`note`。在 `workers.Service.ReplyTurnWithReceipt` 同一领域互斥锁内完成：
       1. `RejectWaitingApproval: true`（可选字段，默认 `false` 不影响既有路径）与最终 `answer`/`defer`/`escalate` 状态变更处于同一临界区：若该轮次当前处于 `waiting_approval`（即使指定了另一个排队 `request_id`），一律返回 `human_approval_pending` 拒绝；
       2. 支持可选 `Actor` 字段（缺省仍为 `"caller"`，聊天桥传 `"assistant:chat"`）记录真实回复主体；
       3. 按 `OperationID`（`opID = "chat_" + callID[:32]`）在领域锁内做同轮次回复幂等去重（重复相同 `OperationID` 返回原处置结果而不重复递增 `defer` 计数或重设截止时间），并保持右下角通知与 Web 推送正常。
   - 返回中的所有 `next_step` 提示均指向 `coding_worker_wait` / `coding_worker_send`（绝不出现外部 MCP 工具名 `workers_*`）。

8. **`coding_worker_wait`**（混合：`wait/result/logs` 为 `PlatformReadOnly: true`，`cancel/close` 为 `PlatformReadOnly: false`）
   - 入参：`action?`（`"wait"|"result"|"logs"|"cancel"|"close"`，默认 `"wait"`）：
     - **`wait`**：必填 `turn_id`；可选 `workspace_id`、`wait_seconds`（1..25，默认 15）、`after_commentary_seq`（>=0）、`wake_on_commentary`（bool）。调用 `a.Workers.WaitSnapshot` 时传入两个可选开关（默认值均为 `false`，不影响既有 `workers_wait` 行为）：
       - `WakeOnApproval: true`：轮次处于或进入 `waiting_approval` 时立即唤醒返回，便于助手及时提醒用户去右下角浮窗点击审批；
       - `ReturnOnCancel: true`：`ctx.Done()` 时立即返回 `ctx.Err()`，**不触发 `markInputObservedByCaller`** 误认领普通提问或延后人工升级。
     - **`result`**：必填 `turn_id`；可选 `workspace_id`、`part`（`"answer"|"prompt"`，默认 `"answer"`）、`cursor`（非负字节偏移）、`max_bytes`（1..24576，默认 16384）。对返回的文本按最终 JSON 编码字节 <= 32 KiB 在 UTF-8 字符边界复剪，**按实际交付字节数计算 `next_cursor`**。
     - **`logs`**：必填 `turn_id`；可选 `workspace_id`、`after_seq`（>=0）、`before_seq`（>=0，与 `after_seq` 互斥）、`log_limit`（1..100，默认 30）。未传 `after_seq` 时调 `ReadLogsBefore(..., before_seq, limit)`，传 `after_seq` 时调 `ReadLogs(..., after_seq, limit)`；按实际装入 32 KiB 最终 JSON 的条数计算 `next_after_seq` / `earlier_before_seq` 与 `has_more`。
     - **`cancel`**：必填 `turn_id`；可选 `workspace_id`。在 `workers.Service` 领域锁内校验：若目标轮次处于 `waiting_approval`，拒绝取消并返回 `human_approval_pending`（与提示词“不得替用户取消待审批轮次”严格一致）；其余活跃轮次调 `a.Workers.Cancel`。
     - **`close`**：必填 `worker_id`；可选 `workspace_id`。提交前检查 `ctx.Err()`，调 `a.Workers.CloseWorker`（仅允许关闭空闲 Worker）并触发 `a.notifyWorkers()`。

### 4.4 配对节点与跨设备任务（3 个工具）

9. **`nodes_list`**（纯只读，`PlatformReadOnly: true`）
   - 入参：`limit?`（1..25，默认 25）、`cursor?`（string，与 `automationNodesList` 同构分页）、`refresh?`（bool，默认 `false`；为 `true` 时对当前页未撤销远端节点执行有界 3 秒 `GET /v1/info` 刷新并回写 `peer-info` 缓存，不影响在线/离线返回）。
   - **修复出站项目方向（关键）**：
     - 修正 `internal/app/api.go` 的 `infoFor` 签名（明确区分 `filterProjects bool`）：远端 `/v1/info`（[http.go](../../../../internal/app/http.go)）调用时 `filterProjects=true`，空/nil `p.Projects` 投影为空列表 `[]` 而非全部项目；本地 Web/内部视图 `filterProjects=false`。
     - `nodes_list` 对本机节点返回 `c.Projects`（`{id, name, root}`）；对远端节点**绝不读取入站字段 `peer.Projects`**，而是读取目标节点经认证 `/v1/info` 缓存于 `"peer-info"` 中的 `projects` 列表，并明确返回 `projects_known: bool`（缓存存在性）、`online`（`true`/`false`/`"unknown"`）、`cached: bool`、`checked_at` 与 `age_seconds`。
   - 返回：`{ local_node_id, items[], next_cursor?, truncated? }`，严格 <= 32 KiB JSON。

10. **`node_task_submit`**（执行，`PlatformReadOnly: false`）
    - 入参：`target_node_id`（必填，显式节点 ID）、`project_id`（必填，显式项目 ID）、`goal`（必填，1..16000 B）、`start_before?`（可选 RFC 3339）。
    - 后端：
      - 提交前检查 `ctx.Err()`。本机节点校验 `project_id` 存在于 `c.Projects`；远端节点校验 peer 已配对且 `!peer.Revoked`（不拿入站 `peer.Projects` 误拒；最终项目授权由目标节点认证后的 `POST /v1/jobs` 权威裁决，缓存过期不阻断合法提交）。
      - 确定性请求标识：`RequestID = "chat_" + callID[:32]`；未传 `start_before` 时取该封存调用固定不变的 `op.Started.Add(2 * time.Hour).UTC().Format(time.RFC3339Nano)`，确保同一逻辑调用在重试时 `RequestID` 与 `StartBefore` 均一致（满足 `Store` 对同 RequestID 的完整请求摘要比对）。
      - 以 `Mode: "route"`、`TargetExplicit: true` 调 `a.submitTask(req, "assistant:chat")`。同时在 `internal/app/outbox.go` 扩展项目守卫为 `strings.HasPrefix(j.SubmittedBy, "automation:") || strings.HasPrefix(j.SubmittedBy, "assistant:")`，防止路由器改写目标项目。
    - 返回：`{ task_id: j.ID, route_job_id: j.ID, outbox_id: j.ID, request_id, target_node_id, project_id, route_state: j.State, effective_state: j.State, created: j.Created }`（清晰暴露路由引用与 outbox 引用）。

11. **`node_task_status`**（混合：`list/get/reconcile` 为 `PlatformReadOnly: true`，`answer/cancel` 为 `PlatformReadOnly: false`）
    - 入参：
      - `action?`（枚举 `"list"|"get"|"reconcile"|"answer"|"cancel"`；缺省：有 `task_id` 时为 `"get"`，否则 `"list"`）
      - `kind?`（`"auto"|"job"|"outbox"`，默认：`list` 下为 `"job"`，`get/reconcile/answer/cancel` 下为 `"auto"`）
      - `task_id?`（`get/reconcile/answer/cancel` 必填）
      - `part?`（仅 `get` 可用，`"summary"|"result"|"goal"|"error"|"question"|"artifacts"`，默认 `"summary"`）
      - `cursor?`（`list` 或 `get` 非 summary 分片游标，绑定目标、part、revision 与实际字节偏移）
      - `limit?`（仅 `list` 可用，1..25，默认 15）
      - `attempt?`、`interaction_id?`、`answer?`（仅 `answer` 必填，`answer` 1..4000 B）
    - **路由引用 vs 执行引用解析（关键）**：
      - 在 `auto` 模式下，根据 `task_id` 读取外层 `job` 及对应 `outbox`（按 `j.RemoteID` 或同 ID `task_id` 查 `outbox`；本机 loopback 任务同样会经过 `outbox`）。
      - **`get`**：返回 `route_job_id`、`route_state`、`outbox_id`、`delivery_state`（outbox 状态）、`execution_job_id`（`outbox.Job.ID` 若已投递）、`effective_state`（存在 outbox 时以 outbox / `outbox.Job` 为准，绝不在路由刚 `succeeded` 而下游仍在跑时误报完成！）。`part="summary"` 附带 <= 2 KiB 的 `result_preview`/`error_preview`/`question_preview`；非 summary `part` 按实际 JSON 编码 <= 32 KiB 装片（单片原始文本 <= 8 KiB 并在转义超限时按 UTF-8 字符边界收缩），游标记录实际交付字节偏移。
      - **`reconcile`**（纯只读状态刷新，不投递、不发取消）：在 `internal/app/outbox.go` 新增独立的 `a.reconcileOutboxState(ctx, outboxID)`：
        - 若 `o.Job == nil`（尚未确认投递到目标）：**不发 `POST /v1/jobs` 或 `POST /v1/cancel-request`**，直接返回当前持久化的 `outbox` 快照（投递重试仍归后台单一 `outboxLoop` 负责）；
        - 若 `o.Job != nil`：仅向原目标只读查询 `GET /v1/jobs/<id>`（本机 loopback 直接查 `Store`），通过 `Store.Modify("outbox", id, ...)` 原子合并提交——**保留最新的 `Cancel` 与 `CancelledBy`，拒绝用较旧快照（更小 `Job.Seq`）覆盖新状态，不把已知 `o.Job` 降级回 `delivery_unknown`**，并返回持久化错误；同时同步加固 `refreshOutbox` 使用同一 `Store.Modify` 合并逻辑，消除并发刷新覆盖竞态。
      - **`answer`**：定位实际执行中的 job（有 `outbox.Job` 取之，否则取本机 `j`），严格校验 `interaction != nil && interaction.Kind == "question"` 及精确 `attempt` + `interaction_id`（非 `question` 返回 `human_required`）。
        - 目标为远端 peer 时：调 `a.queueRemoteAnswer`（`AnswerID: "chat_" + callID[:32]`，`actor: "assistant:chat"`），返回 `delivery_status: "queued"`。同时改进远端回答协议（[http.go](../../../../internal/app/http.go) `/v1/jobs/<id>/answer`、[peer.go](../../../../internal/peer/peer.go) 与 `outbox.go` `deliverAnswers`）：目标端将明确领域拒绝（提问不存在/已过期/非 `question`/attempt 不匹配/答案内容非法或冲突）返回带结构化拒绝码的 HTTP 409/400（存储或提交异常返回 HTTP 500）；`peer.Call` 保留结构化领域拒绝错误；`deliverAnswers` 仅在收到明确领域拒绝码时转终态 `State = "rejected"` 并记录 `Error` 停止重试，遇到 500 存储故障、传输断连或超时等不明结果时保持 `State = "saved"` 按原 `AnswerID` 继续对账重试；`node_task_status(action="get")` 附带最新关联 `answer_delivery` 状态（`saved`/`delivered`/`rejected` 及错误摘要）。
        - 目标为本机（含本机 loopback 执行 job）时：直接调 `a.Engine.Answer(execJob.ID, ...)`，返回 `delivery_status: "saved"`（表明答案已持久保存，待执行回调取走）。
      - **`cancel`**：先检查 `ctx.Err()`。在 `App` 新增互斥锁 `outboxMu`，让路由回调发布 outbox（`a.submit`）与聊天任务取消共享同一原子提交边界：
        - `a.submit` 持 `outboxMu`：先查已存在的 `outbox` 保留幂等回读；首次发布前复读最新路由 `job`（`a.Store.Get("job", j.ID, &latest)`），**仅当 `latest.State == "running" && latest.Attempt == j.Attempt` 时允许首次写入 `outbox`**（若已进入 `cancel_requested`、`cancelled` 或其他非运行态/换 attempt，直接拒绝发布，彻底阻止迟到发布漏掉取消意图）；
        - 聊天 `cancel` 持 `outboxMu` 同时取消外层非终态路由 `job`（`a.Engine.CancelAs`）与已存在的 `outbox`（`a.cancelOutbox`），且当 `outbox.PeerID == localNodeID && outbox.Job != nil` 时同步取消下游本机执行 job（`a.Engine.CancelAs(outbox.Job.ID, "assistant:chat")`）。不暴露 `resolve` 或 `acceptance`。

## 5. 调度、排空、取消与崩溃恢复规则

### 5.1 调度与分池
- 新增资源域 `DomainPlatform Domain = "platform"`（加入 `ValidClaim`）及子限额 `MaxPlatformCalls = 4`（计入 `MaxActiveCalls = 8`，满额等待原因 `wait_reason = "platform_limit"`；所有 11 个工具声明 `DomainPlatform / Root="platform" / Key=<subsystem> / CoverageExact / AccessShared`，`Modifying: false`）。
- `Transport.acquirePool` 将 `action == "platform/call"` 分配至 `waitSlots`（24 槽），与 `ioSlots`（12 槽）和 `controlSlots`（12 槽：`register/seal/cancel/end/exec/kill`）彻底隔离。
- 超时分层：
  - 等待型动作（`local_command_run_status` 的 `wait`、`coding_worker_wait` 的 `wait`）及 `coding_harnesses_list(include_models: true)`：Go 上下文超时 **30s**，插件 fetch 超时 **35s**，HTTP `WriteTimeout` **45s**；
  - 其余动作：Go 上下文超时 **15s**，插件 fetch 超时 **25s**。

### 5.2 排空、关闭屏障与单一终态路径
为每一条已封存的平台调用定义三条显式生命周期属性（记录在 `PreparedPlan`：`Platform: true`、`PlatformReadOnly: bool`）：
1. **独立排空与关闭屏障（覆盖准备阶段与执行阶段）**：
   - `workspace.Service` 维护 `platformClosed bool`、独立准备阶段计数 `platformPreparing int`、执行阶段计数 `platformInflight int` 与广播通知通道。
   - **准备阶段跟踪**：平台调用进入准备持久化前原子递增 `s.platformPreparing++`（退出时 `defer` 递减并广播，不依赖易被 `CancelCall` 改写为 `PhaseDraining` 的 `e.phase`），并在发布写入 `callsByID` 的临界区内复核 `!s.platformClosed && !e.admissionClosed && s.sched.entries[id] == e`，不满足则直接放弃发布并回收预留。
   - **执行阶段跟踪**：所有 `Platform` 调用在 `enterPlatformCall` 中检查 `!s.platformClosed` 与 `ctx.Err()` 后原子递增 `e.inflight++` 与 `s.platformInflight++` 并登记 `e.cancelFn`，退出时通过 `defer` 取消 `ctx`、递减计数并广播唤醒。
   - 新增 `Service.DrainPlatform(ctx context.Context) error`：原子置位 `s.platformClosed = true`，向所有在途平台调用发出 `e.cancelFn()`，并等待 **`s.platformPreparing == 0 && s.platformInflight == 0`** 后返回（由 `ReleaseTurn`、`RuntimeStopped` 与 `DrainPlatform` 共用同一退出计数，不提前重置调度表或把 `e.inflight` 清零）。
   - `ConversationRuntime.Close()` 无论 `chatProcess.close()` 是否命中 5 秒超时或返回 `cleanup_pending`，均**无条件调用 `r.workspace.DrainPlatform(drainCtx)`**（默认 15s）。在 `App.Close()`（保留 `closeOnce`）中：`a.Chat.Close()` 若返回排空超时，仍先关闭自带内部停止/互斥保护的 `a.Commands` 与 `a.Workers`（促使受阻的命令/Worker 调用尽快退出），随后再执行一次短排空（5s）；**仅在确认 `DrainPlatform` 排空完成后才关闭 `a.Store`**；若此时仍有调用未退出，则保留 `a.Store` 开放并挂单次收尾等待排空完成后关闭 `a.Store`，同时将排空超时错误并入 `App.Close()` 返回值（节点退出流程保持有界，不因极端滞留调用无限挂起主进程；进程结束时由 SQLite WAL 与 OS 回收句柄保障数据一致）。
2. **Go 侧提交证据与单一终态路径（防掉包/迟到 abort 误标）**：
   - 在 `schedEntry` 上维护服务端权威的 `platformOutcome`（`none | committed | failed | cancelled | unknown`）与可选 `platformDetail`（仅存有界非秘密摘要/领域 ID）。`callPlatform` 在领域操作实际提交返回结果后立刻记录 `platformOutcome = committed`（若在未提交前因 `ctx` 取消则返回 `cancelled`；若进入副作用后状态不可确认则记录 `unknown`）。
   - 对 `Workers.Send` 等可能等待领域锁的服务，在进入持久化提交点（如 `saveTurn`）前额外检查 `ctx.Err()`，尽量避免在已取消后发起写入；若已提交后客户端 fetch 因取消或断连抛错，`End` 读取 `e.platformOutcome == committed` 并保持 `state = "completed"`（**绝不把已提交的领域副作用篡改为 `cancelled` 或 `failed`**），同时在 `batch.mjs` 中对已收到成功响应的平台调用也保持 `endState = 'completed'`。
   - `call_io.go` 的 `End` 重复结束保护覆盖所有 `Platform` 工具，避免 Go 恢复与插件 `finally { end }` 竞态双落终态。
3. **非阻塞 `unknown` 全生命周期一致性**：
   - 统一辅助函数 `requiresWorkspaceReconciliation(tool string) bool`：对 `isRestartSafeReadTool(tool)` 与 `isPlatformTool(tool)` 返回 `false`，仅对可能修改工作区文件系统的工具返回 `true`。
   - 在全部 4 个生命周期位置统一使用该函数：
     1. `Open()`（启动恢复）：纯只读平台工具（`local_commands_list`、`coding_harnesses_list`、`coding_workers_list`、`nodes_list`）中断归 `cancelled/runtime_stopped`；副作用或混合动作平台工具磁盘恢复归 `unknown/runtime_stopped`（忠实表达不明状态），**不置 `s.blocked = true`**。
     2. `RuntimeStopped()` 与 `finishInterruptedRecords()`：内存态已知 `e.plan.PlatformReadOnly == true` 的调用（含 `status/wait/logs/list/get/reconcile`）排空后归 `cancelled/runtime_stopped`；`PlatformReadOnly == false` 的调用若在未确认结果前中断归 `unknown/runtime_stopped`，**均不置 `s.blocked = true`**。
     3. `commitEndedCall()`：仅当 `c.op.State == "unknown" && requiresWorkspaceReconciliation(e.tool)` 时置 `s.blocked = true` 并关闭其他修改准入。
     4. `ResolveRequest()` 与 `pruneLocked()`：`ResolveRequest()` 仅按 `record.State == "unknown" && requiresWorkspaceReconciliation(record.Tool)` 重算 `s.blocked`；`pruneLocked()` 仅永久固定需要工作区文件对账的 `unknown`，平台 `unknown` 记录沿用常规 30 天有界留存，避免长期占满活动预算。

## 6. 展示、提示词与国际化

- **`tool-display.mjs`**：`validKinds` 新增 `'platform'`，`validateToolDisplaySpec` 同步校验 `primaryParam`/`secondaryParam`/`pathParam`/`actionParam` 引用；`summarizeToolCall` 仅输出脱敏动作/目标 ID/别名/路径/查询，绝不暴露 `prompt`/`goal`/`text`/`answer` 原文；缺省 `action` 按工具默认值展示。
- **`chat-tool-group.mjs` & 双语词典**：4 个列表类工具归 `'view'`，7 个执行/观察/任务类工具归 `'command'`；为全部 11 个工具补齐 `RUNNING_KEY`、`DONE_SINGLE_KEY` 及 `zh-CN.json` / `en-US.json` 并重新生成 `i18n-catalog.mjs`。
- **`internal/prompt/default-chat.txt`**：同步修订第 5 行，明确区分“工作区 `exec_command` 后台进程仅限当前轮次、轮次结束即终止”与“平台工具启动的预注册命令、编程协作者、跨节点任务属于持久运行，可跨聊天轮次继续并通过对应 ID 回查”；同时声明平台输出属外部数据、不得代批或取消待人工审批轮次、不明状态先回查对账。

## 7. 关键文件改动清单

| 层级 | 文件 |
|---|---|
| 工作区服务 | 新增 `internal/workspace/platform.go`、`platform_normalize.go`、`platform_service.go`；修改 `descriptor.go`、`descriptor_registry.go`、`scheduler.go`、`service.go`、`call_io.go`、`call_prepare.go`、`journal.go`、`transport.go`、`types.go` |
| 应用与领域服务 | 新增 `internal/app/chat_platform_bridge.go`、`chat_platform_budget.go`、`chat_platform_commands.go`、`chat_platform_command_logs.go`、`chat_platform_workers.go`、`chat_platform_worker_pages.go`、`chat_platform_nodes.go`、`chat_platform_tasks.go`、`chat_platform_task_views.go`、`chat_platform_shutdown.go`、`outbox_observation.go`、`task_cancel.go`、`internal/harnesses/worker_views.go`、`internal/localcommands/live_run.go`、`internal/peer/answer.go`、`internal/workers/interaction_reply.go`；修改 `app.go`、`api.go`、`http.go`、`outbox.go`、`task_service.go`、`automation_*.go`、`peer.go`、`workers/*.go`、`localcommands/*.go`、`tasks/*.go` |
| 运行时与提示词 | 修改 `internal/executor/conversation.go`、`internal/executor/conversation_workspace.go`、`internal/executor/promptplugin/openclaw.plugin.json`、`internal/prompt/default-chat.txt` |
| 插件与前端展示 | 新增 `internal/executor/workspaceplugin/platform.mjs`、`platform-normalize.mjs`、`platform-schema.json`、`schema.go`；修改 `files.mjs`、`batch.mjs`、`tools.mjs`、`openclaw.plugin.json`、`internal/executor/chatbridge/tool-display.mjs`、`internal/quickinput/assets/chat-tool-group.mjs`、`internal/i18n/locales/{zh-CN,en-US}.json` 及生成目录 |
| 文档与 ADR | 修改 `docs/assistant/requirements.md`、`docs/assistant/runtime-capabilities.md`、`docs/assistant/adr/README.md`、`docs/automation/coverage.md`、`docs/executors/requirements.md`、`docs/executors/design.md`、`docs/development/roadmap.md`；新增 `docs/assistant/adr/018-chat-platform-narrow-tool-bridge.md` |

## 8. 验证与验收计划

1. **Go 单元测试（`workspace`、`app`、`workers`、`executor`、`prompt`）**：
   - **Windows 并发矩阵更新**：更新 `internal/workspace/concurrency_matrix_windows_test.go`（26 项工具、`makePairInput`、`DomainPlatform` 声明），验证第 5 个平台调用以 `platform_limit` 排队、取消/停止后容量恢复，且平台等待期间文件/联网/媒体/控制请求不被阻塞。
   - **共享摘要与参数校验向量**：Go 与 Node 共用规范化/摘要测试向量（覆盖 Unicode、JSON 转义、`answers` 键序、显式零值、互斥字段、`read_only`+`ask_human` 拒绝、`BeginContext` 拒绝、`ctx.Err()` 前置拦截与被拒请求零领域调用）。
   - **排空、单次认领与非阻塞恢复测试**：验证重复相同 `platform/call` RPC 只触发一次领域调用（第二次返回 `duplicate_execution`）；验证 Go 已提交但客户端掉包/abort 时 `End` 保持 `completed`；分别卡住准备发布 goroutine（含并发 `CancelCall` 改写 phase）与领域执行期间触发 `ConversationRuntime.Close()` / `App.Close()`（覆盖 Gateway 5s 超时及 `DrainPlatform` 本身超时两种路径：验证 `DrainPlatform` 超时返回错误且 `Store` 保持开放直至卡住的调用退出后才完成关闭）；验证平台 `unknown` 与文件 `unknown` 同时存在时，仅核对文件 `unknown` 后重启即可恢复工作区开始新轮次，且平台 `unknown` 服从 30 天有界清理。
   - **真实 `App` 集成测试**：
     - 本机命令：列表分页、启动、发布后 `historyFailed` 告警保留 `run_id` 且通过 `LiveRun` 仍可查询与停止、`Details=="expired"` 即使 `include_logs=false` 仍准确返回 `logs_expired: true`、`list` 回查历史、等待/取消观察不杀命令、16 KiB 转义密集帧内 `Fragment` 续读与跨帧解码、`stop`（含已结束返回 `already_finished`）、`ConfigureRuns` 降级返回 `commands_unavailable`。
     - 编程协作者：列表与模型目录分页（32 KiB 预算下 `models_next_cursor` 绑定快照摘要、目录变更返回 `conflict` 且区分 `catalog_truncated` 与 `models_truncated`）、创建及未开 `allow_workspace_write` 拒绝、`read_only` 有效审批模式、派发/等待（`WakeOnApproval` 立即唤醒、`ReturnOnCancel` 不误认领问题）/结果与日志 32 KiB 实际字节翻页/插话/回答 `waiting_input`（验证 `Actor="assistant:chat"` 与同 `opID` 重复 `defer` 幂等）/拒绝 `waiting_approval` 下 `reply` 与 `cancel`/关闭空闲 Worker。
     - 配对节点与跨设备任务：两台**项目 ID 不重叠**节点双向配对与撤销（验证 `/v1/info` 空授权切片不泄漏全量项目、`nodes_list` 显示目标授权项目而非入站 `Peer.Projects`）；路由成功但下游执行仍在运行时 `effective_state` 准确反映执行态；本机 loopback 任务；在路由回调最后一次 context 检查与 `Store.Put` 之间暂停后触发取消（此时路由态为 `cancel_requested`），验证 `outboxMu` 阻止首次发布并保留既有 outbox 幂等回读；`reconcile` 不发 `POST /v1/jobs` 且不覆盖更新的 `Job.Seq`/`Cancel`/`CancelledBy`；远端回答返回 `queued` 且仅明确领域拒绝码转 `rejected` 终态、暂时性 500 存储故障与提交后丢响应保持原 `AnswerID` 重试、本机回答返回 `saved`、拒绝非 `question` 交互；32 KiB 转义密集文本分片翻页。
2. **锁定版 OpenClaw 预检与真实 Gateway 测试**：
   - 更新 `TestWorkspacePluginSDKPreflight`（26 项工具、manifest、schema、display spec、`allowedTools` 与无冲突）。
   - 运行真实 Gateway 集成测试验证平台工具端到端调用、总开关关闭时零暴露、参数封存与既有工具无回归。
3. **Node / i18n / 跨平台编译 / 链接检查**：
   - 补充 `platform-normalize`、`tool-display`、`chat-tool-group` Node 测试并跑全量 Node 测试（含 `tests/automation-coverage.test.mjs`）。
   - 运行 `go vet ./...`、`TestAutomationCoverage`、`scripts/check-i18n.ps1`、`GOOS=linux`/`darwin go build ./...` 及全仓 Markdown 本地链接检查。
4. **本机部署与验收边界**：
   - 复现部署命令：`pwsh -NoProfile -ExecutionPolicy Bypass -File ./scripts/install-local.ps1 -NoBrowser`。
   - **已通过本机用户验收**：预注册本机命令（发现、启动、等待及 32 KiB 批量日志读取）与编程协作者（发现、创建、派发与观察）已完成 Windows 本机安装态用户验收。
   - **未做双机人工验收的边界**：配对节点与跨设备任务（`nodes_list`、`node_task_submit`、`node_task_status`）属于计划下线的旧版能力，已覆盖自动化单元与双节点进程内集成测试，本轮未做双机实机人工验收。

## 9. 规模与验证入口

- `internal/app/api.go` 的 `api` 为 110 行，工具桥沿用已有路由分发。此处仅明确本地信息视图的项目筛选参数。
- `internal/workspace/call_prepare.go` 的 `BeginContext` 为 107 行。保留旧调用的准入与预留顺序，以单处守卫拒绝平台工具。封存调用的持久化发布与捕获准备分别实现。
- [Worker 发送](../../../../internal/workers/service_send.go)在领域锁内依次复核授权、持久化和登记活动轮次。`internal/workers/interactions.go` 的 `handleTurnInteraction` 为 124 行，交互登记、取消和通知共享现有生命周期。平台回复处置与回执有独立模块。
- [`workers_reply` 注册](../../../../internal/app/automation_workers_interaction.go)使用调用方身份生成去重 ID。[模型目录生命周期测试](../../../../internal/workers/model_catalog_lifecycle_test.go)的 `TestModelCatalogManualPathSwapLastCallerCancelAndErrorPrecedence` 为 121 行，通过同一组时钟和探测夹具覆盖超时、撤销与提交的先后顺序。
- 双语词表保留统一目录结构，前端目录由 `node scripts/sync-i18n.mjs` 生成，并由 `pwsh -NoProfile -File ./scripts/check-i18n.ps1` 校验。
- [共享参数向量](../../../../tests/platform-normalize-vectors.json)由 Go 和 Node 共同验证。运行工作区、应用、协作者和运行时 Go 测试并核对固定版 Gateway 的 `TestNativeWorkspacePlatformBridge`。真实模型、真实 Harness 登录、节点部署和人工验收需要各自的交付环境。
