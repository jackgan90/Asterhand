# Antigravity Worker 协议与权限实测记录

测试环境：Windows 11 x64、官方 `agy 1.5.21`（用户已在 CLI 登录）。探测使用临时合成项目，判断依据为 ACP JSON-RPC 回执、实际工具事件、磁盘文件内容与受管进程树状态。最终交付设计与验收条件见[功能说明](plan.md)与 [ADR-010](../../../executors/adr/010-antigravity-worker.md)。

## 原生 ACP 能力实测结论

| 维度 | 实测现象（`agy 1.5.21`） | 适配器落地策略 |
| --- | --- | --- |
| 原生内置工具集 | 暴露 15 个内置工具：`ask_question`、`define_subagent`、`edit_file`、`invoke_subagent`、`manage_subagents`、`manage_task`、`read_file`、`run_command`、`run_workflow`、`schedule`、`search_web`、`send_message`、`swarm`、`update_steps`、`write_file`（无独立 `grep`/`list_dir`，搜索与列目录通过 `run_command` 完成）。 | `workspace_write` 直接开放完整原生工具；`read_only` 通过 `--add-dir <ephemeral> --agent asterhand-ro` 将可见工具裁剪为 `[read_file, run_command, ask_question, search_web]`，并在 `session/request_permission` 放行只读命令白名单。 |
| Windows `--sandbox` 兼容性 | 在项目目录启用 `--sandbox` 时，Windows AppContainer 导致每次 `run_command` 首次执行稳定报错 `exit_code: -1073741502`（`STATUS_DLL_INIT_FAILED`），迫使模型额外重试 `BypassSandbox: true`。去掉 `--sandbox` 后首次即成功，且 `availableModes` 仍正常提供 `auto` / `accept-edits` / `default`。 | Windows 启动 `agy acp --stdio --process-per-session` 不传 `--sandbox`，依托 ACP 模式、人工审批队列与硬底线路径规则控制边界，能力矩阵声明为 `harness_tool_restricted`。 |
| 审批模式协商 | `session/new` 返回 `availableModes: [default, auto, accept-edits, plan]`；通过 `session/set_config_option(configId="mode", value=...)` 切入 `auto` 后工作区常规操作零权限弹窗，切入 `accept-edits` 后工作区编辑自动放行、终端命令继续触发 `session/request_permission`。 | 与 Claude Code 对齐：`workspace_write` 下 `auto`→ACP `auto`（不支持时回落 `accept-edits`/`default` 并经 `approval_mode` 事件同步）、`ask_human`→ACP `accept-edits`（自动放行只读 `git status/diff/log`，其余命令入人工审批队列）、`strict_deny`→ACP `default` 并在 `DecisionCancelTurn` 回复 `cancelled` + 发送 `session/cancel`。 |
| 系统提示词附加 | `initialize` 返回 `agentCapabilities._meta.antigravity.systemPrompt.append = true`；在 `session/new` 的 `_meta.antigravity.systemPrompt.append` 传入指令后模型直接遵循。 | 将 `RoleHint` 原生写入 `_meta.antigravity.systemPrompt.append`，不再拼接到首轮用户消息前缀。 |
| 原生业务提问（`elicitation/create`） | `initialize` 声明 `clientCapabilities.elicitation.form = {}` 后，模型调用 `ask_question` 会向客户端发起结构化 `elicitation/create`（含 `q1`/`q1_other`、`oneOf: [{const, title}]`、多选等）；回复 `{"action":"accept","content":{...}}` 后模型准确读取用户答案。 | 原生桥接 `elicitation/create` 至 Asterhand `InteractionInput`（支持 `workers_reply`、人工队列、单选/多选/自由输入及 `cancel` + `session/cancel`）。 |
| 原生同轮插话（`native_rpc`） | 当首轮 `session/prompt` 正在执行工具时并发发送第二条 `session/prompt`，`agy acp` 约 8 ms 内结束旧 RPC 并将当前轮完成归属交接给新 RPC，最终在单轮答复中同时融合原任务与插话内容；若当前轮正阻塞于权限或提问审批，并发 `session/prompt` 返回 JSON-RPC `-32603` 而不中断原轮。 | `workers_steer` 经无缓冲通道在 `waitPromptWithSteer` 事件循环内同步发送并发 `session/prompt` 并接管完成归属，返回 `delivery_mode="native_rpc"`；`-32603` 原样透传失败而不影响原轮运行。 |
| 宿主配置继承与防递归 | `--app-data-dir <abs>` 会报路径不可为绝对路径，`--gemini-dir <isolated>` 不会加载独立 `mcp_config.json` 或权限设置；不传 `--gemini-dir` 则复用 `~/.gemini` 全部第三方 MCP、skills 与 rules，同时 MCP 子进程可稳定继承 `ASTERHAND_MANAGED_WORKER=1` 与 `ASTERHAND_MANAGED_HARNESS=antigravity`。 | 对齐 Codex / Claude Code：不传 `--gemini-dir`，通过环境变量触发新版 `asterhand-mcp` 空 `tools/list` + `asterhand-cli` 返回 `forbidden`，并在 `session/request_permission` 硬拒绝 `mcp_asterhand_*` 与 `call_mcp_tool(ServerName="asterhand")` 兜底。 |
| 会话恢复、模型目录与特例 | `session/resume` 可跨进程按原 ID 续聊；`session/load` 重放正文但缺少唯一本地关联键；`agy models` 在空目录零会话副作用输出制表符分隔的原生变体 ID 与显示名；OS `%TEMP%` 内的原生文件写入不会向客户端触发 `session/request_permission`（常规项目目录正常触发）。 | 恢复沿用 `session/resume`；未知派发不按正文自动认领；`harnesses_models` 在空目录执行 `agy models`；`read_only` 在 Schema 层剥离写工具以避开 `%TEMP%` 特例。 |

