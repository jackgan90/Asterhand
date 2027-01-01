# 桌面协作面板前后端架构重构计划

## 1. 背景与范围

在首期 [Codex Desktop 调用 Antigravity CLI](../codex-desktop-antigravity/plan.md) 跑通 Windows 桌面主流程后、进入[桌面 Harness 原生协作总计划](../desktop-harness-collaboration/plan.md)第二阶段（扩充 Claude Code、DeepSeek Harness 等被调用方）与第三阶段（扩充 Antigravity `aux_pane`、Claude Desktop、DeepSeek Harness Desktop 等桌面宿主）前，本轮对面板端到端架构进行结构收口与前后端解耦，消除单点垂直切片遗留的跨层硬编码、隐式状态复用、槽位双扣与前端弱打包/弱测耦合。

### 目标与非目标

- **保持核心体验与机器契约等价**：
  - Codex Desktop → Antigravity CLI 的所有功能（CA-01 至 CA-10）、权限边界、审批流、浮窗抑制与自动滚动体验保持等价；
  - 公共 CLI/MCP 操作（`harnesses_list/get`、`workers_*`）的 JSON Schema 保持零变化；`internal/archcheck` 生产依赖边界保持全绿；
  - **两项有意统一的非面板 ACP 一致性修正**（同步写入 [执行器设计](../../../executors/design.md) 并补对照测试）：① `LogEntry.ToolStatus` / `ExitCode`（已是 `LogEntry` 公共可选字段）只要适配器产出即落库，不再仅限面板轮次；② ACP 轮次终态旁白归档按适配器协议特征（`CommentarySeparatedByTools`）而非是否打开面板决定去重，消除同一 AGY 轮次因发起入口不同产生不同日志/旁白行为的隐患。
- **命名与资源 URI 一步收口**（该功能尚未对外发布，无历史兼容包袱）：
  - i18n 命名空间：`web.codex_panel.*` → `web.desktop_panel.*`（按需区分无参中性文案与带 `{host}`、`{harness}` 的动态渲染文案）；
  - 前端文件：`web/codex-panel*` → `web/panel/desktop-panel*`，打包器 `web/codex_panel.go` → `web/panel/panel_bundle.go`；
  - Codex MCP App 资源地址：`ui://asterhand/codex/agy-v1.html` → `ui://asterhand/codex/panel-v1.html`（去目标名绑定，保留宿主维度）。
- **克制边界（非目标）**：不为尚未落地的宿主提前建设重型插件框架或全量事件库；不引入前端构建器或运行期 npm 依赖；不改变主 Web「编程协作者」既有布局与视觉；不为硬件故障、操作系统崩溃、外部未知进程异常抢占 Asterhand 文件或需极苛刻人工时序方可触发的极端场景增加额外兜底机制。
- **Step 2 已知前置项**：后续接入 Claude Code 为面板目标（开启 `SupportsPanelView`）前，需先在 `internal/workers/claude_events.go` 为同一条助手消息内的多个 `text` 块分配唯一且稳定的 `ItemID`（当前多文本块共用 `msg.ID`，按 `item_id` 索引旁白时会发生覆盖）并补多文本块回归测试。

### 关联需求与领域文档

- 关联既有需求：[执行器需求](../../../executors/requirements.md) `EXEC-HARNESS-15/16`、[自动化需求](../../../automation/requirements.md) `AUTO-HARNESS-10`、[Web 需求](../../../web/requirements.md) `WEB-HARNESS-09`、[安装需求](../../../installation/requirements.md) `INST-41`、[开发治理需求](../../requirements.md) `DEV-02/04/10/11/12`；延续 [ADR-007](../../../automation/adr/007-desktop-harness-panels.md) 与 [ADR-008](../../../automation/adr/008-codex-desktop-approval.md)。
- 交付同步文档：[执行器设计](../../../executors/design.md)、[自动化设计](../../../automation/design.md)、[Web 设计](../../../web/design.md)、[安装设计](../../../installation/design.md)、[Codex 首期计划](../codex-desktop-antigravity/plan.md)、[文档导航](../../../README.md)、[测试指南](../../../../tests/README.md)。

---

## 2. 阶段一：能力声明与 Worker 领域语义收口

### 2.1 `internal/harnesses`：以 `Capabilities` 收敛宿主面板能力

