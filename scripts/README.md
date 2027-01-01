# 构建脚本

## 单机多节点开发与验收

Windows x64 开发机安装 PowerShell 7、Go、Node.js 和 WebView2，用[依赖清单](../packaging/dependencies.json)中的版本构建。双击 [dev-nodes.cmd](../dev-nodes.cmd) 从当前工作树启动两个独立节点并打开各自的桌面管理中心。脚本不运行安装器，不改个人桌面和用户级 MCP 配置。可选参数和实现见 [dev-nodes.ps1](dev-nodes.ps1)。

在 A 点“创建或加入节点组”，填组名创建。在 B 选择发现的组申请，A 在页面顶部批准。用 `-Count 3` 新建三实例开发环境时，还可以由 B 批准 C。左侧选中同组设备，右侧设置对方可以使用的本机能力。右键单击对应测试节点的托盘图标，选择“打开聊天”。开发节点不注册全局快捷键。

在每个节点的“设置 → 编程智能体”选择本机助手可调用的客户端，按需单独开启工作区写入或设置程序路径。各节点默认关闭，沿用本机编程客户端的登录环境。同组其他节点已启用该客户端时会显示名称和确认框，包括已停止但保留设置的节点。取消不会保存变更，选择“仍然启用”也不会自动开启写入。开发节点不接管用户级 MCP 注册。

同组的可写协作者不能同时占用同一工作树或重叠目录，即使使用不同的客户端也一样。收到 `worktree_busy` 时，等提示中的节点完成任务，再重新发送。若该节点意外退出，先重启该节点，检查“设置 → 编程智能体”内待核对的轮次。释放占用时如遇组锁竞争，服务短暂等待后会重试。其他写入错误由每 30 秒一次的维护和关闭时的最终同步处理。要并行修改同一项目，请使用目录互不包含的不同 Git worktree。只读任务不受写锁限制。此保护不覆盖正式实例、其他组、独立客户端和本地命令。

~~~powershell
pwsh -NoProfile -File ./scripts/dev-nodes.ps1
pwsh -NoProfile -File ./scripts/dev-nodes.ps1 -Action Status
pwsh -NoProfile -File ./scripts/dev-nodes.ps1 -Action Open -Node A
pwsh -NoProfile -File ./scripts/dev-nodes.ps1 -Action Stop -Node B
pwsh -NoProfile -File ./scripts/dev-nodes.ps1 -Action Start -Node B -UseRunningBuild
pwsh -NoProfile -File ./scripts/dev-nodes.ps1 -Action Restart
pwsh -NoProfile -File ./scripts/dev-nodes.ps1 -Action Stop
~~~

- 默认使用 `out/dev-nodes/default/`，A 的 Web 和 peer 端口分别是 27432、27433，B 是 27434、27435。配置、证书、会话和数据库保存在各自的 `A/home`、`B/home` 中，停止后保留。不要把正式节点数据复制到此目录。两个节点的 `-BasePort` 范围是 1024–65532，三个节点是 1024–65530。
- 启动器按运行记录、进程路径和节点身份核对实例。已退出或 PID 已复用的旧记录按停止处理，无法核验的进程保持不动。若异常退出留下损坏的 `runtime.json`，启动器确认服务锁空闲后允许重新启动，等待新进程写入有效记录。单个实例失败时继续处理同组其余节点，最后汇总错误。启动 30 秒仍未就绪时，只收尾脚本本次启动且仍持有进程句柄的实例。根据该实例目录下的 `error.log` 排查端口和运行时问题后可用 `-Node` 单独重试。
- 整组停止后，可执行 `pwsh -NoProfile -File ./scripts/dev-nodes.ps1 -Group default -Action Clean` 清理该组 `builds/` 中的旧构建。保留当前源码对应的构建及最近两份校验通过的构建。含额外文件、链接、校验失败或仍被占用的目录会跳过。清理需显式执行，不影响节点数据、运行时和日志。
- 需要第三个实例时，首次启动加 `-Group trio -Count 3 -BasePort 28432`，后续命令带 `-Group trio`。新组使用新的空闲连续端口。单独重启 B 可加 `-UseRunningBuild` 复用组内在线进程的构建。普通 Start 复用已运行节点，修改源码后使用 Restart。`-Action Open` 复用所选节点的管理窗，附加 `-Browser` 可打开兼容浏览器。`-NoOpen` 仅启动节点，`-Headless` 另关闭桌面界面。
- 建组和入组无需模型凭据。真实模型使用已安装快速构建中的校验通过的只读运行时。安装目录不在默认位置时指定 `-ProgramDirectory <安装根目录>`，也可用 `-RuntimeDirectory <含 node 和 node_modules 的运行时目录>` 指定同版本构建。模型凭据需要在对应开发节点单独配置。开发进程与正式进程共享 Windows 账户，不能代替独立主机的系统权限验证。
- 执行 `pwsh -NoProfile -File ./scripts/test-dev-nodes.ps1` 在新的临时组中使用六个连续回环端口运行三进程测试。验证申请与取消、B 批准 C、A 与 C 互通、B 停机期间改名与退出、重启收敛、单方移出和权限修订冲突。加 `-Browser` 时先设置 `ASTERHAND_PLAYWRIGHT_MODULE` 为 Playwright 的 `index.mjs` 绝对路径，`ASTERHAND_BROWSER_EXECUTABLE` 为 Edge 或 Chromium 可执行文件路径。[浏览器检查](../tests/dev-nodes-browser.mjs)在独立临时配置中用同一浏览器的三个标签页建组、审批、退组、调整权限、移出成员，并检查两种语言和主题，截图保存在 `output/playwright/`。结束后停止测试组，保留其日志和配置。验证范围见[功能计划](../docs/development/features/local-node-instances/plan.md)。

