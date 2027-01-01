# 编程协作者动作生命周期原地更新与双端统一展示计划

## 基本信息

- **功能名称**：`worker-action-lifecycle-display`（编程协作者动作生命周期原地更新与双端统一展示）
- **目标与用户价值**：统一改善桌面协作侧栏（Antigravity App / Codex Desktop）与主管理界面（桌面管理中心 / 浏览器 Web「编程协作者」）中协作者执行轨迹的可读性与心智一致性：
  1. 消除同一工具调用、自动审单或人工审批/提问在时间线中分裂成 `Running` / `Completed` 多条重复记录的问题，改为在原始发起位置原地更新状态、颜色、耗时与结果摘要；
  2. 将桌面协作侧栏默认折叠分组的标题语义从误导性的「工具调用（原始日志条数）」升级为「动作（去重后的逻辑动作次数）」，与失败项数及展开行数保持严格同口径，并在运行中前置透出当前正在执行的动作；
  3. 对齐 Codex、Antigravity（AGY）、DeepSeek Harness（DSH）与 Claude Code 四家受控协作者的结构化动作生命周期字段，同时消除 Codex Guardian 重复 `guardianWarning` 噪音与 ACP 摘要状态后缀叠词；
  4. 让桌面协作侧栏与桌面管理中心 / Web 界面共用同一套纯前端动作归并模型、四家统一状态标签与红/绿/黄状态着色体系。
- **状态及实施授权范围**：已完成代码实现、权威文档同步、独立 Reviewer 审查、全套自动化验证及 Windows 本机实机验收（含 Antigravity 侧栏与桌面管理中心）。
- **关联 Rxx / Cxx / 领域需求 ID**：[全局需求](../../../overview/requirements.md) `R10`、`C02`、`C06`、`C08`；[Web 需求](../../../web/requirements.md) `WEB-HARNESS-03`、`WEB-HARNESS-05`、`WEB-HARNESS-08`、`WEB-HARNESS-09`、`WEB-I18N-04`、`WEB-I18N-05`；[执行器需求](../../../executors/requirements.md) `EXEC-HARNESS-07`；[开发治理需求](../../requirements.md) `DEV-02`、`DEV-04`、`DEV-10`、`DEV-11`、`DEV-12`。
- **相关领域文档**：
  - [Web 需求](../../../web/requirements.md)
  - [Web 设计](../../../web/design.md)
  - [执行器设计](../../../executors/design.md)
  - [桌面协作面板前端交互体验优化计划](../desktop-panel-ux-polish/plan.md)
  - [日常操作覆盖清单](../../../automation/coverage.md)
- **ADR 评估**：无新增架构决策。本次保持 SQLite `turn_logs` 纯追加存储、增量 `after_seq`/`before_seq` 分页协议、现有桌面宿主准入矩阵与公共 `workers_logs` CLI/MCP 契约不变，在既有适配器事件字段上补齐稳定 `ItemID` 与 `ToolStatus`，并在 `web/sharedweb/` 新增跨端纯视图归并模块，沿用 [ADR-007](../../../automation/adr/007-desktop-harness-panels.md) 与 [ADR-008](../../../executors/adr/008-multi-harness-broker-and-native-adapters.md)。

---

## 范围

### 本次实现

#### 1. 后端结构化动作生命周期对齐（`internal/workers`，保持 `turn_logs` 纯追加不变）

