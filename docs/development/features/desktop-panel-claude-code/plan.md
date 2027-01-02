# 桌面协作面板新增 Claude Code CLI 协作者支持计划

## 基本信息

- **功能名称**：`desktop-panel-claude-code`（在 Codex Desktop 与 Antigravity App 共享桌面协作侧栏中新增第三个受支持的目标协作者：Claude Code CLI）
- **目标与用户价值**：遵循现有双侧正交能力交集架构（[能力交集解耦计划](../desktop-panel-capability-matrix/plan.md)），补齐受管 Claude Code CLI 适配器的桌面侧栏展示与原生审批契约，一轮开发同时打通 **Codex Desktop → Claude Code CLI** 与 **Antigravity App → Claude Code CLI**（及同对话内与 AGY / Codex CLI 混用切换）。用户留在 Codex Desktop 或 Antigravity App 即可实时查看 Claude Code 的流式 Markdown 预览、阶段说明、工具起止状态与结果正文，并可直接插话（带工具边界提示）、停止、回答 `AskUserQuestion` 普通提问、续聊，以及在 Codex Desktop 内经原生表单单次审批权限请求（Antigravity App 按宿主能力自动保持侧栏完整只读详情 + 零延迟浮窗/Web 审批）。
- **状态及实施授权范围**：已完成实现、工程验证、三轮 Codex 代码审查收敛与 Windows 本机 Codex Desktop / Antigravity App 实机用户验收（已获用户确认开启 `SupportsPanelApproval: true` 并使用 `@lobehub/icons-static-svg 1.107.0` 官方 Claude 彩色图标）。
- **关联 Rxx / Cxx / 领域需求 ID**：[全局需求](../../../overview/requirements.md) `R10`、`C06`、`C08`；[桌面协作总计划](../desktop-harness-collaboration/plan.md) `DESKTOP-01` 至 `06`；[执行器需求](../../../executors/requirements.md) `EXEC-HARNESS-07`、`15`、`16`；[自动化需求](../../../automation/requirements.md) `AUTO-HARNESS-10`；[Web 需求](../../../web/requirements.md) `WEB-HARNESS-09`、`WEB-I18N-04`、`WEB-I18N-05`；[开发治理需求](../../requirements.md) `DEV-02`、`04`、`10`、`11`、`12`。
- **相关领域文档**：
  - [执行器需求](../../../executors/requirements.md) / [执行器设计](../../../executors/design.md)
  - [自动化需求](../../../automation/requirements.md) / [自动化设计](../../../automation/design.md) / [自动化覆盖清单](../../../automation/coverage.md) / [自动化使用指南](../../../automation/usage.md)
  - [Web 需求](../../../web/requirements.md) / [Web 设计](../../../web/design.md)
  - [桌面协作总计划](../desktop-harness-collaboration/plan.md) / [能力交集解耦计划](../desktop-panel-capability-matrix/plan.md) / [路线图](../../roadmap.md) / [文档导航](../../../README.md) / [测试指南](../../../../tests/README.md)
- **ADR 评估**：延续已接受的 [ADR-007 桌面协作面板与主控共用 Worker 服务](../../../automation/adr/007-desktop-harness-panels.md) 与 [ADR-008 Codex Desktop 原生表单收集单次人工审批](../../../automation/adr/008-codex-desktop-approval.md)。本次不引入新的宿主传输机制、信任边界或存储版本升级，无需新增 ADR。

---

## 范围

### 本次实现

#### 1. 目标能力声明与 2×3 能力交集扩张（`internal/workers/adapter_descriptor.go`）

- 在 `claudeAdapterDescriptor()` 中开启：
  - `SupportsPanelView: true`
  - `SupportsPanelApproval: true`
- `internal/harnesses/types.go` 中 `StaticCapabilities(HarnessClaudeCode)` 保持 `SupportsDesktopPanel: false`、`SupportsDesktopPanelReview: false`（不为 Claude Desktop 增加宿主面板支持或设置开关）。
- 现有 `workers.Service.supportsPanelView` 与 `supportsPanelApproval` 无需任何厂商白名单分支，自动形成 2×3 组合矩阵：

  | 发起宿主 App | 目标协作者 CLI | 侧栏展示 (`supportsPanelView`) | 原生表单审批 (`supportsPanelApproval`) | 审批处理路径 |
  |---|---|---|---|---|
  | Codex Desktop | Antigravity CLI (AGY) | 支持 | 支持 | Codex 原生必选表单（6s 浮窗去重）+ 浮窗/Web |
  | Codex Desktop | Codex CLI | 支持 | 支持 | Codex 原生必选表单（6s 浮窗去重）+ 浮窗/Web |
  | Codex Desktop | **Claude Code CLI** | **支持** | **支持** | **Codex 原生必选表单（6s 浮窗去重）+ 浮窗/Web** |
  | Antigravity App | Antigravity CLI (AGY) | 支持 | 不支持（宿主限制） | 侧栏只读完整详情 + 零延迟浮窗/Web |
  | Antigravity App | Codex CLI | 支持 | 不支持（宿主限制） | 侧栏只读完整详情 + 零延迟浮窗/Web |
  | Antigravity App | **Claude Code CLI** | **支持** | **不支持（宿主限制）** | **侧栏只读完整详情 + 零延迟浮窗/Web** |
  | Claude Code (Caller) | 任意目标 CLI | 不支持（非本次范围） | 不支持 | 原有 CLI/MCP/浮窗/Web 流程不变 |

