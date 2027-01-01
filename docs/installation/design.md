# 安装与环境设计

[本地录屏](../development/features/screen-recording/plan.md)复用截图宿主负责取景与窗口，选区和选项经严格校验交给同版本原生进程。按活动录制时间生成视频与重采样后的音频，写入会话私有暂存文件，结束后由用户选择另存、复制或确认发送原件。应用构建和分发包含录制程序与独立媒体解码程序，保留 Go 主程序关闭 CGO 的构建方式。

[媒体解码进程](../development/features/architecture-refactoring-wave6/plan.md)以同版本独立二进制 `AsterhandMediaDecoder.exe` 与 schema-1 清单 `media-decoder.json` 随应用构建及分发（放在节点可执行文件同目录，保持 `CGO_ENABLED=0`），与 `AsterhandInputHost.exe` / `input-host.json` 及 `AsterhandRecorder.exe` / `recorder.json` 一并经平台层 `internal/platform/bundleverify` 执行真实路径同目录归属校验、版本/源码摘要核对与创建期防替换读锁守卫，并纳入 `bundle-check` 与本地安装候选清单；父进程 `internal/chatmedia` 每次按需在 1 GiB 进程内存上限的独立 Windows Job Object 内拉起该子进程执行 DDS/OpenEXR/Radiance HDR/TGA 解码，节点主程序零编译依赖专业纹理第三方库。

[录屏宿主设计](screen-recording.md)定义 WGC、D3D11、Media Foundation 及独立 GIF 编码的分工、磁盘空间保护、私有预览和复制文件寿命。详见[独立录制进程决策](adr/015-local-screen-recorder.md)。DXGI 对照实验和 FFmpeg 验证工具不进入安装包。

[截图宿主](screen-capture.md)沿用同版本的非提权输入宿主，增加独立运行模式。节点协调请求和热键，与宿主之间只传控制消息和明确选定的图片。原始桌面帧仅供截图宿主和本次编辑页面使用。窗口与 WebView2 控制器按节点复用，每轮结束后卸载编辑文档。截图偏好独立保存，窗口隐藏与恢复绑定同一次请求。见[宿主隔离决策](adr/012-interactive-screen-capture.md)和[复用决策](adr/013-capture-editor-reuse.md)。

