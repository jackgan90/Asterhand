# 编程协作者 Markdown 表格与轻量富文本渲染

状态：实现、工程验证（含 393 项前端单测、国际化全栈守卫、Go 静态资源闭包/安全头测试及 Windows 原生 WebView2 共享表格回归验证）与本机用户验收均已完成。涉及将聊天端零依赖 GFM 管道表格与安全 Markdown 渲染能力抽离为跨端共享模块，并接入 Web「编程协作者」的任务说明、结果正文与中断前部分输出展示。

## 基本信息

- **功能名称**：`worker-markdown-tables`（编程协作者 Markdown 表格与轻量富文本渲染）
- **目标与用户价值**：让 Web「编程协作者」轮次详情中的「任务说明」「结果正文」及「中断前部分输出」直接将 GFM（GitHub Flavored Markdown）管道表格渲染为可读的语义化网格表格，并保持与快捷输入持续聊天一致的轻量 Markdown 呈现（行内代码、围栏代码块、粗斜体、标题、列表、引用、表格/代码顶栏复制、窄容器局部横滚与双主题适配），消除阅读裸 `|...|` 文本的负担。
- **状态及实施授权范围**：实现、工程验证与 Windows 本机用户验收均已完成；未覆盖 macOS/Linux 平台。用户已确认采用统一复用方案（任务说明 `160px`、结果正文 `340px` 维持原有高度上限，工作树快照保持原样）。
- **关联 Rxx / Cxx / 领域需求 ID**：`R10`、`C02`、`WEB-CHAT-05`、`WEB-CHAT-18`、`WEB-HARNESS-05`、`WEB-HARNESS-08`、`WEB-I18N-04`
- **相关领域 requirements / design 链接**：[Web 需求](../../../web/requirements.md)、[Web 设计](../../../web/design.md)、[日常操作覆盖清单](../../../automation/coverage.md)
- **ADR**：无新增架构决策（沿用现有 `web.Files` 跨端原生 ES module 共享机制与“词法保护 + 无 `innerHTML` 受控 DOM 白名单 + 有界回退”架构）。

## 范围

