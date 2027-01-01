# 桌面管理中心与统一窗口体系（Desktop Management Center）实施计划

## 基本信息

- **功能名称**：`desktop-management-center`
- **目标与用户价值**：
  1. 将原在系统浏览器中打开的 Asterhand Web 管理页重构为接入现有桌面 UI 体系的独立桌面管理窗口，彻底解决多次打开产生多个混乱浏览器标签页的问题（按节点数据目录严格单实例唤醒与深链直达）。
  2. 以一步到位的长期架构重构管理页为平级桌面工作台（设备与节点组 / 本地命令与脚本图编辑器 / 编程协作者 / 6 页设置中心 + 为后续「节点间文件传输」预留一级槽位与原生拖放/选择基础设施），大幅释放脚本图画布与角色配置空间。
  3. 同步重构独立日志窗口（`internal/logwindow`）的标题栏与边框，接入统一星核/霜蓝设计 Token 与自定义标题栏壳，消除深色主题下原生亮色系统栏的视觉割裂。
  4. 在纯 Windows 首期实现的前提下，前置锁定 6 项 macOS 跨平台抽象边界，确保后续 macOS 版本平滑接入而无架构返工。
- **实施状态**　M1 已实现五包拆分、独立管理宿主、激活与通信基础设施。M2 已接入共享样式、前端应用壳、管理操作和草稿传输。M3 已迁移设备、命令、协作者和六页设置工作区，并保留浏览器兼容页。M4 已将独立日志窗、加载态与初始化失败态接入共享无边框主题壳。M5 已将启动器、CLI、托盘、快捷输入、命令聚合通知和 `desktop_open` 接入本节点单实例管理窗，保留显式浏览器和静默启动选项，并完成双向操作覆盖守卫、构建、安装、缓存与 CI 的同步。
- **交付状态**　M1–M5 已完成实现、工程验证、联合审查收敛与 Windows 本机用户验收（推送与发布另行授权）；[验证说明](validation.md)记录可复现验证契约与跨平台支持边界。
- **关联需求 ID**：`WEB-MGMT-01`—`WEB-MGMT-08`、`INST-42`；延续并兼容 `WEB-01`、`WEB-08`、`WEB-11`—`WEB-15`、`WEB-CMD-01`—`WEB-CMD-16`、`WEB-GRAPH-01`—`WEB-GRAPH-13`、`WEB-HARNESS-01`—`WEB-HARNESS-09`、`WEB-UX-01`—`WEB-UX-08`、`WEB-I18N-01`—`WEB-I18N-05`、`WEB-AUTO-01`—`WEB-AUTO-04`、`INST-20`—`INST-27`、`INST-38`、`INST-40`、`AUTO-19`、`AUTO-20`、`AUTO-25`。
- **相关领域文档**：
  - [Web 需求](../../../web/requirements.md) · [Web 设计](../../../web/design.md)
  - [安装需求](../../../installation/requirements.md) · [安装设计](../../../installation/design.md)
  - [自动化需求](../../../automation/requirements.md) · [覆盖清单](../../../automation/coverage.md) · [草稿接口](../../../automation/draft-handoff.md)
  - [托管命令设计](../../../executors/managed-local-commands.md) · [脚本图设计](../../../executors/script-graphs.md)
- **关联 ADR**：
  - [Web ADR-003：桌面管理中心前端架构、窗口壳与统一主题体系](../../../web/adr/003-desktop-management-center.md)
  - [安装 ADR-017：独立非提权管理宿主、类型化管道协议与单实例激活](../../../installation/adr/017-management-host-process-and-activation.md)

---

## 范围

### 本次实现（严格范围边界）

1. **独立管理宿主与单实例激活底座**
   - 新增独立非提权配套程序 `cmd/asterhand-management-host`（产物 `AsterhandManagementHost.exe` + schema-1 清单 `management-host.json`），复用 `internal/platform/bundleverify`、`internal/platform/userprocess.OrdinaryToken()` 与 kill-on-close Job Object。
   - 新增 `internal/activation`（跨平台窄接口 `Listen`/`Activate`；Windows 使用当前用户受限 DACL 的 Named Pipe，Unix 侧预留 `0600` Domain Socket 骨架），仅承载白名单窗口显示与目标路由意图，零管理写权限。
   - 新增零父业务依赖纯协议包 `internal/managementipc`（版本、Session/Epoch、声明式操作白名单与方向校验、分层帧限与大消息分段、高优控制车道、领域失效事件与编辑器调用协议）。
   - 新增 `internal/management`（节点侧单实例管理窗口状态机、串行并发创建/激活/关闭仲裁、深链合并、按节点 `<home>/ui/management/window-placement.json` 布局存储、受保护目录清单注入、故障恢复与优雅退出）。
   - 新增 `internal/managementhost`（实现 `webviewhost.SurfaceRole`、独立虚拟 HTTPS 源 `https://management.asterhand.invalid/` 精确白名单静态资源、严格 CSP、独立 `UserDataFolder` `<home>/ui/management/profile`、`ProfileName` 与 `IsInPrivateModeEnabled=1`、无边框可最大化窗口、原生文件对话框与拖放能力接口）。
2. **通用化 `internal/webviewhost` 与无环静态资源物理拆包（向后兼容既有 4 角色）**
   - **消除 `webviewhost` 私有资源耦合与导入环**：新建无父包依赖的 `internal/inputassets`（仅依赖 `internal/quickinput/assets` 与 `web/sharedassets`）承接快捷输入/日志/通知/截图的静态资源解析器，供 `internal/inputhost`、`internal/logwindow`、`internal/noticehost` 与 `internal/capture` 复用（避免 `logwindow`/`noticehost`/`capture` 反依 `internal/inputhost` 形成 Go 导入环，且 `internal/capture` 同步改用 `web/sharedassets` 不再依赖根包 `web`）；`internal/webviewhost` 彻底清零对 `internal/quickinput/assets` 与 `web` 的依赖。
   - **五个职责清晰、零导入环的静态资源包**：
     - `web/sharedassets`（跨全部宿主唯一共享包，不再另建 `web/shared/`）：`tokens.css`、`desktop-chrome.css`、`crypto-fallback.mjs`、`list-reconciler.mjs`、`i18n-runtime.mjs`、`command-run.mjs`、`live-editors.mjs`、`markdown-markup.mjs`、`markdown-table.mjs`、`markdown-render.mjs`、`markdown.css`、`worker-interaction-model.mjs`；
     - `web/sharedweb`（管理端与外部协作侧栏共享包，输入宿主零依赖）：承接侧栏实际递归依赖且与管理页共用的 7 个模块——`ui.mjs`（纯 DOM 辅助）、`i18n.mjs`、`i18n-catalog.mjs`（同步更新 `scripts/sync-i18n.mjs` 与 `internal/i18n/guard-rules.json` 排除路径）、`workers-context.mjs`、`workers-markdown.mjs`、`workers-timeline-format.mjs`、`workers-text-page.mjs`；
     - `web/panel`（独立外部侧栏包，承接 `desktop-panel*` 与 `panel_bundle.go`/`panel_codex.go`）：以统一逻辑根叠加组合 `web/panel` + `web/sharedweb` + `web/sharedassets`（嵌入态与 `BuildDesktopPanelHTMLFromDir` Fast 热加载使用同一套逻辑路径，同步适配 `scripts/panel-live-source.ps1`；`internal/app/automation_panel_source.go` 直接导入 `web/panel` 调用 `DesktopPanelSupported`/`DesktopPanelHTML`/`BuildDesktopPanelHTMLFromDir`/`DesktopPanelDevErrorHTML`，保持对外行为、生成 HTML 与热加载完全等价，并保持嵌入与实时源码两组测试全绿）；
     - 根包 `web`（仅内嵌管理窗与浏览器兼容页静态资源，零 `desktop-panel*`）；
     - `internal/quickinput/assets`（仅内嵌输入/聊天/日志/通知/截图私有资产）。
     - 各 `SurfaceRole` 自行提供 `ResourceServer`：`AsterhandManagementHost.exe` 只导入根包 `web` + `web/sharedweb` + `web/sharedassets`（零 `web/panel`、零 `quickinput/assets`）；`AsterhandInputHost.exe` 只导入 `internal/inputassets`（`quickinput/assets` + `web/sharedassets`，零根包 `web`、零 `web/sharedweb`、零 `web/panel`），通过 `archcheck` 实现编译期与分发体积 100% 物理隔离。
   - 在 `internal/webviewhost` 新增正交可选接口：`ProfileConfigurator`（`ProfileName()` / `InPrivate()`）、`WindowClassConfigurator`、`InitialBoundsConfigurator`、`AppUserModelIDProvider`（经 `SHGetPropertyStoreForWindow` 设置节点专属 `PKEY_AppUserModel_ID` 隔离多节点任务栏分组）、`AdditionalObjectsHandler` 与 `MessageLimitConfigurator`。
   - 提供可复用的无边框可最大化标准顶层窗口消息辅助（`WS_OVERLAPPEDWINDOW` + `WM_NCCALCSIZE` 最大化内缩防裁边 + `WM_NCHITTEST` `HTMAXBUTTON` 支持 Win11 Snap Layouts + DWM 圆角与星核/霜蓝边框色 + `WM_NCACTIVATE` 首帧防闪），供管理主窗与重构后的独立日志窗共享。
   - 在纯 Go `wincom` 封装现代 Vista COM `IFileOpenDialog` / `IFileSaveDialog`（绑定窗口 `HWND` 为模态 owner，支持单选/多选/目录选择/保存）。明确区分两类调用：**脚本选择**（`commands.pick_script`，在回填路径前先检查节点注入的受保护目录拒绝兄弟节点/私密目录文件，再经 `internal/app/commands_picker.go` 与 `localcommands.ScriptPath` 校验并返回规范绝对路径，满足 `WEB-CMD-01`）与**面向后续文件传输的通用选择/拖放**（`files.pick` / `native_drop_staged`，同样校验受保护目录，返回短期不透明 `ref_id` + 展示元数据）。
