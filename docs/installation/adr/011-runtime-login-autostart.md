# ADR-011：运行期登录后自动启动与跨平台拓展边界

- 状态：accepted
- 日期：2026-12-05
- 所属领域与需求：安装与环境（`INST-08`、`INST-09`、`INST-24`、`INST-35`）、Web 交互（`WEB-15`）、自动化（`AUTO-11`、`AUTO-24`）
- 替代 / 被替代记录：无；延续 [ADR-004 桌面入口与托盘](004-desktop-launcher-and-tray.md) 的当前用户交互边界，实施范围见 [运行期开机自动启动计划](../../development/features/runtime-login-autostart/plan.md)

## 背景

用户安装 Asterhand 时默认不开启开机自启动（`INST-24`），而此前仅安装器 `-LoginAtStartup`（及手动删除 `Startup\Asterhand.lnk`）能控制自启，安装后无法在运行期通过 Web 或自动化入口直观开关，也未区分 Windows「任务管理器 / 系统设置 › 应用 › 启动」将已存在快捷方式禁用的系统级状态。与此同时，项目虽然当前仅支持并交付 Windows 节点，但需要为未来 macOS 与 Linux 桌面用户的登录后自启动预留清晰的平台抽象接口，而不耦合进 `app`、HTTP、自动化或前端契约。

## 决策

1. **采用当前用户登录后启动（非 Windows Service）**：Windows 首版复用用户级交互会话启动路径 `FOLDERID_Startup\Asterhand.lnk`，目标为固定 `AsterhandLauncher.exe` 并携带 `--no-browser` 参数（不主动弹出浏览器窗口）。Asterhand 依赖当前用户 DPAPI 凭据、交互系统托盘、全局快捷键、独立非提权 WebView2 宿主以及用户登录态的本地 Coding Harness，保持交互会话边界不可退化为无桌面 Windows Service。
2. **以系统实际注册状态为唯一事实源**：运行期不向 `desktop-settings.json` 缓存自启布尔值，也不在运行期改写 `installation.json`。Windows 状态同时观察两项事实：
   - 启动目录中归属本安装的 `Asterhand.lnk`（同时识别新启动器 `AsterhandLauncher.exe` 与历史 `start.ps1 -NoBrowser` 入口；同名外部文件/目录视为冲突 `conflict: true`，拒绝覆盖与删除）；
   - 注册表 `HKCU\Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\StartupFolder` 下同名值（首字节奇数如 `0x03` 表示已在 Windows 系统设置中禁用，状态返回 `enabled: false, disabled_by_os: true`；在应用内显式开启时写回规范快捷方式并清除该覆盖值以恢复生效，显式关闭且确认归属本安装时删除 `.lnk` 并尽最大努力清理对应覆盖值）。
3. **跨平台 `AutoStartBackend` 抽象**：在 `internal/launch` 定义平台无关的 `AutoStartBackend` 接口（`Supported() bool`、`Mechanism() string`、`Inspect() AutoStartStatus`、`Apply(ctx context.Context, enabled bool, authorize func() error) (AutoStartStatus, error)`）及统一托管管理器 `AutoStartManager`（锁保护、10 分钟 / 256 条操作幂等缓存；`authorize` 在持锁与归属检查后、首次修改前执行），与具体操作系统解耦。本次仅实施 Windows 后端（`autostart_windows.go`，`mechanism: "windows_startup_folder"`）与非 Windows 占位实现（`autostart_other.go`，`supported: false`, `mechanism: "unsupported"`）。后续接入平台分别按对应编译标签扩展：
   - macOS（`//go:build darwin`）：`~/Library/LaunchAgents/<label>.plist`（`RunAtLoad=true`、`KeepAlive=false`、`LimitLoadToSessionType=Aqua`）；
   - Linux（`//go:build linux`）：`$XDG_CONFIG_HOME/autostart/asterhand.desktop`（或面向桌面会话的 `systemd --user`），并随 Unix 安装形态一并泛化 `installation.go` 的可执行名解析。
4. **安装器与共享启动锁协调**：`install.ps1` 保持全新安装默认关闭自启且不新增额外交互询问；覆盖升级沿用已有本安装启动快捷方式而不覆盖其 Windows 系统禁用状态；仅当调用者显式传入 `-LoginAtStartup` 且写出归属快捷方式时，才清理 `StartupApproved\StartupFolder\Asterhand.lnk`。运行期与安装器共用同一按当前用户 Startup 目录派生的命名互斥锁（`Local\AsterhandStartup-<sha256>`），安装激活在单一持续持锁区间内完成预检、发布、快捷方式写入与 `installation.json` 更新（`Write-InstallRecord` 仅在快捷方式更新成功后提交，首次安装失败时清退已发布的根入口及新建快捷方式）。

## 备选与后果

- **备选方案 A：在运行期注册 Windows Service 或计划任务（ONLOGON）**：服务处于 Session 0，无法承载当前用户 DPAPI 密钥解封、托盘图标、全局热键与桌面宿主；计划任务需要更多权限且与用户直观可见的「启动文件夹 / 任务管理器启动项」不一致，且会破坏 `AsterhandLauncher.exe` 统一的互斥锁与单实例启动检查，故放弃。
- **备选方案 B：直接向 `desktop-settings.json` 写入自启意图字段并在后台对账**：与桌面快捷方式开关一致，外部用户可能在操作系统设置或资源管理器直接删除或禁用启动项，保存副本必然导致界面显示与系统现实漂移，故不采纳。
- **后果**：Windows 版本 `AutoStartStatus` 需通过接口注入 `startupApprovalStore` 进行单元测试，避免污染宿主机真实 `HKCU`；非 Windows 平台只保证交叉编译与契约一致，在完成原生桌面实现与实测前始终隐藏该 UI 并拒绝写操作。

## 验证与关联

- [安装与环境需求](../../installation/requirements.md)（`INST-35`） / [安装与环境设计](../../installation/design.md)
- [Web 交互需求](../../web/requirements.md)（`WEB-15`） / [Web 设计](../../web/design.md)
- [自动化需求](../../automation/requirements.md) / [自动化设计](../../automation/design.md) / [覆盖清单](../../automation/coverage.md)
- 平台边界：本轮已覆盖 Windows 11/Windows x64 单元、COM 快捷方式与 HTTP/进程内 `automation.Registry` 等价验证（CLI/MCP 管道传输与 Schema 一致性由既有端到端管道及覆盖守卫测试保障），以及 macOS/Linux 交叉编译检查；macOS 与 Linux 的原生自启动行为尚未实现且未在目标操作系统实测。