- **本次实现**：
  - **跨端共享 Markdown 与表格内核（单一事实源）**：
    - 将原快捷输入私有模块下沉并统一为 `web/` 下的零依赖共享资源：[markdown-markup.mjs](../../../../web/sharedassets/markdown-markup.mjs)、[markdown-table.mjs](../../../../web/sharedassets/markdown-table.mjs)、[markdown-render.mjs](../../../../web/sharedassets/markdown-render.mjs) 与 [markdown.css](../../../../web/sharedassets/markdown.css)，全部纳入 [web/embed.go](../../../../web/embed.go)。
    - 在 [surface_resources.go](../../../../internal/inputassets/surface_resources.go) 精确白名单中放行 `/web/sharedassets/markdown-markup.mjs`、`/web/sharedassets/markdown-table.mjs`、`/web/sharedassets/markdown-render.mjs` 与 `/web/sharedassets/markdown.css`，同步更新 [surface_assets_windows_test.go](../../../../internal/inputassets/surface_assets_windows_test.go) 静态闭包校验；原 `internal/quickinput/assets/chat-markup.mjs`、`chat-table.mjs` 改为薄 re-export，[chat-renderer.mjs](../../../../internal/quickinput/assets/chat-renderer.mjs) 与 [index.html](../../../../internal/quickinput/assets/index.html) / [chat.css](../../../../internal/quickinput/assets/chat.css) 直接复用同一内核与样式，聊天端外部行为、类名与安全策略保持完全不变。
    - `markupTokens(text, {parseMath = true})` 增加可选 `parseMath` 开关：聊天端默认 `true`（保留 KaTeX 公式词法保护），编程协作者端传 `false`（不依赖 KaTeX，同时避免 Shell/PowerShell/代码中的 `$env:PATH`、`$1` 等变量被误识别为数学公式）。
  - **Web「编程协作者」接入**：
    - 新增 [workers-markdown.mjs](../../../../web/sharedweb/workers-markdown.mjs) 适配 `renderMarkdown`：
      - 覆盖轮次详情中的「任务说明」（`prompt`）、「结果正文」（`answer`）及「中断前部分输出」（`partial` 与 `trn.partial_output` 兜底）。
      - 维持原有显示框尺寸契约：`.worker-prompt-block` `max-height: 160px`、`.worker-answer-block` `max-height: 340px`，由外层块承载纵向滚动且不设置 `overscroll-behavior: contain`（滚到底后自然续滚 `.workers-detail`）；内部表格 `.md-table-wrap` 仅启用 `overflow-x: auto` 局部横滚，不设内部纵向限高，避免嵌套纵向滚动条。
      - 适配 `32 KiB` 分页续读（`loadRest`）：将协作者富文本退化阈值设为 `65536` UTF-16 码元与 `2048` 标记（保留单表 `24` 列 / `200` 行 / `1000` 单元格、单块累计 `1500` 单元格、单单元格 `<br>` `16` 个上限），避免首轮续读跨过 32 KiB 即退化为纯文本；超限时无损回退 `<pre class="md-plain-text">`，保留原文与文本长度语义。
      - 表格与代码块顶栏配备「复制表格 / Copy table」「复制代码 / Copy code」按钮，经 `browserActions().copy` 复制原始 GFM Markdown 或代码正文，遵守 `64 KiB` UTF-8 按钮复制上限；复制成功在按钮原地短暂反馈「已复制 / Copied」，超限或失败通过弹窗状态与通知提示用户手动选中 Ctrl+C。
    - 在 [app.js](../../../../web/app.js)、[workers-panel.mjs](../../../../web/workers-panel.mjs) 与 [workers-timeline.mjs](../../../../web/workers-timeline.mjs) 透传 `copy` 与状态回调。[轮次视图](../../../../web/workers-turn-view.mjs)保持 `bodySig` 缓存与 `scrollTop` 恢复机制，2 秒轮询刷新日志时不重建富文本与表格 DOM，语言切换即时更新顶栏按钮文案。
    - 在 [workers.css](../../../../web/workers.css) 收窄 `.worker-turn-detail > h4` 选择器避免覆盖正文内 Markdown 标题，增加 `.worker-rich-block` 容器样式；在 [markdown.css](../../../../web/sharedassets/markdown.css) 显式规范 `.md-code-bar button` / `.md-table-bar button` 样式以兼容主 Web 全局主按钮样式，完整覆盖星核/霜蓝双主题与 Windows `forced-colors` 高对比度模式。
    - 在 `internal/i18n/locales/zh-CN.json` 与 `en-US.json` 新增 `web.workers.*` 渲染与复制词条并执行 `node scripts/sync-i18n.mjs` 同步生成前端词表。
- **明确非目标**：
  - 不改动「工作树快照」（`renderVCSSnapshot` 展示结构化 Git 元数据与文件路径，不走 Markdown 解析，避免误解析路径特殊字符）。
  - 不改动「角色提示」（2 行折叠纯文本）、「运行日志」（结构化日志行）及上下文快照正文（`WEB-HARNESS-06` 禁止渲染）。
  - 不解析原始 HTML `<table>`、不引入第三方依赖或向主 Web 引入 KaTeX，不修改后端 API、CLI 或 MCP 契约。
- **依赖和待验证假设**：
  - 依赖 `web.Files` 嵌入闭环、`internal/quickinput` 静态白名单与模块闭包测试，以及浏览器 `navigator.clipboard.writeText`（本地 loopback 安全上下文可用）。
