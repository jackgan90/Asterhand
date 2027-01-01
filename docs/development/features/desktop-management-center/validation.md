# 桌面管理中心与统一窗口体系验证说明

本验证说明定义 [desktop-management-center](plan.md) 的长期可复现验证契约、前置条件与平台边界。原始执行日志保存在受忽略目录或对应版本发布物中，不写入本文。

## 目标与契约

- **完整功能名称**：桌面管理中心与统一窗口体系（独立非提权管理窗口宿主、类型化管理管道、单实例跨进程激活、桌面五视图工作台、独立日志窗统一主题标题栏、显式浏览器兼容及 6 项 macOS 跨平台预留契约）。
- **关联权威文档**：
  - [实施计划](plan.md)
  - [Web 需求](../../../web/requirements.md) · [Web 设计](../../../web/design.md) · [Web ADR-003](../../../web/adr/003-desktop-management-center.md)
  - [安装需求](../../../installation/requirements.md) · [安装设计](../../../installation/design.md) · [安装 ADR-017](../../../installation/adr/017-management-host-process-and-activation.md)
  - [自动化覆盖清单](../../../automation/coverage.md) · [草稿接口](../../../automation/draft-handoff.md)

## 前置条件

- **支持平台**：Windows 10/11 x64 交互桌面会话；WebView2 Runtime ≥ `125.0.0.0`；工具链版本以 [依赖清单](../../../../packaging/dependencies.json) 为准（Go、PowerShell 7、Node.js、`npm ci` 安装开发期 `typescript@5.9.3`）。
- **网络、端口与凭据**：全部工程单测、架构守卫、桌面窗体与 `dev-nodes` 多节点回环测试均不要求外网或付费模型凭据；测试节点指定的监听端口必须空闲。跨设备 Tailscale 实测需两台已登录同一 Tailnet 的 Windows 设备并在专用表单配置模型凭据。
- **隔离目录与组保护**：
  - `<install-dir>`、`<data-dir>`、`<temp-group>`、`<free-port>`、`<built-host-dir>` 与 `<playwright-out-dir>` 均指执行者指定的全新临时隔离路径或空闲测试组，切勿复用正式用户安装目录、默认 `dev-nodes` `default` 组或触碰正式防火墙规则与桌面快捷方式；
  - `<new-fast-test-dir>` 与 `<new-entry-test-dir>` 必须是两个互不相同且**尚不存在**的路径（`scripts/test-helpers.ps1` 拒绝已存在的目录，由测试脚本自行创建）。
- **Playwright 环境变量**（仅第 2 组浏览器回归需要）：
  - `ASTERHAND_PLAYWRIGHT_MODULE`：已安装 `playwright` / `playwright-core` 模块入口路径；
  - `ASTERHAND_BROWSER_EXECUTABLE`：本机 Chromium / Edge 可执行文件路径；
  - `ASTERHAND_GRAPH_HISTORY_OUTPUT`：`tests/graph-history-browser.mjs` 的独立输出目录；
  - `ASTERHAND_COMMAND_SELECTION_OUTPUT`：`tests/command-selection-browser.mjs` 的独立输出目录。
- **双物理显示器前置条件**：`internal/quickinput/log_reuse_windows_test.go` 中的跨屏定位专项要求本机接入两个物理显示工作区；单屏环境允许跳过该专项并记录为 `skipped`（不得记为通过）。

## 验证方法（分五组可复现命令，PowerShell 7）

> 所有带环境变量的子 `pwsh -Command` 均使用**外层单引号**并显式传递 `; exit $LASTEXITCODE`，避免父 PowerShell 提前展开 `$env:*` 导致静默跳过或编译错目标。

M1 运行第 1 组的构建与测试命令，以及第 3 组的管理宿主测试。M1 的协议测试校验操作注册、分段、方向、会话和控制消息调度。后续业务分页、编辑器对账和完整工作台交互随对应里程碑验证。前端测试可设置 `ASTERHAND_RECORD_MP4` 为本地合成的测试 MP4，配合已配置的浏览器运行媒体用例。