1. **Codex 自动审单生命周期化、安全目标摘要与精确去重**（`internal/workers/codex_session.go`、`internal/workers/codex_protocol.go`、`internal/workers/service_panel_activity.go`）：
   - `item/autoApprovalReview/started` 与 `item/autoApprovalReview/completed` 直接沿用 `codex_session.go` 既有轮次校验：`at.turnID == "" || at.turnID == p.TurnID`（仅在原生 `turnID` 尚未回填时放行，已知当前轮次时拒绝空 `turnId` 或错轮次通知）。
   - 解析 `action` 时严格使用安全字段白名单（严禁直接序列化补丁正文、MCP 入参、`writeStdin.stdin` 或原始对象）：
     - `command` → `compactOneLine(action.Command, 120)`（与既有 `commandExecution` 日志口径保持一致，不做易误伤的命令行正则改写）；
     - `execve` → `compactOneLine(action.Program, 120)`（不展开可能含秘密的完整参数）；
     - `applyPatch` → 仅提取文件路径列表（同 `fileChange` 最多 4 项规则）；
     - `networkAccess` → 优先提取结构化 `protocol://host[:port]`；无 `host` 时经标准库 `net/url` 仅取 `scheme://host/path`（剥离 userinfo、query 与 fragment，无正则）；
     - `mcpToolCall` → `server/toolName`；
     - `writeStdin` → 固定脱敏标签 `"stdin"`（禁止记录标准输入内容）；
     - `requestPermissions` → 固定简短类别（如 `"permissions"` / `"filesystem"` / `"network"`）。
   - `started` 处理：起止事件在 `reviewId == ""` 时一律写入空 `ItemID: ""`（严禁拼出空后缀 `"review:"`）。当 `reviewId != ""` 时：仅首次登记该具名 `reviewId`（`activeReviews[reviewId]` 尚不存在）时插入 `activeReviews` 并递增 `guardianEchoBudget`（重复 `started` 不重复递增），以 `ItemID: "review:" + reviewId`、`Kind: "approval_auto"`、`ToolStatus: "running"` 发射事件，摘要展示被审目标（缺省回退 `"Codex Guardian reviewing approval request..."`）。缺失 `reviewId` 时不增加 `guardianEchoBudget`。
   - `completed` 处理：当 `reviewId != ""` 时从 `activeReviews` 删除对应项，并将 `guardianEchoBudget` 钳制至不超过当前 `len(activeReviews)`（所有具名审单全部结束时自动清零，防止无回声完成的审单残留配额误吞后续独立警告）；`ItemID` 仅在 `reviewId != ""` 时设为 `"review:" + reviewId`（缺失时为空 `""`），以 `Kind: "approval_auto"` 发射终态事件：
     - `ToolStatus` 映射：`approved` → `"completed"`；`denied` / `timedOut` / `aborted` → `"failed"`；`inProgress` → `"running"`；
     - 摘要合并结论、`riskLevel`、`userAuthorization`、安全目标摘要、`rationale` 及耗时（`completedAtMs - startedAtMs`）。
   - `guardianWarning` 精确抑制：同时要求 `len(at.activeReviews) > 0 && at.guardianEchoBudget > 0` 且消息匹配标准自动审单裁决结果回声文案（`"Automatic approval review <approved|denied|aborted|timed out|timedout|timed_out|completed>"`）时抑制该条并递减 `at.guardianEchoBudget`；降级提示（如 `"Automatic approval review unavailable; falling back"`）、其他独立警告或无活跃具名审单时的 `guardianWarning` 均保留落盘且不消耗配额。
   - `panelPreview.observe(ev)` 保护（`internal/workers/service_panel_activity.go`）：仅非 `approval_auto` 的工具 `ToolStatus == "running"` 清空流式正文预览（`ev.ToolStatus == "running" && ev.Kind != "approval_auto"`），避免自动审单运行态意外中断正在展示的 Markdown 流式预览。

2. **ACP 公共层规范化与防原始输出泄露（覆盖 Antigravity / AGY 与 DeepSeek Harness / DSH）**（`internal/workers/acp_updates.go`、`internal/workers/acp_tools.go`）：
   - 严格区分**原生失败（`u.Status == "failed"`）**与**非零退出码推导失败（`u.Status == "completed" && code != nil && *code != 0`）**：
     - 对非零退出码推导出的失败：仅将 `ToolStatus` 规范化为 `"failed"` 并设置 `ExitCode: code`，**绝不调用 `extractACPToolFailure(u.Content, u.RawOutput)`**，摘要保持安全命令标签 `label`，确保命令 `raw_output` 绝不泄露到持久化日志或 `turn.progress`；
     - 对原生 `u.Status == "failed"`：改造 `acp_tools.go` 的 `extractACPToolFailure(contentRaw, rawOutput)`，**仅将可确认的安全沙箱/权限/策略/超时原因映射为有限静态诊断标签（如 `sandbox: read-only mode` / `sandbox: access denied` / `sandbox: blocked` / `permission check failed` / `access denied` / `timed out`，不截取 `[sandbox: ...]` 括号原文或通用 `Error:` 原文）**；对所有候选来源（含结构化 `rawOutput.error`/`message` 与 `content` 首行）统一执行敏感凭据/令牌检测与静态类别映射，凡命中敏感模式或无法匹配安全类别的文本一律丢弃、回退为安全动作标签 + 结构化 `ToolStatus: "failed"`，防止任何敏感文本进入持久化日志或 `turn.progress`。
   - 停止向 `summary` 末尾手拼 ` (completed)` 或 ` (exit N)` 重复后缀（结构化 `ToolStatus` 与 `ExitCode` 由前端统一呈现）；原生 `failed` 命中安全错误来源时保留原因说明。

3. **Claude Code 工具起止生命周期补齐与防输出泄露**（`internal/workers/claude_adapter.go`、`internal/workers/claude_events.go`、`internal/workers/claude_protocol.go`）：
   - 在 `claudeActiveTurn` 中维护受 `s.mu` 保护的 `toolKinds` 与 `toolSummaries` 映射表（按 `tool_use.id` 索引）。
   - `handleAssistant` 遇到 `tool_use` 块时记录其 `kind` 与安全 `summary`，发射 `AdapterEvent{Kind: kind, ItemID: b.ID, Summary: summary, ToolStatus: "running"}`。
   - `handleLine` 遇到 `type == "user"` 消息时解析 `message.content[]` 中所有 `tool_result` 块（`tool_use_id`、`is_error`）：
     - 为每个含非空 `tool_use_id` 的块发射终态事件：`Kind` 与 `Summary` 复用对应 `tool_use` 安全摘要（未命中时回退 `"tool"` / `"Tool"`）；`is_error == true` 时 `ToolStatus: "failed"`，否则 `ToolStatus: "completed"`；
     - **严禁将 `tool_result.content` 原始输出正文写入 `Summary` 或 `turn.progress`**（无论 `is_error` 真假），彻底规避文件内容、命令输出或敏感参数泄露；
     - 保留原有 `"Tool completed; waiting for model..."` 的 `progress` 心跳事件以维持 `turn.progress` 与既有行为兼容。