- 在 [internal/harnesses/types.go](../../../../internal/harnesses/types.go) 的 `Capabilities` 新增内部字段 `SupportsDesktopPanel bool`（标签 `json:"-"`，Schema 生成器自动跳过，严格不进入公共 `harnesses_list`/`harnesses_get` 响应体与机器 Schema），并在 `StaticCapabilities(HarnessCodex)` 中置为 `true`。
- 统一由能力驱动，消除 4 处 `== HarnessCodex` 硬编码：
  - [internal/harnesses/service.go](../../../../internal/harnesses/service.go)：`applyPolicyPatch` 改查 `!caps.SupportsDesktopPanel`；
  - [internal/harnesses/service_credentials.go](../../../../internal/harnesses/service_credentials.go)：`AuthenticateCaller` 改查 `caps.SupportsDesktopPanel && p.CollabCallerEnabled && p.DesktopPanelEnabled`；
  - [internal/app/harnesses_api.go](../../../../internal/app/harnesses_api.go)：`sendHarnessStatus` 改查 `h.Capabilities.SupportsDesktopPanel && h.Capabilities.CallerManaged` 后再下发 `desktop_panel_enabled`；
  - [web/harnesses-settings.mjs](../../../../web/harnesses-settings.mjs)：去掉 `h.id === "codex"` 与固定 `codex-desktop-panel-hint` ID（改为 `${h.id}-desktop-panel-hint`），仅凭服务端下发的 `typeof h.desktop_panel_enabled === "boolean"` 渲染面板开关；开关条目携带可选 `labelArgs`（如 `{host: desktopHostName(h.id)}`），在初次创建与 `updateHarnessCard` 重绘/语言切换路径均传入参数，避免 `{host}` 占位符残留在界面（同步对齐 [tests/web-dev-harnesses.test.mjs](../../../../tests/web-dev-harnesses.test.mjs) mock 结构与中英文零占位符断言）。

### 2.2 `internal/workers`：拆解 `rt.preview != nil` 四重语义，回归声明式方言与描述符

- **恢复 `acpDialect` 零厂商分支不变量**：
  - 在 [internal/workers/acp_dialect.go](../../../../internal/workers/acp_dialect.go) 新增 `emitsVisibleDelta() bool`（`antigravityACPDialect` 返回 `true`，`deepseekACPDialect` 返回 `false`）。
  - [internal/workers/acp_updates.go](../../../../internal/workers/acp_updates.go) 移除 `internal/harnesses` 导入及 `s.dialect().harnessID() == harnesses.HarnessAntigravity`，统一改为 `s.dialect().emitsVisibleDelta()`。
- **`AdapterDescriptor` 声明目标协作能力**：
  - 在 [internal/workers/adapter_descriptor.go](../../../../internal/workers/adapter_descriptor.go) 新增：
    - `SupportsPanelView bool`（当前仅 `antigravity` 为 `true`）
    - `SupportsPanelApproval bool`（当前仅 `antigravity` 为 `true`）
    - `CommentarySeparatedByTools bool`（ACP 适配器 `antigravity` 与 `deepseek-harness` 为 `true`，`codex` 与 `claude-code` 为 `false`）
- **显式拆分 `runningTurn` 语义，消除 `rt.preview != nil` 隐式哨兵**：
  - `runningTurn`（[internal/workers/service.go](../../../../internal/workers/service.go)）显式区分三个正交字段：`panelLinked bool`、`preview *panelPreview`、`commentarySeparatedByTools bool`：
    1. [service_send.go](../../../../internal/workers/service_send.go)：移除 `in.CallerID == harnesses.HarnessCodex && w.HarnessID == harnesses.HarnessAntigravity`，改为**同时校验发起方与目标能力**：`callerCaps, ok := harnesses.StaticCapabilities(in.CallerID)`，仅当 `in.PanelThread != "" && ok && callerCaps.SupportsDesktopPanel && desc.SupportsPanelView` 时绑定 `t.panel`（保留“非桌面发起方不得关联面板”的安全不变量；后续 Step 3 接入第二个宿主时再按[总计划](../desktop-harness-collaboration/plan.md)补充已验证组合限制）。在 `registerRunningTurnLocked` 中显式设置 `rt.panelLinked = t.panel != nil`、`rt.commentarySeparatedByTools = desc.CommentarySeparatedByTools`，并在 `t.panel != nil` 时初始化 `rt.preview = &panelPreview{}`；
    2. [service_events.go](../../../../internal/workers/service_events.go)：`LogEntry.ToolStatus` 与 `LogEntry.ExitCode` 有值即落库，不再以 `rt.preview != nil` 为门禁；
    3. [service_commentary.go](../../../../internal/workers/service_commentary.go)：`archiveTurnCommentaries` 改为 `if !rt.commentarySeparatedByTools && cp[len(cp)-1].Text == truncateSummary(finalAnswer, maxCommentaryBytes)`；
    4. [service_panel_interactions.go](../../../../internal/workers/service_panel_interactions.go)：浮窗 6 秒延迟改为判断 `pi.rt == nil || !pi.rt.panelLinked || hasSecretQuestion(v.Questions)`；审批匹配抽为服务方法 `CanReviewPanelApproval(turn Turn, v InteractionView) bool`，校验 `s.descriptorFor(v.HarnessID).SupportsPanelApproval`（供 `PanelApproval`、`DecidePanelApproval` 与 `app` 层 `can_review` 投影单一共享）；当前时间统一走辅助方法 `s.clockNow()`（未注入 `s.now` 时回退 `time.Now()`，兼容生产、可控时钟与 `testing/synctest`）。