3. **共享领域服务、分页/预算治理与类型化管理适配层**
   - 在 `internal/app` 抽离/复用共享领域调用方法，使既有 Loopback HTTP Handler 与 `managementipc` 分发器共用同一套业务规则、权限守卫与停机协调（不复制业务逻辑）。
   - **大数据量严格受限于 2 MiB 单逻辑消息预算**：
     - 命令目录（允许最大 16 MiB / 10,000 条命令）：`commands.list_page` 按同一目录 `revision` 分页读取摘要，`commands.get` 按 ID 读取单条完整详情；`commands.state` 按可见/选中命令 ID 分批或分页读取专用精简运行状态结构（避免 10,000 条未运行命令产生 2.22 MB 超限载荷）。
     - Worker 列表（单条 `role_hint` 合法可达 67 KiB）：`workers.list` 返回按字节预算分页的精简摘要（省略完整 `role_hint` 与轮次明细），选中后由 `workers.get` 按需读取完整详情；待处理审批/提问队列通过独立有界操作 `workers.interactions_list` 获取，避免 30+ 大 `role_hint` Worker 撑破 2 MiB 预算。
   - **命令保存与外部草稿提交的修订/收据/大小完全等价**：
     - 目录 `revision` 仅用于分页一致性，单条命令编辑与删除统一采用**对象修订**与带 `operation_id` 幂等持久化收据的共享方法（`SaveOperation` / `DeleteOperation`），确保编辑命令 A 时不因其他入口修改命令 B 而误冲突，且返回轻量回执与新修订；
     - 完整编码请求大小预算：普通 HTTP JSON 请求维持 `256 KiB`；命令保存（`POST /api/local-commands` / `commands.save`）与命令编辑器提交（`automation_human.go` 与 `managementipc` 的 `commands_create`/`commands_patch`）统一采用专用有界 **1 MiB** 解码（其他 `automation.human_call` 操作保持 `256 KiB`）。
   - `internal/editors.Broker` 新增 `"management"` 传输，支持最小化/挂起时无焦点 `Surface.Resume()` 唤醒响应 `drafts_*`、关窗注销编辑器；`internal/app/automation_editor_receipts.go` 兼容 `human:web` 与新管理主体领域收据。
   - `App.updateDesktopAppearance()` 同步广播主题与语言更新至管理主窗。
4. **前端零构建微内核、共享样式单源化与桌面 UI 重设计**
   - 保持零构建原生 ES Module + JSDoc TypeScript（`typescript@5.9.3`，不引入 React/Vue/Svelte/Vite/Lit），沉淀共享资产与微内核模块：
     - `web/sharedassets/tokens.css`（单源星核/霜蓝基础与语义色、字体栈、圆角阶梯、滚动条、`user-select`、高对比度与减动效规则；同步修复 `capture.css` 霜蓝底色漂移与 `web/style.css:22` `data:image/svg+xml` CSP 冲突）；
     - `web/sharedassets/desktop-chrome.css`（统一无边框标题栏、原生三键与 macOS 左侧安全区、8 向缩放热区与分隔条，供管理主窗、独立日志窗与快捷输入共享）；
     - `web/sharedassets/crypto-fallback.mjs`（统一 `newUUID()` 与纯 JS SHA-256 回退；全量迁移管理前端全部 8 个直接调用文件：`live-editors.mjs`、`graph-model.mjs`、`graph-editor.mjs`、`hotkey-recorder.mjs`、`desktop-settings.mjs`、`desktop-toggle.mjs`、`command-selection.mjs`、`workers-selection.mjs`，并增加静态源码守卫禁止在该模块外直接调用 `crypto.randomUUID()`）；
     - `web/sharedassets/list-reconciler.mjs`（按 key 原位 DOM 复用原语）；
     - `web/shell/`（`application.mjs`、`router.mjs` 纯内存路由保持文档 URL 不可变、`view-lifecycle.mjs`、`titlebar.mjs`、`close-guard.mjs`）；
     - `web/platform/`（`desktop-bridge.mjs` 单点隔离管理窗平台桥、`admin-transport.mjs` 支持桌面 `managementipc` 与浏览器 HTTP/SSE 双模适配、`confirm-dialog.mjs` 主题化异步确认框、`clipboard.mjs`）。
   - 解耦三大 `<dialog>`（`#settings`、`#local-commands`、`#coding-workers`）并升级为左侧可折叠 Navigation Rail 下的平级全高工作区：
     - **设备与节点组**：顶部轻量待批条、内联未入组创建/发现向导（移除 `#group-dialog` 阻断）、双向权限清晰区分、左侧可拖列表 + 限宽详情；
     - **本地命令与脚本图编辑器**：命令元数据收拢至顶栏可展开抽屉、脚本图获全高剩余画布，窄窗口按容器宽度调整布局，专注模式只折叠命令列表与检视器（删除 `dialog:has(...)` hack 与 `trapDialogWheel`）、按摘要分页 + 选中懒加载详情 + 按可见批次拉取运行状态、保留 100 步历史/运行锁/批量删除与 `Ctrl+S`；
     - **编程协作者**：顶部交互队列（经独立 `workers.interactions_list` 拉取）限高 `min(34vh, 260px)` 且支持折叠为提醒条、列表按字节预算分页且新增 Harness 图标与待审微标、桌面工作区放宽任务说明（`200px`）与结果正文（`min(460px, 50vh)`）阅读上限（浏览器兼容弹窗保留 `160px`/`340px` 上限，同步更新 `tests/workers-turn-detail.test.mjs`）；
     - **设置中心（6 页）**：原生二级菜单设置视图；「角色」页编辑区放宽至 `max-width: 1080px`，容器宽度不超过 703 px 时改用单栏布局；「关于」页补充 WebView2 Runtime 版本与「打开数据目录/日志目录」入口；
     - **文件传输预留槽位**：在路由与 `desktop-bridge.mjs` 预留 `transfers` 一级视图容器及平台无关拖放/选文件事件契约，后端传输服务未上线前隐藏导航入口（不留死界面）。
   - 将全部 7 文件 9 处同步 `window.confirm` 改造为全链 `async` 主题化确认并在确认后复核对象修订；消除 `node-controller.mjs` 跨模块直写设置 DOM。
5. **独立日志窗口视觉与标题栏统一重构**
   - 重构 `internal/logwindow`（`surface_windows.go`、`loading_windows.go`）与 `internal/quickinput/assets/command-log.{html,css,mjs}`：
     - 启用无边框可最大化统一窗口壳（共享 `webviewhost` 的 `WS_OVERLAPPEDWINDOW` + `WM_NCCALCSIZE` + `HTMAXBUTTON` + DWM 主题边框与圆角）；
     - **原生加载/失败骨架态可操作**：`loading_windows.go` 同步绘制并命中检测 `36px` 主题标题栏（含 `HTCAPTION` 拖动区与可点击关闭按钮），确保页面尚未初始化完成或初始化失败时用户依然可拖动与关闭日志窗；
     - **保持独立日志协议边界**：日志窗不导入 `managementipc` 或 `web/platform/desktop-bridge.mjs`，继续使用自有严格校验的 `logBridgeMsg`——在其 `init` 消息中补充共享 `chrome` 描述符，并在 `logBridgeMsg` 新增受限 `window_action`（`minimize` / `maximize_toggle` / `close` / `start_drag`）由 `logSurface` 本地处理，完整保留单命令单实例、关闭隐藏与 4 隐藏窗 LRU 复用、16 窗上限、同屏定位、三段切换多分屏与独立分页行为。