#### 2. Claude 流式可见预览、多文本块唯一 `ItemID`、阶段说明区分与终答精确去重（`internal/workers/claude_adapter.go`、`claude_events.go`、`claude_protocol.go`、`service_commentary.go`）

- **单次解析 `stream_event` 并严格隔离非可见流与子代理帧**：
  - 在 `claude_protocol.go` 沉淀结构化解析函数 `parseClaudeStreamEvent(line string)`（替代 `isClaudeMessageStart` 与 `summarizeClaudeStreamStart` 的重复 `json.Unmarshal`），统一解析顶层 `parent_tool_use_id` 及 `event.type`、`event.index`、`event.message.id`、`event.content_block.{type,name}`、`event.delta.{type,text}`。
  - 若顶层 `parent_tool_use_id` 非空（子代理转发帧）：`stream_event` 仅作字节心跳（不产出 `VisibleDelta`、不改顶层消息流状态），`assistant` 与 `user` 直接忽略不进入顶层 `active.items` / 终答 / 动作日志，避免子代理内容污染主协作者展示。
  - 顶层 `stream_event`：
    - `message_start`：会话匹配时保持既有 `emitAcceptedForProc`，记录 `active.streamMsgID`（若上游未提供 `message.id` 则在轮内分配单调回退 ID），重置 `active.streamBlockItemID`。
    - `content_block_start`：保留原有进度摘要（`Generating <tool> tool input...` / `Thinking...` / `Writing response...`）；当 `content_block.type == "text"` 时，为当前 `streamMsgID` 分配单调序号 `ord := active.streamTextOrd[msgID]++`，将 `active.streamBlockItemID[ev.Index] = claudeTextItemID(msgID, ord)`（格式 `<msgID>:text:<ord>`）。
    - `content_block_delta`：仅当 `delta.type == "text_delta"` 且 `delta.text != ""` 时发射 `AdapterEvent{Kind: "delta", ItemID: itemID, VisibleDelta: delta.text, Bytes: len(line)}`；`thinking_delta`、`signature_delta`、`input_json_delta` 等其余增量只发 `{Kind: "delta", Bytes: len(line)}` 心跳，绝不透传至 `panelPreview`。
    - `content_block_stop`：清理 `active.streamBlockItemID[ev.Index]` 并保留字节心跳。
- **多文本块稳定唯一 `ItemID`（完成 [架构重构计划](../desktop-panel-architecture-refactor/plan.md) 既定前置项）**：
  - 实测 Claude Code `2.1.358` 对同一条 API 消息会按内容块逐块发送多条 `type:"assistant"` 帧且共用同一个 `message.id`。
  - `handleAssistant` 对 `msg.Content` 中每个 `b.Type == "text"` 块均先递增 `ord := active.assistantTextOrd[msgID]++`（包含纯空白块，保证与 `stream_event` 的块序严格同步），跳过空白文本后以 `claudeTextItemID(msgID, ord)` 作为 `NativeItem.ItemID` 与 `AdapterEvent.ItemID`（缺失 `msg.ID` 时若本消息存在对应 `streamMsgID` 复用之，否则回退 `"clmsg_" + model.ID()[:8]`）。
- **工具前阶段说明与终答/中断部分输出的严格隔离**：
  - 在 `claudeActiveTurn` 维护 `trailingTextIndices []int`（记录自最近一次 `tool_use` 之后追加到 `active.items` 的非空 `text` 项下标）。
  - **关键修正（避免工具前说明被误选为部分输出或兜底终答）**：当 `handleAssistant` 收到 `tool_use` 块时，先将 `active.trailingTextIndices` 指向的所有 `active.items[idx]` 的 `Phase` 显式升级为 `"commentary"`，再清空 `active.trailingTextIndices = nil`。由此：
    - 工具执行期间中断/取消（无工具后新文本）时，`selectFinalAnswerWithItems` 跳过全部 `Phase == "commentary"` 项，工具前阶段说明保留在日志原位，不被误搬至「部分输出」区域；
    - 成功但 `resultText` 为空且工具后无新文本时，兜底分支同样不会误将工具前说明当作正式终答；
    - 工具前说明与工具后终答或部分输出碰巧同文时，两者按独立 `ItemID` 与 `Phase` 互不干扰。
- **成功终答 `ItemID` 对齐与非成功多块中断语义**：
  - `handleResult` 正常成功且 `txt := strings.TrimSpace(resultText)` 非空时，基于 `active.trailingTextIndices` 指向的工具后候选文本项做对齐：
    1. **单块匹配（最常见路径）**：若尾部非空且末项 `active.items[last].Text == txt`，`finalItem` 直接复用该条 `ItemID`（`Phase: "final_answer"`）追加至 `active.items`（经 `final_answer.go` `dedupeItems` 原位升级为权威终答），并发射 `AdapterEvent{Kind: "item", ItemID: finalItem.ItemID, Phase: "final_answer", ...}`；
    2. **多块 `\n\n` 拼接匹配**：若尾部项数 `> 1` 且这些尾部项以 `"\n\n"` 拼接严格等于 `txt`，将对应 `active.items[idx].Phase` 均更新为 `"final_answer"`（保持 `selectFinalAnswerWithItems` 拼接结果与 `txt` 逐字节一致并返回全部 `answer_item_ids`），并对末项发射 `Phase: "final_answer"` 事件；
    3. **回退路径**（例如无前置 `assistant(text)` 直接返回 `result`，或 `resultText` 与尾部文本不同）：保留 `active.turnID + "_final"`。
  - `service_commentary.go` 的 `archiveTurnCommentaries` 在 `rt.panelLinked && len(answerItemIDs) > 0` 时改为从尾部循环移除命中 `answerItemIDs` 的项（替代仅检查最后 1 条的 `if`），确保单块与多块终答均不残留重复旁白，同时保留工具前同文阶段说明与非面板轮次既有行为。
  - **非成功/中断多块正文规则**：保持共享 `final_answer.go` 的 `selectFinalAnswerWithItems` 语义不变（不为 Claude 修改其他适配器共用的选择逻辑）——中断时选出最后一条工具后 `Phase: "partial_answer"` 文本作为 `partialOutput` 并将其 `ItemID` 持久化至 `turn_panel_answer_items` 供侧栏去重；若中断前在工具后连续输出了多个文本块，最后一块作为「部分输出」展示，更早的文本块仍保留在轮次日志中不丢失且不重复。