- **验收用例及预期可见结果**：
  1. 编程协作者「结果正文」与「任务说明」包含 GFM 管道表格（含中文标题、多个行内代码路径与说明文字）时，直接渲染为清晰网格表格，行内代码与表格对齐正常、不撑破容器，表后段落不被吞入表格。
  2. 多列宽表在表格容器内出现局部横向滚动条，顶栏与「复制表格」按钮固定不随横滚移出视野；表格内部不出现独立纵向滚动条，整体随结果框（`340px`）或任务说明框（`160px`）顺滑滚动并在首尾续滚右侧详情区。
  3. 转义 `\|`、行内代码内 `|` 与 `\|`、代码块内 `|...|`、Shell `$env:PATH` / `$1` 变量、单元格无属性 `<br>`/`<br/>` 与恶意 HTML（`<br onclick=...>`、`<script>`、`<img>`）均按安全规则正确处理。
  4. 中断前部分输出或分页截断导致的半截表格行稳定展示，点击「加载剩余内容」拼合后自动渲染完整表格且保持滚动位置；2 秒轮询追加日志不重置表格与选区。
  5. 点击「复制表格」「复制代码」可复制原始 Markdown/代码并在按钮原地提示「已复制」，超过 `64 KiB` 提示改用 Ctrl+C；星核/霜蓝双主题与中英切换正常；「工作树快照」显示与原有完全一致；快捷输入聊天表格与公式功能零回归。

## 实施与文档同步

- **实施步骤**：
  1. 编写本功能计划并同步更新 Web 需求、Web 设计、覆盖清单、路线图与文档导航。
  2. 将 `chat-markup.mjs`、`chat-table.mjs` 及共享渲染逻辑/样式抽离为 `web/sharedassets/markdown-markup.mjs`、`web/sharedassets/markdown-table.mjs`、`web/sharedassets/markdown-render.mjs` 与 `web/sharedassets/markdown.css`，登记 `web/embed.go` 与 `internal/inputassets/surface_resources.go`，重构 `chat-renderer.mjs` / `chat.css` 复用共享内核。
  3. 新增 `web/sharedweb/workers-markdown.mjs` 与对应 `web.workers.*` 双语词条，接入 `web/app.js`、`web/workers-panel.mjs`、`web/workers-timeline.mjs`、`web/workers.css` 与 `web/index.html`。
  4. 新增 `tests/workers-markdown.test.mjs`，同步更新 `tests/workers-timeline.test.mjs` 与 `internal/inputassets/surface_assets_windows_test.go`，运行全套 Node/Go/i18n/WebView2 回归测试并核对文档链接与文件规模。
- **必须更新的领域文档及实质内容**：
  - [Web 需求](../../../web/requirements.md)：在 `WEB-HARNESS-05` 补充说明并新增 `WEB-HARNESS-08`，明确编程协作者任务说明/结果正文/部分输出的 GFM 表格与轻量 Markdown 安全渲染、高度契约与工作树快照边界。
  - [Web 设计](../../../web/design.md)：更新“持续聊天面板 → 组件、安全与可扩展性”与“Coding Harness 设置与 Worker 观测”，记录 `web/sharedassets/markdown-*.mjs` / `web/sharedassets/markdown.css` 跨端共享架构及 `web/sharedweb/workers-markdown.mjs` 预算与复制语义。
  - [日常操作覆盖清单](../../../automation/coverage.md)：注明编程协作者 Markdown/表格渲染与表格复制属纯前端展示增强，结构化原文读取继续由公共 `workers_result`（`part=answer|prompt`）提供。
  - [开发路线图](../../roadmap.md) 与 [文档导航](../../../README.md)：登记本功能入口与验证状态。
- **契约、配置、安装、测试和用户说明变化**：
  - 新增共享静态资源入 `web/embed.go` 与 `internal/inputassets/surface_resources.go` 白名单；新增 `web.workers.*` 渲染与复制双语词条；无 API、配置或安装器变化。
- **日常操作与自动化覆盖一致性**：
  - 属于纯前端展示增强，不新增或改变任何业务操作；原文读取等价接口继续为公共 `workers_result`。

## 规模与拆分评估

