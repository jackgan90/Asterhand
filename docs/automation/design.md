# 自动化公共操作设计

## Worker 速度档位

`harnesses_list` 与 `harnesses_get` 在 `capabilities.service_tiers` 中声明各 Harness 支持的显式速度档位（当前 Codex 为 `["standard","fast"]`，其余省略）。`harnesses_models` 的模型条目用 `supported_service_tiers` 列出可指定的档位，用可选的 `default_service_tier` 表示映射到同一词汇表的目录默认档位（未知原生档位省略）。已知目录包含 `standard`，Codex 原生 `priority` 或旧版 `fast` 映射为 `fast`。未提供档位信息时省略列表，避免把未知能力当成不支持。

`workers_create` 和 `workers_send` 共用可选枚举 `service_tier`。省略和 `inherit` 分别继承原生线程或 Worker，保存为未指定。显式值按目标 Harness 的 `capabilities.service_tiers` 校验，非法值或不支持的目标返回 `invalid_parameters`。Worker 返回线程设置，轮次仅返回本轮显式覆盖（继承时省略）。目录仅供选择，模型权限及实际处理速度取决于底层 Harness。见[使用示例](usage.md#为-codex-worker-选择速度)。

聊天文件传输使用受调用者和目标约束的 ID 及字节偏移。每次调用只接收或返回有界数据，调用者自行选择输入输出位置。最终发送沿用会话操作 ID 和送达核对规则。提取副本由接收方的助手按本轮角色、会话和执行授权决定。自动化调用者可直接分块下载原件，无法通过发送操作指定接收方本地路径。

[本地录屏](coverage.md#本地录屏)绑定交互桌面上的单次选区授权，控制和预览仅在本机采集宿主中提供。公共操作不传递临时路径、设备句柄和录制数据。

## 截图设置与图片授权

[截图功能计划](../development/features/screen-capture/plan.md)复用现有设置操作。CLI 和 MCP 共享以下机器 schema。

- `settings_get` 增加 `capture`，返回本机支持状态、配置修订、`enabled`、规范化 `binding`、`hide_chat`、实际注册状态及原因码。只读查询不启动 GUI 或模型，不返回截图内容、贴图清单、输出路径或内部操作凭据。
- `settings_patch` 增加 `settings="capture"`，必须提供 `expected_revision`，允许部分修改上述三个配置字段或单独 `reset=true`。省略保留原值，拒绝显式 null、未知字段、跨对象混填及重置夹带修改。截图和原 desktop 的修订各自独立，两个热键共用注册互斥与冲突校验。已有调用保持原输入与返回形状。
- `settings_check_hotkey` 新增可选 `action`，缺省沿用 `quick_input`，另接受 `capture`。按目标动作试注册后释放，不持久化、不触发动作。检查成功后实际注册仍要复核。与 patch 共用 `edit` 和当前节点授权，查询使用 `read`。Web 设置与剪刀菜单调用同一截图设置服务。
- 现有 `settings` 草稿增加 `capture` 目标，内容只含完整的 `enabled`、`binding`、`hide_chat`。复用打开窗口的草稿修订、保存及冲突处理。录制未结束时拒绝抢占提交。菜单或外部修改导致旧表单过期时保留未提交内容并提示刷新。
- 参数无效、旧修订或占用、无桌面和权限不足分别使用公共参数错误、冲突、桌面不可用及授权错误。占用和修订冲突应有可区分的原因键。沿用操作身份和持久回执，未知结果只查原操作。批次中的设置按项提交，失败不回滚先前成功项。
- 接口定义见[类型定义](../../internal/automation/settings_types.go)、[设置注册](../../internal/app/automation_settings.go)、[结果 schema](../../internal/app/automation_schemas.go)、[草稿校验](../../internal/automation/draft_types.go)、两端命令说明及[机器覆盖清单](../../contracts/automation-coverage.json)中的测试依据。相同操作只在清单出现一次。

[截图覆盖清单](coverage.md#截图与图片编辑)将本机取景选择与已获准图片的业务读写分开。`read`、`edit` 或会话执行权限均不包含从桌面取得新内容的授权，设置保存、恢复重试、脚本结果和模型响应不触发取景。

## 节点会话

节点信息提供 `roles`。节点聊天操作可指定 `role_id`，省略时沿用稳定默认角色。收到的共享会话通过本机会话接口查看，发送须明确指定 `join_shared`。发送者和共享范围由服务确定，不能由调用者覆盖。节点列表与本机、远端会话可按节点和角色组合读取。

发送、停止和上传分块的收据在登记时保留已知会话，创建后补全新会话。节点仍作为操作目标，重试幂等键保持不变。查询按当前授权复核，不以缺少执行结果代替会话归属。远端发送的 `quoted_command` 模式复用本机文本围栏规则。MCP 文本超出预算时保留会话、消息及安全的续读位置，不能越过省略的数据。`nodes_get` 和 `nodes_capabilities` 的文本也返回节点信息。`node_chat_read` 的 `reconcile` 结果优先保留轮次和按序排列的工具活动。裁切后从已返回的最后一项继续，完整结构化响应保持不变。

节点会话操作要求调用者有目标 `node` 范围和相应 `conversations` 范围。操作只作用于已配对的其他节点，指定本机应使用本机会话操作。列举与创建要求会话通配授权，已知会话可单独授权。读取需 `read`，发送与停止需 `execute`，目标节点再按配对和会话归属确认准入。远端只接收会话协议允许的动作。授权与配对变更仍由人操作。

新会话准备和实际发送使用同一公共操作派生的不同稳定 ID。接收方分配会话后，发送前先把目标、会话和发送操作 ID 写入收据。响应丢失时，`operations_get` 只按原身份查询该会话的排队或接收状态（单次远端恢复查询采用 15 秒超时；`batches_get` 与 `read_many` 在单次调用内共享有界恢复预算，避免多条待恢复项叠加触发 40 秒/45 秒整体超时）。未知或断线不会变成第二次执行。停止必须指定原发送操作，不会自动停止下一轮。含图片附件的 `node_chat_send` / `conversations_send` 以及 `node_chat_read` 的 `image_read` 在本地自动化管道客户端与服务端按 `wire.ChatTimeout` 动态扩展读写截止时间，与桌面端大图传输预算保持一致；其余常规操作保持默认 40 秒客户端 / 45 秒写入上限。`reconcile` 与 `cancel` 在新入队回合尚未提升至持久轮次表前均回查活动队列与 `chat-intent`，分别返回排队视图或 `not_ready`（校验来源归属），避免刚入队即操作误报 `not_found`。

队列、运行时和后台消息共用 `turn_id`，状态查询与停止使用 `turn_operation_id`。结果每页最多 32 条，通常限制在 44 KiB 的编码预算内，以便纯文本 MCP 客户端完整接收。若单条正文因转义膨胀超出此预算，则单独成页。

节点信息读取沿用 `node` 资源范围。`nodes_list` 与单节点查询共用设备视图，只有本机返回运行版本和已配置的模型能力。远端快照由认证的元数据同步、设备主页和助手的主动刷新更新。快照绑定当前配对，包含协议号、对方允许本机使用的聊天及工具范围、检查时间。重新配对后旧快照失效。CLI/MCP 不据此授予权限，执行前由目标节点核验实际授权。

## 本地命令通知字段

`notify_on_completion` 使用默认开启且能区分缺省与 false 的领域类型，机器 schema 映射为 boolean。创建/校验缺省采用 true；patch 或旧版完整保存缺省保留现值；显式 null 拒绝。复制保留值，读输出包含有效布尔值。命令草稿保留同一字段；旧草稿替换缺字段时浏览器保留当前开关。运行接纳后根据快照决定通知，不重新读取注册配置。展示失败不改变公共运行结果；`settings.get.notifications` 提供 `state`、`pending` 和 `visible`，其中 `idle` 表示尚未首次启动宿主，`unsupported` 表示平台未实现。

状态：公共操作和三入口适配已实现，工程验证、独立审核及用户验收已完成，范围见[功能计划](../development/features/agent-automation/plan.md)。当前行为与差异见[覆盖清单](coverage.md)，需求见[自动化需求](requirements.md)。

## 已固定的基础参数

- 公共业务 API 为 `1`，与 MCP 协议版本独立。使用同一可执行文件的 `automation` 和 `mcp` 子命令；离线 `automation help/schema/new-id` 不打开可写节点。
- Windows 本机管道使用 Microsoft go-winio v0.6.2，DACL 限定当前用户和 SYSTEM，拒绝远端管道调用。客户端通过本机连接记录校验证书、节点 ID 和 TLS 1.3。
- MCP 使用官方 Go SDK `v1.7.0`，通过 stdio 运行；输入定义、严格解码、客户端和业务响应与 CLI 共用。依赖版本与校验记录在 `go.mod/go.sum`，许可证分别为 SDK 的 MIT 和 go-winio 的 MIT；不使用滚动版本。
- 普通写身份格式为 13 位 UTC Unix 毫秒、下划线和 32 位小写随机十六进制；`node.start` 使用同样格式并加 `start:` 前缀。启动器与在线操作分别拒绝另一命名空间，离线启动不用打开节点数据库也不会让相同 ID 被两个存储接纳。新身份允许过去 10 分钟、未来 30 秒；保留的旧收据先于时间检查返回。节点提供 `operations.new_id` 以使用节点时钟。
- 普通读取每主体 8 / 节点 32；写入每主体 4 / 节点 16；等待每主体 4 / 节点 16、最长 30 秒；停止/核对另保留每主体 4 / 节点 8。所有连接合并按认证主体计数。
- 操作收据保留 30 天，最多 100,000 条或 64 MiB，以先到者为准。每条接纳前为最多 8 KiB 的结果摘要预留容量；活动/未知记录不因过期清理。完整正文和图不进入收据。数据库版本提升为 3，旧数据库可升级，新版本数据库拒绝降级打开。
- 普通设置按两个已有保存对象分别修改：节点名称/已有模型使用节点配置修订，语言/主题/快捷键使用桌面偏好修订。单次 `settings.patch` 明确选择 `node` 或 `desktop`；跨对象组合使用逐项报告的批处理。这样每次保存仍只有一个原子文件发布点。
- 运行摘要由运行管理器独占 `command-runs/history.db`，最多 100,000 条或 64 MiB，接纳前每条预留 4 KiB；当前运行索引仍是唯一执行接纳依据。摘要至少保留 30 天，当前索引引用和未结束记录继续保留。详细数据保留 7 天、每命令最近 10 个已结束轮次、合计 2 GiB，先到者清理；节点全部详细数据统一限额 4 GiB，每份元数据按最大 4 MiB 预留，包含活动和历史。原有每实例 256 MiB、每轮 1 GiB 限制继续适用；容量不足先拒绝接纳，运行中输出超限按原日志故障流程停止。
- 日志文本按固定 WHATWG Encoding 表解码，Go 和界面使用同一份校验后的映射数据；UTF-8/UTF-16 及 GBK/GB18030、Big5 的随机字节、分帧和 BOM 行为有对照测试。表来源、生成器和 BSD 3-Clause 许可见[编码数据说明](../../internal/platform/textcodec/encodingdata/README.md)。包含解码状态的日志游标由节点私有随机密钥签名，绑定主体、授权范围、对象、编码和筛选，跨节点或篡改后拒绝。

## 组件和数据所有者

```text
Web HTTP / 快捷输入内部桥 ──────────────┐
CLI ─────┐                              ↓
         ├─ 共用客户端 ─ 本机通道 ─ 公共操作适配 ─ 现有领域服务
MCP stdio┘                                           ├─ 命令注册 / 图运行
                                                     ├─ 持续会话 / runtime
                                                     └─ 配对助手聊天 / 节点 / 普通设置
```

节点进程继续独占自己的数据库、注册配置、运行管理器和会话 runtime。CLI 与 MCP 进程不重新打开可写数据库、不另起执行管理器、不直接改 harness 的内部文件。MCP 直接调用共用客户端，不启动 CLI 来解析人类文字输出。

公共操作适配负责可信调用上下文、schema、授权检查和统一响应；去重、原子提交及状态转换由拥有该数据的领域服务实现。已有 HTTP/IPC 可以保留自己的封装，不要求 UI 绕行 CLI/MCP。业务校验仍只有服务端一份权威实现；前端允许即时预检查和本地草稿，规则常量/schema 可生成，无法共享的交互判断用同组案例检查。

按职责组织操作定义、客户端和传输适配，不引入承包全部业务的 master service。公共包按分层隔离：零内部依赖纯原语包 `internal/automation/core`（[error.go](../../internal/automation/core/error.go)、[protocol.go](../../internal/automation/core/protocol.go)）承载机器错误码常量、`Error`/`Fail`、协议预算与工具集常量、`Principal` 及其权限方法与 `SchemaProvider` 接口，供 `internal/workers`、`internal/harnesses`、`internal/contexts` 等后端领域直接依赖而无需拉入顶层 `internal/automation`；轻量受管拦截包 [internal/automation/workerblock](../../internal/automation/workerblock/workerblock.go) 收敛 `ServeManagedWorkerMCP`、`CheckWorkerCLI`、`ExitError` 与 `HasHomeFlag`，供独立薄转发器 `cmd/asterhand-cli` 与 `cmd/asterhand-mcp` 共用；顶层 `internal/automation` 通过泛型 `Optional[T]`（[schema.go](../../internal/automation/schema.go)）与 `core.SchemaProvider` 统一区分字段省略与显式零值并生成底层 JSON Schema，热键设置与草稿类型复用平台无关的 `internal/hotkey.Binding`，确保自动化层零 UI/Web/WebView2 依赖。CLI/MCP 的公共协议与现有 `internal/*/wire` 分开版本管理，内部桥的宿主代次、窗口序号和原生会话信息不作为 agent 参数。领域服务通过窄接口接入，公共框架不读取其内部锁、数据库表或平台句柄。

## 本机通道与授权

首个交付使用 MCP stdio。CLI/MCP 共用客户端，以受保护的命名管道和固定证书 TLS 连接原节点，逐请求核对 node ID、协议版本与实例代次。具体保护由 `internal/automation/pipe_windows.go`、`transport.go` 和 `access.go` 实现，测试与未验证环境见功能验证说明。既有窗口匿名管道保持私有，不让任意客户端模拟已认证宿主。

CLI/MCP 通过当前用户可读的节点登录文件派生专用于本机通道的凭据。节点连接记录只保存地址、节点身份和证书。使用同一节点的多个外部客户端共享该节点的普通操作，无需为每个 agent 创建主体。产品内认证、加密配置和配对入口仍由人类使用。

跨节点会话由本地节点通过已认证的会话协议路由。权限由目标节点决定。CLI/MCP 不直接连接远程 Gateway。

## 操作定义与机器响应

[Worker 公共操作入口](../../internal/app/automation_workers.go)统一注册操作并声明结果 schema。输入、响应视图和处理函数按[创建与控制](../../internal/app/automation_workers_lifecycle.go)、[列表与轮次](../../internal/app/automation_workers_query.go)、[等待](../../internal/app/automation_workers_wait.go)、[正文与日志](../../internal/app/automation_workers_output.go)及[轮内交互](../../internal/app/automation_workers_interaction.go)组织。各操作继续通过同一个 Registry 调用 Worker 服务，CLI 和 MCP 共用操作定义；持续会话平台桥复用同一预算裁剪流程，并通过结构化 `workerHintFormatter` 回调直接生成对应工具调用提示，避免事后字符串改写。

[MCP 文本入口](../../internal/automation/mcp_text.go)通过 `Definition.TextProjector`（默认简洁投影，富文本操作显式声明 `automation.RichMCPText`）组装操作标识、收据、数据和后续提示，优先保留服务端给出的 `next_step`。[文本大小控制](../../internal/automation/mcp_text_budget.go)负责超出 48 KiB 时的降级和 UTF-8 边界，与 64 KiB/1 MiB/44 KiB 公共业务响应预算及 46 KiB Worker 等待视图预算三层独立。[Worker 提示](../../internal/automation/mcp_text_workers.go)根据操作与轮次状态说明下一步，正文或轮次页整体省略时提示从当前页重读。[模型目录文本](../../internal/automation/mcp_text_models.go)负责标注隐藏模型和精简列表。文本处理不改写结构化响应。

每个操作在 `automation.Definition` 上声明式定义稳定名称、输入与 `DataSchema` 输出结构、授权类别、`ScopeFamily` 收据归属族、是否写入/批处理、动态 `TimeoutPolicy`（按请求参数如图片/附件数或 `image_read`/`file_read` 动作计算截止时间，由传输层 `Server.ServeHTTP -> Registry.WriteTimeout` 与客户端共享）、可选崩溃恢复 `Reconciler`（由 `Registry.ReconcileReceipt` 统一分发至各域恢复处理）与 `TextProjector`，使 `AutomationDefinitions()` 无需构造运行态即可完整声明全部 109 项元数据并由 [automation_coverage_test.go](../../internal/app/automation_coverage_test.go) 守卫一致性。公共定义生成或校验 CLI 帮助与 MCP 工具描述；业务规则仍由领域代码执行。命令、脚本图、运行与日志的操作说明及字段 `description` 显式暴露标识符正则、数值区间、`start`/`end` 字段互斥规则、脚本扩展名与引号规则、并发槽位上限及 Windows 非脱离 Job 执行语义，同时保持硬性校验集中于领域服务，确保 CLI 与 MCP 返回一致的业务错误码和收据，且 `commands.validate` 对未保存候选保留空 `id`/`revision`。工具按明确动作暴露，不用接收自由字符串的万能 `execute` 工具替代类型化能力。

请求包含明确目标、业务参数；写入另带操作身份，对已有对象修改带预期修订。`node_id` 表示助手节点，图内步骤使用 `step_id`，避免复用内部日志协议的 `node_id` 含义。名称用于搜索和选择，正式修改及执行使用稳定 ID。

响应包含协议版本、目标、请求身份、业务 ID、接纳事实、当前结果和查询方法。错误采用稳定 `code`、可选 `details`/字段路径/对象 ID，以及可本地化的 `message_key/args/message`；不根据语言文字决定重试。错误须区分无效参数、禁止访问、缺配置、不支持、对象冲突、容量不足、结果未知和记录过期。业务状态继续保留图运行、Worker 和聊天各自的含义，不强行压成同一个状态机。

CLI 支持 JSON 标准输入/文件（`--input`）及单行参数（`--args`）、可选受管调用者身份（`--caller`）、稳定 JSON 输出、明确退出码（含长等待总超时退出码 `8`）和有界等待；其中客户端侧 `wait` 阻塞子命令通过循环短 `workers_wait` / `workers_wait_any`（单切片上限 `30s`）并在守护进程重启瞬断宽限内自动重试，解决跨轮次长任务无需反复耗费模型上下文轮询的需求；stdout 只输出所选结果格式，诊断与状态变更单行进度写 stderr。MCP 使用同一输入/输出定义，返回结构化结果及简洁文本，业务错误按 MCP 工具错误表达。MCP JSON-RPC 请求 ID 与业务操作 ID 分开，重新连接时保持业务身份。资源读取可作为便利入口，但所有必需读取能力同时有工具，不能依赖客户端实现可选资源订阅。

节点离线时返回 `node_unavailable`，不把一次查询或重试隐式变为启动命令。显式 `node.start` 复用安装定位与启动器；只在原安装/用户权限下运行，不修改配置或触发安装。显式停止复用节点忙状态和统一收尾，接纳响应后断连以原节点实例消失为核对依据，不自动重发到新的节点实例。

## 请求身份、过期与可恢复接纳

写请求在第一次可能丢失响应前生成稳定操作身份，包含不可变的生成时间和随机部分；CLI 与 MCP 均支持在省略 `operation_id` 时由本机适配进程按当前 UTC 毫秒时钟自动生成合法身份，并在成功结果、收据以及断连 `result_unknown` 报错中回传该 `operation_id` 供核对或原样重试；显式调用 `operations_new_id`（或传 `--operation-id`）仍作为强跨进程幂等场景的推荐入口，使用节点握手时间校准。主体、目标、完整身份和规范化业务参数摘要一起参与核对；正文、字段省略/默认值和预期修订的规范化规则由各操作定义固定。显示语言、等待时长等观察参数不改变业务意图。

处理顺序为认证授权、查找旧收据、检查同 ID 的摘要、核验新请求时效与对象修订、接纳并产生副作用。重复请求不能因为当前 busy、修订已变或模型配置已变而失去原收据；授权撤销后也不能借重放取得数据。

新请求接纳窗口为生成后 10 分钟，未来时钟偏差最多 30 秒；只要收据仍保留，同 ID 可以在窗口外查询原结果。收据已不存在且身份超出新接纳窗口时返回 `operation_expired`，绝不作为新操作执行。修改时间就是新的意图，SDK 不自动替换；结果未知必须继续核对或由调用者显式决定下一步。格式和窗口由 `internal/operations` 统一检查。

图启动把操作身份、摘要和主体引用写入运行准备记录，随当前运行索引一起公布；索引公布后才可启动脚本，并返回其中固定的 run ID。进程启动与磁盘提交不能原子完成，崩溃窗口按现有执行身份核对，保持未知或中断，不据此重跑。公共收据索引可以重建，不能形成另一个独立的接纳决定。

配置修改、创建和删除必须有等价的可恢复提交记录：旧状态/预期修订、操作身份、目标版本及结果关联在原子发布点可核对。若收据与业务数据不在同一事务，使用持久意图和业务发布标记，恢复后先核对，收据补齐前阻止该对象下一次写入；不能在两个独立写入之间返回普通失败后允许重做。命令目录、节点配置和桌面偏好分别保存最后一次发布标记，在允许后一次保存前补齐原收据；无需把已有数据迁入新数据库。

聊天沿用已有 operation、摘要和原生收据；公共身份映射须持久且一对一，不能重新生成底层发送 ID。远端会话按配对归属和实际发送操作核对。重复的相同正文配不同操作身份仍是两次显式发送。

## 图编辑与人机并发

Web 批量删除是公共 `commands.delete` 的有界组合：同源适配 `POST /api/local-commands/delete-batch` 接收 `items: [{command_id, expected_revision, operation_id}]`（1—32 个不同命令、不同操作身份），完整检查批次形状后逐项派发，返回同顺序 `results: Response[]`。沿用人类主体及领域收据，不增加通用人类代理权限。CLI/MCP 使用现有 `batches.submit`（`on_error: continue`）组合相同操作及 `batches.get` 核对；全选由 `commands.list` 遍历同目录修订的所有页后固定集合，无隐式服务端 delete-all。跨项允许部分成功，运行占用或修订冲突按原机器错误返回，未知项保留原操作身份核对。

图仍属于命令，不新增第二套独立图存储。`commands.get` 返回完整可编辑配置、命令修订与能力；`commands.create/clone/patch/delete/validate` 使用统一模型。复制只复制配置并生成新命令/步骤身份，不复制脚本文件、运行记录或权限。新建和复制支持单次输入包含名称、图和元数据，避免必须先创建无效中间对象。

`patch` 按稳定 ID 描述添加/删除/修改步骤、连接/断开边、调整顺序/坐标和命令属性，保持参数数组及空参数原义。先对副本应用整个修改，再归一化和检查图、名称及容量，最后一次提交；任何错误都不部分保存。`validate` 接收 `{command_id?, candidate}` 并返回归一化候选或领域校验错误，不写配置、不检查模型、不运行脚本。保存允许尚不存在的脚本；运行前沿用领域路径可用性复核。调用者可以比较候选和原配置得到差异。

单命令使用自身修订，列表另有库修订。不同命令的有效修改可相继成功；名称唯一性、全库容量和运行锁在注册服务内原子检查。运行前再核验命令修订，修改与启动竞争只能有一个合法顺序。现有 HTTP 的库修订请求在迁移期间保留旧语义，由同一服务适配，不能直接把旧 token 当命令修订。

原编辑器继续持有未保存输入、选择和撤销历史。外部调用通过[编辑器内部接口](draft-handoff.md)读取、修改或提交具体窗口的普通草稿；接口不创建可见控件。

## 运行、日志与保留

`commands.run` 返回明确接纳事实及 run ID；`runs.get/list/wait/stop` 指向具体实例。停止集合固定于提交时，迟到请求不停止新增实例。图和聊天的并发分别受限。脚本步骤共享 8 个名额；单命令最多 8 个活跃实例、节点最多 32 个，聊天一个生成槽；达到上限明确拒绝，不在客户端无界排队。

观察请求有独立 context；等待超时、MCP 请求取消和客户端退出仅释放观察资源。已接纳运行由节点持有。接纳前可以取消且必须返回确定拒绝；接纳点附近取消但结果无法证明时，返回/保留未知并可按操作 ID 查。显式停止保留原领域的“请求停止”和“确认结束”区别。

图运行增加有限历史。终态摘要和写请求收据保留 30 天，单节点最多 100,000 条或 64 MiB；活动和未核对记录不按期限删除。保留承诺期内容量满时拒绝新写入，不提前清除去重证据。过期清理只处理终态且可安全清理的对象；长期未核对记录达到预算时要求诊断处置。摘要不复制最大 4 MiB 图快照，完整配置快照跟随详细运行记录另计预算。

详细运行记录及日志按 7 天、每命令最近 10 个已结束轮次、节点合计 2 GiB 三者先到者淘汰；活动轮次和恢复证据不参与淘汰。当前轮既有每实例 256 MiB、每命令轮次 1 GiB 及超限停止语义不被替换。节点活动日志与详细元数据合计上限为 4 GiB；接纳前预留每实例 4 MiB 的元数据空间，输出按实际帧字节原子计数。32 个最大活动实例的元数据预留为 128 MiB，摘要另行按 4 KiB 预留；超过预算先拒绝新接纳，运行中输出失败按原日志故障路径停止。

查询明确返回详细记录/日志是否保留、保留截止或容量淘汰事实及 `log_complete`；缺失/过期与“成功但无输出”分开。删除命令清理配置和其可删除日志，但留下不含脚本内容的最小接纳/结果收据，旧请求不能复活被删除命令。安装升级保留可核对记录，回退遇到较新 schema 明确拒绝写入。

日志公共服务在现有原始帧和解码上下文之上经 [log_pager.go](../../internal/localcommands/log_pager.go)（`ReadDecodedLogPage` / `PaginateDecodedLogPage`）提供共享解码分页原语，供自动化 `logs_read` 与持续会话平台日志工具共同复用，同时保留各自游标签发、鉴权、初始读取位置与预算计算语义，保留 stdout/stderr、步骤、时间、游标和编码。支持现有 UTF-8、GBK/GB18030、Big5、UTF-16 LE；跨帧、跨页、BOM、无换行和非法字节规则由一套用例固定。Go 与 UI 共用固定编码表及逐字节对照用例。公共日志保留块和流，UI 的行拼接只负责显示；文本分片额外限制 JSON 转义后大小，不能因控制字符膨胀超过响应预算。

## 会话与普通设置

会话操作固定 node/role/conversation/operation，调用已有 `conversation.Service`，不代理任意 Gateway RPC。发送使用与 UI 相同的 prepare/enqueue 和核对规则；`queued` 仍只是有界 RAM 托管，原生 accepted 才表示持久接收。节点重启不自动重发尚未接收的正文，自动化收据不成为新的正文存储。停止回复只针对明确已接收轮次，不撤回用户消息，也不暂停后续派发。

队列、活跃会话、事件和收据按调用者授权过滤；现有服务每次附带的整节点队列摘要不能直接透传给权限更窄的客户端。公共层保留返回 `busy` 的必要信息，但不泄露其他会话正文或 ID。内置助手通过工作区平台桥向其他节点发消息。系统拒绝向自身发送，受委托的轮次不能继续转发。

`conversation_results` 和 `node_chat_read` 的 `results` 操作使用相同的会话序号和结果格式，与运行时历史的分页游标相互独立。

普通设置只允许名称、语言、主题、快捷键和现有凭据已支持的有效模型选择，沿用运行中模型配置保护。运行时路径、凭据引用、授权目录、网络监听/信任配置不从普通 patch 修改。只读诊断与显式模型/工具诊断分开，后一项可能消耗模型额度并声明影响，不由发现或健康查询自动触发。纯界面偏好在无桌面时可读取；需要实际注册热键或展示窗口时明确返回桌面不可用，不妨碍命令或会话操作。

`desktop.retry` 属于日常编辑能力，复用快捷输入控制器的显式 Retry，重置自动恢复次数限制并按已保存配置准备宿主、注册原热键，不写配置或恢复默认值。与设置修改、自动恢复和退出共用控制器串行规则；已有健康宿主和热键可直接复用，不强制重建。存在交互桌面但功能关闭时保持关闭，无交互桌面、配置损坏、旧资源清理失败、热键冲突或节点退出中则返回相应失败及实际状态，不另起第二个宿主。它是显式恢复操作，不由状态读取触发；沿用公共写操作身份和收据，重复查询原请求不额外恢复。

`settings_get` 同时返回 `desktop_shortcut`（`ShortcutStatus`：包含 `supported`、`available`、`enabled`、`conflict` 与状态提示）及 `auto_start`（`AutoStartStatus`：包含 `supported`、`available`、`enabled`、`conflict`、`disabled_by_os`、`mechanism` 与状态提示）；可批处理写操作 `settings_desktop_shortcut`（输入 `{enabled}`）复用 `internal/launch.ShortcutManager`，`settings_auto_start`（输入 `{enabled}`）复用 `internal/launch.AutoStartManager`，分别按当前用户桌面快捷方式或登录启动项实际归属与系统启动项启用状态创建、更新、恢复或移除 `Asterhand.lnk`，保留未安装态与外部冲突保护，不改写 `desktop-settings.json` 修订或 `installation.json`。执行前写入 `operations.State` 预期开关意图，进程在提交后、收据完成前中断时，由 `operations.get` 核对磁盘快捷方式实际归属（`settings_auto_start` 还须核对 `!disabled_by_os`）是否与已记录意图一致再完成收据。

## 批处理、分页与公平性

批量读取最多 100 个 ID；列表默认 50 项、上限 200，默认摘要不携带整图或正文。图修改单请求上限沿用现有 1 MiB，并继续受 64 节点/512 边等领域限制；普通控制响应目标不超过 64 KiB，显式完整命令或校验候选图响应允许独立的 1 MiB 预算。超过对应响应预算时使用有界分页/片段或明确拒绝，禁止截断字段后当作完整配置。日志页保持现有原始字节和扫描预算，文本膨胀后仍需分页。大整数和字节偏移使用不会丢精度的协议表示，游标绑定对象、修订、筛选和编码，不按页码猜测。

首期批量变更/启动每批最多 32 项，单客户端并发分派最多 4；不绕过领域槽位。批次固定条目顺序、逐项身份和摘要，支持遇错停止后续分派或继续；已经接纳的条目不撤销。批次接纳必须可查询，进程重启后未分派项明确标记为未执行，不自动续发；客户端重试先查原条目，再决定是否重新提交确定未执行的项目。未知项不得按失败重做。单图修改是原子的，跨图/设置/执行组合无整体事务承诺。

日志/历史/列表查询、长等待和新写入分别限流；等待单次最多 30 秒，单客户端最多 4 个长等待，节点总等待并发为 16。控制请求保留独立容量，停止和核对不会被日志读取占满。节点共享限制按认证主体统计，不能通过多开 MCP 连接绕过；UI 与 agent 同时使用时需验证交互响应及执行名额的有界公平性。

## 版本、安装与验证

发现响应声明公共 API 版本、逐项能力和预算，MCP 协议版本与 Asterhand 业务版本独立。未知主版本拒绝，新增可选字段按双方声明处理；不静默忽略影响副作用的未知参数。CLI/MCP 随同一应用构建分发，版本不兼容时给出可诊断错误，帮助/版本命令不要求节点在线。

使用[官方 Go SDK v1.7.0](https://github.com/modelcontextprotocol/go-sdk/tree/v1.7.0)处理 stdio 协议协商和工具调用。固定模块及传递依赖见 [go.mod](../../go.mod) / [go.sum](../../go.sum)，校验使用 `go mod verify`；构建脚本收集每个模块的 LICENSE/NOTICE，额外分发 WHATWG 编码表许可。实际兼容证据是同版 SDK 客户端连接构建出的 MCP 进程；其他客户端需独立验证，不能把 SDK 支持列表当作产品实测。

验收状态、验证方法与专项环境边界见[验证说明](../development/features/agent-automation/validation.md)。操作覆盖登记与构建守卫见[开发治理设计](../development/design.md)。

## 桌面 Harness 的协作视图边界

[面板热更新](../development/features/desktop-panel-hot-reload/plan.md)复用本机 Named Pipe 与 TLS 1.3。私有 `GET /v1/panel-html` 拒绝查询参数与 Origin，禁止缓存。Bearer 认证后与面板操作共用鉴权，要求受管调用方、启用面板、非零协作授权代次、read、collab 和 workers 全范围权限。拒绝返回 403，缺少提供方或宿主不支持返回 404。应用层注入页面生成函数，成功返回 `api_version`、`instance_id`、`source`（embedded、live 或 live_error）和 `html`，序列化 JSON 总量上限 4 MiB，超出返回 500。

Codex 的宿主读取与[引导页回读](../development/features/codex-panel-bridge-reload/plan.md)是对同一资源的独立请求。两次均复核调用方、授权代次和返回时权限。引导页只允许读取本面板 URI，旧入口中的业务内容不执行。权限失效立即停用；超时或节点暂不可用时允许手动重试只读请求，不重放派发、审批或其他写入。Antigravity 保持单次读取。

每次 `resources/read` 在锁内确认激活并取得本地备用页，锁外刷新凭据并限时 5 秒拉取，返回前重新检查面板仍在启用。凭据丢失、403（含损坏响应）、取消、超限或无效响应均终止读取。节点不可达时可用驻留进程内嵌页。旧节点返回 400 invalid_request 或 404 时仅在 capabilities 在线复核身份、面板开关与 collab 权限通过后允许回退。下一次读取重新请求，URI、MIME、元数据与公开操作清单保持不变。

AUTO-HARNESS-10 复用受管桌面 Harness MCP 注册，并在[面板宿主协议层](../../internal/automation/mcp_panel.go)通过按调用方查表的 `panelHostProfile` 封装宿主差异（名称、视图资源 URI、打开策略 `panelOpenMode`、可见性、资源/入口元数据、是否允许表单审批、是否向无 UI 目录连接暴露入口及是否要求有状态握手；当前支持 `codex` 资源 `ui://asterhand/codex/panel-v1.html` 与 `antigravity` 资源 `ui://asterhand/antigravity/panel-v1.html`，正常读取由在线节点供给页面，`RunMCPWithPanel` 注入的内嵌页用于兼容回退）。节点在 `capabilities` 传达有效开关；MCP 层将面板状态显式拆为 `allowed`（主体开关与 `collab` 权限）、`listed`（Codex 向无 UI 目录连接按 [Thread Entrypoint](https://github.com/openai/mcp-extensions/blob/main/docs/spec.md#thread-entrypoint) 暴露仅 App 可见的只读 `panel_open`；Antigravity 设 `ListEntryWithoutUICapability=false`，仅在客户端声明 `io.modelcontextprotocol/ui` 后才暴露 `panel_open`，确保无 UI 的交互式 `agy` CLI 工具集、资源与全局 `mcpInstructions` 零面板残留）与 `active`（客户端声明 UI 能力后挂载静态资源与回调工具，且仅当 `profile.AllowApprovalForms && caps.Elicitation` 成立时挂载 `panel_review`——Antigravity 因预检确认 `elicitation/create` 无弹窗自动取消而设 `AllowApprovalForms=false`），并在首次连接和动态策略/握手变化时按目标集合做声明式工具与资源增删同步。关闭开关或撤销发起权限时撤下入口。

只有声明 `io.modelcontextprotocol/ui` 的连接可调用入口、加载静态资源、使用面板回调和触发首次自动打开。手动打开以空参数请求当前对话的协作者列表（Antigravity 的 `panel_open` 声明 `visibility: ["model", "app"]` 与 `com.google.antigravity/ui` `aux_pane` + `hideFloatingComposer: true`，并在 `CompactOpenResponse=true` 下仅向模型返回精简 `{opened: true, host}` 避免整页元数据污染主控上下文，由 iframe 独立调用 `panel_read({action: "workers"})` 加载目录），无关联轮次时返回空列表。工具请求带来当前线程/对话线索（Codex 为 `threadId`，Antigravity 优先 `_meta["antigravity.google/conversation_id"]` 并兼容回退 `_meta.conversationId`，绝不读进程环境变量），启用期间在 `workers_send` 接纳时按调用主体、宿主与目标的双侧能力交集（`SupportsDesktopPanel && SupportsPanelView`）与线程关联轮次，无需共享对话快照。缺失线程线索时返回带本地化键 `err.desktop_panel.thread_required` 的错误。线索不进入业务参数或操作摘要。

Codex 的首次派发和手动入口使用同一资源。资源内容的 `_meta["openai/ui"]` 与 `_meta.ui` 均只列出 `fullscreen`，首选值也为 `fullscreen`。常驻 MCP 进程生成这些元数据，更新节点后还需重载该连接。

显示模式只决定面板的展示位置。原消息中的打开按钮关联首次 `workers_send` 的结果，侧栏菜单通过 `panel_open` 注册的[线程入口](https://github.com/openai/mcp-extensions/blob/main/docs/spec.md#thread-entrypoint)新建标签。保留菜单打开的标签再点击原消息时，宿主可能同时显示两个独立视图。两个入口均可重开原任务，重开时任选其一即可。服务端不关闭或合并宿主标签，重开视图不会再次派发任务。

`workers_send` 的工具定义不声明视图。由节点在首次接纳时确定是否请求展示，经内部本机响应头传递一次性标记，MCP 按 `profile.OpenMode` 分发：Codex（`panelOpenOnSendResult`）在成功结果的 `_meta.ui.resourceUri` 返回资源地址（操作回执、模型文本、公共 JSON 和 CLI 均不携带）；Antigravity（`panelOpenViaEntrypointTool`）仅在 MCP `content[0].text` 的 `next_step` 前置一次性调用 `panel_open({})` 的提示（结构化 `Response`、操作回执与 CLI 输出零改动）。手动入口成功时记录已使用面板，普通列表刷新不写标记。后续派发仍携带线程线索，面板在可见时自行读取。

[桌面面板](adr/007-desktop-harness-panels.md)通过局部视图刷新日志和进度。读取不调用会认领问题的 `workers_wait` 和 `workers_wait_any`，不延长人工倒计时，不发送模型请求。MCP 工具参数按读写分离为独立的 `panelReadArgs`（`panel_read`）、`panelActionArgs`（`panel_action`）与 `panelReviewArgs`（`panel_review`），均启用严格 Schema 拒绝错位字段；宿主名称、表单审批与增量预览能力由 MCP 在 `panel_open` 与 `panel_read(action="workers")` 响应上以结构化 `host` 字段（`PanelHostInfo{id, name, review_available, preview_incremental}`）无损附加，节点侧 `panelWorkers` 同步返回顶层 `preview_incremental: true`，不原地篡改 `detail` 响应。`panelReadArgs` 使用 `OptionalString` 严格校验 `detail` 专用可选参数 `preview_mode`（`incremental` | `skip`）与 `preview_cursor`（非 `detail` 动作携带、显式空值或非 `incremental` 携带游标均返回 `invalid_parameters`）。服务端活跃预览缓冲容量对齐 `MaxResultBytes`（`2 MiB`）、单响应切片上限 `32 KiB`，以单调 `segmentSeq` 与 UTF-8 字节偏移构成不透明游标 `"<segmentSeq>:<byteOffset>"`：增量模式按 `preview_delta`/`preview_cursor`/`preview_has_more` 续传（旧代次自动从 0 替换自愈，`offset == total` 返回合法空增量，仅触及 2 MiB 且读至末尾才置 `preview_truncated`）；省略 `preview_mode` 的旧快照模式严格省略全部增量字段并按 `p.truncated || hasMore` 置 `preview_truncated`；`skip` 模式跳过预览读取零字节返回。节点侧投影（[automation_panel_view.go](../../internal/app/automation_panel_view.go)）采用显式白名单 DTO（`panelWorkerView` 携带 `harness_id`/`supports_steer`、`panelTurnView` 携带 `answer_item_ids`、`panelInteractionView` 携带 `can_review` 以及私有 `workdir`/`read_paths`/`write_paths`/`network_requested`/`network_target`/`scope_incomplete`，有分列路径时省略重复汇总 `paths` 且超 18 KiB 预算时同步裁去过长路径并标 `details_truncated` 指向 Asterhand Web）杜绝内部字段默认外泄，[automation_panel.go](../../internal/app/automation_panel.go) 的内部 `panelReceipt` 从 `operations.Receipt.Result` 透传可选 `delivery_mode`（如 Claude Code 的 `"tool_boundary"`）供面板在插话回执中展示对应生效提示，且 `fitActivity()` 在 `automation.MaxResponse - 2 KiB`（62 KiB）预算内按“旁白优先于预览”分配空间——先按序保住首条完整旁白，再从原始预览分片副本对 UTF-8 边界二分调用 `PanelActivity.TrimPreview` 并整包复测序列化字节，不注入 `"..."` 且无损回退游标（预算占满时可安全裁至 0 字节保留起始游标与 `preview_has_more: true`）；`panelDetail` 仅把完整非截断的提问与 `can_review == true` 的审批转发至 `PanelShowing`，避免宿主或目标不支持面板审批时误抑制浮窗（当前按双侧能力交集支持 Codex Desktop 与 Antigravity App 展示 AGY、Codex CLI 与 Claude Code CLI，其中 Codex Desktop 支持原生表单审批三者）。

在[注册表槽位调度](../../internal/automation/registry.go)中，私有通道 `_desktop_worker_view` 统一按主体权限（`DesktopPanelEnabled` 与有效 `CollabCallerEpoch`）校验、不写死特定厂商 ID，并按子动作隔离外层并发槽位：直接域读取（`open`/`workers`/`turns`/`detail`）外层占 1 个 `read` 槽；单次审批准备（`review`）外层占 1 个 `control` 槽并在等待宿主表单前结束节点请求释放该槽；经 `call.Run` 委派至公共操作的动作（`logs`/`result` → `read`、`send` → `write`、`receipt`/`steer`/`reply`/`cancel` → `control`）外层跳过占位，由公共操作定义精确记账一次真实桶槽位，既消除双扣又确保读槽满载时不阻塞插话、回答、停止、回执核对与审批。

面板停用即拒绝后续面板访问（工具未卸载前返回 `forbidden`，卸载后返回未知工具或宿主 `permission_denied` / `has no enabled MCP App` 错误），普通 MCP 仍按既有的工具集策略运行。对携带 `io.modelcontextprotocol/ui` 扩展的桌面宿主连接，即使初始化时面板开关尚未开启，MCP 层也会在 `initialize` / `server/discover` 响应中声明 `Capabilities.Resources{ListChanged: true}`（关闭态 `resources/list` 仍为空、无 UI 的交互式 CLI 不声明该能力），从而支持 Web 运行期热开启开关后免重启宿主直接加载侧栏资源。开启 Codex 面板即信任官方 Codex Desktop 收集[单次审批](adr/008-codex-desktop-approval.md)，开启 Antigravity 面板不开放宿主表单审批。仅 App 可见的 `panel_review` 只发起表单，服务端取原始待办并在等待前释放节点请求，提交时再次核对权限和归属。模型、CLI 和批处理均不增加审批命令。对 `server/discover` 探测：Codex 在同时声明 UI 与表单能力时返回方法不可用引导有状态 `initialize` 协商表单；Antigravity 当探测未携带 `io.modelcontextprotocol/ui` 扩展时返回方法不可用引导回落 `initialize`，避免无 UI 元数据的探测误判。具体宿主行为见[Codex 首期验证方案](../development/features/codex-desktop-antigravity/preflight.md)、[Antigravity 原型验证](../development/features/antigravity-desktop-codex/preflight.md)与[架构重构计划](../development/features/desktop-panel-architecture-refactor/plan.md)。

## 多 Harness 工具集裁剪与稳定 MCP 入口（Milestone 1—2 已实现并通过本机用户验收）

本节对应[多 Coding Harness 中介计划](../development/features/multi-harness-broker/plan.md)与 [ADR-005](adr/005-harness-mcp-lifecycle-and-dynamic-toolsets.md)：

- **工具集分层与受限主体**：在 `automation.Definition` 上增加工具集标签（`core`、`general`、`collab`）。`core` 仅保留底座操作（`capabilities`、`operations_new_id`、`operations_get`）；`batches_get` 与 `batches_submit` 成对归属 `general`，避免纯 `collab` 模式下露出孤立的批处理读取工具。每个受管 Harness 建立可撤销的受限调用身份与独立 `Principal`，其有效权限统一作用于 `tools/list`、`Dispatch`、`batches_submit` 子项、`operations_get` 与 `batches_get` 逐项收据查询（返回前均按原操作所属工具集与最新权限复核，防止查询期间撤权泄漏旧收据）与客户端本地 `node_start`（安装版经 `launch.StartOperation` 按在线校验后的受管主体 `"harness:<caller_id>"` 持久化启动收据并在获取启动锁前后复核 `general` 工具集与 `execute` 角色；若启动前最后一次权限校验失败且尚未调用 `launchLocked`，在锁内原子撤销本次新建的 `prepared` 收据并透传原始错误以允许恢复后按原 ID 重试，撤销写盘失败时单独报持久化异常；实际派发 `launchLocked` 后的失败/断连继续保留 `prepared` 收据并返回 `result_unknown` 供对账；受管调用方经 `operations_get` 补读 `start:` 前缀收据时在读取前及命中后返回前两次复核同一主体与 `general`/`read` 权限，其他主体不可认领，校验时保留 `node_unavailable` 等传输错误分类且对缺失或 `null` 的 `roles`/`toolsets` 报 `invalid_response`，普通非 `start:` 收据零额外开销直查守护进程）；吊销整份凭据与仅关闭单个工具集开关（按剩余开关实时重算权限）严格区分；长驻 MCP 子进程在每次调用与定期轮询时自动与磁盘凭据同步（删除即失效，重签自动恢复）；无 `--caller` 的既有直连入口明确定位为当前 Windows 用户显式全量本机入口，同时在文档中诚实声明同 Windows 账户下的策略保证边界。
- **统一操作名规范（全量 `[a-zA-Z0-9_-]`，禁止 `.`）**：经实测，Antigravity 懒加载 MCP Schema 缓存对名称含 `.` 的工具会将 `parameters` 置为 `null`，且 OpenAI / Anthropic 等主流模型工具注册表均要求工具名仅包含 `[a-zA-Z0-9_-]`。全仓所有公共自动化操作（CLI、HTTP、无 `--caller` 直连 MCP 与受管 Harness MCP）统一直接使用下划线规范名（如 `workers_create`、`harnesses_list`、`operations_new_id`），彻底移除边界点号↔下划线双轨转换，使 CLI、MCP、Schema 描述与 `capabilities` 100% 一致；由 [automation_coverage_test.go](../../internal/app/automation_coverage_test.go) 从源头强制守卫全部操作名合法字符集；所有公开写/读入参 struct 字段均须附带清晰的 `description` tag（及适用时的 `enum` tag）。
- **双通道模型可读响应与预算公开**：`mcpResult` 对 `operations_new_id`、`operations_get`、`capabilities` 及全部 `harnesses_*`、`workers_*` 在保留 `structuredContent` 的同时，向 `content[].text` 投影有界、面向模型的结构化文本（避免与内嵌 `next_step` 重复拼接，并在超过 `48 KiB` 单响应文本上限时保留最小定位字段与精确指引：单轮入口保留 `turn_id`、`worker_id`、`state`、`truncated`、`result_bytes`、`next_cursor`、`triggered_turn_id`、`error_code` 等字段，`workers_get`、`workers_list`、`workers_create`、`workers_close`、`workers_logs` 及全部单轮写/控制返回均在公共层按真实序列化 JSON 字节数实施统一预算（业务数据上限 `44 KiB`，配合收据与封装稳妥落在 `64 KiB` 公共响应上限与 `48 KiB` MCP 文本上限内）：普通响应放得下时原样完整返回；超限时优先省略长 `role_hint`/`warnings`（在 `Worker.details_omitted` 明确列出省略字段名，存储完整配置不变）并分级压缩重字段，最终仍超预算则从空对象按显式白名单构造最小摘要（绝不带着超限对象穿透到 `registry` 清空 `Data`），其中 `workers_get` 整包超预算时优先省略 `role_hint`/`warnings` 并复测整包大小（历史为空且仅省略配置字段时直接返回 Worker 身份与空轮次列表，配置省略后即放得下时完整保留轮次 `partial_output`）；`workers_list` 使用 `automation.EncodeCursor` 将键集游标绑定至调用主体、查询筛选与作用域列表修订（`cursor`/`has_more`/`next_cursor`），翻页期间若目标列表发生新增、轮次更新或关闭导致修订变化则明确返回 `conflict` 提示重新查询（避免静默漏项），且最小摘要始终保留 `session_auto_approve` 等授权状态，仅在最小摘要仍超限时缩页并返回可续读的 `next_cursor`；`workers_logs` 支持正序（`after_seq`/`next_after_seq`）与倒序尾部（`tail`/`before_seq`/`earlier_before_seq`）双向预算分页，单条摘要超限时截短并显式标 `truncated: true`；`workers_steer`/`workers_reply` 始终保留 `delivery_mode`、`request_id`/`escalate_at` 等操作结果；MCP 侧保留同类精简兜底）；`capabilities` 公开通用自动化限额、Worker 运行预算（`worker_wall_clock_seconds`、`worker_max_wall_clock_seconds`、`worker_stall_seconds`、`worker_max_active_turns`）及当前安装可用 CLI 路径 `cli_path`；`workers_send` 为纯写立即返回 `turn_id`（支持可选 `wall_clock_seconds` 30..3600s，不混入 `wait_seconds`，避开 40s/45s 超时与幂等摘要冲突；`workers_create/send/cancel/close` 接入 `reconcileAutomationOperation` 修复领域落盘后、公共收据完成前的崩溃窗口），等待走独立 `workers_wait`（默认返回紧凑视图，不嵌套整份 `Turn`，将 `progress`、`error_code`、`error_message`、终态 `after_vcs`、过期标记 `expired` 与 UTF-8 对齐的 `next_cursor` 提升至顶层，按需可传 `verbose: true` 取回完整 `turn`；已完成轮次的正文或非成功终态留存的部分正文因保留期或容量被淘汰时与 `workers_result`、`workers_wait_any` 一致显式返回 `expired: true` 并保留历史 `result_bytes`（其中 4 KiB `partial_output` 摘要由单轮 `workers_wait` 与 `workers_result` 返回，批量 `workers_wait_any.items[]` 仅返回 `expired` 与 `result_bytes` 以控制批量响应预算；`workers_wait` 同步撤掉 `workers_result` 分页提示），读库出错直接传播错误而不伪装为空答案；整份响应同样按序列化后 JSON 字节数实施 `46 KiB` 预算，优先按序交付完整 `commentaries` 并返回 `delivered_commentary_seq` / `commentaries_truncated` 分页续读游标（若超大 `pending_interaction` 导致单页连首条完整旁白都装不下，必要时在本次 `workers_wait` 视图内压缩其重字段并保留 `request_id` 与全文查阅指引，确保分页游标必然前进且不改写人工审批界面所见完整命令；运行中或等待态存在未读分页旁白时，`next_step` 显式附带 `wake_on_commentary=true` 且服务端立即唤醒返回已缓冲条目），再用剩余预算按 UTF-8 边界填充 `answer` 预览与精确 `next_cursor`（含无余量时的 `"0"`）以继续通过 `workers_result` 读全，同时兼顾 `64 KiB` 公共上限与 `48 KiB` MCP 文本上限，避免已完成轮次显式续读多条 HTML 旁白与答案预览叠加超限）或多轮次批量 `workers_wait_any`（按整份响应序列化后字节数实施 `46 KiB` 预算，优先保留 `triggered_turn_id` 与各轮身份、状态、错误码、挂起交互等核心元数据——极端元数据或超长 `pending_interaction` 命令/路径/问题超限时渐进压缩 `after_vcs`/长消息及批量视图内 `pending_interaction` 重字段，同时保留 `request_id`、`kind`、处理方标志、有界摘要并附 `details_truncated: true` 与单轮查阅指引 `inspect_hint`，不影响人工审批界面与单轮 `workers_get`/`workers_wait` 查看完整命令——再公平水填分配已完成轮次最高单轮 `4 KiB` 的 `answer_preview` 与进行中轮次的 `commentaries`，余量再分配已完成轮次的归档 `commentaries`，使整份响应同时稳妥落在 `64 KiB` 公共响应上限与 `48 KiB` MCP 文本上限内，绝不因多轮长预览或大审批命令触发 `response_too_large` 丢失状态；预览截断时按实际交付的 UTF-8 字节数返回精确对齐的 `next_cursor`，无预览余量时返回 `"0"` 以供 `workers_result` 无缝读全；旁白因预算被省略或截短时区分最新生成序号 `latest_commentary_seq` 与已完整交付续读序号 `delivered_commentary_seq` 并置 `commentaries_truncated: true`（被截短条目同步标 `truncated: true`），调用方将 `delivered_commentary_seq` 传入 `workers_wait(after_commentary_seq=...)` 即可完整取回被截尾内容（`workers_wait` 通过 `OptionalInt64` 区分省略与显式 `0`：省略返回默认最近 2 条，显式 `0` 返回缓冲区中序号 `> 0` 的全部条目，避免续读前新增旁白导致第 1 条被尾部截断漏掉）；单次等待上限保持 `30s`，长任务通过后台调用 `asterhand-cli.exe wait <turn_id...>` 阻塞监听（总 `--timeout` 同时通过派生带截止时间的请求上下文约束在途调用并在回包后按总截止时间复核，超时返回 `wait_timeout` 与退出码 `8` 并保留截止前最后快照））；长审查正文与日志独立于 `8 KiB` 收据存储，通过 `workers_result`（底层由 `16 KiB` 固定分块表 `turn_result_chunks` 按主键 `(turn_id, chunk_idx)` O(1) 定位目标分块并兼容旧内联行，同时支持已完成轮次终答与非成功/未完成轮次有界留存的部分输出——部分输出明确标 `partial: true`、`answer_available: false` 且保留 4 KiB `partial_output` 预览；按整页序列化 JSON 字节数实施 `46 KiB` 预算，在 JSON 转义膨胀后仍取 UTF-8 边界最大可装前缀并以 `offset + 实际交付字节数` 返回 `next_cursor` 与 `complete=false`，同时在原始正文超过 `2 MiB` 存储上限被截尾时持久化并透传 `result_truncated: true` 以区分“读完留存正文”与“原始正文超限截断”，确保纯文本 MCP 客户端按 `content[].text` 逐页无缝拼回全文，兜底超限时亦提示按当前 `offset` 缩小 `max_bytes` 重试而不跳过未读页）与 `workers_logs`（支持正序 `after_seq` 与尾部 `tail=true`）分页读取；`ServerOptions.Instructions` 按当前开启的工具集动态拼接极简概要（每工具集一句，包含 `cli_path` 长等待/兜底提示）。
- **稳定入口、零断连热同步与多 Harness 托管对账**：正式安装根目录交付纯控制台转发二进制 `cmd/asterhand-mcp`（`asterhand-mcp.exe`）与 `cmd/asterhand-cli`（`asterhand-cli.exe`），均复用 `launch.ReadInstallation` 校验并自动向活动版本 `asterhand.exe` 透传 `--home <Installation.Data>`；守护进程通过受鉴权本地管道端点 `GET /v1/definitions` 提供当前工具定义与 Schema，长驻 `MCPHost` 严格区分节点重启瞬态离线（`node_unavailable` 等，保持已注册工具清单、启动时短有界重试、恢复后同 Schema 零 `list_changed` 刷新）与显式鉴权拒绝（`forbidden` / `authorization_required` / `toolset_disabled` 或本地凭据失效，立即清空受限工具）；检测到守护进程 `instance_id`、`policy_revision` 或调用方工具集/角色权限变化时自动拉取最新 `/v1/definitions` 并原位增删/替换工具、发出 `notifications/tools/list_changed`，仅在成功取得最新定义后再推进已同步版本记录（拉取瞬时失败时仍先按新权限立即下线已撤销工具，并在下次轮询自动重试），无需断开或重启已打开的外部客户端；`internal/harnesses` 在正式安装态自动为 Antigravity（原子单键 `mcp_config.json`）、Codex（官方 `codex mcp add/remove/get --json`）与 Claude Code（`~/.claude.json` 单键观察 + `claude mcp add/remove --scope user`）注册稳定入口并兼容迁移早期版本路径，DeepSeek Harness 按预检结论保留只读发现与路径覆盖；所有托管维护期望/观察状态对账与冲突保护且严禁整文件备份外部含凭据配置；关闭权限先在服务端闸门即时生效并发出 `notifications/tools/list_changed`。
- **轮次时间线读取**（对应[编程协作者轮次时间线计划](../development/features/worker-turn-timeline/plan.md)与 `AUTO-HARNESS-06`）：`workers_turns` 使用 `automation.EncodeCursor` 把 `(started_at, turn_seq, turn_id)` 三元组键集位置绑定到调用主体、`worker_id`、`workspace_id` 与 `filter`，参数不一致时旧游标返回 `invalid_cursor`，并在 `next_step`、机器 schema 与 MCP 文本超限重试指引中同步带齐原 `workspace_id`、非默认 `filter` 与当前页请求 `cursor`（超限时省略 `next_cursor` 并按不放大当前页条数的方式提示缩小 `limit` 重试，避免跳回首页或跳过当前页）；键集按不变的开始时间与序号推进，翻页期间新增的轮次只出现在首页，不会造成漏项或重复，因此不需要列表修订。整页按 `44 KiB` 序列化预算优先缩页并给出可续读的 `next_cursor`；当单条轮次自身因超长 `error_code` 等非身份字段超出单页预算时，按 UTF-8 边界裁剪超长字段并标注 `error_code_truncated: true`，保留轮次身份与状态可读。`workers_result(part="prompt")` 复用 `ResultPage`（新增 `part` 字段）：未记录任务说明的历史轮次返回 `total_bytes: 0`、`complete: true`，明细被保留期或容量淘汰时返回 `expired: true`；MCP 常规分页 `next_step` 与文本超限兜底均显式携带 `part="prompt"`。`workers_get.summary` 由单次聚合查询生成，不受最近 10 轮截断影响。
- **Worker 记忆控制契约**（对应[跨 Harness Worker 记忆控制计划](../development/features/worker-memory-control/plan.md)与 `AUTO-HARNESS-07`）：`harnesses_list` 与 `harnesses_get` 在 `capabilities` 暴露 `supports_memory_control`（`codex`/`claude-code` 为 `true`，`deepseek-harness`/`antigravity` 为 `false`）；`workers_create` 入参采用 `automation.OptionalString`（`json:"memory_mode,omitempty,omitzero"` + `enum:"default,disabled"`），在 CLI、MCP 与本地传输共享解码阶段区分“字段省略”（默认 `"default"`）与“显式传值”（由 `workers.NormalizeMemoryMode` 精确校验，拒绝 `""`、空白、非规范大小写及其他未枚举字符串，旧 SQLite 历史记录的空字段继续按继承宿主配置读取）；`Outcome.Summary` 与崩溃恢复 `OperationLookup("workers_create", ...)` 同步保留 `memory_mode`，`minimalWorkerSummary` 超预算兜底白名单显式保留 `memory_mode`（`workers_get` 超 `48 KiB` 极端 MCP 文本兜底与 `workers_list`/`workers_create` 正常及 44 KiB 业务视图压缩分离）。
- **协作 Harness 模型目录查询契约**（对应[协作 Harness 原生实时模型列表查询计划](../development/features/harness-model-catalog/plan.md)与 `AUTO-HARNESS-08`）：`harnesses_list` 与 `harnesses_get` 在 `capabilities` 暴露 `supports_model_catalog`；`harnesses_models` 归属 `collab` 工具集（`Role: "read"`，鉴权 `scopeHarnesses`），入参 `harness_id` 保持 `string`（不加 Schema `enum`，确保未知 ID 返回 `not_found`），并接受可选 `refresh` 与 `include_hidden`；输出受 `44 KiB` 领域 JSON 序列化预算控制（先缩描述与别名，再按默认/非隐藏优先保留条目，永不截断已保留条目的 `id`，超大默认项被丢弃时同步清空顶层 `default_model*` 字段），再通过 `mcp_text.go` 投影至 `48 KiB` MCP 文本并在超预算兜底中保留关键识别字段、默认模型与头部条目（含 `hidden` 标记）；`ServerOptions.Instructions` 在开启 `collab` 时提示可在显式指定非默认模型前查询 `harnesses_models`。
- **跨 Harness 点时上下文共享契约**（对应[跨 Harness 点时上下文共享计划](../development/features/worker-context-sharing/plan.md)与 `AUTO-HARNESS-09`）：`automation.Request` 新增顶层可选 `SourceHint`（`session_id` / `turn_id` / `call_id` / `origin`，经 `Client.remoteCall` → `transport.go` 透传至 `Call.SourceHint`，绝不入 `operations.Hash`，绝不携带客户端目录路径；CLI 按 `--caller` 白名单读取本厂商会话变量，MCP 读取 Codex `params._meta`、Claude 进程 `CLAUDE_CODE_SESSION_ID` 与 Antigravity 逐请求 `_meta["antigravity.google/conversation_id"]`（兼容回退 `_meta.conversationId`），绝不读 Antigravity MCP 进程环境变量）；`automation.Principal` 新增服务端专用 `CollabCallerEpoch`（`json:"-"`，由 `AuthenticateCaller` 在策略读锁内写入），`registry.go` 仅对 `ToolsetCollab` 复核代际以避免误伤在途 `general` 操作；`workers_create` 保持非批处理（`Batch: false`），新增严格解码的 `context_source` 对象，仅在 `fresh == true` 执行选源与冻结（重放 `!fresh` 直接返回原收据），不可变创建摘要 `CreateContextSummary` 随收据与 `OperationLookup` 共享，实时五态 `Worker.ContextSnapshot` 统一从 `worker_context_snapshots` 投影至 CLI/MCP 响应并纳入 `44 KiB` 领域视图与 `48 KiB` MCP 文本预算；快照正文不写入 `turn_prompts`、操作收据或运行日志。

`workers_steer` 接受运行中的 Antigravity 轮次。适配器在等待原轮 `session/prompt` 回执的同一事件循环内向 ACP 发送并发 `session/prompt`，由官方 `agy acp` 原生将当前轮完成归属交接至新 RPC 后返回 `steered=true`、`delivery_mode="native_rpc"`。若目标轮次正在等待权限审批或提问回答，`agy acp` 返回 JSON-RPC `-32603` 拒绝插话而不中断原轮；超时或轮次提前结束时返回 `steer_failed`。

受管 Antigravity 子进程默认继承宿主 `~/.gemini` 配置以保留用户第三方 MCP、skills、rules 与 plugins，同时注入 `ASTERHAND_MANAGED_WORKER=1` 和 `ASTERHAND_MANAGED_HARNESS=antigravity`。稳定转发器和当前版本的 `mcp` 入口先处理这一组合，通过独立的 MCP 服务完成握手并返回空 `tools/list`，不读取节点配置和 Caller 凭据；CLI 的 `automation` 和 `wait` 在相同条件下以 `forbidden` 和退出码 3 结束；此外适配器在 ACP `session/request_permission` 回调中对 `mcp_asterhand_*` 与 `call_mcp_tool(ServerName="asterhand")` 实施硬拒绝兜底。独立运行的 Antigravity Caller 沿用其原有主体与权限，详见[执行器决策](../executors/adr/010-antigravity-worker.md)。