聊天数学资源由 `verify-frontend-assets.mjs` 验证固定版本及逐文件 SHA-256，正式构建与开发宿主构建都会执行。运行期国际化词表由 `sync-i18n.mjs` 从 `internal/i18n/locales/*.json` 确定性生成前端只读模块，`build-application.ps1` 与 `build-input-host.ps1` 在编译前自动执行 `sync-i18n.mjs --check` 与 `go test -count=1 ./internal/i18n`，提交前可运行 `check-i18n.ps1 -Go <go-executable>` 一键完成全栈守卫检查，详见[国际化验证说明](../docs/development/features/internationalization-framework/validation.md)。开发宿主构建需要 Node.js；完整包使用已验证的 NodeDistribution。聊天宿主同样嵌入应用图标，KaTeX 许可证与来源清单随完整包放入 `licenses/katex`，验证方法见[聊天桌面体验验证](../docs/development/features/chat-desktop-experience/validation.md)。

独立宿主、主进程草稿、权限矩阵与退出清理的当前验证入口见[进程隔离验证](../docs/development/features/quick-input-process-isolation/validation.md)。

### Windows 桌面程序

正式包、快速本地构建和交互开发节点都需要 Visual Studio 2022 或更高版本的桌面 C++ 工具，含 MSVC x64、Windows SDK 10.0.26100.0 或更高版本及 C++/WinRT。无界面的开发节点可用 `-Headless`，跳过桌面输入宿主与录屏程序构建（零 MSVC 前置），但仍通过纯 Go 脚本[媒体解码器构建](build-media-decoder.ps1)（`CGO_ENABLED=0`）产出同目录 `AsterhandMediaDecoder.exe` 与 `media-decoder.json`。安装预编译包无需安装 C++ 工具或 FFmpeg。

[应用构建](build-application.ps1)与[开发宿主构建](build-input-host.ps1)都会在独立 PowerShell 进程中调用[录屏程序构建](build-recorder.ps1)，并同时编译独立专业纹理解码子进程 `cmd/asterhand-media-decoder`（独立运行 `build-input-host.ps1` 时默认调用[媒体解码器构建](build-media-decoder.ps1)，`dev-nodes.ps1` 则对 `-Headless` 与桌面模式统一先调用 `build-media-decoder.ps1` 并向 `build-input-host.ps1` 传 `-SkipMediaDecoder` 避免重复构建；Go 保持 `CGO_ENABLED=0`）。输出分别为 `AsterhandInputHost.exe` + `input-host.json`、`AsterhandRecorder.exe` + `recorder.json` 和 `AsterhandMediaDecoder.exe` + `media-decoder.json`。三对文件放在节点可执行文件同目录。`bundle-check` 经平台层 `internal/platform/bundleverify` 检查三份清单的版本、源码指纹及写入图标后的可执行文件摘要。直接开发构建时传入与节点一致的 `-SourceDigest`，默认值为 `development`。