6. **全入口单实例收口与浏览器兼容保留**
   - `AsterhandLauncher.exe`、`asterhand open`、`asterhand --open`、托盘双击/「打开 Asterhand」、快捷输入主页按钮与缺失脚本跳转、本地命令聚合通知及 CLI/MCP `desktop_open(view="settings")` 统一切换为唤醒/聚焦本节点唯一桌面管理窗并按白名单深链定位（`desktop_open(view="logs")` 保持直达独立日志窗）。
   - 保留 `asterhand open --browser` 显式浏览器入口、Loopback HTTP/SSE 服务、`<home>/web-login.token`（CLI/MCP 认证与安装核验依赖）及 `--no-browser` 参数兼容（语义平滑为静默启动不自动弹管理窗，同步支持 `--no-window` 别名）。
7. **架构守卫、自动化覆盖、国际化守卫、构建缓存与安装脚本同步**
   - 扩展 `internal/archcheck/boundaries_test.go` 锁定新包依赖方向与隔离红线（使用 `forbiddenExact: ["web"]` 与 `forbiddenSubtrees` 精确隔离管理宿主、输入宿主、`webviewhost` 与 `web/panel`，避免误禁共享子包 `web/sharedassets`）。
   - 升级 `internal/testutil/webmodules/modules.go` 支持在限定资源根目录内规范化相对 `../` 引用（继续拒绝越界、绝对、网络与裸模块引用），并由 `internal/app/web_assets_test.go` 分别检验 `web/index.html` 与 `web/management.html` 闭包及实际宿主 MIME 响应。
   - 升级 `tests/automation-coverage.test.mjs` 与 `contracts/automation-coverage.json` 支持递归扫描前端目录，并按**具体业务动作（HTTP 方法+路径 与 `managementipc` 操作注册表）**双向核对分类与反例校验（保留 `node_stop` 等全部已有公共操作）。
   - 同步更新 `internal/i18n/guard-rules.json`（登记新 Go 目录、`web/management.html` 与子目录 JS 检查）、`scripts/build-application.ps1`、管理宿主构建与 `management-host.json` 清单生成、`internal/platform/bundleverify`、`internal/environment/bundle.go`（`CheckBundle`）、`internal/devtool/appcache.go`、`scripts/dev-nodes.ps1`（缓存组合识别与单实例打开）、`install.ps1`、`.github/workflows/ci.yml`、`tsconfig.json`、`types/` 以及受影响的测试夹具（`internal/devtool/appcache_test.go`、`cmd/asterhand-dev/main_test.go`、`scripts/test-fast-local-install.ps1`、`scripts/test-local-install-entry.ps1`、`tests/dev-nodes-browser.mjs`、`tests/workers-turn-detail.test.mjs`）。

### 明确非目标（严防范围漂移）

- **不实现跨节点文件传输业务后端**：`internal/transfer`、Peer 跨节点大文件传输协议、传输持久化与收发授权作为下一独立 feature 交付；本期仅交付窗口原生拖放/文件选择底层能力接口、平台无关前端契约与隐藏路由槽位。
- **不合并其他桌面窗口**：快捷输入/持续聊天窗、独立日志窗、右下角通知/审批浮窗与截图/录屏保持原有独立定位与宿主职责；**明确保留 `AsterhandInputHost.exe --notification-host` 既有的按 `request_id` 限定的人工审批/提问答复通道（`DecideInteractionHuman`，遵守既有资格校验与 `WEB-HARNESS-04/09`）**。
- **不实现关闭后隐藏常驻复用**：按用户已确认决策，首版采用「最小化保活暂停轮询、关闭经脏检查后销毁管理宿主进程」，待真机实测开关耗时后再评估是否引入空闲缓存。
- **不删除 Loopback Web / Playwright 测试 / `web-login.token`**。
- **不改变外部 Harness 协作侧栏的对外产品行为与交互**：允许在资源拆包时将侧栏静态资产与打包器收拢至 `web/panel` 并同步更新 `scripts/panel-live-source.ps1` 定位，保持内嵌 HTML 输出、Fast 热加载能力与全部侧栏测试完全等价，且严禁将 `web/panel` 嵌入或暴露给管理窗宿主。
- **不实现 macOS/Linux 原生 GUI 宿主**：本期仅保证 `*_windows.go`/`*_other.go` 编译隔离、跨平台交叉构建与平台返回值单测通过，及 6 项 macOS 契约预留。
- **不为极端不可控场景过度兜底**：遵循用户原则，不针对硬件故障、OS API 异常崩坏、毫秒级极端人工竞态或外部未知进程抢占锁/文件/凭据编写防御性冗余代码。

### 依赖和待验证假设

- **零新增运行时外部依赖**：复用既有 `github.com/wailsapp/go-webview2@v1.0.23`（纯 Go `webviewloader` + `combridge`，`CGO_ENABLED=0`）、系统 Evergreen WebView2 Runtime（最低 `125.0.0.0`）与 `typescript@5.9.3`（仅 dev 类型检查）。
- **需在实现阶段实机验证的关键技术点（P0 预检项）**：
  1. `AsterhandManagementHost.exe` 在普通用户与管理员启动节点下均以 Medium IL 正常初始化并拥有节点专属 `PKEY_AppUserModel_ID`；
  2. 保持最低 Runtime `125.0.0.0`：手核 `WebView2.h` 槽位实现 `ICoreWebView2Controller4::PutAllowExternalDrop(1)`、`ICoreWebView2WebMessageReceivedEventArgs2::GetAdditionalObjects`（slot 6）与 `ICoreWebView2File`（官方 JS→Host 文件对象映射），验证单/多文件拖入且禁止默认页面导航；目录拖放按 Runtime 能力探测实测（`ICoreWebView2FileSystemHandle` 属 Runtime ≥ 127 可选能力，不向 JS 分发文件系统访问权限；若最低版本目录拖放受限则采用宿主原生拖放或原生 `IFileOpenDialog` 目录选择回退）；
  3. 10,000 条空/活跃命令目录分页与 `commands.state` 分批读取、>2 MiB 聚合 Worker 列表分页与 1 MiB 单条合法脚本图经 `managementipc` 分段通道稳定保存，且不阻塞并发 `close_request`/停止/审批消息；
  4. 无边框 `WS_OVERLAPPEDWINDOW` + `WM_NCCALCSIZE` + `HTMAXBUTTON` 在 100%/125%/150% DPI 下最大化无边缘裁切、无首帧白闪且支持 Win11 Snap Layouts（同时覆盖管理主窗与独立日志窗及其原生加载态标题栏关闭/拖动）；
  5. 启动器/托盘/快捷输入/通知四入口经 `internal/activation` + `AllowSetForegroundWindow` 单实例聚焦，最小化/挂起态 `live-editors` 无焦点静默唤醒与收据对账。

### 验收用例及预期可见结果

