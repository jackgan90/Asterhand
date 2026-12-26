# Wave 4C 桌面宿主内核解耦、前端领域分包与输入宿主零业务依赖重构计划

## 1. 背景与范围

延续 [Wave 4B 工作区子包解耦、OpenClaw 契约收敛与 Worker 适配器结构塑形重构](../architecture-refactoring-wave4b/plan.md)，本轮重构分两步彻底完成桌面 GUI 宿主子系统的架构解耦：
- **Step 1（版本元信息、通知线缆与 IPC 协议契约收口）**：沉淀纯零内部依赖叶子包 `internal/buildinfo`（承接 `Version`、`SourceDigest` 等链接期元信息，更新 10 处构建/测试脚本与夹具的 `-ldflags` 目标路径）与 `internal/notifications/wire`（剥离通知快照/卡片/交互事件线缆类型，与 `internal/notifications` 服务/队列彻底解耦）；将 `internal/quickinput/hostipc` 升级为两阶段按 `Kind` 分派声明式校验器，并固化 v1 黄金向量回归（`compat_v1_test.go`），确保父子进程线缆协议 100% 向后兼容。
- **Step 2（`internal/webviewhost` 通用内核抽离、六领域分包与 `cmd/asterhand-input-host` 零父业务包依赖焊接）**：
  - `internal/quickinput/hostipc` 改用 `internal/notifications/wire` 并沉淀子进程共用的 `hostipc.Peer`，消除 `hostipc` 对 `internal/notifications` 服务的依赖；
  - 保留 `internal/quickinput/assets/` 磁盘路径不动（兼容 50+ 前端单测及 `verify-frontend-assets.mjs` / `sync-i18n.mjs` 脚本），新增零内部依赖叶子入口 `internal/quickinput/assets/embed.go` 导出 `assets.FS`；
  - 抽离纯通用 Win32 STA + WebView2 宿主内核 `internal/webviewhost`（及仅限测试导入的 `internal/webviewhost/webviewtest`），以窄接口 `SurfaceRole` 及正交可选扩展接口（`FrameConfigurator`、`WindowLifecycle`、`InitFailureHandler`、`AbortChecker`、`InitStageObserver`、`ControllerVisibilityPolicy`、`ProfileCleaner`、`ResourceInterceptor`、`ResourceServer`、`CSPOverrider`、`CloseHandler`、`BeforeCloseHandler`、`HideHandler`、`SuspendPolicy`、`TimerHandler`、`WindowEventHandler`、`AppearanceHandler`）取代原 `nativeSurface` 上的 5 个硬编码角色指针；
  - 将原大包 `internal/quickinput` 拆分为 6 个独立领域包与精简父协调包：
    - `internal/filepicker`（独立普通用户脚本文件选择对话框与 `--pick-script` 入口）；
    - `internal/recording`（本地录屏计划、音频设备枚举、受控原生录制进程监管、可拖动范围预览流、导出与缓存卫生）；
    - `internal/capture`（屏幕取景、HDR 映射、窗口预选、贴图窗口集合与复用截图编辑器角色）；
    - `internal/logwindow`（托管命令独立日志窗口宿主、同屏定位、代次隔离 profile 清理与原生加载占位角色）；
    - `internal/noticehost`（本地命令完成通知卡片堆叠宿主与编程协作者交互浮窗角色，仅依赖 `internal/notifications/wire`）；
    - `internal/inputhost`（独立 GUI 子进程入口 `Run(args []string) error` 及快捷输入 WebView2 角色/几何/桥接/激活诊断，按参数分派至 `capture.ServeHost`、`logwindow.ServeHost`、`noticehost.ServeHost` 或本机快捷输入循环）；
    - 精简后的父包 `internal/quickinput`（仅保留父进程控制器、热键绑定与录制、配置偏好、内存草稿、聊天/命令/截图路由、子进程监管及面向 `cmd/asterhand` / `internal/app` 的薄门面）；
  - 切换 [cmd/asterhand-input-host/main.go](../../../../cmd/asterhand-input-host/main.go) 直接调用 `inputhost.Run(os.Args[1:])`，完全断开对 `internal/quickinput` 与全部父级业务包的编译依赖；
  - 同步收紧 [internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go)、[internal/i18n/guard-rules.json](../../../../internal/i18n/guard-rules.json)、[scripts/test-quick-input.ps1](../../../../scripts/test-quick-input.ps1)、[tests/recording/ui-build.ps1](../../../../tests/recording/ui-build.ps1)、[contracts/automation-coverage.json](../../../../contracts/automation-coverage.json) 与全部权威文档及相对链接。

涉及领域与权威文档：
- **全局架构（`docs/overview`）**：[全局设计](../../../overview/design.md)
- **安装与桌面宿主（`docs/installation`）**：[安装与环境设计](../../../installation/design.md)、[截图宿主设计](../../../installation/screen-capture.md)、[录屏宿主设计](../../../installation/screen-recording.md)
- **开发治理（`docs/development`）**：[开发治理设计](../../design.md)、[路线图](../../roadmap.md)、[文档导航](../../../README.md)、[代码风格](../../code-style.md)、[800 行职责评估决策](../../adr/003-file-size-review.md)

