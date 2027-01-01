# Antigravity App 调用 Codex CLI 协作面板计划

## 基本信息

- **功能名称**：`antigravity-desktop-codex`（Antigravity App 侧栏原生展示并协作控制受管 Codex CLI）
- **目标与用户价值**：用户在 Antigravity App 本地对话中委派 Codex CLI 审查、分析或实现代码时，可留在 Antigravity 右侧侧栏（`aux_pane`）实时查看 Codex 的流式输出、阶段说明、工具调用状态/退出码、Markdown/表格结果与工作树快照，并在侧栏直接插话、停止、回答普通提问与续聊，无需切出到 Web 管理页或额外窗口；同时复用与 Codex Desktop 面板一致的交互布局，并自动贴合 Antigravity 宿主主题色板。
- **状态**：已完成 Windows 宿主原型验证（[preflight.md](preflight.md) AP1–AP5）、代码实现、自动化工程验证、独立审查收敛及本机 Windows 真实 Antigravity App × Codex CLI 端到端与 Codex Desktop 回归验收（AP6）。
- **关联需求 ID**：[全局需求](../../../overview/requirements.md) R10、C06；[桌面协作总计划](../desktop-harness-collaboration/plan.md) DESKTOP-01 至 06；[执行器需求](../../../executors/requirements.md) EXEC-HARNESS-03 至 16；[自动化需求](../../../automation/requirements.md) AUTO-19、AUTO-20、AUTO-HARNESS-01 至 10；[Web 需求](../../../web/requirements.md) WEB-HARNESS-01 至 09；[安装需求](../../../installation/requirements.md) INST-33、INST-41；[开发治理需求](../../requirements.md) DEV-02、04、10、11、12、13—15。
- **相关领域文档**：
  - [执行器需求](../../../executors/requirements.md) / [执行器设计](../../../executors/design.md)
  - [自动化需求](../../../automation/requirements.md) / [自动化设计](../../../automation/design.md) / [覆盖清单](../../../automation/coverage.md) / [自动化使用指南](../../../automation/usage.md)
  - [Web 需求](../../../web/requirements.md) / [Web 设计](../../../web/design.md)
  - [安装需求](../../../installation/requirements.md) / [安装设计](../../../installation/design.md)
- **ADR 评估**：延续已接受的 [ADR-007 桌面协作面板与主控共用 Worker 服务](../../../automation/adr/007-desktop-harness-panels.md) 与 [ADR-008 Codex Desktop 原生表单收集单次人工审批](../../../automation/adr/008-codex-desktop-approval.md)。本次 Antigravity 宿主采用既有受管 MCP + `aux_pane` 入口并将权限审批留在原人工入口（浮窗/Web），完全落在 ADR-007 的既定边界内，无需新增形式化 ADR。

---

## 1. 范围与边界

### 本次实现（严格限定已验证组合）

- **已验证组合矩阵**：仅支持两对经明确设计与验证的组合：
  1. `Codex Desktop → Antigravity CLI`（既有已验收，保持 100% 行为等价与零回归）；
  2. `Antigravity App → Codex CLI`（本次新增）。
- **Antigravity 宿主接入**：
  - 在 Web「设置 → 编程智能体 → Antigravity」提供独立的“在 Antigravity 显示协作面板”开关（默认关闭），复用现有 `~/.gemini/config/mcp_config.json` 中的受管 `asterhand` 入口（`asterhand-mcp.exe --caller antigravity`），零插件目录、零市场依赖。
  - 在 `asterhand-mcp.exe --caller antigravity` 上按宿主能力协商暴露 `ui://asterhand/antigravity/panel-v1.html`（`prefersBorder: false`）、`panel_open`（`aux_pane` 入口 + `hideFloatingComposer: true` + `visibility: ["model", "app"]`）、`panel_read` 与 `panel_action`；不挂载 `panel_review`。
  - 仅在客户端握手携带 `io.modelcontextprotocol/ui` 时暴露面板工具与资源，不向全局 `mcpInstructions` 注入面板说明，保证无 UI 的交互式 `agy` CLI 工具集、资源与初始化指令均零变化；受管 `agy` Worker 继续按既有递归拦截规则返回空工具集。
  - 优先提取 `_meta["antigravity.google/conversation_id"]` 作为对话归属线索（兼容回退 `"conversationId"`），按调用主体 + 对话 ID 严格隔离轮次、统计、日志、结果与待办。
  - 首次自动打开策略：仅在本对话首次接纳 Codex 轮次且用户未提前手动打开过面板时，于 `workers_send` 面向模型的文本投影 `next_step` 中附一次性引导调用 `panel_open({})` 自动弹出右侧标签页（结构化 `Response`、操作收据、CLI 输出零变化）；后续轮次不重复提示，用户也可随时通过右侧 **Plugins → Asterhand** 手动空参打开或重开。模型可见的 Antigravity `panel_open` 返回精简打开确认与宿主能力，避免把整页 Worker 元数据重复带入主控上下文（iframe 仍独立调用 `panel_read({action: "workers"})` 加载目录）。
- **Codex CLI 被调用方协议补齐**：
  - 流式可见输出预览：在 `item/agentMessage/delta` 透传 `VisibleDelta`（按 `ItemID` 归集，受现有 16 KiB UTF-8 预览预算约束）；`reasoning` 与命令/文件原始输出 delta 继续仅传字节心跳，不进入展示流。
  - 工具活动结构化呈现：工具类 `item/started` 发出 `ToolStatus: "running"`（同时清空上一段预览），`item/completed` 经单一映射函数填充结构化 `ToolStatus` 与 `ExitCode`（所有轮次统一落库）；命令摘要不再重复拼接 `(exit N)`，面板统一按结构化字段展示，普通 Web 日志（[workers-turn-logs.mjs](../../../../web/workers-turn-logs.mjs)）仅对 Codex 轮次消费 `tool_status` 与 `exit_code`，既消除 Codex 退出码重复及起止行雷同，又完整保留既有 ACP（AGY/DeepSeek）轮次的摘要渲染不重复显示退出码。
  - 权威终答去重与思维链隐藏：由终答选择逻辑明确返回实际选中的候选 `item_id` 列表（覆盖显式 `final_answer`、空 `phase` 兜底、`partial_answer` 以及非成功终态的 `partialOutput` 候选），在普通终态提交与对账终态提交共享的 `upsertTurnExec` 中仅对面板关联轮次写入独立附属表并通过独立清理触发器级联删除（零 `DBSchemaVersion` 升级、公共 `Turn` Schema 零变化），经面板私有 DTO `panelTurnView.answer_item_ids` 透出；旁白归档仅对面板关联轮次启用按 `item_id` 精确剔除，非面板轮次（含 Claude Code）保持原有正文去重零回归；前端同时支持历史重开过滤和实时转终态时移除已渲染重复行，且不误报旁白缺口；日志规约器同步过滤 `final_answer` 摘要与 `reasoning` 思维链日志。
  - 完整审批详情与零延迟浮窗：Worker 内部统一以 `InteractionDetails` 保留完整审批的 `workdir`、分列 `read_paths` / `write_paths` 与 `network_requested`，同步向面板私有 DTO（有分列路径时省略重复汇总 `paths` 以降低截断概率；超 18 KiB 预算截断时显式标 `details_truncated` 并明确引导前往 **Asterhand Web 编程协作者页面** 查看完整范围）与 Web 私有人工交互接口（[workers-interactions.mjs](../../../../web/workers-interactions.mjs) 完整渲染工作目录、读写路径、网络授权与可展开全文命令）透出；共享函数按“发起方宿主是否支持原生审批表单 × 目标方是否支持面板审批”判定审批浮窗去重——Antigravity 下 Codex 的权限审批在侧栏完整展示详情与人工指引，并**零延迟**立即弹出 Asterhand 右下角浮窗与 Web 队列；Codex 的普通业务提问（`requestUserInput` 与 `request_user_input_async`，非秘密）可直接在侧栏回答提交并保持 6 秒可见去重。