| 编号 | 验收场景 | 预期可见结果 |
|---|---|---|
| AC-01 | 连续多次点击托盘「打开 Asterhand」、双击 `AsterhandLauncher.exe` 或运行 `asterhand open` | 不打开系统浏览器，仅激活并前置当前节点唯一的桌面管理窗口；最小化时自动还原 |
| AC-02 | 同时运行 `dev-nodes` 两个以上隔离节点并分别打开管理窗，尝试跨实例拖入文件、普通选文件及通过 `commands.pick_script` 选择兄弟节点数据目录下的合法 `.ps1` 脚本 | 每个节点打开独立管理窗，标题明确标示开发实例名，任务栏 AUMID 分组独立不合并，配置与布局互不串台；三类跨实例选择/拖入兄弟节点受保护目录文件均被明确拒绝 |
| AC-03 | 快捷输入点击标题栏主页图标、缺失脚本「更新配置」、命令聚合通知、`desktop_open(view="settings", command_id=...)` | 单实例聚焦主管理窗并精准路由到对应视图/命令，不新开浏览器页；`desktop_open(view="logs", command_id=...)` 继续打开对应独立日志窗 |
| AC-04 | 在管理窗内切换设备 / 命令 / 协作者 / 设置各一级视图（含总大小 > 2 MiB 的 10,000 条命令目录与 > 2 MiB 的大 `role_hint` Worker 集合） | 均以全高平级工作区呈现，无巨型 `<dialog>` 遮罩；大命令目录分页打开/刷新运行状态/编辑/保存/批量删除、大 Worker 列表分页与独立审批队列刷新均在 2 MiB 预算内正常工作；脚本图 Browse 正常回填规范绝对路径 |
| AC-05 | 存在未保存脚本图/角色高级设置/快捷键录制时点击窗口关闭 `×` 或 `Alt+F4`；另测节点停机/升级退出 | 主动关窗弹出星核/霜蓝主题应用内异步确认框（无浏览器原生弹窗），取消留窗，确认放弃后销毁管理宿主进程且无残留 WebView2 进程，节点与运行中命令/Worker 保持在线；节点停机或安装升级直接有序停服回收宿主，不无限挂起等待弹窗 |
| AC-06 | 最小化管理窗后，通过 CLI/MCP 对常规命令与接近 1 MiB 完整请求上限的合法大图调用 `drafts_list/get/update/commit`，另测编辑 A 期间其他入口修改 B 的并发场景 | 窗口不弹出、不抢前台，草稿读取/修改/提交成功且与人工保存共用对象修订与操作收据（兼容 `human:web` 收据、修改 B 不误阻断保存 A）；超限请求明确拒绝；关闭管理窗后原草稿立即注销不再误命中 |
| AC-07 | 在「设置 → 通用」切换星核/霜蓝主题与中英文，并打开独立日志窗（含加载中/失败态与正常运行态） | 管理主窗、独立日志窗、快捷输入/聊天窗、通知/审批浮窗与托盘实时同步无损更新，保留未保存编辑与滚动位置；独立日志窗自定义主题标题栏与 DWM 边框融入双主题，且加载/失败态亦可拖动与关闭；审批浮窗与管理窗对同一审批请求严格去重 |
| AC-08 | 在隔离运行节点生命周期内显式运行 `asterhand open --home <data-dir> --browser` 与 `--no-browser` / `--no-window` | `--browser` 仍可在浏览器打开同源兼容页面；`--no-browser` / `--no-window` 启动节点不自动弹管理窗；CLI/MCP 自动化连接保持正常 |
| AC-09 | 用户正在编辑未保存命令 A（或已临时切到设置页），此时从快捷输入/深链触发打开命令 A、命令 B 或普通激活 | 定位命令 A 仅聚焦不重填表单；普通激活不改当前编辑对象；定位不同命令 B 先弹出异步脏草稿确认，用户取消则保留命令 A 草稿、撤销历史与当前路由 |

---

## 核心技术设计与协议契约

### 1. 目录、静态资源物理拆包与 `archcheck` 边界

```text
cmd/asterhand-management-host/   (薄入口，仅调 internal/managementhost.Run)
internal/activation/             (跨平台单实例激活窄接口：Win Named Pipe / Unix Domain Socket 骨架)
internal/managementipc/          (纯协议包：帧编解码、声明式操作注册表、分段传输、领域事件、编辑器消息)
internal/management/             (节点侧单实例状态机、宿主启动与恢复、窗口几何持久化、受保护目录注入、深链分发)
internal/managementhost/         (Win32/WebView2 管理角色、管理虚拟源静态服务、文件对话框与拖放桥；只导入 web、web/sharedweb 与 web/sharedassets)
internal/webviewhost/            (纯通用 Windows WebView2 内核：零导入 quickinput/assets、inputassets 与任何 web 包)
internal/inputassets/            (无父包依赖的输入/日志/通知/截图共享静态资源服务：仅导入 internal/quickinput/assets 与 web/sharedassets)
internal/inputhost/              (快捷输入/日志/通知/截图宿主入口，与 logwindow/noticehost/capture 同向导入 internal/inputassets，零导入环)
internal/logwindow/              (接入统一无边框主题标题栏、可拖动/可关闭原生加载壳与独立日志桥 window_action)
web/
  sharedassets/                  (跨全部宿主共享包 & embed.FS：tokens.css, desktop-chrome.css, crypto-fallback.mjs,
                                  list-reconciler.mjs, i18n-runtime.mjs, command-run.mjs, live-editors.mjs,
                                  markdown-markup.mjs, markdown-table.mjs, markdown-render.mjs, markdown.css,
                                  worker-interaction-model.mjs)
  sharedweb/                     (管理端与外部侧栏共享包 & embed.FS：ui.mjs, i18n.mjs, i18n-catalog.mjs,
                                  workers-context.mjs, workers-markdown.mjs, workers-timeline-format.mjs,
                                  workers-text-page.mjs；输入宿主零依赖)
  panel/                         (独立包 & embed.FS：desktop-panel*.{html,css,mjs} 与 panel_bundle.go / panel_codex.go，
                                  同逻辑根叠加 web/panel + web/sharedweb + web/sharedassets；由 internal/app/automation_panel_source.go 直接导入，管理宿主与输入宿主零依赖)
  management.html                (根包 web 管理窗入口 HTML，零登录表单、固定文档 URL)
  management-entry.mjs           (根包 web 桌面壳装配入口)
  shell/                         (application.mjs, router.mjs, view-lifecycle.mjs, titlebar.mjs, close-guard.mjs)
  platform/                      (desktop-bridge.mjs, admin-transport.mjs, confirm-dialog.mjs, clipboard.mjs)
  ...                            (复用与解耦后的既有业务模块；根包 web 零 desktop-panel*，保留 web/index.html 浏览器兼容入口)
```

`internal/archcheck/boundaries_test.go` 同步新增并收紧规则：
- `internal/managementipc`、`internal/activation`、`web/sharedassets`、`web/sharedweb` 登记至 `allowedInternalImports`/`allowedInternalDeps`（零父业务依赖）；`internal/inputassets` 仅允许导入 `internal/quickinput/assets` 与 `web/sharedassets`；
- `internal/webviewhost` 禁止导入 `internal/quickinput/assets`、`internal/inputassets`、`web`（`forbiddenExact`）及 `web/sharedassets`、`web/sharedweb`、`web/panel`；
- `cmd/asterhand-management-host` 与 `internal/managementhost` 纳入 `input-host-and-desktop-core-no-parent-business-layers`（禁止导入 `internal/devnodes`、`internal/config`、`internal/app` 等父业务层），且**禁止导入 `internal/inputhost`、`internal/inputassets`、`internal/quickinput/hostipc`、`internal/quickinput/assets`、`internal/capture`、`internal/recording`、`internal/logwindow`、`internal/noticehost`、`web/panel`**；
- `cmd/asterhand-input-host`、`internal/inputhost`、`internal/capture`、`internal/logwindow`、`internal/noticehost` 使用 `forbiddenExact: ["web"]` 与 `forbiddenSubtrees: ["web/sharedweb", "web/panel", "internal/management", "internal/managementhost", "internal/managementipc"]`（允许共享 `web/sharedassets` 与 `internal/inputassets`，彻底阻断管理页、`sharedweb` 与侧栏资产进入输入宿主）；
- `non-ui-packages-no-ui-or-web-stack` 补充 `forbiddenExact: ["web"]` 与 `forbiddenSubtrees: ["web/sharedassets", "web/sharedweb", "web/panel", "internal/inputassets", "internal/management", "internal/managementhost", "internal/managementipc"]`；
- `no-professional-texture-decoders-outside-media-decoder` 补充 `cmd/asterhand-management-host`。

### 2. 类型化 `managementipc` 与 HTTP 完整业务映射矩阵

- **帧与预算契约**：
  - 复用 4 字节小端长度前缀 + UTF-8 JSON，严格校验 `version == 1`、`session`、`epoch` 与发送方向；
  - 逻辑消息总预算：**2 MiB**（超出单帧阈值自动走受限 `chunk` 分段重组）；
  - 完整编码写请求领域预算：单条命令保存（`commands.save` / `POST /api/local-commands`）及命令编辑器提交（`commands_create`/`commands_patch` 经 `automation.human_call` 或 `/api/automation/human-call`）为 **1 MiB**（以完整编码请求体为准），其余普通写请求保持 **256 KiB**；
  - 大集合分页与按需读取：命令目录（上限 16 MiB / 10,000 条）走 `commands.list_page`（按目录 `revision` 分页摘要）+ `commands.get`（单条详情）+ `commands.state`（按命令 ID 分批/分页的精简运行状态）；Worker 列表走 `workers.list`（按字节预算分页的精简摘要，省略完整 `role_hint`）+ `workers.get`（按需读完整详情）+ `workers.interactions_list`（独立有界待审队列）；
  - 高优控制车道：`close_request`、`close_decision`、`shutdown`、`window_action` 与审批/停止请求走独立优先队列，不被大脚本图或日志加载饥饿。
