# 安装与环境需求

**INST-42 · 桌面管理中心宿主与单实例激活**　Windows 应用构建与正式/本地安装同包分发独立非提权管理窗口宿主 `AsterhandManagementHost.exe` 与 schema-1 清单 `management-host.json`（零新增运行依赖，经 `bundleverify` 与 `bundle-check` 校验）。节点以普通用户 Medium 令牌、独立 kill-on-close Job Object、独立匿名管道、独立 WebView2 Profile（`<home>/ui/management/profile`）与节点专属任务栏分组（`PKEY_AppUserModel_ID`）按需拉起管理宿主，与 `AsterhandInputHost.exe` 物理隔离；启动器、托盘、CLI `open` 及开发节点脚本经受控本机激活通道唤醒目标节点唯一管理窗（保留 `--browser` 与 `--no-browser` 参数兼容）；关闭管理窗或停止节点时有序等待 WebView2 释放 Profile 文件锁与 Job 排空，确保覆盖升级无句柄阻塞。详见[桌面管理中心计划](../development/features/desktop-management-center/plan.md)与 [ADR-017](adr/017-management-host-process-and-activation.md)。

**INST-REC-02**　非提权截图宿主按需启动同一应用目录内的独立 Windows 录制程序。采集单个显示器内的用户选区，禁止越界录制。排除控制栏，支持 MP4 双路音频混音，按设备的声道布局将多声道声音混为立体声，GIF 保持无声，取消、锁屏和进程退出停止采集。直发限于当前预览的原件，网页不得指定文件路径或替换成片。

**INST-REC-01**　[录屏原型](../development/features/screen-recording/plan.md)使用本机 Windows 开发工具链独立构建。不得改变已安装节点、桌面显示设置、默认音频设备、全局快捷键或发布依赖。采集只在显式运行的测试期间存在。

## 截图宿主