- **能力与查询封装清理**：
  - [service_control.go](../../../../internal/workers/service_control.go)：提供 `SupportsSteering(harnessID string) bool`，复用运行时 `adapter.(SteerAdapter)` 与 `s.descriptorFor(harnessID).SupportsSteering` 同一判断源，避免静态能力表与执行条件分叉；
  - [service_panel.go](../../../../internal/workers/service_panel.go)：将 `PanelWorkers` 中按 Worker 循环查 `aggregateTurns` 的 N+1 查询合并为单条按 `thread_key` 分组的 `GROUP BY worker_id, state` 聚合查询，保留原有 `thread_key` 过滤与分页锚点归属校验；
  - [service_panel_interactions.go](../../../../internal/workers/service_panel_interactions.go)：新增 `ListTurnPendingInteractions(turnID string) []InteractionView`，**直接封装现有 [pendingListForTurnLocked](../../../../internal/workers/service_interactions.go)**，完整保留去已解决项与优先级排序，不再重写筛选规则。

---

## 3. 阶段二：MCP 宿主画像、槽位隔离与白名单 DTO

### 3.1 `internal/automation`：轻量宿主画像与声明式工具/资源同步

- **引入轻量 `panelHostProfile`（按 `callerID` 查表）**：
  - 封装宿主差异字段：`CallerID`、`HostName`（如 `"Codex"`）、`ResourceURI`（`ui://asterhand/codex/panel-v1.html`）、`DisplayMeta`（`openai/ui` 显示模式）、`EntrypointMeta`（`openai/ui.entrypoints`）、`RequiresStatefulFormNegotiation bool`。
  - `RunMCPWithPanel` 调整为接受按宿主获取 HTML 的工厂 `panelHTML func(callerID string) string`（[cmd/asterhand/main.go](../../../../cmd/asterhand/main.go) 传入 `panel.DesktopPanelHTML`），保留 `RunMCP` 薄封装。
- **权限、配置与握手三层解耦 + 声明式工具同步**：
  - 为彻底消除 `NewMCPHostWithCLIPath` 先调 `SyncPrincipal`、再调 `enablePanelNegotiation` 的初始化顺序隐患，将面板状态清晰拆为三层计算：
    - `allowed`：仅取决于 Principal 权限（`principal.DesktopPanelEnabled && principal.AllowsToolset(ToolsetCollab)`）；
    - `listed`：`allowed && profile != nil && html != nil`（决定无 UI 菜单连接是否暴露 `panel_open`）；
    - `active`：`listed && supported`（决定是否挂载资源与 `panel_read`/`panel_action`，且 `panel_review` 额外要求 `forms`）。
  - [internal/automation/mcp_panel.go](../../../../internal/automation/mcp_panel.go) 用目标工具集（`desiredTools`）与资源挂载布尔值做集合 diff，消除 `listed`/`active` 双标志无法同步 `forms` 变化的问题；`enablePanelNegotiation` 内正确持有 `h.mu` 后同步。