- **前端面板、宿主主题融合与国际化完整刷新**：
  - 100% 复用既有 [desktop-panel.html](../../../../web/panel/desktop-panel.html)、[desktop-panel.css](../../../../web/panel/desktop-panel.css)、[desktop-panel-app.mjs](../../../../web/panel/desktop-panel-app.mjs) 及单页零依赖打包器 [panel_bundle.go](../../../../web/panel/panel_bundle.go)。
  - 在 `onContext` 中优先于 locale 提前返回路径处理主题与白名单 `styles.variables`（含 `--font-mono` 映射及新主题换肤时清理旧变量、纯语言更新保留现色板），CSS 使用 `var(--color-*, light-dark(...))` 回退，原生贴合 Antigravity 明暗主题且 Codex 视觉零变化。
  - Web 设置页按宿主是否支持原生审批表单区分提示文案并统一传入 `{host}`；面板提问校验提示保留原因词条键支持语言切换原位重译；`thread_required` 错误补充本地化键 `err.desktop_panel.thread_required`，且面板缓存最近错误对象在语言切换时原位重译可见错误。

### 明确非目标

- 本期不开放 `Codex Desktop → Codex CLI`、`Antigravity App → AGY CLI`、`Claude Desktop`、`DeepSeek Harness Desktop` 或 `Claude Code` / `DeepSeek Harness` 目标面板组合。
- 不在 Antigravity 侧栏中伪造或绕过人工审批（不通过 `panel_action`、`workers_reply` 或模型可见工具传递审批决定）。
- 不新增独立的 Antigravity 插件目录、Sidecar 进程、npm 运行期依赖或第二套前端打包构建链路。
- 不改变公共 CLI/MCP 操作（`harnesses_list/get`、`workers_*`）的 JSON Schema 与业务权限规则，不迁移跨项目管理、归档、对账关闭或会话免审到侧栏。
- 不为硬件故障、操作系统异常、外部进程异常篡改文件或极苛刻毫秒级人为抢点等非真实路径增加过度防御代码。

### 功能对照与验收目标（AC-01 至 AC-10）

| 编号 | 能力 | Antigravity App → Codex CLI 目标与限制 |
|---|---|---|
| AC-01 | 创建、复用、派发与首次自动展开 | 由 Antigravity 主控走现有 `workers_create` / `workers_send`（保留模型、推理档位、`memory_mode`、角色提示、只读/可写、审批策略与可选 `context_source`）。工程契约保证本对话首次成功接纳 Codex 轮次且未手动打开过面板时，仅发一次调用 `panel_open({})` 的 `next_step` 引导（二次派发或手动先开后不再发）；真实桌面验收核对主控据此自动弹出右侧 `Asterhand` 标签页且无内联卡片，手动入口位于右侧 `Plugins → Asterhand` |
| AC-02 | 列表、历史与对话隔离 | 同仓库开对话 A 与对话 B（即便复用同一 Codex Worker），各自仅显示本对话关联的轮次、统计、历史分页、日志与待办；缺失 `antigravity.google/conversation_id` 时返回本地化 `thread_required` 提示，不猜测最近任务 |
| AC-03 | 实时流式输出与工具活动 | 区分生成中的可见文字预览、阶段说明（commentary）、运行中/完成/失败工具及无重复退出码、最终 Markdown/表格答复；隐藏 `reasoning` 思维链摘要与终端原始 stdout 流；无论实时保持打开还是完成后重开历史，终答（含显式 `final_answer`、空 `phase` 兜底、`partial_answer` 与中断部分输出）均不与日志区重复且不误报旁白缺口 |
| AC-04 | 长结果、快照与滚动跟随 | 任务说明与结果正文按游标分页、工作树前后快照、宽表/代码顶栏复制与过期提示；保留距底 `< 28px` 跟滚、上滚暂停与“回到最新”按钮 |
| AC-05 | 干预执行 | 运行中同轮插话（`turn/steer`）、明确停止指定 `turn_id`、完成后续聊；断连失联核对原 `operation_id` 不重复派发；底栏 `hideFloatingComposer: true` 避让宿主悬浮输入且支持中文 IME |
| AC-06 | 普通业务提问 | 支持 Codex 的 `item/tool/requestUserInput` 与异步提问在侧栏单选/自由输入作答与必填校验；保留主控核实倒计时与转人工说明；可见面板持续展示可答提问时 6 秒内不重复弹浮窗 |
| AC-07 | 权限审批（保持原人工入口） | 侧栏完整展示 Codex 的 `commandExecution`（含工作目录）、`fileChange` 与 `permissions`（分列读取/写入路径及网络授权事实，有分列路径时省略重复汇总 `paths`）审批详情与风险分级，超预算截断时显式提示并引导前往 **Asterhand Web 编程协作者页面** 查看完整未截断授权范围（Web 同步完整渲染工作目录、分列读写路径、网络请求与全文命令）；**不显示无效宿主审批按钮，且零延迟立即弹出 Asterhand 浮窗**；在浮窗或 Web 决定后侧栏自动刷新消掉待办（真实桌面验收显式使用 `workspace_write + ask_human`，避免默认 `auto` 由 Codex Guardian 自动放行） |
| AC-08 | 秘密输入与会话免审 | 含 `is_secret` 的提问不在侧栏泄露选项或输入，直达 Asterhand 浮窗/Web；会话免审与撤销保留原人工入口 |
| AC-09 | 宿主主题融合与国际化 | 贴合 Antigravity 明暗主题色板（`styles.variables` 含 `--font-mono`，支持主题替换与旧变量清理、`light-dark(...)` 回退）且与 Codex 面板保持统一布局风格；中英双语切换原位更新设置提示、面板提问校验提示与 `thread_required` 报错，零 `{host}`/`{harness}` 占位符残留 |
| AC-10 | 开关隔离、升级与停用 | Web「设置 → 编程智能体 → Antigravity」独立开关控制，默认关闭，不改写调用/写入权限；关闭后节点立即拒绝后续面板访问（工具未卸载前返回 `forbidden`，卸载后返回 `-32602 unknown tool`），旧侧栏在下一次读取时清空视图并禁用控件，普通 MCP 与已接纳任务不受影响；交互式 `agy` CLI 的工具列表、资源列表与初始化指令均零面板残留 |