[HDR 取景](screen-capture.md#hdr-取景)在宿主内完成。每块屏按自身的颜色模式和系统参考白转为 8 位 SDR，再拼成有符号桌面坐标下的底图。网页、剪贴板和聊天不接触浮点桌面纹理。

## 单机多节点开发环境

交互式开发节点在托盘挂接时异步创建各自的隐藏输入宿主。预热只同步主题和语言，不注册全局热键、不显示窗口。预热与托盘打开在同一控制器内串行，打开时复用已就绪的宿主，启动失败时允许再次尝试。若点击时宿主仍在准备，继续检查前台窗口和用户后续输入，避免在用户切换任务后抢焦点。无界面启动跳过托盘挂接。

[开发脚本](../../scripts/dev-nodes.ps1)直接从当前源码构建进程，使用忽略目录 `out/dev-nodes/<组>/`。组清单 `nodes.json` 只含 `schema`、`count`、`base_port`。实例依次占用从基准端口开始的连续两端口（Web、peer），只绑定 `127.0.0.1`。进程通过显式开发入口加载清单，固定 `<实例>/home`、监听地址和公布地址。候选列表只含同组的其他实例，入组仍经正式协议，节点身份由各自证书确定。切勿复制正式数据目录来初始化实例。

状态与停止操作先核实本组、实例运行记录、进程和健康响应。停止走节点正常退出流程，保留配置和聊天历史。不同端口共享同一浏览器域名，开发实例按节点区分 Cookie 名称。开发启动跳过全局热键、用户级 MCP 配置、桌面图标和开机注册，交互模式通过带节点名称的托盘菜单打开快捷输入。独立配置用于功能测试，同一 Windows 用户下不提供操作系统权限隔离。详见[功能计划](../development/features/local-node-instances/plan.md)。

## 命令完成通知进程

同一桌面宿主可执行物通过 `--notification-host` 提供专用进程，沿用受限管道、普通用户令牌、独立 Job 和版本/来源校验。三个可复用卡片 HWND 使用独立于聊天/日志的 WebView2 profile；共享同一 profile 的浏览器进程，全部控制器关闭后才等待浏览器退出。没有新运行时依赖。主进程的公共通知服务保留队列和剩余可读时间；宿主只回传通知编号，无法发送命令或任意 URL。进程退出确认前不启动替代宿主，失败重试退避且有次数上限。具体取舍见[自绘通知决策](adr/010-command-completion-notifications.md)和[完成通知设计](../web/completion-notifications.md)。

## CLI/MCP 分发

### 桌面协作面板（Codex Desktop 与 Antigravity App）

[INST-41](requirements.md) 的面板随节点内嵌交付。[同源打包器](../../web/panel/panel_bundle.go)也支持本地 Fast 从工作树实时读取。原有 `asterhand-mcp.exe --caller <harness>` 启动的 MCP 进程按需向当前节点请求页面（支持 `codex` 资源 `ui://asterhand/codex/panel-v1.html` 与 `antigravity` 资源 `ui://asterhand/antigravity/panel-v1.html`，复用 `~/.gemini/config/mcp_config.json` 既有受管注册）。侧栏菜单可能先在没有项目上下文的连接上查询工具，因此保留用户级的受管注册，手动入口不依赖项目配置或首次派发。安装、升级与卸载无需维护独立的插件目录或市场项。安装包不包含第三方 Harness，调用受管协作者仍需本机已安装、已登录的官方 CLI。

[Codex 引导页](../development/features/codex-panel-bridge-reload/plan.md)、桥和精简词表随应用构建，首次升级若宿主仍运行无引导的旧页面，需再开一次或重载 MCP。兼容引导生效后，Fast 仅从所选目录打包业务布局、样式、模块和业务词表，关闭页签再打开一次即可加载最新内容。Full 和 Release 始终使用内嵌资源。

宿主是否开放面板开关与原生审批表单由 `internal/harnesses.Capabilities.SupportsDesktopPanel` 与 `SupportsDesktopPanelReview` 内部能力声明驱动（不进入公共 `harnesses_list/get` Schema，当前由 Codex 与 Antigravity 启用面板、仅 Codex 启用表单审批）。Web「设置 → 编程智能体」仅对服务端下发布尔 `desktop_panel_enabled` 的宿主展示显示偏好开关（并按 `desktop_panel_review_supported` 区分提示文案）写入节点 `harnesses.json`。仅当宿主同时获准调用其他编程智能体，受管连接才可使用面板。修改显示偏好不签发调用权限、不触发 MCP 注册，也不改变现有任务。开发节点只保留本地 Worker 配置。

节点启动时只认已校验安装记录中非空 `local_build_sha256` 且无包摘要的 Fast 安装。正式 Release、Full 与未安装进程忽略残留来源。Fast 每次读取数据目录中的 `dev-panel-source.json`（最多 4 KiB，UTF-8 可带 BOM，单个对象）。节点与来源脚本都按大小写精确匹配 `schema` 和 `web_dir`，要求前者为整数 1，后者为普通文件系统目录的绝对路径。缺失使用内嵌页，损坏或工作树已删时去重告警并回退，目录有效但打包失败时显示诊断页。

[应用构建](../../scripts/build-application.ps1)在编译发布用二进制前运行 `TestDesktopPanelHTML`，提前拦截模板占位符和静态模块打包错误，避免 MCP 启动时加载损坏的内嵌页。

[本地安装入口](../../scripts/README.md#本地一键安装)持锁按显式数据目录、既有记录、用户默认目录依次定位。激活前失败保留原绑定。Fast 覆盖已初始化且有来源的节点，在激活后、防火墙同步与启动前按新安装记录绑定或清除。此时若首次源码核验或来源同步失败，安装入口会尝试清除旧绑定并报告原始错误。其余路径在启动及源码核验后同步，保护首启空目录。Fast 默认信任当前工作树的前端代码，它可调用既有面板工具，线程归属、权限和人工审批仍由节点校验。`-NoLivePanel` 和 Full 清除来源。

首次启用或升级后，旧对话可能仍使用原有连接。此时可新建本地对话、刷新 MCP 连接或重启宿主桌面应用，节点不主动退出用户进程。关闭面板功能后由服务端拒绝后续面板访问。验收覆盖新装、旧配置升级、开关与发起权限分开设置、旧视图失效，以及关闭面板后普通调用和已接纳任务仍可用。见[协作面板决策](../automation/adr/007-desktop-harness-panels.md)、[架构重构计划](../development/features/desktop-panel-architecture-refactor/plan.md)与[Antigravity App 接入计划](../development/features/antigravity-desktop-codex/plan.md)。

### 命令行入口

日常 CLI 和 MCP stdio 适配随节点应用同版本分发，共用本机客户端；不打包另一份可写数据库或执行服务。新依赖按清单锁定并保留许可证；普通/快速安装的验证覆盖实际入口、协议版本、旧数据保留和当前用户的本机连接。CLI/MCP 使用当前 Windows 用户的节点登录文件连接受保护的本机通道，无须在 Asterhand 中单独启用自动化访问或登记 agent。节点离线的普通查询明确失败，显式启动复用启动器、显式停止复用统一收尾，见[自动化设计](../automation/design.md)。

## 托管命令与独立日志宿主

日志宿主随节点收回；关闭查看窗口仅隐藏，最多保留四个隐藏窗口。首次打开使用原生加载占位，UI 初始化和旧窗口清理不阻塞宿主通信；页面失败可显式重建。每次重建的 UI profile 按窗口代次隔离，确认关闭后尽力清理，未确认释放的数据保留以供诊断；它不属于命令运行结果或用户注册。窗口缓存和宿主连接退休仍受资源与退出预算限制，见[日志窗口 ADR](../executors/adr/004-log-window-reuse-and-initialization.md)。

[托管命令计划](../development/features/managed-local-commands/plan.md)采用节点主进程持有平台执行对象、计时及最近日志，独立非提权日志 UI 宿主持有查看窗口；Windows 执行对象内部使用 Job，脚本、日志宿主和快捷输入宿主各自拥有生命周期，关闭查看窗口不结束脚本。

正常退出、在线安装停止和升级须统一关闭命令准入，强制结束受管进程树，等待日志/终态保存后释放存储；已知超时或中断原因保持原值，退出导致的停止记中断。既有忙时退出检查纳入托管执行，拒绝退出不应部分关闭服务。所有本地命令实例均遵循同一退出规则。异常退出通过平台监督/回收能力与下次启动恢复核对，Windows 使用 kill-on-close Job；其他平台须验证自身等价保证后启用，不自动续跑，也不按进程名清理未知进程。

Windows 日志宿主复用已校验的 AsterhandInputHost.exe，以独立 --log-host 进程启动；它与快捷输入宿主分别拥有 Job 和 IPC，新增页面通过同一产物嵌入。原有 input-host.json 继续覆盖整个可执行物的版本、源码摘要和完整性，因此无需新增安装组件。日志宿主及静态资源进入常规和快速应用构建、包完整性/版本/源码摘要检查、安装布局与许可分发；Windows 复用已有 WebView2 Runtime，不新增外部常驻执行依赖。宿主、运行依赖和安装布局按平台目标描述，公共校验不写死 .exe 或某个渲染引擎；macOS/Linux 的应用包、权限和依赖在对应平台交付中选择及验证，当前发布目标保持禁用。升级保留注册和最近日志，UI profile 与命令运行数据分离；损坏或不匹配的日志宿主只降级查看功能，不终止运行中的脚本。具体数据、停止次序和恢复规则见[托管命令设计](../executors/managed-local-commands.md)。

## 聊天运行时

[本机持续聊天](../development/features/local-node-chat/plan.md)使用受管 OpenClaw Gateway，相关源代码随常规构建内嵌，无新增安装组件。完整会话、配置和收尾契约以[持续会话设计](../assistant/conversations.md)为准；本节定义安装与进程归属。

会话目录与 Gateway state/workspace 放在节点数据目录的独立受保护位置，不复用个人 OpenClaw home、模型诊断目录 或 WebView2 profile。端口按实例分配并验证身份与认证；已有未知 Gateway 不自动接管。多个数据目录的进程、凭据、端口和历史互相隔离，首版仍不提供多节点安装管理。

Gateway 按首次历史访问或发送需求启动，节点生命周期内复用；模型只读历史与生成就绪分别检查。启动失败只降级聊天，保留原生草稿、设置与本地命令服务。正常退出停止聊天准入、请求停止在途轮次、有界核对，再清理自有 Gateway；强制退出后的状态在下次启动核对。只结束身份和创建关系可验证的进程，不按进程名全机清理。托盘忙时确认覆盖聊天轮次。

升级保留原生历史、会话目录和绑定，依赖升级先验证历史格式、持久收据、权限与取消。未知较新 schema 拒绝写入；不通过回退安装删除新数据。凭据继续由节点后端保护，具体 busy、就绪失效和旧绑定访问规则由会话设计统一定义。源码接入与实际安装验收分别记录，验证入口见[聊天验证](../development/features/local-node-chat/validation.md)。

## 快捷输入宿主

按节点在数据目录的 quick-input-layout.json 保存共享宽度、小窗基础高度、聊天高度（均为 DIP）与分栏比例。缺省宽度 680，聊天高度 760，小窗取内容高度和基础高度的较大值。仅拖动结束或复位时保存，屏幕工作区裁切不改写偏好。全局快捷键和任务栏恢复都保留原视图。

管理窗「打开聊天」和托盘的快捷输入入口请求 `OpenQuickInput`。若展开的聊天窗已隐藏、最小化或在后台，[输入宿主](../../internal/inputhost/surface_windows.go)先让页面切换草稿并测量紧凑高度，收到本次 `input_ready` 后再定位和激活。可见的后台页面无需唤醒。对最小化窗口，宿主用 `SetWindowPlacement` 一次还原到目标工作区内的紧凑矩形，避免旧的大窗先闪现。

快捷输入和聊天保留 `WS_THICKFRAME` 以支持四边和四角缩放，WebView2 铺满客户区。非最小化时，[窗口消息处理](../../internal/inputhost/surface_windows.go)把 [WM_NCACTIVATE](https://learn.microsoft.com/en-us/windows/win32/winmsg/wm-ncactivate) 的 `lParam` 设为 `-1` 再交给系统，保留激活行为，避免 WebView2 首帧到达前绘制默认缩放边框。最小化时原样交给系统。主题细边和圆角仍由原来的窗口样式控制。

[显式隐藏](../../internal/webviewhost/surface_window_windows.go)先记录前台窗口并用 `SW_HIDE` 隐藏整个宿主，再通知页面不可见并按策略挂起 WebView2。单独关闭 [WebView2 可见性](https://learn.microsoft.com/en-us/microsoft-edge/webview2/reference/win32/icorewebview2controller#get_isvisible)会使内容透明，若此时宿主仍在桌面上，系统可能单独显示一帧窗口外框。已隐藏的页面因草稿快照等操作恢复运行后，仍可再次挂起。最小化保留任务栏入口，继续单独处理页面可见性。

Windows 快捷输入使用同版本的独立 GUI 宿主 AsterhandInputHost.exe（入口 `cmd/asterhand-input-host` 直接调用 `internal/inputhost.Run`，零父级业务包编译依赖，按模式分别承载 `inputhost`、`capture`、`recording`、`logwindow`、`noticehost` 并共用 `internal/webviewhost` 的 Win32 STA + WebView2 `SurfaceRole` 内核、`internal/buildinfo` 版本摘要与 `internal/quickinput/assets` 内嵌资源，独立脚本文件选择器归 `internal/filepicker`）；主进程 `internal/quickinput` 控制器持有原生草稿、本地配置事务、录制租约与恢复策略，热键注册归托盘 OS 线程。UI 宿主在非提权 Medium 权限下运行 STA 与 WebView2，使用有界匿名管道交换定型消息（两阶段按 `Kind` 声明式校验的 `internal/quickinput/hostipc`，通知线缆经 `internal/notifications/wire` 独立承载）；管理员节点通过受限令牌启动，标准用户使用自身非提权身份。创建进程时纳入自有 Job，父进程退出清理所属进程树。宿主保持 CGO_ENABLED=0，使用固定 Go WebView2 loader/COM bridge 与经官方 SDK 校验的窄接口，go.mod/go.sum 锁定版本与摘要，构建保留 MIT/ISC 许可证。Evergreen Runtime 检测实际版本和最低 API 能力，安装材料固定来源/版本/摘要；补齐失败保留在线节点，运行中更新不重启任务节点。取舍见[隔离 ADR](adr/007-quick-input-process-isolation.md)，依赖与分发边界见[宿主依赖说明](../../packaging/webview2.md)。

快捷输入宿主的激活诊断用宿主会话和请求编号关联主进程的前台授权与 UI 线程的窗口采样。宿主通过既有 IPC 回传有界观测，主进程写入标准错误，安装节点的启动器将其追加到数据目录的 `error.log`。采样包括前台句柄、激活结果、可见性、最小化、置顶位及窗口中心命中的根窗口。诊断仅含窗口元数据和时间，不采集窗口标题、按键内容或聊天文本。缓冲不足时可丢弃诊断，窗口继续按原有路径处理。使用方法见[快捷输入故障排查](quickstart.md#快捷输入窗口出现在其他应用后面)。

快捷键呼出时，`SetForegroundWindow` 成功返回后，UI 线程立即检查窗口顺序。若聊天可见、未最小化且仍是前台，中心却命中另一个普通窗口，则在确认前台未变化后调用一次 `SetWindowPos(HWND_TOP)`。置顶窗口、有所有者的弹窗、工具窗口及不激活的浮层均跳过。使用 `SWP_NOACTIVATE | SWP_NOMOVE | SWP_NOSIZE | SWP_NOOWNERZORDER` 保留焦点、位置、大小和所有者顺序。调整后立即复查，保留前后两次采样。此操作不依赖诊断回传，不使用永久置顶或延迟重试。失焦事件和一秒后的诊断采样均不调整层级。

快捷键、主题与可选语言偏好（`locale`，默认 `"auto"`，旧文件缺省兼容为 `"auto"`）保存在节点数据目录的独立 desktop-settings.json，profile 为同目录的专用受保护子目录；程序升级不复制真实 Edge profile，不卸载共享 Runtime。快捷输入宿主在 `init` 与运行期 `locale` IPC 消息中接收节点有效语言并同步原生窗口标题，隐藏挂起期间只保留最新语言状态并在恢复时推送。本地命令文件选择子进程（`pick-local-script`）由父进程通过 `--locale` 传入白名单有效语言，受限子进程无需读取节点私有数据目录；桌面启动器 `AsterhandLauncher.exe` 基于 `installation.json` 数据目录只读尝试解析 `desktop-settings.json` 的 `locale`，缺失、读取受限或 `"auto"` 时直接探测系统 UI 语言并回退 `en-US`。安装与工程维护脚本（`install.ps1`、`install.sh`、`install-local.cmd`、`packaging/*.ps1`、`scripts/*.ps1`）保持单语实现，不纳入运行期多语言词表。普通用户和管理员交互会话使用相同 UI 进程架构，失败时不回退到提权 WebView2。SYSTEM、非交互环境、宿主完整性/版本错误和依赖失败报告具体降级状态，现有 Web、托盘和任务继续。托盘依据实际注册和 UI 就绪状态显示快捷键。草稿不落盘，UI 中断恢复主进程最后接受文本，主进程退出清空。

范围：Windows 安装、启动、诊断与构建；使用 schema 2 包描述。验证方法见 [安装路径](../development/features/installer-path-resolution/plan.md) 与 [公共包契约](../development/features/provider-neutral-flows/validation.md)。

## 聊天窗口的系统入口

回复完成提醒由会话服务的完成转换回调经应用装配层发往当前输入宿主，仅父进程可发送无载荷的 `reply_completed` 命令。宿主 UI 线程为后台可见窗口（含最小化）调用 `FlashWindowEx(FLASHW_TRAY | FLASHW_TIMERNOFG)`；Windows 控制任务栏动画，前台激活、显式隐藏与销毁时停止。既不激活窗口，也不为提醒恢复 WebView；隐藏或重建期间不缓存重放提醒。宿主向父进程发送该命令会被协议拒绝，网页桥不增加此能力。

聊天 UI 宿主拥有唯一的非置顶顶层应用窗口，失焦保持显示。Windows 显示窗口时提供任务栏按钮和 Asterhand 应用图标，隐藏时移除运行按钮，最小化保留并可从任务栏恢复。全局快捷键由 UI 线程同时检查 `IsWindowVisible` 与 `GetForegroundWindow`，仅在聊天窗口可见且处于前台时隐藏；失焦、被遮挡、隐藏或最小化时复用显示/恢复和激活，并记住本次呼回前的窗口以供随后隐藏时恢复焦点。呼回位置使用当前活动窗口所在屏幕的已记忆位置或默认位置；双屏下聊天仍在另一屏可见时，也先迁移后激活。图片预览中的 Esc 由页面处理，宿主不接收隐藏请求。普通输入时按 Esc 只隐藏聊天。Alt+F4 和任务栏关闭始终隐藏整个窗口，不退出节点。系统激活与快捷键 toggle 分开，后台回复完成不抢焦点。窗口图标和所有原生资源随宿主释放；节点托盘保持原有独立生命周期。

启动期间的待发消息由节点主进程 RAM 托管，聊天宿主重建不丢队列。托盘或 Web 停止节点时，存在待发消息、原生创建或在途聊天均触发退出确认，明确告知尚未发送内容将丢弃；实际退出后不自动续发，已派发轮次按原身份核对。模型配置变更与排队准入使用同一节点锁，防止已收下的消息中途改变执行配置。详见[聊天操作队列](../development/features/chat-operation-queue/plan.md)。

标题拖动交给原生移动机制，前端只声明区域；Windows WebView2 启用非客户区拖动，交互控件明确排除。位置记录仅在 UI 进程内按显示器保留，未手动拖动前，同一显示器的首次显示、展开/收起、自动高度变化与快捷键显隐共用按初始收起高度计算的固定默认锚点（仅受当前工作区裁切），避免在切换模式与显隐时上下跳动；手动拖动结束后才更新该显示器的已记忆锚点，之后内容 resize、展开/收起与同屏重显均以已记忆锚点为基准，DPI/屏幕变化按工作区修正。图标、激活、工作区等 Windows 细节不进入会话或 IPC 公共协议；macOS Dock 和 Linux 桌面入口留给各平台宿主实现。决策及验证见[桌面入口 ADR](adr/008-chat-window-desktop-presence.md)与[聊天体验计划](../development/features/chat-desktop-experience/plan.md)。

收起态自动高度复用受限 resize 消息；前端自动测量的请求限制在 128—800 DIP，允许完整单行窗口低于原 240 DIP 下限。隐藏创建目标为 180 DIP，实际高度由前端测量决定，先完成同步排版再通知就绪；显示器宽度/DPI 生效后补测。前端以逻辑像素请求，宿主统一换算 DPI 并受工作区裁定。增长/回缩不写回用户首选锚点、不激活窗口；工作区不足时由输入区滚动容纳正文。展开态默认请求 760 DIP。原生手动尺寸独立于测量上限，宽度最小 480 DIP、聊天高度最小 420 DIP，受实际工作区限制。拖动期间由 Windows 跟踪边框，结束时只保存用户调整的轴。布局回执同时返回小窗基础高度，等待下一次回执时保留已确认的编辑空间。详见[自动高度计划](../development/features/compact-input-auto-height/plan.md)。

页面在 `resize` 中同时报告高度和展开状态，避免把带多行文字或命令列表的快捷输入误当作会话。隐藏的会话收到快捷输入请求时，宿主先恢复页面运行，保持窗口隐藏，等页面发回同一请求的 `input_ready` 后再定位并激活。切换受阻时保留原视图。页面两秒内未应答时恢复现有窗口，防止入口失效。此过程仅涉及宿主内部的页面桥，沿用[会话导航](../assistant/conversations.md)的草稿和阅读规则。

私有 WebView2 resize 请求 ID 最多 64 字节。宿主在实际布局应用后回送 layout_applied，保留请求 ID 与窗口代次，以当前 DPI 将真实客户区高度换算为逻辑像素；同尺寸请求也确认，位置/DPI/工作区恢复按当前请求回送实际尺寸。该确认用于区分扩高等待与真实限高，避免滚动条闪现；不进入父子进程或节点协议。

数学排版资源作为固定版本静态文件随程序内嵌，包含字体和第三方许可；安装后无需 npm 或联网下载。新静态依赖不混入 OpenClaw 的运行时组件集合，完整性检查、许可证分发及源码指纹覆盖其清单与资源。

## 发布与安装边界

Windows 防火墙程序规则绑定版本目录中的可执行文件。正式安装器 `install.ps1` 不自动改写防火墙，安装完成时提示使用这条规则的用户在程序路径变化后重新运行安装目录下的 `configure-firewall.ps1`（包括已经单独安装 Tailscale 的用户）。`configure-firewall.ps1` 先做免管理员幂等检查：核对本地持久化存储中由安装器管理的 `Asterhand-Tailnet-TCP-17433` 规则属性是否匹配当前 `installation.json` 的 `executable`，并只读检测活动规则库（`ActiveStore`，不可用时回退默认存储）中是否存在针对当前 `executable` 且同时匹配协议（TCP/`Any`）、本地端口（含 `17433`）、远端端口（可覆盖临时端口）与 Tailnet 地址范围重叠的启用中非安装器入站 `Block` 规则。完全合规时返回退出码 `0` 且跳过 UAC；放行规则已有效但检测到非安装器冲突 `Block` 规则时仅输出详细冲突报告与人工处置建议、跳过 UAC 并返回退出码 `2`；放行规则缺失或过时时支持 `-Check` 返回 `1`、`-NoPrompt` 跳过 `[y/N]` 询问，并在提权应用时仅重建安装器自有的本地 `Asterhand-Tailnet-TCP-17433` 规则（`TCP 17433`、`Profile Any`、`100.64.0.0/10` 与 `fd7a:115c:a1e0::/48`，附带受管描述），绝不删除任何非安装器规则（包括 UDP、其他端口、非 Tailnet 地址、旧版本路径、手动或组策略规则），随后验证子进程退出码与落盘结果，并在存在残留外部冲突时输出告警返回 `2`。

仓库根目录 install.ps1 是独立固定引导入口（保持单文件自包含以满足远程一键引导契约，内部按互斥锁/原子写盘/bundle 健康检查辅助函数与候选解析、版本安装、激活发布及暂存清理阶段函数组织），默认解析 GitHub Latest 稳定 Release；Version 指定应用版本，ReleaseTag 指定精确标签。解析只执行一次，随后从固定标签下载 release-manifest.json 和完整平台包，检查摘要、大小、版本及 bundle-check，补齐 Microsoft VC++ x64 运行库并加载声明的原生模块；Tailscale 默认跳过，仅在显式传入 `-InstallTailscale` 时按清单校验安装缺失的 Tailscale。成功后激活固定 AsterhandLauncher.exe、start.ps1 和 installation.json，并按用户选择处理快捷方式；默认不启动节点，不登录 Tailscale、不读取模型凭据。setup/start 属于安装后的节点配置入口。doctor/repair 继续由 Go 实现。

README 提供 `irm <官方固定入口> -ErrorAction Stop | iex` 一行命令，下载失败立即停止，成功后在内存执行同一 install.ps1，不创建临时脚本文件或改变执行策略。指定版本等参数时用 ScriptBlock.Create 编译同一下载内容，再通过调用运算符传参，保留交互提示与安装契约。

本地 install-local.cmd 通过 PowerShell 7 默认执行 Fast，Full 显式选择完整 ZIP。两者共享主程序、启动器、CLI/MCP 转发器、输入宿主、录制器与媒体解码器及图标、宿主清单、插件和许可证的应用组装；Fast 输出应用目录收据，Full 输出 release manifest、ZIP 与 latest-build 记录，二者不能互作完成证据。输入指纹遍历仓库第一方文件，按实际内容与路径覆盖根文件、新增顶层包、全部内嵌资源、脚本、文档及依赖描述/锁，包含未提交、新增、删除与重命名，不依赖目录或扩展名白名单、Git HEAD。仅跳过明确保留的生成目录、仓库/编辑器/本地助手状态与本地数据目录（例如 out、dist、node_modules、.git、.codex、.gemini、.claude、.cursor、data），这些位置不得存放应用构建输入；第一方文档改动也使缓存失效。固定编译环境，拒绝外部覆盖；构建期间变更时拒绝登记。

Fast 的运行时位于安装目录 local-runtimes 中，以依赖 key 和独立 generation 识别；由正式安装器先检查目录归属与程序/数据实际路径分离，再由开发 helper 在目标缓存锁内准备。第一次导入检查锁、全部已安装包 metadata 和重解析点，保留完整运行时及许可证；热命中只核对收据、Node/根锁/直接组件 metadata 与入口/原生模块摘要，安装时继续 bundle-check 和真实原生模块加载。热命中不遍历全部传递依赖。显式修复或关键缓存损坏时绕过旧 prepared 目录，重新按锁准备新 generation；RepairDependencies 与 PreparedPath 互斥。

应用版本通过 runtime junction 复用本安装内的 generation，不依赖仓库 out。安装身份绑定应用收据、generation 和运行时收据；同源码修复生成新的安装版本，旧版本不改链接。独立 install.ps1 验证目录候选、完整应用文件清单、摘要、链接目标和依赖；应用收据的版本和源码摘要必须与文件清单保护的 `input-host.json`、`recorder.json` 和 `media-decoder.json` 一致，不符时在停止旧节点前拒绝。之后复用原有停止、锁、激活与启动逻辑。开发入口在安装锁内、停止前再次核对源码；启动后验证进程/loopback 身份并认证读取源码摘要。构建或校验失败保留旧节点；不自动回退用户数据。首次桌面询问及升级 Auto 保留实际图标状态不变。

候选目录通过同卷重命名发布。目录内句柄占用也可能表现为拒绝访问，因此发布对拒绝访问、共享冲突和锁冲突进行短时有限重试。重试耗尽保留发布错误。失败候选清理先检查并移除自身 junction，确认可安全递归后才删除 staging。清理失败单独记录，供后续诊断。

本地快速安装将应用临时目录改名为正式缓存目录时，遇到拒绝访问、共享冲突或锁冲突，依次等待 100、200、400、800 毫秒再试。每次重试记录错误码和等待时间，只重试改名，成功后才更新缓存索引。其他错误或重试耗尽时直接抛出改名异常。

共享应用构建先在临时 PE 中写入并回读图标资源，再替换原 EXE。最终替换遇到共享冲突或锁冲突时短时重试同一份已核验的临时文件，耗尽时报告替换操作、目标路径与 Windows 错误码。

长步骤显示阶段、耗时、缓存命中原因与心跳，进度同时进入重定向日志。共享运行时仍由维护者按引用关系处理。详细字段、锁顺序和验收见[快速本地安装计划](../development/features/fast-local-install/plan.md)及[ADR-009](adr/009-fast-local-install.md)。

正式安装和本地 Fast、Full 共用[应用版本保留策略](adr/016-installed-version-retention.md)。激活和所需的启动、源码检查成功后，重新取得安装目录的激活锁并核对安装记录。仅对 `versions` 下符合安装命名和包结构的直接子目录按创建时间排序。保留最新三个、当前记录指向的版本和进程仍引用的所有版本，重启旧版本或更新目录内容不会挤掉最新的三个版本。无法确认归属、锁或进程状态时跳过并提示。预检阶段以独占共享的 `DELETE | FILE_READ_ATTRIBUTES`（且禁止跟踪重解析点）逐文件校验占用冲突、删除权限与单链接计数，避免申请内容读权触发杀毒软件逐文件扫描，且不修改保留目录的只读属性；随后将过期目录在同一父目录下改名，失败时不碰其内容。快装版只移除指向本安装共享运行时的联接，完整包删除自带运行时。5 秒内完成的常规清理保持静默并只输出最终汇总，长耗时清理在 5 秒后首次、之后每 10 秒输出一行单行进度（含当前版本序号、预检/删除阶段、文件数与已用时间）。见[验证方案](../development/features/installed-version-retention/plan.md)。

本地开发构建缓存与 Git 工作树解耦，默认使用操作系统标准用户缓存目录（Windows `%LOCALAPPDATA%\Asterhand\Cache\local-build`，预留 macOS `~/Library/Caches/Asterhand/local-build` 与 Linux `${XDG_CACHE_HOME:-~/.cache}/asterhand/local-build`，Linux `XDG_CACHE_HOME` 仅接受绝对路径），并按 `-CacheDir` > `ASTERHAND_LOCAL_CACHE_DIR` > OS 默认路径的顺序解析（显式空值直接拒绝）；拒绝非 FileSystem provider、卷根目录、用户主目录、路径祖先或托管子路径中的重解析点，并在写盘前按物理规范路径拒绝与源码仓库（非排除目录）、`-InstallDir` 或节点数据目录（含首次安装默认 `%APPDATA%\Asterhand`）重叠。共享缓存根目录持有全局 `.run.lock` 防止同缓存多 worktree 并行踩踏，激活/启动/源码核对期间另由 `install-local` 无条件持有 `<InstallDir>\.local-install.lock` 串行化跨不同 `-CacheDir` 对同一安装目录的竞争（保持 `install.ps1` 启动前释放 `.activation.lock` 的契约）。缓存下设按版本索引并带覆盖 `bin/` 与 `pkg/tool/` 的 `toolchain-receipt.json` 完整性校验的 `toolchains/go/<version>`（版本探测统一 `GOTOOLCHAIN=local` 且损坏走官方校验下载恢复）、共享 `go-build/` 与 `go-modules/`（优先尊重外部 `GOCACHE`/`GOMODCACHE`）、受管 `prepared/`（自动命中仅接受本目录内且经 `node.exe` 与 `package-lock.json` 摘要校验的记录，显式 `-PreparedPath` 仅用于当次不写回共享记录）、按 `<source-sha256>-<runtime-key>` 内容寻址的多条目 `applications/`（经 `applications-index.json` 按确定性三级排序 LRU 保留最近 5 份，淘汰仅删除由键推导的直属受管目录，Windows 递归清理通过无跟随句柄抵御并发 junction 替换，单条损坏可恢复、孤儿可纳管、删除失败保留重试）及单次执行日志 `runs/`。正式完整包记录仍保持在对应工作树的 `out/latest-build.json`。使用默认共享缓存且目标尚不存在时，自动从当前仓库或可由 Git 元数据确认（canonical common dir 一致，不含其他兄弟 worktree）的主工作树，单流校验导入旧 `out/local-install/go-*/go.zip`（`go.json` 仅作可选提示，不执行未验信旧二进制），并在预检确认旧 `out/local-install` 与非空待导入 `out/cache/*` 均存在且无重解析点后，独占持有旧 `out/local-install/.run.lock`（预检发现源目录缺失或为空时不创建锁文件；持锁复核失败时跳过导入，已按 `OpenOrCreate` 创建的锁文件可能保留）期间复制并经重试原子导入旧 `out/cache/go-modules` 与 `out/cache/go-build`（`scripts/release.ps1` 默认使用独立 `out/release-cache/` 避免与旧缓存竞争），绝不修改、搬移或删除原 `out/` 中的缓存与归档内容；显式指定 `-CacheDir` 或 `ASTERHAND_LOCAL_CACHE_DIR` 时不触发隐式导入。`Get-LocalRuntimeKey` 单次读取 6 个参与计算的清单与脚本字节同时校验不含 CR/CRLF 并求 SHA-256，防止跨 worktree 运行时缓存静默分裂；底层实现已沉淀至纯 Go 工具 `cmd/asterhand-dev` 与 `internal/devtool`（复用 `internal/platform/winfs` / `internal/platform/wincom`，保持 `CGO_ENABLED=0`），脚本侧通过薄层 Go 引导器 [scripts/local-dev-tool.ps1](../../scripts/local-dev-tool.ps1)（`$env:ASTERHAND_DEV_TOOL` 快路径、按源码哈希原子缓存 `<cacheRoot>/tools/asterhand-dev-v2-<hash16>.exe`，无 Go 冷启动通过 `scripts/prepare-local-go.ps1` 自举）和零内联 C# `Add-Type` 的薄包装入口 [scripts/local-build-cache.ps1](../../scripts/local-build-cache.ps1)（加载 [scripts/local-cache-fs.ps1](../../scripts/local-cache-fs.ps1) 与 [scripts/local-go-toolchain-cache.ps1](../../scripts/local-go-toolchain-cache.ps1)）调用。详见[跨 Worktree 共享本地构建缓存计划](../development/features/shared-local-build-cache/plan.md)与[Wave 5B 工具链化重构计划](../development/features/architecture-refactoring-wave5b/plan.md)。

默认入口不含应用版本常量，未来 Linux/macOS 固定脚本遵循相同版本选择契约。没有稳定版时明确失败并提示指定版本，不自动使用预发布版。Version 支持带或不带 v 前缀；自定义 ReleaseTag 从清单推导应用版本，同时指定 Version 时检查二者一致。本地包或本地清单优先按其内容推导版本，不查询 Latest；只提供清单时从清单标签或 v<version> 获取包。清单包含仓库/标签元数据时必须与所选坐标一致。决策见 [固定安装入口](adr/003-stable-installer-entry.md)。

scripts/release.ps1 是维护者发布入口，要求 Windows PowerShell 7、Git 和已登录的 GitHub CLI。构建用 Go 和运行用 Node/npm 依赖由固定清单自动准备。平台注册表 packaging/release-targets.json 通过 builder/installer 路径声明扩展点，只启用 Windows x64；Linux/macOS 需实现原生构建和安装检查后接入。

发布顺序为依赖准备、平台构建、安装回归、附件摘要生成、GitHub 草稿上传、远端逐项校验、显式发布。默认 Draft；Prerelease 与 Stable 为显式模式。重试只接受同名同内容附件，拒绝覆盖公开版本。源码提交、源码摘要、平台支持边界与验证报告随发布保存。源文件变化后重新准备输出，避免混用旧附件。

普通安装用户无需 Git、Go、npm 或 PowerShell 7。前端静态资源内嵌，完整运行时和第三方许可随平台包分发。发布者登录只用于上传，公开安装下载无需 GitHub 账户。设计决策见 [安装配置分离](adr/002-release-and-install-boundary.md)。
## Windows 桌面入口与生命周期

[安装器与启动器的互斥验证](../../internal/launch/mutex_windows_test.go)在两种 PowerShell 宿主中加载安装脚本的实际函数。每个宿主只解析和编译一次，逐个用新目录验证 ASCII、中文空格、Unicode 大小写与目录联接。每个用例都要等安装器确认持锁，验证启动器报告锁忙，再等释放确认后重新获取。标准输入以 Base64 传递 UTF-8 路径，避免控制台编码影响锁名。

固定安装根目录提供 AsterhandLauncher.exe，读取 installation.json 中当前版本 executable 和 data，以无控制台方式启动节点并等待健康检查。`cmd/asterhand-launcher` 与 `internal/launch` 通过零业务依赖包 `internal/activation` 默认激活运行中节点的唯一桌面管理窗口，并在显式 `--browser` 或展示原生错误对话框时复用 `internal/platform/shellopen`（`Open` / `Error`），不依赖托盘包 `internal/desktop`、快捷输入宿主 `internal/quickinput`、管理宿主 `internal/managementhost` 或任何 Web/WebView2 资源。可执行文件必须位于该安装的 versions 目录，程序与数据目录独立，路径检查解析实际目录别名。已有节点复用；显式构造浏览器登录入口读取本机登录 token 前先核对 loopback health 的节点 ID 和进程身份，禁止 HTTP 重定向。CLI 的 status/open 使用相同只读探测，不初始化数据或争抢运行中节点的服务锁。

Windows 激活管道与管理窗 AUMID 使用[同一目录标识](../../internal/platform/winfs/path_windows.go)，展开短路径并解析已有目录的联接目标。经不同别名打开同一数据目录会聚焦原窗口。[读取节点身份](../../internal/launch/installation.go)时允许包含多角色人设的 `config.json` 达到 1 MiB，`installation.json`、`runtime.json` 和 `launch-state.json` 仍限 64 KiB。

启动阶段按规范化数据目录使用命名互斥量串行化，等待锁与等待节点就绪各最多 20 秒。安装器与启动器先解析实际目录，再统一调用 Windows LCMapStringEx 的 invariant locale + LCMAP_LOWERCASE，以 UTF-8 编码求 SHA-256；不使用各语言运行时的大小写表，确保 Unicode 路径与目录别名使用同一锁。launch-state.json 保存早期子进程 PID、创建时间和程序路径，覆盖尚未创建服务锁的启动窗口；超时、未知身份或服务锁占用时保留现场并提示日志位置，不强杀或追加实例。节点 stdout/stderr 分别追加到数据目录的 startup.log/error.log，启动器错误追加到 launcher.log；无法安全使用数据目录时写入安装目录。标准输出不包含带登录 token 的地址。start.ps1 转调启动器并保留 -NoBrowser，原生入口支持 --no-browser（及语义别名 --no-window）与显式 --browser，CLI 仍支持直接启动与诊断。

节点进程在 Windows 当前用户交互桌面拥有原生托盘；图标与桌面快捷方式选择独立。`internal/desktop` 保持窄 OS 边界，仅依赖 `internal/hotkey`、`internal/i18n` 与 `internal/platform/shellopen`，通过 `desktop.InputHost` 接口与 `desktop.InputStatus` 值快照解耦具体快捷输入控制器（由装配层 `cmd/asterhand/node.go` 的 `desktopInputAdapter` 桥接 `*quickinput.Controller`）；敏感私密目录清单 `internal/platform/privatedirs` 与受限进程辅助 `internal/platform/userprocess` 同样不反依业务域包或 `internal/devnodes`（开发节点受保护目录由调用方显式注入）。双击与菜单默认唤醒并聚焦本节点唯一桌面管理窗口，菜单显示节点名称及助手就绪/待配置/正在退出状态，提供打开管理中心、打开日志目录和退出。Explorer 重建后重注册图标，DPI 变化时加载相应尺寸；Windows 可将托盘折叠到隐藏区域。托盘保留到服务收尾完成，关闭管理窗口、浏览器与锁屏不退出节点。

安装参数 -DesktopShortcut 接受 Auto、Create、Skip、Keep。Auto 首次交互安装询问并默认创建，非交互首次安装跳过；升级 Auto 与 Keep 按本安装实际存在的桌面快捷方式保留，用户手动删除后不会复活。Create 显式创建，Skip 只移除属于本安装的快捷方式。同名外部快捷方式保留；需要创建却遇到冲突时明确报错。快捷方式位于当前用户桌面 Known Folder，兼容重定向和 Unicode，目标为稳定启动器。

运行期桌面快捷方式管理由 `internal/launch` 提供：`ShortcutManager` 通过 `FindInstallation(executable, home)` 与同目录 `AsterhandLauncher.exe` 判定正式安装态（开发直接运行或缺少启动器返回 `not_installed`），非 Windows 构建返回 `supported: false`。Windows 端采用纯 Go（`CGO_ENABLED=0`）Win32 COM（`IShellLinkW` + `IPersistFile`）检查并读写 `FOLDERID_Desktop\Asterhand.lnk`，与 `install.ps1` 的 `Test-OwnedShortcut` / `Set-InstallShortcut` 保持一致（同时识别 `AsterhandLauncher.exe` 与兼容 `start.ps1 -NoBrowser` 快捷方式）。写入前按数据目录获取启动互斥锁（`acquireLaunchLock`），创建、更新或删除后通过 `SHChangeNotify` 通知 Explorer；存在外部同名文件、目录或重解析点时不覆盖、不删除，并在开启请求时返回冲突。运行期切换以实际磁盘快捷方式为唯一事实源，不改写 `installation.json` 且不向 `desktop-settings.json` 写入缓存布尔值，后续安装升级（`Auto`/`Keep`）自动沿用实际图标状态。

-LoginAtStartup 独立启用当前用户 Startup 快捷方式，升级保留已启用的入口；启动参数 `--no-browser` 与 `--no-window` 等价，登录后只启动节点。桌面选择不改变登录后启动。移除对应 Startup 快捷方式即可关闭。所选旧包没有原生启动器时继续使用兼容 start.ps1，拒绝 DesktopShortcut Create，不生成不存在的启动器目标。安装默认不启动节点，不修改 Tailscale 登录或防火墙。

运行期登录后自动启动由 `internal/launch` 的 `AutoStartManager` 与平台抽象接口 `AutoStartBackend`（`Supported`、`Mechanism`、`Inspect`、`Apply(ctx, enabled, authorize)`）协调；不向 `desktop-settings.json` 缓存布尔状态，也不改写 `installation.json`。Windows 后端（`autostart_windows.go`，机制 `windows_startup_folder`）在 `acquireLaunchLock` 与共享用户启动目录锁（`acquireStartupLock` -> `Local\AsterhandStartup-<sha256>`）双重互斥锁保护下读取当前快捷方式归属，并在首次修改前通过 `authorize` 复核调用方授权与节点退出状态，随后读写 `FOLDERID_Startup\Asterhand.lnk`（目标 `AsterhandLauncher.exe --no-browser`，同时识别历史 `start.ps1 -NoBrowser` 入口并通过 `SHChangeNotify` 刷新资源管理器），对同名外部文件/目录及共享占用删除拒绝保持非部分提交保护；同时检查当前用户注册表 `HKCU\Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\StartupFolder` 中的禁用状态（首字节奇数识别为 `disabled_by_os: true`、`enabled: false`），在应用内显式开启时写回规范快捷方式并清除该覆盖值（新建 `.lnk` 后清理失败回滚删除，已存在 `.lnk` 时保留非终态 `unknown` 收据供恢复对账），在显式关闭且确认归属本安装时删除 `.lnk` 并尽最大努力清理覆盖值。`install.ps1` 保持新装默认关闭且不新增交互询问，在单一持续 `Local\AsterhandStartup-<sha256>` 持锁区间内完成预检（快捷方式冲突与 `-LoginAtStartup` 注册表写权限）、入口发布、快捷方式更新与 `installation.json` 提交（首次安装若更新失败回滚已发布入口与新建快捷方式）；升级沿用既有启动项而不擅自覆盖系统禁用状态，仅在显式传入 `-LoginAtStartup` 时清理系统禁用覆盖。非 Windows 平台由 `autostart_other.go` 返回 `supported: false`（`unsupported`），后续 macOS（`autostart_darwin.go` 用户 `LaunchAgent`）与 Linux（`autostart_linux.go` XDG autostart / `systemd --user`）实现 `AutoStartBackend` 并随对应安装器一并泛化 `installation.go` 入口解析；决策见 [ADR-011](adr/011-runtime-login-autostart.md)。

应用采用星核托举标识，托盘使用简化轮廓。透明 PNG 为图形源，构建工具生成多尺寸 ICO 并将应用图标嵌入节点和启动器。Windows API 使用现有 x/sys/windows，资源加工使用 Windows 自带 API，无额外运行时或 CGO。取舍见 [桌面入口 ADR](adr/004-desktop-launcher-and-tray.md)，验证见 [功能验证](../development/features/windows-desktop-lifecycle/validation.md)。

start.ps1 只等待短生命周期启动器进程完成，最多 45 秒；不用 Start-Process -Wait 等待包含后台节点的整个进程树。启动器成功返回后，节点继续运行，安装或启动脚本正常结束；超时保留节点现场并提示日志。

## 能力与依赖

| 能力 | 首版处理 |
|---|---|
| 基础节点 | 服务、Web、本地状态、身份、节点组、诊断 |
| 完整助手节点 | 基础节点 + 已验证 OpenClaw + 必要运行时 + DeepSeek 配置 |
| 文件工具 | 随本机聊天工作区提供，遵守本机工具策略 |
| Everything | 可选后续增量，非首版安装和验收前置 |
| Coding harness | 后置，不安装或要求任何 coding harness；运行时自身依赖单独验证 |
| 项目编译工具 | 后续按项目准备，独立于节点安装 |

当前发布目标为 Windows 完整助手节点；Linux/macOS 为后续平台。开发本项目的工具链另行记录，不能要求普通用户安装全部开发依赖。

## 用户流程

1. 粘贴 PowerShell 引导命令下载并执行固定 install.ps1；默认安装最新稳定 Release，或通过参数选择已发布版本。仅发布源码而没有稳定 Release 时，默认安装明确报错。
2. B 执行脚本，查看待安装版本和范围，自动补齐依赖。
3. 打开本地设置页，配置节点名、DeepSeek key 与模型。
4. 运行小型模型和无副作用工具检查，确认助手就绪。
5. 在两端开启设备互联。
6. 首台创建节点组，另一台发现并申请加入，由组内任一在线成员批准。
7. A 选择 B 的助手聊天。B 在本机管理允许 A 使用的工具。

后续只需启动节点并使用，节点组信息保留。A、B 的 key 各自本地保存，入组不复制。用户可选择登录后自动启动。

## 可靠安装

- 使用版本锁定清单：组件、OS/架构、来源、版本、下载大小和摘要、许可证、安装方式。
- 下载校验失败立即停止；TLS 与摘要只能在清单来源可信时证明完整性，发布签名策略在首次发布前明确。
- 首选应用专属目录和用户权限安装；不静默升级用户已有的全局开发工具。
- 安装步骤记录可恢复状态；重复执行不重置身份、凭据或数据库，失败后可从已完成步骤继续。
- 激活前检查组件健康。包更新回退与数据库迁移分开处理，不能只换回二进制就宣称数据可回退。
- 网络不可用、代理、权限不足、架构不支持、空间不足应给出具体失败步骤和诊断路径。
- 系统包、管理员操作、防火墙、开机启动或重启需求单独说明；WSL 可选，不作为 Windows 完整节点的隐式前置。
- 修复动作可审查，只作用于明确归属本应用的资源；保留工作区数据和 key。

## 发布门槛

同一 Release 包含脚本、平台包、版本/校验清单、说明与已知限制。精确 Windows / Linux 架构和最低版本以 [平台矩阵](../testing/platforms.md) 为准；未实测的平台明确标注。

源码仓库为 [jackgan90/Asterhand](https://github.com/jackgan90/Asterhand)，项目采用 [MIT License](../../LICENSE)。依赖再分发、引导脚本、数据路径、默认端口和证书规则由本文定义，精确版本见依赖清单。本地候选安装步骤见 quickstart.md；远端 Release 未发布时只使用本地包模式。

## 安装契约

Windows [安装识别](../../internal/launch/installation.go)在比较程序和数据目录时展开已有的 NTFS 短名。因此启动器、自动化入口和开机启动管理可以识别同一份安装记录。版本目录归属、可执行文件类型、数据目录隔离和开发实例所有权标记仍须分别验证。

Windows x64 包为完整自包含目录，PowerShell 5.1+ 校验 manifest schema/version、zip SHA-256 和大小，安全解压到 staging，检查 Asterhand/Node 版本后激活不可变版本目录。没有 Go/npm/Git 安装前置；第三方模块和许可随包保留。当前包未 Authenticode 签名，可信分发依赖官方仓库来源和同一 Release 清单，不宣称抵抗发布账户被攻陷。

默认程序目录 LocalAppData/Programs/Asterhand，数据目录 AppData/Asterhand。桌面快捷方式、固定启动器和 start.ps1 复用同一启动流程；命名互斥量协调启动，节点用 service.lock 防止双实例，已有运行节点直接打开。setup/start 初始化相同服务和设置页；doctor 可在节点运行时读取诊断，repair 重新发现同包运行时，缺文件时要求重装。

安装器通过 PowerShell SessionState 路径解析接口，将 PackagePath、ManifestPath、InstallDir、DataDir 在入口统一转换为当前 FileSystem 位置下的绝对路径；允许尚未创建的目标目录，拒绝其他 provider。不得直接使用单参数 .NET GetFullPath 解释用户相对路径，也不修改全进程 CurrentDirectory。缺省清单从已解析的本地包目录推导。专项 PS5.1 回归强制 PowerShell 位置与进程目录不同，使用真实包验证新装和重复安装。

发现只更新自动管理的运行时选项；显式 --runtime-options 对象在启动、repair 和升级后保持。旧无来源标记的完整历史包布局迁移到新包，其余非空旧选项保留为显式，规则由 adapter 决定。有效执行配置或候选身份变化使旧 probe 失效；安装升级必须验证“自动旧包路径迁移”与“显式路径保留”两个方向，凭据仍留在原数据目录。旧满容量任务可以启动进入待核对，不会因日志预算阻断 Web 启动。

重复安装保留数据与身份；未显式指定 DataDir 时沿用已有安装记录，首次使用标准目录；版本目录按包摘要区分。节点数据库从 schema 4 之前的版本升级时执行[文件任务退役迁移](../tasks/design.md)。保留节点身份、本机聊天和工作区，清除旧任务及旧配对。从 schema 4 升至 5 仅清理纯旧任务批次。升级到 schema 8 清理两两配对和旧远端回信书签，所有设备升级到 Peer v4 后重新建组。遇到较新数据库拒绝打开。程序与数据目录不得互相包含，目录别名按实际路径判断，非应用已有程序目录拒绝写入。激活阶段持有安装锁，以及原数据目录和目标数据目录的启动互斥量与服务锁；默认在线节点拒绝激活。显式 StopRunning 在取得启动互斥量后验证进程程序位于本安装 versions 下、PID/创建时间/路径未变、loopback health 身份匹配，再读取本机登录 token 并通过现有认证及 CSRF 停止 API 请求正常退出，最多等待进程退出 30 秒，随后取得服务锁。HTTP 禁止代理与重定向；未知状态和超时失败，不强杀。稳定入口和 installation.json 通过临时文件替换更新；记录 desktop_shortcut 状态，但升级是否保留图标以实际快捷方式为准。

StartAfterInstall 在整个激活和清理成功、所有锁释放后调用 start.ps1，沿用原生启动器的健康检查与 Web 打开行为；与兼容 NoStart 参数互斥。取舍见 [显式安装生命周期](adr/005-explicit-install-lifecycle.md)。

面向开发验收的 `scripts/install-local.ps1` 在上述契约之外补充可选 `-LaunchMode`（`Auto` 默认 / `Direct` / `Detached`）、`-NoBrowser` 与 `-Firewall`（`Auto` 默认 / `Apply` / `Skip`）参数（分别经无内联 C# 的薄包装 [scripts/local-detached-launch.ps1](../../scripts/local-detached-launch.ps1) 委托至 `cmd/asterhand-dev launch` 及独立 helper [scripts/local-firewall.ps1](../../scripts/local-firewall.ps1)，不修改正式 `install.ps1`）：当检测到当前进程自身处于 Windows Job Object（无论单层或嵌套 Job 标志）且本机存在交互式 Windows Explorer Desktop Shell 时，将 `StartAfterInstall=$false` 交由 `install.ps1` 完成停机与激活后，在仍持有 `<InstallDir>\.local-install.lock` 期间通过 `IShellWindows` -> `SWC_DESKTOP` -> `IShellDispatch2.ShellExecute` 仅拉起规范化安装目录下非重解析点 `AsterhandLauncher.exe`（参数严格限定 `--quiet` 或 `--quiet --no-browser`），随后沿用同等的 `installation.json`、进程身份、`JobObjectBasicProcessIdList` 成员核对、loopback `/health`、`/api/login` 与 `/api/info` `source_sha256` 校验（`query_unavailable` 仅在摘要通过后输出未核实 Job 脱离的告警），确保脚本退出后节点在用户桌面持久运行；无桌面 Shell 时 `Auto` 明确告警回退 `Direct`，显式 `Detached` 明确拒绝。

Windows 可以将从桌面启动的多个进程归入同一个 Job。校验工具在 `launch start` 中通过 `--auto-selected` 区分自动选择与显式脱离。节点仍在工具当前 Job 内时，仅对自动选择检查[桌面作业](../development/features/local-install-desktop-job/plan.md)。要求 `--caller-pid` 为工具直接父进程且为 pwsh.exe，其直接父进程为系统目录下的 cmd.exe，后者由当前 `GetShellWindow` 窗口所属的 Explorer 直接启动。检查进程存活与创建顺序，避免 PID 复用误判。调用方和 CMD 都必须在工具当前 Job 内，且限制查询成功并未启用 `KILL_ON_JOB_CLOSE`。无需 Explorer 自身属于该 Job。此时仍经原有健康、登录和源码摘要核验，成功后返回 `job_check=desktop_job`。已查明同 Job 但入口或限制证据不全时仍失败，避免将 Codex 嵌套 Job 的内层宽松标志误作安全依据。

当 `-Firewall` 解析为同步（`Auto` 下未传 `-SkipTailscale` 且本机已检测到 Tailscale，或显式传入 `-Firewall Apply`）时，同样先以 `StartAfterInstall=$false` 交由 `install.ps1` 完成激活，随后在新节点启动前执行 `<InstallDir>\configure-firewall.ps1` 检查与同步（已合规或仅存在外部冲突时零 UAC，自有规则需更新时仅一次 UAC 且绝不删除非安装器规则，避免新路径监听时触发 Windows 安全警报），最后经 `Start-LocalInstalledNode` 启动并完成源码摘要核对；`Auto` 下提权取消、非交互不可提权或检测到非安装器冲突 `Block` 规则时仅醒目告警、在 `timings.json` 记录对应状态（`failed` / `conflict` / `applied_with_conflicts`）并继续启动，`Apply` 下遇到失败或未解除的外部冲突则中止安装。

Tailscale 为可选跨网组件，默认安装跳过；显式传入 `-InstallTailscale` 且本机缺失时引导官方 1.104.2 MSI，检查固定摘要及有效供应商签名，再请求管理员安装。安装流程到组件安装完成即结束。之后由用户打开 Tailscale 完成登录。防火墙脚本仅 TCP 17433、当前程序、Tailnet 地址范围；默认不会自行新增规则。`-SkipTailscale` 保留兼容并与 `-InstallTailscale` 互斥；安装默认不启动，`-NoStart` 保留为兼容参数。

Windows 原生 npm 模块需要 Microsoft VC++ v14 x64 运行库。清单固定其版本、不可变供应商 URL、SHA-256 和许可；安装器检查 x64 注册表版本，复用符合要求的版本，缺失或较旧时通过 Microsoft 签名的官方安装器补齐。版本检查后，按 windows_native_modules 中的包内相对路径使用捆绑 Node 实际加载原生模块，失败时不写入激活入口。VC++ 与 Tailscale 系统安装均请求 Windows 管理员许可并禁止自动重启；重启要求明确提示。两者从供应商下载，不重新分发。

Linux install.sh 保留为实验基础节点源码，不进入当前 Release 附件。Linux/macOS 安装尚未实现正式发布接入。

## 依赖升级与候选验证

清单采用 schema 2：components 描述包管理器组件，bundle.targets 描述实际打包的 runtime/provider/model/credential_ref 组合，default_target 指定新节点默认选择。公共 bundle-check 遍历目标并交给各适配器检查，不构造固定厂商配置。准备与锁检查遍历组件，核对完整的直接依赖集合；未知包管理器或缺失/重复目标拒绝。首版组件安装技术仍为 npm + Node；将来其他安装技术需相应实现，而不是在公共脚本中增加厂商分支。

packaging/dependencies.json 是 Node、OpenClaw、模型插件、Go 构建器、Microsoft VC++ 运行库及 Tailscale 的唯一版本来源。Go 直接嵌入同一文件；构建和准备脚本直接读取；安装器从经过 SHA-256 校验的 bundle 读取系统依赖元数据，并执行 `asterhand bundle-check --directory ...`。该命令不打开节点数据、不读取凭据、不访问网络；核对内嵌清单摘要、Windows 同目录配套助手（`input-host.json`、`recorder.json`、`media-decoder.json` 经 `internal/platform/bundleverify` 校验）、组件存在性、Node 和各插件独立版本。重复使用已有版本目录也重新执行包检查与原生模块加载检查。

`prepare-dependencies.ps1` 只写新的隔离目录。默认按现有锁 npm ci；RefreshLock 根据明确版本重新解析候选 lock，并从 lock 提取来源/integrity 写候选清单。Node archive 必须匹配清单 SHA-256；npm 完整性由 npm ci 校验，生命周期脚本默认禁用。候选清单和 lock 经审查后才替换源码中的对应文件。支持新组件时应补该组件的包布局与验证，不把通用下载器当作兼容性保证。

`verify-dependencies.ps1` 输出机器可读报告：清单/锁一致性、错误清单拒绝、完整 Go tests/vet、插件契约、可选真实模型、可选 Windows 安装/升级。缺 LiveHome/LiveAddress、PackageDirectory 或 PreviousPackageDirectory 时相应检查为 skipped，upgrade_ready 为 false。传入真实节点会执行一次本机无副作用工具检查，消耗模型额度；节点凭据只由其进程读取。

构建将源码摘要写入程序和 release manifest。真实验证核对该摘要；安装测试在独立中文含空格目录运行 Windows PowerShell 5.1，覆盖首次/重复安装、重复启动、运行时 doctor、旧 flat 配置迁移以及身份/凭据字节保留。包激活与数据库回滚分别处理，不承诺自动回滚；停止与安装后启动必须显式选择。

完整命令及更新步骤见 [升级流程](../../packaging/upgrade.md)。验证报告、人工两机验收、提交、推送和发布分别记录。

## 本机工具数据与升级

LocalTools 缺失或没有策略修订时按默认开启处理，并补齐稳定修订；已有非空修订的明确开启或关闭保持，人工切换生成新修订。沿用 conversations/runtime-<binding>/workspace，原生 state 与 file-versions 独立保存；普通升级不改变 binding。文件插件嵌入程序，启动时写到受管 runtime 目录，仅从固定包复制缺失原生模板。旧文件任务曾使用的用户目录不参与迁移。

安装验证应覆盖旧配置缺字段或无修订的默认值迁移、明确关闭保持、开关保存、同工作区历史/记忆/版本保留及 unknown 不重放；安装/repair 不覆盖用户明确选择。具体测试和未验证项见[本机工具验证](../development/features/local-runtime-tools/validation.md)。

## 稳定 MCP 与 CLI 转发入口

对应 [INST-33](requirements.md)、[INST-34](requirements.md)、[自动化 ADR-005](../automation/adr/005-harness-mcp-lifecycle-and-dynamic-toolsets.md) 与 [自动化 ADR-006](../automation/adr/006-long-wait-cli-and-mcp-usability.md)，仓库提供两项纯控制台轻量转发二进制，均随应用构建发布并与 `AsterhandLauncher.exe` 同位于安装根目录；两者仅依赖 `internal/launch` 与轻量受管拦截包 `internal/automation/workerblock`，保持零顶层 `internal/automation`、零 `internal/desktop`/UI/Web/WebView2 传递依赖：
- `cmd/asterhand-mcp`（产出 `asterhand-mcp.exe`）：启动时不弹出窗口、不写额外 stdout 日志，先经 `workerblock.ServeManagedWorkerMCP` 拦截受管 Antigravity 子进程树，再复用 `internal/launch.ReadInstallation` 校验同目录 `installation.json` 的 `Executable` 与 `Data`，经 `workerblock.HasHomeFlag` 判断并在未显式传入 `--home` 时自动补齐 `--home <Installation.Data>`，原样继承 stdin/stdout/stderr 与退出码执行 `asterhand.exe mcp`；
- `cmd/asterhand-cli`（产出 `asterhand-cli.exe`）：对 `automation` 与 `wait` 先经 `workerblock.CheckWorkerCLI` 执行零凭据前置拦截，随后采用相同的安装记录校验与 `workerblock.HasHomeFlag` / `--home <Installation.Data>` 自动注入机制（其中 `automation <op>` 在操作名之后插入 `--home`，`automation help/schema/new-id` 与 `version` 保持离线语义不注入 `--home`），仅允许转发 `wait`、`automation`、`status`、`version` 四类安全 CLI 子命令并拒绝 `start`/`setup`/`repair`/`mcp`，不改动用户全局 `PATH`。

`scripts/build-application.ps1`、`install.ps1` 与 `scripts/test-fast-local-install.ps1` 将上述稳定入口一并纳入应用构建、安装校验与激活清单。

## 桌面管理中心宿主与单实例激活

节点[创建管理控制器](../../internal/app/management.go)并在桌面模式监听当前用户的激活管道。首次打开时，[启动器](../../internal/management/launcher_windows.go)校验宿主清单、创建受 Job 管理的普通用户进程，用继承的匿名管道建立一次会话。激活管道只接收打开意图，业务消息仅走宿主会话。启动期间的并发请求共享同一结果，后到的明确目标覆盖旧目标，普通聚焦保留已选目标。销毁期间的新请求等待原进程退出。

用户关窗经页面决定，节点停机先停止接收激活请求，再通知宿主退出，无需页面批准。窗口位置按节点写入 `ui/management/window-placement.json`，恢复时根据显示器工作区与 DPI 换算。WebView2 使用同一节点下单独的 `ui/management/profile` 和 InPrivate 配置。开发验证可用[管理宿主集成测试](../../internal/management/native_windows_test.go)在临时目录构建程序和清单，默认启动入口和正式安装包的切换在 M5 完成。

对应 [INST-42](requirements.md)、[桌面管理中心计划](../development/features/desktop-management-center/plan.md)与 [ADR-017](adr/017-management-host-process-and-activation.md)：

- **独立配套程序与完整性校验**：Windows 应用构建产出独立非提权 GUI 宿主 `AsterhandManagementHost.exe` 与 schema-1 清单 `management-host.json`（与 `AsterhandInputHost.exe`、`AsterhandRecorder.exe`、`AsterhandMediaDecoder.exe` 同目录，均经 `internal/platform/bundleverify` 执行归属路径、版本/源码摘要核对与创建期读锁守卫，并纳入 `internal/environment/bundle.go` `CheckBundle`、本地构建缓存 `internal/devtool/appcache.go` 与 `scripts/dev-nodes.ps1` 缓存组合校验）。`internal/webviewhost` 清零静态资源依赖，新建无父包依赖的 `internal/inputassets` 承接输入/日志/通知/截图资源服务，并拆分 `web/sharedassets`、`web/sharedweb`、`web/panel` 与根包 `web`；`internal/archcheck`（含 `forbiddenExact: ["web"]`）永久隔离 `AsterhandManagementHost.exe` 与 `AsterhandInputHost.exe`，亦禁止管理宿主依赖 `internal/devnodes` 或父级业务包（受保护目录由节点主进程经 `initialize` 消息注入并在脚本选择、文件选择与拖放中统一核查）。
- **构建与缓存**　[管理宿主构建脚本](../../scripts/build-management-host.ps1)在嵌入应用图标后计算摘要。快速安装写入、查找及保存本地构建收据时都核对管理宿主，旧清单即使完整地覆盖旧产物也必须重建。安装器在激活前核对管理宿主及清单，开发启动工具再根据安装版本和预期源码检查当前版本目录。交互开发节点需要十个构建文件，旧桌面缓存仍按原文件组合、摘要及归属识别，仅用于清理。无界面开发节点只需主程序、媒体解码器与各自校验记录。
- **进程隔离、虚拟源与单实例激活**：节点侧 `internal/management` 维护每节点单实例状态机，经 `userprocess.OrdinaryToken()` 降权为 Medium IL、绑定独立 kill-on-close Job Object 与独立 WebView2 `UserDataFolder`（`<home>/ui/management/profile`，独立 `ProfileName` 与 `IsInPrivateModeEnabled=1`），并在窗口创建期经 `SHGetPropertyStoreForWindow` 写入节点专属 `PKEY_AppUserModel_ID` 隔离 `dev-nodes` 任务栏分组；通过 `internal/activation` 窄接口（Windows 当前用户 DACL 受限 Named Pipe，Unix 预留 `0600` Domain Socket 骨架）承接 `AsterhandLauncher.exe` 与 `asterhand open` 的跨进程聚焦与白名单路由，配合 `AllowSetForegroundWindow` 完成前台移交。
- **生命周期与退出锁清理**：最小化保活暂停非必要轮询；用户主动关闭在通过前端脏草稿确认后直接销毁宿主进程并等待 `BrowserProcessExited` 释放 Profile 句柄，节点核心与后台任务不受影响；`App.Close()` 停机前先停止接受新激活请求、关闭 `editors.Broker` 并强制有序回收管理宿主与排空 Job Object（不阻塞于确认弹窗），避免覆盖安装发布遇到文件锁冲突。`<home>/web-login.token`、Loopback HTTP、显式 `--browser` 与 `--no-browser`（兼容 `--no-window`）参数继续保留兼容；非 Windows 构建由 `*_other.go` 返回受控 `unsupported` / `desktop_unavailable`。