- **拆分读写 Schema 与消除 Map 原地篡改**：
  - 拆分 `panelArguments` 为独立的 `panelReadArgs`（仅读/分页/回执/可见回报字段）与 `panelActionArgs`（仅 `action`/`turn_id`/`operation_id`/`text`/`request_id`/`answers`，Schema 明确必填字段），保留 `panelReviewArgs`。
  - 移除 `mcp_panel.go` 对 `detail` 返回的 `out.Data.(map[string]any)` 原地注入 `review_available` 的做法；改为在 `panel_open` 与 `panel_read(action="workers")` 的明确响应结构中由 MCP 层附加结构化 `host` 字段（`PanelHostInfo{ID, Name, ReviewAvailable}`），同时向前端提供宿主显示名（`{host}`）与表单审批能力。

### 3.2 `internal/automation/registry.go`：修复二次重入槽位双扣、去 `"codex"` 硬编码

- `RegisterPanel` 权限校验移除 `p.CallerID != "codex"`，改用受管调用方身份、有效 `p.DesktopPanelEnabled`、`p.CollabCallerEpoch != 0` 与 `p.Require("workers", "*")`。
- 保留 `_desktop_worker_view` 私有通道，并在 `Registry` 为私有面板定义支持按子动作选择外层槽位策略（桶归属完全以公共操作定义为单一权威）：
  - 直接域读取（`open`/`workers`/`turns`/`detail`）→ 外层占 1 个 `read` 槽；
  - 人工审批（`review`）→ 外层占 1 个 `control` 槽（读槽满载时仍可审批；等待用户填表前已结束节点请求并释放该槽）；
  - 经 `call.Run` 委派的动作（`logs`/`result`/`receipt`/`send`/`steer`/`reply`/`cancel`）→ 外层跳过占位，由 `call.Run` 按目标公共操作定义**精确占 1 次真实桶槽位**：
    - `read`：`logs`（`workers_logs`）、`result`（`workers_result`）；
    - `write`：`send`（`workers_send`）；
    - `control`：`receipt`（`operations_get`）、`steer`（`workers_steer`）、`reply`（`workers_reply`）、`cancel`（`workers_cancel`）。
- 无论外层是否跳过占位，认证、权限/epoch 复核、参数解码、执行后复检与 64 KiB 响应体积上限均完整执行，`PanelTurn` 归属核验在委派 `call.Run` 前完成。

### 3.3 `internal/app`：显式白名单 View DTO 与“宿主 × 目标”双侧审批门禁

- [internal/app/automation_panel.go](../../../../internal/app/automation_panel.go)：`panelThread` 移除 `HarnessCodex` 硬编码，仅校验 `p.DesktopPanelEnabled` 与 `SourceHintOriginMCPMeta` 合法会话 ID。
- [internal/app/automation_panel_view.go](../../../../internal/app/automation_panel_view.go)：
  - 引入显式白名单投影 `panelWorkerView` 与 `panelTurnView`（替代直接序列化完整 `workers.Worker`/`workers.Turn` 后靠黑名单清零 9 个内部字段），并按序列化体积继续分页与预算裁剪；
  - `panelWorkerView` 透出 `harness_id` 与 `supports_steer`（直接调 `a.Workers.SupportsSteering(w.HarnessID)`）；
  - `panelDetail` 改用 `a.Workers.ListTurnPendingInteractions(t.ID)`；每条待办显式投影 `can_review`（调用 `a.Workers.CanReviewPanelApproval(t, item)`）；过滤 `visible_requests` 调用 `PanelShowing` 前，对审批项强制要求 `item.CanReview`（对提问项要求完整未截断且无秘密），杜绝“宿主支持表单但目标 Worker 不支持面板审批时误抑制浮窗”的死角。
- [internal/app/automation_panel_review.go](../../../../internal/app/automation_panel_review.go)：审批标题使用 `web.desktop_panel.review_title` 并传入参数化 `{harness}` 显示名。

---

## 4. 阶段三：前端解耦、零构建模块作用域打包与跨端收敛

### 4.1 `web/panel/panel_bundle.go`：窄语法、确定性模块作用域打包器（零 npm 运行期依赖）