- `response.failed` 仅在请求失败时为 `true`。成功载荷可携带注册冲突、诊断失败等业务错误字段，`automation.human_call` 的结构化结果原样交给调用方。按实际写入广播领域变更，多个入口更新凭据时在设置锁内校验独立的 `expected_credential_revision`，不改变普通配置修订。
- **消息类型**：`initialize`（下发构建身份、实例、主题、语言、`platform`、`chrome` 描述符、`protected_roots` 与能力位）、`ready`、`activate`、`request`、`response`、`chunk`、`changed`（领域失效事件：`nodes`/`commands`/`workers`/`settings`/`roles`/`harnesses`/`transfers`）、`editor_request`、`editor_reply`、`appearance`、`window_action`、`close_request`、`close_decision`、`native_drag`、`file_pick`、`shutdown`。
- **HTTP ↔ `managementipc` 完整业务映射表（严格核对 `contracts/automation-coverage.json` 全部 60 项 Web 端点与真实 HTTP 方法）**：

| 既有 HTTP 方法与路径 | `managementipc` 操作名 | 后端共享入口 | 覆盖分类 | 修订 / 幂等 / 说明 |
|---|---|---|---|---|
| `GET /api/info` | `node.info` | `App.infoFor` | `node` | 只读，含运行环境与 WebView2 版本摘要 |
| `POST /api/stop` | `node.stop` | `App.RequestStop(true)` | `node` | 停机准入协调，保留既有 `node_stop` 公共操作 |
| `GET /api/peers` | `peers.list` | `App.peersSnapshot` | `node` | 只读，支持实时探测与缓存 |
| `POST /api/peers` | `peers.update_access` | `App.updatePeerAccess` | `human` | 校验成员 `revision`，人工确认 |
| `POST /api/network/switch` | `network.switch` | `App.switchNetwork` | `human` | 人工切换 Tailscale 联网开关 |
| `GET /api/group` | `group.get` | `App.groupSnapshot` | `human` | 只读节点组与待批队列 |
| `POST /api/group/discover` | `group.discover` | `App.groupDiscover` | `human` | 发现同 Tailnet 节点组 |
| `POST /api/group/create` | `group.create` | `App.groupCreate` | `human` | 建组 |
| `POST /api/group/rename` | `group.rename` | `App.groupRename` | `human` | 改组名 |
| `POST /api/group/join` | `group.join` | `App.groupJoin` | `human` | 申请入组 |
| `POST /api/group/join/cancel` | `group.join_cancel` | `App.groupJoinCancel` | `human` | 撤回入组申请 |
| `POST /api/group/join/decision` | `group.join_decision` | `App.groupJoinDecision` | `human` | 批准/拒绝入组申请 |
| `POST /api/group/leave` | `group.leave` | `App.groupLeave` | `human` | 退组（异步确认） |
| `POST /api/group/remove` | `group.remove` | `App.groupRemove` | `human` | 移出成员（校验修订 + 异步确认） |
| `GET /api/settings` | `settings.get` | `App.settingsSnapshot` | `settings` | 读取节点设置与基线 `revision` |
| `POST /api/settings` | *(仅浏览器旧兼容人工入口；桌面端普通设置统一走 `automation.human_call` → `settings_patch`，密钥走 `settings.save_credential`)* | `App.settings` | `human` | 原旧接口接受 `key`/`delete_key` 且修订可选，不开放为桌面普通设置写入口 |
| `POST /api/settings/credential` | `settings.save_credential` | `App.saveCredential` | `human` | 专用凭据写入/清除，永不回传明文 |
| `GET /api/probe` / `POST /api/probe` | `diagnostics.get` / `diagnostics.run` | `App.probeSnapshot` / `App.startProbe` | `node` | 只读诊断状态 / 显式触发模型测试 |
| `GET /api/desktop/settings` / `POST /api/desktop/settings` | `desktop.settings_get` / `desktop.settings_save` | `App.desktopSettings*` | `settings` | 校验 `expected_revision` 与 `operation_id` |
| `POST /api/desktop/locale` | `desktop.locale_save` | `App.desktopLocaleSave` | `settings` | 校验 `expected_revision` 与 `operation_id` |
| `POST /api/desktop/check` | `desktop.hotkey_check` | `App.desktopHotkeyCheck` | `settings` | 校验热键冲突 |
| `POST /api/desktop/retry` | `desktop.retry` | `App.desktopRetry` | `settings` | 显式恢复宿主/热键 |
| `GET /api/desktop/capture` *(仅 GET；写入走 `automation.human_call` → `settings_patch(settings="capture")`)* | `desktop.capture_get` | `Input.CaptureStatus` | `settings` | 读取截图配置与修订；写入复用 `settings_patch(settings="capture")` 保留修订与操作收据 |
| `GET/POST /api/desktop/shortcut` | `desktop.shortcut_get` / `desktop.shortcut_save` | `App.desktopShortcut*` | `settings` | 复用 `ShortcutManager` |
| `GET/POST /api/desktop/autostart` | `desktop.autostart_get` / `desktop.autostart_save` | `App.desktopAutostart*` | `settings` | 复用 `AutoStartManager` |
| `POST /api/desktop/recording/{start,poll,cancel}` | `desktop.record_{start,poll,cancel}` | `App.desktopRecord*` | `display` | 快捷键录制租约（关窗/离页自动释放） |
| `GET /api/local-commands` | `commands.list_page` + `commands.get` | `Commands.ListPage` / `Commands.Get` | `commands` | 按同一目录 `revision` 分页摘要 + 按 ID 读完整详情（突破 2 MiB 目录限制） |
| `POST /api/local-commands` | `commands.save` | `Commands.SaveOperation` | `commands` | **1 MiB 上限**，校验**对象修订** + `operation_id` 持久化收据，返回轻量回执与新修订 |
| `POST /api/local-commands/delete` | `commands.delete` | `Commands.DeleteOperation` | `commands` | 校验**对象修订**、运行锁 + `operation_id` 持久化收据，返回轻量回执与新修订 |
| `POST /api/local-commands/delete-batch` | `commands.delete_batch` | `App.deleteCommandBatchCore` | `commands` | 最多 32 项分块，`operation_id` 幂等 |
| `POST /api/local-commands/browse` | `commands.pick_script` | `App.browseCommandScriptCore` + `IFileOpenDialog` | `known-path` | 先核查注入的 `protected_roots`，再经 `localcommands.ScriptPath` 校验并返回规范绝对路径（`WEB-CMD-01`） |
| `GET /api/local-commands/state` | `commands.state` | `Commands.RunStatesBatch` + `notificationStatus` | `runs` | 按 ID 分批/分页读取专用精简状态结构（10,000 条命令下严格 < 2 MiB） |
| `POST /api/local-commands/logs` | `commands.open_logs` | `App.openCommandLogs` | `commands` | 附来源屏幕锚点打开独立日志窗 |
| `POST /api/local-commands/stop` / `stop-all` | `commands.stop` / `commands.stop_all` | `Commands.StopRun` / `StopRuns` | `commands` | 绑定精确 `run_id` / 实例集合，走高优车道 |
| `GET /api/roles` / `GET /api/roles/{id}` | `roles.list` / `roles.get` | `App.rolesService` | `roles` | 只读摘要 / 完整角色详情 |
| `POST /api/roles` | `roles.create` | `App.rolesService` | `roles`（`tools_enabled=true` 为 `human` 例外） | 创建角色（无 `expected_revision`）；允许人工创建时开启工具，自动化 `roles_create` 继续强制关闭工具 |
| `PATCH /api/roles/{id}` | `roles.patch` | `App.rolesService` | `roles` | 必传 `expected_revision`，校验重名与名称漂移 |
| `POST /api/roles/{id}/archive` | `roles.archive` | `App.rolesService` | `roles` | 必传 `expected_revision`，禁归档 `default` |
| `POST /api/roles/{id}/unarchive` | `roles.unarchive` | `App.rolesService` | `human` | 含工具开启角色恢复权限保护 |
| `DELETE /api/roles/{id}` | `roles.delete` | `App.rolesService` | `human` | 两步确认 + 必传 `expected_revision` |
| `POST /api/roles/{id}/workspace/permission` | `roles.workspace_permission` | `App.rolesService` | `human` | 单角色工具/模式/信任规则 |
| `POST /api/roles/{id}/metadata-sync/resolve` | `roles.metadata_sync_resolve` | `App.rolesService` | `human` | 校验三重修订，人工裁决名称漂移 |
| `GET/POST /api/workspace/permission` | `workspace.permission_get` / `save` | `App.workspacePolicy*` | `human` | 默认工作区权限兼容入口 |
| `GET/POST /api/workspace/web-search` | `workspace.web_search_get` / `save` | `App.workspaceWebSearch*` | `human` | 联网搜索源与 DPAPI 凭据 |
| `GET /api/harnesses/status` | `harnesses.status` | `App.harnessesStatus` | `human` | 四家发现、能力矩阵与托管状态 |
| `POST /api/harnesses/policy` | `harnesses.policy_save` | `App.harnessesPolicySave` | `human` | 保留 `dev_worker_confirmation_required` 校验 |
| `POST /api/harnesses/turn-action` | `harnesses.turn_action` | `App.harnessesTurnAction` | `human` | 活跃/待核对轮次处置 |
| `GET /api/workers/list` | `workers.list` + `workers.interactions_list` | `App.workersListPage` / `App.workersInteractions` | `workers` / `human` | 列表按字节分页摘要（省略完整 `role_hint`）；审批队列独立有界读取，避免 > 2 MiB 超限 |
| `GET /api/workers/{get,turns,result,logs}` | `workers.{get,turns,result,logs}` | `App.workersQuery*` | `workers` | `workers.get` 按需返回完整 `role_hint`，沿用 32 KiB 续读预算 |
| `POST /api/workers/action` | `workers.action` | `App.workersAction` | `workers` | 停止/核对/关闭/归档 |
| `POST /api/workers/close-batch` | `workers.close_batch` | `App.workersCloseBatch` | `workers` | 最多 32 项分块，`operation_id` 幂等 |
| `POST /api/workers/interactions/decide` | `workers.interaction_decide` | `App.decideInteractionHuman` | `human` | 走高优车道；与右下角通知浮窗共用服务端 `request_id` 幂等去重 |
| `POST /api/workers/session-auto-approve` | `workers.session_auto_approve` | `App.sessionAutoApprove` | `human` | 开启/撤销会话免审 |
| `POST /api/automation/human-call` | `automation.human_call` | `App.automationHumanCallCore` | `composition` | 白名单不变（含普通设置/截图 `settings_patch` 与命令编辑器 `commands_create`/`commands_patch`）；命令提交放宽至 **1 MiB** 完整请求体，其余维持 `256 KiB` |
| *(桌面新增原生展示动作)* | `files.pick` / `shell.open_dir` | `ManagementHost` + `App` 白名单目录 | `display` | `files.pick` 核查受保护目录并返回不透明 `ref_id`；`shell.open_dir` 仅限 `data`/`logs` 白名单 |
| `POST /api/login`、`GET /api/session` | *(仅浏览器兼容模式)* | `App.local` | `human` | 桌面管理窗禁用，永不接触登录令牌与 Cookie |
| `GET /api/stream` | *(由 `changed` + `editor_request` 替代)* | `App.stream` / `managementipc` | `node` | 浏览器保留 SSE，桌面走管理管道领域失效事件 |
| `POST /api/automation/editor` | *(由 `editor_reply` 替代)* | `editors.Broker` | `drafts` | 浏览器保留 HTTP 回调，桌面走 `"management"` 管道传输 |

