# 助手设计

当前实现：OpenClaw 2026.10.7、对应 DeepSeek provider、Node.js 24.22.1；默认 `deepseek/deepseek-flash`。精确来源和摘要见 [依赖清单](../../packaging/dependencies.json)。

## 持续会话路径

自动化客户端通过同一 `conversation.Service` 访问本机默认助手，复用原操作身份、队列和原生收据。快捷聊天草稿通过[编辑器接口](../automation/draft-handoff.md)续改并使用当前窗口的发送动作。

[持续会话设计](conversations.md)是本机快捷聊天的数据、运行时与恢复契约权威，关联 [ADR-AST-005](adr/005-conversation-runtime-and-transport-boundaries.md)。当前源码已接入，产品验收边界见验证说明；下文 route/execute/probe 和一次性 `agent exec` 仍描述已交付任务路径。

独立会话服务位于 `internal/conversation`，运行时适配器位于 `internal/executor/conversation*.go`。首个实现使用受管 OpenClaw Gateway，正文和上下文保存在其独立持久目录，agentd 只保存会话绑定及请求恢复元数据。当前节点/默认角色支持文本多轮、流式回复、历史分页和停止；默认启用受控工具，包括本机只读、工作区文件修改、记忆检索和进度，用户可关闭工具，已有明确选择保持。管理命令保持关闭。模型就绪与任务工具 probe 分开，纯聊天不要求文件授权目录。

UI 经受限 IPC 访问会话服务，不接触 Gateway 凭据或厂商协议。公共层显式区分节点、角色、会话与轮次，runtime 替换、任务执行、多节点、多角色和远程通信仅保留边界。锁定运行时的接入决策与验证边界见[功能计划](../development/features/local-node-chat/plan.md)；尚未完成的真实模型、实体 IME 与安装验收单独列出。

## 执行与路由

统一 Web 的每次输入形成持久 route job，A 的 OpenClaw 负责理解意图。普通问题可直接回答；动作通过 `asterhand_submit(goal,target_id,project_id)` 保存 outbox。B 持久接收后创建独立 execute job，由 B 的 OpenClaw 执行；本机动作也经相同边界。

明确选择器优先；与文字目标冲突时要求重新选择。默认选择器允许文字指定已知节点，未知或重名节点先澄清。文件名、内容等执行细节问题交给执行节点，转发目标时保留“先询问”的要求。

每个 attempt 启动一个 `agent exec` 进程，使用独立 config/state/workspace，JSON 结果和 stdin 目标，不启动 Gateway。模型内部工具循环由 OpenClaw 提供，任务生命周期由 Asterhand 监督。没有跨 attempt 长期会话或 memory 同步。

## 工具与权限

旧任务回调插件只允许 `asterhand_create_text`、`asterhand_read_text`、`asterhand_ask_user`。route 仅允许 submit/ask，probe 仅允许无副作用检查。配置采用显式白名单，受认证回调按 attempt 和 mode 再验证。Go 绑定文件权限和节点身份。持续会话使用下文的工作区契约。

OpenClaw 内置 shell、任意文件访问、代码模式和自动再次委派关闭。角色指令不替代服务端边界，任务内容不能改写开发规范或扩大授权。

## 配置与凭据

用户在本机设置页输入 DeepSeek key。Windows 使用当前用户 DPAPI；数据目录 ACL 仅该用户和 SYSTEM。页面只返回 has_key。key 仅注入对应 runtime 子进程环境，不写入任务或 OpenClaw JSON；错误输出做脱敏。A、B 各自配置，配对不传 key。

模型凭据按需配置，基础节点、设置和任务记录不依赖凭据。保存设置不触发模型请求；聊天及模型任务在使用时检查本地必要配置，直接执行真实请求。运行时和外部 API 的在线错误由该请求返回。

`ModelVerified` 只表示当前配置的手动工具诊断通过，配合持久诊断状态及原成功摘要区分未测试、通过、失败和过期；执行中状态属于当前进程。有效执行配置变化使诊断过期，名称和网络设置保留诊断。点击可选测试才通过真实模型调用 `asterhand_probe`，收到回调且完整执行成功后记录通过。诊断失败或过期不作为聊天/任务的准入门槛。设计取舍见 [按需配置决策](adr/009-on-demand-model-readiness.md)。

### 模型 provider 边界

`internal/llm.Provider` 提供 Describe/Validate，`Selection` 包含 provider、model、credential_ref 和可选 endpoint。当前唯一实现为 DeepSeek，仅接受清单中的三个模型；自定义 endpoint 尚未实现，传入时明确拒绝。Web 从设置 API 返回的 provider/runtime 描述生成选项，不维护另一份硬编码模型列表。

配置保存为 `llm` 与 `agent_runtime`。读取旧 flat `model` 时归一化为 DeepSeek/OpenClaw，保留模型 ID、节点身份、授权目录和 DPAPI 文件，下一次保存去掉旧字段。凭据引用是受限标识符，不是路径；`deepseek` 仍对应原有 deepseek.secret。通用凭据存储支持分开替换、删除；选择 provider 不会复制另一 provider 的凭据。设置 API 只返回 has_key，不返回明文。

provider 描述不执行模型调用。OpenClaw 的 provider bridge 把选择转换为插件 ID、插件路径及环境变量；其他 agent 需提供自己的转换。模型 key 只在 adapter 内读取并注入子进程。当前 adapter 对 final/error/stderr 中已知 key 和回调 token 脱敏。

