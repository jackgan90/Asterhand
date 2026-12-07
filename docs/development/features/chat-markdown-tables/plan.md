# 聊天 Markdown 表格渲染

状态：实现、工程验证（含前端单测、国际化守卫、Go 资源闭包与 Windows 原生 WebView2 渲染/复制/双主题验证）与本机用户验收均已完成。涉及快捷输入持续聊天界面的 GFM 管道表格解析、受控 DOM 渲染、窄窗口排版、源码复制与双主题样式。

## 基本信息

- **功能名称**：`chat-markdown-tables`（聊天 Markdown 表格渲染）
- **目标与用户价值**：当助手在持续聊天中以业界通用的 GFM（GitHub Flavored Markdown）管道表格输出结构化对比或清单时，直接渲染为可读的语义化表格，而非分散的 `|...|` 纯文本，同时在 680 DIP 窄窗口下保持列宽可读、超宽局部横滚、不截断高度与原生选中复制能力。
- **状态及范围**：实现、工程验证与 Windows 本机用户验收已完成；未覆盖 macOS/Linux 桌面宿主。
- **关联 Rxx / Cxx / 领域需求 ID**：`R03`、`C02`、`WEB-CHAT-05`、`WEB-CHAT-11`、`WEB-CHAT-18`、`WEB-I18N-04`
- **相关领域 requirements / design 链接**：[Web 需求](../../../web/requirements.md)、[Web 设计](../../../web/design.md)、[日常操作覆盖清单](../../../automation/coverage.md)
- **ADR**：无新增架构决策（沿用现有“词法先行保护代码/公式 + 受控 DOM 白名单建树 + 有界回退”的聊天渲染架构）。

## 范围

- **本次实现**：
  - **独立 GFM 管道表格模块**：新增 [chat-table.mjs](../../../../internal/quickinput/assets/chat-table.mjs) 并登记到 [surface_resources.go](../../../../internal/quickinput/surface_resources.go) 静态资源白名单。
  - **标准语法与单元格内容**：
    - 识别表头行 + 分隔/对齐行（支持 `---`、`:---`、`:---:`、`---:`）+ 连续数据行；支持可选首尾 `|`、转义竖线 `\|`、缺列补空与多列截断。
    - 消费 [chat-markup.mjs](../../../../internal/quickinput/assets/chat-markup.mjs) 产出的 token 流，仅在普通文本 token 内切分列，天然保护单元格内的行内代码（含 `` `a | b` `` 与 GFM 转义 `` `a \| b` ``）及行内 KaTeX 数学公式（含 `$|x|$` 与 `$\|v\|$`）。
    - 单元格内复用粗体、斜体、行内代码与行内数学公式渲染，并仅对无属性字面 `/<br[ \t]*\/?>/i` 按白名单创建受控 `<br>` 换行元素，禁止 `innerHTML` 及其他任意 HTML 标签。
  - **流式稳定性与资源预算**：
    - 表头与分隔行完整后即时成表；流式最后一行半截（列未补全或缺少行尾 `|`）安全按临时数据行补空渲染，避免整表在表格与纯文本间闪烁；标题/引用/列表项/空行或不含未转义 `|` 的后续正文立即结束表格，避免误吞段落。
    - 单表预算上限：最多 `24` 列、`200` 行数据、`1000` 个单元格；单条消息累计表格单元格上限 `1500` 个；单单元格 `<br>` 上限 `16` 个；同步将 [chat-renderer.mjs](../../../../internal/quickinput/assets/chat-renderer.mjs) 富文本标记退化阈值由 `256` 放宽至 `1024`（保留 `32,768` UTF-16 code unit 上限），避免正常含表与行内代码的回复误退化为纯文本；超限时无损回退为普通文本段落，不丢弃原文。
  - **窄窗口排版、顶栏复制与双主题样式**：
    - 在 [chat.css](../../../../internal/quickinput/assets/chat.css) 增加 `.chat-table-block`、`.chat-table-bar`、`.chat-table-wrap` 与 `.chat-table` 样式：与代码块 `.chat-code` / `.chat-code-bar` 视觉统一，顶栏固定于表格上方（左侧本地化「表格 / Table」，右侧「复制表格 / Copy table」按钮），不随下方宽表横向滚动移出视野；点击按钮经受限 `copy` 桥复制该表格的原始 GFM Markdown 文本（沿用 64 KiB 上限与超限提示）。
    - 内层 `.chat-table-wrap` 限制 `max-width: 100%; overflow-x: auto;` 局部横向滚动，**不限高**（随外层消息区自然纵向滚动，避免嵌套纵向滚轮冲突）；单元格通过 `th::after` 零高度撑宽建立真实最小列宽防止多列表格挤成单字竖排，普通文字按词折行、长行内代码 `overflow-wrap: anywhere` 避免撑破气泡；表头对齐通过受控 `data-align` 属性映射，完整适配星核（深色）、霜蓝（浅色）与 Windows `forced-colors` 高对比度模式；语言切换时通过 `data-i18n-role` 仅原位更新顶栏文案，保留表格 DOM 不重建。
