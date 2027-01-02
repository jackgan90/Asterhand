# 桌面协作面板能力交集解耦与自由组合计划

## 基本信息

- **功能名称**：`desktop-panel-capability-matrix`（以双侧能力交集替代宿主×目标硬编码白名单，实现已落地宿主与目标 CLI 的自由组合）
- **目标与用户价值**：移除 `Codex Desktop → Antigravity CLI` 与 `Antigravity App → Codex CLI` 的组合白名单限制，将桌面协作面板的展示准入与原生审批准入统一收口为“宿主能力 × 目标 CLI 能力”的正交交集模型。已实现的两个宿主（Codex Desktop、Antigravity App）与两个目标 CLI（AGY CLI、Codex CLI）自动形成完整的 2×2 自由组合（含同系组合 `Antigravity App → AGY CLI` 与 `Codex Desktop → Codex CLI`，以及同一对话内混用多个受支持协作者）；同时在 `Codex Desktop → Codex CLI` 上启用原生审批表单体验，`Antigravity App` 下所有目标按宿主能力自动零延迟回退至 Asterhand 浮窗与 Web。
- **范围边界**：
  - **包含**：后端能力交集重构（移除 `supportsDesktopPanelPair` 白名单、对称收敛 `supportsPanelView` 与 `supportsPanelApproval`）、启用 Codex CLI 目标的 `SupportsPanelApproval`、对应跨平台与 Windows 端到端单测更新及权威领域文档同步。
  - **不包含**：不新增 Claude Code 或 DeepSeek Harness 的前后端面板逻辑，不新增新的宿主渲染壳层，不为尚未落地的非 HTML 宿主做提前抽象，不改变公共 CLI/MCP 操作（`harnesses_list/get`、`workers_*`）的 JSON Schema 与业务权限规则。
- **关联需求 ID**：[全局需求](../../../overview/requirements.md) R10、C06；[桌面协作总计划](../desktop-harness-collaboration/plan.md) DESKTOP-01 至 06；[执行器需求](../../../executors/requirements.md) EXEC-HARNESS-15、16；[自动化需求](../../../automation/requirements.md) AUTO-HARNESS-10；[Web 需求](../../../web/requirements.md) WEB-HARNESS-09。
- **相关领域文档**：
  - [执行器需求](../../../executors/requirements.md) / [执行器设计](../../../executors/design.md)
  - [自动化需求](../../../automation/requirements.md) / [自动化设计](../../../automation/design.md) / [使用指南](../../../automation/usage.md)
  - [Web 需求](../../../web/requirements.md) / [Web 设计](../../../web/design.md)
  - [桌面协作总计划](../desktop-harness-collaboration/plan.md) / [路线图](../../roadmap.md) / [文档导航](../../../README.md)
- **ADR 评估**：延续已接受的 [ADR-007 桌面协作面板与主控共用 Worker 服务](../../../automation/adr/007-desktop-harness-panels.md) 与 [ADR-008 Codex Desktop 原生表单收集单次人工审批](../../../automation/adr/008-codex-desktop-approval.md)，未新增外部信任边界或协议机制，无需新增 ADR。

---

## 1. 架构认知模型与能力交集设计

将桌面协作面板的兼容性判断从手写 `(Host, Target)` 白名单切换为双侧正交能力交集：

1. **宿主侧能力（`internal/harnesses.Capabilities`，内部字段 `json:"-"` 不进入公共 Schema）**：
   - `SupportsDesktopPanel`：宿主已实现面板承载入口、传输桥与逐请求线程/对话归属提取（当前 `codex=true`、`antigravity=true`，其余 `false`）。
   - `SupportsDesktopPanelReview`：宿主已证实支持必须人工交互的原生表单审批（当前 `codex=true`、`antigravity=false`）。
2. **目标 CLI 侧能力（`internal/workers.AdapterDescriptor`）**：
   - `SupportsPanelView`：目标适配器已满足规范化面板视图契约（稳定 `item_id`、工具/旁白/终答分离、可见正文流与终答去重，当前 `antigravity=true`、`codex=true`，其余 `false`）。
   - `SupportsPanelApproval`：目标适配器的权限审批详情已完整归一化并支持 `allow_once` / `deny` 单次决策回调（当前 `antigravity=true`、`codex=true`，其余 `false`）。
   - `SupportsSteering` / `CommentarySeparatedByTools`：继续按目标协议真实能力独立声明，驱动输入区模式与服务端旁白归档。
3. **单一权威裁决（`internal/workers`）**：
   - **展示准入**（`Service.supportsPanelView(callerID, harnessID)`）：`callerCaps.SupportsDesktopPanel && desc.SupportsPanelView`。
   - **原生审批准入**（`Service.supportsPanelApproval(callerID, harnessID)`）：`s.supportsPanelView(callerID, harnessID) && callerCaps.SupportsDesktopPanelReview && desc.SupportsPanelApproval`。
   - **降级规则**：当 `supportsPanelView` 为真但 `supportsPanelApproval` 为假（如 Antigravity 下审批 AGY 或 Codex），面板仍完整展示权限详情且不显示无效审批按钮，同时 `popupInteractionDetailsLocked` 零延迟立即弹出 Asterhand 浮窗与 Web 队列，绝不施加 6 秒面板去重延迟。

### 当前 2×2 能力交集矩阵