- 所有新增与修改的手写产品及测试文件均低于 1000 物理行软阈值，未触发超限文件拆分：`web/sharedassets/markdown-markup.mjs`（`91` 行）、`web/sharedassets/markdown-table.mjs`（`204` 行）、`web/sharedassets/markdown-render.mjs`（`245` 行）、`web/sharedassets/markdown.css`（`81` 行）、`web/sharedweb/workers-markdown.mjs`（`79` 行）、`web/workers-timeline.mjs`（`987` 行）、`web/workers-panel.mjs`（`568` 行）、`web/workers.css`（`137` 行）、`internal/quickinput/assets/chat-markup.mjs`（`1` 行）、`internal/quickinput/assets/chat-table.mjs`（`10` 行）、`internal/quickinput/assets/chat-renderer.mjs`（`295` 行，较抽离前减少 `174` 行）、`internal/quickinput/assets/chat.css`（`214` 行，较抽离前减少 `47` 行）、`internal/inputassets/surface_resources.go`（`95` 行）、`internal/inputassets/surface_assets_windows_test.go`（`73` 行）、`tests/workers-markdown.test.mjs`（`345` 行）、`tests/workers-timeline.test.mjs`（`996` 行）。
- 本次新增与修改函数均控制在 100 物理行以内（最长新增函数 `formattedBlocks` 为 `68` 行）；既有闭包工厂 `createTurnTimeline` / `workersPanel` 沿用[编程协作者轮次时间线计划](../worker-turn-timeline/plan.md#规模与拆分评估)既有例外说明；扁平国际化词表 `zh-CN.json` / `en-US.json` 与生成的 `i18n-catalog.mjs` 沿用既有生成代码与扁平词表例外。

## 验证与维护

- **仓库测试入口与复现命令**：
  - 前端 Markdown、表格、编程协作者与国际化全量回归：
    ~~~powershell
    node --test tests/workers-markdown.test.mjs tests/workers-timeline.test.mjs tests/workers-turn-detail.test.mjs tests/workers-timeline-render.test.mjs tests/workers-panel.test.mjs tests/chat-table.test.mjs tests/chat-math.test.mjs tests/chat-timeline.test.mjs tests/chat-tool-group.test.mjs tests/chat-approval.test.mjs tests/chat-ui.test.mjs tests/i18n-runtime.test.mjs tests/i18n-guard.test.mjs
    ~~~
  - 国际化全栈守卫：
    ~~~powershell
    pwsh -NoProfile -File scripts/check-i18n.ps1 -Go go
    ~~~
  - Go 静态资源闭包、MIME 安全头与静态检查：
    ~~~powershell
    go test -count=1 ./internal/app -run TestWebModulesUseExecutableMIMEWithNoSniff
    go test -count=1 ./internal/quickinput ./internal/i18n
    go vet ./internal/app/... ./internal/quickinput/... ./internal/i18n/... ./web/...
    ~~~
  - 快捷输入原生 WebView2 表格渲染与双主题验证（需交互式桌面与 WebView2）：
    ~~~powershell
    $env:ASTERHAND_CHAT_GATE = '1'
    go test ./internal/inputhost -run '^TestNativeChatMarkdownTables$' -count=1 -v
    Remove-Item Env:\ASTERHAND_CHAT_GATE
    ~~~
- **前置环境和未覆盖平台**：
  - 需要 Node 22+ 与 Go 工具链；原生 WebView2 测试仅覆盖 Windows 交互桌面，macOS/Linux 未覆盖。
- **相关功能与领域文档链接**：[聊天 Markdown 表格渲染](../chat-markdown-tables/plan.md)、[编程协作者轮次时间线与任务上下文](../worker-turn-timeline/plan.md)、[Web 需求](../../../web/requirements.md)、[Web 设计](../../../web/design.md)。
- **当前能力边界及后续工作**：
  - 后续若需在主 Web 任务卡片详情或协作者角色提示中启用同款 Markdown 渲染，或为表格增加 CSV/TSV 导出，可直接复用 `web/sharedassets/markdown-render.mjs` 独立迭代。
