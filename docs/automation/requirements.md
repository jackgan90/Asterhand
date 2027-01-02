# 自动化、CLI 与 MCP 需求

**AUTO-CHAT-FILE**　调用方可在获得聊天权限的本机或配对会话分块暂存、取消、续传、发送和读取原件。接口不接受任意本机路径，不读取人的剪贴板或未发送草稿。

**AUTO-REC-01**　单次录制授权、采集选项、桌面交互和本机文件另存由用户在本机完成，沿用截图的人工例外。无自动化采集和读取未保存成片的接口。已授权文件按 AUTO-CHAT-FILE 发送。

**AUTO-CAP-01**　截图普通设置、占用检查和设置草稿应在 UI、CLI、MCP 复用同一规则。本机用户选择可分享的桌面内容。自动化按授权读取及提交图片副本，不获得桌面采集、未分享贴图或剪贴板读取权。见[截图覆盖](coverage.md#截图与图片编辑)。

AUTO-PEER-01 包括获取角色目录、识别会话归属与消息来源、按关系检索和明确发送共享消息。原有默认角色调用兼容，未知角色拒绝。审批与信任决定只在资源所在节点由人作出。

AUTO-PEER-01 的一致性要求包括引用命令的文本发送、单会话授权下查询准备中及失败收据、MCP 纯文本超限后的可续读性。节点和会话授权同时生效。

AUTO-NTF-01：`commands.create/get/list/validate/patch/clone` 与命令草稿支持布尔字段 `notify_on_completion`，创建默认开启、编辑缺省保留、显式 false 保持关闭，null 和错误类型拒绝。UI、CLI、MCP 共用注册、运行接纳快照和终态保存规则；卡片关闭和动画是展示行为，业务结果通过 `runs.get/wait`、`logs.read` 等价读取。`settings.get.notifications` 返回展示可用性和当前队列数量。

状态：公共操作与 Windows CLI/MCP 已实现，工程验证、独立审核及用户验收已完成。本文为持续有效的需求，实施范围见[统一自动化计划](../development/features/agent-automation/plan.md)，验证方法与专项环境边界见[验证说明](../development/features/agent-automation/validation.md)。

## 目标与覆盖边界

在本机当前用户已有访问权的范围内，外部 agent 能通过 CLI 或 MCP 完成 Asterhand 的全部日常业务操作，并能批量处理。覆盖比较业务结果和可观察信息，不比较鼠标、键盘或窗口操作次数。同一业务操作由人类、CLI、MCP 调用时使用相同的领域规则；参数、呈现和组合方式可以不同。

“日常操作”包含命令和脚本图管理、执行与日志、本机与跨节点持续会话、后台回信、节点查询、普通设置及日常启动/停止。认证、凭据、证书、加密配置、节点组管理和授权范围管理保留人工操作。接收方管理本机执行权限。自动化客户端通过会话消息请求协助，不直接管理对方的脚本图。

## 功能需求

| ID | 要求 |
|---|---|
| AUTO-01 | 日常业务结果与可读取信息覆盖现有 UI；每个人类入口在[覆盖清单](coverage.md)登记公共操作、组合、等价读取或人工例外，不能只统计 HTTP 路由 |
| AUTO-02 | CLI、MCP 与人类入口复用节点内的领域服务；权限、校验、资源限制、执行、停止和恢复只有一份业务实现 |
| AUTO-03 | 每个可委托公共操作同时提供 CLI 和 MCP；工具/命令描述、输入输出 schema、机器错误码与协议版本有统一定义 |
| AUTO-04 | 发现当前节点身份、版本、支持能力、调用者可用操作、当前就绪条件及资源上限；发现和普通查询不暗中调用模型 |
| AUTO-05 | 命令支持分页搜索、单条读取、新建、复制配置、修改、删除；保留名称唯一、脚本路径/参数规则及运行中禁止修改的现有约束 |
| AUTO-06 | 图支持整图提交及按稳定步骤 ID 的批量局部修改，覆盖节点、边、顺序、坐标、脚本属性、并行数和超时；一次修改统一校验并原子保存，支持只校验/预览 |
| AUTO-07 | 执行固定命令修订，返回精确 run ID；支持逐实例状态、等待、停止和显式实例集合的批量停止；相同启动意图不产生第二次运行 |
| AUTO-08 | 读取保留期内的运行结果、步骤状态和日志，支持实例/步骤/流筛选、编码、分页、增量和完整性信息；文本可直接使用，原始字节作为可选格式 |
| AUTO-09 | 复用会话服务创建/列举/读取会话、发送文本、读取队列/收据/轮次、等待和停止回复；正文权威、内存队列与持久接收的区别保持不变 |
| AUTO-10 | CLI 和 MCP 能选择同组节点、发送消息、追加提问、停止指定轮次、补读历史和后台结果。公共操作身份与会话发送身份均可核对，不因断线重发 |
| AUTO-11 | 覆盖设备状态、普通名称/语言/主题/快捷键、受支持平台的桌面图标显示与开机自动启动开关、按原配置重试快捷输入宿主与热键、已有有效模型选择、诊断与启动/停止；普通设置只能修改声明的字段，不连带改变凭据、监听安全或授权目录 |
| AUTO-12 | 提供多个 ID 查询、图批量编辑和有界批量执行；逐项返回成功、失败、未执行或未知及对应身份，不暗示跨操作副作用可以统一回滚 |

## 可靠性与权限需求

| ID | 要求 |
|---|---|
| AUTO-13 | 写操作使用稳定操作身份与规范化参数摘要；身份作用域包含可信调用主体和目标节点，相同身份不同内容拒绝；CLI 与 MCP 支持省略操作身份时由本地适配进程按节点规范时钟自动生成合法身份并在成功及断连响应中回传，保留显式操作身份用于跨进程重试幂等；未知结果先查原请求，不自动换 ID/目标重做 |
| AUTO-14 | 接纳与业务对象的关联在副作用前可恢复地记录；启动回执丢失、进程重启、记录清理和请求过期均不得导致重复执行；不承诺外部副作用 exactly-once |
| AUTO-15 | 配置修改使用对象修订；同对象旧修订拒绝覆盖，不同命令可独立修改；跨对象约束仍由领域服务串行检查 |
| AUTO-16 | 长操作的接纳、执行、保存和观察分开；CLI/MCP 断开或取消等待不取消已接纳工作，显式停止仍需核对实际终态；节点退出沿用现有收尾 |
| AUTO-17 | 结果摘要、请求收据和大日志分别有明确、有限的保留策略；过期可诊断，运行中及恢复证据不能被正常淘汰，容量不足在新副作用之前拒绝 |
| AUTO-18 | 列表、响应、日志扫描、等待连接、队列及批处理均有字节/数量/时间预算；保留现有领域槽位，并为人类操作及停止请求留出服务能力 |
| AUTO-19 | 本机自动化按当前 Windows 用户和指定节点建立可信连接；认证、密钥、加密、节点组管理等敏感操作留在原人工入口。 |
| AUTO-20 | 普通业务问答及有依据的状态处置可以委托，记录实际 agent 主体；需要新增权限或人工验收声明时返回需要人类处理，不伪造人工批准 |
| AUTO-21 | 普通操作保持人类原有页面和交互；历史、日志及错误有与 UI 相同的业务含义。 |
| AUTO-22 | 操作元数据可追踪主体、入口、目标、对象、请求和结果；默认不额外持久化聊天正文、完整脚本输出、敏感参数或凭据 |
| AUTO-23 | 旧版 UI、节点会话协议、运行数据、安装和正常退出按兼容策略验证；未知协议/schema 明确拒绝，不静默改写较新数据 |
| AUTO-24 | 新增/变更功能同时维护覆盖清单、公共操作、两种 agent 入口及等价行为测试；全部本期清单完成前不得声称日常能力已全覆盖 |
| AUTO-25 | 外部 agent 可直接读、改并提交打开窗口内未保存的普通草稿；按目标和修订定位，在途状态和敏感字段不被误提交。 |

## 协作者速度档位

AUTO-HARNESS-11  `harnesses_list`/`harnesses_get` 在能力画像中声明各 Harness 支持的 `service_tiers`；CLI、MCP 与聊天工具可经模型目录查询按模型声明的速度档位，并在创建 Worker 和发送新任务时指定 `service_tier`。省略或 `inherit` 保持继承，显式值按目标 Harness 能力校验（当前 Codex 支持 `standard` 和 `fast`）。参数错误应在创建或接纳轮次前返回。Worker 和轮次可分别读取其设置。

## 多 Coding Harness 托管与动态工具集（Milestone 1—2 已交付并通过本机用户验收，Milestone 3—4 规划中）

以下需求对应[多 Coding Harness 中介计划](../development/features/multi-harness-broker/plan.md)与 [ADR-005](adr/005-harness-mcp-lifecycle-and-dynamic-toolsets.md)：Milestone 1—2 的工具集裁剪、全仓下划线规范名、`harnesses_list/get`、稳定 `asterhand-mcp.exe`、守护进程升级零断连热同步及 Antigravity/Codex/Claude 托管对账均已实现并通过本机用户验收：

| ID | 要求 |
|---|---|
| AUTO-HARNESS-01 | 每个已发现/配置的 Coding Harness 独立维护三项正交开关：`general_tools_enabled`、`collab_caller_enabled`、`collab_worker_enabled`，全部 8 种组合均有确定预期行为；分别维护期望状态与观察状态以支持可重试对账，外部 MCP 仅在 `general_tools_enabled || collab_caller_enabled` 为真时注册 |
| AUTO-HARNESS-02 | MCP 公共操作按 `core`、`general`、`collab` 工具集分组；每个受管 Harness 绑定可撤销的受限主体与有效工具集，统一作用于 `tools/list`、`Dispatch`、`batches.submit` 子项、`operations.get` 收据作用域及客户端本地 `node.start`，支持 `notifications/tools/list_changed` 刷新；无 `--caller` 兼容入口供本机使用。在受管 agy 子进程树中，Asterhand 的 MCP 入口返回空工具集，CLI 的 `automation` 和 `wait` 返回 `forbidden`。这些入口在读取本机或 Caller 凭据前判定 |
| AUTO-HARNESS-03 | `harnesses.list/get` 与 `workers.create/list/get/send/wait/result/logs/cancel/close` 统一提供 CLI 与 MCP、共用机器 schema 与幂等操作收据，并随对应里程碑实现同步登记至 `contracts/automation-coverage.json`；`workers.send` 为纯写接纳、`workers.wait` 上限对齐 `30s` 并支持可选 `verbose` 开关（默认返回紧凑视图且截断时携带 UTF-8 对齐 `next_cursor`）、`workers.result/logs` 支持长正文与日志有界分页；另提供客户端侧阻塞 `wait` 子命令及 `automation --caller`/`--args` 兜底入口与 `capabilities.cli_path` 路径发现 |
| AUTO-HARNESS-04 | 外部 Harness 的 MCP 注册/反注册、冲突接管、路径覆盖、授权工作区与三开关变更按 `AUTO-19` 保留为 Web 专用人工例外；写入优先官方 CLI 或单键原子修改，严禁整文件备份外部含凭据配置，发现非托管同名条目时拒绝静默覆盖 |
| AUTO-HARNESS-05 | MCP 工具响应在保留 `structuredContent` 的同时，须对 `core` 底座（`operations.new_id`、`operations.get`、`capabilities`）与全部 `harnesses.*`、`workers.*` 向 `content[].text` 输出面向发起方模型的有界结构化文本（包含 `operation_id`、`worker_id`、`turn_id`、状态、审查正文或精确 `next_cursor` 续读指引；超单次文本预算时仍保留定位标识与续读游标），并在守护进程重启瞬态离线期间保持已注册工具清单不被误清、仅在显式鉴权拒绝或策略变更时即时撤权 |
| AUTO-HARNESS-06 | 新增只读公共操作 `workers_turns`（归属 `collab` 工具集，作用域同 `workers_get`），按开始时间倒序键集分页返回紧凑轮次视图（`turn_seq`、状态、`prompt_preview`、起止时间、耗时、结果字节数、变更文件数），支持 `limit`（1..50，默认 20）、绑定调用主体与筛选条件的不透明 `cursor` / `next_cursor` 以及 `filter=all|attention`；`workers_result` 新增可选 `part=answer|prompt`，以相同的 46 KiB 分页与 UTF-8 对齐游标读回完整任务说明；`workers_get` 保持最近 10 轮的兼容返回，并新增 `summary` 与 `turns_has_more`；Web 面板通过 `/api/workers/turns`、`/api/workers/result` 调用同一服务 |
| AUTO-HARNESS-07 | `harnesses_list` 与 `harnesses_get` 在 `capabilities` 中新增只读布尔字段 `supports_memory_control`；`workers_create` 新增可选创建期枚举字段 `memory_mode`（`enum: ["default", "disabled"]`），省略时默认为 `"default"`，显式传值（含空字符串或非规范大小写/空白）按同一严格枚举校验并返回 `invalid_parameters`；`memory_mode` 保留在创建返回体、幂等收据摘要（含崩溃恢复 `OperationLookup`）及超限兜底最小摘要中 |
| AUTO-HARNESS-08 | `harnesses_list` 与 `harnesses_get` 在 `capabilities` 中新增只读布尔字段 `supports_model_catalog`；在 `collab` 工具集下新增只读公共操作 `harnesses_models`（入参 `harness_id`、可选 `refresh`、可选 `include_hidden`，CLI 与 MCP 共用 Schema），绝不隐式放入 `harnesses_list`；按 `invalid_parameters` → `not_found` → `unsupported_worker` → `unsupported_model_catalog` → `forbidden`（`collab_worker_enabled=false` 时零子进程）→ `unavailable` → `cancelled`/`probe_failed`（CLI 退出码 `1`）确定性裁决；未登录返回成功信封 `status="login_required"` 与空 `models`（不伪造静态表）；响应先受 `44 KiB` 领域 JSON 预算约束再经 MCP `48 KiB` 文本投影（标注 `hidden`、保留 `next_step` 与关键定位字段） |
| AUTO-HARNESS-09 | `harnesses_list` 与 `harnesses_get` 在 `capabilities` 中按平台如实新增只读布尔字段 `supports_context_source` 与 `supports_context_receive`；`workers_create` 新增可选字段 `context_source`（严格解码：`mode` 枚举 `"none"`/`"caller_session"`/`"worker"`、受管调用自动解析或校验 `source_harness`/`source_session_id`、无 `--caller` 须显式提供两者、`mode="worker"` 传 `source_worker_id` 并复用 `workers_get` 按源 `WorkerID` 读授权、可选 `max_bytes` `4096..131072` 默认 `65536`，拒绝 `null`/`{}`/互斥或未知字段），`antigravity` 可作为快照接收方。保持 `workers_create` 不支持 `batches_submit`；`Request.SourceHint` 独立于 `operations.Hash` 透传原生会话线索（CLI 按 `--caller` 白名单读环境变量、MCP 读 Codex `_meta` / Claude `CLAUDE_CODE_SESSION_ID` / Antigravity 逐请求 `_meta["antigravity.google/conversation_id"]` 及兼容 `_meta.conversationId`，绝不透传客户端目录路径或 Antigravity 进程环境变量）；`Principal.CollabCallerEpoch` 仅在 `ToolsetCollab` 校验，不误伤在途 `general` 操作；`workers_create` 收据与 `OperationLookup` 共用不可变创建摘要 `CreateContextSummary`，`Worker.ContextSnapshot` 实时视图（含五态与告警）投影至 CLI/MCP 双通道并严守 8 KiB 收据 / 44 KiB 视图 / 48 KiB MCP 文本预算，快照正文绝不写入 `turn_prompts`、操作收据或运行日志 |
| AUTO-HARNESS-10 | 有发起权限且已启用协作面板的受管桌面宿主（当前为 Codex Desktop 与 Antigravity App）应能在侧栏菜单发现 Asterhand，关闭所有标签后可手动重开，无需再次派发。Codex 的资源和页面握手仅声明 `fullscreen`，避免向主对话提供内嵌面板。同一对话仅首次接纳任一支持面板视图的目标（当前为 AGY、Codex CLI 与 Claude Code CLI，按宿主与目标能力交集判定，含同系与混用组合）派发时请求自动打开（Codex 经 `workers_send` 结果 `_meta.ui.resourceUri`，Antigravity 经一次性 `next_step` 引导调用只读空参 `panel_open({})` 打开 `aux_pane`）。已手动打开过的对话、重放和不支持面板视图的目标均不请求自动展示。只有支持 MCP Apps 的会话连接可使用视图，交互式 CLI（含 `agy` CLI）的工具集、资源列表与初始化指令均零面板残留。模型与交互 CLI 沿用原有公共操作。视图只读取由当前主体在本线程/对话派发给受支持目标的工作，逐次验证身份、开关和任务归属。查看进度不改变主控接手和转人工时间。普通面板操作复用现有服务和回执。单次人工审批由宿主与目标双侧审批能力交集决定（当前 [Codex Desktop 原生表单](adr/008-codex-desktop-approval.md)支持审批 AGY、Codex CLI 与 Claude Code CLI，提供 `panel_review`；Antigravity 不挂载 `panel_review`，权限审批保持原人工浮窗与 Web 入口）。模型与面板脚本均无直接审批决定入口。免审和秘密输入仍留在原人工界面。详见[决策记录](adr/007-desktop-harness-panels.md)。 Codex 启动时回读同一资源，沿用相同授权与撤权规则，不重复派发。 |

总体业务架构见[全局设计](../overview/design.md)，公共操作与生命周期见[自动化设计](design.md)，治理要求见[开发治理](../development/requirements.md)。