~~~powershell
pwsh -NoProfile -File ./scripts/build-input-host.ps1 -Go go -OutputDirectory ./out/desktop-host
pwsh -NoProfile -File ./scripts/test-fast-local-install.ps1 -OutputDirectory ./out/application-receipts -ApplicationOnly
~~~

第二条命令用隔离目录验证源码指纹、录屏程序/媒体解码程序缺失、清单混用、文件损坏和缓存拒绝。每次指定新目录，不安装应用或启动节点。仅需检查原生录制编译时可用 `build-recorder.ps1 -OutputDirectory <directory>`；原生录制引擎的合成与探针回归使用 [tests/recording/engine-build.ps1](../tests/recording/engine-build.ps1)（生产目标 `AsterhandRecorder.exe` 以零测试宏编译，`engine-synthetic` 与 `engine-live` 显式传入 `/DASTERHAND_RECORDING_TEST`，`probe` 传入 `/DASTERHAND_RECORDING_TEST` 与 `/DASTERHAND_CAPTURE_PROBE`，并在编译前清空外部 `CL`/`_CL_`/`LINK`/`_LINK_` 环境变量），随后运行 `node tests/recording/engine-test.mjs`。`test-quick-input.ps1 -Desktop` 自动构建隔离测试宿主，100 次生命周期允许 30 分钟超时。录屏实测另见[本地录屏](../docs/development/features/screen-recording/plan.md)。

Go 1.27.3：`go test ./...`、`go vet ./...`、`go build ./cmd/asterhand`。完整包在 Windows PowerShell 7 执行。先按 [依赖维护流程](../packaging/upgrade.md) 生成 prepared.json；从该文件读取依赖目录，Go 使用 PATH 中与清单一致的版本：

```powershell
$prepared = Get-Content .\out\prepared-upgrade\prepared.json -Raw | ConvertFrom-Json
.\scripts\build.ps1 -Go go -NodeDistribution $prepared.node_distribution -RuntimeRoot $prepared.runtime_root -OutputDir .\out\candidate
```

RuntimeRoot 包含 package.json、与 packaging/runtime-lock.json 完全匹配的 package-lock.json 和按锁安装的 node_modules；安装 OpenClaw 和 @openclaw/deepseek-provider 2026.10.7。NodeDistribution 使用依赖清单中已验证摘要的官方 Windows 发行目录。

构建脚本验证版本与锁文件，产生 Windows 完整 ZIP、面向目标仓库的安装入口副本、包含仓库和标签的 release-manifest.json、SHA256SUMS 和操作指南。包内包含节点程序、无控制台 AsterhandLauncher.exe 和 start.ps1；节点与启动器均嵌入应用图标，节点另含托盘图标。脚本默认 Latest，复现安装时显式传 ReleaseTag。当前正式构建不输出 Linux/macOS 安装包。out 下 staging 供人工检查，按需清理自己生成的目录。

prepare-dependencies.ps1（隔离准备）、verify-dependencies.ps1（统一报告）、verify-live.ps1（本机真实模型与无副作用工具检查）、test-install.ps1（PowerShell 5.1 安装/升级回归）、dependency-tools.ps1（单一 `Get-ApplicationVersion` 版本源、`Set-ScriptParameterDefault` PowerShell AST 参数绑定与共用清单检查）/ test-dependency-tools.ps1、以及兼容 PowerShell 5.1/7 的共享测试辅助库 [test-helpers.ps1](test-helpers.ps1)。完整命令见 [升级流程](../packaging/upgrade.md)。

schema 2 清单使用通用 components、bundle.targets/default_target；准备和锁检查遍历声明，拒绝未声明的直接依赖及未知安装技术。test-dependency-tools 同时覆盖任意名称的 fixture，安装回归从节点配置读取 provider/runtime/credential_ref，不写死厂商与凭据文件名。

Windows 测试需要当前用户 DPAPI、私有目录和进程权限。受限执行环境导致的 ACL 拒绝记为环境失败，不删掉权限测试绕过。安装回归跳过 Tailscale/防火墙，不替代干净双机验收。

## 本地一键安装

Fast 默认把当前仓库的 `web/` 绑定给桌面协作面板。**仅绑定可信工作树**。保存的代码会在重开页签并重新读取资源时执行，可调用现有面板工具。节点仍校验线程归属、授权与人工审批。使用 `install-local.cmd -NoLivePanel` 关闭，Full 和正式包始终使用内嵌页。安装输出和 `timings.json` 的 `live_panel` 标明当前模式。