4. **共享人工审批/提问生命周期关联、超时文案修复与自动升级日志**（`internal/workers/interactions.go`、`internal/workers/interaction_reply.go`、`internal/workers/agy_interactions.go`）：
   - 扩展内部日志辅助方法支持可选 `itemID` 与 `toolStatus`：
     - 发起等待（`waiting_approval` / `waiting_input`）：写入 `ItemID: reqID`（`wir_...`）、`ToolStatus: waitState`；
     - 显式延期/升级（`interaction_reply.go` 的 `input_deferred` / `input_escalated`）：写入 `ItemID: res.RequestID`、`ToolStatus: "waiting_input"`；
     - 自动宽限期到期转人工（`interactions.go` 的 `escalateInteractionToHuman`）：仅在首次成功将 `pi.view.VisibleToHuman` 由 `false` 置为 `true` 时，补写同 `ItemID: requestID`、`Kind: "input_escalated"`、`ToolStatus: "waiting_input"` 日志；后续主控显式提交升级附注（`interaction_reply.go`）继续允许写入附注更新，两者复用同一 `request_id`，前端始终归并到同一条动作行；
     - 决策落定（`interaction_resolved`）：写入 `ItemID: reqID`；允许类（`allow_once` / `allow_session`）与已回答（`answer`）写 `ToolStatus: "completed"`，拒绝或取消（`deny` / `cancel_turn`）写 `ToolStatus: "failed"`；
     - 修复 `formatDecisionLog()` 对 `InteractionInput` 的四态文案：区分 `DecisionAnswer`（已回答）、`DecisionCancelTurn`（已取消）、`DecisionDeny && Actor == "timeout"`（已超时，`"Input timed out"`）与普通 `DecisionDeny`（已拒绝，`"Input declined by ..."`）；秘密问题在超时/取消/拒绝时同样不输出 `answered`，且所有阶段严格沿用既有脱敏摘要，绝不从原始问题或答案重新构造文本；
     - 策略直接拦截（`approval_denied`）写 `ToolStatus: "failed"`；会话免审直放（`approval_auto`）写 `ToolStatus: "completed"`；
     - `agy_interactions.go` 的 `permission_denied` 补充 `ToolStatus: "failed"`（保留 `ItemID: callID` 与原工具动作归并）。

---

#### 2. 跨端共享前端动作归并模型（新增 `web/sharedweb/workers-action-log.mjs`）

在 `web/sharedweb/` 新增零 DOM 纯模块 `workers-action-log.mjs`（登记至 `web/sharedweb/embed.go` 并更新 `types/workers.d.ts`）。严格遵守两条静态约束：① 遵循 `web/panel/panel_bundle.go` 不可变命名导出 ESM 子集；② **只返回结构化状态、完整静态翻译键与参数**，不拼接动态键名，确保运行期热切语言无损并通过全栈 `check-i18n` 守卫。

1. **动作分类与命名空间合并键**：
   - 侧栏归类：
     - 内联正文：`commentary`、`steer`；
     - 侧栏忽略不建动作组的纯元信息：`approval_mode`（顶部已有徽标）、`final_answer`、`reasoning`；
     - 动作类（Actions）：`command`、`edit`、`mcp`、`search`、`tool`、`read`、`approval_auto`、`approval_denied`、`permission_denied`、`waiting_approval`、`waiting_input`、`interaction_resolved`、`input_deferred`、`input_escalated`、`plan`、`system`。
   - **按类别隔离的稳定合并键**（避免跨来源 `item_id` 意外撞键）：
     - 自动审单类（`approval_auto` 且有 `item_id`）：`review:<item_id>`；
     - 人工交互类（`waiting_approval` / `waiting_input` / `input_deferred` / `input_escalated` / `interaction_resolved` 且有 `item_id`）：`interaction:<item_id>`；
     - 工具调用类（`command` / `edit` / `mcp` / `search` / `tool` / `read` / `permission_denied` 且有 `item_id`）：`tool:<item_id>`；
     - 其他独立正文/元信息条目（如 `commentary`、`steer`、`plan`、`system` 等，即便共享 `item_id` 如 Claude 同消息多文本块）及无 `item_id` 条目：始终保持 `seq:<seq>` 独立显示；历史无 `item_id` 且无 `tool_status` 的旧人工交互日志保持中性态，不误判为活跃或已中断。