- 替换原 `web/codex_panel.go`，由 [web/panel/panel_bundle.go](../../../../web/panel/panel_bundle.go) 导出 `DesktopPanelHTML(callerID string) string`。
- 从入口模块 `desktop-panel-mcp-entry.mjs` 自动解析静态相对 `import` 语句并做拓扑排序，消除手工维护 `scripts := []string{...}` 的同步负担。
- 每个 `.mjs` 包装进独立函数闭包作用域（`__m[id] = ((__imp) => { ... return { ... }; })(__req)`），**仅支持仓内实际使用的安全 ESM 子集**，其余语法明确报错：
  - 支持：单/多行命名导入（含 `as` 别名）、`export function` / `export async function`、`export const`（含解构 `export const { ... } = ...`）、`export { ... }`（本地命名重导出）；
  - 明确拒绝：`export default`、`import * as`、`export let/var`（避免闭包返回对象丧失活绑定语义）、单语句多声明 `export const a = 1, b = 2`、`export * from`、动态 `import()`、循环依赖、非相对路径、缺失文件以及导入目标模块未导出的命名符号；
  - 保留 `</script` 转义与无外链/无模型调用守卫，并新增真实 Node 运行时测试验证 bundle 可正常启动至发出 `ui/initialize`（补足 `node --check` 查不到运行时缺失绑定的盲区）。

### 4.2 前端模块解耦（`codex-panel*` → `desktop-panel*`）与已知恢复缺口顺带收口

按“纯状态归约 → 薄视图 → 可替换宿主传输桥 → 极薄启动入口”四层拆分：

| 模块 | 职责边界 |
|---|---|
| `web/sharedweb/workers-text-page.mjs` | **从 `workers-turn-detail.mjs` 与 `workers-turn-view.mjs` 抽离的共享分页归约模块**（显式加入 `web/embed.go`）：统一 `createTextPageState`、`markTextPageExpired`、`sameTextPageContent`、`applyTextContinuation`、`resolveTextPageExpiredKey`，完整保留 `expired`、`reachedEnd`、`isFallbackPreview`、`partial`、`partialOutput` 语义，供主 Web（`workers-turn-detail.mjs` / `workers-turn-view.mjs`）与桌面面板共同复用，保持 `tests/workers-turn-detail.test.mjs` 全量通过 |
| `web/panel/desktop-panel-state.mjs` | **纯 JS 零 DOM 状态机**：`createPanelOperationID`、`createDirectoryState`（选中/首开竞态/跨页保选/未读/活跃态）、`mergeTurnsHeadPage`（复用 [workers-timeline.mjs](../../../../web/workers-timeline.mjs) 的新旧页重叠判断，修复隐藏期间新增超过一页轮次后恢复丢失中间轮次与“加载更早”按钮的问题）、`createTurnStreamState`（日志游标/commentary 按 `item_id` 合并/缺口标记/预览确认抑制/`final_answer` 过滤）、`createActionReconciler`（按 Worker 隔离的失联核对状态）、`panelCanRespond(item, turnID, hostReviewAvailable)`（审批同时要求 `hostReviewAvailable && item.can_review`）、`computeVisibleRequestIDs`、`harnessDisplayName`、`panelComposerMode`（按 `worker.supports_steer` 区分可插话与等待本轮结束提示） |
| `web/panel/desktop-panel-turn.mjs` | 单轮 DOM 视图，消费 `createTurnStreamState` 与 `workers-text-page.mjs`；终态补读时按 `after_seq` 有限页循环拉取前向日志，并暴露 `done` 状态供后续刷新继续补完超单次页限或遇瞬时错误的已展开旧轮（切换 Worker/折叠/销毁时中止）；完整保留 `8c4d986` 在异步返回前重新采样滚动底部的跟滚策略 |
| `web/panel/desktop-panel-input.mjs` | 输入区、提问表单与审批控件视图，消费 `createActionReconciler` 与 `worker-interaction-model.mjs`；动态交互卡片放入独立子容器，消除 `children[pos + 2]` 索引耦合；断开对 bridge 文件的依赖 |
| `web/panel/desktop-panel-app.mjs` | 导出 `mountDesktopPanel({dom, createTransport, doc, win})` 协调工厂（**无顶层自动启动副作用**；通过 `createTransport` 工厂接收宿主回调，宿主信息由 `open`/`workers` 响应更新，当前关闭态默认面板独占其 iframe 文档并替换 `doc.body`），支持任意宿主（MCP App / Mod / Sidebar）与测试替身注入 `PanelTransport` |
| `web/panel/desktop-panel-bridge-mcp.mjs` | 实现 `PanelTransport`（`connect`/`dispose`/`read`/`write`/`review`）的 MCP Apps JSON-RPC `postMessage` 桥 |
| `web/panel/desktop-panel-mcp-entry.mjs` | 极薄 MCP App 入口，仅装配 `createMCPAppTransport` 与 `mountDesktopPanel` |
| `web/panel/desktop-panel.html` / `.css` | 宿主与目标中立的语义容器与样式 |