## 2. 需求与契约边界

- 关联既有需求 ID（本轮为纯架构与包边界重构，保持产品行为、线缆协议、权限边界、热键与多语言 100% 等价）：
  - [安装与环境需求](../../../installation/requirements.md)：独立非提权 `AsterhandInputHost.exe` 进程隔离、受限令牌、版本/源码摘要核对及各宿主模式互斥契约；
  - [Web 与快捷输入需求](../../../web/requirements.md)：快捷输入面板、独立日志窗口、截图与录屏编辑、完成通知与交互浮窗行为一致；
  - [开发治理需求](../../requirements.md)：`DEV-02`（代码/测试/文档同一交付单元）、`DEV-04`（800 行职责评估与 1000/100 行软约束）、`DEV-10`（长期文档版本控制链接零死链）、`DEV-11`（区分已验证与受环境限制边界）。
- 兼容性边界：
  - `internal/quickinput/hostipc` v1 线缆格式、字段名与方向校验完全不变，由 [compat_v1_test.go](../../../../internal/quickinput/hostipc/compat_v1_test.go) 锁定；
  - `internal/quickinput/assets/` 物理目录零变动，所有前端 JS/HTML/CSS 与 50+ 前端测试无需迁移路径；
  - `internal/quickinput` 对 `cmd/asterhand`、`internal/app`、`internal/desktop` 暴露的公共符号与薄门面保持零破坏兼容。

## 3. 设计要点与核心不变量（含评审约束落实）

### 3.1 Win32 STA 线程与 COM/DPI 契约不变量
- [internal/webviewhost/surface_windows.go](../../../../internal/webviewhost/surface_windows.go) 中 `(*Surface).Run` 严格保留永久 `runtime.LockOSThread()`（退出时不调用 `UnlockOSThread`，令 Go 运行时终止 OS 线程并彻底回收 WebView2 原生 TLS 缓存）、`SetThreadDpiAwarenessContext(^uintptr(3))`（PMv2 物理像素坐标契约）及 `CoInitializeEx(0, 2)`（STA 单线程套间）。
- `webviewhost` 与 `inputhost` 使用自有结构化错误 `webviewhost.Error` 替代原 `hotkey.RegistrationError` 引用，避免通用 GUI 内核与子进程反向耦合 `internal/hotkey`。

### 3.2 截图独立源、CSP 与录屏预览优先拦截不变量
- [internal/webviewhost/surface_content_windows.go](../../../../internal/webviewhost/surface_content_windows.go) 在 `WebResourceRequested` 回调中严格按以下顺序分派：
  1. 先执行可选 `ResourceInterceptor.InterceptResource`（供 `captureSurface` 在静态白名单之前优先拦截并服务 `recording.Session.PreviewRequest` 可拖动字节范围预览流）；
  2. 再执行可选 `ResourceServer.ServeResource`（供 `captureSurface` 维持独立源 `capture.Origin` 与最小静态资源白名单，对未授权路径稳定返回 `403`）或默认 `InputResource` 快捷输入白名单；
  3. 响应头按可选 `CSPOverrider.ContentSecurityPolicy`（`captureSurface` 附加 `; media-src 'self'`）或默认 `InputCSP` 严格注入，不放松任何安全头。