- **第三方 MCP 工具动作归类**：
  - `summarizeClaudeToolUse` 在保留 `ClaudeReadOnlyMCPToolName`（`"command"`）的前提下，对其他 `strings.HasPrefix(name, "mcp__")` 工具返回 `Kind: "mcp"`（摘要展示易读的 `MCP: <server>/<tool>`，无法按 `__` 拆出两段时保留原名），并补充 `NotebookEdit` 的 `notebook_path` 路径提取，使侧栏动作分组与运行中活动提示（`Calling MCP tool` / 正在调用 MCP 工具）与 Codex 对齐。

#### 3. 共享面板候选预览的横向滚动交接修复与插话提示透传（`web/panel/desktop-panel-state.mjs`、`desktop-panel-turn.mjs`、`desktop-panel-input.mjs`、`internal/app/automation_panel.go`、`internal/i18n/locales/*.json`）

- **候选文本横向滚动交接保活与多块序位守卫（修复中间轮询丢失滚动位置及多块同前缀误移交）**：
  - 根因：Claude（及 Codex 空 `phase` 场景）在 `assistant(text)` 发出候选 `commentary` 与服务端完成 `CaptureVCSSnapshot` 提交终态之间，若面板发生一次刷新，原先 `runPanelTurnRefresh` 会立即将 `discardHandoff = true` 并丢弃 `pendingHandoff`，且 `createTurnStreamState.isPreviewConfirmed` 不会在 `syncAnswerItemIDs` 后把入选终答 ID 从旁白判定中排除；此外，多块拼接终答若前后两块存在相同前缀（如结构相同的对比表格），仅靠 `text.startsWith(handoff.raw)` 会把后段预览的 `scrollLeft` 误移交到首段表格。
  - 最小修复：
    - 在 `desktop-panel-state.mjs` 的 `createTurnStreamState` 保留 `answerItemOrder`（与 `answerItemIDs` 同步维护入选终答的顺序），新增只读判断 `isConfirmedNonAnswerCommentary(id)`（当 `(comments.has(id) || summaryItemIDs.has(id)) && !answerItemIDs.has(id)` 为真时返回 `true`）与 `isLaterMultiBlockAnswer(id)`（当 `answerItemOrder.length > 1 && answerItemOrder.indexOf(id) > 0` 为真时返回 `true`），保留 `isPreviewConfirmed(turnState, previewID)` 原有运行中预览抑制语义不变；
    - 在 `desktop-panel-turn.mjs` 中，运行态轮询因候选旁白清空预览时，**不提前传入 `discardHandoff = true`**，由 `panelLiveView` 保留最近一条带滚动项的 `pendingHandoff`（若后续开启新非空预览段则自然覆盖清空）；待终态 `applyDetailFrame` 调用 `logs.syncAnswerItemIDs(turn.answer_item_ids)` 并进入 `createAnswerScrollHandoff.onLoaded` 后，按两重显式守卫裁决：
      - 若 `cand.id && (logs.isConfirmedNonAnswerCommentary(cand.id) || logs.isLaterMultiBlockAnswer(cand.id))`：直接放弃此次移交（`handoff = null`）——真正工具前旁白即使与终答同文仍严格丢弃，多块拼接终答中索引 `> 0` 的后段预览即使与首段前缀相同也绝不误套用到首段表格；
      - 其余情形（单块终答、多块首块 `index === 0` 或从未进过旁白的 ACP/Codex 显式终答）：沿用既有 `applyScrollHandoff` 内容前缀校验移交宽表与代码块横向滚动位置。
- **侧栏 `tool_boundary` 插话生效提示及运行期原位重译**：
  - `internal/app/automation_panel.go` 的 `panelReceipt` 从既有 `operations.Receipt.Result`（公共 `workers_steer` 已在 `Outcome.Summary` 写入 `delivery_mode`）读取可选 `delivery_mode` 字段并在非空时透传到面板内部响应（公共操作与 Schema 零变化）。
  - `web/panel/desktop-panel-state.mjs` 扩展 `createActionReconciler.finish` 的 JSDoc 入参类型声明可选 `delivery_mode?: string`，在 `action === "steer" && result?.delivery_mode === "tool_boundary"` 时返回专用本地化键 `web.desktop_panel.submitted_tool_boundary`（中：「已排队，将在下个工具边界生效；若本轮已进入终答，请核对结果后再追问」 / 英：「Queued for the next tool boundary; if this turn is already finishing, check the answer and follow up」），并同步双语词表与 `web/sharedweb/i18n-catalog.mjs`。
  - `web/panel/desktop-panel-input.mjs` 在 `createPanelInput` 中为提示条保留当前本地化键（`messageKey`），由 `panelActions` 完成/拒绝回报走 `setMessageKey(key)`，在 `render()` 时若 `!actions.locked && activeMessageKey` 原位重新调用 `t(activeMessageKey)`，并在清空、直接写入纯文本消息（如错误/复制提示）或切换任务/轮次时同步清除旧键，保证运行期中英切换即时原位重译且不误覆盖其他消息。