2. **Turn 级双向分页归并、展示顺序与 `firstSeq` 重新归位**：
   - 逻辑动作 `WorkerActionItem` 维护：`key`、`itemID`、`firstSeq`、`lastSeq`、`kind`（保留发起主体动作类型，如 `waiting_approval`/`waiting_input` 不被 `interaction_resolved`/`input_deferred`/`input_escalated` 覆盖；工具类 `command`/`edit` 等不被后续 `permission_denied` 覆盖类别）、`rawStatus`、`exitCode`、`failedRank`（显式拒绝/失败优先级）、`startedAt`、`updatedAt`、`baseSummary`、`resultSummary`、`failureSummary`、`summary`、`rev`（单条变更版本）。
   - **展示位置由 `firstSeq` 决定，`lastSeq` 仅驱动状态与最新字段演进**：
     - 正向追加：新事件若命中已有 `key`，原地更新该动作记录（不改变其 `firstSeq` 与位置，即使中间隔了 `commentary` 阶段说明也在原启动组原地更新）；
     - 逆向翻页（侧栏点击“较早的日志”）：若补回更早 `seq`（`entry.seq < existing.firstSeq`）的同 `key` 发起事件（例如首尾两页分别为 `[3:B start, 4:A done]` 与 `[1:A start, 2:commentary]`），更新 `existing.firstSeq = 1` 并**将 A 从旧组移动至阶段说明之前的正确位置**，同步刷新新旧分组计数、清理变为 0 项的旧空组，同时保持既有终态不倒退；
     - 终答候选行删除（`syncAnswerItemIDs`）导致相邻动作组合并时，同步更新动作归属组索引并刷新合并后分组摘要。

3. **确定性状态优先级与摘要合并规则（正序/逆序/重复输入幂等收敛）**：
   - **状态优先级（从低到高）**：`""`（无状态） < 活跃态（`running` / `waiting_approval` / `waiting_input`） < 正常完成（`completed`） < 失败/拒绝/非零退出码（`failed` / `exit_code != 0` / `approval_denied` / `permission_denied`）。
   - 同优先级内按 `seq` 较大者为准；低优先级事件（如迟到或前向翻页补回的 `running`，或 AGY `permission_denied` 之后到达的普通 `completed`）**绝不能降级高优先级终态**，也不能清空已有的有效 `exitCode`、`failureSummary` 或 `baseSummary`。
   - **摘要保留与展示去叠词**：
     - 人工审批/提问合入 `interaction_resolved` 时，若发起摘要含对象描述且终态摘要仅含结论，展示时组合呈现（`<对象摘要> — <结论>`，秘密提问仅保留脱敏摘要）；
     - `permission_denied` 产生的失败原因作为 `failureSummary` 优先保留，不被后续普通完成摘要覆盖；
     - 其他工具/自动审单优先展示非空终态摘要（为空时回退 `baseSummary`）；
     - 对存量带 `item_id` 的旧 ACP 工具日志，仅在目标协作者属于 ACP（`antigravity` / `deepseek-harness`，显式排除 `codex` 与 `claude-code`）、类别属于工具类、存在对应结构化字段、起止摘要未已以同一字面后缀结尾且 `summary` 末尾严格匹配已知冗余后缀（`effectiveStatus === "completed"` 时的 `" (completed)"`，或 `typeof exitCode === "number"` 时的 `" (exit " + exitCode + ")"`）时在展示层剥离后缀，绝不修改存储原文或误删真实文件名/命令；
     - 耗时展示：仅当动作已终态、展示摘要未含原生毫秒/秒后缀（含 Codex 失败无退出码组合形态如 `(failed, 100ms)`）且具备有效起止时间差（`updatedAt - startedAt >= 1ms`）时自动附带紧凑耗时（如 `158ms` / `2.4s` / `3m16s`）；退出码仅在协议返回合法整数 `exit_code` 时展示（Claude 无通用退出码来源时不强行显示）。

4. **展示层终态清理接口（区分 `turnState` 与 `hasMoreForward`）**：
   - 接口签名：`resolveActionPresentation(action, {turnState, hasMoreForward})`（复用既有 `TERMINAL_STATES`，确保 `reconciliation_required` 不误判为终态）。
   - 模型层永远保留原始 `rawStatus`；仅在 `TERMINAL_STATES.has(turnState) && !hasMoreForward`（日志已补齐且轮次确定终态）且 `rawStatus` 仍为活跃态时，在展示层推导清理：
     - 若 `turnState === "completed"`：清除运行态标签与高亮，显示为中性态；
     - 若 `turnState` 为异常终态（`interrupted` / `failed` / `cancelled*` / `blocked_*`）：显示为 `interrupted`（已中断，静态键 `web.workers.turn_state_interrupted`，tone = `"warn"`，不再显示 `Running`）。
   - 当 `hasMoreForward === true`（仍有未拉取的后续日志页）时，暂保留原运行态展示，避免在真正 `completed` 到达前误标中断；收到真实终态事件或前向日志补齐后立即重算并刷新行与分组摘要。

---

#### 3. 桌面协作侧栏适配（`web/panel/desktop-panel-stream.mjs`、`desktop-panel-turn.mjs`、`desktop-panel-state.mjs`、`desktop-panel.css`）

1. **按逻辑动作归组、原地更新与跨组重定位**：
   - `panelEvents` 维护 turn 级动作索引（`actionNodes: Map<key, {action, row, group}>`）：
     - 增量轮询命中已有 `key` 时，原地更新该行 DOM（标签、`data-tone`、时间/耗时与摘要）并刷新所属分组标题，不改变展开态；即使无新增行（仅既有行因终态摘要变长增高），`load()` 也据此触发贴底跟随（`pinned`）；
     - 向前加载更早日志导致 `firstSeq` 前移跨越分组时，将原 `row` 移入目标分组对应位置、刷新新旧两组的汇总并在旧组为空时销毁空组；
     - `setTurnState(turnState, hasMoreForward)` 在轮次状态或补齐状态变化时（即使无新增日志），同步刷新受影响的活跃行和所有分组摘要。
