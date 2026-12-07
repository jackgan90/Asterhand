# 全局设计

本文描述 Windows 跨节点助手的当前架构。接口与数值由各领域契约定义，验证能力与平台限制见 [支持矩阵](../testing/platforms.md)。

## 本机持续聊天

[本机持续聊天计划](../development/features/local-node-chat/plan.md)将快捷输入扩展为当前节点默认助手的持续文本会话，当前源码已接入。非提权 UI 经受限桥和会话客户端访问节点会话服务，再由独立 runtime 适配器管理持久会话；正文权威在目标节点的 harness，agentd 保存绑定与请求恢复元数据。详细契约见[持续会话设计](../assistant/conversations.md)。

会话、轮次和任务分离，聊天准入不占原任务槽。未设置权限时默认使用[受控本机助手工具](../assistant/runtime-capabilities.md)，只读工具可直接读取非敏感本机路径，写入和记忆使用工作区。用户可在设置中关闭工具，当前聊天连接本节点；统一目标和可替换通信保留未来 harness、多角色、单机多节点和远程聊天边界。未来远程读取由目标节点授权，不复制全网会话。以下章节继续描述当前已实现架构。

## 系统边界

[自动化公共操作](../automation/design.md)在现有领域服务之上提供 CLI/MCP，命令图、会话、任务和设置与人类入口共享业务规则。节点拥有执行与持久数据；客户端只通过已授权的本机连接调用。按[统一操作 ADR](../automation/adr/001-shared-operations.md)扩展本机脚本入口，现有 peer 任务能力不随之扩大。

```text
浏览器 → Asterhand A Web/API → OpenClaw A（DeepSeek）
                               ↓ 提交工具
                         Asterhand A 发送队列
                               ↓ 版本化 HTTPS
                         Asterhand B 持久任务服务
                               ↓ 执行适配器
                         OpenClaw B（DeepSeek）
                               ↓ 受限工具
                         B 授权目录内的文件

A / B 页面 ← B 权威任务、事件、交互、结果
```

A 的助手理解意图并提交结构化目标；B 的助手在 B 上完成已接收任务。两者通过任务边界协作，不复制会话、不维持同步 RPC 执行链。运行时工具与生命周期能力必须通过真实调用验证。

每台完整 Windows 节点运行相同组件。当前发布只启用 Windows x64，Linux/macOS 通过平台注册表预留，尚未接入正式安装。FakeExecutor 只用于测试，不暴露为产品能力。

## 组件职责

本地快捷命令还支持[静态脚本图](../executors/script-graphs.md)：主进程管理一张图的一次运行和各节点的独立执行身份，按依赖和有界名额启动受管脚本。图运行与远端持久任务和模型会话分离，失败停止及日志归本机运行管理器。

| 组件 | 职责 |
|---|---|
| Asterhand 核心服务（asterhand.exe / asterhand） | 身份、配对、任务、持久事件、交互、取消、恢复、产物引用 |
| Windows 启动器（AsterhandLauncher.exe） | 读取当前安装记录，串行启动或复用节点，确认健康后打开 Web 并退出 |
| 节点内置托盘 | 当前用户桌面的状态、Web 与日志入口，和节点同生命周期的停止操作 |
| 本机快捷输入 | 主进程控制器持有本地快捷键配置和原生内存草稿，托盘线程注册热键；独立非提权 UI 进程内的 STA 承载 WebView2 文本浮层，通过有界 IPC 同步；见[宿主隔离 ADR](../installation/adr/007-quick-input-process-isolation.md) |
| OpenClaw | LLM 工具循环、会话、自然语言、运行时 skills/memory |
| OpenClaw 执行适配器 | job/attempt 与会话映射、事件和交互转换、生命周期核对 |
| 受限本机工具 | 参数与路径校验、文件操作和真实结果，不接受任意 shell 字符串 |
| 本地快捷命令 | 本机注册库、按命令 ID/修订校验的受限桥及普通用户独立脚本启动；与模型和任务执行槽分离，见[本地命令设计](../executors/local-commands.md) |
| Web | 统一聊天、节点、任务页与配置向导，静态资源随服务分发 |
| SQLite | 各节点自己的任务、attempt、队列、事件、交互和去重记录 |
| 本地产物目录 | 文件或报告，通过授权 artifact ID 读取 |
| 环境准备 | 安装器下载校验组件后退出；用户随后启动、配置与诊断 |