已初始化 Fast 节点可免重启切换。下列命令在仓库根目录执行，路径参数替换为本机目录。自定义安装给脚本追加 `-InstallDir <安装目录>`，数据目录取自安装记录。

```powershell
./scripts/panel-live-source.ps1                            # Set 默认绑定本仓库
./scripts/panel-live-source.ps1 -Worktree <工作树根目录>
./scripts/panel-live-source.ps1 -WebDir <面板资源目录>
./scripts/panel-live-source.ps1 -Action Status
./scripts/panel-live-source.ps1 -Action Disable
```

`-WebDir` 与 `-Worktree` 互斥。`Status` 分别显示配置有效性和加载模式。目录还在但缺入口文件时，`validity` 为 `invalid`，`mode` 仍为 `live`，重开面板会显示打包错误。工作树目录已删除时自动回退 `embedded`。切换后关闭并重开页签，面板刷新按钮只更新数据。首次升级旧版 MCP 或宿主缓存页面时，按[三级热更新说明](../docs/development/features/desktop-panel-hot-reload/plan.md)刷新 MCP 服务或重启宿主。

[Codex 侧栏](../docs/development/features/codex-panel-bridge-reload/plan.md)和 Antigravity 分别使用 `panel/desktop-panel-codex-entry.mjs`、`panel/desktop-panel-mcp-entry.mjs`。将 `-WebDir` 指向包含 `panel/`、`sharedweb/` 和 `sharedassets/` 的 `web/` 目录，设置时检查两个入口及 `panel/desktop-panel.html`。Codex 引导、精简词表和桥随节点构建，更新这些部分需重新安装。兼容引导首次生效后，每次重开均通过桥加载最新业务内容。

在 Windows 双击根目录 [install-local.cmd](../install-local.cmd)，或在 PowerShell 7 执行 `./scripts/install-local.ps1`。默认 `-Mode Fast`：共享正式构建的应用组装，生成当前源码的三个程序、内嵌资源和插件；在安装目录内复用固定运行时，不重复复制 node_modules、压缩或解压 ZIP。源码未变且应用文件摘要有效时跳过构建；缺失、损坏或输入变化时重新构建。完整输入指纹包含 txt 等内嵌资源、未提交/新增/删除/重命名文件及构建配置，构建期间和激活前变化会拒绝安装。

之后调用根目录 [install.ps1](../install.ps1) 的本地目录候选模式，显式选择 StopRunning 和 StartAfterInstall。构建或候选检查失败时在线节点继续运行；停机前应保存工作，等待需要完成的命令和聊天结束。启动后核对实际进程的源码摘要，通过后才报告成功。

首次使用标准程序目录和数据目录，并询问是否创建桌面图标。覆盖安装未传 DataDir 时沿用 installation.json 的数据目录；DesktopShortcut 默认 Auto，已有本安装图标就保留，没有就保持没有。安装成功后通过标准启动器启动节点并打开管理中心，`-NoBrowser` 或 `-NoWindow` 可静默启动；停止失败或未知进程时中止安装，查看错误和节点日志后再重试。

