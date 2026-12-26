# 助手设计

[通用文件附件](conversations.md#通用文件附件)沿用图片的所有者、队列和归档清单。普通文件使用独立的分块传输，消息只附带元数据。角色可在已授权的轮次中按会话内 ID 将原件复制到自己的工作区，后续读写和脚本只处理工作副本。发送文件本身不授予工具权限。

[截图与编辑副本](conversations.md#截图入稿与转发)由发起节点处理取景和编辑，用户确认的合成图走既有附件暂存、质量选择与发送能力检查。目标角色只在发送时取得附件。会话适配器、委派协议和图片生成服务无需感知桌面宿主。

当前实现：OpenClaw 2026.10.7、对应 DeepSeek provider、Node.js 24.22.1；默认 `deepseek/deepseek-flash`。精确来源和摘要见 [依赖清单](../../packaging/dependencies.json)。

## 持续会话路径

自动化客户端通过同一 `conversation.Service` 访问本机及已配对节点的角色（含 `roles_list/get/create/patch/archive` 与多角色 `conversations_*`/`node_chat_*`），复用原操作身份、逐角色队列和原生收据。快捷聊天草稿通过[编辑器接口](../automation/draft-handoff.md)续改并延续原自动化主体授权边界。

[持续会话设计](conversations.md)是本机与跨节点多角色持续会话的数据、运行时与恢复契约权威，关联 [ADR-AST-005](adr/005-conversation-runtime-and-transport-boundaries.md)、[ADR-AST-022](adr/022-single-node-multi-role-architecture.md)与 [ADR-AST-023](adr/023-host-runtime-role-metadata-sync.md)。

独立会话服务位于 `internal/conversation`（按 `roleSlot` 隔离并发槽并受节点级公平并发上限约束），运行时适配器位于 `internal/executor/conversation*.go`。首个实现采用单受管 OpenClaw Gateway（`agents.ownership: "explicit"`、`agents.defaults.systemAgent` 与 `agents.entries`）托管本节点全部角色，各角色独立维护原生 Agent、工作区、记忆库、可选模型覆盖与工具策略；正文和上下文保存在其独立持久目录，节点保存角色注册表（`config_version = 2`）、会话绑定、请求恢复元数据、元数据防漂移对账状态（`role-sync`）与独立的后台结果消息。管理命令保持关闭。模型配置与工具诊断独立，纯聊天无需设置文件目录。

UI 经受限 IPC 访问会话服务，不接触 Gateway 凭据或厂商协议。公共层显式区分节点、角色、会话与轮次，全界面统一以 `角色名(节点名)` 呈现交互对象。锁定运行时的多角色预检验实见[M0 预检说明](../development/features/multi-role-system/preflight.md)。

## 角色选择、元数据防漂移与设备授权

快捷输入空白唤起时定位上次选中的本机活跃角色（`last_local_role_id`，缺失或归档时回退 `default`），`@` 统一按 `角色名(节点名)` 选择本机或配对节点的活跃角色。会话列表按话题聚合本机、同节点委派与跨节点双向记录（已归档角色的历史经授权的历史目标索引只读发现，不进入 `@` 发送菜单），继续原话题时沿用原角色和执行设备。见[会话窗口与人工确认](adr/021-conversation-workspace.md)与[单节点多角色架构](adr/022-single-node-multi-role-architecture.md)。

宿主 `config.json` 是角色配置的唯一权威，独立于后端运行时私有文件；OpenClaw 2026.10.7 原生占位符归一化沉淀在零内部依赖叶子包 [internal/roleidentity](../../internal/roleidentity/placeholder.go)，供 `internal/config` 名称校验与 `internal/executor` 文档解析共同复用，并由 `internal/archcheck` 永久禁止 `internal/config` 反向依赖 `internal/executor`。运行时适配器层提供后端无关的 `RoleMetadataAdapter` 接口（初版同步 `name` 字段，支持扩展）及统一 `ReconcileRoleMetadata` 三类操作（`auto_reconcile` / `adopt_backend` / `keep_host`），[RoleMetadataCoordinator](../../internal/executor/role_metadata.go) 按缓存命中、读取降级、三路分类、自动回写与修订 CAS 阶段组织，通过类型化名称基线（`NameBaseline`）与条件 CAS 写回防止宿主配置与 OpenClaw `IDENTITY.md` 发生漂移。检测到后端改名或冲突时执行显式人工确认，不静默覆盖宿主配置；详见 [ADR-AST-023](adr/023-host-runtime-role-metadata-sync.md)。

直接选择远端或本机角色时，发起端使用[节点协议](../node/design.md)或本机服务访问目标角色，目标节点负责会话、模型调用、该角色记忆与工具执行。具备权限的角色可通过 `nodes_list` 与 `node_chat_send` 向同节点其他活跃角色或配对节点活跃角色发起单跳委派（`delegation_depth = 1`，禁止本机自委派），受托轮次不得再次列举或转派；同节点本地委派回信由本机回信循环独立协调，不依赖 `PeerListen`。

设备配对后默认允许聊天，跨节点有效工具权限由配对开关与目标角色自身配置按 4 行矩阵求交，撤权遵循 5 行分级契约；权限变更由本机用户处理。对端缓存只用于展示，模型输出、原生身份文件与请求正文不能更改权限或工程治理规则。旧文件任务、路由和回调插件中的派单能力按[退役方案](../tasks/design.md)退出。

## 本机诊断

仅单独的模型检查使用一次性 `agent exec` 进程、专用配置与临时回调令牌。插件只注册无副作用的 `asterhand_probe`。持续聊天和后台工作由各自服务管理。

## 配置与凭据

用户在本机设置页输入 DeepSeek key。Windows 使用当前用户 DPAPI；数据目录 ACL 仅该用户和 SYSTEM。页面只返回 has_key。key 仅注入对应 runtime 子进程环境，不写入对话或 OpenClaw JSON；错误输出做脱敏。A、B 各自配置，配对不传 key。

模型凭据按需配置，基础节点、设置和设备配对不依赖凭据。保存设置不触发模型请求；聊天和模型检查在使用时检查本地必要配置，直接执行真实请求。运行时和外部 API 的在线错误由该请求返回。

`ModelVerified` 只表示当前配置的手动工具诊断通过，配合持久诊断状态及原成功摘要区分未测试、通过、失败和过期；执行中状态属于当前进程。有效执行配置变化使诊断过期，名称和网络设置保留诊断。点击可选测试才通过真实模型调用 `asterhand_probe`，收到回调且完整执行成功后记录通过。诊断失败或过期不作为聊天的准入门槛。设计取舍见 [按需配置决策](adr/009-on-demand-model-readiness.md)。

### 模型 provider 边界

`internal/llm.Provider` 提供 Describe/Validate，`Selection` 包含 provider、model、credential_ref 和可选 endpoint。当前唯一实现为 DeepSeek，仅接受清单中的三个模型；自定义 endpoint 尚未实现，传入时明确拒绝。Web 从设置 API 返回的 provider/runtime 描述生成选项，不维护另一份硬编码模型列表。

配置保存为 `llm` 与 `agent_runtime`。读取旧 flat `model` 时归一化为 DeepSeek/OpenClaw，保留模型 ID、节点身份和 DPAPI 文件，下一次保存去掉旧字段。凭据引用是受限标识符，不是路径；`deepseek` 仍对应原有 deepseek.secret。通用凭据存储支持分开替换、删除；选择 provider 不会复制另一 provider 的凭据。设置 API 只返回 has_key，不返回明文。

provider 描述不执行模型调用。OpenClaw 的 provider bridge 把选择转换为插件 ID、插件路径及环境变量；其他 agent 需提供自己的转换。模型 key 只在 adapter 内读取并注入子进程。当前 adapter 对 final/error/stderr 中已知 key 和回调 token 脱敏。

诊断成功记录绑定源码摘要、依赖清单摘要和有效执行配置摘要（runtime ID、LLM Selection、该 runtime 的选项）。新候选、自动路径迁移或有效配置变化使旧成功记录过期；缺少执行摘要的旧记录也按过期处理。成功手动测试后重新绑定，不影响正常使用。发布验证仍显式运行 probe 并核对正在运行节点的源码摘要，防止用旧程序验证新源码。

扩展步骤见 [边界 ADR](adr/003-provider-runtime-bundle-boundaries.md)。首版仍只交付 DeepSeek + OpenClaw，其他 provider 和 Hermes 尚未实现或验证。

收口公共流程：新节点默认模型/runtime 从包描述读取；runtime_options 按 runtime ID 隔离，由适配器解析。公共 CLI、设置目录保护、安装准备和包诊断不出现具体提供者选择分支；专用 API 和环境变量只位于 adapter/bridge。历史 OpenClaw flat 字段单独兼容迁移，不改变凭据字节或节点身份。见 [ADR-AST-004](adr/004-provider-neutral-public-flows.md)。

Linux 密钥层为权限受限本地文件，未宣称加密；当前 Linux 基础包不含助手运行时。按 [助手验证方法](../development/features/windows-assistant/validation.md) 区分工程测试和真实双机验收。

## 功能配置与诊断状态

executor 层统一提供 `capabilities.chat` 与 `capabilities.probe`，各自包含 available/code/detail。available 表示必要本地配置齐全，不承诺 API 在线。检查只读当前配置、凭据及少量安装文件，不启动 Node/OpenClaw 或模型请求。聊天不依赖可选诊断插件。

保存名称、公布地址或监听地址保留诊断；模型选择、凭据写入/删除、运行时实际变化撤销旧 passed。重启保留诊断失败/过期的状态，失败详情只在当前进程展示，避免持久化运行时错误内容。旧 `ready` 字段继续表示手动诊断通过，新入口读取能力字段。详见 [功能计划](../development/features/on-demand-model-readiness/plan.md)。

## 本机工具能力

[能力设计](runtime-capabilities.md)定义多角色持续会话的逐角色工作区授权、原生工具适配、出站、文件版本与恢复。每个角色独立维护工具总开关、执行模式（`standard`/`turbo`）与专属信任清单，物理工作区按角色隔离；会话适配器按角色有效模型派生 `modelHasVision` 并传给该角色工作区上下文。纯文本模型仍可提取 PDF 文本、读取图片元信息，需要视觉时收到 `model_no_vision`。工具总开关关闭或角色已归档时有效工具集为空。会话正文与原生工具结果由 Gateway 按 Agent 保存，节点侧只保存有界活动和文件修改日志。公共聊天历史保留工具活动、有界目标摘要与状态，图像字节供原生模型上下文使用。工具授权由节点与角色配置裁决，模型提示词、原生身份文件、对端描述和外部自动化凭据均不能扩大这一授权。

Asterhand 本机持续聊天面向单机个人用户，日常查看文件时可直接读原位置。遇到尚未明确外部路径范围的只读或信息获取工具，参考 Claude Code、Codex CLI、OpenClaw 和 Hermes Agent 的使用场景，默认允许访问普通本机路径，并针对明确的风险限制目标。实现和审校均以[个人助手本机只读访问决策](adr/017-host-readonly-filesystem-access.md)为准。

`read_file`、`list_dir`、`search_files`、`read_pdf` 和 `read_image` 在按需询问与极速免审下使用同一套读取规则，支持盘符绝对路径、`~/` 和工作区相对的 `../`。Go 将外部目标登记为 `HostReadRoot`，按 `DefaultProtectedDirs` 拦截敏感路径，并用 Windows `GetFinalPathNameByHandle` 验证最终路径及封存身份。普通硬链接和 OneDrive 云目录可用。工作区内目标继续参与原有读写调度。写入、记忆和公共工作区操作仍受工作区授权约束，两种执行模式用于裁决 `exec_command` 对外部目录和系统能力的访问。见[本机只读访问和路径验证](runtime-capabilities.md#本机只读访问和路径验证)。

联网调用由 Go 工作区服务执行。网页抓取强制直连公网，搜索只连接固定服务或用户保存的 SearXNG 实例。OpenClaw 插件使用公开 SDK 清洗并包装外部内容，模型只将其作为参考数据。搜索服务、地址与版本化 DPAPI 密钥经独立人工入口提交，发布后由下一次调用读取，Gateway 保持复用。见 [ADR-AST-015](adr/015-brokered-chat-web-tools.md)。

共享服务位于 `internal/workspace`（按共享契约包 `contract` 与彼此隔离的 `exec`、`web`、`media`、`platformbridge`、`transport` 五个功能子包组织，并与 OpenClaw 插件共用 `normalize-rules.json` 参数规则），跨平台脚本沙箱后端位于 `internal/platform/sandbox`，会话通过可选 WorkspaceRuntime（含即时模式/信任规则更新与待确认提醒回调 `WorkspaceTrustRuntime`）取得能力；UI、CLI、MCP 和原生文件桥使用同一修改、修订、执行调度及恢复规则。工作区文件 I/O 检查不安全路径和链接，同卷重命名发布后恢复工作区继承 ACL，未知修改阻止后续写入直到显式核对。常规脚本由 Go 服务经独立 `execManager` 在清理环境与内核写隔离下经纪启动并受 Turn 级 Job Object 约束；对受控提权调用与 `turbo` 极速免审路径，Go 服务端按严格五层规则与 `TOCTOU` 校验后以非提权普通用户 `OrdinaryToken()` 配合具名 JobObject 执行，任何工具轮次在原生终态、脚本子进程树并行排空、`sandbox-temp` 配额清理与工作区对账完成前保持占用，停止保留已经产生的文件。