M2 在第 1 组和第 3 组管理宿主门禁上增加以下检查。单独定位时可运行：

```powershell
go test -count=1 ./internal/localcommands ./internal/app -run TestManagement
node --test tests/management-shell.test.mjs tests/management-transport.test.mjs tests/crypto-fallback.test.mjs tests/shared-assets.test.mjs
```

- [目录与运行状态](../../../../internal/localcommands/management_test.go)遍历 10,000 条命令，在空闲及运行中检查分页完整性、修订失效、状态批次和响应字节数。[命令保存测试](../../../../internal/app/management_commands_test.go)核对修改其他命令后的对象修订与原操作回放。
- [管理编辑器测试](../../../../internal/app/management_editors_test.go)按完整 JSON 编码计量，覆盖 1 MiB 合法请求、超出一个字节、普通操作 256 KiB 上限、业务保存成功后窗口断开和按原提交的领域收据对账。[浏览器收据测试](../../../../internal/app/automation_editor_receipts_test.go)保留旧主体的恢复语义。
- [协作者测试](../../../../internal/app/management_workers_test.go)用总计超过 2 MiB 的角色提示验证摘要分页、按需详情和待批列表独立分页，并轮换管理窗和通知浮窗的首个答复者，核对同一请求只处理一次。
- [原生编辑器测试](../../../../internal/management/native_editors_windows_test.go)须启用第 3 组的管理宿主环境变量。先等待首次激活完成，再把窗口最小化并发送草稿请求，收到匹配的回复后核对窗口仍最小化、未抢前台且关窗会注销原会话。
- 前端测试覆盖真实模块入口、纯内存导航、跨命令脏检查、关闭确认、原位列表复用、双模操作表、两种 Web Crypto 能力同时缺失的八个调用模块。具体业务视图的排版和交互在 M3 验证。

M3 在第 1 组和第 3 组管理宿主门禁上增加双入口资源闭包、工作区切换和确认期间对象变更的回归检查。可单独运行以下命令。

```powershell
node --test tests/management-workbench.test.mjs tests/management-transport.test.mjs tests/management-commands.test.mjs tests/management-settings.test.mjs tests/workers-management.test.mjs tests/workers-turn-detail.test.mjs tests/web-node-group.test.mjs tests/quick-input-bridge.test.mjs
node tests/management-browser.mjs
```

- 第一条覆盖内存路由、同命令聚焦与跨命令取消、显式编辑会话、设置与协作者分页、正文滚动和节点组操作的异步确认。
- [命令保存测试](../../../../tests/management-commands.test.mjs)核对前端和服务端的脚本图错误各只显示一处、属性面板保持收起、切页关窗时通知显示具体原因。[快捷输入测试](../../../../tests/quick-input-bridge.test.mjs)模拟隐藏后漏收松键事件和长按 Esc 关闭浮层，检查重新呼出后第一次 Esc 生效。
- [桌面布局测试](../../../../tests/management-browser.mjs)需先将 `ASTERHAND_PLAYWRIGHT_MODULE`、`ASTERHAND_BROWSER_EXECUTABLE`、`ASTERHAND_MANAGEMENT_OUTPUT` 分别设为本机 Playwright 模块入口、Edge 可执行文件和可写截图目录。测试使用内存宿主、实际管理资源与宿主 CSP，分别以中文星核 1280×820 和英文霜蓝 880×600 检查四个视图、六页设置、分栏复位、最大化热区、文件拖放阻断、深链切换和关窗取消与确认。展开导航栏后，切换视图、设置子页及脚本图专注模式均应保持 176 px，在角色页手动收起和展开时逐次核对宿主收到的布局偏好。真实进程通信、几何恢复和最小化草稿请求另用第 3 组管理宿主门禁验证。
- 浏览器兼容回归使用 `pwsh -NoProfile -File ./scripts/test-dev-nodes.ps1 -Browser` 的临时开发节点，另将 `ASTERHAND_GRAPH_HISTORY_OUTPUT` 和 `ASTERHAND_COMMAND_SELECTION_OUTPUT` 分别设为可写的结果目录，沿用上面的模块与浏览器路径，运行 `node tests/graph-history-browser.mjs` 和 `node tests/command-selection-browser.mjs` 检查图历史及命令选择。