## Asterhand 端到端集成验证

所有离线测试覆盖于 [ACP 会话](../../../../internal/workers/acp_session_test.go)、[ACP 流式更新](../../../../internal/workers/acp_updates_test.go)、[启动与恢复](../../../../internal/workers/agy_adapter_test.go)、[模型与模式](../../../../internal/workers/agy_config_test.go)、[权限与提问](../../../../internal/workers/agy_interactions_test.go)、[同轮插话](../../../../internal/workers/agy_steer_test.go)、`internal/workers/agy_model_probe_test.go`、`internal/automation/managed_worker_test.go`、`internal/app/automation_workers*_test.go` 与 `tests/workers-panel.test.mjs`。

在已登录官方 `agy 1.5.21` 的 Windows 节点执行以下实机集成测试（全部 6 项均已通过，总耗时约 `149s`）：

```powershell
$env:ASTERHAND_LIVE_AGY_MODEL_CATALOG='1'
$env:ASTERHAND_LIVE_AGY='1'
go test -v -count=1 -run '^(TestAntigravityModelCatalogLive|TestAntigravityWorker(ModelDefaults|Service|Approval|QuestionAndCancel|Steer)Live)$' ./internal/workers
```

| 测试用例 | 源码入口 | 验证内容与结果 |
| --- | --- | --- |
| `TestAntigravityModelCatalogLive` | [agy_model_probe_test.go](../../../../internal/workers/agy_model_probe_test.go) | 首次探测实时模型目录、缓存命中、强制刷新及关闭授权后返回 `forbidden`（**passed**）。 |
| `TestAntigravityWorkerModelDefaultsLive` | [agy_service_live_test.go](../../../../internal/workers/agy_service_live_test.go) | 从实时目录选取支持多档强度的模型，依次验证低强度覆盖、显式高强度覆盖、再次低强度覆盖与全省略恢复默认，4 轮持久化 `model`/`reasoning_effort` 全一致（**passed**）。 |
| `TestAntigravityWorkerServiceLive` | [agy_service_live_test.go](../../../../internal/workers/agy_service_live_test.go) | 接收合成 Codex Worker 上下文快照并同轮读取真实文件随机值、`read_only` 拒写零落盘、重启服务后 `session/resume` 同 ID 续聊仍答出首轮标记（**passed**）。 |
| `TestAntigravityWorkerApprovalLive` | [agy_service_live_test.go](../../../../internal/workers/agy_service_live_test.go) | `workspace_write` + `ask_human`（`accept-edits`）：终端写文件请求被人工拒绝后零落盘，再次请求获人工允许后成功写入预期内容（**passed**）。 |
| `TestAntigravityWorkerQuestionAndCancelLive` | [agy_service_live_test.go](../../../../internal/workers/agy_service_live_test.go) | 原生 `ask_question` 经 ACP `elicitation/create` 触发 `waiting_input`，`workers_reply` 回答随机值后终答准确回显；另一轮等待提问时调用 `workers_cancel` 干净取消（**passed**）。 |
| `TestAntigravityWorkerSteerLive` | [agy_steer_live_windows_test.go](../../../../internal/workers/agy_steer_live_windows_test.go) | 运行中轮次调用 `workers_steer` 返回 `delivery_mode="native_rpc"`，原轮单一终答准确包含并发注入的随机插话标记（**passed**）。 |

## 平台与验收边界

- 以上实机集成测试验证环境为 Windows 11 x64 + `agy 1.5.21`；Linux / macOS 仅验证交叉编译通过，受管进程启动在非 Windows 平台仍为不支持状态。
- 本功能已完成离线全仓验证、三轮独立代码审查收敛、6 项本机实机集成验证与用户验收。
