# 运行期开机自动启动与跨平台扩展接口

## 基本信息

- 功能名称（目录使用语义明确的英文名称）：`runtime-login-autostart`
- 目标与用户价值：用户可在正式安装节点运行期间随时通过 Web「设置 → 通用」或 CLI / MCP 开启或关闭「开机自动启动」（登录后后台静默启动节点且不自动打开浏览器），并能识别且按明确意图恢复在 Windows 任务管理器/系统设置中被禁用的启动项，同时在 `internal/launch` 预留清晰的 `AutoStartBackend` 跨平台接口供后续接入 macOS 与 Linux。
- 状态：已完成文档与架构决策、源码实现、三轮独立 Codex 审查闭环、全量工程验证与 Windows 实机用户验收。
- 关联 Rxx / Cxx / 领域需求 ID：`INST-08`、`INST-09`、`INST-24`、`INST-35`、`WEB-15`、`AUTO-11`、`AUTO-24`
- 相关领域 requirements / design 链接：
  - [安装与环境需求](../../../installation/requirements.md) / [安装与环境设计](../../../installation/design.md) / [安装指南](../../../installation/quickstart.md)
  - [Web 交互需求](../../../web/requirements.md) / [Web 设计](../../../web/design.md)
  - [自动化需求](../../../automation/requirements.md) / [自动化设计](../../../automation/design.md) / [覆盖清单](../../../automation/coverage.md)
- ADR（仅有新决策时）：[ADR-011：运行期登录后自动启动与跨平台拓展边界](../../../installation/adr/011-runtime-login-autostart.md)

## 范围

- 本次实现：
  1. **跨平台 `AutoStartBackend` 与 `AutoStartManager`（`internal/launch/autostart.go`）**：
     - 定义统一平台抽象接口 `AutoStartBackend`（`Supported()`、`Mechanism()`、`Inspect()`、`Apply(ctx, enabled, authorize)`，其中 `authorize` 在取得 OS 锁并完成归属检查后、首次修改磁盘/注册表前调用）及平台无关的托管控制器 `AutoStartManager`（操作 ID 校验、互斥串行化、10 分钟/256 条幂等缓存；同 ID 幂等重放保留原操作错误结论同时返回实时系统状态快照），与具体操作系统解耦。
     - 统一状态模型 `AutoStartStatus` 包含 `supported`、`available`、`enabled`、`conflict`、`disabled_by_os`、`mechanism`、`reason`、`message_key` 与 `last_operation`。
  2. **Windows 首版实现（`internal/launch/autostart_windows.go`）与非 Windows 占位（`internal/launch/autostart_other.go`）**：
     - 基于 `FindInstallation` 与同目录 `AsterhandLauncher.exe` 判定正式安装态（未安装/开发运行态返回 `supported: true, available: false, reason: "not_installed"`）；`shelllink_windows.go` 支持显式参数，开机启动快捷方式 `FOLDERID_Startup\Asterhand.lnk` 目标为 `AsterhandLauncher.exe --no-browser`，同时兼容识别历史 `start.ps1 -NoBrowser` 入口。
     - 写入/删除前除按数据目录获取启动互斥锁（`acquireLaunchLock`）外，还获取按当前用户 Startup 目录派生的共享命名互斥锁（`acquireStartupLock` -> `Local\AsterhandStartup-<sha256>`，与 `install.ps1` `Get-StartupMutexName` 共用同一 Win32 路径规范化协议），在锁内复核调用方授权与退出状态后完成写入与 `SHChangeNotify`；若存在外部同名文件、目录或指向其他程序的 `.lnk`，开启返回 `409`（`conflict`）且不覆盖或删除原文件；对局部写入失败保留非终态 `unknown` 收据供 `operations_get` 对账并在对账后标记 `AutomationState.Complete=true` 可回收。
     - 读取当前用户注册表 `HKCU\Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\StartupFolder` 下 `Asterhand.lnk` 状态（首字节奇数如 `0x03` 识别为 `disabled_by_os: true`、`enabled: false`）；运行期显式开启时写出标准 `.lnk` 并删除对应禁用覆盖值（新建 `.lnk` 后清理失败自动回滚删除，已存在 `.lnk` 时标为部分提交供对账），显式关闭且确认归属本安装时删除 `.lnk` 并尽最大努力清理该覆盖值（冲突文件不触及注册表）。
     - 非 Windows 构建使用 `autostart_other.go`（`supported: false, mechanism: "unsupported"`），并记录后续 macOS（`LaunchAgent`）与 Linux（XDG autostart / `systemd --user`）接入约束。
  3. **Node HTTP API、自动化公共操作与中断恢复（`internal/app`、`internal/automation`、`contracts/automation-coverage.json`）**：
     - `App` 装配 `AutoStart *launch.AutoStartManager`；提供 `GET /api/desktop/autostart` 与 `POST /api/desktop/autostart`（纳入 `desktopRequests` 限流、会话认证、同源 Origin/CSRF、节点退出检查与请求语言本地化）。
     - `settings_get` 返回新增 `auto_start` 字段；新增可批处理写操作 `settings_auto_start`（`Role: "edit"`, `Write: true`, `Batch: true`），持久化 `operations.State` 并在 `reconcileAutomationOperation` 中按 `!Conflict && !DisabledByOS && Enabled == desired.Enabled` 完成崩溃对账。
  4. **Web「设置 → 通用」即时开关（`web/desktop-autostart.mjs`、`web/index.html`、`web/node-settings.mjs`、`web/app.js`）**：
     - 在「显示桌面图标」开关下方提供即时开关「开机自动启动」：不支持平台隐藏，未正式安装置灰并提示原因，被系统禁用时显示告警文案并保持开关可点击以一键恢复；开启/关闭不标记节点设置表单未保存（`#settings-dirty`），`409` 冲突或失败时回退勾选态并支持重开设置按 `last_operation` 对账与运行期双语切换。
  5. **安装器协调（`install.ps1`）**：
     - 保持全新安装默认关闭自启、不增加额外交互询问、升级保留已有 `Startup\Asterhand.lnk`；仅在显式传入 `-LoginAtStartup` 且成功写入归属快捷方式时清理 `StartupApproved\StartupFolder\Asterhand.lnk` 禁用覆盖值。