| 发起宿主 App | 目标协作者 CLI | 侧栏展示 (`supportsPanelView`) | 原生表单审批 (`supportsPanelApproval`) | 审批处理路径 |
|---|---|---|---|---|
| Codex Desktop | Antigravity CLI (AGY) | 支持 | 支持 | Codex 原生必选表单（6 秒浮窗去重）+ 浮窗/Web 兜底 |
| Codex Desktop | Codex CLI | 支持 | 支持 | Codex 原生必选表单（含工作目录/分列读写路径/网络目标，6 秒浮窗去重）+ 浮窗/Web 兜底 |
| Antigravity App | Codex CLI | 支持 | 不支持（宿主限制） | 侧栏只读展示完整详情 + 零延迟弹浮窗/Web |
| Antigravity App | Antigravity CLI (AGY) | 支持 | 不支持（宿主限制） | 侧栏只读展示完整详情 + 零延迟弹浮窗/Web |

> 同一对话内同时向 AGY 与 Codex CLI 派发任务时，两个协作者共享同一 `thread_key` 并共同出现在侧栏目录中，切换协作者时前端自动按 `worker.harness_id` 更新图标、名称、插话模式与审批按钮可用性。

---

## 2. 模块改动清单

1. **[internal/workers/adapter_descriptor.go](../../../../internal/workers/adapter_descriptor.go)**：
   - 在 `codexAdapterDescriptor()` 中开启 `SupportsPanelApproval: true`（[automation_panel_review.go](../../../../internal/app/automation_panel_review.go) 已完整支持 Codex 的 `Workdir`/`WritePaths`/`ReadPaths`/`NetworkTarget`/`NetworkRequested`/`ScopeIncomplete`/`Command` 与标题格式化，[codex_interactions.go](../../../../internal/workers/codex_interactions.go) 已完整支持三类审批的 `allow_once`/`deny`）。
2. **[internal/workers/service_panel_interactions.go](../../../../internal/workers/service_panel_interactions.go)**：
   - 新增 `Service.supportsPanelView(callerID, harnessID string) bool`，并将 `Service.supportsPanelApproval(callerID, harnessID string) bool` 收口为在 `supportsPanelView` 成立的前提下同时校验 `SupportsDesktopPanelReview && SupportsPanelApproval`。
3. **[internal/workers/service_send.go](../../../../internal/workers/service_send.go)**：
   - 删除硬编码白名单函数 `supportsDesktopPanelPair`，在 `admitSend` 中统一改为 `in.PanelThread != "" && s.supportsPanelView(in.CallerID, w.HarnessID)`。
4. **前端核对**：
   - [web/panel/desktop-panel-app.mjs](../../../../web/panel/desktop-panel-app.mjs)、[web/panel/desktop-panel-state.mjs](../../../../web/panel/desktop-panel-state.mjs)、[web/panel/desktop-panel-input.mjs](../../../../web/panel/desktop-panel-input.mjs) 与 [web/panel/desktop-panel.html](../../../../web/panel/desktop-panel.html) 已完全由 `worker.harness_id`、`worker.supports_steer`、`host.review_available` 与 `item.can_review` 驱动，无需新增前端逻辑分支。

---

## 3. 验收条件与验证方式

### 验收条件

1. **展示能力交集**：`Codex → AGY`、`Codex → Codex`、`Antigravity → Codex`、`Antigravity → AGY` 四种组合在携带有效线程线索时均绑定面板线程、首轮触发 `OpenPanel` 并持久化终答 `answer_item_ids`；不支持面板的发起方或目标（Claude Code、DeepSeek Harness）仍不绑定面板。
2. **同对话多协作者混用**：同一对话内依次派发 AGY 与 Codex CLI 两个协作者时，`PanelWorkers(thread)` 同时返回两者且保留各自 `harness_id`、统计与独立轮次时间线。
3. **审批准入与浮窗去重**：
   - `Codex → AGY` 与 `Codex → Codex` 均满足 `CanReviewPanelApproval == true`，通过 `panel_review` 展示完整表单（含 Codex 扩展审批字段）并支持 `allow_once` / `deny`，可见展示时享有 6 秒浮窗去重；
   - `Antigravity → AGY` 与 `Antigravity → Codex` 均满足 `CanReviewPanelApproval == false`，零延迟直弹浮窗，面板展示不会误抑制浮窗。
4. **规模与边界**：全部改动生产文件均低于 310 物理行、改动函数均低于 100 物理行（[service_panel_test.go](../../../../internal/workers/service_panel_test.go) 新增能力矩阵与同对话混用覆盖后达 807 物理行，触及 800 行提醒线、仍低于 1000 行软约束，聚焦面板线程归属、终答条目清理与增量预览测试，保持单文件内聚无需拆分），无公共 Schema 变化，不触碰 Claude Code / DeepSeek 适配器逻辑。

### 复现验证命令

```powershell
go test -count=1 ./internal/workers ./internal/app ./internal/automation/... ./internal/harnesses ./internal/archcheck ./web/panel
$nodeTests = @(Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File | Where-Object { $_.Name -match '^(desktop-panel|workers-|worker-interaction|web-dev-harnesses)' } | Sort-Object Name | ForEach-Object { $_.FullName })
node --test @nodeTests
npm run typecheck
node ./scripts/verify-frontend-assets.mjs
pwsh -NoProfile -File ./scripts/check-i18n.ps1
```

> 已完成上述 Windows 自动化工程验证与本机真实桌面宿主（Codex Desktop 与 Antigravity App）用户验收。