- **提权安全文件引用与受保护目录注入**：
  - 节点进程根据运行模式计算完整受保护目录列表（`devnodes.ProtectedRoots()` 覆盖整组开发目录与正式数据目录，加当前节点私有目录），在 `initialize` 消息中注入给 `ManagementHost`；`ManagementHost` 仅依赖 `internal/platform/privatedirs` 与平台叶子包，**零导入 `internal/devnodes`**。
  - **三类文件入口均强制校验注入的 `protected_roots`**：① `commands.pick_script` 先拒受保护目录（含兄弟开发节点下的合法 `.ps1`）再走 `localcommands.ScriptPath` 返回规范绝对路径；② `files.pick` 与 ③ `native_drop_staged` 在普通用户 Medium IL 上下文校验受保护目录并打开/生成元数据，换取节点签发的短期不透明 `ref_id`，前端仅见 `ref_id` 与展示元信息（文件名/大小/是否目录）。

### 3. 生命周期、关闭协议与停机区分

- **单实例状态机**：`Stopped` → `Starting`（并发 `Open` 合并目标路由）→ `Open`（`Visible` / `Minimized`）→ `Closing` → `Stopped`。
- **最小化**：暂停前端定时轮询与非必要渲染，保留全部草稿与视图状态；若收到外部 `editors.Broker` 的 `editor_request`，宿主 STA 静默 `Surface.Resume()` 处理（不显示窗口、不抢焦点）后再暂停。
- **用户主动关闭（`WM_CLOSE` / `Alt+F4` / 关闭键）**：
  1. 宿主发送 `close_request` 给前端 `close-guard.mjs`；
  2. 前端检查命令和脚本图、角色高级设置、快捷键录制、协作者回答、敏感输入、在途提交和待核对批量归档。只有需要确认且已最小化时才发 `window_action(restore)`，宿主仅在等待关窗决定时还原。用户可取消、放弃或保存后关闭，保存失败时回到对应编辑区并显示错误。
  3. 确认关闭后注销所有 `live-editors` 编辑器身份、停止全部订阅并回复 `close_decision(allow=true)`；
  4. 宿主销毁 WebView2 控制器与窗口，等待 `BrowserProcessExited` 释放 `<home>/ui/management/profile` 文件锁后退出子进程；节点核心、托盘、运行中命令、Worker 继续运行。
- **节点停机 / 安装升级退出（`App.Close()`）**：与用户主动关窗明确区分——先停止接受新 `internal/activation` 激活请求，随后关闭 `editors.Broker`、向管理宿主发送强制 `shutdown`（不弹出、不等待用户确认弹窗）、等待宿主释放 Profile 句柄并排空 Job Object，再释放存储退出，确保升级覆盖零挂起、零文件锁阻塞。

### 4. macOS 跨平台预留的 6 项硬契约（Windows 实施期即锁定）

1. **虚拟协议与 Web Crypto 无关化**：前端全用相对路径，禁止硬编码 `https://` 或虚拟域名（兼容 macOS `WKURLSchemeHandler` 须用自定义协议 `asterhand-mgmt://`）；通过共享 `web/sharedassets/crypto-fallback.mjs` 同时为 `crypto.subtle.digest`（SHA-256）与 `crypto.randomUUID()`（`getRandomValues` RFC4122 v4 / 宿主回退）提供安全回退，全量迁移全部 8 个直接调用模块（`live-editors.mjs`、`graph-model.mjs`、`graph-editor.mjs`、`hotkey-recorder.mjs`、`desktop-settings.mjs`、`desktop-toggle.mjs`、`command-selection.mjs`、`workers-selection.mjs`）并增加静态源码守卫禁止在该模块外直接调用 `crypto.randomUUID()`。
2. **平台无关原生拖放与选文件契约**：前端绝不直接调用 `chrome.webview.postMessageWithAdditionalObjects`，统一消费宿主事件 `native_drag_enter/over/leave` 与 `native_drop_staged({drop_ref_id, items})`；区分 `commands.pick_script`（校验受保护目录后返回规范脚本路径）与 `files.pick`（返回不透明 `ref_id`）。
3. **标题栏 Chrome 描述符与修饰键抽象**：管理宿主 `initialize` 与日志宿主独立 `init` 各自下发共享结构的 `platform`（`windows`|`macos`|`linux`）与 `chrome: { controls_position: "right" | "native-left", titlebar_inset_left }`；`shell/titlebar.mjs` 与独立日志窗共享该描述符（Mac 左侧留 `76px` 安全区、隐藏自绘三键、拖动走各自宿主本地 `start_drag`）；快捷键统一经 `isPrimaryMod(e)` 抽象 `Ctrl`/`Cmd`。
4. **单点平台桥与宿主协议隔离**：管理前端仅由 `web/platform/desktop-bridge.mjs` 接触 `window.chrome.webview`（预留 `window.webkit.messageHandlers` 分支）；既有快捷输入、日志、通知与截图前端继续维护各自独立的受限桥，不跨协议依赖 `managementipc`。
5. **激活与启动接口分离**：`internal/activation` 抽象 `Listen`/`Activate`；`internal/management` 经 `HostLauncher` 平台接口启停宿主，Win32 AUMID/降权令牌/Job Object 严格隔离在 `*_windows.go`。
6. **跨平台边界位置**：明确 `internal/webviewhost` 为 Windows WebView2 专用内核（且不含任何静态资源依赖），跨平台边界清晰位于 `internal/management` + `internal/managementipc` + `internal/activation` + `web/`。

