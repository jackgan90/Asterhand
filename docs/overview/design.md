# 全局设计

## 多节点通信演进

A 的界面或助手 → A 的会话客户端 → 同组节点的双向 TLS 信道 → B 的会话服务 → B 的助手及本机能力。旧 route/execute 模型随[任务退役](../development/features/retire-job-service/plan.md)移除。工作和通知由 B 独立持有，A 只收发聊天内容。见[节点 ADR](../node/adr/005-agent-network.md)。

本文描述 Windows 跨节点助手的当前架构。接口与数值由各领域契约定义，验证能力与平台限制见 [支持矩阵](../testing/platforms.md)。

## 本机持续聊天

[本机持续聊天计划](../development/features/local-node-chat/plan.md)与[单节点多角色计划](../development/features/multi-role-system/plan.md)将持续文本会话扩展为“单机单节点多角色”架构。非提权 UI 经受限桥和会话客户端访问节点会话服务，再由独立 runtime 适配器通过单受管 OpenClaw Gateway（`agents.ownership: "explicit"` + `agents.entries`）管理各角色的独立 Agent、工作区与长期记忆；正文权威在目标节点的 harness，agentd 保存角色注册表（`config_version = 2`）、绑定与请求恢复元数据，并通过后端无关的 `RoleMetadataAdapter` 执行三方条件 CAS 元数据防漂移同步。详细契约见[持续会话设计](../assistant/conversations.md)、[ADR-AST-022](../assistant/adr/022-single-node-multi-role-architecture.md)与 [ADR-AST-023](../assistant/adr/023-host-runtime-role-metadata-sync.md)。

聊天轮次按角色槽独立调度（带节点级公平并发上限），与后台命令和编程协作者使用各自的生命周期。[本机助手工具](../assistant/runtime-capabilities.md)按逐角色配置（工具总开关、执行模式与专属信任清单）与成员入站授权的交集裁决；未归档且开启工具的角色在远端仅获聊天许可时保留受限长期记忆，打开执行开关后按该角色本机策略选择工具。

## 系统边界

快捷输入、[自动化公共操作](../automation/design.md)和已授权助手都可发出文本消息。直聊由目标节点运行模型。Agent 委派只发送委托文本和必要的会话标识。受托节点在自己的工作区使用自己的运行时和凭据。

## 组件职责

本地快捷命令还支持[静态脚本图](../executors/script-graphs.md)：主进程管理一张图的一次运行和各节点的独立执行身份，按依赖和有界名额启动受管脚本。图运行与远端持久任务和模型会话分离，失败停止及日志归本机运行管理器。

| 组件 | 职责 |
|---|---|
| Asterhand 核心装配根（`internal/app`） | 装配核心服务与正交子组件（停机准入协调器 `shutdownCoordinator`、Web 会话池 `webSessionStore`、诊断协调器 `probeCoordinator`、命令选择器与批处理跟踪器），承担节点身份、HTTP/Peer 路由、公共自动化适配与权限边界 |
| 多角色领域服务（`internal/roles`） | 独立的单节点多角色 CRUD、归档/恢复、L1 静态配置门禁协调、宿主↔运行时元数据漂移对账、快捷输入默认角色记忆及可恢复硬删除状态机（零 UI/Web/desktop/顶层 automation 依赖） |
| Windows 启动器（AsterhandLauncher.exe） | 读取当前安装记录，串行启动或复用节点，确认健康后打开 Web 并退出 |
| 节点内置托盘 | 当前用户桌面的状态、Web 与日志入口，和节点同生命周期的停止操作 |
| 本机快捷输入与独立 GUI 宿主 | 父进程 `internal/quickinput` 控制器持有本地快捷键配置、路由与原生内存草稿，托盘线程注册热键；独立非提权 `AsterhandInputHost.exe`（`cmd/asterhand-input-host` → `internal/inputhost`，零父级业务包依赖）经 `internal/webviewhost` 通用 STA/WebView2 内核分别承载快捷输入、`internal/capture`、`internal/recording`、`internal/logwindow` 与 `internal/noticehost`，通过有界 `hostipc` 与线缆包同步；同目录配套助手可执行物均经平台层 `internal/platform/bundleverify` 统一完成清单/摘要核验与进程创建期读锁守卫；见[宿主隔离 ADR](../installation/adr/007-quick-input-process-isolation.md) |
| 独立媒体解码进程（AsterhandMediaDecoder.exe） | 由 `cmd/asterhand-media-decoder` 与零内部依赖内核 `internal/mediadecoder` 构成的短生命周期子进程，承接 DDS、OpenEXR、Radiance RGBE 与 TGA 的检查、预览、像素取样与模型视觉输入渲染，通过 `bundleverify` 校验、60 秒超时及 Windows 1 GiB 内存上限 Job Object 与节点主进程隔离，避免重型第三方纹理解码库与浮点堆峰值进入 `asterhand.exe` |
| OpenClaw | LLM 工具循环、会话、自然语言、运行时 skills/memory |
| OpenClaw 执行适配器 | 会话和请求映射、工具调用、流式回复与生命周期核对 |
| 受限本机工具 | 按当前节点的配置校验参数、路径与执行权限 |
| 本地快捷命令 | 本机注册库、按命令 ID/修订校验的受限桥及普通用户独立脚本启动；与模型回复分离，见[本地命令设计](../executors/local-commands.md) |
| Web | 节点管理、工作区与配置向导，静态资源随服务分发 |
| SQLite | 各节点自己的会话绑定、成员表与本地权限、回信和去重记录 |
| 本地产物目录 | 文件或报告，通过授权 artifact ID 读取 |
| 环境准备 | 安装器下载校验组件后退出；用户随后启动、配置与诊断 |