- **明确非目标**：
  - 不解析模型输出的原始 HTML `<table>` 或引入第三方 Markdown/HTML Sanitizer 依赖。
  - 不提供表格排序、筛选、编辑或吸顶限高容器。
  - 不修改后端消息协议、CLI/MCP 接口或主 Web 管理页任务详情展示。
- **依赖和待验证假设**：
  - 依赖现有原生 ES Module 嵌入闭环、`chat-markup.mjs` 词法保护、`chat-math.mjs` 公式预算与 Windows WebView2 桌面测试入口。
- **验收用例及预期可见结果**：
  1. 类似 3 列功能对比表（含中文标题、多个行内代码芯片与长说明文字）在 680 DIP 聊天窗口内渲染为清晰网格表格，不挤成单字竖排，不撑破气泡，紧随其后的普通段落不被吞入表格。
  2. 多列宽表（如 7–8 列）在表格容器内出现局部横向滚动条，各列保持可读宽度且不触发外层 `#chat-scroll` 横向滚动；超长表格（如 25+ 行）不设内部纵向滚动条，随聊天窗口整体顺滑滚动。
  3. 对齐语法（左/中/右）、转义 `\|`、行内代码内 `|` 与 `\|`、行内公式 `$|x|$` / `$\|v\|$`、粗斜体及单元格 `<br>` / `<br/>` / `<br />` 均正确渲染；`<br onclick=...>`、`<script>`、`<img>` 与代码块内 `|...|` 均按纯文本/代码安全展示。
  4. 流式逐段到达（表头→未闭合分隔行→完整分隔行→半截数据行→完整行）过渡稳定无异常、无整表反复闪跳；超宽/超长/超多 `<br>` 的异常输入触发有界回退且完整保留原文。
  5. 切换星核/霜蓝主题与中英语言时，表格样式对比度清晰、顶栏文案（「表格 / Table」「复制表格 / Copy table」）原位更新且表格 DOM 不丢失；点击「复制表格」复制该表格完整原始 GFM Markdown 文本。

## 实施与文档同步

- **实施步骤**：
  1. 编写本计划并同步更新 Web 需求与设计文档。
  2. 新增 [chat-table.mjs](../../../../internal/quickinput/assets/chat-table.mjs) 实现 GFM 表格行切分、分隔行校验、安全 DOM 构建与单元格预算，并在 [surface_resources.go](../../../../internal/quickinput/surface_resources.go) 白名单登记。
  3. 更新 [chat-renderer.mjs](../../../../internal/quickinput/assets/chat-renderer.mjs) 接入按行组块与表格识别、单元格内白名单 `<br>` 及富文本标记阈值调整；更新 [chat.css](../../../../internal/quickinput/assets/chat.css) 增加表格容器、列宽折行、对齐与双主题/高对比度样式。
  4. 新增前端单元测试 [chat-table.test.mjs](../../../../tests/chat-table.test.mjs) 与原生 WebView2 表格渲染/溢出/双主题测试，运行全套相关测试、国际化守卫与文档链接核对。
