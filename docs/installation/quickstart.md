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

脚本还检查 Microsoft VC++ x64 运行库：符合清单要求时复用，缺失或较旧时自动下载固定版本的 Microsoft 官方安装器，核对摘要和签名后请求 Windows 管理员许可。随后实际加载包内原生模块，确认系统依赖完整。Tailscale 为可选跨设备组件，默认跳过；需要跨 NAT 协作时可显式传入 `-InstallTailscale` 安装。VC++ 与 Tailscale 的安装都不会自动重启 Windows；如提示需要重启，完成重启后再配置节点。

开发者验收当前源码时，双击仓库根目录 [install-local.cmd](../../install-local.cmd)，默认快速构建应用并复用安装目录内的固定运行时，省去重复复制依赖和 ZIP 中转。本地构建缓存默认存放在跨 Git worktree 共享的用户缓存目录（Windows 为 `%LOCALAPPDATA%\Asterhand\Cache\local-build`，可用 `-CacheDir` 或 `ASTERHAND_LOCAL_CACHE_DIR` 覆盖），在任意位置的 worktree 中执行都会覆盖当前活跃安装并共享锁定 Go 编译器、Go 编译/模块缓存与最近 5 份应用产物；旧仓库 `out/local-install` 与 `out/cache` 首次使用默认缓存时会自动按需复制导入且不删除旧目录。应用产物有效且源码不变时复用构建；完整安装验收使用 `install-local.cmd -Mode Full`，运行依赖损坏使用 `-RepairDependencies` 重新按锁准备。候选与系统依赖检查成功后正常停止本安装节点，安装后启动、打开 Web 并核对实际源码摘要。首次安装询问桌面图标，覆盖保留实际图标状态；未传 DataDir 时沿用已有安装记录。需要 PowerShell 7，首次准备或修复可能联网，阶段进度、LF 行尾校验与缓存边界见[脚本指南](../../scripts/README.md#本地一键安装)。正常退出会取消本机在途任务，重启后按既有规则人工对账。

需要手动使用已有本地包时，先下载固定入口脚本，并从同一构建取得 `release-manifest.json` 和对应 ZIP，例如 `asterhand-0.1.0-alpha.1-windows-amd64.zip`。

在该目录打开 PowerShell，执行本地包安装：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\install.ps1 -PackagePath .\asterhand-0.1.0-alpha.1-windows-amd64.zip
```

相对路径按当前 PowerShell FileSystem 目录解析；也可向 PackagePath 和 ManifestPath 传绝对路径。默认清单从包所在目录读取，本地包不查询 Latest，版本由清单推导。ZIP 与 manifest 必须来自同一构建；入口脚本可以使用当前兼容版本。来自其他发布仓库的包同时传入对应 Repository；显式版本或标签与清单冲突时拒绝安装。

在线入口直接执行从官方 HTTPS 地址取得的脚本，不修改用户或整机执行策略。本地文件命令只为本次 PowerShell 进程设置 Bypass。运行前确认地址来自官方仓库；也可手动下载审阅后执行，Release 附带的脚本副本可核对该 Release 的 SHA256SUMS。受管理设备仍按组织要求执行。策略说明见 [Microsoft 文档](https://learn.microsoft.com/powershell/module/microsoft.powershell.core/about/about_execution_policies)。

首次交互安装会询问是否创建桌面图标，直接回车选择创建。也可显式传入 `-DesktopShortcut Create` 或 `-DesktopShortcut Skip`；非交互首次安装默认跳过。安装完成后脚本退出，输出固定 `AsterhandLauncher.exe` 与 `start.ps1` 入口。此时组件已安装，节点尚未启动，身份、模型凭据、工作目录与配对尚未配置。

默认程序目录 `%LOCALAPPDATA%\Programs\Asterhand`，首次数据目录 `%APPDATA%\Asterhand`。覆盖安装未显式传 DataDir 时沿用 installation.json 的数据目录，保留节点身份、配对、key 和数据库。可用 `-InstallDir`、`-DataDir` 指定独立目录，二者不得互相包含。桌面快捷方式创建在当前用户桌面，支持中文、空格和重定向桌面。

正式安装器也支持 `-StopRunning` 和 `-StartAfterInstall`：前者在包及依赖检查通过后验证节点归属并请求正常退出，后者在激活成功、锁释放后复用标准启动器启动。未知进程、身份不符或停止超时会中止覆盖；默认仍要求先手动退出在线节点。`-NoStart` 为兼容选项，与 `-StartAfterInstall` 互斥。

`-DesktopShortcut Auto` 是默认值；升级时按实际存在的本安装图标保留，手动删除后不会重新创建。`Keep` 也保留实际状态；`Create` 可恢复图标，`Skip` 移除本安装的桌面图标。同名其他安装的快捷方式保留并在需要创建时提示冲突。旧包未包含启动器时继续使用 `start.ps1`，显式 `Create` 会提示改选新包。

## 2. 网络与初次配置（跨设备协作为可选）

仅使用本机聊天、本地快捷命令或本地 Coding Harness 协作时，无需安装或登录 Tailscale；新节点默认处于纯本地模式（`peer_listen` 为空），不打开外部端口。如需跨 NAT 协作，可在安装时显式传入 `-InstallTailscale`（或自行安装 Tailscale）：缺失时展示系统网络服务安装范围，请求 Windows 管理员许可并安装锁定的官方 MSI；已有 Tailscale 会复用，不静默升级。安装过程不执行登录或修改防火墙。若 Windows 要求重启，先重启再开始配置。

后续配置：从 Tailscale 自身入口登录，让 A、B 加入同一 Tailnet；双击 Asterhand 桌面图标或安装目录的 `AsterhandLauncher.exe` 打开本地主页面，再按需打开节点设置。也可运行 `start.ps1`。无模型凭据仍可启动、配对和查看记录。节点启动后在 Windows 系统托盘显示图标，可能位于隐藏图标区域。

网页中填写：

1. 节点名称，例如 `Windows B`。
2. 授权目录，例如 `D:\AsterhandWorkspace`。文件任务需要此目录；仅使用本机聊天可留空。不存在时自动创建；不要使用凭据、应用数据或运行时目录。
3. 点击“使用 Tailscale 地址”，同时填写 `100.x.x.x:17433` 节点监听地址和 `https://100.x.x.x:17433` 公布地址。
4. 使用聊天或自然语言任务前，填写 DeepSeek 模型和 API key；基础节点配置可暂时留空。key 在对应机器的设置表单输入，Windows 使用当前用户 DPAPI 加密。
5. 保存。若显示监听配置需要重启，先点击“停止本机节点”，等待托盘消失后再双击 Asterhand 图标或运行 start.ps1。
6. 保存后可直接使用已配置的功能。“测试模型与工具（可选）”用于排障，会产生一次真实模型调用；无需先测试再发送。诊断独立显示未测试、进行中、通过、失败或过期；只修改节点名称或网络地址会保留原结果。

本机页面使用 `127.0.0.1:17432`，不向局域网暴露登录入口。用户在 B 本机打开 B 页面可以独立处理任务。跨节点 API 使用 TLS 与带外配对证书；无需浏览器忽略证书告警。

若 Windows 防火墙阻止 TCP 17433，运行安装目录下的 `configure-firewall.ps1`；它明确询问后只开放 Tailscale 地址范围到 Asterhand 程序的该端口。升级后程序路径改变时重新运行该脚本。Tailnet ACL / grants 也要允许 A↔B。不做公网端口转发。

## 已有节点升级

在任务完成后，打开本机设置，记下页面显示的数据目录，并点击“停止本机节点”，或从托盘菜单退出。等待托盘消失后运行固定入口 install.ps1 安装最新稳定版，或用 Version / ReleaseTag 指定目标；也可使用当前脚本及同一构建的清单与 ZIP 本地安装。默认安装会拒绝激活在线节点；显式 StopRunning 可正常停止节点，本地双击入口已启用该选项。建议从固定入口更新脚本，以取得最新安装兼容性修复。覆盖安装默认沿用安装记录中的原数据目录，包括自定义 DataDir；仅更换数据目录时才显式传入新值。

升级后双击原桌面图标或运行安装目录 start.ps1 打开原节点，确认原名称、授权目录、配对和历史任务仍在。快捷方式指向固定启动器，升级无需手工修改目标。点击“使用 Tailscale 地址”并保存；出现重启提示时再停止并启动一次。运行安装目录 configure-firewall.ps1 更新规则。程序变化使旧诊断过期；本地模型配置齐全即可直接使用，无需重复测试。发布验收仍保留显式模型与工具检查。当前任务数据库会升级到 schema 2，旧程序会拒绝打开升级后的任务库；不要用旧二进制原地回退。

两端均升级后，等待 20—40 秒并刷新。双方节点列表应显示对端当前名称、在线状态及真实 Tailscale 地址。既有配对会通过已固定的证书和节点身份回查新地址，无需重新配对；至少一个方向可达时自动修复另一个方向的旧地址。探测允许 10 秒完成冷连接与身份校验，超时会显示具体错误并在后续周期重试。

验证时使用新文件名（例如 hello-world-on-B.txt）：从 A 指定 B 创建精确的 hello world，确认任务立即排在列表顶部，完成后刷新仍在顶部且只有一张任务卡。然后从 B 指定 A 创建 hello-world-on-A.txt，检查两台机器各自的实际文件。修改任一节点名称后，等待 20—40 秒检查另一端显示新名称，本机应始终保持模型就绪。

## 3. 在 A 配对 B

A 以同样步骤安装并按需配置独立助手。在 B 点击“配对另一台设备”→“在本机生成配对码”，把完整配对码带外复制到 A 的配对表单。配对不要求模型配置；自然语言远程任务需要 A 的模型路由及 B 的模型执行配置，B 还需授权目标目录。旧版节点继续使用原诊断门槛，可在旧节点完成验证或升级。

配对码 10 分钟有效，包含证书与一次性凭据，只交给自己的设备。成功后 A 的节点列表显示 B 与授权目录。配对不传送 DeepSeek key。

## 4. 从 A 创建 B 上的文件

在 A 页面选择 `Windows B` 和 B 的授权目录，发送：

> 让节点 B 在授权目录下新建 hello-world.txt，内容精确为 hello world，不添加换行或 BOM。

等待 B 已接收、执行中、完成并验证。页面显示 B 的实际文件路径、11 字节大小、内容和 SHA-256。在 B 的资源管理器打开文件检查；A 的授权目录不应出现该文件。已存在同名文件会拒绝覆盖，请换新文件名或使用新的验收目录。

## 启停与诊断

快捷输入提示聊天运行时启动失败时，检查节点数据目录下 `conversations/runtime-<binding>/startup-diagnostic.json` 及相邻的 `startup-diagnostic.previous.json`。`<binding>` 是该节点聊天运行时的稳定绑定目录名。文件只包含启动阶段、耗时、结果和退出码，可用来区分依赖校验、数据库恢复、端口绑定与认证阶段；不包含模型密钥或聊天正文。若提示仍在启动，稍后刷新会等待同一次恢复；未接受的草稿保留，发送需由用户再次操作。启动恢复不会要求重新运行模型工具测试。

- 启动：双击桌面图标、安装目录 `AsterhandLauncher.exe`，或运行 `start.ps1`。重复点击和并发启动复用同一节点；脚本加 `-NoBrowser` 或启动器加 `--no-browser` 可只启动节点。
- 打开页面：托盘双击或选择“打开 Asterhand”，也可在当前安装版本目录运行 `asterhand.exe open --home <数据目录>`。登录过期时同样用这些入口恢复；程序输出不展示带登录 token 的地址。
- 保持运行：关闭浏览器或锁屏后节点继续执行。托盘显示节点名称和“节点运行中”/“正在退出”状态，菜单可打开日志目录；模型配置与诊断分别在 Web 中查看。
- 停止：托盘菜单“退出 Asterhand”或本机设置页“停止本机节点”。有本机任务、聊天轮次或模型验证在运行时先确认；取消确认会继续运行。确认后停止接收、关闭服务并完成持久化，再移除托盘。本机在途任务重启后进入待核对，保留已有文件；远端已接收任务继续，队列按原期限处理，Tailscale 保持运行。
- 可选登录后启动：安装时显式加 `-LoginAtStartup`；该选择与桌面图标独立，登录后启动不弹浏览器。安装后也可随时在 Web「设置 → 通用」切换「开机自动启动」（或通过 CLI / MCP 调用 `settings_auto_start`）；升级默认保留已启用入口，显式 `-LoginAtStartup` 可同时恢复在 Windows 启动项设置中禁用的自启。
- 诊断：安装版本目录中运行 `asterhand.exe doctor --home <数据目录>`；不输出 key。
- 启动失败：按提示查看数据目录的 `launcher.log`、`error.log` 和 `startup.log`，日志以追加方式保留。启动互斥量和健康检查各等待最多 20 秒；超时保留正在启动的进程，先检查日志与托盘，再重试同一入口。
- 修复：`repair` 重新发现并检查同包运行时；缺少组件时重新运行安装器，不删除数据。
- 可选 Tailscale 安装：`install.ps1` 与 `install-local.ps1` 默认跳过 Tailscale；需要跨设备联网时显式传入 `-InstallTailscale`（`-SkipTailscale` 保留向后兼容，不可与 `-InstallTailscale` 同时使用）；默认安装即不启动，`-NoStart` 保留兼容。跳过 Tailscale 不影响本机所有核心功能。
- 未知执行状态显示“需要核对”。检查文件、执行记录后在 B 本机填写证据并关闭；该操作记录人工处置，不伪造成功。

其他验收：A 服务退出后 B 继续、问题回答去重、执行中重启的对账，按 [人工验收](../testing/acceptance.md) 的 V04—V06；桌面、托盘、升级和 Windows 会话行为按 [桌面验证说明](../development/features/windows-desktop-lifecycle/validation.md)。当前 Release 只包含 Windows x64；Linux/macOS 尚未接入发布。

## 全局快捷输入

节点运行后按 **Ctrl+Alt+J** 呼出面板，再按一次或 Esc 隐藏；Shift+Enter 换行，Enter/Ctrl+Enter 或“发送”与本机默认助手聊天。发送自动展开回复，“收起”保留输入框，“固定”允许切换其他应用继续阅读。隐藏不取消生成，“停止”请求结束当前轮次。

发送图片可按 **Ctrl+V** 粘贴截图、拖放图片或点击“＋”选取文件。每条最多四张，允许只发图片。默认模型 `deepseek/deepseek-flash` 支持视觉输入。纯文本模型会提示切换或移除图片，保留草稿。发送时适配器向所选模型提供图像内容，原件由节点保存。

单击任一方的缩略图进入预览。同一条消息或草稿有多张图片时，可点击预览区两侧的箭头或按键盘左右方向键切换。滚轮缩放、拖动平移、点击缩放百分比查看 1:1，Esc 或右上角关闭。DDS 可选通道、面和层级，浮点图可调曝光，单击取样。“复制视图”和“添加视图”使用当前通道和曝光，“另存原件”保留原始格式。要让模型检查某个通道，添加视图后可移除原件。

可选生图功能使用用户已有的本机 Stable Diffusion WebUI API。仅在节点启动环境设置 `ASTERHAND_IMAGE_GENERATOR=sd-webui` 后显示“生成图片”。输入提示词后点击该按钮，结果加入草稿。设置方法与限制见[聊天图片说明](../development/features/chat-images/plan.md#ast-chat-hdr-浮点贴图和可选生图)。

在本机设置保存模型和 API key 后即可聊天，无需文件授权目录或任务工具检查。通过“历史”选择已有会话，“新对话”隔离上下文；向上分页读取旧消息，“回到最新”返回最新页。Markdown 和代码块只展示文本，复制按钮仅写入当前可见代码。聊天不执行文件、命令或 skill。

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
| `activated` 后出现 `deactivated`，或 `foreground` 先等于 `hwnd`、到 `settled` 时变为其他句柄 | 聊天窗口曾激活，随后其他窗口取得前台。 |
| `hit` 非零、不同于 `hwnd`，且 `hit_topmost=true` | 聊天窗口中心命中了另一个置顶窗口。`hit_pid` 显示它所属的进程。 |

`settled` 约在呼出后 1 秒采样。若短时间内又呼出或关闭宿主，旧请求会尽可能记录 `interrupted`。中心命中只描述采样点的可见情况。

持久接收确认后只清空原发送草稿，继续编辑的新内容保留。确认丢失时先刷新核对；未接受草稿只存在于本次节点运行的内存，节点退出后清空。原生运行时保存已接受消息，重启后可恢复历史。完整产品支持边界和剩余验收见[本机聊天验证](../development/features/local-node-chat/validation.md)。

在 Web「节点设置 → 快捷输入」录制或选择组合、启用/禁用、恢复默认，并选择星核/霜蓝主题；「保存并应用」立即生效，重启保留设置，只影响当前数据目录的节点。保存与启动均实际申请系统注册；占用时提示冲突，修改失败保留旧组合。「检查占用」只表示此刻可用，保存时再次申请。页面关闭后录制最多 30 秒自动到期。

Windows 交互桌面需要 WebView2 Runtime 和当前版本配套的 AsterhandInputHost.exe。普通用户和管理员节点均使用独立的非提权 Medium 宿主；管理员节点通过受限令牌启动。正式安装器复用合格 Runtime 或按校验清单补齐；缺 Runtime、宿主损坏/版本错配、SYSTEM 或非交互会话只使该面板不可用，Web 与任务继续。可以从托盘打开快捷输入或 Web 修复并重试。两种主题为随包资源，不加载远端背景；OEM 标点、Win/Fn/F12 和系统保留组合暂不支持。