Go 是核心服务语言，运行节点使用预编译程序，无需安装 Go。SQLite 使用纯 Go 驱动 modernc.org/sqlite 1.61.0，Go 1.27.3，Web 为原生 ES module；Windows 10+ x64 为安装器门槛，实际测试 OS 见平台矩阵。进程和路径行为使用窄 OS adapter。

Windows 桌面图标、原 start.ps1 和可选登录后启动共享固定启动器。托盘直接属于节点进程，桌面图标的创建选择不影响它。正常退出由独立停机准入协调器（`shutdownCoordinator`）在统一原子锁序下先依次核验活跃工作及命令、聊天与 Worker 的 `BeginStop` 停机准入链，待全部子系统同意停机后才置 `stopping` 并调用 `requests.stop()` 停止接收新请求，随后取消本机执行并等待持久化与进程清理；远端已启动的后台工作继续。实现和支持边界见 [安装设计](../installation/design.md) 与 [桌面入口决策](../installation/adr/004-desktop-launcher-and-tray.md)。

全局快捷输入默认 Ctrl+Alt+J，通过现有 Web 独立设置，只保存到本机节点数据目录。浮层使用随包资源和受限原生桥，草稿与待发正文保留在进程内存，已接收的聊天正文由会话运行时持久保存。从桌面呼出空白快捷输入时默认定位上次选中的本机活跃角色（`last_local_role_id`，缺失或归档时回退 `default`），`@` 统一按 `角色名(节点名)` 选择本机或同组节点的活跃角色，继续对话沿用原目标。会话列表聚合双向与同节点委派话题，已读和审批独立。`/` 单行输入进入本地命令搜索，由用户确认后独立启动预注册脚本，不经过模型。面板初始化、注册冲突与渲染故障独立降级，节点服务继续；线程和恢复契约见 [快捷输入宿主决策](../installation/adr/006-global-hotkey-input-surface.md)，命令启动边界见[本地命令决策](../executors/adr/002-local-command-launch-boundary.md)。

## 状态权威

B 保存原会话与工作记录，命令与 Worker 完成时回信。A 始终沿原成员关系读取会话，失联后不自动重发。发起方停止当前模型回复不会终止已经启动的命令。已接收执行请求的处理遵守 B 本机的队列、冲突检查和审批规则。用户可以在 B 或获准的发起设备 A 对本次操作作出决定，见[会话与审批决策](../assistant/adr/021-conversation-workspace.md)。

## 协议与部署

跨设备通过系统 Tailscale 组网和固定证书 HTTPS 通信。每台节点最多加入一个[节点组](../node/design.md)。Peer v4 区分发现与申请、全量成员表同步和业务访问，关系替换后旧会话保留原归属。开发环境以三进程回环网络验证相同协议。管理 Web 仅在本机开放，OpenClaw 管理端点留在适配器内。新节点默认关闭组网。开发组用独立端口和数据目录在回环上验证相同协议，详见[节点设计](../node/design.md)。

## 安全与扩展

LLM 提出工具调用，目标节点校验权限；角色指令不构成权限控制。路径、工具和审批需在执行处校验。

编程协作者通过各自的执行器契约接入，按本机配置启用。

将模型选择（provider/model/credential_ref/endpoint）、agent Runtime adapter（执行/能力/发现/诊断）和安装 bundle（单一清单/锁/升级验证）分开。首版仅实现 DeepSeek/OpenClaw；新增 provider 或 Hermes 通过各自 adapter 接入，会话与节点协议独立。见 [ADR-AST-003](../assistant/adr/003-provider-runtime-bundle-boundaries.md)。

将公共配置改为按 runtime ID 隔离的选项 JSON，并由适配器声明受保护目录。安装包采用通用组件与目标描述，公共流程只分派描述，不按具体模型或 agent 名称判断；旧配置的厂商名称只留在兼容迁移器。见 [ADR-AST-004](../assistant/adr/004-provider-neutral-public-flows.md)。

## 相关领域

[节点](../node/design.md) · [任务](../tasks/design.md) · [助手](../assistant/design.md) · [执行器](../executors/design.md) · [Web](../web/design.md) · [安装](../installation/design.md) · [测试](../testing/design.md)

## 首版部署与实测

Windows 包含 Go 1.27.3 编译产物、Node 24.22.1、OpenClaw/provider 2026.10.7；纯 Go SQLite 驱动 modernc.org/sqlite 1.61.0。浏览器只连接本机，跨设备通信通过 Tailscale 上的独立 TLS API。用户批准的 Tailscale 引导见 [ADR](../node/adr/002-tailscale-connectivity.md)。

工程验证在本机独立进程上进行。正式跨机的模型、记忆和委派链路按[人工验收](../testing/acceptance.md)在用户部署后核对。
