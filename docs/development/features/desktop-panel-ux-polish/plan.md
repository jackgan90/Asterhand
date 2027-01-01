# 桌面协作面板前端交互体验优化计划

## 协作者应用图标

依据 [R10](../../../overview/requirements.md) 和 [WEB-HARNESS-09](../../../web/requirements.md)，在[共享面板标题](../../../../web/panel/desktop-panel.html)按当前协作者选择图标。Codex Desktop 中的 AGY 使用 Antigravity 图标，Antigravity App 中的 Codex 使用 Codex 图标。保留通用星形作为默认图标。仅影响面板内部，沿用[自动化读取方式](../../../automation/coverage.md)。

图形来自 [@lobehub/icons-static-svg 1.107.0](https://registry.npmjs.org/@lobehub/icons-static-svg/-/icons-static-svg-1.107.0.tgz)，[MIT 许可](https://github.com/lobehub/lobe-icons/blob/c71762f85b4eb965f369de91a1063cd5cebbd623/LICENSE)随模板内嵌，商标归各品牌所有。核对原始文件的 SHA-256 后使用其图形和滤镜，保留原始视框，移除重复标题，由面板控制显示尺寸和可见性。

| 包内文件 | SHA-256 |
|---|---|
| `icons/codex-color.svg` | `4a2f43ce46b5b6e3722c95088f88d26ef91e6a8c2e598e70642a1c54367386e4` |
| `icons/antigravity-color.svg` | `652128cf55a28bb958563ee372d0bd00208d9e6fd446f523f77aafd811eef8ca` |

按[桌面面板测试说明](../../../../tests/README.md#codex-desktop-协作面板)配置 Edge，运行 `go test -count=1 ./web/panel`。核对两种宿主的打包页面、切换协作者时图标与文字同步、未知类型和空列表恢复默认图标。在深浅主题和窄面板下检查图形完整、刷新按钮与下拉框仍可用。

## 基本信息

- **功能名称**：`desktop-panel-ux-polish`（桌面协作面板前端交互体验优化：工具调用默认折叠、处理中动效、下拉选择无残留外框与自适应流式吐字）
- **目标与用户价值**：面向 Antigravity App（Codex CLI 协作者）与 Codex Desktop（Antigravity CLI 协作者）共享的桌面协作侧栏，聚焦四项高频视觉与交互痛点：
  1. 将穿插在协作者阶段说明之间的连续工具调用输出（如命令执行、自动审批记录等）默认折叠为带下拉箭头的单行摘要入口，点击展开/收起，既避免工具日志刷屏遮挡正文，又保留随时查阅的完整明细入口；
  2. 为“正在处理 / 正在生成”状态提示增加 `.` → `..` → `...` 循环动效（支持隐藏停帧与减少动态效果降级），直观传达任务仍在推进而非停滞；
  3. 修复多 Worker 下拉列表通过鼠标切换后焦点外框持续滞留不消失的问题，同时完整保留键盘导航的 `:focus-visible` 可达性；
  4. 将轮询批量跳出的实时流式输出（`.live`）改为从上到下、从左到右自适应速率的渐进式文本呈现，输出快时自动提速紧跟、输出慢时平缓展开，兼顾自然阅读节奏与低延迟。
- **状态及实施授权范围**：已完成代码实现、领域文档同步、自动化工程验证及 Windows 本机 Antigravity App 实机用户验收；原生 `<select>` 深色模式弹出首帧闪白现象已确认暂维持原生实现。
- **关联 Rxx / Cxx / 领域需求 ID**：[全局需求](../../../overview/requirements.md) `R10`、`C02`、`C06`、`C08`；[Web 需求](../../../web/requirements.md) `WEB-HARNESS-09`、`WEB-I18N-04`、`WEB-I18N-05`；[开发治理需求](../../requirements.md) `DEV-02`、`DEV-04`、`DEV-10`、`DEV-11`、`DEV-12`。
- **相关领域文档**：
  - [Web 需求](../../../web/requirements.md)
  - [Web 设计](../../../web/design.md)
  - [桌面 Harness 原生协作总计划](../desktop-harness-collaboration/plan.md)
  - [Antigravity App 调用 Codex CLI 计划](../antigravity-desktop-codex/plan.md)
  - [日常操作覆盖清单](../../../automation/coverage.md)
- **ADR 评估**：无新增架构决策。本次全部为共享桌面协作面板前端视图、样式与展示节奏优化，不改变宿主 MCP 协议、后端数据结构、权限边界或公共 CLI/MCP 操作，沿用 [ADR-007](../../../automation/adr/007-desktop-harness-panels.md)。

---

## 范围

### 本次实现

1. **连续工具调用默认折叠与点击展开**：
   - 在单轮日志区（`panelEvents`）中，`commentary`（阶段说明）与 `steer`（运行中插话）继续直接内联展示，不遮挡自然语言进度说明；
   - 两段可见正文之间的连续非正文活动（`command`、`edit`、`mcp`、`search`、`tool`、`read`、`approval_auto`、`plan`、`system` 等）自动归并为单个 `<details class="tool-group">`，默认折叠（`open = false`），摘要栏左侧提供可旋转 90° 的下拉箭头图标并按当前语言显示条目数及运行/失败汇总（如“工具调用 · 5 条”、“工具调用 · 4 条 · 运行中”、“工具调用 · 5 条 · 1 项失败”）；
   - 点击摘要栏原地展开/折叠完整 `.event` 列表（保留原有状态标签、退出码、时间戳与命令/摘要明细），跨轮询增量追加、“较早的日志”前向合并、终答去重后相邻组合并、轮次转终态及运行期中英切换均稳定保留用户展开/折叠状态。
2. **处理中 1→2→3 点循环动效**：
   - `.live` 状态区改为持久节点原地更新（避免因 `turn.progress` 或轮询更新反复销毁重建导致动画跳回第一帧），将 `web.desktop_panel.waiting` / `waiting_generic` 去掉静态尾部省略号，由 `.live-dots` 内三枚等基线圆点通过 CSS `steps(1, end)` 呈现 `.` → `..` → `...` 循环；
   - 面板隐藏或离开视口时通过根元素 `data-paused="true"` 暂停 CSS 动画零闲置耗电；在 `@media (prefers-reduced-motion: reduce)` 下自动降级为静态三点。
3. **多 Worker 下拉框指针切换无残留外框**：
   - 采用文档级捕获阶段键盘/指针模态追踪与白名单 `data-keyboard-focus="true"`（`#workers:focus` / `:focus-visible` 默认无外框，仅键盘导航显式标记 `data-keyboard-focus="true"` 时绘制外框）；即使 Windows Chromium/Electron 原生 `<select>` 弹菜单触发临时 `blur`/重聚焦也不会误显外框；指针切换 `change` 时立即与次拍双保险 `blur()` 释放焦点。
4. **自适应速率渐进式流式吐字**：
   - 新增零 DOM 独立模块 [web/panel/desktop-panel-stream.mjs](../../../../web/panel/desktop-panel-stream.mjs)，以 `createAdaptiveTextStreamer` 在 `requestAnimationFrame` 驱动下按码点安全边界（不截断 UTF-16 代理对）逐步展示 `.live-body` 文本，天然呈现从上到下、从左到右的流式阅读观感；
   - 结合到达速率 EMA（加速/减速不对称响应，输出变慢时更快回落）与按积压量分档的追赶时域（防积压拉远），在速度下限与上限间平滑阻尼过渡；活跃流式输出期间将面板轮询缩短至 `450ms`（非流式活跃轮次维持 `1000ms`、空闲维持 `4500ms`），降低采样延迟并更准确反映实时吐字速率；
   - 首次挂载已积累较长预留正文（> 160 字符）时直接就位，避免重放历史旧文本；在底部跟随时随渐进增高自动跟随滚动（上滚后立即尊重用户阅读位置）；支持 `prefers-reduced-motion: reduce` 即时显示、面板隐藏停帧（恢复时直达最新正文）、折叠轮次收尾及切换/销毁时取消动画帧。

### 明确非目标

- 不修改 Go 后端事件采集、SQLite 日志存储、MCP 工具协议或公共 CLI/MCP Schema。
- 不改变主 Web「编程协作者」弹窗的轮次日志布局与样式。
- 不对历史已完成轮次的正文或已确认的 Markdown 阶段说明施加打字机重放动画，避免破坏静态查阅速度或半截 Markdown 排版。
- 不引入任何前端构建工具或运行期 npm 依赖。

### 依赖和待验证假设

- 依赖 `web/embed.go` 现有通配嵌入（`desktop-panel*.mjs`）与 `web/panel/panel_bundle.go` 自动静态相对导入拓扑打包；新模块严格遵守打包器支持的不可变 ESM 子集。
- 依赖宿主浏览器/WebView 的 `requestAnimationFrame` 与 CSS 动画支持；无 `requestAnimationFrame` 的无头单测环境自动同步直出文本。

### 验收用例及预期可见结果

1. **工具调用默认折叠与展开**：协作者输出“阶段说明”后连续执行命令与自动审批，侧栏在阶段说明下方仅展示一条默认折叠的下拉入口（如 `▸ 工具调用 · 5 条`）；点击箭头原地展开查看完整明细，再次点击收起；运行中点开后，后续轮询新增工具条目追加至同组且不自动重新折起；存在非零退出码或失败工具时摘要以警示色提示失败计数。
2. **处理中循环动效**：协作者进入“正在处理”或“正在生成”时，左侧状态点与文案右侧依次循环显示 `.` → `..` → `...`，轮询刷新期间不中断跳帧；面板切走或隐藏后暂停动画。
3. **多 Worker 切换无残留外框**：多 Worker 场景下用鼠标点击顶部下拉框切换至另一个运行中或已完成 Worker，下拉框外框立即消失，不再停留在已完成 Worker 页面；使用键盘 `Tab` 聚焦该下拉框时仍显示清晰焦点外框。
4. **自适应渐进流式吐字**：协作者连续吐字时文本逐字从左到右、逐行从上到下平滑显现；输出变快时吐字随之加快、不与实时输出脱节，输出变慢时节奏随之放缓；位于底部时随新增行自然跟滚，手动上滚后暂停跟随；切换至中/英文与明/暗主题无占位符残留且零控制台报错。

---

## 实施与文档同步

- **实施步骤**：
  1. 新建本功能计划，并同步更新 [Web 需求](../../../web/requirements.md)、[Web 设计](../../../web/design.md)、[开发路线图](../../roadmap.md) 与 [文档导航](../../../README.md)。
  2. 更新 [zh-CN.json](../../../../internal/i18n/locales/zh-CN.json) 与 [en-US.json](../../../../internal/i18n/locales/en-US.json) 词条并执行 `node ./scripts/sync-i18n.mjs` 生成前端词表。
  3. 新增 [web/panel/desktop-panel-stream.mjs](../../../../web/panel/desktop-panel-stream.mjs)，更新 [web/panel/desktop-panel-turn.mjs](../../../../web/panel/desktop-panel-turn.mjs)、[web/panel/desktop-panel-app.mjs](../../../../web/panel/desktop-panel-app.mjs) 与 [web/panel/desktop-panel.css](../../../../web/panel/desktop-panel.css)。
  4. 新增 [tests/desktop-panel-stream.test.mjs](../../../../tests/desktop-panel-stream.test.mjs)，扩充 [tests/desktop-panel-state.test.mjs](../../../../tests/desktop-panel-state.test.mjs)、[web/panel/panel_bundle_test.go](../../../../web/panel/panel_bundle_test.go) 与 [tests/workers-desktop-panel-browser.mjs](../../../../tests/workers-desktop-panel-browser.mjs)。
  5. 运行 Go 测试、`node --test`、`npm run typecheck`、前端资源与四层国际化守卫及本地链接核查，记录实际验证边界。
- **必须更新的领域文档及实质内容**：
  - [Web 需求](../../../web/requirements.md)：更新 `WEB-HARNESS-09`，明确桌面协作面板的连续工具调用默认折叠/展开、处理中 1→2→3 点循环动效、多 Worker 指针切换焦点无残留外框及自适应流式吐字要求。
  - [Web 设计](../../../web/design.md)：更新“桌面协作面板（Codex Desktop 与 Antigravity App）”章节，登记 `web/panel/desktop-panel-stream.mjs` 职责、工具分组边界与状态保持、`.live-dots` 持久节点与暂停机制、下拉框指针/键盘焦点区分及自适应流式吐字与轮询节奏。
  - [开发路线图](../../roadmap.md) 与 [文档导航](../../../README.md)：补充本功能入口链接。
- **契约、配置、安装、测试和用户说明变化**：
  - 仅前端模块与 i18n 词表变更，无配置文件、安装脚本、HTTP/Peer 或公共 CLI/MCP 契约变化；`web/embed.go` 既有通配嵌入自动包含新 `.mjs` 模块。
- **日常操作与自动化覆盖一致性**：
  - 依据 [日常操作覆盖清单](../../../automation/coverage.md)，工具调用折叠展开、处理中动效、下拉焦点样式与流式吐字动画均属纯前端展示与交互体验优化，不引入新业务操作；结构化日志与活动读取继续由公共 `workers_logs` / `workers_wait` 等价提供。

---

## 规模与拆分评估

- **全部手写生产代码均低于 800 物理行提醒值**：[web/panel/desktop-panel-stream.mjs](../../../../web/panel/desktop-panel-stream.mjs)（`246` 行）、[web/panel/desktop-panel-turn.mjs](../../../../web/panel/desktop-panel-turn.mjs)（`668` 行）、[web/panel/desktop-panel-app.mjs](../../../../web/panel/desktop-panel-app.mjs)（`699` 行）、[web/panel/desktop-panel.css](../../../../web/panel/desktop-panel.css)（`190` 行）；新增测试文件 [tests/desktop-panel-stream.test.mjs](../../../../tests/desktop-panel-stream.test.mjs)（`213` 行）、[tests/desktop-panel-turn-ui.test.mjs](../../../../tests/desktop-panel-turn-ui.test.mjs)（`447` 行）、[tests/desktop-panel-ux-browser.mjs](../../../../tests/desktop-panel-ux-browser.mjs)（`161` 行）与 [web/panel/panel_bundle_test.go](../../../../web/panel/panel_bundle_test.go)（`325` 行）均低于 800 行。
- **800–1000 行提醒文件评估**。约 950 行的[面板浏览器测试入口](../../../../tests/workers-desktop-panel-browser.mjs)负责挂载测试宿主和调度各场景，只增加图标用例的导入与调用。图标切换和其他交互断言集中在[面板交互测试](../../../../tests/desktop-panel-ux-browser.mjs)，共用现有的协作者夹具和页面清理逻辑。
- **函数规模评估**：本次全部新增函数（`createAdaptiveTextStreamer` `98` 行、`panelLiveView` `79` 行、`createToolGroup` `61` 行、`summarizeToolGroup` `54` 行、`bindWorkersKeyboardFocus` `46` 行、`prependEventBlocks` `40` 行、`appendEventBlocks` `29` 行、`mergeAdjacentToolGroups` `14` 行、`snapCodePointBoundary` `10` 行、`computeNextStreamRate` `9` 行、`nextArrivalRate` `6` 行、`isToolGroupEntry` `4` 行）均控制在 100 物理行以内；既有闭包组件工厂 `panelEvents`（`108` 行）、`createPanelTurn`（由 `131` 行收口至 `118` 行）、`panelTimeline`（`195` 行）与 `mountDesktopPanel`（`227` 行）各自封装单一视图生命周期闭包，拆散会暴露内部私有状态并增加跨函数参数传递，评估后保持内聚。
- 词表 JSON 与自动生成的 `web/sharedweb/i18n-catalog.mjs` 按[代码风格规范](../../code-style.md)排除。

---

## 验证与维护

- **仓库测试入口与复现命令**：
  ~~~powershell
  go test -count=1 ./web/panel ./internal/i18n ./internal/archcheck
  $nodeTests = @(Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File | Where-Object { $_.Name -match '^(desktop-panel|workers-|worker-interaction|web-dev-harnesses)' } | Sort-Object Name | ForEach-Object { $_.FullName })
  node --test @nodeTests
  npm run typecheck
  node ./scripts/verify-frontend-assets.mjs
  pwsh -NoProfile -File ./scripts/check-i18n.ps1
  ~~~
- 无头浏览器回归测试在配置 `ASTERHAND_PLAYWRIGHT_MODULE` 与 `ASTERHAND_BROWSER_EXECUTABLE` 后通过 `go test -count=1 -run TestDesktopPanelBrowser ./web/panel` 执行；未配置时跳过且不计为通过。
- **前置环境和未覆盖平台**：Node 24+、Go 1.27+；真实 Antigravity App 与 Codex Desktop 侧栏的肉眼流畅度与热更新验收由用户在 Windows 本机复核，macOS/Linux 宿主不在本次验证范围。
- **相关功能与领域文档链接**：[桌面 Harness 原生协作总计划](../desktop-harness-collaboration/plan.md)、[Antigravity App 调用 Codex CLI 计划](../antigravity-desktop-codex/plan.md)、[桌面协作面板架构重构计划](../desktop-panel-architecture-refactor/plan.md)、[桌面协作面板三级热更新](../desktop-panel-hot-reload/plan.md)。
- **当前能力边界及后续工作**：自适应吐字覆盖实时生成中的 `.live` 预览文本；若单条极短阶段说明在两次轮询间隙内已完全结束并直接以 Markdown 落入日志流，则直接以完整 Markdown 展示以保证排版稳定。