2. **侧栏折叠标题文案与窄屏可读性**：
   - 标题基词统一为「动作 / Actions」（英文单数 `Action`），所有静态键经 `i18n-catalog.mjs` 生成：
     - 全部完成且无失败：`动作 · {count}` / `Actions · {count}`（单条 `动作 · 1` / `Action · 1`）；
     - 已结束且有失败：`动作 · {count} · {failed} 项失败` / `Actions · {count} · {failed} failed`（单条 `动作 · 1 · 失败` / `Action · 1 · Failed`）；
     - 运行中优先（同时存在运行项与失败项时，运行中优先透出当前动作，结束后立即显出失败数；窄屏下**当前动作前置**防省略号截断；多项并发活跃时严格按活跃动作中最新有效事件 `lastSeq` 最大者选取 `{activity}`，当前动作结束后自动回退至剩余活跃动作中 `lastSeq` 最大者，且逆向补页不改变当前动作选择）：
       - 1 项运行中：`动作 · {count} · {activity}` / `Actions · {count} · {activity}`（单条 `动作 · 1 · {activity}` / `Action · 1 · {activity}`）；
       - 多项并发运行中（`active > 1`）：`动作 · {count} · {activity}（共 {active} 项运行中）` / `Actions · {count} · {activity} ({active} active)`；
       - `{activity}` 由完整静态键映射：`command`（正在执行命令 / Running command）、`edit`（正在编辑文件 / Editing files）、`search`（正在搜索 / Searching）、`mcp`（正在调用 MCP 工具 / Calling MCP tool）、`approval_auto`（正在自动审单 / Auto-reviewing）、`waiting_approval`（等待人工审批 / Waiting approval）、`waiting_input`（等待回答 / Waiting input）、`plan`（正在更新计划 / Updating plan）、默认（正在执行工具 / Running tool）。
     - 展开/折叠提示 tooltip 更新为「展开动作明细 / 折叠动作明细」（`Expand actions` / `Collapse actions`）。
   - 无 `item_id` 且无状态的历史审批/系统条目保持独立中性色（`.tool-group-body` 继续隔离分组红色）。

---

#### 4. 桌面管理中心 / Web 界面同步升级（`web/workers-turn-logs.mjs`、`web/workers-turn-view.mjs`、`web/workers-turn-detail.mjs`、`web/workers.css`）

1. **分离原始游标与动作归并状态，保证原地 DOM 复用不被重建绕过**：
   - `workers-turn-detail.mjs` 中每轮详情对象 `d` 显式分离：
     - 原始游标：`lastSeq`、`logsHasMore`（始终按原始 `LogEntry.seq` 推进 `/api/workers/logs` 增量拉取）；
     - 逻辑归并视图：`actionLog`（由 `workers-action-log.mjs` 维护，初次加载与增量加载统一经过归并器）与单调内容版本 `logRev`（仅在新增条目、原地更新同 `item_id` 条目或重定位时递增），并与展示阶段 `actionPresentationPhase(turnState, hasMoreForward)`、`localeRev` 分别门控行渲染。
   - `workers-turn-logs.mjs`：
     - 维护稳定日志区句柄（`logsDetails`、`logBox`、`logSummary`、`logMoreBtn`、`logRowMap: Map<key, HTMLElement>`、`logItemRevs`、`logRenderedRev`、`logRenderedPhase`、`logRenderedLocaleRev`）；
     - `syncLogsInPlace()` 仅在 `logRev`、`actionPresentationPhase`、`localeRev` 或动作数变化时遍历行并按 `logRowMap` / `logItemRevs` 原地更新变更行并追加新行（空轮询与仅切加载按钮状态时 0 次遍历动作行，独立更新摘要计数与“加载更多”按钮），保持 `scrollTop` 与贴底跟随；
     - `workers-turn-view.mjs` 在 `bodySignature` 变化（如轮次转终态、结果正文到达、语言切换）执行 `body.replaceChildren(...)` 时，**直接复挂已有 `v.logsDetails` 及其内部 `v.logBox` / `rowMap`** 并调用 `syncLogsInPlace()` 原位刷新状态与译文，不销毁重建日志盒与动作行 DOM，无损保留滚动位置与选中状态。
2. **四家统一状态标签、红/绿/黄着色与窄容器折行**：
   - 移除 `showToolMeta === "codex"` 限制，四家协作者统一展示结构化状态与退出码；
   - 在 `web/workers.css` 为 `.worker-log-row[data-tone="warn"|"ok"|"error"]` 增加星核/霜蓝双主题及高对比度状态着色（标签着色、行左侧轻色条区分，正文保持清晰可读，中性/无状态条目维持默认颜色）；
   - `.worker-log-row` 在窄容器下允许标签自然折行（解除对摘要区的过度挤压），保证长标签与摘要同时可读；
   - 「运行日志 · N」/「Execution logs · N」（未拉完时 `N+`）中的 `N` 显示合并后的当前可见行数。