- **必须更新的领域文档及实质内容**：
  - [Web 需求](../../../web/requirements.md)：在 `WEB-CHAT-05` 补充表格引用并新增 `WEB-CHAT-18`，明确 GFM 管道表格、白名单 `<br>`、无高度上限局部横滚、流式稳定与有界回退要求。
  - [Web 设计](../../../web/design.md)：更新“回复与历史”与“组件、安全与可扩展性”，补充 `chat-table.mjs` 职责、安全边界、窄窗口排版策略、以及更新后的富文本标记与表格资源预算。
  - [开发路线图](../../roadmap.md) 与 [文档导航](../../../README.md)：登记本功能计划入口及当前验证状态。
- **契约、配置、安装、测试和用户说明变化**：
  - 在 [surface_resources.go](../../../../internal/quickinput/surface_resources.go) 资源白名单新增 `chat-table.mjs`，在双语词表新增 `quickinput.render.table_label` / `quickinput.render.copy_table` 并同步生成前端词表；无 API、配置或安装器变化。
- **日常操作与自动化覆盖一致性**：
  - 依据 [日常操作覆盖清单](../../../automation/coverage.md#聊天任务与节点)，Markdown 表格渲染属于纯前端展示增强，不新增或改变业务操作；结构化消息原文读取继续由公共 `messages_list` / `messages_get` 提供。

## 规模与拆分评估

- 所有新增与修改的手写产品及测试文件均远低于 1000 物理行上限：`chat-markup.mjs`（`89` 行）、`chat-table.mjs`（`204` 行）、`chat-renderer.mjs`（`469` 行）、`chat.css`（`261` 行）、`surface_resources.go`（`83` 行）、`surface_experience_windows_test.go`（`367` 行）、`tests/chat-table.test.mjs`（`277` 行）；新增与改写函数均控制在 100 物理行以内（最长函数 `TestNativeChatMarkdownTables` 为 `78` 行、`formattedBlocks` 约 `66` 行），未触发大文件拆分。
- 既有单文件国际化词表 `zh-CN.json` / `en-US.json` 及自动生成的 `i18n-catalog.mjs` 沿用既有扁平词表与生成代码例外说明。

## 验证与维护

- **仓库测试入口与复现命令**：
  - 前端表格、公式、渲染与国际化回归：
    ~~~powershell
    node --test tests/chat-table.test.mjs tests/chat-math.test.mjs tests/chat-timeline.test.mjs tests/chat-tool-group.test.mjs tests/chat-approval.test.mjs tests/chat-ui.test.mjs tests/i18n-runtime.test.mjs tests/i18n-guard.test.mjs
    ~~~
  - 国际化静态守卫：
    ~~~powershell
    pwsh -NoProfile -File scripts/check-i18n.ps1 -Go go
    ~~~
  - Go 快捷输入资源闭包、安全头与静态检查：
    ~~~powershell
    go test ./internal/quickinput ./internal/i18n -count=1
    go vet ./internal/quickinput/... ./internal/i18n/...
    ~~~
  - Windows 原生 WebView2 桌面渲染与布局检查（需交互式桌面与 WebView2）：
    ~~~powershell
    $env:ASTERHAND_CHAT_GATE = '1'
    go test ./internal/quickinput -run '^TestNativeChatMarkdownTables$' -count=1 -v
    Remove-Item Env:\ASTERHAND_CHAT_GATE
    ~~~
- **前置环境和未覆盖平台**：
  - 需要 Node 22+ 与 Go 工具链；原生 WebView2 测试仅覆盖 Windows 交互桌面，macOS/Linux 桌面宿主未覆盖。
- **相关功能与领域文档链接**：[聊天展示与桌面窗口体验](../chat-desktop-experience/plan.md)、[聊天工具调用折叠与进行中进度提示](../chat-collapsible-tool-groups/plan.md)、[Web 需求](../../../web/requirements.md)、[Web 设计](../../../web/design.md)。
- **当前能力边界及后续工作**：
  - 后续若需要列宽拖拽、TSV/CSV 多格式导出或更完整的 CommonMark 块嵌套（如引用内嵌表格），可在保持无 `innerHTML` 安全契约的前提下独立迭代。