开发入口需要 PowerShell 7；Go 缺失或版本不符时按依赖清单下载并校验。底层共享缓存文件系统安全校验、多条目应用缓存 LRU、Go 工具链收据与旧 `out/` 导入、Windows Job Object 探测及 Explorer Shell COM 脱离启动统一由纯 Go 工具 `cmd/asterhand-dev`（基于 `internal/devtool`）实现，脚本层通过薄层引导器 [local-dev-tool.ps1](local-dev-tool.ps1) / [local-dev-tool-go.ps1](local-dev-tool-go.ps1)（支持 `$env:ASTERHAND_DEV_TOOL` 快路径、原生环境锁定与 PE `MZ` 校验、按源码哈希缓存 `<cacheRoot>/tools/asterhand-dev-v2-<hash16>.exe` 及冷启动离线/在线自举）与无内联 C# `Add-Type` 的薄包装（`local-cache-fs.ps1`、`local-build-cache.ps1`、`local-go-toolchain-cache.ps1`、`local-detached-launch.ps1`）调用。开发构建缓存默认位于独立于 Git 工作树的操作系统用户缓存目录（Windows 为 `%LOCALAPPDATA%\Asterhand\Cache\local-build`，预留 macOS `~/Library/Caches/Asterhand/local-build` 与 Linux `${XDG_CACHE_HOME:-~/.cache}/asterhand/local-build`），按 `-CacheDir` > `ASTERHAND_LOCAL_CACHE_DIR` > 默认路径解析，并校验祖先与托管子路径无重解析点、且不与源码/`InstallDir`/`DataDir` 重叠；全局 `.run.lock` 阻止同缓存多 worktree 并行踩踏，`<InstallDir>\.local-install.lock` 串行化跨不同 `-CacheDir` 指向同一安装目录的激活与源码核对；带完整性收据的锁定 Go 工具链、Go 编译/模块缓存（优先尊重外部 `GOCACHE`/`GOMODCACHE`）、依赖准备缓存（显式 `-PreparedPath` 不写回共享记录）与按内容寻址的多条目应用缓存（确定性 LRU 保留最近 5 份）均跨 worktree 共享。使用默认共享缓存且目标尚不存在时，自动从当前仓库或主工作树旧 `out/local-install/go-*/go.zip`（校验固定摘要后离线解压，不执行未验信旧二进制）及 `out/cache/go-modules`、`out/cache/go-build` 复制导入，不删除旧 `out/` 目录。Node 与运行依赖按锁准备，首次导入安装目录的 local-runtimes 后保留为不可变 generation；后续只核对收据、关键文件和运行检查。参与 runtime key 计算的 6 个清单/脚本文件单次读字节同时检查不含 CR/CRLF 并求哈希，避免跨 worktree 分裂运行时缓存。清单、锁或准备逻辑变化时隔离准备新 generation。安装版本绑定具体 generation，清理缓存或仓库 out 不影响已安装运行时。可显式提供已有准备记录及编译器，导入时仍验证版本/锁和目录边界：

```powershell
./scripts/install-local.ps1 -PreparedPath ./out/prepared-upgrade/prepared.json -Go go
```

`-Mode Full` 复用正式 [build.ps1](build.ps1) 的完整 ZIP 构建、清单和安装路径，适用于包与安装验收；正式构建记录仍为 out/latest-build.json，Fast 产物不登记为 Release 包。`-RepairDependencies` 绕过旧 prepared 目录，重新按锁准备，适用于运行依赖损坏；与 PreparedPath 互斥。普通关键检查不遍历所有传递依赖，任意依赖损坏应使用修复选项。

安装与必要的启动检查通过后，[安装器](../install.ps1)保留最近安装的三个版本、当前版本和所有在用版本。旧 MCP 客户端退出后，其版本会在下一次安装时重新判断。跳过清理的原因见安装日志。共享运行时 `local-runtimes` 与构建缓存另行管理，勿沿版本目录中的 `runtime` 联接删除共享目标。详见[安装版本保留](../docs/development/features/installed-version-retention/plan.md)。

另有 InstallDir、DataDir、CacheDir、PreparedPath、Go、DesktopShortcut、SkipTailscale、InstallTailscale、Firewall（`Auto` 默认 / `Apply` / `Skip`）、LaunchMode（`Auto` 默认 / `Direct` / `Detached`）和 NoBrowser 参数；保留正式系统依赖检查。当 `-Firewall` 为 `Auto` 且未传 `-SkipTailscale`、本机已检测到 Tailscale 时（或显式传入 `-Firewall Apply`），在激活新版本之后、启动新节点之前自动调用 `<InstallDir>\configure-firewall.ps1` 同步 Tailnet TCP `17433` 放行规则（已合规或仅存在外部冲突时跳过 UAC；仅更新安装器自有本地规则，对非安装器冲突入站 `Block` 规则只报告不删除；`Auto` 下提权取消或存在外部冲突时仅告警并继续启动，`Apply` 下严格报错）。当调用方在 Windows Job Object（含单层及嵌套 Job）中执行 `install-local.ps1` 时，默认 `Auto` 会在存在交互式 Windows Explorer 桌面时自动经 Shell COM（`scripts/local-detached-launch.ps1`）脱离启动 `AsterhandLauncher.exe`，并在 `.local-install.lock` 保护下完成 `/api/info` 源码摘要核对，使脚本退出后节点保持运行。双击 `install-local.cmd` 无需附加参数。仅默认 `Auto` 会识别[桌面共享作业](../docs/development/features/local-install-desktop-job/plan.md)，允许已确认的桌面入口和节点共享未启用关闭时终止的 Job。Codex 等受管入口和显式 `Detached` 保留严格的同 Job 拒绝检查。首次准备和修复可能联网。长步骤输出阶段、耗时和心跳，当次日志与耗时摘要位于共享缓存目录的 `runs/` 下。入口不提交源码、不上传 Release，也不自动重跑中断任务。完整设计与验收见[快速本地安装](../docs/development/features/fast-local-install/plan.md)、[跨 Worktree 共享本地构建缓存](../docs/development/features/shared-local-build-cache/plan.md)、[Harness Worktree 与脱离启动](../docs/development/features/harness-worktree-and-detached-local-install/plan.md)与[本地安装自动同步 Tailscale 防火墙规则](../docs/development/features/local-install-tailscale-firewall/plan.md)。