### 第 1 组：无界面工程门禁、架构守卫与跨平台构建（CI 默认全跑）

| 行为与契约 | 可复现命令（PowerShell 7） | 预期可观察结果 |
|---|---|---|
| 架构依赖边界、双宿主与静态资源五包隔离 | `go test -count=1 ./internal/archcheck` | 通过；`internal/webviewhost` 零静态资源依赖；`cmd/asterhand-management-host` 与 `internal/managementhost` 零父业务与 `devnodes`/`inputassets`/`panel` 依赖；`cmd/asterhand-input-host` 与 `inputhost`/`logwindow`/`noticehost`/`capture` 零根包 `web`、`web/sharedweb`、`web/panel` 与 `management*` 依赖 |
| Go 全量单元、协议分段、大数据分页与资源校验 | `go test -count=1 ./...` 与 `go vet ./...` | 全绿；覆盖 `managementipc` 编解码/方向校验/2 MiB 分段/高优车道、10,000 条命令目录分页与 `commands.state` 分批预算、>2 MiB 大 `role_hint` Worker 分页与独立审批队列、接近 1 MiB 完整请求体命令保存/`drafts_commit` 与超限拒绝、对象修订与 `human:web` 收据兼容、双实例受保护目录拒绝合法 `.ps1`/文件、审批浮窗与管理窗去重、`web/index.html` 与 `web/management.html` 闭包及双虚拟源互拒、`web/panel` 嵌入与热加载 |
| 前端静态类型、安全上下文回退与单元测试 | `npm run typecheck`；`$uiTests = Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File; node --test $uiTests.FullName` | 零类型错误；路由/生命周期/异步确认/关窗守卫/双模桥/缺失 `crypto.subtle`+`crypto.randomUUID` 覆盖全部 8 个模块与源码守卫/更新后的 `workers-turn-detail.test.mjs` 与双向 `automation-coverage.test.mjs`（含漏登记和错分类反例）全绿 |
| 运行期中英国际化四层守卫 | `pwsh -NoProfile -File ./scripts/check-i18n.ps1` | 词表同步零漂移；覆盖 `internal/i18n/guard-rules.json` 登记的新 Go 目录与 `web/management.html`，零硬编码文案与未知键 |
| 跨平台编译与非 Windows 行为验证 | `pwsh -NoProfile -Command '$env:GOOS="linux"; $env:GOARCH="amd64"; $env:CGO_ENABLED="0"; go build ./...; exit $LASTEXITCODE'` 与 `pwsh -NoProfile -Command '$env:GOOS="darwin"; $env:GOARCH="arm64"; $env:CGO_ENABLED="0"; go build ./...; exit $LASTEXITCODE'`；非 Windows 构建环境执行 `go test -count=1 ./internal/activation/... ./internal/management/...` | 交叉编译确认平台文件选择与依赖隔离正确；非 Windows 单测确认管理宿主与激活器返回受控 `unsupported` / `desktop_unavailable` |

Windows 可用以下命令单独检查启动器、命令状态与自动化覆盖。

```powershell
go test -count=1 ./internal/devnodes -run TestDevelopmentLauncher
go test -count=1 ./internal/localcommands -run 'TestWindows(ManagedWaitRequiresSignaledProcess|ManagedExplicitExit259|ManagedOutputAndDescendantStop|ConcurrentRunsStopAndRetainIndependently)$'
node --test tests/automation-coverage.test.mjs
```