- 明确非目标：
  - 不实现 Windows Service 或提权计划任务开机自启。
  - 本次不实现也不声称支持 macOS / Linux 原生开机自启动（仅保留编译通过的非 Windows 占位后端与清晰的接口扩展边界）。
  - 不向 `desktop-settings.json` 缓存 `auto_start` 布尔值，不在运行期修改 `installation.json`。
  - 不在安装器增加交互式自启询问，也不在普通升级时擅自清除用户在 Windows 系统设置中手动设置的启动禁用项。
- 依赖和待验证假设：
  - 无新增第三方 Go 或 npm 依赖；Windows Known Folder 与注册表读写复用已有 `golang.org/x/sys/windows` 与 `golang.org/x/sys/windows/registry`。
  - Windows `StartupApproved\StartupFolder` 二进制值遵循首字节奇偶位约定（偶数如 `0x02` 为允许，奇数如 `0x03` 为禁用），单元测试通过可注入 `startupApprovalStore` 隔离验证，不污染宿主机真实注册表。
- 验收用例及预期可见结果：
  1. **开启开机自启**：在正式安装的 Windows 节点打开 Web「设置 → 通用」，开启「开机自动启动」后立即保存，不触发 `#settings-dirty`；当前用户 Startup 目录生成指向 `AsterhandLauncher.exe --no-browser` 的 `Asterhand.lnk`。
  2. **关闭与升级保留**：切换关闭后 Startup 快捷方式被移除，再次运行本地/正式升级不自动复活；若开启状态下执行普通升级，快捷方式自动更新为新版本启动器路径。
  3. **系统禁用识别与恢复**：当 Windows 任务管理器或系统设置在 `StartupApproved\StartupFolder` 禁用 `Asterhand.lnk` 后，界面显示为关闭并伴随系统禁用警告说明；再次点击开启即清除覆盖并恢复自启。
  4. **外部冲突与未安装态**：启动目录已存在非本安装的同名 `.lnk` 时开启报 `409` 冲突并保留原文件；开发直启模式下开关置灰提示仅正式安装版可用；非 Windows 构建隐藏控件并返回 `supported: false`。
  5. **CLI / MCP 等价**：`asterhand automation settings_get` 与 `settings_auto_start`（及 MCP 同名工具）与 Web 共用 `AutoStartManager`，结果、冲突码及收据一致。

## 实施与文档同步

- 实施步骤：
  1. 编写本功能计划与 [ADR-011](../../../installation/adr/011-runtime-login-autostart.md)，同步安装、Web、自动化领域需求、设计与覆盖清单及路线图。
  2. 在双语词表增补 9 个对称键值并运行 `node ./scripts/sync-i18n.mjs` 生成前后端词表模块。
  3. 在 `internal/launch` 扩展 `writeShellLink` 参数并实现 `AutoStartManager`、`AutoStartBackend`、Windows `StartupFolder` + `StartupApproved` 后端、非 Windows 占位及单元/COM 测试。
  4. 在 `internal/app`、`internal/automation` 与 `contracts/automation-coverage.json` 接入 `/api/desktop/autostart`、`settings_get.auto_start`、`settings_auto_start`、schema、崩溃恢复与等价测试。
  5. 在 `web/` 与 `install.ps1` 实现前端即时开关、前端单元/交互测试与安装器 `Clear-StartupApprovalOverride` 协调测试。