### 4.3 共享交互规则、参数化文案防占位符泄漏与静态类型

- [web/sharedassets/worker-interaction-model.mjs](../../../../web/sharedassets/worker-interaction-model.mjs)：在 `collectAnswers` 中统一处理单题 `multi_select && is_other`（同时存在勾选项与自由文本时将自由文本并入该题答案数组，保留单选与多题行为不变），消除面板私有补丁；后端 [agy_elicitation.go](../../../../internal/workers/agy_elicitation.go) 兼容逻辑保留。
- **参数化词表与 `applyI18n()` 安全隔离**：
  - [zh-CN.json](../../../../internal/i18n/locales/zh-CN.json) 与 [en-US.json](../../../../internal/i18n/locales/en-US.json) 将 `web.codex_panel.*` 迁移为 `web.desktop_panel.*`；
  - 凡带 `data-i18n*` 静态属性的 HTML 元素（标题、品牌、选择框 `aria-label`、空态初始文案等）**严格只绑定零参数中性键**，绝不绑定含 `{host}` / `{harness}` 的键；
  - 需显示宿主名或目标协作者名的文案（如“在 {host} 中审批”“补充给 {harness}”“{harness} 正在处理…”“在 {host} 中委派任务”）在获知对应名称后由 JS 显式调用 `t(key, {host, harness})` 并在 `relocalize()` 中原位刷新，未获知前自动使用无参中性键，确保任何时刻界面文本、`title`、`aria-label` 均无残留 `{...}` 占位符。
  - 运行 `node ./scripts/sync-i18n.mjs` 重新生成词表，更新 [internal/i18n/guard-rules.json](../../../../internal/i18n/guard-rules.json) 与 [web/embed.go](../../../../web/embed.go)。
- 静态类型：在 [types/workers.d.ts](../../../../types/workers.d.ts) 补齐面板 DTO、`PanelHostInfo`、`PanelTransport` 类型，为全部新增/改动 `.mjs` 编写完整 JSDoc，通过 `npm run typecheck`。

---

## 5. 阶段四：测试升级、文档同步与回归验证

### 5.1 新增与重构测试

1. **Go 跨平台内存单测（新增）**：
   - `internal/automation/mcp_panel_test.go`：使用 `mcp.NewInMemoryTransports()` 验证：
     - **首次连接即生效（不依赖后台轮询）**：UI 连接挂资源与回调，无 UI 菜单连接仅展示 `panel_open`；
     - `server/discover` 拒绝协商（`discover && forms`）、`initialize` 握手、动态开关及 `forms` 工具/资源集合同步；
     - `panel_read`/`panel_action` 独立 Schema 拒绝错位字段、`open`/`workers` 返回结构化 `host` 能力、`approvalForm`/`approvalChoice` 解析；
     - `Registry` 槽位隔离：8 个并发读占满 `read` 槽时，面板 `receipt`/`steer`/`reply`/`cancel`/`review` 均可通过 `control` 槽；`control` 槽占满时明确返回 `capacity` 拒绝；`logs`/`result` 不双扣 `read` 槽；审批表单等待用户期间不持有节点请求槽位。
   - 扩充 `internal/workers/service_panel_test.go` 与 `service_panel_interactions_test.go`：验证非支持发起方（如 DeepSeek → AGY）仍不关联面板、非面板 ACP 轮次与面板轮次在 `ToolStatus`/`ExitCode` 及旁白归档上的对照行为、非 ACP 适配器在 `panelLinked=true` 时保持旁白去重、无 `preview` 但 `panelLinked=true` 仍触发浮窗延迟、`PanelWorkers` 批量 SQL 聚合等价性、`ListTurnPendingInteractions` 优先级保持。
   - 扩充 `internal/app/automation_panel_view_test.go`：验证白名单 DTO 不外泄内部字段、正确投影 `harness_id`/`supports_steer`/`can_review`，以及“宿主支持表单但目标不支持面板审批”的反例（`can_review=false` 且 `PanelShowing` 不被误调用、浮窗不被抑制）。
   - 更新 `internal/app/automation_panel_windows_test.go`、`automation_panel_approval_windows_test.go`、`internal/harnesses/desktop_panel_test.go` 对齐新 URI 与 `host.review_available`。
   - 新增 `web/panel/panel_bundle_test.go`（替换 `web/codex_panel_test.go`）：验证自动拓扑打包、模块私有同名标识符隔离、`import { a as b }` 别名与解构导出、拒绝不支持语法/循环/缺失导入、保留外链/脚本转义检查、`node --check`，以及 **真实 Node 运行时启动 bundle 至发出 `ui/initialize` 校验**。