### 3.3 `cmd/asterhand-input-host` 与桌面内核零父级业务包依赖
- `cmd/asterhand-input-host/main.go` 仅导入 `os` 与 `internal/inputhost`，生产依赖图仅包含纯叶子/线缆/平台/桌面 GUI 包，**彻底清零**对 `internal/quickinput`、`internal/config`、`internal/llm`、`internal/roleidentity`、`internal/hotkey`、`internal/localcommands`、`internal/notifications`、`internal/app`、`internal/desktop`、`internal/launch`、`internal/store`、`internal/peer`、`internal/roles`、`internal/conversation`、`internal/executor`、`internal/workspace`、`internal/workers`、`internal/harnesses`、`internal/contexts`、`internal/automation`、`internal/operations` 的直接或传递依赖。
- `internal/notifications` 通过类型别名复用了 `internal/notifications/wire` 的 `Snapshot`/`Event`，因此 `*noticehost.Host` 在零导入 `internal/notifications` 的前提下原生满足 `notifications.Presenter` 接口。
- 所有新增桌面包均提供非 Windows 构建桩文件（`*_other.go`），确保 `go list -deps -json ./...` 与 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...` 在跨平台构建图上完整受检。

### 3.4 架构与国际化守卫规则加固
- [internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go) 新增锁定：
  - 纯零内部依赖叶子包：`internal/buildinfo: nil`、`internal/notifications/wire: nil`、`internal/quickinput/assets: nil`；
  - 新增 `input-host-and-desktop-core-no-parent-business-layers` 规则，禁止 `cmd/asterhand-input-host`、`internal/inputhost`、`internal/webviewhost`、`internal/quickinput/hostipc`、`internal/capture`、`internal/recording`、`internal/logwindow`、`internal/noticehost` 依赖任何父级业务包；
  - 将 `internal/webviewhost`、`internal/inputhost`、`internal/capture`、`internal/recording`、`internal/logwindow`、`internal/noticehost`、`internal/filepicker` 纳入 `non-ui-packages-no-ui-or-web-stack` 与 `workspace-subpackages-no-parent-or-upper-layers` 禁止子树。
- [internal/i18n/guard-rules.json](../../../../internal/i18n/guard-rules.json) 将全部 9 个新增/分拆 Go 包纳入 `go_checked_dirs`，保障全栈词表与硬编码守卫无死角覆盖。

## 4. 文件与函数规模评估

按[代码风格规范](../../code-style.md)与[800 行职责评估决策](../../adr/003-file-size-review.md)对 Wave 4C 涉及的全部 12 个包执行物理行数（含注释和空行）与 Go AST 生产函数规模扫描：
- **零文件达到 800 物理行提醒值或 1000 行软上限**：
  - 全部相关 Go 文件中行数最高前四位为 [compat_v1_test.go](../../../../internal/quickinput/hostipc/compat_v1_test.go)（721 行）、[controller.go](../../../../internal/quickinput/controller.go)（677 行）、[boundaries_test.go](../../../../internal/archcheck/boundaries_test.go)（644 行）与 [surface_windows.go](../../../../internal/webviewhost/surface_windows.go)（628 行），均显著低于 800 行；
  - 原 `internal/quickinput` 中 110+ 个职责混杂的桌面/渲染/取景/录屏/日志/通知文件已按领域边界分散为高内聚独立包，父包仅保留 50 个（28 生产 + 22 测试）聚焦父进程协调的文件。
- **零超 100 物理行生产函数**：经 Go AST 扫描全部 11 个 Wave 4C 生产包（`cmd/asterhand-input-host`、`internal/buildinfo`、`internal/notifications/wire`、`internal/quickinput/...`、`internal/webviewhost`、`internal/filepicker`、`internal/recording`、`internal/capture`、`internal/logwindow`、`internal/noticehost`、`internal/inputhost`），超过 100 物理行的生产函数数量为 **0**。

## 5. 验收条件与可复现验证命令

验收条件：
1. `go list -deps ./cmd/asterhand-input-host` 仅包含纯叶子/线缆/平台/桌面 GUI 包，零父级业务包依赖；`internal/archcheck` 在 Windows 与 Linux 构建图上均通过。
2. 全仓 `go vet ./...`、`go test -count=1 -p=4 ./...` 与 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...` 全部通过。
3. 使用 `-ldflags "-H=windowsgui -X github.com/jackgan90/Asterhand/internal/buildinfo.SourceDigest=development"` 独立编译 `cmd/asterhand-input-host` 烟测通过。
4. 动态全量 Node 前端单测（`tests/*.test.mjs`）、四层 i18n 守卫（`scripts/check-i18n.ps1`）与前端资源完整性校验（`scripts/verify-frontend-assets.mjs`）全部通过。
5. 全仓 Markdown 本地链接扫描零死链且所有链接目标均受 Git 版本控制；`gofmt -l .` 无未格式化文件。

可复现验证命令（均在仓库根目录执行）：
- 输入宿主依赖图审计：
  ```powershell
  go list -deps ./cmd/asterhand-input-host | Select-String 'github.com/jackgan90/Asterhand'
  ```
- Go 静态检查、全量测试与架构守卫：`go vet ./...`、`go test -count=1 -p=4 ./...`
- Linux 交叉编译：`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...`
- 输入宿主 GUI 二进制构建烟测：
  ```powershell
  go build -ldflags '-H=windowsgui -X github.com/jackgan90/Asterhand/internal/buildinfo.SourceDigest=development' -o $env:TEMP\asterhand-w4c-smoke\AsterhandInputHost.exe ./cmd/asterhand-input-host
  ```
- 快捷输入与分拆桌面包回归脚本：`pwsh -NoProfile -File ./scripts/test-quick-input.ps1 -OutputDirectory out/quick-input-test`（交互桌面与真机 WebView2/热键/录屏回归加 `-Desktop` 并按需配合 `ASTERHAND_CHAT_GATE=1`）
- 动态全量 Node 测试、i18n 守卫与前端资源完整性：
  ```powershell
  $tests = @(Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File | Sort-Object Name | ForEach-Object { $_.FullName })
  node --test @tests
  pwsh -NoProfile -File ./scripts/check-i18n.ps1
  node ./scripts/verify-frontend-assets.mjs
  ```

验证边界：
- 常规无桌面参数模式下覆盖全部 Go/Node 单元测试、协议黄金向量、架构依赖图守卫、i18n 守卫、前端资源校验、Windows 输入宿主构建烟测及 Linux `CGO_ENABLED=0` 交叉编译；
- 依赖真实交互 Windows 桌面与 Medium 权限 WebView2 渲染器（`ASTERHAND_DESKTOP_TEST=1` / `ASTERHAND_CHAT_GATE=1`）及本机 C++ 录制二进制 `AsterhandRecorder.exe` 的桌面实测按环境可用性单独执行与记录，不可用时明确标注 `skipped`/`blocked`，不替代实机用户验收。
