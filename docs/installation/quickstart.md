# 首版安装与 hello-world 验收

Windows x64 是完整助手目标。支持边界见 [平台矩阵](../testing/platforms.md)，可下载版本以 GitHub Release 为准。下文的 0.1.0-alpha.1 用于演示指定版本，执行时应选择目标仓库实际已发布的版本。

## 1. 在 B 安装

在 Windows PowerShell 5.1 或更高版本中粘贴以下一行，自动从仓库[固定安装入口](https://raw.githubusercontent.com/jackgan90/Asterhand/main/install.ps1) 下载并执行安装器：

```powershell
irm https://raw.githubusercontent.com/jackgan90/Asterhand/main/install.ps1 -ErrorAction Stop | iex
```

`irm` 是 Invoke-RestMethod 的别名，`iex` 是 Invoke-Expression 的别名；脚本在内存中执行，下载失败立即停止。默认查询 GitHub Latest 稳定版，解析后从同一标签下载清单和 Windows 完整包，按摘要与大小校验。Latest 不包含草稿或预发布版。若仓库尚无稳定版，脚本会明确提示；指定版本或标签时，使用支持参数的一行入口：

```powershell
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/jackgan90/Asterhand/main/install.ps1 -ErrorAction Stop))) -Version 0.1.0-alpha.1
# 自定义标签与应用版本不同，用精确 Release 标签选择。
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/jackgan90/Asterhand/main/install.ps1 -ErrorAction Stop))) -Repository <owner>/<repository> -ReleaseTag <published-tag>
```

Version 也接受 v 前缀；同时提供 Version 与 ReleaseTag 时，清单必须匹配指定应用版本。普通用户不需要 Go、Git、npm、PowerShell 7 或预装 Node。私有仓库和未公开草稿不支持匿名安装。

脚本还检查 Microsoft VC++ x64 运行库：符合清单要求时复用，缺失或较旧时自动下载固定版本的 Microsoft 官方安装器，核对摘要和签名后请求 Windows 管理员许可。随后实际加载包内原生模块，确认系统依赖完整。Tailscale 为可选跨设备组件，默认跳过；需要跨设备聊天或协作时可显式传入 `-InstallTailscale` 安装。VC++ 与 Tailscale 的安装都不会自动重启 Windows；如提示需要重启，完成重启后再配置节点。

开发者验收当前源码时，双击仓库根目录 [install-local.cmd](../../install-local.cmd)，默认快速构建应用并复用安装目录内的固定运行时，省去重复复制依赖和 ZIP 中转。本地构建缓存默认存放在跨 Git worktree 共享的用户缓存目录（Windows 为 `%LOCALAPPDATA%\Asterhand\Cache\local-build`，可用 `-CacheDir` 或 `ASTERHAND_LOCAL_CACHE_DIR` 覆盖），在任意位置的 worktree 中执行都会覆盖当前活跃安装并共享锁定 Go 编译器、Go 编译/模块缓存与最近 5 份应用产物；旧仓库 `out/local-install` 与 `out/cache` 首次使用默认缓存时会自动按需复制导入且不删除旧目录。应用产物有效且源码不变时复用构建；完整安装验收使用 `install-local.cmd -Mode Full`，运行依赖损坏使用 `-RepairDependencies` 重新按锁准备。候选与系统依赖检查成功后正常停止本安装节点，安装后启动、打开管理中心并核对实际源码摘要；若本机已安装 Tailscale（且未传 `-SkipTailscale` / `-Firewall Skip`），会在激活新版后、启动新节点前自动同步当前版本 `asterhand.exe` 的 Tailnet TCP `17433` 防火墙放行规则（规则已匹配时跳过 UAC，版本路径变更时请求一次管理员批准；绝不自动删除非安装器规则，若存在可拦截 TCP `17433` 的外部入站 `Block` 规则会输出冲突明细供人工处理）。首次安装询问桌面图标，覆盖保留实际图标状态；未传 DataDir 时沿用已有安装记录。需要 PowerShell 7，首次准备或修复可能联网，阶段进度、LF 行尾校验与缓存边界见[脚本指南](../../scripts/README.md#本地一键安装)。覆盖安装前应保存工作并等待需要完成的命令和聊天结束。

需要手动使用已有本地包时，先下载固定入口脚本，并从同一构建取得 `release-manifest.json` 和对应 ZIP，例如 `asterhand-0.1.0-alpha.1-windows-amd64.zip`。

在该目录打开 PowerShell，执行本地包安装：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\install.ps1 -PackagePath .\asterhand-0.1.0-alpha.1-windows-amd64.zip
```

相对路径按当前 PowerShell FileSystem 目录解析；也可向 PackagePath 和 ManifestPath 传绝对路径。默认清单从包所在目录读取，本地包不查询 Latest，版本由清单推导。ZIP 与 manifest 必须来自同一构建；入口脚本可以使用当前兼容版本。来自其他发布仓库的包同时传入对应 Repository；显式版本或标签与清单冲突时拒绝安装。

在线入口直接执行从官方 HTTPS 地址取得的脚本，不修改用户或整机执行策略。本地文件命令只为本次 PowerShell 进程设置 Bypass。运行前确认地址来自官方仓库；也可手动下载审阅后执行，Release 附带的脚本副本可核对该 Release 的 SHA256SUMS。受管理设备仍按组织要求执行。策略说明见 [Microsoft 文档](https://learn.microsoft.com/powershell/module/microsoft.powershell.core/about/about_execution_policies)。

首次交互安装会询问是否创建桌面图标，直接回车选择创建。也可显式传入 `-DesktopShortcut Create` 或 `-DesktopShortcut Skip`；非交互首次安装默认跳过。安装完成后脚本退出，输出固定 `AsterhandLauncher.exe` 与 `start.ps1` 入口。此时组件已安装，节点尚未启动，身份、模型凭据与节点组尚未配置。

默认程序目录 `%LOCALAPPDATA%\Programs\Asterhand`，首次数据目录 `%APPDATA%\Asterhand`。覆盖安装未显式传 DataDir 时沿用 installation.json 的数据目录，保留节点身份、key 和本机聊天。旧版文件任务和旧配对按下文升级说明清理。可用 `-InstallDir`、`-DataDir` 指定独立目录，二者不得互相包含。桌面快捷方式创建在当前用户桌面，支持中文、空格和重定向桌面。

正式安装器也支持 `-StopRunning` 和 `-StartAfterInstall`：前者在包及依赖检查通过后验证节点归属并请求正常退出，后者在激活成功、锁释放后复用标准启动器启动。未知进程、身份不符或停止超时会中止覆盖；默认仍要求先手动退出在线节点。`-NoStart` 为兼容选项，与 `-StartAfterInstall` 互斥。

`-DesktopShortcut Auto` 是默认值；升级时按实际存在的本安装图标保留，手动删除后不会重新创建。`Keep` 也保留实际状态；`Create` 可恢复图标，`Skip` 移除本安装的桌面图标。同名其他安装的快捷方式保留并在需要创建时提示冲突。旧包未包含启动器时继续使用 `start.ps1`，显式 `Create` 会提示改选新包。

## 2. 网络与初次配置（跨设备协作为可选）

仅使用本机聊天、本地快捷命令或本地 Coding Harness 协作时，无需安装或登录 Tailscale；新节点默认处于纯本地模式，不打开外部端口。如需跨设备聊天或协作，可在安装时显式传入 `-InstallTailscale`（或自行安装 Tailscale）：缺失时展示系统网络服务安装范围，请求 Windows 管理员许可并安装锁定的官方 MSI；已有 Tailscale 会复用，不静默升级。安装过程不执行登录或修改防火墙。若 Windows 要求重启，先重启再开始配置。

后续配置：从 Tailscale 自身入口登录，让 A、B 加入同一 Tailnet；双击 Asterhand 桌面图标或安装目录的 `AsterhandLauncher.exe` 打开本地主页面，再按需打开节点设置。也可运行 `start.ps1`。无模型凭据仍可启动、入组和查看记录。节点启动后在 Windows 系统托盘显示图标，可能位于隐藏图标区域。

1. 在“通用”设置中填写节点名称，例如 Windows B。
2. 要在这台设备上运行助手，在“助手”设置中填写 DeepSeek 模型和 API key。每台设备独立配置，Windows 使用当前用户 DPAPI 加密。
3. 可选的模型与工具检查会产生一次真实模型调用，适合排查配置问题。配置齐全即可开始聊天。

本机页面默认使用 `127.0.0.1:17432`，不向局域网开放登录入口。两台设备通过 TLS 保护节点间通信。

若 Windows 防火墙阻止 TCP 17433（包括此前防火墙弹窗仅勾选公用网络而遗留针对 `asterhand.exe` 的 `Block | Private` 规则），运行安装目录下的 `configure-firewall.ps1`；它先做免提权合规检查，需要更新自有规则时明确询问并请求管理员批准，只开放 Tailscale 地址范围到当前版本 Asterhand 程序的该端口，并仅替换安装器自有的 `Asterhand-Tailnet-TCP-17433` 规则。若检测到针对当前版本且影响 Tailscale TCP `17433` 的来源不明或手动入站 `Block` 规则，脚本只报告规则名称、配置与排查命令，不会自动删除，需由管理员在 Windows Defender 防火墙（`wf.msc`）或提权 PowerShell 中核对后处理。正式安装升级后程序路径改变时重新运行该脚本；使用 `install-local.cmd` 本地安装时如本机已安装 Tailscale 会自动执行该同步。Tailnet ACL / grants 也要允许 A↔B。不做公网端口转发。

## 已有节点升级

安装成功后自动保留最近安装的三个版本，另保留当前版本以及仍在运行的旧版进程所需的版本。例如，升级前连接的 MCP 客户端可能继续使用旧版，退出后下次安装才会清理。清理不停止进程，也不删除共享运行时、聊天数据或构建缓存；常规快速清理只输出最终汇总，清理自带完整运行时的旧版本若超过 5 秒，每约 10 秒输出一行进度提示。遇到占用或检查失败时，查看安装日志中的警告。

在需要保留的工作完成后，打开本机设置，记下页面显示的数据目录，并点击“停止本机节点”，或从托盘菜单退出。等待托盘消失后运行固定入口 install.ps1 安装最新稳定版，或用 Version / ReleaseTag 指定目标；也可使用当前脚本及同一构建的清单与 ZIP 本地安装。默认安装会拒绝激活在线节点；显式 StopRunning 可正常停止节点，本地双击入口已启用该选项。建议从固定入口更新脚本，以取得最新安装兼容性修复。覆盖安装默认沿用安装记录中的原数据目录，包括自定义 DataDir；仅更换数据目录时才显式传入新值。

**升级到 Peer v4 前，请等所有节点的工作完成，再一起停机更新。** 首次启动会自动升级数据库至 schema 8，清除旧配对、旧探测缓存、未完成的配对和跨设备回信书签。请重新建组。节点身份、监听设置、模型凭据、本机聊天与本机角色委派书签、本地命令和编程协作者保留。旧共享会话仍归原关系所有。更早的文件任务版本还会清理任务、待发送队列和未用邀请。

schema 4 还会清理纯旧任务批次。schema 6 开始记录新消息和工作结果的未读状态，历史消息不会集中弹出提醒。旧程序会拒绝打开升级后的数据库，勿用旧二进制原地回退。详见[升级范围](../tasks/design.md)。

双击原桌面图标或运行安装目录 start.ps1，确认节点名称、聊天记录与模型配置。完成建组后，后续重启会保留节点组和授权，程序变化可能使诊断过期，模型配置齐全即可使用。

## 3. 创建和加入节点组

1. 两台机器登录同一个 Tailscale 网络，分别在 Asterhand 主页选中本机，开启 Tailscale 设备互联。
2. A 点“创建或加入节点组”，输入组名创建。B 点击相同入口，在在线组中选择 A 的组并申请。关闭弹窗后申请继续有效，可以主动取消。五分钟未处理或申请方重启后需要重新申请。
3. A 确认是自己的设备后，在主页顶部点“批准加入”。若有第三台 C，也可由 B 批准。每台最多加入一个组，换组前先在本机退出。任何成员都能改组名或移出其他设备。离线变更会在恢复通信后同步。
4. 两边都能在左侧看到对方后，在 B 选中 A，右侧设置 A 使用 B 助手的权限。默认只允许聊天和记忆，放开其他工具后仍受 B 的本机设置限制。反方向由 A 独立配置。

B 新开执行时默认勾选“允许从这台设备审批”。开启后，对你从 A 发起的操作，可以在 A 或 B 的待审批入口查看命令、执行位置和原因。在 A 只能本次允许或拒绝。若希望只在 B 处理，单独关闭该选项。重新加入会恢复默认聊天权限。

## 4. 从 A 联系 B 的助手

在 A 的聊天窗口选择 B，新对话先发一条简短的文字消息，确认能收到 B 的回复。B 使用自己的模型和凭据。需要 B 运行本地命令时，先在 B 注册可用命令并启用相应权限，再通过聊天描述目标。可在 B 核对实际结果。

开发机可通过[单机多节点脚本](../development/features/local-node-instances/plan.md)运行隔离的 A、B、C，使用相同的入组与聊天流程，无需在正式节点测试。

## 启停与诊断

快捷输入提示聊天运行时启动失败时，检查节点数据目录下 `conversations/runtime-<binding>/startup-diagnostic.json` 及相邻的 `startup-diagnostic.previous.json`。`<binding>` 是该节点聊天运行时的稳定绑定目录名。文件只包含启动阶段、耗时、结果和退出码，可用来区分依赖校验、数据库恢复、端口绑定与认证阶段；不包含模型密钥或聊天正文。若提示仍在启动，稍后刷新会等待同一次恢复；未接受的草稿保留，发送需由用户再次操作。启动恢复不会要求重新运行模型工具测试。

- 启动：双击桌面图标、安装目录 `AsterhandLauncher.exe`，或运行 `start.ps1`。重复点击和并发启动复用同一节点及其管理窗。脚本加 `-NoWindow` 或 `-NoBrowser`，启动器加 `--no-window` 或 `--no-browser` 可静默启动。
- 打开管理中心时，双击托盘图标或在当前安装版本目录执行 `asterhand.exe open --home <数据目录>`。需要兼容浏览器时，给该命令或启动器加 `--browser`，也可用 `start.ps1 -Browser`。登录过期后重新执行即可，程序输出不展示登录令牌。
- 保持运行：关闭管理中心、浏览器或锁屏后节点继续执行。托盘显示节点名称和“节点运行中”/“正在退出”状态，菜单可打开日志目录；模型配置与诊断分别在 Web 中查看。
- 停止：托盘菜单“退出 Asterhand”或本机设置页“停止本机节点”。有本地命令、编程协作者、聊天轮次或模型验证在运行时先确认；取消确认会继续运行。确认后停止接收、关闭服务并完成持久化，再移除托盘。此操作只停止当前节点，Tailscale 保持运行。
- 可选登录后启动：安装时显式加 `-LoginAtStartup`；该选择与桌面图标独立，登录后启动不自动弹窗。安装后也可随时在 Web「设置 → 通用」切换「开机自动启动」（或通过 CLI / MCP 调用 `settings_auto_start`）；升级默认保留已启用入口，显式 `-LoginAtStartup` 可同时恢复在 Windows 启动项设置中禁用的自启。
- 诊断：安装版本目录中运行 `asterhand.exe doctor --home <数据目录>`；不输出 key。
- 启动失败：按提示查看数据目录的 `launcher.log`、`error.log` 和 `startup.log`，日志以追加方式保留。启动互斥量和健康检查各等待最多 20 秒；超时保留正在启动的进程，先检查日志与托盘，再重试同一入口。
- 修复：`repair` 重新发现并检查同包运行时；缺少组件时重新运行安装器，不删除数据。
- 可选 Tailscale 安装：`install.ps1` 与 `install-local.ps1` 默认跳过 Tailscale；需要跨设备联网时显式传入 `-InstallTailscale`（`-SkipTailscale` 保留向后兼容，不可与 `-InstallTailscale` 同时使用）；默认安装即不启动，`-NoStart` 保留兼容。跳过 Tailscale 不影响本机所有核心功能。

多节点入组与聊天见[人工验收](../testing/acceptance.md)。桌面、托盘、升级和 Windows 会话行为按 [桌面验证说明](../development/features/windows-desktop-lifecycle/validation.md)。当前 Release 只包含 Windows x64；Linux/macOS 尚未接入发布。

## 全局快捷输入

第一次按 **Ctrl+Alt+J** 打开快捷输入。窗口在前台时再按一次即可隐藏。普通输入时也可以按 Esc 隐藏。再次呼出会恢复原来的视图和草稿。窗口被遮挡或最小化时，按快捷键会将它带回前台。直接输入从本机新问题开始，输入 `/` 查找本机命令，输入 `@` 搜索助手。发送前核对输入框旁的目标。Shift+Enter 换行，Enter、Ctrl+Enter 或“发送”提交。发送后自动展开会话。

拖动窗口边缘或四角调整大小。快捷输入和聊天共享宽度，高度分别保存。拖动左侧列表和正文之间的分隔线调整比例，双击恢复默认比例。右键单击标题栏空白处，选择菜单底部的“恢复默认大小”，可以同时重置两种窗口尺寸和分栏。标题栏右侧的主页按钮可打开本机管理中心。

在聊天中点“快捷输入”切换到小窗，点“继续”返回原话题。点“会话”可搜索主题、助手或设备。在宽窗口里，再点“会话”即可收起左侧列表，让正文占满窗口。想找其他话题时点同一个按钮展开。托盘“打开会话”也可返回原话题。新来信通过未读标记提示。查看收到的话题时可直接审批。若要在这段对话中发言，选择底部的“加入对话”。想单独和本机助手聊，选择顶部的“新对话”，再选本机助手。隐藏窗口不取消生成，“停止”只请求结束当前回复。

**截图与标注**　正式 Windows 节点默认用 **Ctrl+Alt+S** 截取本机桌面。在聊天窗口点剪刀也能截图，旁边的菜单可切换“截图时自动隐藏聊天窗口”。在 Web 设置的快捷输入页可以改键、关闭全局入口或处理占用。开发组不占用系统热键。

第一次截图时才启动编辑器。结束后会保留隐藏窗口以便快速再次截图，空闲时不采集桌面，也不保留上一轮的底图。锁屏或系统内存紧张时会回收空闲编辑器，下一次截图可能稍慢。

鼠标移到窗口上，单击左键就能选中整个窗口并开始标注。窗口重叠时选中鼠标所在位置最上层的窗口，框内的遮挡物也会截进来。要截整屏，把鼠标移到 Windows 任务栏上单击，就能选中包含任务栏的这块显示器。要自己选范围，按住左键直接拖动即可。截很小的区域时，按住 **Shift** 再拖动可以跳过窗口预选。

选好范围后可以调整边界、画箭头、写字或打马赛克。截图时按**鼠标右键**或 **Esc** 取消。正在拖动、编辑文字或打开菜单时，先退出当前操作，再按一次取消截图。

全局截图按 Enter 复制，聊天中按 Enter 把截图加到原草稿，仍需自己发送。用 **Ctrl+S** 另存 PNG，**Ctrl+T** 把图片钉在桌面。贴图上滚轮缩放，按住 Ctrl 滚轮调不透明度，右键可添加到聊天或关闭。查看器中点“编辑”可裁剪和标注副本，保留原件。

发送图片可按 **Ctrl+V** 粘贴截图、拖放图片或点击“＋”选取文件。每条最多四张，允许只发图片。默认模型 `deepseek/deepseek-flash` 支持视觉输入。纯文本模型会提示切换或移除图片，保留草稿。发送时适配器向所选模型提供图像内容，原件由节点保存。

单击任一方的缩略图进入预览。同一条消息或草稿有多张图片时，可点击预览区两侧的箭头或按键盘左右方向键切换。滚轮缩放、拖动平移、点击缩放百分比查看 1:1，按 **Esc** 或点击右上角的关闭按钮回到原草稿或聊天记录。预览时按 **Ctrl+Alt+J** 仍会隐藏整个窗口。DDS 可选通道、面和层级，浮点图可调曝光，单击取样。“复制视图”和“添加视图”使用当前通道和曝光，“另存原件”保留原始格式。要让模型检查某个通道，添加视图后可移除原件。

可选生图功能使用用户已有的本机 Stable Diffusion WebUI API。仅在节点启动环境设置 `ASTERHAND_IMAGE_GENERATOR=sd-webui` 后显示“生成图片”。输入提示词后点击该按钮，结果加入草稿。设置方法与限制见[聊天图片说明](../development/features/chat-images/plan.md#ast-chat-hdr-浮点贴图和可选生图)。

在本机设置保存模型和 API key 后即可聊天，无需先运行模型诊断。通过“会话”选择已有话题，“新对话”隔离上下文；向上分页读取旧消息，“回到最新”返回最新页。Markdown 和代码块只展示文本，复制按钮仅写入当前可见代码。需要调用工具时受目标节点的执行授权和本机工具配置约束。

### 截图蒙版消失

确认截图热键已注册。使用默认组合键时，先按住 Ctrl 和 Alt 再按 S，触发后可以立即松键。若截图蒙版短暂出现就消失，可从托盘打开日志目录，运行以下命令。

~~~powershell
Select-String -LiteralPath .\error.log -SimpleMatch 'capture_focus' | Select-Object -Last 20
~~~

全局截图在尝试恢复焦点或启动焦点异常时，结束后按请求 `id` 记录一条诊断。正常截图、按 Esc 取消或切换应用通常没有记录。

- `initial` 和 `verified` 分别是首次显示和最后复查时的焦点。`editor` 表示编辑器已获得键盘焦点，`overlay` 表示遮罩在前台但编辑器没有键盘焦点，`source` 表示原窗口仍在前台。
- `recovery` 记录恢复动作或放弃恢复的原因。看到 `retry_foreground` 或 `retry_editor` 时，结合 `verified` 判断重试结果。`restored` 表示全屏应用最小化后遮罩重新获得前台。
- `exit=initial_focus` 表示启动时仍未确认键盘焦点，已撤下遮罩。若恢复后按 Esc 退出，会看到 `exit=cancel`。

### 快捷输入窗口出现在其他应用后面

从 Asterhand 托盘打开日志目录，在 `error.log` 中搜索 `quick_input_activation`。也可以在该目录运行下列 PowerShell 命令。直接从终端启动节点时，诊断写到该进程的标准错误。

```powershell
Select-String -LiteralPath .\error.log -SimpleMatch 'quick_input_activation' | Select-Object -Last 35
```

用相同的 `session` 和 `request` 找到同一次呼出，`first_show=true` 标识该宿主首次显示聊天窗口。`at_us` 是 Unix 微秒时间，`input_tick` 是 Windows 会话的最近输入时钟，只用于比较输入是否在两次采样间发生变化。

| 日志表现 | 含义 |
| --- | --- |
| `handoff` 的 `result=grant_failed` | 主进程未成功交接前台权，该次请求未发到宿主。 |
| `activate_returned` 的 `result=false` 且 `visible=true` | 聊天窗口已显示，`SetForegroundWindow` 返回失败。`foreground` 显示当时的前台窗口。 |
| `activate_returned` 的 `foreground=hwnd`，但非零的 `hit` 与 `hwnd` 不同且 `hit_topmost=false` | 聊天已在前台，中心仍被其他非置顶窗口遮挡。检查同一次请求中是否有 `reorder_returned`。 |
| `reorder_returned` | 宿主尝试调整了一次普通窗口顺序。`result` 是 `SetWindowPos` 的返回值，`hit=hwnd` 表示复查时窗口中心已露出。后续 `settled` 只记录状态，不再调整窗口。 |
| `activated` 后出现 `deactivated`，或 `foreground` 先等于 `hwnd`、到 `settled` 时变为其他句柄 | 聊天窗口曾激活，随后其他窗口取得前台。 |
| `hit` 非零、不同于 `hwnd`，且 `hit_topmost=true` | 聊天窗口中心命中了另一个置顶窗口。`hit_pid` 显示它所属的进程。 |

`settled` 约在呼出后 1 秒采样。若短时间内又呼出或关闭宿主，旧请求会尽可能记录 `interrupted`。中心命中只描述采样点的可见情况。

持久接收确认后只清空原发送草稿，继续编辑的新内容保留。确认丢失时先刷新核对；未接受草稿只存在于本次节点运行的内存，节点退出后清空。原生运行时保存已接受消息，重启后可恢复历史。完整产品支持边界和剩余验收见[本机聊天验证](../development/features/local-node-chat/validation.md)。

在 Web「节点设置 → 快捷输入」录制或选择组合、启用/禁用、恢复默认，并选择星核/霜蓝主题；「保存并应用」立即生效，重启保留设置，只影响当前数据目录的节点。保存与启动均实际申请系统注册；占用时提示冲突，修改失败保留旧组合。「检查占用」只表示此刻可用，保存时再次申请。页面关闭后录制最多 30 秒自动到期。

Windows 交互桌面需要 WebView2 Runtime 和当前版本配套的 AsterhandInputHost.exe。普通用户和管理员节点均使用独立的非提权 Medium 宿主；管理员节点通过受限令牌启动。正式安装器复用合格 Runtime 或按校验清单补齐；缺 Runtime、宿主损坏/版本错配、SYSTEM 或非交互会话只使该面板不可用，Web 和已启动的后台工作继续运行。可以从托盘打开管理中心修复并重试。两种主题为随包资源，不加载远端背景；OEM 标点、Win/Fn/F12 和系统保留组合暂不支持。