#### 4. Claude 审批详情归一化与原生表单支持（`internal/workers/claude_control.go`、`claude_interactions.go`）

- 实测 Claude `2.1.358` 的 `control_request(subtype="can_use_tool")` 外层携带 `tool_name`、`display_name`、`description`、`decision_reason`、`blocked_path`、`tool_use_id` 与 `input`。
- `claude_control.go` 提取上述外层元数据（结构体 `claudeCanUseToolMeta`）传入 `parseClaudeInteractionRequestWithMeta(meta, input)`（保留 `parseClaudeInteractionRequest(toolName, input)` 薄入口兼容既有单测）。
- `claude_interactions.go` 规范化填充 `InteractionRequest` 审查字段（供 `panel_review` 原生表单、侧栏只读审批卡、浮窗与 Web 人工审批统一消费，不改动公开 `InteractionView` Schema）：
  - 提取 `input` 中的 `file_path`、`path`、`notebook_path` 与外层 `meta.BlockedPath`（去重）：
    - 写/编辑类工具（`Edit`、`Write`、`MultiEdit`、`NotebookEdit`）：写入 `WritePaths` 与 `Paths`；若 `WritePaths` 为空则标记 `ScopeIncomplete: true`（提升为 `high` 风险并禁用会话免审，对齐 Codex `fileChange` 契约）；
    - 读/搜索类工具（`Read`、`Glob`、`Grep`）：写入 `ReadPaths` 与 `Paths`；
    - `Bash`：保留 `Command`，若存在 `meta.BlockedPath` 一并加入 `Paths` 供风险与范围展示；
  - 网络目标（`WebFetch`、`WebSearch` 或 `input.url` 非空）：设置 `NetworkRequested: true`，对非空 `url` 经标准库 `net/url` 解析并规范化为 `scheme://host/path`（剥离 userinfo、query 与 fragment）写入 `NetworkTarget`；
  - **审批原因优先级（优先保留原生 `decision_reason`）**：`Reason` 优先取 `meta.DecisionReason`；当 `meta.DecisionReason` 与 `fields.Description` 同时非空且不同时，合并展示为 `<decision_reason> — <description>`（否则按 `firstNonEmpty(meta.DecisionReason, fields.Description, meta.Description)` 选取），保证用户既能看到 Claude 发起审批的真实原因，也不丢失 Bash 工具的用途说明。
- `buildClaudeInteractionReply` 既有 `DecisionAllowOnce`（`behavior: "allow"` + `updatedInput`）与 `DecisionDeny`（`behavior: "deny", interrupt: false`）经实测均已满足 `DecidePanelApproval` 单次决策与非中断继续契约，保持不变。

#### 5. 含插话轮次的保守常驻进程回收（`internal/workers/claude_adapter.go`、`claude_events.go`）

- 实测确认：终答生成阶段写入 `steer`（`type:"user"`）时，Claude 结束本轮发出 `result #1`（`queued_turn_count: 0`）后约 5ms 会在同进程自发跑出未登记的 `result #2`；且 `stream-json` 协议不提供某条 `user` 帧已被特定 `tool_result` 消费的因果凭据，stdout 读协程与 stdin 写协程各自独立，不能用「收到 `tool_result`」推断 `steer` 已被消费。
- **零竞态保守方案**（利用既有 `ndjsonRPCTransport.writeJSONGuarded` 与 `service_execution.go` 标准回收链）：
  - 在 `claudeActiveTurn` 新增 `steerInFlight int` 与 `steered bool`（均受 `s.mu` 保护）。
  - `SteerTurn(ctx, handle, nativeTurnID, text)` 改为走 `sess.writeJSONCtxWithGuard(ctx, payload, 0, beforeWrite)`（持有 `tr.writeMu`）：
    - 在 `beforeWrite` 回调内加 `sess.mu` 复核 `sess.closed || sess.proc == nil || sess.transport != tr || sess.active == nil || (nativeTurnID != "" && sess.active.turnID != nativeTurnID)`，失配直接拒绝写入（保持既有错误语义）；通过则绑定 `target = sess.active` 并 `target.steerInFlight++`；
    - 写帧返回后在 `sess.mu` 下对原 `target` 执行 `target.steerInFlight--`，且仅当 `err == nil` 时置 `target.steered = true`（写入失败自动回滚，不影响其他并发或已成功的插话）。
  - 在 `handleResult` 取得 `active` 并清空 `s.active` 的同一把 `s.mu` 临界区内读取 `localClose := active.steered || active.steerInFlight > 0`（对任意成功或正在写入过 `steer` 的轮次一律保守回收，不再在 `tool_result` 清标）。
  - 将 `LocalClose: localClose` 透传到 `TurnOutcome`（保留 `context_delivery`、`revocation`、`stopErr` 既有优先级不变）：`service_execution.go` 自动调用 `adapter.ForceKill(handle)` 并按实例摘除常驻句柄（`evictResidentByHandle`），本轮仍正常提交 `TurnCompleted`，下一轮 `workers_send` 自动经 `--resume <sessionID>` 拉起干净进程，彻底杜绝未跟踪第二轮串台。未触发 `steer` 的常规轮次保持常驻复用零开销。

