# 聊天工具调用折叠与进行中进度提示

状态：实现、工程验证与本机用户验收已完成。涉及快捷输入持续聊天界面、工具活动分组与摘要展示、内联审批卡片外显及运行期国际化词表。

## 基本信息

- **功能名称**：`chat-collapsible-tool-groups`（聊天工具调用折叠与进行中进度提示）
- **目标与用户价值**：面向个人助手日常使用场景，将聊天消息流中连续的工具调用默认收起为单行自然语言摘要，避免多步工具调用刷屏遮挡对话正文；用户需要核查具体命令或文件目标时，点击摘要行即可展开完整工具列表（再次点击折叠）。在工具尚未完成时，通过旋转加载指示、实时动作文案、已完成计数与单步长耗时读秒明确反馈进展，避免用户误判卡死；待确认审批卡片始终外显在摘要下方，不因折叠而被遮挡。
- **状态及范围**：实现、工程验证与 Windows 本机用户验收已完成；未覆盖 macOS/Linux 桌面宿主。
- **关联 Rxx / Cxx / 领域需求 ID**：`R03`、`C02`、`AST-CHAT-02`、`AST-CHAT-08`、`AST-TOOLS-04`、`WEB-TOOLS-03`、`WEB-UX-01`、`WEB-UX-02`、`WEB-I18N-04`、`WEB-I18N-05`
- **相关领域 requirements / design 链接**：[Web 需求](../../../web/requirements.md)、[Web 设计](../../../web/design.md)、[持续会话设计](../../../assistant/conversations.md)、[日常操作覆盖清单](../../../automation/coverage.md)
- **ADR**：无新增架构决策（纯前端展示层组织与状态呈现优化，沿用既有工具摘要白名单、内联审批与运行期国际化架构）。

## 范围

- **本次实现**：
  - **跨消息连续工具段合并**：将两段可见正文或用户消息之间的所有连续工具调用（含单条消息内并行工具、连续多条纯工具消息、混合消息首尾衔接的相邻工具以及轮询注入的 `transient: 'tool'` 实时工具）归并为单个折叠工具组，严格保持文字与工具的发生顺序，不产生空助手气泡。
  - **默认折叠单行摘要（四态）**：
    1. **进行中（`started` / `queued`）**：左侧纯 CSS 旋转指示环 + 实时自然语言动作文案（单工具显示具体动作如“正在读取文件…”/“正在运行命令…”，多工具并行显示“正在执行 N 项操作…”）+ 已完成计数 + 单步持续 ≥ 3 秒的轻量读秒（如 `8s` / `1m 12s`）；
    2. **等待确认（`awaiting_approval`）**：左侧琥珀色状态点 + “等待你确认操作”摘要，并在摘要行下方独立外显原位 `.tool-approval-card`，无需展开列表即可操作，审批落定后卡片自动收起；
    3. **全部完成（`completed` / `reconciled`）**：左侧柔和完成图标 + 面向普通用户的自然语言汇总（单条直接展示结果词如“已读取文件”，多条展示总数及按查看/搜索/修改/命令/进度/其他归类的摘要，如“已完成 13 项操作（查看 9 · 修改 3 · 命令 1）”）；
    4. **存在异常终态（`failed` / `denied` / `approval_timeout` / `cancelled` / `unknown`）**：左侧警示/错误图标 + 在单行摘要尾部标出异常计数（如“已完成 12 项操作 · 1 项失败”），不强行撑爆消息流。
  - **点击展开/折叠与高度约束**：点击单行摘要（含键盘 `Enter`/`Space`）原地展开完整工具调用列表（复用现有 `toolActivity` 紧凑行，含工具名、目标摘要、状态与 `progress_card` 步骤列表），列表上限 `320px` 超出局部可滚（不阻断外层聊天滚动），再次点击摘要立即折叠。
  - **状态稳定性、双主题、无障碍与零隐藏功耗**：以组首条 `tool.id` 维护稳定组身份与展开记忆，在 500ms 轮询、`transient → persisted` 落盘交接、向上翻页合并和运行期中英切换中保留用户的展开/折叠状态与审批按钮 DOM 引用；支持星核/霜蓝双主题、`forced-colors` 高对比度、`prefers-reduced-motion` 静态降级，并在窗口隐藏时暂停本地读秒计时器与旋转动画。