[开发启动器夹具](../../../../internal/devnodes/launcher_windows_test.go)在临时工作树中验证管理宿主清单、构建期间源码变化后的清理、旧缓存识别和无界面构建边界。命令回归分别检查主进程的真实退出码与后代进程清理，确保停止一个实例不会影响同命令的其他实例。[自动化覆盖守卫](../../../../tests/automation-coverage.test.mjs)对照浏览器请求、桌面操作注册表和机器清单，检查漏登记、错分类和人工授权边界。

桌面与浏览器并发回归由[设置用例](../../../../tests/management-settings.test.mjs)、[协作者关窗用例](../../../../tests/workers-management.test.mjs)、[桌面消息用例](../../../../tests/management-transport.test.mjs)和[跨入口写入用例](../../../../internal/app/management_changes_test.go)覆盖。验证旧确认无法覆盖新凭据或策略，外部变更刷新正确的列表和控件，失效事件保留未提交的草稿，查看日志和录键不触发目录刷新。

[命令工作区用例](../../../../tests/management-commands.test.mjs)在切页后用深链打开缓存中的命令，检查忙碌期间收到的变更最终只刷新摘要。设置用例覆盖恢复归档角色、切换继承模型、快捷键冲突后的再次应用、旧诊断失效及关于页目录和版本。[轮次用例](../../../../internal/app/management_harness_turns_test.go)检查外部取消、自然结束、核对和解决后的活跃列表，并核对连续进度消息不触发 Harness 探测。

### 第 2 组：无界面三节点回环与浏览器兼容 Playwright 回归

| 行为与契约 | 可复现命令（PowerShell 7） | 预期可观察结果 |
|---|---|---|
| 无界面三节点回环回归 | `pwsh -NoProfile -File ./scripts/test-dev-nodes.ps1` | 无桌面宿主启动，三节点配对、聊天、角色与回环接口全绿 |
| 浏览器兼容页与 Playwright 回归 | 配置 `ASTERHAND_PLAYWRIGHT_MODULE`、`ASTERHAND_BROWSER_EXECUTABLE` 后执行 `pwsh -NoProfile -File ./scripts/test-dev-nodes.ps1 -Browser`；另分别配置 `ASTERHAND_GRAPH_HISTORY_OUTPUT`、`ASTERHAND_COMMAND_SELECTION_OUTPUT` 执行 `node tests/graph-history-browser.mjs` 与 `node tests/command-selection-browser.mjs` | 已迁移选择器的 `tests/dev-nodes-browser.mjs`、脚本图历史、批量选择与三节点隔离回归全绿 |
| 显式 CLI `--browser` 实测 | 在第 4 组独立测试节点处于运行状态期间执行 `asterhand open --home <running-node-data-dir> --browser` | 在系统浏览器打开该运行中节点的兼容页面，stdout 与日志不打印登录令牌 |

### 第 3 组：真实 Windows 桌面 WebView2 管理窗与独立日志窗专项门禁

需在交互式 Windows 桌面会话运行（含正则过滤符号的完整命令放在独立代码块中避免表格转义截断）：

1. **管理宿主真实桌面门禁**（验证 Medium IL 降权、虚拟源白名单与 CSP 锁死、无边框最大化/Snap Layouts/多屏 DPI、单实例两跳聚焦、最小化 `live-editors` 无焦点唤醒、`ICoreWebView2File` 拖放与禁止默认导航、关窗脏检查与销毁后 0 孤儿进程、停机不挂起确认框；核对用例实际执行且未跳过）：

```powershell
pwsh -NoProfile -Command '$env:ASTERHAND_MGMT_GATE="1"; go test -v -count=1 ./internal/management/... ./internal/managementhost/... ./internal/app -run TestManagement; exit $LASTEXITCODE'
```

[最小化窗口用例](../../../../internal/management/native_editors_windows_test.go)通过同一宿主验证静默编辑、干净关窗和带草稿关窗还原。另运行 `go test -count=1 ./internal/activation ./internal/launch` 核对目录联接双向激活和多角色大配置。管理宿主测试还覆盖前台权限转交顺序、拖放后台核查、超过 256 项时快速拒绝以及 125% 和 150% 缩放下的重复开关。