### 5. 桌面 UI 与独立日志窗视觉规范摘要

- **管理主窗口**：默认 `1280 × 820` DIP（首次按来源屏工作区 90% 钳制），最小 `880 × 600` DIP；`40px` 自定义无边框标题栏（左侧品牌 + 节点名 + 开发态 `[DEV·实例]` + 状态微点，右侧「打开聊天」图标 + 标准三键）；左侧 Navigation Rail 默认收起为 64 px，仅由用户通过左上角按钮切换至 176 px 或收回。每次切换立即保存，切换一级视图或设置子页都保持原宽度。切页保留命令草稿并在图标标示脏点；跨命令深链遵守 `AC-09` 脏保护规则。
- **独立日志窗口重构**：改用无边框可最大化窗口壳 + `36px` 统一主题标题栏（复用 `sharedassets/tokens.css` + `sharedassets/desktop-chrome.css` 与 `chrome` 描述符），左侧展示命令名、状态徽章与耗时，右侧依次提供停止按钮、编码菜单与标准窗口三键（最小化/最大化还原/关闭），DWM 圆角与主题边框色随星核/霜蓝实时同步；`loading_windows.go` 原生加载/失败骨架屏同步绘制 36px 主题标题栏与可点击关闭按钮及拖动区，确保未就绪或初始化失败时窗口始终可拖可关。
- **资源白名单与静态闭包校验**：扩展 `internal/testutil/webmodules/modules.go` 在限定资源根内规范化 `../` 相对导入（仍拒绝越界、绝对、网络与裸模块）；`internal/app/web_assets_test.go` 分别检验 `web/index.html` 与 `web/management.html` 闭包及实际宿主 MIME；管理宿主与输入宿主新增互拒对方私有资源的单元测试。

---

## 实施与文档同步

### 实施步骤（按可独立验证里程碑推进）

1. **M1 — 基础设施、无环静态资源拆包与宿主底座（Go 后端 + `webviewhost` + 独立 EXE）**
   - 拆分 `web/sharedassets`、`web/sharedweb`（7 个管理端与侧栏共用模块，同步更新 `scripts/sync-i18n.mjs` 与 `internal/i18n/guard-rules.json`）、`web/panel`（同逻辑根叠加 `web/panel`+`web/sharedweb`+`web/sharedassets`，适配 `internal/app/automation_panel_source.go` 直接导入 `web/panel` 及 `scripts/panel-live-source.ps1`，保持外部侧栏行为与热加载等价）与根包 `web`（仅管理/浏览器兼容页）；新建零父包依赖的 `internal/inputassets` 承接输入/日志/通知/截图私有资源服务（`internal/capture` 同步改用 `web/sharedassets`），将 `internal/webviewhost` 彻底清零静态资源依赖；
   - 通用化 `internal/webviewhost`（Profile/Class/Bounds/AUMID/Frameless Max/Snap Layouts/`AdditionalObjects`[`ICoreWebView2File`]/MessageLimit）；
   - 新增 `internal/activation`、`internal/managementipc`（含完整操作注册表、2 MiB 分段与高优车道）、`internal/management`（含 `protected_roots` 注入与主动关窗/强制停机分离）、`internal/managementhost`、`cmd/asterhand-management-host` 与纯 Go `IFileOpenDialog`/`IFileSaveDialog`；
   - 接入 `internal/platform/bundleverify`、`internal/app` 生命周期与 `App.Close()` 强制有序关闭、`internal/archcheck` 守卫（`forbiddenExact: ["web"]` 与四包隔离）、`internal/i18n/guard-rules.json`（Go 目录登记）与 Go 单测（含跨实例受保护目录拒绝合法 `.ps1`/文件、2 MiB 分段与高优车道测试）。
2. **M2 — 共享样式体系、前端微内核与管理业务操作适配**
   - 在 `web/sharedassets` 落地 `tokens.css`、`desktop-chrome.css`（修复 `capture.css` 漂移与 `web/style.css:22` `data:image/svg+xml`）、`crypto-fallback.mjs` 与 `list-reconciler.mjs`；全量迁移全部 8 个 `crypto.randomUUID()` 调用点并加源码守卫与双缺失（无 `crypto.subtle` + 无 `crypto.randomUUID`）前端单测；
   - 实现 `web/shell/*`、`web/platform/*`（含双模 `admin-transport.mjs`、纯内存路由、异步 `confirm-dialog.mjs`、`close-guard.mjs`）与 `types/management-*.d.ts`；
   - 在 `internal/app` 实现 `managementipc` 全量操作与共享领域服务分发（含命令分页摘要 `commands.list_page`/`commands.get`、分批精简 `commands.state`、基于对象修订与操作收据的 `commands.save`/`delete`、命令保存与 `automation_human.go` 命令提交 1 MiB 完整请求体解码、Worker 字节分页 `workers.list` + 独立 `workers.interactions_list`、`editors.Broker` `"management"` 传输及 `human:web` 收据兼容、审批浮窗与管理窗去重测试，以及 10,000 条命令与 >2 MiB 大 Worker 集合预算测试）。
3. **M3 — 桌面管理工作台逐域迁移与排版重设计**
   - 按「设备与节点组 → 设置中心 6 页（含角色页放宽、普通设置走 `settings_patch`、截图设置走 `settings_patch(settings="capture")`）→ 本地命令与脚本图编辑器（分页目录 + 分批状态 + 抽屉元数据 + 专注模式 + `commands.pick_script` 校验受保护目录并回填绝对路径 + `AC-09` 深链脏检查）→ 编程协作者（独立审批队列限高折叠 + 字节分页列表 + 桌面正文放宽 + 更新 `tests/workers-turn-detail.test.mjs`）→ 预留 `transfers` 路由槽」全量解耦 `<dialog>` 与 9 处同步 `window.confirm`，落地 40px 自定义标题栏与左侧 Navigation Rail；
   - 同步更新 `internal/i18n/locales/*.json`、`internal/i18n/guard-rules.json`（登记 `web/management.html` 及新增子目录/反例）并运行 `scripts/sync-i18n.mjs`。
4. **M4 — 独立日志窗口主题与标题栏统一重构**
   - 重构 `internal/logwindow`（含 `loading_windows.go` 可拖动可关闭原生标题栏骨架）与 `command-log.{html,css,mjs}` 接入共享无边框可最大化壳、`36px` 自定义主题标题栏、独立 `init.chrome` + `logBridgeMsg` `window_action` 与 `sharedassets/tokens.css` / `desktop-chrome.css`，保持既有单实例/LRU 复用/同屏定位/多分屏/分页及 `ASTERHAND_DESKTOP_TEST=1` 原生日志单测全绿。
5. **M5 — 全入口收口、构建打包、守卫升级与全量验证**
   - 收口启动器、CLI `open`/`--open`、托盘、快捷输入深链、聚合通知与 `desktop_open` 至单实例桌面管理窗，保留显式 `--browser` 与 `--no-browser`/`--no-window`；
   - 更新 `internal/testutil/webmodules/modules.go`、`internal/app/web_assets_test.go`、`tests/automation-coverage.test.mjs`（按方法+路径与 `managementipc` 操作注册表双向核验 + 漏登记/错分类反例）与 `contracts/automation-coverage.json`；
   - 更新 `scripts/build-application.ps1`、管理宿主构建与 `management-host.json` 生成、`internal/environment/bundle.go`（`CheckBundle`）、`internal/devtool/appcache.go`、`scripts/dev-nodes.ps1`（新缓存组合与单实例打开）、`install.ps1`、`.github/workflows/ci.yml` 及全部受影响测试夹具（`internal/devtool/appcache_test.go`、`cmd/asterhand-dev/main_test.go`、`scripts/test-fast-local-install.ps1`、`scripts/test-local-install-entry.ps1`、`tests/dev-nodes-browser.mjs`）；
   - 按[验证说明](validation.md)完成五组工程门禁、浏览器回归与真机桌面专项验证。

### 必须更新的领域文档及实质内容