- **明确非目标**：
  - 不修改后端会话/活动协议（`wire.ToolActivity`）、工具目标摘要提取规则（[tool-display.mjs](../../../../internal/executor/chatbridge/tool-display.mjs)）或 CLI/MCP 历史与活动接口。
  - 不在聊天界面展开未白名单化的完整工具入参、写入正文、补丁 diff 或原始命令输出。
  - 不新增专门的折叠偏好持久设置项或独立工具日志弹窗。
- **依赖和待验证假设**：
  - 依赖既有 `reconcile` 500ms 轮询、工具活动状态合并（[chat-model.mjs](../../../../internal/quickinput/assets/chat-model.mjs)）及同源 SVG 遮罩资源（`--icon-check`、`--icon-cross`、`--icon-alert`、`--icon-down`）。
  - 单步运行读秒由前端在活跃轮次期间本地计时（窗口隐藏暂停），重启或重新打开进行中会话时从本次观察起点计起，不增加后端请求。
- **验收用例及预期可见结果**：
  1. 连续触发多步工具调用（如 10+ 次 `list_dir` / `read_file` / `write_file` / `exec_command`）时，聊天界面仅展示 1 条单行摘要，对话正文不被刷屏顶出视野。
  2. 工具执行期间，单行摘要显示旋转指示并随步骤推进实时刷新动作与完成数；单条耗时 ≥ 3 秒时显示读秒且每秒递增，确认未卡住；结束后自动转为柔和完成态分类汇总。
  3. 点击单行摘要后原地展开完整工具列表（超过 `320px` 可局部滚动），再次点击折叠回单行；运行中途点开查看时，后续 500ms 刷新与落盘交接不会自动把它重新折起。
  4. 遇到需要人工审批的外部目录/提权命令时，即使工具组处于折叠态，无术语审批卡片仍直接显示在摘要下方，点击允许或拒绝一次即生效且审批完成后卡片自动收起。
  5. 切换中英文与星核/霜蓝主题后，摘要、展开列表和状态图标均原位更新，不丢失展开态、审批交互态或正文公式缓存。

## 实施与文档同步

- **实施步骤**：
  1. 同步编写本计划并更新领域权威文档（Web 需求、Web 设计、路线图与文档导航）。
  2. 在 [zh-CN.json](../../../../internal/i18n/locales/zh-CN.json) 与 [en-US.json](../../../../internal/i18n/locales/en-US.json) 补充 `quickinput.tools.*` 双语词条，运行 `node scripts/sync-i18n.mjs` 生成前端词表。
  3. 新增 [chat-tool-group.mjs](../../../../internal/quickinput/assets/chat-tool-group.mjs) 实现连续工具段切分、自然语言分类汇总、折叠组件与本地读秒计时，并在 [surface_resources.go](../../../../internal/inputassets/surface_resources.go) 白名单登记。
  4. 适配 [chat-activities.mjs](../../../../internal/quickinput/assets/chat-activities.mjs)（支持审批卡交由组外显槽承接）、[chat-renderer.mjs](../../../../internal/quickinput/assets/chat-renderer.mjs)（接入分组渲染、展开态记忆、翻页继承与可见性传递）、[chat-ui.mjs](../../../../internal/quickinput/assets/chat-ui.mjs)（窗口可见性透传与 `dispose` 清理）及 [chat.css](../../../../internal/quickinput/assets/chat.css)（双主题、动画降级、高对比与 `320px` 抽屉样式）。
  5. 更新并扩充前端与 Go 资源/国际化自动化测试，完成全套验证与文档链接核对。