---

### 明确非目标

- 不修改 SQLite `turn_logs` 表结构或将其改为原地覆写（维持 append-only 事件流、双向游标与原始审计链）。
- 不为历史存量数据中缺少 `item_id` 的旧 `approval_auto` 或旧人工审批日志做启发式文本归并（存量带 `item_id` 的旧工具调用自然受益，且展示层仅做安全已知后缀去叠词）。
- 不改变公共 CLI/MCP 操作名、Schema、分页协议或现有桌面宿主准入矩阵。
- 不改变快捷输入持续聊天窗口的既有工具折叠实现（`chat-tool-group.mjs`）。
- 不引入任何构建工具或运行期 npm 依赖；全程不执行 `git commit` / `git push`。

### 依赖和待验证假设

- **已实证**：本机 Codex CLI（`codex app-server generate-json-schema --experimental`）确认 `item/autoApprovalReview/started` 与 `completed` 提供 `reviewId`、`action`、`review`（`status`/`riskLevel`/`userAuthorization`/`rationale`）、`startedAtMs`/`completedAtMs`、`turnId`；`guardianWarning` 仅含 `{message, threadId}` 且通常先于 `completed` ~100ms 到达；本计划将相关通知载荷固化进 Go 协议测试夹具。
- **已核对**：Claude Code stream-json `user` 消息中 `tool_result` 块包含 `tool_use_id` 与可选 `is_error`，因本次不提取 `tool_result.content` 原始内容，天然兼容字符串/数组两种 `content` 形态且无泄密风险。
- 依赖 `web/sharedweb/embed.go` 静态嵌入清单、`web/panel/panel_bundle.go` ESM 拓扑打包校验、`internal/archcheck` 与 `scripts/check-i18n.ps1` 四层守卫。

### 分层验收用例与预期可见结果

遵循现有桌面面板准入矩阵（`Codex Desktop → AGY` 与 `Antigravity App → Codex`），验收分为三层：

1. **第一层（四家适配器协议与持久化 Go 单测）**：
   - **Codex**：`item/autoApprovalReview/started` + `completed` 生成共享 `ItemID: "review:" + reviewId` 与 `running` → `completed`/`failed` 状态；覆盖多次审单、并行审单、无回声完成（回收配额不误吞后续独立警告）、重复 `started`、连续两个空 `reviewId` 完成事件（均为空 `ItemID` 不撞键）、独立 `guardianWarning`、错轮次/空 `turnId` 忽略、仅收 `completed` 及 `action` 脱敏（`writeStdin` 不泄露 `stdin`、`applyPatch` 不泄露正文）；验证 `approval_auto` 运行态不清空 `panelPreview`。
   - **ACP（AGY & DSH）**：`completed + exit_code != 0` 规范化为 `ToolStatus: "failed"` + `ExitCode` 且**绝不泄露 `raw_output`**；原生 `failed` 仅保留可确认安全的沙箱/权限诊断，并在携带 `Error:` 通用前缀敏感值、结构化 `rawOutput.error/message` 敏感值或普通敏感首行时全部拦截不泄露（同时校验日志与 `turn.progress`）；停止手拼 `(completed)` / `(exit N)` 后缀；AGY `permission_denied` 带 `ToolStatus: "failed"`。
   - **Claude Code**：`tool_use` 发 `ItemID` + `ToolStatus: "running"`，`tool_result` 发同 `ItemID` + `completed`/`failed`，绝不泄露 `tool_result.content` 敏感正文，同时保留 `progress` 心跳。
   - **共享人工交互**：审批/提问等待态与解决态共享 `reqID` 与状态；验证正常回答、秘密提问、提问超时（不再误写 `answered`）、取消与自动宽限期转人工 `input_escalated` 日志及脱敏断言。

2. **第二层（四家数据夹具驱动的侧栏与管理/Web 前端单测 + 浏览器夹具测试）**：
   - 四家数据夹具在侧栏与管理/Web 界面均验证同一动作单行原地更新（黄 → 绿 / 红）、状态优先级（`running → permission_denied → completed` 维持失败与拒绝原因；`completed + exit_code=1` 标红计入失败；重复事件不丢退出码与摘要）、存量 ACP 后缀去叠词及有效耗时/退出码条件展示；
   - 侧栏验证：逆向翻页（`[1:A start, 2:commentary, 3:B start, 4:A done]`）按 `firstSeq` 将 A 移动归位并清理空组、`syncAnswerItemIDs` 删候选终答重并分组保持归属索引、无新行仅高度变化时正确贴底跟滚、运行中当前动作前置透出、终态清理仅在 `TERMINAL_STATES && !hasMoreForward` 生效且保留 `rawStatus`、`approval_mode` 不建孤立组、无 ID 旧审批日志保持中性色；
   - 管理/Web 界面验证：同 ID 更新（行数不变）、轮次转终态、结果正文到达、语言切换全程复用同一日志容器与动作行 DOM 节点，手动上滚与贴底两种滚动态均保持稳定，四家统一显示结构化状态与红/绿/黄着色；
   - 390px 窄侧栏与管理端窄容器在明暗主题、中英文、高对比度下检查多并发标题可读、长标签不挤没摘要、旧状态色无残留。