诊断成功记录绑定源码摘要、依赖清单摘要和有效执行配置摘要（runtime ID、LLM Selection、该 runtime 的选项）。新候选、自动路径迁移或有效配置变化使旧成功记录过期；缺少执行摘要的旧记录也按过期处理。成功手动测试后重新绑定，不影响正常使用。发布验证仍显式运行 probe 并核对正在运行节点的源码摘要，防止用旧程序验证新源码。

扩展步骤见 [边界 ADR](adr/003-provider-runtime-bundle-boundaries.md)。首版仍只交付 DeepSeek + OpenClaw，其他 provider 和 Hermes 尚未实现或验证。

收口公共流程：新节点默认模型/runtime 从包描述读取；runtime_options 按 runtime ID 隔离，由适配器解析。公共 CLI、设置目录保护、安装准备和包诊断不出现具体提供者选择分支；专用 API 和环境变量只位于 adapter/bridge。历史 OpenClaw flat 字段单独兼容迁移，不改变凭据字节或节点身份。见 [ADR-AST-004](adr/004-provider-neutral-public-flows.md)。

Linux 密钥层为权限受限本地文件，未宣称加密；当前 Linux 基础包不含助手运行时。按 [助手验证方法](../development/features/windows-assistant/validation.md) 区分工程测试和真实双机验收。

## 功能配置与诊断状态

executor 层统一提供 `capabilities.chat` 与 `capabilities.model_tasks`，各自包含 available/code/detail。available 表示必要本地配置齐全，不承诺 API 在线。检查只读当前配置、凭据及少量安装文件，不启动 Node/OpenClaw 或模型请求；聊天不依赖任务工具插件和文件授权目录。执行任务另按本次 project 校验目标目录，A 的模型路由不要求 A 的本地目录。

保存名称、公布地址或监听地址保留诊断；模型选择、凭据写入/删除、运行时或授权目录实际变化撤销旧 passed。重启保留诊断失败/过期的状态，失败详情只在当前进程展示，避免持久化运行时错误内容。旧 `ready` 字段继续表示手动诊断通过，新入口读取能力字段。详见 [功能计划](../development/features/on-demand-model-readiness/plan.md)。

## 本机工具能力

[能力设计](runtime-capabilities.md)定义持续会话的工作区授权、原生工具适配、出站、文件版本与恢复。工具默认开启，当前白名单为 15 项，涵盖文件、记忆、进度、受限脚本、联网和本机媒体读取。`read_pdf` 与 `read_image` 共用总开关。会话适配器根据已选模型派生 `modelHasVision` 并传给工作区插件。纯文本模型仍可提取 PDF 文本、读取图片元信息，需要视觉时收到 `model_no_vision`。总开关关闭时有效工具集为空。会话正文与原生工具结果由 Gateway 保存，节点侧只保存有界活动和文件修改日志。公共聊天历史保留工具活动、有界目标摘要与状态，图像字节供原生模型上下文使用。工具授权由节点配置裁决，模型提示词、旧任务目录和外部自动化凭据均不能扩大这一授权。

Asterhand 本机持续聊天面向单机个人用户，日常查看文件时可直接读原位置。遇到尚未明确外部路径范围的只读或信息获取工具，参考 Claude Code、Codex CLI、OpenClaw 和 Hermes Agent 的使用场景，默认允许访问普通本机路径，并针对明确的风险限制目标。实现和审校均以[个人助手本机只读访问决策](adr/017-host-readonly-filesystem-access.md)为准。

`read_file`、`list_dir`、`search_files`、`read_pdf` 和 `read_image` 在按需询问与极速免审下使用同一套读取规则，支持盘符绝对路径、`~/` 和工作区相对的 `../`。Go 将外部目标登记为 `HostReadRoot`，按 `DefaultProtectedDirs` 拦截敏感路径，并用 Windows `GetFinalPathNameByHandle` 验证最终路径及封存身份。普通硬链接和 OneDrive 云目录可用。工作区内目标继续参与原有读写调度。写入、记忆和公共工作区操作仍受工作区授权约束，两种执行模式用于裁决 `exec_command` 对外部目录和系统能力的访问。见[本机只读访问和路径验证](runtime-capabilities.md#本机只读访问和路径验证)。

联网调用由 Go 工作区服务执行。网页抓取强制直连公网，搜索只连接固定服务或用户保存的 SearXNG 实例。OpenClaw 插件使用公开 SDK 清洗并包装外部内容，模型只将其作为参考数据。搜索服务、地址与版本化 DPAPI 密钥经独立人工入口提交，发布后由下一次调用读取，Gateway 保持复用。见 [ADR-AST-015](adr/015-brokered-chat-web-tools.md)。

共享服务位于 internal/workspace，跨平台脚本沙箱后端位于 internal/platform/sandbox，会话通过可选 WorkspaceRuntime（含即时模式/信任规则更新与待确认提醒回调 `WorkspaceTrustRuntime`）取得能力；UI、CLI、MCP 和原生文件桥使用同一修改、修订、执行调度及恢复规则。工作区文件 I/O 检查不安全路径和链接，同卷重命名发布后恢复工作区继承 ACL，未知修改阻止后续写入直到显式核对。常规脚本由 Go 服务经独立 `execManager` 在清理环境与内核写隔离下经纪启动并受 Turn 级 Job Object 约束；对受控提权调用与 `turbo` 极速免审路径，Go 服务端按严格五层规则与 `TOCTOU` 校验后以非提权普通用户 `OrdinaryToken()` 配合具名 JobObject 执行，任何工具轮次在原生终态、脚本子进程树并行排空、`sandbox-temp` 配额清理与工作区对账完成前保持占用，停止保留已经产生的文件。