- **必须更新的领域文档及实质内容**：
  - [Web 需求](../../../web/requirements.md)：更新 `WEB-TOOLS-03`，明确连续工具调用默认折叠为单行摘要、运行中动态指示与读秒、点击展开/折叠完整列表以及待确认卡片外显要求。
  - [Web 设计](../../../web/design.md)：更新“回复与历史”与“助手工具设置与聊天活动”，补充 `chat-tool-group.mjs` 的跨消息合并边界、四态摘要、外显审批槽、320px 抽屉滚动与可见性停表规则。
  - [开发路线图](../../roadmap.md) 与 [文档导航](../../../README.md)：登记本功能入口与当前验证状态。
- **契约、配置、安装、测试和用户说明变化**：
  - 仅在 [surface_resources.go](../../../../internal/inputassets/surface_resources.go) 静态资源白名单新增 `chat-tool-group.mjs`，不改变通信协议、配置文件或安装器契约。
- **日常操作与自动化覆盖一致性**：
  - 依据 [日常操作覆盖清单](../../../automation/coverage.md#本机持续会话工具能力)，聊天工具活动的展开/折叠与摘要聚合属于纯展示行为，等价结构化读取继续由公共 `messages_list` 与 `turn_activities_list/get` 提供；审批动作 `approve_tool` 维持人工例外不变。

## 规模与拆分评估

- 所有新增与修改的手写产品及测试文件均远低于 1000 物理行上限：`chat-tool-group.mjs`（`419` 行）、`chat-renderer.mjs`（`384` 行）、`chat-activities.mjs`（`89` 行）、`chat-ui.mjs`（`870` 行）、`chat.css`（`222` 行）、`surface_resources.go`（`83` 行）、`tests/chat-tool-group.test.mjs`（`305` 行）、`tests/chat-timeline.test.mjs`（`157` 行）；新增与改写函数均控制在 100 物理行以内，未触发大文件拆分。
- 既有单文件国际化词表 `zh-CN.json` / `en-US.json` 及自动生成的 `i18n-catalog.mjs` 沿用既有扁平词表与生成代码例外说明。
- 既有 `chatPanel`（`chat-ui.mjs`）本次仅新增可见性透传 2 行，不扩大其职责。

## 验证与维护

- **仓库测试入口与复现命令**：
  - 前端分组、时间线、审批、聊天交互与国际化回归：
    ~~~powershell
    node --test tests/chat-tool-group.test.mjs tests/chat-timeline.test.mjs tests/chat-approval.test.mjs tests/chat-model.test.mjs tests/chat-ui.test.mjs tests/chat-history.test.mjs tests/chat-receipt.test.mjs tests/automation-coverage.test.mjs
    ~~~
  - 国际化全栈静态守卫（词表对称、占位符、双向键引用与硬编码字面量）：
    ~~~powershell
    pwsh -NoProfile -File scripts/check-i18n.ps1 -Go go
    ~~~
  - Go 快捷输入资源闭包、安全头与全仓静态检查：
    ~~~powershell
    go test ./internal/quickinput ./internal/i18n -count=1
    go vet ./internal/quickinput/... ./internal/i18n/...
    ~~~
- **前置环境和未覆盖平台**：
  - Node 22+ 与 Go 工具链（版本见 [依赖清单](../../../../packaging/dependencies.json)）；已在 Windows 本机完成工程回归与覆盖安装后的实机用户验收，macOS/Linux 桌面宿主不在本功能验证范围。
- **相关功能与领域文档链接**：[聊天工具调用目标摘要展示](../chat-tool-call-summaries/plan.md)、[聊天历史顺序与分页修复](../chat-history-timeline/plan.md)、[受控提权脚本与外部目录执行（第二阶段）](../workspace-script-escalation/plan.md)。
- **当前能力边界及后续工作**：
  - 本期前端本地计时在窗口关闭重开后不追溯历史单步开始时刻；后续若需跨重启精确单步耗时，可在协议层评估为 `wire.ToolActivity` 补充只读 `started_at` 字段。