安装生命周期及开发入口验证：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./scripts/test-install-lifecycle.ps1 -PackageDirectory ./out/candidate -OutputDirectory ./out/install-lifecycle-check
pwsh.exe -NoProfile -File ./scripts/test-local-install-entry.ps1 -OutputDirectory ./out/local-entry-check
pwsh.exe -NoProfile -File ./scripts/test-fast-local-install.ps1 -OutputDirectory ./out/fast-local-check
powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./scripts/test-installer-bootstrap.ps1 -OutputDirectory ./out/bootstrap-check
powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./scripts/test-configure-firewall.ps1 -OutputDirectory ./out/firewall-check-ps51
pwsh.exe -NoProfile -File ./scripts/test-configure-firewall.ps1 -OutputDirectory ./out/firewall-check-ps7
```

生命周期回归需要完整包及已满足清单的 VC++ 运行库，用隔离 Known Folder 替代桌面与 Startup，通过完整安装器和真实基础节点验证在线覆盖、离线重复、数据目录/身份/token/文件与图标状态保留、错误包不中断服务及外部进程拒绝。首次自动启动检查入口调用及锁释放，后续重启实际运行标准启动器，测试抑制浏览器；Tailscale 跳过，不调用模型。开发入口回归使用受控构建和安装边界验证 Fast/Full、源码变化重建、缓存复用、构建失败和安装器内源码 guard；test-fast-local-install 使用真实指纹、文件和 junction 检查缓存/路径/修复身份，依赖准备为替身。test-local-candidate 用真实应用与运行时检查隔离安装、在线重启和 Full 互操作；test-local-source-rebuild 在其隔离源码副本中修改 txt，再运行真实默认入口及热重复，记录总耗时。前置条件和完整复现命令见[快速安装验证](../docs/development/features/fast-local-install/validation.md)。test-installer-bootstrap 同时支持 PS5.1/7，网络与下载为受控替代。

`test-install-paths.ps1` 在 Windows PowerShell 5.1 中使用真实候选，强制 PowerShell 当前目录与 .NET 进程目录不同，覆盖相对/绝对包、自动/显式清单、中文空格目标目录、重复安装数据保留及非文件 provider 拒绝：

```powershell
powershell.exe -NoProfile -File .\scripts\test-install-paths.ps1 -Installer .\install.ps1 -PackageDirectory .\out\candidate -OutputDirectory .\out\install-path-check
```

这些示例目录是由构建和测试命令生成的输出，由执行者选择；不依赖仓库作者的本机文件。可用 BaselineInstaller 参数提供旧安装器比较路径行为。测试不联网、不启动服务、不调用模型；test-install.ps1 在完整安装检查前自动执行路径回归。

## Windows 桌面与图标验证

工作区工具并发的基线探针使用 `node scripts/probe-workspace-concurrency.mjs --runtime <prepared-runtime>/node_modules/openclaw`，以独立 Gateway 和本地模型核验原生批次准备、调用身份、after hook 与取消时序；公开 SDK 清单由 `scripts/fixtures/workspace-concurrency-probe/sdk-inventory.mjs` 生成。正式插件重名冲突与委托归属由 `go test ./internal/executor -run TestWorkspacePluginSDKPreflight` 离线检查，详见[并发接入可行性](../docs/development/features/workspace-tool-concurrency/preflight.md)与[并发验证方案](../docs/development/features/workspace-tool-concurrency/validation.md)。

`test-quick-input.ps1 -Go go -OutputDirectory .\out\quick-input-validation -Desktop -Cycles 100` 运行隔离快捷输入测试：真实跨进程冲突、Ctrl+Alt+J 派发/录制/去重、WebView2 草稿/主题/来源保护，以及显式选择的 100 次资源归还。默认不执行成本循环，未选择 Desktop 时原生用例明确跳过；不调用模型。`test-installer-webview2.ps1` 支持 PowerShell 5.1/7，用 mock 验证共享 Runtime 复用与安装失败边界，不改变系统。详细前提和生成物见[快捷输入验证](../docs/development/features/global-hotkey-quick-input/validation.md)。

`build-icons.ps1` 从 [透明 PNG 源](../internal/desktop/assets/README.md) 生成多尺寸应用/托盘 ICO；修改 PNG 后须先显式运行该脚本并保存更新后的 ICO。`build.ps1` 编译时嵌入现有托盘 ICO，随后调用 `set-executable-icon.ps1`，用 Windows 资源 API 给节点和启动器嵌入现有应用 ICO；不要求额外资源编译器或运行时。`test-icon-resources.ps1` 验证透明度、ICO 帧与可执行文件资源往返，生成用于人工检查的尺寸预览，支持 Windows PowerShell 5.1 和 PowerShell 7：

```powershell
powershell.exe -NoProfile -File .\scripts\test-icon-resources.ps1 -Go go -OutputDirectory .\out\desktop-icons
powershell.exe -NoProfile -File .\scripts\test-installer-desktop.ps1 -OutputDirectory .\out\desktop-installer
```

`test-installer-desktop.ps1` 用隔离目录替代当前用户桌面和 Startup，实际创建并读取 Windows 快捷方式，覆盖 11 组选择、归属、升级、Unicode 路径、旧包和激活互斥边界；不修改真实桌面或系统启动项。

`test-desktop-launch.ps1` 需要已构建的节点与启动器，创建中文含空格的隔离安装，启动真实基础节点但不配置模型、不打开浏览器：

```powershell
powershell.exe -NoProfile -File .\scripts\test-desktop-launch.ps1 -NodeExecutable <candidate-asterhand.exe> -LauncherExecutable <candidate-AsterhandLauncher.exe> -OutputDirectory .\out\desktop-launch
```

该回归检查并发启动、CLI status、脚本复用、日志追加与登录 token 不泄漏、Web 停止后的进程/锁/端口释放、重启数据保留和端口占用失败。输出目录必须新建；完整安装包仍需 test-install.ps1 和 test-install-paths.ps1。托盘可见性、真实 Explorer 重启、DPI、注销及两台 Windows 验收见 [桌面验证说明](../docs/development/features/windows-desktop-lifecycle/validation.md)。

## 统一发布

`release.ps1` 自动准备 Go、Node 和锁定运行依赖，执行构建、Go/Node 契约与 Windows 安装回归，组装完整附件并上传 GitHub。默认 Draft，公开发布显式选择 Prerelease/Stable。需要已登录的 GitHub CLI；无需手工提供 NodeDistribution/RuntimeRoot。命令、草稿恢复和平台接入契约见 [发布指南](../docs/installation/releases.md)。

`release-prepare.ps1` 负责平台描述和源码/附件摘要；`prepare-release-windows.ps1` 负责 Windows 工具链和依赖准备；`release-github.ps1` 负责上传、回读验证与发布。`test-release.ps1` 验证失败保护，`test-release-download.ps1` 验证公开的单脚本安装。

`test-installer-system-dependencies.ps1` 通过模拟边界检查 VC++ 缺失、复用、升级和失败处理。真正安装时会使用固定 Microsoft 安装器并验证原生模块加载；普通开发机回归应预先具有清单要求的 VC++ 版本，避免在工程测试中触发系统安装。Tailscale 与 VC++ 官方安装器在发布准备阶段均下载校验，但不进入 Release 附件。

`test-installer-release-selection.ps1` 在 Windows PowerShell 5.1 验证固定入口的 Latest、指定版本、预发布版、自定义标签、本地清单与失败保护，GitHub 边界使用可控响应。`test-release-download.ps1 -InstallerPath <candidate-install.ps1>` 可使用本地候选入口安装真实公开包；省略 InstallerPath 时下载 Release 附件中的入口。该回归总是显式选择 Tag，以复现同一发布物。

Windows 命令日志窗口使用同一 AsterhandInputHost.exe 的独立 --log-host 进程模式；现有宿主构建、图标和 manifest 校验同时覆盖快捷输入与日志窗口，测试入口见[托管命令验证](../docs/development/features/managed-local-commands/validation.md)。