2. **前端高速单测（新增，`node --test`）**：
   - `tests/desktop-panel-state.test.mjs`：覆盖目录首开选人竞态、跨页保选、未读标记、隐藏跨超一页轮次恢复重叠重置、流式预览与 commentary 合并、缺口标记、失联操作核对/放弃、`supports_steer=false` 输入态切换、宿主支持但 `can_review=false` 时不展示审批按钮且不上报 `visible_requests`。
   - `tests/workers-text-page.test.mjs`：覆盖 `workers-text-page.mjs` 全状态迁移与过期原因映射，并继续运行 `tests/workers-turn-detail.test.mjs`。
   - 扩充 `tests/worker-interaction-model.test.mjs`（单题 `multi_select && is_other`）与 `tests/web-dev-harnesses.test.mjs`（能力驱动开关、参数化文案、中英文无残留 `{...}` 占位符断言）。
3. **浏览器测试去耦**：
   - 将 `tests/workers-codex-panel-browser.mjs` 迁移为 `tests/workers-desktop-panel-browser.mjs`，每个场景独立创建 fixture，消除共享全局状态与跨用例下标断言；首页分页 fixture 补齐 `complete: false` 对齐真实 `ResultPage` 协议；完整保留 `8c4d986` 跨轮滚动与异步回包重采样测试、中英文零 `{...}` 占位符检查及旧轮多页前向日志补全验证。

### 5.2 规模约定与验收门禁

1. 按 [代码风格规范](../../code-style.md) 与 [AGENTS.md](../../../../AGENTS.md) 评估全部手写源码、测试与脚本：本次新增与修改的全部手写 Go/JS/CSS/HTML 文件均在 800 物理行以下（最大文件为既有 `internal/workers/store_turns.go` 约 700 行，其余新增/重构模块均在 560 行以下；生成词表 `web/sharedweb/i18n-catalog.mjs`、`internal/quickinput/assets/i18n-catalog.mjs` 与词表 JSON 数据文件按规范排除）。新增生产 Go 函数均不超过 100 行；既有 `internal/automation/registry.go` 的 `dispatchAuthorized`（150 行）保留统一鉴权与回执主路径；前端组件闭包工厂 `createDirectoryState`（102 行）、`createTurnStreamState`（104 行）、`createPanelInput`（117 行）、`createPanelTurn`（131 行）、`panelTimeline`（167 行）与 `mountDesktopPanel`（167 行）各自封装单一视图/状态切片的私有闭包与短子函数，进一步拆散会打破状态封装、增加跨对象参数传递，经评估保持现状可读性与内聚性最佳。
2. 全仓相关 Go 测试、`internal/archcheck`、前端 Node 单测（含 `workers-turn-detail.test.mjs`）、`npm run typecheck`、前端资源闭包校验、四层 i18n 守卫及无头浏览器端到端回归（在配置 `ASTERHAND_PLAYWRIGHT_MODULE` 与 `ASTERHAND_BROWSER_EXECUTABLE` 时）全部通过；真实 Codex Desktop 与在线 AGY 验收边界见[首期计划](../codex-desktop-antigravity/plan.md#验证与验收)与[测试指南](../../../../tests/README.md#codex-desktop-协作面板)。
3. 权威领域文档与导航链接同步更新，零死链、零过期引用。

```powershell
go test -count=1 ./internal/automation/... ./internal/app ./internal/harnesses ./internal/workers ./internal/archcheck ./cmd/asterhand ./cmd/asterhand-mcp ./web/panel
$nodeTests = @(Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File | Where-Object { $_.Name -match '^(desktop-panel|workers-|worker-interaction|web-dev-harnesses)' } | Sort-Object Name | ForEach-Object { $_.FullName })
node --test @nodeTests
npm run typecheck
node ./scripts/verify-frontend-assets.mjs
pwsh -NoProfile -File ./scripts/check-i18n.ps1
```
