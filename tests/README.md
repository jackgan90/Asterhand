# 测试入口

[Windows 本地录屏验证](../docs/development/features/screen-recording/validation.md)覆盖合成写盘、音频对齐、受限预览与 Windows 桌面联调。另有[采集方式对照实验](../docs/development/features/screen-recording/plan.md#复现与验收)。显式桌面测试按批次采集，已有对照数据用 `node tests/recording/verify.mjs <results.json>` 离线复核，无需再录屏。

工作区工具并发的基线探针使用 `node scripts/probe-workspace-concurrency.mjs --runtime <prepared-runtime>/node_modules/openclaw` 配合相关并发回归；第一阶段受限工作区脚本执行、Windows `WRITE_RESTRICTED` 沙箱预检（`E1`–`E3`）、四级停止及本地 Gateway 脚本测试入口与边界见[脚本执行验证方案](../docs/development/features/workspace-script-execution/validation.md)，第二阶段 Tier 2 `OrdinaryToken` 受控提权、五层规则、`TOCTOU` 防篡改、`turbo` 零污染及聊天/设置 UI 交互回归见[受控提权验证方案](../docs/development/features/workspace-script-escalation/validation.md)。

聊天中工具与文字的顺序、空消息过滤、历史翻页及混合文本全文读取，见[聊天历史顺序与分页计划](../docs/development/features/chat-history-timeline/plan.md#验证入口与边界)。包含固定 OpenClaw 的 32 次工具调用跨页回归，以及公共读取与前端状态更新测试。

<a id="codex-desktop-协作面板"></a>

## 桌面协作面板（Codex Desktop 与 Antigravity App）

按[热更新计划第 5 节](../docs/development/features/desktop-panel-hot-reload/plan.md)在 Windows 下用锁定 Go、Node 和 PowerShell 7 执行工程检查。[打包测试](../web/panel/panel_bundle_test.go)验证逐字节一致性和诊断页握手，[节点测试](../internal/app/automation_panel_source_test.go)覆盖来源选择与安装隔离，[MCP 测试](../internal/automation/mcp_panel_html_test.go)覆盖动态读取、撤权及旧版回退。[来源脚本测试](../scripts/test-panel-live-source.ps1)和[安装夹具](../scripts/test-local-install-entry.ps1)在隔离目录验证首次初始化、工作树切换与清除顺序。[Codex 回读验收](../docs/development/features/codex-panel-bridge-reload/plan.md)分别验证宿主与桥。`TestDesktopPanelHTML` 在 Node 验证两个入口的真实启动顺序、首开回放与补刷。`TestDesktopPanelBrowser` 额外运行旧入口与新版响应、CSP 强制和仅报告策略、模块失败、重试、拒绝访问及销毁场景。实机记录初次升级后，保存业务改动且不预读，关闭页签后只开一次，检查实际布局、计算样式、脚本和原任务。

跨平台内存协议测试位于 [internal/automation/mcp_panel_test.go](../internal/automation/mcp_panel_test.go) 与 [internal/automation/mcp_panel_preview_test.go](../internal/automation/mcp_panel_preview_test.go)，通过 `mcp.NewInMemoryTransports()` 验证首连即生效（含 Codex UI/目录连接、Antigravity `aux_pane` 与无 UI 交互式 `agy` CLI 零残留、`server/discover` 表单/UI 协商回落与在线开关）、`panel_read`/`panel_action` 独立 Schema 隔离、`preview_mode`/`preview_cursor` 严格 `OptionalString` 校验与 `preview_incremental` 能力标志、Antigravity 精简 `panel_open` 响应、首次派发一次性 `next_step` 引导、结构化 `host` 能力附加、`AllowApprovalForms=false` 隐藏 `panel_review`、中英文审批表单解析及 `Registry` 读写/控制槽位隔离（不双扣且读槽满载不阻断控制与审批）。前端纯状态、增量实时预览与分页滚动交接、普通 Web 日志、Web 审批卡片、文本分页与设置开关单测分别位于 [desktop-panel-state.test.mjs](desktop-panel-state.test.mjs)、[desktop-panel-preview-sync.test.mjs](desktop-panel-preview-sync.test.mjs)、[workers-turn-detail.test.mjs](workers-turn-detail.test.mjs)、[workers-approval.test.mjs](workers-approval.test.mjs)、[workers-text-page.test.mjs](workers-text-page.test.mjs)、[worker-interaction-model.test.mjs](worker-interaction-model.test.mjs) 与 [web-dev-harnesses.test.mjs](web-dev-harnesses.test.mjs)；面板内联打包器的自动拓扑发现、模块作用域隔离、禁用语法拒绝及真实 Node 启动至 `ui/initialize` 校验（覆盖 `codex` 与 `antigravity`）位于 [web/panel/panel_bundle_test.go](../web/panel/panel_bundle_test.go)。

`TestCodexPanelStdio` 与 `TestAntigravityPanelStdio` 分别使用真实 stdio MCP 子进程验证 Codex（目录连接 + UI 对话连接）与 Antigravity（`antigravity.google/conversation_id` + Codex CLI 目标接纳 + 首次提示 + `panel_open` + `panel_read` + 开关停用）的端到端链路。实机检查分别在 Codex Desktop（New tab → Open → …）与 Antigravity App（右侧 `Plugins → Asterhand`）核对自动弹出、手动重开、主题融合、对话隔离与停用行为。

`TestCodexPanelFirstDispatch` 核对 `workers_send` 成功结果上的面板地址、拒绝后重试、回执重放、跨连接与跨对话派发、非 UI 客户端及手动先打开。`TestPanelFirstOpenConcurrentAndReopen` 和 `TestPanelThreadsUpgradeAndRetention` 检查并发、重启、升级与清理轮次。实机在一个新对话中先后派发给两个协作者，检查首次显示、未读、切走和关闭后不打断当前工作。再在另一新对话中手动先开面板，确认首轮派发只在原面板刷新。

在 Windows 上运行以下命令。默认使用临时节点、真实 MCP 子进程和可控的 AGY / Codex / Claude Code 适配器。测试派发与续聊、按线程隔离、授权开关、操作回执（含 Claude Code `delivery_mode="tool_boundary"`）、被动读问题、回答、插话与停止。默认不注册到日常 Codex 实例。`TestCodexPanelApproval` 从客户端协议探测到原生表单，再到 Worker 回调，验证单次允许和拒绝、暂不处理后重开、取消、无效选择、Web 抢先处理、权限变化及其他线程隔离（覆盖 AGY、Codex CLI 与 Claude Code CLI）。`TestPanelPopupFollowsOnlyVisibleRequests` 用虚拟时钟验证面板持续展示时浮窗去重、6 秒回退及不支持面板审批的目标、秘密输入与 CLI 的即时提醒。[internal/workers/claude_panel_test.go](../internal/workers/claude_panel_test.go) 专门覆盖 Claude Code 流式 `text_delta` 预览、多文本块唯一 `ItemID`、工具前阶段说明与终答去重、审批详情归一化、含插话轮次保守 `LocalClose` 回收与同线程三目标混用。

```powershell
go test -count=1 -run '^TestCodexPanel|^TestAntigravityPanel|^TestPanel|^TestDesktopPanel|^TestBundleESModules' -v ./internal/automation ./internal/app ./internal/workers ./internal/harnesses ./web/panel
```

- 为验证[完整内嵌页面](workers-desktop-panel-browser.mjs)，将 `ASTERHAND_PLAYWRIGHT_MODULE` 设为本机 Playwright ESM 模块入口（`playwright/index.mjs`）的绝对路径，将 `ASTERHAND_BROWSER_EXECUTABLE` 设为 Edge 或 Chromium 可执行文件的绝对路径，执行 `go test -count=1 -v -run '^TestDesktopPanelBrowser$' ./web/panel`。未配置时浏览器测试跳过。浏览器使用独立夹具、受限 iframe 和测试宿主，覆盖同轮与跨轮自动跟随、上滚暂停、刷新期间点击“回到最新”、前轮结果迟到、终态多页前向日志补全、`supports_steer=false` 与 `can_review=false` 降级、原生表单调用、审批完整工作目录/读写路径/网络授权显示、宿主 `styles.variables` 色板融合与换肤旧变量清理、`--font-mono`、空答提示与错误语言切换原位重译、Codex 实时流转终态移除重复终答行、围栏代码续读、中英文零 `{...}` 占位符、侧栏隐藏后停止定时读取和待办回报、重新显示后补读等页面行为。
- 可选的真实 AGY 联调需要已安装并登录官方 `agy.exe`，会占用模型额度。设置 `$env:ASTERHAND_LIVE_AGY_PANEL='1'` 后执行 `go test -v -count=1 -run '^TestCodexPanelAntigravityLive$' ./internal/app`。临时工作区只提供随机样本，检查读取工具事件、面板、主控与 Worker 服务的回答。要核验编译后的产品入口，另设置 `ASTERHAND_AUTOMATION_BINARY` 为本次构建的 `asterhand.exe` 绝对路径。结束后移除本次测试设置的环境变量。
- 在真实桌面应用中，分别按 [Codex 首期验收表](../docs/development/features/codex-desktop-antigravity/plan.md#日常场景)（[原型验证](../docs/development/features/codex-desktop-antigravity/preflight.md)）与 [Antigravity 验收清单](../docs/development/features/antigravity-desktop-codex/plan.md#本机-windows-真实桌面验收清单用户验收--ap6)（[原型验证](../docs/development/features/antigravity-desktop-codex/preflight.md)）验证随包分发、自动打开、手动重开、主题融合、审批边界与持续协作。

## 自动化CLI/MCP

常规 `go test ./...` 和前端全量测试包含公共注册、UI 覆盖登记、持久收据、历史/日志、批处理及未保存草稿接手。源码对应关系和真实产品验收边界见[自动化验证](../docs/development/features/agent-automation/validation.md)。构建脚本强制执行注册/schema 与 UI 入口覆盖守卫。

Windows 下使用固定工具链构建并测试实际 CLI/MCP 应用进程（仅连接测试建立的临时节点，无在线模型调用）：

```powershell
go build -trimpath -o out/automation-validation/asterhand.exe ./cmd/asterhand
$env:ASTERHAND_AUTOMATION_BINARY = [IO.Path]::GetFullPath('out/automation-validation/asterhand.exe')
go test ./internal/app -run '^TestCLIAndRealMCPStdioSharePipeBusinessOperation$' -count=1
Remove-Item Env:\ASTERHAND_AUTOMATION_BINARY
```

未设置该环境变量时，测试仍启动真实 stdio MCP 测试子进程，并直接调用同一 CLI 入口；这不能代替上面的实际应用二进制检查。普通/管理员跨用户管道权限、实体 IME、真实模型、双机和安装升级按验证说明单独验收。

## 其他功能

脚本图撤销重做、操作合并、保存基线与容量检查见[编辑历史计划](../docs/development/features/graph-edit-history/plan.md)。`graph-history.test.mjs` 验证快照和容量，`graph-editor.test.mjs` 与 `local-command-management.test.mjs` 验证编辑/保存；`graph-history-browser.mjs` 用实际 Edge 与内存 API 检查原生文字撤销和图快捷键，运行前配置方法见计划。

统一脚本图命令的接纳竞争、同轮多实例日志、原子换轮、容量、恢复与跨实例分屏，见[统一命令验证](../docs/development/features/unified-command-runs/validation.md)。旧非托管启动和自动合并用例已由统一图执行与独立注册规则替代。

本地脚本图的依赖、失败/停止竞争、节点恢复、并行日志和编辑验证见[脚本图验证](../docs/development/features/local-script-graphs/validation.md)。

日志自动刷新期间的工具栏文字、可用状态与焦点稳定，以及主动操作替代在途自动读取，见[日志工具栏稳定性](../docs/development/features/log-toolbar-refresh-stability/plan.md)。包含前端并发回归及真实 WebView2 双主题双语言的 DOM/透明度检查。

脚本图日志模式、独立节点历史分页、稀疏输出和分屏交互验证见[日志体验验证](../docs/development/features/script-graph-log-experience/validation.md)。

运行期中英双语切换、系统/浏览器语言分级匹配、独立语言更新与并发防覆盖、结构化错误延迟本地化、DOM/KaTeX 无损局部刷新及 G1—G4 静态硬编码守卫检查见[国际化验证说明](../docs/development/features/internationalization-framework/validation.md)（包含 `tests/i18n-guard.test.mjs`、`tests/i18n-runtime.test.mjs` 与 `internal/i18n/guard_test.go`）。

本地快捷命令的启动参数、IPC 去重、真实 WebView2 列表及 Web CRUD 检查见[本地命令验证](../docs/development/features/local-quick-commands/validation.md)。当前统一执行规则以[统一命令验证](../docs/development/features/unified-command-runs/validation.md)为准，原生界面专项显式启用，不调用模型。

命令列表和无匹配状态下 Esc 一次隐藏快捷窗口、重新呼出保留查询与输入法保护，见[命令模式 Esc 验证](../docs/development/features/command-mode-escape-hide/plan.md)。真实 WebView2 回归还记录连续隐藏/呼出的所有高度请求及中间帧，覆盖单项、多项滚动、空态和展开态，防止临时缩小再恢复造成裁切闪动。

收起态输入框自动高度的真实折行、删除回缩、十行滚动、可调预留行与原生窗口验证，见[自动高度验证](../docs/development/features/compact-input-auto-height/validation.md)。几何 fixture 只验证事件/策略，真实 WebView2 与实体桌面边界分开记录。

聊天三态标签、冷启动连接、隐藏恢复以及真实 OpenClaw 在本机模拟模型返回 401 时的零额外探测验证，见[连接状态计划](../docs/development/features/chat-connection-status/plan.md)。

聊天启动队列的顺序、取消、恢复、IPC 帧预算与固定 OpenClaw 集成测试见[操作队列验证](../docs/development/features/chat-operation-queue/validation.md)。实际安装后的快速重启和实体桌面验收独立进行。

无模型凭据启动、按功能准入、明确未接收与未知投递区分、取消/重复请求及诊断持久化见[按需模型配置验证](../docs/development/features/on-demand-model-readiness/validation.md)。普通测试不调用在线模型；锁定 OpenClaw 的本地受控模型测试需显式启用。

快速本地安装的指纹、缓存、目录候选与完整包互操作验证见[快速本地安装验证](../docs/development/features/fast-local-install/validation.md)；跨 Git worktree 共享本地构建缓存（OS 默认路径、`-CacheDir` / `ASTERHAND_LOCAL_CACHE_DIR`、多条目 LRU 淘汰、全局 `.run.lock`、旧 `out/` 按需导入与运行时键 LF 守卫）由 `test-fast-local-install.ps1` 与 `test-local-install-entry.ps1` 覆盖，详见[跨 Worktree 共享本地构建缓存计划](../docs/development/features/shared-local-build-cache/plan.md)。隔离基本节点测试不调用模型、不修改活跃安装或真实桌面。

安装后清理用 [test-install-retention.ps1](../scripts/test-install-retention.ps1) 验证最近三个版本、当前安装、在用程序和独占文件的保护，覆盖两个独立安装中相同的版本名。详细运行方式和实际升级验证见[安装版本保留计划](../docs/development/features/installed-version-retention/plan.md)。

聊天公式、动态回复状态、拖动和任务栏窗口的自动化与实体桌面边界见[聊天桌面体验验证](../docs/development/features/chat-desktop-experience/validation.md)。包含本地 KaTeX 完整性、公式安全/预算、位置/DPI 逻辑与真实 WebView2 双主题检查。跨端共享的 GFM 管道表格解析、安全白名单 `<br>`、流式/分页稳定性、资源预算与真实 WebView2 布局/横滚检查覆盖于 `tests/chat-table.test.mjs`、`tests/workers-markdown.test.mjs` 与 `TestNativeChatMarkdownTables`，复现入口见[聊天 Markdown 表格计划](../docs/development/features/chat-markdown-tables/plan.md#验证与维护)与[编程协作者 Markdown 表格计划](../docs/development/features/worker-markdown-tables/plan.md#验证与维护)。

持续聊天新增提示词、即时气泡、快捷键和正文完整性测试，原生 Gateway/真实模型/WebView2 命令与人工边界见[提示词与交互验证](../docs/development/features/chat-prompt-interaction/validation.md)。

独立宿主、主进程草稿、权限矩阵与退出清理的当前验证入口见[进程隔离验证](../docs/development/features/quick-input-process-isolation/validation.md)。

Web 全部 Node 回归：`$uiTests = Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File; node --test $uiTests.FullName`。包含同源会话/错误、生命周期、旧接口退役、输入保护、设置与桥消息交错，统一依赖验证自动发现这些测试。Go 从真实内嵌入口追踪全部静态 import；真实浏览器 fixture 的独立构建、登录/任务/节点组/设置/重连与原生 WebView2 方法见[维护性验证](../docs/development/features/web-ui-maintainability/validation.md)。

前端测试按交互场景分组，各用例单独创建环境。

- [聊天夹具](chat-ui-fixture.mjs)供[面板与历史](chat-ui.test.mjs)、[草稿](chat-drafts.test.mjs)、[发送回执](chat-send.test.mjs)、[发送队列](chat-queue-ui.test.mjs)和[标题与会话列表](chat-title.test.mjs)使用。
- [Web 页面夹具](web-page-fixture.mjs)供[设备主页交互](web-interactions.test.mjs)、[节点设置](web-node-settings.test.mjs)、[凭据](web-credentials.test.mjs)、[节点组和权限](web-node-group.test.mjs)和[设置并发](web-settings-concurrency.test.mjs)使用。真实开发节点的三标签页回归见[浏览器检查](dev-nodes-browser.mjs)及[运行方法](../scripts/README.md#单机多节点开发与验收)。
- [协作者夹具](workers-fixture.mjs)供[面板轮询](workers-panel.test.mjs)、[审批](workers-approval.test.mjs)、[提问](workers-questions.test.mjs)、[面板与时间线联动](workers-panel-timeline.test.mjs)、[筛选分页](workers-timeline.test.mjs)、[轮次详情](workers-turn-detail.test.mjs)和[时间线渲染](workers-timeline-render.test.mjs)使用。

在装有 WebView2 的 Windows 交互桌面上，为测试进程设置 `ASTERHAND_CHAT_GATE=1`，执行 `go test -count=1 -run '^TestNativeChat(SendStability|SendIntent|PanelWorkflow)$' ./internal/inputhost`。这些用例用模拟的聊天响应检查真实窗口中的发送、按键和会话切换。测试进程使用中文界面，发送稳定性用例在连接时明确返回已选会话。

快捷输入新增 `node --test tests/quick-input.test.mjs tests/desktop-settings.test.mjs` 与 `pwsh -NoProfile -File scripts/test-quick-input.ps1 -Go go -OutputDirectory .\out\quick-input-validation -Desktop -Cycles 100`。普通 Go 回归覆盖事务、草稿与 API，JS 覆盖文本与录制异步会话边界，真实热键/WebView2 需显式 Desktop。用例、依赖和人工边界见[快捷输入验证](../docs/development/features/global-hotkey-quick-input/validation.md)。

使用 Go 1.27.3 运行 `go test ./...` 和 `go vet ./...`。测试源在 internal、cmd、packaging 各包的 *_test.go；临时目录独立，普通测试无网络模型费用。

覆盖 SQLite 升级事务和幂等、旧任务入口关闭、文件回读和链接边界、真实 HTTP/mTLS 多实例、节点组入组与成员移出、Web 来源保护、Windows Job Object 子进程清理。

公共流程测试覆盖公共运行时选项迁移/快照隔离、目录别名保护、异名包目标分派、描述完整性和 CLI 拒绝时不写配置。Node 插件契约与 PowerShell 通用组件准备守卫由 verify-dependencies.ps1 编排。

可靠性回归覆盖：事件边界与受限收尾、文件证据原子回滚、旧满日志节点重启、取消与问答交错、重复控制请求、持久化失败停止调度、显式路径重启保留、旧自动路径升级和执行配置验证摘要。隔离数据库/进程测试不调用真实模型。

多节点交互测试覆盖节点组入组提交回包丢失后的幂等核对、成员移出与重加、改名、单向地址修复、监听和权限变更。运行 `node --test tests/plugin-contract.test.mjs tests/web-*.test.mjs` 检查插件和 Web 设备操作。`pwsh -NoProfile -File scripts/test-dev-nodes.ps1 -Browser` 使用独立临时组，浏览器路径要求见[脚本指南](../scripts/README.md)。

桌面生命周期测试覆盖启动记录和目录验证、loopback 身份检查、并发启动只创建一个节点、早期子进程超时保留、无控制台子进程与日志追加；应用测试覆盖忙时退出确认、停止后的接收屏障、模型验证取消、持久化和重启恢复。测试入口在 [启动器测试](../internal/launch/run_windows_test.go)、[托盘测试](../internal/desktop/tray_windows_test.go) 和 [应用生命周期测试](../internal/app/lifecycle_test.go)。

默认 Go 测试跳过需要交互桌面的可见托盘用例；在 Windows 当前用户桌面设置 `ASTERHAND_DESKTOP_TEST=1` 后运行 `go test ./internal/desktop -count=1`，验证真实 Shell 图标注册和合成 TaskbarCreated、DPI、会话结束消息。合成消息不代表已经实测 Explorer 重启、不同显示缩放或注销。

Windows PowerShell 5.1 运行 `test-installer-desktop.ps1` 验证 11 组隔离快捷方式/激活边界，`test-desktop-launch.ps1` 验证真实基础节点进程的启动、复用和退出；`test-icon-resources.ps1` 同时支持 PowerShell 5.1/7。命令和输出约定见 [脚本指南](../scripts/README.md)，完整范围和人工桌面步骤见 [桌面验证说明](../docs/development/features/windows-desktop-lifecycle/validation.md)。

开发期按[单机多节点](../docs/development/features/local-node-instances/plan.md)和[旧任务退役](../docs/development/features/retire-job-service/plan.md)验证。两台 Windows 与实际 Tailscale 连接按[人工验收](../docs/testing/acceptance.md)单独登记，操作步骤见[安装指南](../docs/installation/quickstart.md)。

发布测试见 [发布与安装验证](../docs/development/features/release-pipeline/validation.md)：`test-release.ps1` 覆盖草稿失败恢复和附件不可覆盖；`test-release-download.ps1` 通过公开安装脚本验证匿名下载、无开发工具安装、配置分离及重复安装。Tailscale 首次安装在独立 Windows 环境执行，不修改开发者现有网络配置。

固定入口的默认 Latest、显式版本/标签、本地清单推导和错误响应由 `test-installer-release-selection.ps1` 在 Windows PowerShell 5.1 验证。GitHub API 边界使用可控响应，真实下载回归另行运行；复现方法见 [固定安装入口计划](../docs/development/features/stable-installer-entry/plan.md)。

本地一键安装与在线覆盖使用 [test-install-lifecycle.ps1](../scripts/test-install-lifecycle.ps1)（PowerShell 5.1）验证完整安装器、隔离目录和真实基础节点，使用 [test-local-install-entry.ps1](../scripts/test-local-install-entry.ps1)（PowerShell 7）验证开发入口与 README 下载引导的边界、失败保护及 `KILL_ON_JOB_CLOSE` 环境下的 `-LaunchMode` 脱离启动策略与路径守卫。[桌面共享作业回归](../docs/development/features/local-install-desktop-job/plan.md)还需运行 `go test -count=1 ./internal/devtool ./cmd/asterhand-dev`，覆盖自动与显式脱离、桌面父进程链、嵌套作业和摘要不符。前置条件、首次启动替代边界、浏览器抑制和复现命令见[脚本指南](../scripts/README.md#本地一键安装)。完整助手与干净双机安装仍按人工验收执行。

[test-installer-bootstrap.ps1](../scripts/test-installer-bootstrap.ps1) 可独立在 Windows PowerShell 5.1 和 PowerShell 7 运行，验证一行在线安装入口及版本/标签参数，网络和安装内容使用受控替代，不执行真实安装。

托管脚本的状态、日志、超时、恢复与独立桌面窗口分层测试见[托管命令验证](../docs/development/features/managed-local-commands/validation.md)。

日志窗口的快速显示、关闭复用、初始化失败恢复及双屏定位见[日志窗口响应与定位验证](../docs/development/features/log-window-responsiveness-and-placement/validation.md)。
