# ADR-017：独立非提权管理宿主、类型化管道协议与单实例激活

- 状态：accepted（Windows 首期已实现、验证并通过本机用户验收）
- 日期：2027-01-01
- 所属领域与需求：安装与环境（`INST-42`、`INST-20`、`INST-22`、`INST-23`、`INST-27`、`INST-38`、`INST-40`）
- 替代 / 被替代记录：更新 [ADR-004](004-desktop-launcher-and-tray.md) 的打开默认目标由浏览器切换为单实例桌面管理窗（保留 `--browser` 兼容），延续 [ADR-007](007-quick-input-process-isolation.md) 与 [ADR-016](016-installed-version-retention.md) 的非提权隔离与退出锁清理原则

## 背景

管理中心掌握节点最高级别人工操作权限（模型与搜索凭据、节点组审批、入站执行与远程审批授权、单角色工具权限与硬删除、Harness 工作区写权限及停止节点），而 `AsterhandInputHost.exe`（快捷输入、聊天、日志、通知、截图）持续渲染不可信的模型输出与脚本日志且被严格定义为不持有高敏管理协议与通用授权接口的受限宿主（仅通知宿主保留按 `request_id` 限定的人工审批/提问答复通道）。此外，启动器、托盘、CLI `open` 与开发节点均缺乏每节点唯一的桌面管理窗口激活通道及 Windows 任务栏多实例分组隔离。

## 决策

1. **独立非提权配套二进制与无环静态资源物理隔离**：新增 `cmd/asterhand-management-host`（产物 `AsterhandManagementHost.exe` + schema-1 清单 `management-host.json`），经 `internal/platform/bundleverify` 校验归属/版本/源码摘要并持创建期读锁，以 `userprocess.OrdinaryToken()`（Medium IL）、独立 kill-on-close Job Object、独立匿名管道、独立 WebView2 `UserDataFolder`（`<home>/ui/management/profile`）、独立 `ProfileName` 与 `IsInPrivateModeEnabled=1` 启动。新建零父包依赖的 `internal/inputassets` 承接输入/日志/通知/截图私有资源服务，将 `internal/webviewhost` 清零静态资源依赖，并拆分 `web/sharedassets`、`web/sharedweb`（7 个管理端与侧栏共用模块）、`web/panel`（由 `internal/app/automation_panel_source.go` 直接导入）、根包 `web`（仅管理/浏览器兼容页）与 `internal/quickinput/assets` 五个独立资产包；通过 `internal/archcheck`（含 `forbiddenExact: ["web"]`）在编译期永久隔离 `AsterhandManagementHost.exe` 与 `AsterhandInputHost.exe`，同时禁止管理宿主直接导入 `internal/devnodes`（受保护目录由节点主进程经 `initialize` 消息注入，并在 `commands.pick_script`、`files.pick` 与拖放中统一核查）。
2. **独立类型化管理协议（`internal/managementipc`）与分页/预算治理**：不将管理消息塞入受限 `hostipc`，也不提供通用 `native.fetch` 代理；建立声明式操作白名单、方向校验、单逻辑消息 **2 MiB** 分段通道（单条命令保存与命令编辑器提交完整编码请求上限统一为 **1 MiB** 并共用对象修订与持久化收据；大命令目录、命令运行状态与大 `role_hint` Worker 列表均按字节/批次分页读取，待审队列独立有界读取）以及关闭/停止/审批高优车道，后端在 `internal/app` 复用既有共享领域服务与修订/幂等规则。管理窗不接触 `<home>/web-login.token`、Cookie 或登录页；`<home>/web-login.token` 继续保留供 CLI/MCP 本地认证、安装核验与显式 `--browser` 回退使用。
3. **跨进程单实例激活与任务栏隔离**：新增极薄零业务依赖包 `internal/activation`（Windows 为当前用户 DACL 受限 Named Pipe，Unix 预留 `0600` Domain Socket 骨架），仅接受白名单窗口显示与目标路由意图，由调用方配合 `AllowSetForegroundWindow` 唤醒目标节点唯一管理窗；同时在 Windows 窗口创建期经 `SHGetPropertyStoreForWindow` 写入节点专属 `PKEY_AppUserModel_ID`，确保 `dev-nodes` 多节点并存时任务栏分组独立。
4. **最小化保活、主动关窗销毁与停机强制退场**：最小化保留状态并暂停非必要轮询（收到外部 `live-editors` 请求时无焦点静默唤醒）；用户主动关闭管理窗在通过前端脏草稿确认后直接销毁宿主进程并等待 `BrowserProcessExited` 释放 Profile 句柄，保证闲置零内存与敏感表单零滞留。`App.Close()` 触发的节点停机或安装升级则先停止接受新激活请求、关闭 `editors.Broker` 并强制终止管理宿主与排空 Job Object（不阻塞于用户确认弹窗），保障覆盖安装发布不被文件锁阻塞。
5. **跨平台进程边界**：跨平台接口停留在 `internal/management`（`HostLauncher`）、`internal/managementipc` 与 `internal/activation`；未来 macOS 可由独立原生 Helper App 对接同一管道协议，主节点保持纯 Go 无 CGO 污染。

## 备选与后果

- **备选 1（复用 `AsterhandInputHost.exe --admin-host` 模式）**：虽可省去新增一套构建清单项，但高敏管理代码与不可信渲染宿主共享同一可执行物与资源包，无法在编译期与分发体积上彻底隔离；按长期架构优先原则不采纳。
- **备选 2（关闭管理窗默认隐藏 + 空闲 5–10 分钟销毁）**：热重开更快，但会引入常驻浏览器进程内存、敏感表单残留清理复杂度与已关窗状态下外部草稿接手的语义模糊；首版采用关闭即销毁，后续依据真机实测开关耗时再决定是否增量优化。
- **后果与维护责任**：应用构建、`internal/environment/bundle.go`（`CheckBundle`）、本地缓存（`internal/devtool/appcache.go`、`scripts/dev-nodes.ps1`）、安装脚本及对应测试夹具需同步纳入 `AsterhandManagementHost.exe` 与 `management-host.json`。

## 验证与关联

- [实施计划](../../development/features/desktop-management-center/plan.md) · [验证说明](../../development/features/desktop-management-center/validation.md)
- [安装需求](../requirements.md) · [安装设计](../design.md) · [Web ADR-003](../../web/adr/003-desktop-management-center.md)
- 验证边界：Windows 首期五组验证与本机人工验收已完成；macOS / Linux 宿主与原生安装器按[验证说明](../../development/features/desktop-management-center/validation.md)与[平台矩阵](../../testing/platforms.md)保持未覆盖边界。