M1 中上述命令由 [TestManagement 系列测试](../../../../internal/management/native_windows_test.go)构建独立 GUI 宿主及临时清单，覆盖激活、关闭、重开和停机释放 Profile，并由 [App 关闭测试](../../../../internal/app/management_windows_test.go)检查节点生命周期。以下补充命令覆盖独立 Profile、AUMID、窗口命中测试、附加对象校验与原生对话框配置。资源管理器实际拖放、Snap 悬停与跨物理屏幕显示效果按下文人工项核对。

```powershell
pwsh -NoProfile -Command '$env:ASTERHAND_DESKTOP_TEST="1"; go test -v -count=1 ./internal/webviewhost ./internal/platform/filedialog; exit $LASTEXITCODE'
```

2. **独立日志窗原生主题壳门禁**（先构建包含最新输入宿主的隔离目录 `<built-host-dir>`；核对 `TestManagedLogNativeSurfaceThemesAndText`、`TestLogHiddenCacheEvictsLeastRecentlyUsed` 与 `internal/quickinput/log_reuse_windows_test.go` 实际执行——其中跨屏定位专项需双物理显示工作区，单屏环境记录为 `skipped`；验证无边框 36px 主题标题栏、原生加载/失败骨架态拖动与关闭、星核/霜蓝实时同步、4 隐藏窗 LRU 复用与同屏定位）：

```powershell
pwsh -NoProfile -File ./scripts/build-input-host.ps1 -SkipMediaDecoder -OutputDirectory "<built-host-dir>"
pwsh -NoProfile -Command '$env:ASTERHAND_DESKTOP_TEST="1"; $env:ASTERHAND_INPUT_HOST_TEST_DIRECTORY="<built-host-dir>"; go test -v -count=1 ./internal/logwindow/... ./internal/inputhost ./internal/quickinput -run "TestManagedLog|TestLog|TestNativeLog"; exit $LASTEXITCODE'
```

构建与测试使用同一个空白隔离目录。日志无需媒体解码器。执行后核对以下测试的运行结果。

- [原生窗口专项](../../../../internal/logwindow/native_chrome_windows_test.go)检查标题栏和三键、DWM 设置调用的结果、八向缩放、最大化工作区与还原、滚动位置、同一窗口隐藏后再显示。Windows SDK 将边框颜色定义为只写属性，测试核对实际设置成功的颜色。Snap 悬停菜单需在支持该功能的 Windows 11 桌面人工观察。
- [加载态测试](../../../../internal/logwindow/loading_windows_test.go)覆盖四档 DPI 的拖动区和关闭区、悬停与取消、页面就绪时完成已按下的关闭操作。[独立宿主测试](../../../../internal/quickinput/log_reuse_windows_test.go)制造临时 Profile 创建失败，直接对原生失败窗口检查拖动命中并按关闭按钮，然后核对新窗口成功初始化。
- [工具栏测试](../../../../internal/inputhost/log_toolbar_windows_test.go)在跟随期间检查“更早的输出”，上滚暂停后检查“回到最新”。双主题和双语组合均应保留按钮焦点，后台补读不改变按钮文字、可用状态或透明度。
- 前端可单独运行 `node --test tests/command-log-window.test.mjs tests/log-reader.test.mjs tests/concurrent-command-logs.test.mjs`，检查窗口消息、左侧控件安全区、分屏与分页、编码、反向选区和跟随状态。

3. **从管理窗打开快捷输入**。在有 WebView2 的 Windows 交互桌面运行[首帧测试](../../../../internal/inputhost/surface_tray_reopen_windows_test.go)，核对隐藏、可见但被遮挡、最小化三种状态。后两种应先收到匹配的 `input_ready`，首次调整大小和激活时的客户区高度都应与紧凑输入框相符。另核对普通快捷键和任务栏恢复仍保留展开的会话。