---

## 2. 详细架构与模块设计

### 2.1 能力声明、组合矩阵与审批判定（`internal/harnesses`、`internal/workers`）

1. **[internal/harnesses/types.go](../../../../internal/harnesses/types.go)**：
   - `Capabilities` 新增内部字段 `SupportsDesktopPanelReview bool`（标签 `json:"-"`，由 [schema.go](../../../../internal/automation/schema.go) 自动跳过，不进入公共 `harnesses_list/get` 响应体与 Schema）：
     - `StaticCapabilities(HarnessCodex)`：`SupportsDesktopPanel: true`、`SupportsDesktopPanelReview: true`；
     - `StaticCapabilities(HarnessAntigravity)`：`SupportsDesktopPanel: true`、`SupportsDesktopPanelReview: false`。
   - [internal/harnesses/service.go](../../../../internal/harnesses/service.go) 与 [service_credentials.go](../../../../internal/harnesses/service_credentials.go) 既有逻辑已完全由 `caps.SupportsDesktopPanel` 驱动，无需新增厂商分支。
2. **[internal/workers/adapter_descriptor.go](../../../../internal/workers/adapter_descriptor.go)**：
   - `codexAdapterDescriptor()` 将 `SupportsPanelView` 设为 `true`（`SupportsPanelApproval` 维持 `false`，`CommentarySeparatedByTools` 维持 `false`）。
3. **[internal/workers/service_send.go](../../../../internal/workers/service_send.go) & [service_panel_interactions.go](../../../../internal/workers/service_panel_interactions.go)**：
   - 新增单一显式组合守卫：
     ```go
     func supportsDesktopPanelPair(callerID, targetID string) bool {
         return (callerID == harnesses.HarnessCodex && targetID == harnesses.HarnessAntigravity) ||
             (callerID == harnesses.HarnessAntigravity && targetID == harnesses.HarnessCodex)
     }
     ```
   - `admitSend` 中同时校验 `in.PanelThread != ""`、`callerOK && callerCaps.SupportsDesktopPanel`、`desc.SupportsPanelView` 与 `supportsDesktopPanelPair(in.CallerID, w.HarnessID)` 后再绑定 `t.panel = &panelAdmission{thread: in.PanelThread}`。
   - **精简双侧审批判断（不新增多余状态传递字段）**：`runningTurn` 与 `Turn` 已持有真实 `callerID`/`CallerID` 和 `harnessID`/`HarnessID`，在 `workers.Service` 中提供纯粹的双侧能力判断辅助方法：
     ```go
     func (s *Service) supportsPanelApproval(callerID, harnessID string) bool {
         callerCaps, ok := harnesses.StaticCapabilities(callerID)
         return ok && callerCaps.SupportsDesktopPanelReview && s.descriptorFor(harnessID).SupportsPanelApproval
     }
     ```
     - `popupInteractionsLocked()` 对审批项直接判断 `!s.supportsPanelApproval(pi.rt.callerID, v.HarnessID)`（不需经 `panelAdmission → runningTurn` 额外传布尔）；
     - `CanReviewPanelApproval(turn, v)` 同步使用 `s.supportsPanelApproval(turn.CallerID, v.HarnessID)`；[service_panel_interactions_test.go](../../../../internal/workers/service_panel_interactions_test.go) 中既有测试对象同步显式填充 `HarnessCodex`，避免在生产函数保留空调用方兼容分支。

### 2.2 Codex CLI 目标适配器、终答去重与完整审批详情（`internal/workers`）

1. **流式可见文字预览（[codex_session.go](../../../../internal/workers/codex_session.go)）**：
   - `handleAgentDeltaNotification` 对 `item/agentMessage/delta` 发出的 `AdapterEvent` 填充 `VisibleDelta: p.Delta`（沿用现有 `ItemID: p.ItemID` 与 `Bytes: len(p.Delta)`）。
   - `default` 分支处理的 `item/reasoning/summaryTextDelta`、`item/commandExecution/outputDelta`、`item/fileChange/outputDelta`、`item/plan/delta` 保持**不设置 `VisibleDelta`**，思考与终端原始流绝不进入预览。
   - 非面板轮次不分配 `runningTurn.preview`，零额外开销。
2. **工具活动结构化状态与退出码（[codex_protocol.go](../../../../internal/workers/codex_protocol.go)、[codex_session.go](../../../../internal/workers/codex_session.go)、[web/workers-turn-logs.mjs](../../../../web/workers-turn-logs.mjs)）**：
   - 在 `codex_protocol.go` 新增无状态纯函数：
     - `isCodexToolItemType(typ string) bool`：识别 `commandExecution`、`fileChange`、`mcpToolCall`、`webSearch` 以及未知工具项（排除 `userMessage`、`hookPrompt`、`agentMessage`、`reasoning`、`plan`）。
     - `codexCompletedEventMeta(it codexThreadItem) (toolStatus string, exitCode *int)`：
       - `commandExecution`：透传 `it.ExitCode`；当 `it.Status` 为 `"failed"` / `"declined"` / `"error"` / `"interrupted"` 或 `it.ExitCode != nil && *it.ExitCode != 0` 时返回 `"failed"`，其余终态返回 `"completed"`；
       - `fileChange` / `mcpToolCall` / `webSearch` / 其他工具：按 `it.Status` 映射 `"failed"`（`failed`/`declined`/`error`/`interrupted`）或 `"completed"`；
       - 非工具项返回 `"", nil`。
   - **消除退出码在摘要与标签的重复（保护既有 ACP Web 日志）**：`summarizeCodexItem` 对 `commandExecution` 仅保留耗时与异常说明（如 `125ms`），不再把 `exit N` 拼入纯文本 `summary`；退出码由 `AdapterEvent.ExitCode` → `LogEntry.ExitCode` 结构化传递。侧栏面板统一按结构化 `tool_status` 与 `exit_code` 渲染；普通 Web 日志（[workers-turn-logs.mjs](../../../../web/workers-turn-logs.mjs)）的 `createLogRow(entry, showToolMeta)` 仅对 Codex 轮次（依据 `trn.harness_id === "codex"` / `d.turn?.harness_id === "codex"`）在标签中附加 `turnStateLabel(entry.tool_status)` 与 `web.workers.log_exit` 退出码，既让非面板 Codex 轮次的 Web 日志起止分明且无重复退出码，又完全保留既有 ACP（AGY/DeepSeek）轮次的摘要渲染、避免重复显示 `(exit 1)`。同步更新 `TestSummarizeCodexItems`，并补非面板 Codex 与 ACP 非零退出码 Web 回归测试。
   - `handleItemStartedNotification`：工具类项发出 `AdapterEvent{Kind: kind, ItemID: p.Item.ID, Phase: p.Item.Phase, Summary: summary, ToolStatus: "running"}`（运行期即时可见并触发 `panelPreview.observe` 清空上一段预览）；非工具类项继续发 `Kind: "progress"`。
   - `handleItemCompletedNotification`：在 `AdapterEvent` 上填充 `ToolStatus` 与 `ExitCode`；若为 `agentMessage(phase="final_answer")`，在 `service_events.go` 中同步清空 `rt.preview`，避免终答项完成至 `turn/completed` 间短暂残留旧预览。