- 必须更新的领域文档及实质内容：
  - [安装与环境需求](../../../installation/requirements.md) / [安装与环境设计](../../../installation/design.md) / [安装指南](../../../installation/quickstart.md)：新增 `INST-35`，说明运行时自启查询/切换、`StartupApproved` 单一事实源、冲突保护、安装器显式 `-LoginAtStartup` 行为与跨平台扩展接口。
  - [Web 交互需求](../../../web/requirements.md) / [Web 设计](../../../web/design.md)：新增 `WEB-15`，明确通用页控件布局、系统禁用状态反馈、`/api/desktop/autostart` 与 `desktop-autostart.mjs`。
  - [自动化需求](../../../automation/requirements.md) / [自动化设计](../../../automation/design.md) / [覆盖清单](../../../automation/coverage.md)：更新 `AUTO-11`，补充 `settings_get.auto_start`、`settings_auto_start` 及崩溃对账契约与覆盖映射。
  - [开发路线图](../../roadmap.md)、[文档导航](../../../README.md)、[项目 README](../../../../README.md)：补充运行期开机自动启动入口与能力说明。

## 规模与拆分评估

- 超限文件 / 函数及物理行数：
  - 全部新增与修改的 Go、MJS、HTML 与 PowerShell 源码文件均控制在 `<= 1000` 物理行以内，所有新增与修改函数控制在 `<= 100` 物理行以内。
  - `internal/i18n/locales/zh-CN.json` 与 `internal/i18n/locales/en-US.json` 为仓库统一的扁平双语词表（已逾 1150 行），延续既有扁平结构约束不作拆文件重构；本次仅追加 9 个条目。
- 内聚性、拆分理由和安全性：
  - `internal/launch` 将 `AutoStartManager`（平台无关状态/幂等协调与 `AutoStartBackend` 接口）同 `autostart_windows.go`（Win32 KnownFolder/COM/StartupApproved 实现）与 `autostart_other.go`（非 Windows 占位）按编译边界严格分离；前端开关逻辑独立置于 `web/desktop-autostart.mjs`，不膨胀 `web/node-settings.mjs` 或 `web/desktop-settings.mjs`。
- 例外理由或后续处理：上述扁平词表文件为仓库既有结构约束例外，后续如独立重构国际化存储格式再单独立项评估。

## 验证与维护

- 仓库测试入口、复现方法和预期结果：
  - 双语词表与静态守卫：`node ./scripts/sync-i18n.mjs`、`pwsh -NoProfile -File ./scripts/check-i18n.ps1`。
  - 静态资源、覆盖守卫与前端单测：`node ./scripts/verify-frontend-assets.mjs`、`node --test tests/*.test.mjs`（含 `tests/desktop-autostart.test.mjs`、`tests/web-interactions.test.mjs`、`tests/automation-coverage.test.mjs`）。
  - Go 测试与静态检查：`go test ./...`、`go vet ./...`（覆盖 `internal/launch` 模拟与真实 Windows `WScript.Shell` COM 互操作及 `internal/app` HTTP 与进程内 `automation.Registry` 等价测试；CLI / MCP stdio 管道共享及 Schema 一致性由 `TestAutomationCoverage`、`tests/automation-coverage.test.mjs` 与现有 `TestCLIAndRealMCPStdioSharePipeBusinessOperation` 保障）。
  - 跨平台交叉编译验证：`GOOS=darwin GOARCH=arm64 go build ./...`、`GOOS=linux GOARCH=amd64 go build ./...` 及 `GOOS=linux GOARCH=amd64 go test -c ... ./internal/launch`（验证 `!windows` 构建标签与接口无耦合，不代表在目标 OS 原生运行）。
  - 安装器 PowerShell 回归：`pwsh -NoProfile -File ./scripts/test-installer-desktop.ps1 -OutputDirectory <temp-dir>`、`pwsh -NoProfile -File ./scripts/test-installer-bootstrap.ps1 -OutputDirectory <temp-dir>`、`pwsh -NoProfile -File ./scripts/test-local-install-entry.ps1 -OutputDirectory <temp-dir>`、`pwsh -NoProfile -File ./scripts/test-installer-system-dependencies.ps1 -OutputDirectory <temp-dir>`。
- 前置环境和未覆盖平台：
  - 本仓测试与安装验证仅覆盖 Windows x64 环境；macOS 与 Linux 仅覆盖交叉编译，未接入安装器也未在对应实体系统运行测试，接入新平台后端后需单独在目标桌面会话完成原生验收。
- 相关功能与领域文档链接：
  - [运行期桌面图标开关](../runtime-desktop-shortcut/plan.md)
  - [Windows 桌面启动与托盘生命周期](../windows-desktop-lifecycle/plan.md)
  - [日常操作覆盖清单](../../../automation/coverage.md)