```powershell
pwsh -NoProfile -Command '$env:ASTERHAND_CHAT_GATE="1"; go test -count=1 -v ./internal/inputhost -run "^TestNative(Chat(OpenQuickInputFrames|TrayReopenFrames|ShortcutActivation|DesktopWindow|WindowFrame)|Command(EscapeHidesSurface|ReopenFrames))$"; exit $LASTEXITCODE'
```

### 第 4 组：交互式双节点桌面多实例隔离验证

| 行为与契约 | 可复现命令（PowerShell 7，需交互桌面） | 预期可观察结果 |
|---|---|---|
| 独立临时组双节点隔离（不触碰 `default` 组） | 选用全新 `-Group <temp-group>` 与空闲 `-BasePort <free-port>`：`pwsh -NoProfile -File ./scripts/dev-nodes.ps1 -Action Start -Group <temp-group> -BasePort <free-port> -Count 2`，分别执行 `dev-nodes.ps1 -Action Open -Group <temp-group> -Node A` 与 `-Node B`（重复打开验证单实例聚焦），在运行期间顺带验证第 2 组 CLI `--browser`，结束后执行 `dev-nodes.ps1 -Action Stop -Group <temp-group>` | A/B 各自打开唯一桌面管理窗，标题明确区分 `[DEV · A]`/`[DEV · B]`，任务栏按 `PKEY_AppUserModel_ID` 独立分组不合并，跨节点拖入、普通选文件及 `commands.pick_script` 选兄弟目录 `.ps1` 均被拒绝 |

### 第 5 组：隔离目录本地安装、清单校验与覆盖升级回归

| 行为与契约 | 可复现命令（PowerShell 7） | 预期可观察结果 |
|---|---|---|
| 构建缓存与安装入口脚本单测 | `pwsh -NoProfile -File ./scripts/test-fast-local-install.ps1 -OutputDirectory <new-fast-test-dir>` 与 `pwsh -NoProfile -File ./scripts/test-local-install-entry.ps1 -OutputDirectory <new-entry-test-dir>`（两目录均须尚不存在，由脚本自行创建） | 覆盖 `AsterhandManagementHost.exe` + `management-host.json` 产物校验、缺失/摘要失配拒绝与旧缓存自动重建 |
| 隔离目录覆盖安装与 Profile 句柄释放 | `pwsh -NoProfile -File ./scripts/install-local.ps1 -InstallDir <install-dir> -DataDir <data-dir> -NoBrowser -DesktopShortcut Skip -Firewall Skip -SkipTailscale`，校验 `bundle-check`、打开管理窗后再次以相同隔离参数执行覆盖安装 | 不触碰正式安装目录、正式桌面快捷方式或 Tailscale 防火墙规则；`bundle-check` 通过；覆盖安装停止运行中节点时管理宿主释放 `ui/management/profile` 文件锁，发布新版本无句柄阻塞，`--no-browser` 启动不弹窗 |

### 实体桌面人工验收补充项

- 星核/霜蓝双主题与中英双语实时无损切换（管理主窗、独立日志窗、快捷输入/聊天窗、通知/审批浮窗与托盘同步更新，保留未保存输入与滚动位置）。
- 实体中文 IME 在脚本图节点原地改名、命令表单、角色表单与协作者提问输入中的行为。
- 100%/125%/150% 多屏异 DPI 拖动、最大化、Win11 Snap Layouts、脚本图专注模式、角色放宽布局与关闭管理窗后命令/Worker 后台持续运行。

## 支持边界

- **自动化与真机边界**：第 1–2 组无界面与 Playwright fixture 通过不替代第 3–5 组真实 Windows 交互桌面与隔离安装验收；缺少交互桌面环境时第 3–4 组记为 `skipped`/`blocked`，不得记为通过。
- **未覆盖平台**：macOS 与 Linux 原生 GUI 宿主及原生安装器未在本期实现与实测（第 1 组交叉编译只验证平台文件编译与依赖隔离，不构成非 Windows 桌面验收；平台支持状态维持 [平台矩阵](../../../testing/platforms.md) 登记）。