3. **权威终答条目标识与持久化去重（[final_answer.go](../../../../internal/workers/final_answer.go)、[store.go](../../../../internal/workers/store.go)、[store_turns.go](../../../../internal/workers/store_turns.go)、[service_finalize.go](../../../../internal/workers/service_finalize.go)、[context_reconcile.go](../../../../internal/workers/context_reconcile.go)、[service_commentary.go](../../../../internal/workers/service_commentary.go)）**：
   - `final_answer.go` 拆分内部函数 `selectFinalAnswerWithItems(status string, items []NativeItem) (answer, source string, available bool, partialOutput string, itemIDs []string)`（既有 `SelectFinalAnswer` 保持签名不变，直接委派）：
     - `completed` + 显式 `phase == "final_answer"`：返回所有入选条目的非空 `ItemID`；
     - `completed` + 兜底最后一条 `phase == ""` 或 `phase == "partial_answer"`：返回该条 `ItemID`；
     - 非 `completed` + 选出 `partialOutput`（跳过 `phase == "commentary"`）：返回该条 `ItemID`（确保中断轮次的部分输出在面板结果区与日志区也不重复，而之前的显式 `commentary` 保留在日志区）。
   - **零 Schema 侵入持久化与共享写入路径**：在 [store.go](../../../../internal/workers/store.go) 现有初始化 SQL 中新增轻量附属表与**独立同级清理触发器**（不修改既有同名 `trg_delete_panel_thread`，确保旧库原地升级同样自动创建触发器、删除轮次零残留，且无需提升 `DBSchemaVersion` 或改动公共 `Turn` JSON Schema）：
     ```sql
     CREATE TABLE IF NOT EXISTS turn_panel_answer_items(
         turn_id TEXT PRIMARY KEY,
         item_ids TEXT NOT NULL
     ) WITHOUT ROWID;
     CREATE TRIGGER IF NOT EXISTS trg_delete_panel_answer_items AFTER DELETE ON turns
     BEGIN
         DELETE FROM turn_panel_answer_items WHERE turn_id=OLD.turn_id;
     END;
     ```
     在正常终态提交（`service_finalize.go` → `commitFinalizedTurn`）与对账终态提交（`context_reconcile.go` → `commitTerminalMatch`，撤销态不写）中均将 `answerItemIDs` 赋给 `Turn` 未导出字段 `panelAnswerItemIDs`，统一由两者共用的 [upsertTurnExec](../../../../internal/workers/store_turns.go#L36) 在同事务中执行条件写入（仅当 `len(t.panelAnswerItemIDs) > 0` 且 `EXISTS (SELECT 1 FROM turn_panel_threads WHERE turn_id=?)` 时 `INSERT OR REPLACE`，非面板轮次自动零写入、后续空字段重保存不覆盖）；`store.panelTurn` 读取时填充 `panelAnswerItemIDs`（通过 `t.PanelAnswerItemIDs() []string` 读取），由 [automation_panel_view.go](../../../../internal/app/automation_panel_view.go) 的私有 `panelTurnView` 投影 `answer_item_ids?: string[]`。
   - `service_commentary.go`：`archiveTurnCommentaries(rt, archivedAnswer, answerItemIDs)` 在 `!rt.commentarySeparatedByTools` 时：
     - 仅当 `rt.panelLinked && len(answerItemIDs) > 0` 时按 `itemID` 命中 `answerItemIDs` 剔除末条旁白（精准保护面板 Codex 轮次中正文碰巧与终答同文的显式 `commentary` 不被误删）；
     - 其余轮次（含非面板 Claude Code 轮次，其 `partial_answer` 使用原生 `msg.ID` 而 `final_answer` 使用 `turnID + "_final"`）完整保留既有正文相等去重规则，保障零回归。
4. **完整 Codex 审批详情（[interaction_types.go](../../../../internal/workers/interaction_types.go)、[codex_interactions.go](../../../../internal/workers/codex_interactions.go)、[interactions.go](../../../../internal/workers/interactions.go)、[service_panel_interactions.go](../../../../internal/workers/service_panel_interactions.go)、[automation_panel_view.go](../../../../internal/app/automation_panel_view.go)、[workers_query_api.go](../../../../internal/app/workers_query_api.go)、[workers_interaction_api.go](../../../../internal/app/workers_interaction_api.go)、[workers-interactions.mjs](../../../../web/workers-interactions.mjs)）**：
   - `InteractionRequest` 与 `pendingInteraction` 保留内部扩展字段（不改变公开 `InteractionView` Schema）：`Workdir`（已有）、`ReadPaths []string`、`WritePaths []string`、`NetworkRequested bool`。
   - `parseCodexInteractionRequest` 解析 `item/permissions/requestApproval` 时分别填入 `ReadPaths`（`FileSystem.Read`）、`WritePaths`（`FileSystem.Write`）与 `NetworkRequested`（`Network.Enabled == true`），同时保持 `Paths` 汇总供既有风险评估使用；即便 `p.Reason` 非空也不丢失 `NetworkRequested`。
   - 在 `internal/workers` 提供共享只读详情结构 `InteractionDetails`（嵌入 `InteractionView` + `Workdir`/`ReadPaths`/`WritePaths`/`NetworkRequested`）与对应列表方法（`ListTurnPendingInteractionDetails`、`ListAllPendingInteractionDetails`、`ListHumanInteractionDetails`），同时保留既有返回 `[]InteractionView` 的方法不变：
     - **侧栏面板私有投影（`panelInteractionView`）**：透出这 4 个可选字段；当存在分列 `read_paths` 或 `write_paths` 时省略重复的汇总 `paths`（降低触发 18 KiB 预算截断的概率，后端风险分级仍使用完整汇总 `Paths`）；若仍超 18 KiB 触发 `compactWaitInteraction`（`DetailsTruncated = true`），同步裁去过长分列路径，并在侧栏显式提示前往 **Asterhand Web 编程协作者页面** 查看完整未截断授权范围。
     - **Web 人工审批私有投影（`webInteractionView`）**：`/api/workers/list`、`/api/workers/interactions` 与 `/api/workers/interactions/decide` 返回带完整未截断 `workdir`、`read_paths`、`write_paths`、`network_requested` 的私有视图（公共 CLI/MCP Schema 零变更），并在 [web/workers-interactions.mjs](../../../../web/workers-interactions.mjs) 的 `renderApprovalBody` 完整渲染工作目录、写入路径、读取路径（无分列时回退 `paths`）、网络授权与既有可展开全文命令，兑现截断后的完整人工审查入口。浮窗继续承担零延迟即时提醒与快捷审批，不额外改造浮窗布局。

### 2.3 Antigravity MCP 宿主接入（`internal/automation`、`internal/app`）

1. **[internal/automation/source_hint.go](../../../../internal/automation/source_hint.go)**：
   - `mcpSourceHint` 的 `"antigravity"` 分支优先读取 `_meta["antigravity.google/conversation_id"]`，缺失时回退 `"conversationId"`；严格保持禁止读取进程环境变量 `ANTIGRAVITY_CONVERSATION_ID` 与非法字符校验。
2. **[internal/automation/mcp_panel.go](../../../../internal/automation/mcp_panel.go)**：
   - 新增常量 `antigravityPanelResourceURI = "ui://asterhand/antigravity/panel-v1.html"` 与具名打开策略枚举：
     ```go
     type panelOpenMode int
     const (
         panelOpenOnSendResult panelOpenMode = iota
         panelOpenViaEntrypointTool
     )
     ```
   - 扩展 `panelHostProfile` 查表（宿主差异全部收口于此）：

     | 字段 | `codex` | `antigravity` |
     |---|---|---|
     | `HostName` | `"Codex"` | `"Antigravity"` |
     | `ResourceURI` | `ui://asterhand/codex/panel-v1.html` | `ui://asterhand/antigravity/panel-v1.html` |
     | `OpenMode` | `panelOpenOnSendResult` | `panelOpenViaEntrypointTool` |
     | `AllowApprovalForms` | `true` | `false` |
     | `ListEntryWithoutUICapability` | `true` | `false` |
     | `RequiresStatefulFormNegotiation` | `true` | `false` |
     | `RequiresInitializeForUI` | `false` | `true` |
     | `EntryVisibility` | `["app"]` | `["model", "app"]` |
     | `CompactOpenResponse` | `false` | `true` |
     | `resourceMeta` | `openai/ui` 与 `ui`（仅 `fullscreen`） | `ui: {prefersBorder: false}` |
     | `entrypointMeta` | `openai/ui.entrypoints: [{type:"thread"}]` | `com.google.antigravity/ui.entrypoints: [{type:"aux_pane", title:"Asterhand", hideFloatingComposer:true}]` |

   - **握手与 `server/discover` 处理**：
     - 对 `server/discover`：当 `profile.RequiresInitializeForUI && (caps == nil || caps.Extensions["io.modelcontextprotocol/ui"] == nil)` 时返回 `jsonrpc.CodeMethodNotFound` 引导客户端回落 `initialize`（避免无 UI 能力元数据的 discover 误判）；若携带 `io.modelcontextprotocol/ui` 则同步 `supported = true`；
     - `h.panel.forms` 严格要求 `profile.AllowApprovalForms && caps.Elicitation != nil && (caps.Elicitation.Form != nil || caps.Elicitation.URL == nil)`；
     - `listed := h.panel.allowed && h.panel.profile != nil && h.panel.html != nil && (h.panel.profile.ListEntryWithoutUICapability || h.panel.supported)`，保证无 UI 连接（交互式 `agy` CLI）不暴露任何面板工具。
   - **不修改 `mcpInstructions`**：避免握手前全局指令泄漏到交互式 `agy` CLI 或在运行期停用开关后陈旧残留。引导完全由 UI 连接下动态挂载的 `panel_open.Description`（说明只读、空参 `{}`、仅在 `workers_send` 首次提示或用户要求查看侧栏时调用）与首次成功派发的 `next_step` 承担。
   - **精简模型可见 `panel_open` 返回体**：当 `profile.CompactOpenResponse == true` 时，`handlePanelTool` 对 `panel_open` 仍执行 `RecordPanelOpen(thread)` 并校验会话归属，仅返回最小 `{opened: true, host: PanelHostInfo}`，不把整页 Worker 路径、角色提示与任务预览塞进主控模型上下文；iframe 打开后立即独立调 `panel_read({action: "workers"})` 加载目录；Codex 既有 `panel_open` 返回体保持不变。
   - **`thread_required` 本地化**：[mcp_panel.go](../../../../internal/automation/mcp_panel.go) 与 [automation_panel.go](../../../../internal/app/automation_panel.go) 返回的 `thread_required` 错误统一设置 `MessageKey: "err.desktop_panel.thread_required"`（保留 `Code: "thread_required"` 与英文 `Message` 兜底）。
3. **[internal/automation/mcp.go](../../../../internal/automation/mcp.go) & [mcp_text.go](../../../../internal/automation/mcp_text.go)**：
   - `workers_send` 完成且 `panelSend && response.openPanel && response.Error == nil` 时按 `profile.OpenMode` 分发：
     - `panelOpenOnSendResult`（Codex）：设置 `result.Meta = mcp.Meta{"ui": mcp.Meta{"resourceUri": currentURI}}`；
     - `panelOpenViaEntrypointTool`（Antigravity）：调用独立文本投影辅助函数，仅在 MCP `content[0].text` 的 JSON `next_step` 字段头部前置一次性提示（`"Call panel_open({}) once now to open the Asterhand side pane for this conversation, then "`），同时确保重编码后仍遵守 `maxMCPTextBytes`；`StructuredContent`、操作收据与 CLI 输出零改动。
4. **[internal/app/harnesses_api.go](../../../../internal/app/harnesses_api.go)**：
   - `sendHarnessStatus` 的私有 `settingsView` 新增 `DesktopPanelReviewSupported *bool`（`json:"desktop_panel_review_supported,omitempty"`），仅在 `h.Capabilities.SupportsDesktopPanel && h.Capabilities.CallerManaged` 时下发，不进入公共 `harnesses_list/get`。

### 2.4 前端面板、宿主色板适配与国际化修复（`web/`、`internal/i18n`）

1. **[web/panel/panel_bundle.go](../../../../web/panel/panel_bundle.go)**：
   - `DesktopPanelHTML(callerID string)` 对 `"codex"` 与 `"antigravity"` 共享返回 `desktopPanelMCPHTML()`。
2. **[web/panel/desktop-panel-app.mjs](../../../../web/panel/desktop-panel-app.mjs) & [web/panel/desktop-panel.css](../../../../web/panel/desktop-panel.css)**：
   - 在 `onContext(context)` 中**先处理主题与宿主色板，再执行 `if (!context.locale && connected) return;`**，保证单独推送主题变化时即时生效；
   - 定义显式白名单 `ALLOWED_HOST_STYLE_VARS`（覆盖 SEP-1865 的 `--color-background-*`、`--color-text-*`、`--color-border-*`、`--color-ring-*`、`--font-sans`、`--font-mono`），并维护 `appliedHostVars` 集合：
     - 当收到对象 `context.styles?.variables` 时，先对安全字符串值（长度 ≤ 200 且不含 `;`/`{`/`}`）调用 `setProperty`，并移除上一套主题中不再存在的旧变量（防止换肤残留）；
     - 当消息未携带 `styles.variables`（例如纯语言切换）时，保留当前色板不变。
   - `desktop-panel.css` 在 `:root` 将 `--bg` / `--hover` / `--fg` / `--muted` / `--line` / `--accent` / `--ok` / `--warn` / `--danger` 与 `--font-sans` 映射到对应宿主变量并保留原 `light-dark(...)` 兜底，并将 `code, pre, time, #elapsed` 的等宽字体更新为 `var(--font-mono, ui-monospace, Consolas, monospace)`。
   - 在 `desktop-panel-app.mjs` 保存最近一次显示错误 `lastFault`：在 `relocalize()` 中若 `!dom.fault.hidden && lastFault` 则原位重绘 `dom.fault.textContent`（保证已显示的 `thread_required` 等错误在宿主语言切换时即时刷新），在刷新成功隐藏 `dom.fault` 或 `close()` 时清空 `lastFault`。
3. **[web/panel/desktop-panel-state.mjs](../../../../web/panel/desktop-panel-state.mjs) & [web/panel/desktop-panel-turn.mjs](../../../../web/panel/desktop-panel-turn.mjs)**：
   - `createTurnStreamState`：
     - 新增 `syncAnswerItemIDs(ids)`：更新 `answerItemIDs` 集合，从 `summaryItemIDs` 清除命中项，并返回已记录且需从视图移除的 `item_id` 列表；
     - `applyLogPage` 统一跳过 `entry.phase === "final_answer" || entry.kind === "final_answer" || entry.kind === "reasoning"` 以及 `entry.item_id && answerItemIDs.has(entry.item_id)`（游标 `lastSeq` 仍正常前进）。
   - `panelEvents`（[desktop-panel-turn.mjs](../../../../web/panel/desktop-panel-turn.mjs)）：
     - 新增 `syncAnswerItemIDs(ids)`，调用 `stream.syncAnswerItemIDs(ids)` 并直接从 DOM、`summaryRows`、`renderedRows` 中移除已渲染的命中条目，确保实时打开面板直到终态时，原先作为普通消息渲染的候选终答被干净撤下、仅在结果区展示一次，且不误显 `gap`。
4. **[web/panel/desktop-panel-input.mjs](../../../../web/panel/desktop-panel-input.mjs) & [web/workers-interactions.mjs](../../../../web/workers-interactions.mjs)**：
   - `approvalControl`（侧栏）与 `renderApprovalBody`（Web）同步渲染 `workdir`（工作目录）、`write_paths`（写入路径）、`read_paths`（读取路径，无分列时回退 `paths`）与 `network_requested`（请求开启网络访问）；侧栏在 `details_truncated === true` 时附带截断提示指向 **Asterhand Web 编程协作者页面**，并在 `relocalize()` 时原位重绘标签。
   - `answerFields` 保存 `validationKey`（`""` / `"web.desktop_panel.question_empty"` / `"web.desktop_panel.question_error"`），在 `syncTitle()` 中原位重译 `validation.textContent`，不重建表单或丢失用户输入草稿。
5. **[web/harnesses-settings.mjs](../../../../web/harnesses-settings.mjs) & 词表（`zh-CN.json` / `en-US.json`）**：
   - 新增词表键：
     - `web.harnesses.desktop_panel_hint_no_review`（含 `{host}` 参数，明确说明审批走 Asterhand 浮窗/Web）；
     - `err.desktop_panel.thread_required`；
     - `web.workers.log_exit`（普通 Web 日志中 Codex 退出码标签）；
     - `web.desktop_panel.approval_workdir`、`web.desktop_panel.approval_write_paths`、`web.desktop_panel.approval_read_paths`、`web.desktop_panel.approval_network`、`web.desktop_panel.approval_truncated`（Web 与侧栏审批详情共用这组语义标签，或放置于 `common.worker_action.*` 避免跨模块借用 `desktop_panel` 词条——优先放 `common.worker_action.*`，侧栏专有截断指引放 `web.desktop_panel.approval_truncated`）。
   - `updateHarnessCard` 依据 `h.desktop_panel_review_supported !== false` 选择提示键，并对所有面板提示统一调用 `t(hint, {host: desktopHostName(h.id)})`（避免新增键遗漏参数）。
   - 运行 `node ./scripts/sync-i18n.mjs` 同步生成词表，并更新 [types/workers.d.ts](../../../../types/workers.d.ts)。

---

## 3. 实施与文档同步

### 实施步骤

1. **文档先行同步**：同步下列权威领域文档与覆盖清单。
2. **后端能力、Codex 目标适配、终答标识与审批详情**：更新 `internal/harnesses/types.go`、`internal/workers/{adapter_descriptor,final_answer,store,store_turns,service_finalize,service_commit,context_reconcile,service_send,service_events,service_commentary,service_panel,service_panel_interactions,interaction_types,interactions,interaction_human,codex_protocol,codex_session,codex_interactions}.go`。
3. **MCP 宿主协议、Web 审批详情与设置视图**：更新 `internal/automation/{source_hint,mcp_panel,mcp,mcp_text}.go`、`internal/app/{automation_panel,automation_panel_view,harnesses_api,workers_query_api,workers_interaction_api}.go`。
4. **前端面板、Web 日志/审批、主题融合与 i18n**：更新 `web/{panel_bundle.go,desktop-panel-app.mjs,desktop-panel.css,desktop-panel-state.mjs,desktop-panel-turn.mjs,desktop-panel-input.mjs,workers-turn-logs.mjs,workers-interactions.mjs,harnesses-settings.mjs}`、`types/workers.d.ts`、`internal/i18n/locales/{zh-CN,en-US}.json` 及生成词表。
5. **全量工程测试与 Codex Code Review 闭环**：补齐全部单元/串联/浏览器测试，跑通全部检查，经同一 Codex Reviewer 审核并收敛后交用户实机验收。

### 必须更新的领域文档及实质内容

| 文档 | 实质更新内容 |
|---|---|
| [docs/executors/requirements.md](../../../executors/requirements.md) & [design.md](../../../executors/design.md) | 扩展桌面协作面板至 `Antigravity App → Codex CLI`（声明已验证组合守卫）；同步上下文来源键名 `antigravity.google/conversation_id`；补充 Codex 流式可见增量、工具结构化状态/退出码、权威终答 `item_id` 附属持久化、完整审批详情与共享 `supportsPanelApproval` 浮窗延迟判定 |
| [docs/automation/requirements.md](../../../automation/requirements.md)、[design.md](../../../automation/design.md)、[coverage.md](../../../automation/coverage.md) & [usage.md](../../../automation/usage.md) | 补充 Antigravity `aux_pane` 入口、`antigravity.google/conversation_id`（同步上下文共享文档）、`panelOpenViaEntrypointTool` 首次引导、精简 `panel_open` 响应、`AllowApprovalForms=false` 与无 UI 连接零泄漏边界；在覆盖清单写明 `panel_open` 为只读展示入口、权限审批保持人工入口 |
| [docs/web/requirements.md](../../../web/requirements.md) & [design.md](../../../web/design.md) | 补充 Antigravity 设置开关与无表单审批提示、`styles.variables` 宿主主题融合与换肤清理、`workers-turn-logs.mjs` Codex 结构化工具状态/退出码呈现、`workers-interactions.mjs` 完整审批工作目录/读写路径/网络授权渲染、`final_answer`/`reasoning`/终答 `item_id` 面板过滤及提问校验与错误消息语言原位刷新 |
| [docs/installation/requirements.md](../../../installation/requirements.md) & [design.md](../../../installation/design.md) | 说明 INST-41 同步覆盖 Antigravity（复用 `~/.gemini/config/mcp_config.json` 既有受管注册与稳定 `asterhand-mcp.exe --caller antigravity` 入口，无额外插件目录） |
| [docs/development/features/desktop-harness-collaboration/plan.md](../desktop-harness-collaboration/plan.md)、[docs/development/roadmap.md](../../roadmap.md)、[docs/README.md](../../../README.md)、[tests/README.md](../../../../tests/README.md) | 更新阶段状态、已验证组合矩阵与测试入口链接 |

---

## 4. 规模、结构与 `quality-audit` 合规评估

- **文件物理行数评估（全部 < 800 行提醒值）**：
  - `internal/harnesses/types.go`（215 → ~222 行）
  - `internal/workers/adapter_descriptor.go`（219 → ~222 行）
  - `internal/workers/final_answer.go`（77 → ~100 行）
  - `internal/workers/store.go`（234 → ~255 行）
  - `internal/workers/store_turns.go`（727 → ~745 行，在共用 `upsertTurnExec` 旁增加附属终答 ID 条件写入，维持事务内聚，低于 800 行提醒线）
  - `internal/workers/context_reconcile.go`（204 → ~212 行）
  - `internal/workers/service_send.go`（303 → ~315 行）
  - `internal/workers/service_panel_interactions.go`（99 → ~135 行）
  - `internal/workers/codex_protocol.go`（475 → ~520 行）
  - `internal/workers/codex_session.go`（608 → ~635 行）
  - `internal/workers/codex_interactions.go`（332 → ~350 行）
  - `internal/automation/source_hint.go`（251 → ~258 行）
  - `internal/automation/mcp_panel.go`（422 → ~500 行）
  - `internal/automation/mcp.go`（592 → ~615 行）
  - `internal/app/automation_panel_view.go`（295 → ~340 行）
  - `internal/app/workers_query_api.go`（155 → ~168 行） & `workers_interaction_api.go`（59 → ~78 行）
  - `internal/app/harnesses_api.go`（115 → ~124 行）
  - `web/panel/panel_bundle.go`（384 → ~388 行）
  - `web/panel/desktop-panel-app.mjs`（540 → ~585 行）
  - `web/panel/desktop-panel-state.mjs`（466 → ~495 行）
  - `web/panel/desktop-panel-turn.mjs`（406 → ~430 行）
  - `web/panel/desktop-panel-input.mjs`（550 → ~585 行）
  - `web/workers-turn-logs.mjs`（95 → ~118 行）
  - `web/workers-interactions.mjs`（568 → 576 行）
  - `web/harnesses-settings.mjs`（559 → 560 行）
  - `tests/workers-desktop-panel-browser.mjs`（754 → 916 行，超过 800 行提醒线、低于 1000 行软上限；全部为单页内嵌面板无头浏览器回归检查，共用同一宿主页夹具与浏览器会话，保持单文件内聚更易维护，无需拆分）
  - **结论**：全部手写生产代码文件均低于 800 行提醒线（最大为 `internal/workers/store_turns.go` 744 行），仅上述浏览器回归脚本在 800–1000 行之间且职责内聚，不触发超限拆分审批；新增函数均控制在 100 行以内。生成词表 `web/sharedweb/i18n-catalog.mjs` 与词表 JSON 数据文件按规范排除。
- **架构与依赖边界（`internal/archcheck`）**：
  - `internal/automation` 继续零依赖 `web`、`internal/workers`、`internal/harnesses`、`internal/desktop`；
  - `internal/workers` 继续仅依赖 `internal/automation/core` 与 `internal/harnesses`；
  - 宿主协议差异集中于 `panelHostProfile`，目标能力集中于 `AdapterDescriptor`，审批浮窗能力收口于单一辅助函数 `supportsPanelApproval`，无冗余状态传递或空转发层。

---

## 5. 验证与验收

### 可重复工程检查

```powershell
go test -count=1 ./internal/automation/... ./internal/app ./internal/harnesses ./internal/workers ./internal/archcheck ./cmd/asterhand ./cmd/asterhand-mcp ./web/panel
$nodeTests = @(Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File | Where-Object { $_.Name -match '^(desktop-panel|workers-|worker-interaction|web-dev-harnesses)' } | Sort-Object Name | ForEach-Object { $_.FullName })
node --test @nodeTests
npm run typecheck
node ./scripts/verify-frontend-assets.mjs
pwsh -NoProfile -File ./scripts/check-i18n.ps1
```

无头浏览器回归测试前置条件与独立运行命令见 [测试指南](../../../../tests/README.md#桌面协作面板codex-desktop-与-antigravity-app)（需配置 `ASTERHAND_PLAYWRIGHT_MODULE` 与 `ASTERHAND_BROWSER_EXECUTABLE`；未配置时 `web/panel/panel_bundle_test.go` 中的浏览器子测试会显式跳过，不将跳过记为通过）。

新增重点单元测试与回归：
- **Go**：
  - `internal/automation/source_hint_test.go`：验证 `antigravity.google/conversation_id` 优先提取、旧键兼容与环境变量拒绝；
  - `internal/automation/mcp_panel_hot_toggle_test.go`：验证 Antigravity 与 Codex 在面板开关默认关闭态完成 `initialize` / `server/discover` 时即向 UI 连接声明 `Capabilities.Resources{ListChanged: true}`，支持运行期免重启热开启 `AddResource` 与读取，同时保持关闭态资源列表为空及无 UI 交互式 CLI 零能力泄露；
  - `internal/automation/mcp_panel_test.go`：
    - 验证 Antigravity `aux_pane` 元数据、`visibility: ["model","app"]`、精简 `panel_open` 响应、`thread_required` 带 `err.desktop_panel.thread_required`；
    - 验证无 UI 握手（模拟交互式 `agy` CLI）时 `tools/list`、`resources/list` 与 `InitializeResult.Instructions` 均零面板内容；
    - 验证真实新版协议 `server/discover`（携带 `MetaKeyProtocolVersion` + `MetaKeyClientCapabilities`，分别覆盖有/无 UI 扩展）与同连接回落 `initialize` 后的工具/资源读取；
    - 验证即便握手带 `elicitation`，仍因 `AllowApprovalForms=false` 隐藏 `panel_review` 且 `host.review_available == false`；
    - 验证 `workers_send` 仅首次接纳在 `content[0].text` 的 `next_step` 附一次 `panel_open({})` 引导（二次派发、手动先开与失败均不附，结构化响应与收据无变更）；
  - `internal/app/automation_panel_windows_test.go`：复用真实 stdio 框架补充 Antigravity 调用身份 + `antigravity.google/conversation_id` + Codex 目标接纳 + 首次提示 + `panel_open` + `panel_read` 端到端串联测试；
  - `internal/workers/codex_adapter_test.go`、`service_panel_test.go` & `service_reconcile_test.go`：验证 Codex `VisibleDelta`、隔离 `reasoning`/命令输出 delta、`item/started` 发 `ToolStatus: "running"` 并清预览、`item/completed` 结构化 `ToolStatus`/`ExitCode` 且摘要不重复拼 `exit N`、非面板 Codex 与非面板 Claude（旁白与终答不同 ID 同正文）回归、已验证组合矩阵仅放行 `(codex, antigravity)` 与 `(antigravity, codex)`、终答 `answer_item_ids` 覆盖显式 `final_answer` / 空 `phase` / `partial_answer` / 中断部分输出 / 显式旁白与终答同文 / 重启恢复 / 对账恢复空 `phase` 以及独立触发器 `trg_delete_panel_answer_items` 删除级联清理；
  - `internal/workers/service_panel_interactions_test.go`、`internal/app/automation_panel_view_test.go` & `internal/app/workers_api_test.go`：验证 `supportsPanelApproval == false` 时审批项零延迟直弹浮窗、普通非秘密提问仍保 6 秒去重，面板审批 `workdir`/`read_paths`/`write_paths`/`network_requested` 完整投影（有分列路径时省略重复 `paths`）与 18 KiB 超限截断提示，以及 Web 人工交互接口返回完整未截断审批详情；
  - `internal/harnesses/desktop_panel_test.go` & `internal/app/harnesses_api_test.go`：验证 Codex 与 Antigravity 面板开关、`desktop_panel_review_supported` 区分、非支持宿主拒绝及公共 `harnesses_list/get` 零泄漏；
  - `web/panel/panel_bundle_test.go`：验证 `DesktopPanelHTML("antigravity")` 打包与 Node 启动校验。
- **前端与浏览器**：
  - `tests/desktop-panel-state.test.mjs`：验证 `final_answer`、`reasoning` 与 `answer_item_ids` 历史过滤 + 实时转终态撤销 + 无误报 `hasGap`；
  - `tests/workers-turn-logs.test.mjs`（或并入 `workers-turn-detail.test.mjs`）：验证普通 Web 日志仅对 Codex 轮次渲染结构化 `tool_status`/`exit_code`，且 ACP 非零退出码轮次不重复显示退出码；
  - `tests/workers-interactions.test.mjs`（或既有交互渲染测试）：验证 Web 审批卡片完整渲染工作目录、分列读写路径与网络授权；
  - `tests/web-dev-harnesses.test.mjs`：验证 Antigravity 开关与无表单审批提示词条（中英切换零 `{host}` 残留）；
  - `tests/workers-desktop-panel-browser.mjs`：补充 `hostContext.styles.variables` 白名单应用/换肤旧变量清理/纯语言更新保留色板、`--font-mono`、审批完整字段渲染、提问校验与已显示 `thread_required` 错误在语言切换时的原位重译，以及 Codex 实时流到终态移除重复候选终答行。

### 本机 Windows 真实桌面验收清单（用户验收 / AP6）

1. **开关与接入**：在 Web「设置 → 编程智能体 → Antigravity」开启“在 Antigravity 显示协作面板”，核对提示说明准确提及审批走 Asterhand 浮窗/Web；无需新建插件目录，核验 `asterhand-mcp.exe` 真实握手（含 `server/discover` 与开关热同步或刷新后生效），右侧 `Plugins → Asterhand` 可见。
2. **首次派发自动弹出与主题融合**：在 Antigravity 新对话中请主控委派一个 Codex CLI 只读审查任务，确认首次派发后主控调用 `panel_open({})` 自动弹出右侧 `Asterhand` 侧栏、无内联卡片、配色贴合当前 Antigravity 明暗主题（切换主题即时更新）；实时可见 Codex 流式预览、阶段说明、工具运行状态/退出码（无重复）、Markdown/表格终答及工作树快照，且不出现思维链或重复终答。
3. **跨对话隔离与并发不阻塞**：同仓库开两个 Antigravity 对话先后复用同一 Codex Worker，核对各自侧栏仅见本对话轮次；主控 `workers_wait` 期间侧栏持续刷新不阻塞；第二轮派发不重复提示或弹新标签、不抢焦点；关闭侧栏后可从 `Plugins → Asterhand` 恢复历史。
4. **交互、提问与审批边界**：实测侧栏底栏同轮插话（`steer`）、停止轮次、中文 IME 追问；实测 Codex 业务提问直接在侧栏作答提交与中英切换校验重译；使用 **`workspace_write + ask_human`** 触发 Codex 权限审批（命令/改文件/扩展权限），核对侧栏完整展示工作目录、读写路径/网络请求与人工指引且 Asterhand 右下角浮窗**零延迟**弹出，在浮窗处理后侧栏同步消失。
5. **停用与 CLI 隔离**：Web 关闭 Antigravity 面板开关后，节点立即拒绝面板访问、旧侧栏在下一次读取清空界面并禁用控件，普通 MCP 与已接纳任务继续运行；核对 `Codex Desktop → AGY CLI` 原路径与交互式 `agy` CLI 零回归。