Go 是核心服务语言，运行节点使用预编译程序，无需安装 Go。SQLite 使用纯 Go 驱动 modernc.org/sqlite 1.61.0，Go 1.27.3，Web 为原生 ES module；Windows 10+ x64 为安装器门槛，实际测试 OS 见平台矩阵。进程和路径行为使用窄 OS adapter。

Windows 桌面图标、原 start.ps1 和可选登录后启动共享固定启动器。托盘直接属于节点进程，桌面图标的创建选择不影响它。正常退出先关闭任务接收，再取消本机执行并等待持久化与进程清理；远端已持久接收的任务继续。实现和支持边界见 [安装设计](../installation/design.md) 与 [桌面入口决策](../installation/adr/004-desktop-launcher-and-tray.md)。

全局快捷输入默认 Ctrl+Alt+J，通过现有 Web 独立设置，只保存到本机节点数据目录。浮层使用随包资源和受限原生桥，草稿与待发正文保留在进程内存，已接收的聊天正文由会话运行时持久保存。普通文本进入本机持续聊天；`/` 单行输入进入本地命令搜索，由用户确认后独立启动预注册脚本，不经过模型或任务执行槽。面板初始化、注册冲突与渲染故障独立降级，节点任务服务继续；线程和恢复契约见 [快捷输入宿主决策](../installation/adr/006-global-hotkey-input-surface.md)，命令启动边界见[本地命令决策](../executors/adr/002-local-command-launch-boundary.md)。

## 状态权威

- B 对已接收 job 的归属、attempt、终态和交互拥有权威。
- A 的远端视图是带更新时间的缓存；失联不能改写 B 的任务状态。
- runtime 管内部工具循环，Asterhand 管 job 启动、取消、重试；两层不能独立重试同一工作。
- 文件变化由工具证据确认，不只依赖模型回复。
- 人工验收独立于执行结果和机器验证。

## 协议与部署

先实现版本化 HTTP + SSE，HTTPS 与独立 peer 凭据；不宣称 A2A 兼容。浏览器使用人类用户会话。OpenClaw 管理接口保留本机内部，认证由执行适配器管理。

使用 LAN / 可选 Tailnet，无固定业务中心。新节点默认纯本地运行（不开启跨节点端口）；需要跨设备协作时，浏览器证书信任与网络部署在 [节点设计](../node/design.md) 限定并实测，不自建 NAT 穿透，任何跨节点监听或 Tailscale 异常均不阻断本机启动。

每节点初始只允许一个有副作用的执行任务，并独占对应授权工作区；查询和进度读取不占执行槽。自动继续委派深度为零，远端执行不自动派生跨节点任务。

## 安全与扩展

LLM 提出工具调用，目标节点校验权限；角色指令不构成权限控制。路径、工具和审批需在执行处校验。

未来 coding harness 通过执行契约接入，各自能力可不同。首版只定义服务于实际需求的契约，不提前实现任意插件框架。

将模型选择（provider/model/credential_ref/endpoint）、agent Runtime adapter（执行/能力/发现/诊断）和安装 bundle（单一清单/锁/升级验证）分开。首版仅实现 DeepSeek/OpenClaw；新增 provider 或 Hermes 通过各自 adapter 接入，任务与节点协议保留。见 [ADR-AST-003](../assistant/adr/003-provider-runtime-bundle-boundaries.md)。

将公共配置改为按 runtime ID 隔离的选项 JSON，并由适配器声明受保护目录。安装包采用通用组件与目标描述，公共流程只分派描述，不按具体模型或 agent 名称判断；旧配置的厂商名称只留在兼容迁移器。见 [ADR-AST-004](../assistant/adr/004-provider-neutral-public-flows.md)。

## 相关领域

[节点](../node/design.md) · [任务](../tasks/design.md) · [助手](../assistant/design.md) · [执行器](../executors/design.md) · [Web](../web/design.md) · [安装](../installation/design.md) · [测试](../testing/design.md)

## 首版部署与实测

Windows 包含 Go 1.27.3 编译产物、Node 24.22.1、OpenClaw/provider 2026.10.7；纯 Go SQLite 驱动 modernc.org/sqlite 1.61.0。浏览器只连接本机，跨设备通信通过 Tailscale 上的独立 TLS API。用户批准的 Tailscale 引导见 [ADR](../node/adr/002-tailscale-connectivity.md)。

每次输入经 A 的 route attempt，再由选定节点持久接收 execute attempt；OpenClaw 使用一次性 agent exec 运行。状态查询来自 SQLite，取消使用 OS 进程树控制，重启进入人工核对。尚未提供 runtime 原生 resume、远端审批与手机远程登录，具体限制见 [平台矩阵](../testing/platforms.md)。