- INST-CAP-01　正式交互节点允许独立检查、启停和修改截图热键。与快捷输入的实际注册互斥，任一冲突不能破坏另一项。开发实例不占系统键。
- INST-CAP-02　[截图宿主](screen-capture.md)按需在当前用户非提权交互桌面取景。支持多屏不同 DPI 和负坐标。随本次取景获取可见顶层窗口层级和物理边界，识别失败仍能手动框选。全局截图收到热键即启动，允许按住部分修饰键并快速按下、松开其余组合键。取景和编辑器准备完成后，在显示前再次授予当前截图宿主前台权限，验证遮罩前台和编辑器键盘焦点。原全屏应用仍在前台或失焦后自动最小化时，启动阶段最多恢复一次，不重新取景。无法取得焦点时撤下遮罩，避免遮住仍接收输入的应用。松开截图组合键或移动鼠标不单独取消恢复。用户通过 Alt+Tab 或点击其他应用切换前台时仍取消截图。退出、锁屏或取景失败及时释放遮罩，恢复被临时隐藏的聊天。没有桌面时明确不可用。
- INST-CAP-03　贴图可独立于聊天存在。节点停止或升级须收回本节点所属窗口、宿主及资源。同版本校验、权限和安装完整性沿用 INST-27。旧设置、聊天、日志和通知不依赖截图宿主就绪。
- INST-CAP-04　首次使用才启动截图宿主。再次截图可复用本节点的隐藏窗口和 WebView2，每次只展示本次操作取得的画面，出现遮罩即可拖动。仅截图宿主启动时关闭系统启动忙碌光标提示。空闲时卸载旧文档、释放底图、不采屏、不抢焦点。锁屏或系统内存紧张时回收空闲编辑器，已有贴图仍按原规则管理。
- INST-CAP-05　[HDR 取景](screen-capture.md#hdr-取景)按显示器自动处理。支持浮点采集的 HDR 屏保留亮部层次，普通 SDR 桌面保持原色。预览、取色、标注、复制、保存、贴图和聊天统一使用同一张 SDR 底图。无新增设置，不导出或保留 HDR 原帧。设备不支持时保留本机普通截图能力。

INST-38：Windows 开发者可在一台机器启动两个或三个独立节点，分别访问 Web 和聊天，单独启停并保留身份与数据。交互式开发节点在启动时预热隐藏聊天窗口，首次选择托盘“打开聊天”即可呼出，不占用全局热键。无界面节点不启动聊天窗口。开发节点仅使用回环监听，不修改正式安装、用户级桌面设置或外部 MCP 注册。真实跨设备联网仍由双机验证。详见[单机多节点开发环境](../development/features/local-node-instances/plan.md)。

## 命令通知宿主

INSTALL-NTF-01：Windows 安装使用同版本、同来源校验的 `AsterhandInputHost.exe --notification-host` 独立非提权进程显示命令通知。快捷键关闭或主 Web 关闭不影响通知；宿主故障不影响已完成脚本的结果。无交互桌面应报告不可用，macOS/Linux 报告未支持。详见[自绘通知决策](adr/010-command-completion-notifications.md)。

自动化要求（已接入公共操作）：INSTALL-AUTO-01 要求 CLI/MCP 与节点同包分发、来源/版本/许可可核对，帮助和版本不要求服务在线；INSTALL-AUTO-02 要求本机当前用户可直接连接，保留升级数据，显式启动/停止复用既有安装定位与生命周期。见[自动化设计](../automation/design.md#版本安装与验证)。

## 持续聊天生命周期

以下要求属于[本机持续聊天](../development/features/local-node-chat/plan.md)，当前源码已接入；安装升级实测状态见功能验证说明。

| ID | 要求 |
|---|---|
| INST-CHAT-01 | 按节点隔离并管理聊天 Gateway 的状态、端口和进程；按需启动、认证访问、有界退出，只清理归属可验证的自有进程；聊天和 UI 故障不终止其他节点服务 |
| INST-CHAT-02 | 升级保留会话目录、原生历史与稳定绑定；配置变化遵守在途保护和就绪失效，历史只读不依赖模型凭据或模型网络；较新数据格式拒绝被旧程序盲写 |

## 已有安装要求

范围：Windows 完整安装与升级，验证方法见 [数据与配置保留](../development/features/task-reliability/validation.md) 和 [安装路径解析](../development/features/installer-path-resolution/plan.md)。关联 C04、C05、C09。

| ID | 要求 |
|---|---|
| INST-01 | Windows 新节点通过版本化 install.ps1 引导，无需手动逐个下载依赖或编译 |
| INST-02 | 检测 OS、架构、环境和已有组件；复用兼容依赖，补齐缺失项 |
| INST-03 | 完整节点默认含 OpenClaw + DeepSeek 配置，不含 coding harness |
| INST-04 | 首次 Web 配置支持节点名、模型凭据、可选设备互联与节点组管理 |
| INST-05 | 重复执行保留节点身份、配置与数据；中断可重试 |
| INST-06 | 发布锁定组件版本、来源和校验信息，安装不追随不受控 latest |
| INST-07 | 诊断区分已安装、待配置、检查失败和真正就绪 |
| INST-08 | 提供明确启动入口和可选登录后启动；系统修改说明范围 |
| INST-09 | 预留 Linux/macOS 平台构建与安装接口；当前正式发布目标只启用 Windows x64 |
| INST-10 | 节点运行环境与业务项目构建环境分开，不演变成通用包管理器 |
| INST-11 | 依赖版本由单一清单驱动构建、诊断和安装；更新先准备隔离候选，不原地修改运行中的 bundle |
| INST-12 | 升级验证包含锁文件、契约、真实模型与安装/数据保留回归；缺少任一项不得把升级标为通过 |
| INST-13 | 包描述明确组件、默认选择和全部运行时验证目标；公共准备/安装检查不写死模型或 agent 提供者，未知目标和未声明直接依赖拒绝 |
| INST-14 | Windows 安装参数中的相对路径以 PowerShell 当前 FileSystem 位置为基准；不受 .NET 进程工作目录影响，自动清单位于指定本地包旁 |
| INST-15 | 复制一行 PowerShell 命令即可下载并执行 install.ps1，支持默认稳定版及显式版本/标签，下载失败时停止；安装所需 Microsoft VC++ x64 运行库，激活前加载声明的原生模块检查系统依赖；Tailscale 为可选跨设备组件，默认跳过，仅在显式传入 `-InstallTailscale` 时校验并安装（`-SkipTailscale` 保留兼容并与 `-InstallTailscale` 互斥）；默认安装结束后退出，登录、凭据与入组独立进行 |
| INST-16 | 统一发布命令自动准备锁定工具链、运行依赖、平台包、安装器、清单、许可证及校验文件，并上传至明确指定的 GitHub 仓库 |
| INST-17 | 先上传草稿并校验附件，再显式发布；失败保持草稿，重试拒绝覆盖不同内容和已公开版本 |
| INST-18 | 平台扩展通过声明式目标与独立 builder/installer 接口接入；未实现和未经原生验证的平台不得列为可安装发布目标 |
| INST-19 | 仓库维护固定安装入口，默认安装 GitHub Latest 稳定 Release，支持显式版本或标签；一次解析后锁定全部下载目标，本地包不查询 Latest，无稳定版时明确失败 |
| INST-20 | 提供带应用图标的 Windows 原生启动器，双击后无控制台闪现，确认节点健康并默认经本机激活通道唤醒单实例桌面管理窗口（显式 `--browser` 时打开本机兼容 Web）；重复及并发启动复用同数据目录节点 |
| INST-21 | 安装可选择创建或跳过当前用户桌面快捷方式，升级默认保留已有选择；支持桌面重定向、Unicode 与含空格路径，快捷方式使用稳定入口 |
| INST-22 | Windows 交互会话中节点运行时提供托盘，与桌面图标选择无关；支持唤醒单实例桌面管理窗口、打开日志目录、状态和退出，Explorer 重建及 DPI 变化后恢复图标 |
| INST-23 | 启动失败提供具体错误与日志入口；健康超时和已有实例尚未就绪时不启动额外节点。关闭管理窗口、浏览器与锁屏不退出节点；注销与关机执行收尾 |
| INST-24 | 应用与托盘使用统一原创标识及透明多尺寸 ICO；登录后启动与桌面图标独立选择，登录自动启动不自动弹出管理窗口或浏览器，安装默认不启动节点 |
| INST-25 | Windows 双击本地安装默认使用当前源码的应用目录候选及已验证固定运行时，源码变化或应用产物损坏时重新构建；Full 模式保留完整包验收。两者共享正式安装器的归属、停止与激活流程；覆盖默认保留原数据目录、身份、配置、凭据和实际桌面图标状态 |
| INST-26 | 正式安装器支持显式安全停止目标节点及安装后启动；包和依赖检查通过后才停止，核对进程与节点归属并等待正常退出，失败或未知状态终止激活；启动复用标准启动器 |
| INST-27 | Windows 快捷输入使用可诊断的 WebView2 Runtime 和同版本独立非提权 UI 宿主，兼容标准用户与管理员节点；构建固定宿主依赖和许可证，安装校验配套程序并补齐缺失 Runtime，失败不停止旧节点；桌面设置和 profile 随本机数据目录保留，宿主或 Runtime 不可用只降级输入面板 |

INST-28：聊天宿主窗口显示时提供应用图标的系统入口，Windows 为任务栏按钮。失焦保留，点击激活已有窗口，最小化可恢复，显式隐藏移除运行入口。快捷输入和聊天在呼出、激活与隐藏时均不应闪现系统粗边框。全局快捷键仅在聊天窗口处于前台时隐藏，失焦、被遮挡、隐藏或最小化时在当前活动窗口所在屏幕恢复并激活同一窗口。快捷键呼出后若聊天已取得前台却仍被普通窗口遮挡，宿主应当场恢复显示顺序，保留其他窗口的置顶行为和用户后续的焦点切换。节点托盘与聊天窗口独立，后台回复不抢焦点。跨平台通过原生宿主适配。

INST-29：后台可见或最小化的聊天窗口在确认回复完成时持续任务栏高亮闪烁，激活或显式隐藏后停止；前台完成、失败、取消、未知状态和旧历史不触发。服务独立观察完成，前端暂停不影响提醒；提醒不抢焦点、不自动恢复窗口。详见[完成提醒计划](../development/features/chat-completion-attention/plan.md)。

INST-30：本地应用缓存按完整实际输入内容识别，包括内嵌提示词、未提交和新增文件；构建和激活前变化须拒绝，安装后核对运行节点源码摘要。运行时按清单、锁和准备逻辑隔离复用，换代不原地修改；修复绕过旧准备目录，安装身份绑定运行时 generation。发布或清理安装候选目录时，必须保全各版本共用的运行时文件，即使候选文件正被其他进程占用。

INST-31：本地安装长步骤提供持续可见的阶段、耗时、缓存原因与失败信息，重定向日志仍可观察。应用缓存目录改名遇到短暂占用时自动有限重试，持续占用则报告原始错误。依赖热命中不复制运行时、不压缩或解压 ZIP；源码校验与基本运行检查保留。详见[快速本地安装计划](../development/features/fast-local-install/plan.md)。

INST-32：正式安装的 Windows 节点支持在运行期查询、创建或移除当前用户桌面快捷方式，以实际快捷方式归属为唯一事实源；同名外部文件拒绝覆盖和删除，未安装运行态明确不可用，后续升级自动保留运行期变更结果。详见[运行期桌面图标计划](../development/features/runtime-desktop-shortcut/plan.md)。

INST-35：正式安装的 Windows 节点支持在运行期查询、开启或关闭当前用户登录后自动启动（启动 `AsterhandLauncher.exe --no-browser`，不自动打开管理窗或浏览器），以当前用户 Startup 目录归属快捷方式与系统启用覆盖（`StartupApproved\StartupFolder`）实际状态为唯一事实源（不向 `desktop-settings.json` 缓存开关并在冲突或被系统禁用时明确反馈、支持一键恢复）；同名外部文件拒绝覆盖与删除，未安装运行态明确不可用。`install.ps1` 保持新装默认关闭且不增加交互询问，升级默认保留已有启动项及系统禁用覆盖，仅在显式传入 `-LoginAtStartup` 并写出归属快捷方式后清理禁用覆盖。跨平台采用 `AutoStartBackend` 平台抽象接口，非 Windows 节点当前返回不支持并预留 macOS / Linux 拓展实现；详见[运行期开机自动启动计划](../development/features/runtime-login-autostart/plan.md)与 [ADR-011](adr/011-runtime-login-autostart.md)。

INST-36：本地源码安装入口（`install-local`）使用独立于 Git 工作树、遵循操作系统用户缓存约定的共享本地构建缓存目录（Windows 默认 `%LOCALAPPDATA%\Asterhand\Cache\local-build`，预留 macOS `~/Library/Caches/Asterhand/local-build` 与 Linux `${XDG_CACHE_HOME:-~/.cache}/asterhand/local-build`，支持 `-CacheDir` 参数与 `ASTERHAND_LOCAL_CACHE_DIR` 环境变量覆盖），使任意磁盘位置的多个 Git worktree 共享锁定 Go 工具链、Go 编译/模块缓存、依赖准备缓存及按内容寻址的多版本应用缓存（按 LRU 有限保留），并通过缓存级互斥锁阻止并行踩踏。旧仓库 `out/local-install` 与 `out/cache` 仅在使用默认共享缓存且缺少对应项时按需校验并复制导入，不移动或删除旧 `out/` 目录。参与运行时键计算的清单与脚本必须保持 LF 换行，检测到 CRLF 时明确拒绝并提示规范化，防止跨 worktree 分裂运行时缓存。详见[跨 Worktree 共享本地构建缓存计划](../development/features/shared-local-build-cache/plan.md)。

INST-37：`scripts/install-local.ps1` 支持 `-LaunchMode`（`Auto` 默认 / `Direct` / `Detached`）与 `-NoBrowser`（别名 `-NoWindow`）参数；当当前开发脚本自身运行于任意 Windows Job Object（含单层或嵌套 Job，因最内层标志无法保证脱离外层 `KILL_ON_JOB_CLOSE`）中且存在交互式 Explorer Desktop Shell 时，自动经由 `IShellWindows` → `SWC_DESKTOP` → `IShellDispatch2.ShellExecute` 仅启动目标安装目录内已校验的非重解析点 `AsterhandLauncher.exe`（仅允许 `--quiet` 或 `--quiet --no-browser`），使节点脱离外部短命 Job 并在安装脚本退出后持续存活，同时继续在 `.local-install.lock` 内完成 `/api/info` 源码摘要核对。仅在 `Auto` 自动选择脱离、可确认是当前 Explorer 直接启动的系统 CMD → PowerShell 入口且可见作业未启用关闭时终止时，允许节点与安装窗口共享作业。Codex 等其他来源或显式 `Detached` 下，查到节点仍在校验工具当前 Job 时必须失败。无法读取作业成员列表时仅在摘要通过后告警，详见[桌面作业识别](../development/features/local-install-desktop-job/plan.md)。正式 `install.ps1` 及非 Job 宿主下的默认直接启动路径保持不变；无可用桌面 Shell 时，`Auto` 明确告警回退 `Direct`，显式 `Detached` 明确报错拒绝。详见[Harness Worktree 与脱离启动计划](../development/features/harness-worktree-and-detached-local-install/plan.md)。

INST-39：`packaging/configure-firewall.ps1` 在保持仅开放 TCP `17433`、当前版本 `asterhand.exe` 与 Tailnet 地址范围（`100.64.0.0/10`、`fd7a:115c:a1e0::/48`）及交互式默认确认的前提下，支持免提权幂等合规检查（`-Check`）与免额外 stdin 询问的提权执行（`-NoPrompt`），仅自动管理/替换安装器自有的本地放行规则 `Asterhand-Tailnet-TCP-17433`（不删除或改写任何非安装器规则）；对指向当前 `asterhand.exe` 且同时匹配协议（TCP/`Any`）、本地端口（含 `17433`）、远端端口（可覆盖临时端口）与本地/远端 Tailnet 网段重叠的启用中非安装器入站 `Block` 规则，只报告详细冲突与人工排查建议并返回退出码 `2`（放行规则已有效时跳过 UAC，不误报或触碰 UDP、其他端口、非 Tailnet 网段、旧版本或外部程序规则），在提权子进程中保留 `-ExecutionPolicy Bypass` 与退出码/落盘复核。本地源码安装入口 `scripts/install-local.ps1` 新增 `-Firewall`（`Auto` 默认 / `Apply` / `Skip`）：在默认 `Auto` 且未传 `-SkipTailscale`、本机已安装 Tailscale 时，在版本激活完成之后、启动新节点之前自动同步防火墙规则（防止新路径监听前触发 Windows 安全警报），提权取消、非交互不可提权或存在非安装器冲突 `Block` 规则时给出明确告警并继续启动；`-Firewall Apply` 要求自有放行规则同步成功且无未解除的外部冲突否则报错；`-Firewall Skip`、传入 `-SkipTailscale` 或未安装 Tailscale 时跳过。正式发布安装器 `install.ps1` 保持不自动改写防火墙的既有边界。详见[本地安装自动同步 Tailscale 防火墙规则计划](../development/features/local-install-tailscale-firewall/plan.md)。

INST-40：Windows 正式安装和本地 Fast、Full 安装成功后自动清理历史应用版本。按安装目录创建时间保留最近三个版本，另保留当前安装与所有在用版本。归属或占用不确定时保留，清理不停止进程、不影响安装结果，不删除共享运行时、缓存或用户数据。

必须通过 [V01 干净环境安装](../testing/acceptance.md)；在开发机直接运行不替代安装验收。

提供 Windows x64 自带运行时的完整包、本地包/固定 Release 安装、摘要校验、独立数据目录、可选登录后启动、可选 Tailscale（`-InstallTailscale`）与 doctor/repair。Linux 基础入口仍为实验交叉编译产物；干净设备安装按人工验收规程独立验证。

## 本机工具升级

INST-TOOLS-01：新节点及未设置过工具权限的旧节点默认开启本批受限工具；已有明确关闭保持，不迁移或清空已有会话工作区。固定依赖仍按清单校验；文件桥和可信插件随程序交付，不额外安装系统 sandbox。INST-TOOLS-02：数据保留覆盖会话、记忆、文件版本及未知操作；隔离安装验证与真实节点用户验收分别记录。

## 稳定 MCP 与 CLI 转发入口

**INST-41 · 桌面协作面板**　正式包和本地 Fast、Full 安装均随节点提供[Codex 面板资源](../development/features/codex-desktop-antigravity/plan.md)与[Antigravity 面板资源](../development/features/antigravity-desktop-codex/plan.md)。复用 Codex 与 Antigravity（`~/.gemini/config/mcp_config.json`）既有的用户级受管 MCP 入口（`asterhand-mcp.exe --caller <harness>`），手动入口可在不同项目中发现，无需额外安装插件目录、添加市场或另配服务。新装和此前未设置过的节点默认关闭，升级保留用户选择。各宿主面板开关独立于调用权限，关闭时停止对应面板访问，保留普通协作和已接纳的任务。开发节点不提供此开关。 本地 Fast 的 Codex 面板在兼容引导生效后支持保存业务前端并重开一次加载；更新引导与桥需重建部署。

INST-33：正式安装的 Windows 节点在安装根目录随 `AsterhandLauncher.exe` 同级提供无版本号的稳定 MCP 转发入口（`asterhand-mcp.exe`），启动时复用安装记录校验读取同目录 `installation.json` 的 `Executable` 与 `Data`，在未显式指定 `--home` 时自动向当前活动版本 `asterhand.exe mcp` 透传 `--home <Installation.Data>`、stdio 与参数；覆盖升级与自定义数据目录安装均保持外部 Coding Harness 中已托管的 MCP 配置连接正确节点实例且无需反复改写外部工具配置。详见[多 Coding Harness 中介计划](../development/features/multi-harness-broker/plan.md)。

INST-34：正式安装的 Windows 节点在安装根目录与 `asterhand-mcp.exe` 同级提供无版本号的稳定 CLI 转发入口（`asterhand-cli.exe`），同样复用安装记录校验同目录 `installation.json`，仅转发安全 CLI 子命令（`wait`、`automation`、`status`、`version`）并在未显式传入 `--home` 时自动注入 `--home <Installation.Data>`；拒绝转发 `start`/`setup`/`repair`/`mcp` 等守护进程启动或协议子命令，且不修改用户系统 `PATH`（调用方通过 `capabilities.cli_path` 与 MCP 指令发现路径）。详见[多 Harness 协作长程等待与精简回传优化计划](../development/features/harness-collab-usability/plan.md)。