3. **第三层（Windows 本机已开放宿主与桌面管理中心实机用户验收）**：
   - 在已开放的真实桌面侧栏链路（Antigravity App → Codex / Codex Desktop → AGY）与桌面管理中心「编程协作者」工作区，由用户验收单行原地更新、动作计数与当前动作透出、Codex 自动审单合并、中英双语与双主题切换。

---

## 实施与文档同步

### 实施步骤（文档先行、实现验证后复核）

1. 与 Codex Reviewer 评审并定稿本计划。
2. **先同步权威领域文档**（`docs/web/requirements.md`、`docs/web/design.md`、`docs/executors/design.md`、`docs/development/roadmap.md`、`docs/README.md`），锁定跨端归并契约与事件规范。
3. 实施后端 `internal/workers` 改造（Codex `autoApprovalReview`/`guardianWarning`/`panelPreview`、ACP 退出码规范化与防泄密、Claude `tool_use`/`tool_result`、共享人工交互 `ItemID`/`ToolStatus`/超时与自动升级）并更新/新增 Go 测试。
4. 新增跨端共享纯模块 `web/sharedweb/workers-action-log.mjs`，登记至 `web/sharedweb/embed.go` 与 `types/workers.d.ts`。
5. 更新双语词表 `internal/i18n/locales/zh-CN.json`、`en-US.json`（移除任何废弃键、使用完整静态键），执行 `node ./scripts/sync-i18n.mjs` 同步 `web/sharedweb/i18n-catalog.mjs`。
6. 改造桌面协作侧栏（`web/panel/desktop-panel-stream.mjs`、`desktop-panel-turn.mjs`、`desktop-panel-state.mjs`、`desktop-panel.css`）与管理/Web 界面（`web/workers-turn-logs.mjs`、`workers-turn-view.mjs`、`workers-turn-detail.mjs`、`workers.css`）。
7. 更新全部受影响的既有测试断言并补充新场景回归测试；复核最终代码与权威文档逐条一致。
8. 运行全套自动化验证，随后与 Codex Reviewer 进行代码审查与修复循环（P1/P2 清零，仅剩 P3 修复后结束；同一问题修满 3 轮未决则暂停向用户报告）。

### 需同步更新断言的既有测试清单

| 文件 | 需调整的旧行为断言 |
|---|---|
| `internal/workers/acp_updates_test.go` | 旧断言校验手拼状态后缀 `(completed)` / `(exit 1)`，改为校验结构化 `ToolStatus`、`ExitCode` 与敏感内容脱敏 |
| `internal/workers/service_panel_test.go` | 非零退出码 `exit_code=2` 原断言 `ToolStatus == "completed"`，改为 `ToolStatus == "failed"` 并保留 `raw_output` 防泄露断言 |
| `internal/workers/claude_adapter_test.go` | 原仅断言 `progress` 心跳，补充 `tool_use`（`running`）与 `tool_result`（`completed`/`failed`）起止事件与防内容泄露断言 |
| `tests/desktop-panel-stream.test.mjs` | 原断言按原始日志行数计数，更新为合并后动作数、状态优先级、运行中当前动作透出与终态清理断言 |
| `tests/desktop-panel-turn-ui.test.mjs` | 原断言旧「工具调用 · N 条」标题与未合并行数，更新为「动作 · N」、原地更新、逆向分页归位与展开态断言 |
| `tests/desktop-panel-ux-browser.mjs` | 原用例假设同一动作起止分占两行，更新为单行原地变色、窄屏标题与高对比度断言，并保留无 ID 旧审批日志的中性色隔离断言 |
| `tests/workers-turn-detail.test.mjs` | 原用例锁定仅 Codex 显示结构化状态，更新为四家统一展示结构化状态、退出码、合并原地更新与存量后缀去重 |
| `tests/workers-panel.test.mjs` | 补充行数不变时的同 ID 原地更新、终态/正文到达/切语言复挂日志 DOM 与滚动位置保留断言 |

### 必须更新的领域文档及实质内容

- [Web 需求](../../../web/requirements.md)：更新 `WEB-HARNESS-05` 与 `WEB-HARNESS-09`，将侧栏折叠语义更新为合并去重后的「动作次数」与运行中当前动作前置透出，明确双端统一按 `item_id` 原地更新单行状态/颜色与四家一致展示。
- [Web 设计](../../../web/design.md)：在「桌面协作面板」与「Coding Harness 设置与 Worker 观测」章节登记 `web/sharedweb/workers-action-log.mjs` 职责、按 `firstSeq` 定位与跨分组/逆向分页归位规则、状态优先级、展示层 `turnState + hasMoreForward` 终态清理以及管理端日志容器跨重建复用机制。
- [执行器设计](../../../executors/design.md)：更新四家受控 Worker 适配器的结构化日志事件说明（Codex `autoApprovalReview` `reviewId` 与精确配额 `guardianWarning` 去重、`panelPreview` 保护、ACP 非零退出码与防 `raw_output` 泄露、Claude `tool_result` 脱敏完成态、人工交互 `request_id` 关联与超时/自动升级日志）。
- [开发路线图](../../roadmap.md) 与 [文档导航](../../../README.md)：补充本功能入口链接与当前状态。