#### 6. 共享侧栏 Claude 品牌图标（`web/panel/desktop-panel.html`）

- 沿用 [桌面协作面板前端交互体验优化计划](../desktop-panel-ux-polish/plan.md#协作者应用图标) 同一来源与许可规范，从 [@lobehub/icons-static-svg 1.107.0](https://registry.npmjs.org/@lobehub/icons-static-svg/-/icons-static-svg-1.107.0.tgz)（MIT 许可）引入官方 Claude 彩色图形：

  | 包内文件 | SHA-256 |
  |---|---|
  | `icons/claude-color.svg` | `a3101f3047a119aa11825ad9369510f0c472428c8c52d420e31bc62db44a8364` |

- 在 `web/panel/desktop-panel.html` 更新内嵌 MIT 注释头为 `(Codex, Antigravity, and Claude)`，新增 `<svg data-harness="claude-code" viewBox="0 0 24 24" width="20" height="20" aria-hidden="true" hidden>` 与验证过的单 `<path fill="#D97757" fill-rule="nonzero"/>`（去除 `<title>` 与内联 `style`，严格满足 [panel_codex.go](../../../../web/panel/panel_codex.go#L35-L38) 模板安全边界）。
- `desktop-panel-app.mjs` 的 `renderBrand` 与 `desktop-panel-state.mjs` 的 `HARNESS_DISPLAY_NAMES` 已完整支持 `claude-code`，无需修改品牌切换 JS 逻辑。

### 明确非目标

- 不为 **Claude Desktop** 新增宿主侧栏支持（不修改 `HarnessClaudeCode` 的 `SupportsDesktopPanel` / `SupportsDesktopPanelReview`，不添加 Claude Desktop Web 设置开关或 `panelHostProfile`）。
- 不修改 DeepSeek Harness 的面板能力声明。
- 不修改 SQLite `DBSchemaVersion`、公共 `Turn`/`Worker`/`InteractionView`/`Capabilities` 的 JSON Schema、公开 CLI/MCP 操作清单或公共 `workers_*` 行为；不为测试目的扩大 Claude Worker 启动参数中已开放的 `--tools` 范围（`NotebookEdit`/`WebFetch`/`WebSearch` 归一化使用协议夹具测试）。
- 不处理与本次需求无关的存量问题；不为硬件故障、OS 异常崩溃、外部异常进程抢占文件、用户刻意毫秒级抢点或假想的模型输出污点增加无依据的正则穷举兜底。

### 依赖和待验证假设

- **已在本机实证**（Windows + `claude.exe 2.1.358`）：已通过 8 组真实隔离会话验证 `stream_event`、按块发送的 `assistant` 帧、`can_use_tool` 外层字段、`allow`/`deny(interrupt:false)`、`AskUserQuestion`、流式 `interrupt`、工具期 `steer` 与终答期晚到 `steer`。
- **图形资源已核验**：从 npm registry 官方包 `@lobehub/icons-static-svg@1.107.0` 解包并核对 `icons/claude-color.svg` SHA-256（与既有 `codex-color.svg` 同包同版本、MIT 许可），无新增构建或运行期依赖。

### 验收用例及预期可见结果

1. **双宿主 2×3 能力交集与非目标隔离**：
   - `Codex Desktop → Claude Code CLI` 与 `Antigravity App → Claude Code CLI` 携带合法线程/对话线索时均绑定面板线程、首轮触发 `OpenPanel`（后续轮次不重复打开）并持久化 `turn_panel_answer_items`；
   - 同对话内混用 AGY、Codex、Claude Code 三个协作者时，`PanelWorkers(thread)` 同时列出三者，切换时顶部仅显示一个可见图标且图标与名称同步更新（未知目标或空列表回落通用图标）；
   - `Claude Code` 作为发起方时仍不绑定面板、不暴露面板开关与 `panel_*` 工具。
2. **流式预览、思维链隔离、多文本块、阶段说明与终答去重**：
   - 覆盖同消息多块、空白块、非连续块索引、无 `stream_event` 回退、子代理 `parent_tool_use_id != ""` 交错与错误 `session_id` 帧丢弃；
   - `text_delta` 实时推送 `VisibleDelta` 并驱动 `preview_incremental` 增量流式 Markdown 展示；`thinking_delta`、`input_json_delta` 与子代理帧绝不进入预览或终答；
   - 覆盖「阶段说明 → 工具 → 停止（无工具后文本）」「阶段说明 → 工具 → 空 `result`」「阶段说明 → 工具 → 两个文本块 → 中断」「工具前说明与终答/部分输出同文」与「多块 `\n\n` 成功终答」五类边界，验证实时查看与关闭重开均无重复展示且阶段说明留在日志原位；
   - 覆盖预览横向滚动交接：候选终答在终态前经中间轮询进入旁白仍正确恢复宽表/代码块 `scrollLeft`；真正工具前旁白即使与终答同文仍严格丢弃不误移交；多块终答（含两块表格完全相同或共享相同前缀的场景）后段预览 `index > 0` 显式丢弃移交，绝不误落到首段表格。
3. **审批详情、提问与双宿主差异化审批**：
   - 覆盖同时存在 `description`、`decision_reason`、`blocked_path` 的 `Bash` 请求，以及 `Edit`/`Write`/`NotebookEdit`（含缺路径 `scope_incomplete` 禁会话免审）、`Read`/`Glob`/`Grep`、`WebFetch`/`WebSearch` 协议夹具；
   - `Codex Desktop → Claude Code`：`can_review=true`，经 `panel_review` 展示完整表单（含「Claude Code」标题、路径/命令/原生原因）并支持 `allow_once`/`deny`，面板可见期间享有 6 秒浮窗去重；
   - `Antigravity App → Claude Code`：`can_review=false`，侧栏只读完整展示审批详情与人工指引，**零延迟**立即弹出 Asterhand 浮窗与 Web 队列；
   - `AskUserQuestion` 普通单题/多题/自由输入在双端侧栏均可直接回答提交并保留 6 秒浮窗去重。
4. **插话生命周期与保守常驻回收**：
   - 覆盖写入与 `tool_result` 交错、写前拒绝/写失败回滚、连续插话、写入在途遇终态、`ForceKill` 实际调用与常驻实例摘除、下一轮 `--resume` 恢复、以及上下文未确认与停止失败分支优先级保持；
   - 侧栏提交 Claude 插话后收到 `delivery_mode="tool_boundary"` 并展示本地化工具边界提示，运行期切换中英文后原位重新翻译且不覆盖其他提示（零硬编码）。
5. **模板安全与真机验收**：
   - `web/panel/panel_bundle_test.go` 校验 Codex 解码后 `body_html` 与 Antigravity 直接页面均含 `data-harness="claude-code"` 图标且通过模板安全正则与启动检查；浏览器测试 `checkPanelBrand` 同步覆盖 `claude-code`；
   - 最终由用户在 Windows 本机真实 Antigravity App 与 Codex Desktop 中验收实机表现。

---

## 实施与文档同步

### 实施步骤

1. **计划评审收敛**：完成第 2 轮（及必要后续轮次）Codex Reviewer 计划复审，直至无分歧。
2. **权威领域文档先行同步**：同步更新下表所列全部领域权威文档与覆盖清单，锁定能力矩阵与协议契约。
3. **后端实现与单测**：
   - 修改 `internal/workers/adapter_descriptor.go`、`claude_adapter.go`、`claude_transport.go`、`claude_events.go`、`claude_protocol.go`、`claude_control.go`、`claude_interactions.go`、`service_commentary.go`、`internal/app/automation_panel.go`；
   - 更新 `internal/workers/service_panel_test.go`（能力矩阵断言）与 `service_panel_interactions_test.go`（审批能力与双宿主浮窗延迟）；
   - 新增独立测试文件 `internal/workers/claude_panel_test.go`，系统覆盖 Claude 流式事件（多块/空白块/非连续索引/无流式/子代理/错会话）、阶段说明与终答/中断部分输出五类边界、审批详情归一化（`decision_reason`+`description`+`blocked_path`、缺路径 `scope_incomplete`、读写与网络协议夹具）、以及插话并发同步点与保守 `ForceKill` / `--resume` 恢复（含上下文未确认与停止失败分支）及同线程三目标混用；
   - 更新 `internal/app/automation_panel_windows_test.go`（Codex/Antigravity × Claude Code 串联、首次打开不重开、`delivery_mode="tool_boundary"` 透传及 Claude 发起方零面板暴露）与 `internal/app/automation_panel_approval_windows_test.go`（Codex 原生表单审批 Claude Code 与 Antigravity 零延迟浮窗对照）。
4. **前端图标、滚动交接修复、双语词条与测试**：
   - 修改 `web/panel/desktop-panel.html`（加入 LobeHub Claude SVG 图标及许可注记）、`web/panel/desktop-panel-state.mjs`、`web/panel/desktop-panel-turn.mjs`、`web/panel/desktop-panel-input.mjs`、`internal/i18n/locales/zh-CN.json`、`internal/i18n/locales/en-US.json` 并运行 `node ./scripts/sync-i18n.mjs` 同步 `web/sharedweb/i18n-catalog.mjs` 与 `internal/quickinput/assets/i18n-catalog.mjs`；
   - 更新 `web/panel/panel_bundle_test.go`（Codex 解码 `body_html` 与 Antigravity 正文均检查 `data-harness="claude-code"`）、`tests/desktop-panel-preview-sync.test.mjs`（新增候选终答中间旁白轮询保活滚动交接及多块同前缀表格不误移交用例，保留真正旁白丢弃断言）、`tests/desktop-panel-state.test.mjs`（`delivery_mode="tool_boundary"` 提示键、`isConfirmedNonAnswerCommentary`、`isLaterMultiBlockAnswer` 及 `createPanelInput` 完成后运行期切换语言原位重译 DOM 断言）及 `tests/desktop-panel-ux-browser.mjs`（在既有 `checkPanelBrand` 覆盖 `claude-code`，不改动 `workers-desktop-panel-browser.mjs`）。
5. **全套自动化验证**：运行全部 Go 测试（含 `internal/archcheck`）、Node 测试、`npm run typecheck`、`verify-frontend-assets.mjs`、`check-i18n.ps1` 及具备条件时的 `TestDesktopPanelBrowser`。
6. **Codex Code Review 闭环**：交付同一 Codex Reviewer 审计增量代码，按既定中止条件完成修复与复审，最终核对文档链接无死链、状态准确，向用户汇报待验收（不提交）。

### 必须更新的领域文档及实质内容

| 文档 | 实质更新内容 |
|---|---|
| [docs/executors/requirements.md](../../../executors/requirements.md) | 更新 `EXEC-HARNESS-15`、`16`：目标协作者由 AGY 与 Codex CLI 扩展为 AGY、Codex CLI 与 Claude Code CLI（形成 2×3 能力交集，Codex Desktop 支持原生表单审批三者，Antigravity 均保持浮窗/Web；Claude Desktop 仍不作为面板宿主） |
| [docs/executors/design.md](../../../executors/design.md) | 更新「桌面线程的轮次查询」与「Claude Code 会话」：说明 `claudeAdapterDescriptor()` 开启 `SupportsPanelView`/`SupportsPanelApproval`、Claude `stream_event` `text_delta` 可见预览与非可见流/子代理隔离、`<msgID>:text:<ord>` 多文本块唯一 ID、遇到 `tool_use` 将前序文本升级为 `commentary`、尾部文本与 `result` 的 `ItemID` 对齐去重、`can_use_tool` 审批详情归一化（优先 `decision_reason`）、`mcp__*` 分类及含 `steer` 轮次的保守 `LocalClose` 常驻回收边界 |
| [docs/automation/requirements.md](../../../automation/requirements.md) | 更新 `AUTO-HARNESS-10`：将受支持目标协作者范围扩展为 AGY、Codex CLI 与 Claude Code CLI（含 Codex Desktop 原生表单单次审批与 Antigravity 人工浮窗/Web 差异） |
| [docs/automation/design.md](../../../automation/design.md) | 在桌面协作面板能力交集说明中同步受支持目标 CLI 列表、`panel_review` 适用范围，以及内部 `panelReceipt` 透传 `delivery_mode` |
| [docs/automation/coverage.md](../../../automation/coverage.md) | 更新桌面面板只读/控制与人工审批覆盖条目，纳入 Claude Code CLI 目标并维持公开 CLI/MCP 等价操作不变 |
| [docs/automation/usage.md](../../../automation/usage.md) | 更新桌面协作侧栏与原生审批使用说明，覆盖 Codex Desktop / Antigravity App 调用 Claude Code CLI 的支持范围与工具边界插话行为 |
| [docs/web/requirements.md](../../../web/requirements.md) & [docs/web/design.md](../../../web/design.md) | 更新 `WEB-HARNESS-09` 及桌面协作面板章节：纳入 Claude Code CLI 协作者、`@lobehub/icons-static-svg 1.107.0` `icons/claude-color.svg` SHA-256 记录、候选终答横向滚动交接保活规则及 `tool_boundary` 插话反馈提示 |
| [docs/development/features/desktop-harness-collaboration/plan.md](../desktop-harness-collaboration/plan.md)、[docs/development/roadmap.md](../../roadmap.md)、[docs/README.md](../../../README.md) & [tests/README.md](../../../../tests/README.md) | 同步阶段进展、功能入口与测试说明 |

### 契约、配置、安装、测试和用户说明变化

- 无配置文件、安装器、SQLite Schema 版本、公开 CLI/MCP 操作或公共 JSON Schema 变化。
- 仅在受管桌面面板内部收据 `panelReceipt` 增加可选 `delivery_mode` 字符串透传，并在双语词表新增 `web.desktop_panel.submitted_tool_boundary` 键（经 `sync-i18n.mjs` 同步并由 `check-i18n.ps1` 验证）。
- 依据 [自动化覆盖清单](../../../automation/coverage.md)，本功能扩充既有受管桌面内部视图的目标协作者集合，不新增独立 UI 业务操作；所有任务控制与观测仍与既有 `workers_*` CLI/MCP 公共操作保持等价。

---

## 规模与拆分评估

- **拟改动既有文件当前与预计物理行数**（全部手写生产文件均低于 800 行提醒线）：
  - `internal/workers/adapter_descriptor.go`（222 → 224 行）
  - `internal/workers/claude_adapter.go`（405 → 440 行）
  - `internal/workers/claude_transport.go`（43 → 55 行）
  - `internal/workers/claude_events.go`（326 → 512 行）
  - `internal/workers/claude_protocol.go`（262 → 308 行）
  - `internal/workers/claude_control.go`（190 → 212 行）
  - `internal/workers/claude_interactions.go`（143 → 194 行）
  - `internal/workers/service_commentary.go`（112 → 116 行）
  - `internal/app/automation_panel.go`（173 → 178 行）
  - `web/panel/desktop-panel.html`（198 → 201 行）
  - `web/panel/desktop-panel-markdown.mjs`（254 → 257 行）
  - `web/panel/desktop-panel-state.mjs`（590 → 619 行）
  - `web/panel/desktop-panel-turn.mjs`（661 → 665 行）
  - `web/panel/desktop-panel-input.mjs`（559 → 584 行）
  - `internal/workers/service_panel_interactions_test.go`（200 → 208 行）
  - `internal/app/automation_panel_windows_test.go`（682 → 836 行，触及 800 行提醒线、低于 1000 行软上限；新增的双宿主 Claude Code 串联与调用方隔离用例与本文件 Codex/Antigravity stdio MCP 面板测试共享夹具与职责边界，内聚无需拆分）
  - `internal/app/automation_panel_approval_windows_test.go`（315 → 509 行）
  - `web/panel/panel_bundle_test.go`（356 → 359 行）
  - `tests/desktop-panel-state.test.mjs`（563 → 698 行）
  - `tests/desktop-panel-ux-browser.mjs`（595 → 601 行）
  - `tests/desktop-panel-preview-sync.test.mjs`（778 → 869 行，触及 800 行提醒线、低于 1000 行软上限；新增的两组候选终答与多块同前缀滚动交接用例已独立拆为单独 `test(...)` 回调，与本文件既有「preview-to-answer scroll handoff」主题内聚，无需拆文件）
- **避免超限策略与既有超限函数例外说明**：
  - `internal/workers/service_panel_test.go` 当前为 807 行（800–1000 行提醒区间），其中既有 `TestPanelCapabilityMatrixAnswerItemIDsAndCleanupTrigger`（514–677 行，164 物理行）已超过 100 行单函数软上限；本次仅将其中既有能力矩阵表里 `codex -> claude-code` 与 `antigravity -> claude-code` 两组条目从 `disallowed` 移至 `allowed`（净增 0 行），保留原端到端夹具与 SQLite 级联触发器验证的完整内聚性，不扩大该函数体量；新增的同线程三协作者混用（AGY + Codex + Claude Code）测试放在独立新文件 `internal/workers/claude_panel_test.go` 中。
  - 既有前端面板模块中有 4 个闭合状态/视图工厂函数本身已超过 100 行软上限，本次仅在其既有职责内做最小增量改动，机械拆出会破坏闭包内聚并扩大 diff 范围，故予保留：
    - `web/panel/desktop-panel-state.mjs` `createTurnStreamState`（153 行，增补 `answerItemOrder`、`isConfirmedNonAnswerCommentary`、`isLaterMultiBlockAnswer`）
    - `web/panel/desktop-panel-input.mjs` `createPanelInput`（135 行，增补 `activeMessageKey` 原位重译与无变更零写 DOM 守卫）
    - `web/panel/desktop-panel-turn.mjs` `panelEvents`（102 行，仅透传 2 个只读查询方法）与 `createPanelTurn`（113 行，仅更新 `createAnswerScrollHandoff` 裁决谓词）
  - 本次全部新增与修改的 Go 生产函数、全部新增的 Go 测试函数（含独立新文件 `internal/workers/claude_panel_test.go`，763 行）及新增的 JS 测试回调均控制在 100 物理行以内，不触发 1000 行超限文件拆分确认。
  - 词表 JSON 与自动生成的 `i18n-catalog.mjs` 按代码风格规范排除。

---

## 验证与维护

### 仓库测试入口与复现命令

```powershell
go test -count=1 ./internal/workers ./internal/app ./internal/automation/... ./internal/harnesses ./internal/archcheck ./web/panel
$nodeTests = @(Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File | Where-Object { $_.Name -match '^(desktop-panel|workers-|worker-interaction|web-dev-harnesses)' } | Sort-Object Name | ForEach-Object { $_.FullName })
node --test @nodeTests
npm run typecheck
node ./scripts/verify-frontend-assets.mjs
pwsh -NoProfile -File ./scripts/check-i18n.ps1
```

若本机配置了 `ASTERHAND_PLAYWRIGHT_MODULE` 与 `ASTERHAND_BROWSER_EXECUTABLE`，补充运行：

```powershell
go test -count=1 -v -run '^TestDesktopPanelBrowser$' ./web/panel
```

可选本机真机 Claude CLI 集成回归（消耗模型调用）：

```powershell
$env:ASTERHAND_LIVE_CLAUDE = "1"
go test -count=1 -v -run '^TestClaudeAdapterLive$' ./internal/workers
```

### 前置环境和未覆盖平台

- 自动化工程验证在 Windows 本机执行（Go 1.27.3、Node 24.22.1）；无头浏览器验证依赖本机 Playwright 与 Edge/Chrome 可执行路径，未配置时如实记为 `skipped`；
- 真实 Codex Desktop 与 Antigravity App 宿主实机联调由用户在 Windows 本机最终验收；macOS/Linux 桌面宿主不在本次覆盖范围。

### 相关功能与领域文档链接

- [桌面 Harness 原生协作总计划](../desktop-harness-collaboration/plan.md)
- [桌面协作面板能力交集解耦计划](../desktop-panel-capability-matrix/plan.md)
- [桌面协作面板前后端架构重构计划](../desktop-panel-architecture-refactor/plan.md)
- [桌面协作面板增量实时预览同步](../desktop-panel-incremental-preview/plan.md)
- [编程协作者动作生命周期原地更新与双端统一展示](../worker-action-lifecycle-display/plan.md)
- [ADR-007 桌面协作面板与主控共用 Worker 服务](../../../automation/adr/007-desktop-harness-panels.md) / [ADR-008 Codex Desktop 原生表单收集单次人工审批](../../../automation/adr/008-codex-desktop-approval.md)

### 当前能力边界及后续工作

- Claude Code CLI 的 `tool_result` 协议不提供通用整数 `exit_code` 字段，工具失败继续以结构化 `tool_status: "failed"` 呈现且严禁泄露 `tool_result.content` 原文；
- Claude Code 的 `stream-json` 协议不提供 `user` 插话帧的消费回执，为避免终答期插话在常驻进程内自发启动未登记第二轮，对本轮成功或正在写入过 `steer` 的进程采用本轮正常完成 + 保守回收常驻并在下轮 `--resume` 恢复的策略；未插话轮次继续复用常驻进程；
- Claude Desktop 宿主侧栏支持与 DeepSeek Harness 目标面板支持保留在后续独立阶段按各自真实宿主/协议验证后推进。