- [Web 需求](../../../web/requirements.md)：新增 `WEB-MGMT-01`—`WEB-MGMT-08`，同步更新 `WEB-HARNESS-08` 桌面工作区正文/提示词高度规则。
- [Web 设计](../../../web/design.md)：新增「桌面管理中心与日志窗口视觉统一」章节，并原地修订「设置与登录」与 `WEB-HARNESS-08` 描述以消除默认打开方式与高度上限冲突。
- [安装需求](../../../installation/requirements.md)与[安装设计](../../../installation/design.md)：新增 `INST-42` 与「桌面管理中心宿主与单实例激活」章节，并原地修订 `INST-20`/`INST-22`/`INST-23`/`INST-24` 与「Windows 桌面入口与生命周期」默认唤醒单实例管理窗行为。
- [自动化覆盖清单](../../../automation/coverage.md)与 `contracts/automation-coverage.json`：登记管理窗壳纯展示等价、`managementipc` 完整映射、`desktop_open` 单实例聚焦、`"management"` 草稿传输与通知浮窗合法按 `request_id` 答复边界。
- [开发路线图](../../roadmap.md)与[文档导航](../../../README.md)：登记本功能计划并按实施/验证阶段如实更新状态。

### 自动化与人工例外登记

- **纯展示等价（不新增公共 CLI/MCP 操作）**：管理窗与日志窗的自定义标题栏拖动、最小化/最大化/还原、窗口尺寸记忆、Navigation Rail 折叠、分栏拖动、脚本图专注模式、切页与关闭窗口确认、拖放浮层高亮、白名单打开数据/日志目录与 `files.pick` 属本机展示，业务状态继续由既有 CLI/MCP 公共操作等价读写。
- **既有公共操作保持不变**：命令、脚本图、运行与日志、节点与设备列表、角色基础属性、设置普通项（经 `settings_patch`，含截图配置）、桌面快捷方式/开机自启、模型选择/诊断、Worker 协作、`node_stop` 与 `drafts_*` 草稿接手在桌面管理窗、浏览器兼容页、CLI 与 MCP 间共用同一领域服务，规则与收据完全等价；`desktop_open` 保持既有 `{view: "settings"|"logs", command_id}` 兼容并分别指向单实例桌面管理窗与独立日志窗。
- **既有人工例外红线不变（`AUTO-19` / `AUTO-20`）**：API 密钥、搜索凭据、旧版 `POST /api/settings` 兼容量写、节点组 9 项管理、对端入站执行/审批授权、创建角色开启 `tools_enabled`、单角色工具权限/硬删除/名称漂移裁决、Harness 权限与 Worker 人工审批/免审继续仅限人工入口执行，严禁向普通 CLI/MCP、模型或快捷输入/聊天/日志进程暴露管理协议与通用授权接口；`AsterhandInputHost.exe --notification-host` 保留既有按 `request_id` 限定且经服务端资格校验与幂等去重的待处理交互浮窗通道（`WEB-HARNESS-04/09`）。

---

## 规模与拆分评估

- **主动控制上限**：新增 Go 与前端文件均按单一职责拆分，目标控制在单文件 ≤ 600 行、单函数 ≤ 80 行；管理 IPC 后端分发按领域拆分为 `internal/app/management.go`、`management_nodes.go`、`management_commands.go`、`management_settings.go`、`management_workers.go`、`management_editors.go`。
- **既有大文件核查（800 行提醒 / 1000 行软上限）**：
  - M1 中 `internal/archcheck/boundaries_test.go` 为 757 行。新增规则沿用既有依赖表，集中检查根包精确匹配和子包前缀，保留统一的失败定位。侧栏测试 `tests/desktop-panel-turn-ui.test.mjs`（780 行）、侧栏入口 `web/panel/desktop-panel-app.mjs`（734 行）和 `scripts/test-local-install-entry.ps1`（708 行）仅适配资源路径或测试命令，职责不变。中英文 JSON 是逐键对应的词表数据，两份 `i18n-catalog.mjs` 由同步脚本生成。
  - M2 将管理适配按节点、命令、设置、角色、桌面、协作者和编辑器分开。既有 HTTP 入口保留会话与来源检查，两种传输共用业务校验和写入。前端分别维护生命周期、传输和路由。手写文件均低于 800 行，词表及生成模块沿用 M1 的分类。
  - M3 将视图装配、分栏、传输适配和各领域样式分开维护，桌面与浏览器共用编辑及校验逻辑。两份 HTML 分别声明工作区和兼容弹窗，静态闭包测试同时检查两个入口。改动的手写文件均低于 800 行。既有浏览器装配、图编辑器、协作者与节点控制器中超过 100 行的工厂保留共用的会话状态和事件注册顺序，分页、确认复核和布局逻辑独立验证。
  - M4 由 `webviewhost` 维护缩放、最大化及 DWM，`logwindow` 分别维护独立桥、原生命中与绘制、窗口生命周期。共享样式按资源名验证，颜色与 `tokens.css` 对照测试。手写文件均低于 800 行，生成词表单独计数。`logPane` 保留每个分屏的读取状态与滚动监听，控件创建、前缀重译和选区映射已提取为独立函数。
  - M5 对[根安装脚本](../../../../install.ps1)保留既有的 **1266 行**单文件例外，行数未增加。这是 M1–M5 涉及的手写代码、脚本与测试中唯一达到 800 行且超过 1000 行的文件。[安装 ADR-009](../../../installation/adr/009-fast-local-install.md)要求远程下载的脚本能在 Windows PowerShell 5.1 下独立执行。把候选校验拆到仓库辅助脚本会使远程入口依赖额外文件，也会分散停止节点前的校验顺序。因此只在原有安装候选校验中补齐管理宿主文件、版本、源码和程序摘要检查，编译、图标嵌入与缓存复用仍由构建脚本和开发工具负责。用缺失、摘要不匹配、旧缓存重建及隔离覆盖安装验证该边界。若远程分发契约变更或需要新增独立安装阶段，再评估拆分。
  - M1–M5 最终核查中，其余手写文件均低于 800 行。接近提醒值的文件为侧栏交互测试 `tests/desktop-panel-turn-ui.test.mjs`（780 行）、依赖守卫 `internal/archcheck/boundaries_test.go`（762 行）、本地安装入口夹具 `scripts/test-local-install-entry.ps1`（741 行）和侧栏入口 `web/panel/desktop-panel-app.mjs`（734 行）。中英文词表为数据，两个 `i18n-catalog.mjs` 为生成模块，单列统计。
- **长函数评估**　M1 新增函数均控制在 100 行内。原有 `cmd/asterhand.run` 和 `TestAntigravityPanelStdio` 仅替换侧栏包引用，保留入口顺序和同一进程会话。原有 `app.New` 只调用单独的管理控制器装配函数，保持初始化顺序。原有 `TestWindowsManagedProbeAdmitDenyAndBlockedPipeKill` 将等待子进程启动并终止的步骤抽为辅助函数，其余步骤共用一个进程夹具和清理周期。
- **超限触发规则**：实现阶段若发现任何手写文件因新增内容超过 1000 行，严格按[代码风格](../../code-style.md)先暂停评估并请示用户，不擅自做越界大重构。

---

## 验证与维护

- **基础工程验证命令（PowerShell 7）**：
  ```powershell
  go test -count=1 ./internal/archcheck
  go test -count=1 ./...
  go vet ./...
  npm run typecheck
  node --test tests/automation-coverage.test.mjs
  $uiTests = Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File
  node --test $uiTests.FullName
  pwsh -NoProfile -File ./scripts/check-i18n.ps1
  ```
- **五组完整可复现验证命令**：详见[验证说明](validation.md)（包含外层单引号 PowerShell 交叉编译、非 Windows 返回值单测、完整 Playwright 环境变量、真实日志窗 `ASTERHAND_INPUT_HOST_TEST_DIRECTORY` + `ASTERHAND_DESKTOP_TEST`、独立 `-Group`/`-BasePort` 双节点隔离与 `-Firewall Skip -DesktopShortcut Skip -SkipTailscale` 隔离目录安装验证）。
- **前置环境与未覆盖平台**：桌面原生窗口实测需 Windows 10/11 交互会话与 WebView2 Runtime ≥ `125.0.0.0`；macOS 与 Linux 桌面宿主为后续独立交付项，不在本期实测覆盖范围内。
- **后续工作**：紧随本期完成后立项「节点间文件传输」独立 feature，直接基于本期预留的 `transfers` 一级视图、原生拖放/文件选择契约与大文件直连架构交付跨节点流式续传业务。