### 契约、配置、安装、测试和用户说明变化

- 无配置文件、安装脚本、SQLite 表结构、桌面面板准入矩阵或公共 CLI/MCP 操作名变更。
- `LogEntry` 沿用现有字段（`item_id`、`tool_status`、`exit_code`、`summary`），仅为先前缺失的动作事件补齐结构化值。
- `web/sharedweb/embed.go` 新增 `workers-action-log.mjs`，同步登记至桌面管理窗口资源白名单 [internal/managementhost/resources.go](../../../../internal/managementhost/resources.go)，并通过 `internal/managementhost` 模块闭包测试、`web/panel` 静态拓扑打包校验、`internal/archcheck` 边界测试与 `scripts/check-i18n.ps1` 四层守卫。

### 日常操作与自动化覆盖一致性

- 依据 [日常操作覆盖清单](../../../automation/coverage.md)，本次属于展示层动作合并与既有结构化日志字段补全，不新增独立 UI 业务操作；原始事件流与结构化字段继续通过公共 `workers_logs` / `workers_wait` 等价读取。

---

## 规模与拆分评估

- 全部新增与修改的手写生产文件均低于 800 物理行提醒值：
  - 新增跨端共享纯模块 `web/sharedweb/workers-action-log.mjs`（646 行）与侧栏事件块视图 `web/panel/desktop-panel-events.mjs`（363 行，从 `desktop-panel-turn.mjs` 独立承载行渲染、分组与逆向归位，将 `desktop-panel-turn.mjs` 压降至 476 行）；
  - 修改的既有生产文件均未触发 800 行提醒：`codex_session.go`（719 行）、`codex_protocol.go`（694 行）、`interactions.go`（588 行）、`desktop-panel-state.mjs`（491 行）、`claude_adapter.go`（405 行）、`workers-turn-view.mjs`（400 行）、`claude_events.go`（326 行）、`workers-turn-logs.mjs`（309 行）、`agy_interactions.go`（276 行）、`claude_protocol.go`（262 行）、`acp_updates.go`（239 行）、`desktop-panel-stream.mjs`（224 行）、`acp_tools.go`（224 行）、`interaction_reply.go`（222 行）、`workers-turn-detail.mjs`（159 行）、`workers.css`（146 行）、`service_panel_activity.go`（88 行）。
- 测试文件规模评估：新增 `tests/workers-action-log.test.mjs`（288 行）与 `tests/desktop-panel-action-lifecycle.test.mjs`（368 行）避免既有测试膨胀；`internal/workers/interaction_safety_test.go`（867 行，处于 800–1000 行提醒区间）集中承载交互安全、超时、脱敏与自动升级回归，职责单一内聚，无需拆分。
- 词表 JSON 与自动生成的 `web/sharedweb/i18n-catalog.mjs` 按代码风格规范排除。

---

## 验证与维护

### 仓库测试入口与复现命令

~~~powershell
go test -count=1 ./internal/workers ./web/... ./internal/managementhost ./internal/management ./internal/i18n ./internal/archcheck ./internal/app
$nodeTests = @(Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File | Where-Object { $_.Name -match '^(desktop-panel|workers-|worker-interaction|web-dev-harnesses)' } | Sort-Object Name | ForEach-Object { $_.FullName })
node --test @nodeTests
npm run typecheck
node ./scripts/verify-frontend-assets.mjs
pwsh -NoProfile -File ./scripts/check-i18n.ps1
~~~

若配置了 `ASTERHAND_PLAYWRIGHT_MODULE` 与 `ASTERHAND_BROWSER_EXECUTABLE`，额外运行：

~~~powershell
go test -count=1 -run TestDesktopPanelBrowser ./web/panel
~~~

### 前置环境和未覆盖平台

- 前置环境：Windows、Go 1.27+、Node 24+；
- 真实桌面侧栏（Antigravity App → Codex / Codex Desktop → AGY）与桌面管理中心的视觉交互验收由用户在 Windows 本机复核；macOS/Linux 桌面宿主不在本次验证范围。

### 相关功能与领域文档链接

- [桌面协作面板前端交互体验优化计划](../desktop-panel-ux-polish/plan.md)
- [桌面管理中心与统一窗口体系](../desktop-management-center/plan.md)
- [编程协作者轮次时间线与任务上下文](../worker-turn-timeline/plan.md)
- [Web 需求](../../../web/requirements.md) / [Web 设计](../../../web/design.md) / [执行器设计](../../../executors/design.md)

### 当前能力边界及后续工作

- 历史已落盘且缺少 `item_id` 的旧 `approval_auto` 与旧人工审批日志不做启发式文本折叠，仅新产生记录与带 `item_id` 的历史工具调用享受原地合并；
- 本次保留 SQLite `turn_logs` 纯追加存储，后续若 CLI/MCP 需要服务端预聚合的动作视图，可在共享服务层复用相同规则扩展只读投影而不破坏 `workers_logs` 原始事件流。
