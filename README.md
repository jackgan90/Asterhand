# Asterhand · 星伴

本地命令统一使用脚本图，可按命令开启多实例执行，日志按实例独立查看；实现与验证见[统一命令计划](docs/development/features/unified-command-runs/plan.md)。

A personal agent system across your devices.

[统一自动化、CLI 与 MCP](docs/automation/usage.md)已实现并通过用户验收，覆盖命令图、运行日志、聊天、普通设置及未保存草稿。用户在外部客户端指定操作，Asterhand 保留原有界面；密钥、认证等管理继续使用人工入口。交付范围与验证说明见[功能计划](docs/development/features/agent-automation/plan.md)。

在快捷输入或聊天的单行开头键入 `@` 选择助手，就能跟另一台设备上的助手长期聊天。也可以让本机助手把一条消息交给对方。对方自己安排执行，完成后往原对话回信。开发时双击 [dev-nodes.cmd](dev-nodes.cmd) 在本机启动两套隔离节点，三节点回归可运行 `pwsh -NoProfile -File ./scripts/test-dev-nodes.ps1`，详见[开发与测试](scripts/README.md)。

## 能力与支持范围

- [Windows 本地录屏](docs/web/screen-capture.md#本地录屏)。用截图快捷键（默认 Ctrl+Alt+S）或聊天剪刀框选，点摄像机图标即可录制。支持 MP4 30/60/120 FPS、GIF、指针高亮、麦克风和系统声音混录、暂停、回看、复制与另存。无需连接模型。

- Windows x64 完整节点：Go 节点服务、SQLite、OpenClaw + DeepSeek 和统一 Web。
- 快捷输入默认本机新问题。快捷输入和聊天共用输入语法，`/` 查找命令，`@` 选择助手。“会话”汇集本机及同组设备来往的话题，支持未读、草稿和待审批直达。允许聊天即支持会话历史、停止当前回复和目标助手的长期记忆。新开执行默认允许你从发起设备审批本次操作，可在执行设备的成员设置单独关闭。
- Tailscale 节点组支持任一在线成员批准新设备加入。默认允许聊天，可按方向开启执行操作。对方的模型、记忆和本机授权始终由所在节点管理。
- Windows 原生启动入口与系统托盘；桌面图标与登录后静默启动可选创建，可在管理中心「设置 → 通用」及 CLI/MCP 运行期切换。托盘默认打开本节点的管理中心，`asterhand open --browser` 可显式使用浏览器。
- Windows 全局快捷输入：默认 Ctrl+Alt+J 呼出多行文本面板，支持两种内置主题；在 Web「节点设置 → 快捷输入」自定义组合、检查占用并持久保存本机设置。
- [本地快捷命令](docs/executors/local-commands.md)：在 Web 注册 bat/cmd/ps1，在快捷输入中用 `/` 按英文名或别名搜索并启动；统一脚本图与可选多实例、独立日志窗口、强制停止与可选超时，无需模型配置。
- [本地脚本图](docs/executors/script-graphs.md)：命令可关联可编辑 DAG，按依赖串行/并行运行本机脚本；任一步骤失败停止整图，日志窗口支持合并输出、运行节点自动分屏和固定多选，每屏可独立翻页。
- 每个节点使用自己的凭据和工作区；Windows 使用当前用户 DPAPI 保护秘密，节点间使用 TLS 与固定证书。
- 后台工作由目标节点的本机命令和编程协作者承接。等待构建期间可继续聊天和发起新的请求，停止一轮回复不取消已启动的后台工作。

版本与支持边界见 [平台矩阵](docs/testing/platforms.md)。当前只发布 Windows 完整包；Linux/macOS 保留扩展接口，手机远程访问尚未验证。Web 默认只绑定本机 loopback，在各自设备打开。

## 安装与使用

复制以下一行到 PowerShell，自动从仓库[固定安装入口](https://raw.githubusercontent.com/jackgan90/Asterhand/main/install.ps1) 下载并执行安装器，默认安装最新稳定 Release：

~~~powershell
irm https://raw.githubusercontent.com/jackgan90/Asterhand/main/install.ps1 -ErrorAction Stop | iex
~~~

`irm` 下载脚本，`iex` 在内存中执行，无需手动保存文件。指定版本或标签的一行命令见 [安装指南](docs/installation/quickstart.md)。版本必须已公开发布；没有稳定版时，可显式选择已发布的预发布版。

脚本解析目标后下载同一标签的完整包，包含 Node.js、OpenClaw 和模型插件，并补齐 Microsoft VC++ x64 运行库与 WebView2 Runtime。Tailscale 为可选跨设备组件，默认跳过；需要跨设备聊天或协作时可显式传入 `-InstallTailscale` 安装。安装可选择创建桌面图标，也可显式传入 `-DesktopShortcut Create` 或 `Skip`；完成后退出，不启动节点、不要求模型凭据或网络登录。用户随后双击桌面图标，或运行安装目录的 `AsterhandLauncher.exe` / `start.ps1`，即可直接使用本机聊天、快捷命令与多 Harness 协作。需要跨机协作时，先让两台设备加入同一 Tailnet，再在两端 Web 启用设备互联，在首台设备上点“创建或加入节点组”建组。其他设备选择发现的组申请加入，任一在线成员在首页批准即可。每台设备最多加入一个组，退出或移出后重新加入须重新授权。升级到 Peer v4 需同时更新所有节点并重新建组，旧配对和远端回信书签会清除。模型凭据和本机工具按需要配置，保存后可直接使用，模型与工具测试为可选诊断。桌面选择、旧包兼容和本地包模式见安装指南。

在 A 的快捷输入中直接选择 B 开始聊天。需要 B 执行工作时，在 B 上为 A 开启“允许执行操作”，并确认 B 已配置对应的命令或编程协作者。完整步骤见 [安装、升级与诊断](docs/installation/quickstart.md)。

## 开发

工具链版本以 [依赖清单](packaging/dependencies.json) 为准。运行 `go test ./...` 和 `go vet ./...`；完整构建、依赖升级和验证入口见 [脚本指南](scripts/README.md)、[依赖维护](packaging/upgrade.md) 和 [测试指南](tests/README.md)。

统一发布入口为 `scripts/release.ps1`，自动准备依赖、构建验证并上传 GitHub 草稿。公开测试版或正式版使用显式发布模式；命令、恢复方式与平台扩展契约见 [发布指南](docs/installation/releases.md)。

本机验收改动时，双击根目录 [install-local.cmd](install-local.cmd)：默认快速构建当前应用并复用安装目录内的固定运行时，省去重复复制依赖、打 ZIP 和解压；源码未变且应用产物有效时复用构建。检查成功后正常退出在线节点，安装后启动并核对源码摘要、打开管理中心。覆盖保留原数据目录和实际桌面图标状态。完整安装验收使用 `install-local.cmd -Mode Full`，依赖损坏使用 `-RepairDependencies` 重新准备。需要 PowerShell 7；首次准备需要联网，详见[本地安装](scripts/README.md#本地一键安装)。

[开发规范](AGENTS.md) · [文档导航](docs/README.md) · [需求](docs/overview/requirements.md) · [架构](docs/overview/design.md) · [路线图](docs/development/roadmap.md)

源码：[jackgan90/Asterhand](https://github.com/jackgan90/Asterhand)。项目采用 [MIT License](LICENSE)，分发时保留第三方许可与 NOTICE。提交、推送和二进制发布分别执行，发布状态以仓库记录与 Release 为准。
