# 执行器与工具设计

## 同机开发节点的编程协作者

开发节点只管理本节点的 Worker 配置。按同一开发组串行检查和保存开关，已启用的其他节点需要用户确认后才能继续。写入准入由 Worker 服务在实际派发前统一执行，同组节点按当前工作树、准入时的工作树及目录包含关系检查冲突。冲突返回 `worktree_busy` 及节点名，不自动排队。正常结束后释放，停止未确认时按现有核对流程保留占用。只读轮次不取写锁。范围限于同组的 Asterhand Worker，不约束用户手动启动的编程客户端、普通命令或其他组。

每个节点在自己的 `harnesses.json` 保存设置。开发组目录的 `service.lock` 只保护短期核对和原子替换，不在等待确认或执行任务时持有。启用时只比较同组其他节点的 Worker 开关，包括已停止的节点。人工设置接口在同组已有启用者时返回 HTTP 409 和当前节点列表，确认时重新核对列表。读取失败时拒绝新启用，仍可撤销本节点已有授权。

节点在自己的 `workers/write-locks.json` 仅发布工作区根与工作树键。自动化和聊天工具只传递占用节点名，不发送其他节点的工作区路径、任务或记录。

- 配置保存和工作树写入准入在服务锁内尝试一次组锁。仅在锁被其他进程占用时，先释放服务锁再等待，最多重试约 3 秒，每次重新核对业务状态。目录权限或文件类型等错误直接返回。服务在组锁内核对其他节点的记录并登记占用，再保存待执行轮次。保存失败撤回占用。
- 对账成功提交后，在同一服务锁内更新内存占用。释放时若组锁正忙，其他节点仍按旧记录判断，后台维护在组锁可用后重新发布全部有效占用。其他写入错误在定期维护和正常关闭时重试。服务排空后若仍有未发布的变更，关闭流程为最终同步单独保留最多 500 毫秒的组锁等待时间，即使在取消后的宽限期内排空也会尝试补写。同步失败与其他关闭错误一起返回。
- 异常退出后旧范围保持有效，原节点重启时由持久轮次重建。优先从 Worker 补回缺失的根目录。只剩合法的绝对工作树键时，用该键覆盖整棵工作树。恢复和发布时检查两个字段，不发布残缺范围。读取损坏记录时拒绝新写入。停止未确认的轮次仍需核对。

## 聊天后台执行

工作区平台桥传递经准入的会话、聊天轮次和工具调用身份。节点在派发前持久记录关联，命令通过启动收据指向具体 `run_id`，编程协作者通过操作记录指向具体 `turn_id`。跟进时检查命令和 Worker 各自的历史，避免在追加工作后误读最新一次结果。接纳后执行不依赖聊天窗口保持连接。重启核对沿用同一关联，未确认状态不会触发再次启动。

结果按[会话消息协议](../assistant/conversations.md)写回。桌面提示可以关闭，不影响回信。命令名和实际终态可直接展示，协作者只提供有限的完成回复。摘要生成期间不持有命令或 Worker 的锁，不改变执行结果。已撤销轮次不再读取结果正文。

所有本地命令统一为[脚本图](script-graphs.md)，schema 4 只保存图、并发和超时属性，不迁移旧格式。运行管理器按命令归集多实例，各实例及其节点拥有独立身份、结果和日志；不进入任务引擎或模型会话。

[执行与恢复](managed-local-commands.md)定义实例选择、停止和恢复；[自动化设计](../automation/design.md#运行日志与保留)新增有界历史，替代下一轮立即清理全部旧记录的策略。

公共核心通过 CommandPolicy、ExecutionBackend 和 ExecutionClock 等[窄平台接口](managed-local-commands.md#平台边界与最小接口)注入系统能力；Windows shell、Job、令牌、句柄和路径等价规则留在首个 adapter。平台能力/当前环境检查决定是否可用，其他平台未满足受管清理等要求时明确 unsupported。公共核心不依赖快捷输入包或具体 WebView，后续平台沿用相同状态、日志、停止与恢复协议。

范围：OpenClaw adapter、公共配置和目录保护；未接入具体 coding harness。验证方法见 [公共流程契约](../development/features/provider-neutral-flows/validation.md)。

## 当前契约

[自动化操作](../automation/design.md#图编辑与人机并发)将命令管理、图预览/修改、启动、停止与日志接入相同领域服务。注册修改以命令修订防覆盖，全库唯一性仍串行检查；启动把业务请求与 run ID 随运行索引一起公布，窗口序号不再承担公共去重。结果/收据与大日志分别有界保留，过期拒绝重放，普通用户执行和既有图调度/恢复规则保留。`current.json` 仍是唯一执行接纳依据，`history.db` 只索引保留摘要与详情，不据其重启工作。脚本总槽位为 8，agent 同时最多占 6，人类可用全部空闲名额。

`Executor.Execute(ctx, Run) (Result,error)` 用于本机显式模型检查。Run 绑定本次探测的 ID、模式、本机回调、临时令牌和目标，Result 提供 ok/status/final/error。

`Runtime` 接口嵌入 Executor，提供 Describe、Validate、Discover、Check 和 ProtectedPaths。静态工厂只登记实际实现的 adapter，当前为 OpenClaw；Selected 在每次检查时按当前配置解析 adapter。环境管理使用同一工厂发现和诊断，应用入口不直接实例化具体 agent。

按需准入增加本地配置能力检查：公共层校验选择和凭据，adapter 声明聊天与诊断各自的本地安装条件，返回稳定 code/detail。检查读取固定数量的路径/包元数据，不启动 Node/OpenClaw，不递归校验依赖或请求模型；版本执行诊断仍由 Check 和实际 runtime 承担。能力 available 是“配置可尝试使用”，与手动 probe 通过分开。聊天使用同源本地规则，不依赖诊断插件。见 [按需配置决策](../assistant/adr/009-on-demand-model-readiness.md)。

将运行时专用选项放在 Config.runtime_options[runtime ID] JSON 中，由该适配器解析和校验；公共配置与 CLI 不声明厂商专用字段。CLI 用 --agent-runtime 和 --runtime-options（JSON 文件）选择及配置；旧 --node/--openclaw/--plugin/--provider 参数由此替代。历史 flat JSON 字段仅由兼容迁移模块读取，保存时移除，身份和凭据文件不改写。

适配器 ProtectedPaths 返回已知运行时、宿主、工具插件和模型插件保护目录。旧文件任务授权目录的配置入口已移除。持续会话写入使用独立的工作区，边界见[助手能力设计](../assistant/runtime-capabilities.md)。

用 Config.runtime_options_explicit[runtime ID] 标记显式选项。CLI 的 --runtime-options 将整个选项对象标为显式，普通启动/repair 保留它；自动选项随包目录发现和升级。旧无标记配置仅当宿主、入口、工具插件和当前模型插件均匹配同一历史包布局时视为自动，其余非空配置保留为显式。新 CLI 即使指定另一个完整包也保持显式；旧格式无法区分人为填写的完整包布局与旧自动值，按此兼容规则处理。

一次性执行仅声明 probe、工具回调和进程取消。原生事件、问答、恢复和审批不可用。`/api/settings` 返回能力描述与支持的模型提供者，服务端拒绝不支持的组合。

OpenClaw adapter 在启动前校验探测 ID、模式、本机回调和凭据引用。stdout 采用已验证 CLI envelope：status 为 ok/error/timeout，且 ok 标志必须一致；未知或矛盾状态返回适配失败。输入通过 stdin 异步写入，取消能同时中断阻塞写入和进程树。失败日志、最终文本与错误字段对已知凭据脱敏。

契约 fixture 以真实子进程模拟协议边界，覆盖成功/错误/无效输出、取消和阻塞输入；真实 OpenClaw 检查另行执行。新增 agent 要实现同一工具桥接和能力契约，并运行相同类别的契约及真实模型验证，不假设 Hermes 与 OpenClaw 的 API 相同。

Windows 在写入目标前把 Node 加入 kill-on-close Job Object；取消和服务退出结束整棵子进程树。真实进程 fixture 验证后代终止。Linux 使用进程组，其产物仅交叉编译。各次诊断的 runtime state 留在节点数据目录。

OpenClaw CLI 固定 `agent exec --message-file - --json --code-mode direct`，每次检查使用独立配置并受[应用诊断](../../internal/app/diagnostics.go)的三分钟超时约束。输出受限，模型必须成功调用本机检查工具。旧文件任务及相关问答、路由、取消回调已经[退役](../tasks/design.md)。

## 会话能力接口

持续会话使用与 `Executor.Execute` 并列的能力接口，产品语义由[会话设计](../assistant/conversations.md)维护，首版仅 OpenClaw 实现。持续会话有独立的工具注册和调用通道。

公共层依赖创建/打开/列举、发送、观察/核对、历史/完整消息读取、停止及能力描述。adapter 负责 native session/run/message/receipt 映射，保证公共稳定身份和事件合并。不同 runtime 的取消、流式、历史、重启恢复分别验证，未知能力明确拒绝；不把 `Runtime` 扩成所有方法必选的通用执行大接口。

首个 adapter 使用受管 Gateway，生命周期、凭据注入、认证连接与状态目录由后端管理。UI 不知道 WebSocket RPC、配置路径或管理凭据。本机可选模型诊断仍使用独立 `agent exec`；会话 state 与其 state 分开，禁止共享独占写入目录或接管用户已有 Gateway。

验收覆盖原生持久收据而非仅 HTTP/WS ACK、重复与迟到响应、cancel 与完成竞争、状态查询、历史代次/超长消息、无工具/管理命令旁路。实现前验证门槛与范围见[计划](../development/features/local-node-chat/plan.md)。本机工作区工具另按当前策略修订授权；类型化消息只展示执行事件，不授予能力。

## 聊天角色与运行时连接

OpenClaw 适配器通过[角色映射](../../internal/executor/chatbridge/role.json)把当前唯一的产品角色 `default` 映射到原生 Agent `main`。新建会话保存创建时的 `role_id`，历史绑定缺省时固定指向原来的 `default`。会话键沿用 `agent:main:asterhand:<会话标识>`，历史、媒体、工作区工具、回信上下文与提示词插件都使用相同映射。记忆检索沿用这个 Agent 的 OpenClaw 索引。其他角色不能回落到 `main`。后续扩展需同时提供独立的原生 Agent、人格目录与记忆路径，当前不新增 Agent、进程或角色设置。

切换模型等会改变配置指纹的操作沿用会话服务的空闲检查。可见聊天窗口查询连接时，若旧运行时仍存活且有效配置已经变化，复用原启动流程替换该运行时，期间返回连接中。并发查询共享一次启动。普通查询不会冷启动、重试失败的同一配置或向模型发送探测消息。

## 可选聊天提示词适配

组装时把内嵌文本的换行统一为 LF，保证 Windows 检出也能按模型收到的内容验证提示词摘要。[原生委派测试](../../internal/executor/conversation_delegation_test.go)在同一 Gateway 中先直聊再委派，核对创建结果保留角色，并检查实际模型请求的工具定义与提示内容。

提示词组装独立于 harness；适配器声明 replace/append/unsupported，实际状态区分 pending/applied/degraded。应用失败继续原生聊天，状态只携带安全的枚举与版本。默认保留 harness 原生身份、语气与行为，只适配能力和入口冲突；append/applied 为正常成功。OpenClaw 私有 Gateway 加载应用自带的可信提示词插件，before_prompt_build 使用 appendSystemContext 保留原生组装，llm_input 核实补充规则与当前授权工具白名单。隔离工作区开启原生角色文件初始化并保留已有定制；不读取工程或个人 home 的设定。工具权限仍由有效运行配置约束。详见[会话设计](../assistant/conversations.md)与[功能计划](../development/features/chat-prompt-interaction/plan.md)。

## 持续会话原生工具与轮内并发调度

OpenClaw adapter 按实际授权生成工具白名单，涵盖文件、记忆、进度、受限脚本、联网、本机媒体读取、预注册命令、编程协作者和配对节点助手消息。可信插件 `asterhand-workspace` 使用公开 `api.registerTool` 注册执行包装。提示词钩子与 `llm_input` 校验有效工具集合，生产配置离线预检验证核心工具重名与插件归属。完整清单见[本机工具能力设计](../assistant/runtime-capabilities.md)。

[提取聊天附件](../assistant/runtime-capabilities.md#提取聊天附件到工作区)使用 `materialize_attachment` 和私有桥动作 `attachment/materialize`。插件在批次封存时传入接收方的附件 ID，执行时只携带会话、轮次及调用身份。Go 依据工作区绑定调用会话服务，直接从归档流式复制并返回相对路径、字节数和摘要。Gateway 与模型无需接收归档路径或传输原始字节。

文件与进度工具委托公开 SDK `agent-harness` 的 `createOpenClawCodingTools`，记忆工具委托 `memory-host-search` 的 `getActiveMemorySearchManager`。文件调用使用绑定调用 ID 和在途计数的 `SandboxFsBridge`，只读和等待动作可取消，`cancel` 与 `end` 保留独立控制通道。配置使用 `tools.updatePlan: false` 和 `tools.deny` 屏蔽原生脚本及未授权工具。核心 `web_search` 与 `web_fetch` 由 `tools.web.search.enabled=false` 和 `tools.web.fetch.enabled=false` 抑制构造，两项工具名保留在插件白名单。`tools.deny` 另屏蔽核心 `pdf` 和 `view_image`，由插件通过 `read_pdf` 和 `read_image` 提供受限媒体读取。工作区总开关关闭时整个有效工具集为空。

`read_file` 与 `list_dir` 使用 `readCodingToolConfig`（`tools.fs.workspaceOnly=false`）。适配器从 Go 的 `os.UserHomeDir()` 注入插件配置 `userHome`，Gateway 自身保持隔离的 `HOME`。插件将 `file_path` 统一为 `path`，在 SDK 执行前绑定单一封存路径。每次调用的 `readBridge` 对 `readFile`、`stat` 和 `readDirectory` 都使用该路径，并拒绝写操作。这样 SDK 别名或扩展名归一化不会更改 Go 已封存的目标。`search_files`、`read_pdf`、`read_image` 也使用同一只读路径解析规则。

`write_file`、`edit_file` 和 `apply_file_patch` 使用 `writeCodingToolConfig`（`tools.fs.workspaceOnly=true`、`tools.exec.applyPatch.workspaceOnly=true`）及受管工作区桥。记忆和启动读取维持各自的工作区限制。Go 对五项只读工具将工作区内目标归入 `DefaultRoot`，将普通外部目标归入 `HostReadRoot`，按规范路径键封存并在每次 I/O 时核验。外部文件打开后校验最终句柄路径，插件配置不会扩大这一授权。见[本机只读访问和路径验证](../assistant/runtime-capabilities.md#本机只读访问和路径验证)。

工具模式的启动顺序是定位工作区服务与私有桥、写出工作区插件及 `pdf-worker.mjs`、校验选定的 Node 可执行文件、Worker 脚本和同一运行时下的 `node_modules/clawpdf/dist/index.js`，随后以 `ConfigurePDFRuntime` 把路径注入 Go 服务，再启动 Gateway。缺少运行时文件时返回 `pdf_runtime_unavailable`。插件配置的 `modelHasVision` 取自节点已选模型的 `llm.SupportsImages`，后续模型更换随 Gateway 指纹重建生效。`read_image` 使用 Go `media/read` 与公开图像 SDK，`read_pdf` 使用 Go `media/read_pdf`，解析进程归 Go Job Object 管理。进程、取消和资源配额见[工作区媒体工具契约](../assistant/runtime-capabilities.md#工作区媒体工具契约)。

`exec_command` 与 `process_control` 经私有 HTTP 桥交给 Go 调用 `internal/platform/sandbox`。脚本启动、审批等待和轮询分片最长 2.5 秒并进入 `waitSlots`，终止走 `controlSlots`，控制查询走 `ioSlots`。桥令牌只注入 Gateway 环境。`escalated`、`escalationReason` 与 `externalPaths` 由 Go 裁决，Gateway 进程不直接启动脚本。原任务 `Executor.Execute`、任务令牌及 create-only 授权目录使用各自的边界。

`web/search` 与 `web/fetch` 也走 `waitSlots`。Go 校验轮次、策略、封存工具名及参数摘要，原子消费执行资格后才读取缓存或联网。Node 插件使用 OpenClaw 公开 SDK 清洗 HTML 和包装不可信内容。两个 Web 工具共享 `DomainWeb` 出站声明，4 个 Web 调用上限计入全局 8 个活动调用。搜索服务、SearXNG 地址和搜索凭据的修订与确认模式的 `TrustRevision` 都独立于工具开关修订，不参与 `chatFingerprint`。出站策略与只读收尾见 [ADR-AST-015](../assistant/adr/015-brokered-chat-web-tools.md)。

节点内共享资源调度器按 `(Root, Key)`、范围（`exact/children/subtree`）与 `S/X` 模式协调轮内并发，详见[细粒度并发设计](../development/features/workspace-tool-concurrency/design.md)与[ADR-007](adr/007-workspace-resource-scheduling.md)：
- **两阶段封存、同批盲写冲突拦截与公平队列**：`before_tool_call` 只按批内顺序登记调用身份与输入指纹，不阻塞等待锁；各工具 `execute` 在同一微任务链收齐最终参数并一次原子封存整批声明（同一批次内若已有前序修改命中同一路径，后续盲覆写 `write_file` 直接以 `conflicting_batch_write` 拒绝，避免静默吞掉前序修改；有序管线与跨批次覆写保持允许），再一次申请全部资源与容量名额（最多 8 个活动调用、4 个修改调用、1 个记忆索引同步、64 项排队），冲突资源按批内顺序公平等待，不相交资源并行执行。
- **句柄隔离、原子预算与排空收尾**：每次低层文件/目录操作均校验精确调用身份、已授予范围与允许的效果模式；Windows 工作区内纯读采用独立句柄与 `FILE_SHARE_READ`，外部纯读采用只读访问和完整共享，并以 `GetFinalPathNameByHandle` 核对最终路径，修改保持相对父句柄打开、前像保存与排他新文件发布；容量采用原子预留账本，版本清理固定活跃前像引用。本地 HTTP 桥保留独立控制名额；取消、超时或进程退出必须等待全部在途子 I/O 排空并完成结果持久化（或转入 `unknown` 封锁新增修改）后才释放资源锁与轮次租约。
- **受限记忆枚举与代次同步**：记忆文件枚举限制在 `MEMORY.md`、`USER.md` 与 `memory/`，纳入 `memory_sources` 与 `memory_index` 资源域，使普通工作区修改可与 `memory_search` 并行，而同批先写记忆后搜索严格等待并命中最新索引代次。
- **受限脚本进程调度、四级停止与事后对账**：前台 `exec_command` 在同步等待窗（`<= min(timeoutMs, yieldMs)`）内在 `DefaultRoot` 和 `HostReadRoot` 各持有 `DomainFS("", subtree, X)`，并持有 `DomainMemorySources("sources", exact, X)`，一旦超出 `yieldMs` 转入后台即持久落盘 `<journal>/es_*.json`（`"started"`）并交由独立 `execManager`（单轮最多 `8` 个并发会话）托管并释放两个根的 `DomainFS` 锁，放行同轮只读、控制与其他脚本会话，同时由调度器 `exec_active` 写屏障延迟并发受管文件修改直至脚本退出（`internal/workspace` 按命令策略评估 `exec_policy.go`、审批前快照与 TOCTOU 复验 `exec_verify.go`、无状态命令词法解析与执行目标提取 `exec_command_parse.go` 职责分层）；`process_control` 仅声明 `DomainExec("control", exact, S)` 实现后台轮询、日志与终止；取消（`CancelTurn` / `CancelCall`）、轮次收尾（`ReleaseTurn(turn, true)`）与进程退出（`RuntimeStopped`）在 `s.mu` 锁外并行终止进程树、有界排空、清理 `<journal>/sandbox-temp`（清除只读位）并执行 `reconcileAfterExec`（刷新 `publishGen`、核对每个角色工作区的 `10 GiB / 10,000` 项上限、记录意外 reparse point 并保护已有文件恢复触发 `revision_conflict`）。

### 轮次释放与批次调度的锁顺序

工作区服务在[轮次开始和释放](../../internal/workspace/turn_scope.go)时协调工具、脚本与平台调用的清理。释放时先关闭新调用入口，等待执行结束，确认没有未结束的轮内调用后再对账并清除批次。等待进程退出期间不持有服务锁。

[登记](../../internal/workspace/batch_registration.go)先持有服务锁，由调度器在自己的锁内检查队列、批次并分配票号。只有新增调用消耗次数和活动预留。[封存](../../internal/workspace/batch_seal.go)先检查批次、成员数量和重复 ID，在锁外准备工具资源声明，再按服务锁、调度器锁的顺序重新检查并发布。重复成员会撤销整批，单项参数超限只拒绝该项。失败活动在释放调度器锁后写入日志，避免磁盘写入阻塞其他调用的调度。

## 多 Coding Harness 本地中介与协作（Milestone 1—2 与四家适配器已交付；角色模板与 Milestone 4.2 规划中）

### Worker 查询、结果与持久化职责

- [查询入口](../../internal/workers/service_query.go)组装 Worker 和轮次视图。[等待逻辑](../../internal/workers/service_wait.go)在订阅后重读状态，返回时释放订阅。它读取[中间反馈](../../internal/workers/service_commentary.go)与[结果和日志](../../internal/workers/service_result.go)，再由[多轮次响应裁剪](../../internal/workers/wait_any_budget.go)分配预览和反馈的字节数。裁剪仅作用于响应副本，分页游标按实际交付的正文计算。
- [存储入口](../../internal/workers/store.go)持有连接和锁。[Worker](../../internal/workers/store_workers.go)、[轮次](../../internal/workers/store_turns.go)、[结果正文](../../internal/workers/store_results.go)和[日志](../../internal/workers/store_logs.go)读写均使用同一个 `Store`。同时修改轮次与 Worker 的 `SaveTurnAndWorker` 保留单一事务，成功提交后再更新列表修订。
- [适配器契约](../../internal/workers/adapter.go)描述原生轮次和事件。[最终回答选择](../../internal/workers/final_answer.go)由正常完成和对账流程共用，保持最终正文与中断前部分输出的区分。[操作身份](../../internal/workers/operation_identity.go)集中维护去重、旧记录匹配和收据摘要。

### 原生进程与交互协议

[进程接口](../../internal/workers/process.go)由 Worker 适配器和模型探测共用。普通启动和带准入回调的启动分别调用现有 [Windows](../../internal/workers/process_windows.go) 或[其他平台](../../internal/workers/process_other.go)实现。标准错误只保留缓冲区允许的尾部字节。进程的关闭、等待和重新启动仍由持有进程的会话或探测任务控制。

Codex、ACP 会话和 Codex 模型探测共用 [RPC 回包类型](../../internal/workers/rpc_reply.go)，各自维护待处理请求并区分本地关闭和原生错误。[Codex](../../internal/workers/codex_interactions.go)与 [Claude](../../internal/workers/claude_interactions.go)分别负责原生交互格式。[ACP 权限处理](../../internal/workers/acp_interactions.go)为 DeepSeek 和 Antigravity 解析权限选项、构造回复并处理取消。[DeepSeek](../../internal/workers/deepseek_protocol.go)保留未设置交互处理器时的权限回复。[Antigravity](../../internal/workers/agy_interactions.go)分派权限与提问请求，分别使用[命令分类](../../internal/workers/agy_commands.go)和[原生提问表单转换](../../internal/workers/agy_elicitation.go)。

[交互协调](../../internal/workers/interactions.go)、[人工决策入口](../../internal/workers/interaction_human.go)和[调用方回复](../../internal/workers/interaction_reply.go)共用[回答校验](../../internal/workers/interaction_validation.go)，审批风险裁决按[硬底线策略](../../internal/workers/policy.go)、[命令路径提取](../../internal/workers/policy_cmd_paths.go)和[命令工作目录跟踪](../../internal/workers/policy_cmd_cwd.go)分层。按问题 ID 或题面匹配答案，单条自由文本最多补足一个尚未作答的问题。未显式声明必填规则的多问题请求沿用全部必答的兼容行为。

### Claude Code 会话

[适配器](../../internal/workers/claude_adapter.go)持有会话、活动轮次和当前进程。切换模型或推理强度时，已有轮次或指定原生会话的请求沿用原会话恢复。进程退出时先核对进程身份，再唤醒等待控制回复的调用方并结束活动轮次。长角色提示文件由会话随进程更换和关闭清理。

[消息读写](../../internal/workers/claude_transport.go)按行收发 JSON。写入时先检查帧大小，取得写锁后再检查进程、取消和写入前回调。[控制消息](../../internal/workers/claude_control.go)按请求 ID 匹配初始化和中断回复。原生工具请求沿用[交互转换](../../internal/workers/claude_interactions.go)，需要中断时先发送控制回复，再请求中断。

[事件处理](../../internal/workers/claude_events.go)核对进程身份并分派消息。明确属于其他会话的正文和结果不更新当前轮次。仅在会话 ID 匹配且收到有效接纳证据时发送一次 `turn_accepted`。中间文本、最终回答与中断前的部分输出保持各自的用途。

### DeepSeek 与 Antigravity 的 ACP 会话

[会话](../../internal/workers/acp_session.go)负责进程初始化、新建与恢复会话、重启和关闭。[通信](../../internal/workers/acp_transport.go)按进程和请求 ID 分派回包，进程更换后旧进程的消息不得消耗新请求。[轮次](../../internal/workers/acp_turn.go)串行处理启动，在同一个活动轮次上协调提示词写入、中断与回包等待。只有 [Antigravity 插话入口](../../internal/workers/agy_steer.go)能追加同轮提示，原请求与插话请求仍由同一个等待循环处理。

[配置索引](../../internal/workers/acp_config.go)保留会话初始默认值和当前生效值。[DeepSeek](../../internal/workers/deepseek_adapter.go)按本轮、Worker、原生默认值的顺序解析模型与推理强度。[Antigravity](../../internal/workers/agy_adapter.go)使用独立的启动配置，在[会话配置](../../internal/workers/agy_config.go)中解析模式、模型变体及各模型的默认思考强度。

[流式更新](../../internal/workers/acp_updates.go)在会话锁内核对身份并记录正文、工具信息和中间文本，解锁后通知调用方。DeepSeek 允许接收未附会话 ID 的更新，但这类更新不触发接纳。Antigravity 还要求会话 ID 匹配、提示词已发出且轮次未中断。[结果处理](../../internal/workers/acp_result.go)根据有效的停止原因补发尚未发送的接纳事件，优先处理策略阻止和通信错误，保留中断前的部分输出。

### 模型目录查询与探测

[`workers.Service.ListHarnessModels`](../../internal/workers/model_catalog.go) 检查适配器能力与 Worker 授权。它在服务锁外解析可执行文件和文件指纹，重新加锁后复核授权版本与手动路径。如果解析期间配置变化，最多重新解析一次。Codex 支持分别查询含隐藏模型和不含隐藏模型的列表。

[缓存](../../internal/workers/model_catalog_cache.go)按 Harness、可执行文件规范路径、大小、修改时间和隐藏模型选项分开保存。普通查询先检查授权版本与 5 分钟有效期，最多保留 16 个键，按最近使用时间淘汰。返回值与缓存各持有独立的列表副本。仅更新包装脚本所调用的底层程序时，文件指纹可能不变，可主动刷新。

[并发请求合并](../../internal/workers/model_catalog_flight.go)区分普通查询和强制刷新。缓存未命中的普通查询优先加入相同条件的普通探测，其次加入正在进行的刷新。强制刷新绕过缓存，只与相同条件的刷新合并。取消一个调用仅移除该等待者，最后一个等待者取消才会取消共享请求。

[探测执行](../../internal/workers/model_catalog_probe.go)先取得每个 Harness 的单个名额，再取得全节点的四个名额之一。不同视图在同一 Harness 上依次执行。取得名额后启动 20 秒超时计时，在隔离临时目录使用 [Codex](../../internal/workers/codex_model_probe.go)、[Claude Code](../../internal/workers/claude_model_probe.go) 或 [Antigravity](../../internal/workers/agy_model_probe.go) 的原生只读协议。进程恢复、结果提交及共享结果返回调用方时分别核对授权。提交时仅缓存 `ready`，`login_required` 清除对应 Harness 的旧缓存。

[进程管理](../../internal/workers/model_catalog_lifecycle.go)登记活动探测，配合[服务停机与撤权](../../internal/workers/service_lifecycle.go)追踪尚未确认停止的进程。锁内登记待停止对象，锁外取消并异步终止。`Close` 汇总停止结果，未能确认停止的探测不写入缓存。

[结果预算](../../internal/workers/model_catalog_budget.go)在服务锁外将领域结果限制在 44 KiB JSON 内。输出的模型 ID 保持完整，超大默认项与顶层默认模型信息一起移除。上游 10 页或 256 条上限引起的截断用 `upstream_truncated` 表示，本地预算裁剪用 `truncated` 表示。

### Worker 轮次接纳与执行

[发送接纳](../../internal/workers/service_send.go)在服务锁内按操作身份去重，复核版本和授权，保存轮次、原提示词及 Worker 状态。提交成功后登记活动轮次和可写工作树锁。释放服务锁后，[轮次驱动](../../internal/workers/service_runner.go)才打开会话、准备首轮上下文并启动适配器。调用方的请求结束不取消已接纳的轮次。

- [启动](../../internal/workers/service_start.go)在调用适配器前复查取消和授权。等待原生轮次 ID 时收到取消，仍需处理迟到的启动结果。明确未发送、已发送但未确认和进程停止未确认分别沿用各自的处理规则。
- [执行等待](../../internal/workers/service_execution.go)处理完成、取消和超时。[事件处理](../../internal/workers/service_events.go)更新活跃时间、进度和中间反馈。等待审批或输入期间暂停超时判断，同时达到执行时长和无事件时长上限时优先报告执行时长超限。
- [终态与对账](../../internal/workers/service_finalize.go)保留撤权、进程停止确认和上下文接收检查。停止未确认的可写轮次进入待核对状态，清理活动轮次时仍保留相应工作树写锁。

### 跨 Harness 上下文投递与恢复

1. [创建](../../internal/workers/context_create.go)在服务锁外[提取快照](../../internal/workers/context_extract.go)，提交时再次核对授权。来源为另一个 Worker 时，[只读查询](../../internal/workers/store_contexts_reader.go)在同一事务中选取轮次并读取正文，离开事务后脱敏和裁剪。[快照存储](../../internal/workers/store_contexts.go)负责创建、配额、过期和清理。
2. [编码预算](../../internal/workers/context_budget.go)按实际请求格式计量。[首轮投递](../../internal/workers/context_delivery.go)保留写入前的检查，先记录发送尝试和候选会话 ID，再把快照与首轮提示词一起发送。[接收确认](../../internal/workers/context_acceptance.go)将适配器回执与本次尝试匹配，交给[投递事务](../../internal/workers/store_contexts_delivery.go)更新快照、轮次和 Worker。迟到的回执沿用原轮次与原会话代次。
3. [未确认的投递](../../internal/workers/context_lifecycle.go)分别判断是否确定零写入、进程是否已停止。[异常处理事务](../../internal/workers/store_contexts_failure.go)原子保存结果。进程停止未确认时，只读和可写轮次都进入待核对状态并报告 `process_stop_unconfirmed`。只有可写轮次保留工作树写锁。正常完成和进入待核对状态都由[轮次提交](../../internal/workers/service_commit.go)在服务锁内合并撤权信息，策略复查与持久化处于同一个回调。
4. [对账和人工解决](../../internal/workers/context_reconcile.go)先检查当前轮次是否仍适用，再由[恢复事务](../../internal/workers/store_contexts_recovery.go)更新关联状态。节点重启时，对残留的 `dispatched` 快照按投递不确定处理，保留人工核对入口，不自动重发。

### Harness 接入与运行约束

本节对应[多 Coding Harness 中介计划](../development/features/multi-harness-broker/plan.md)、[ADR-008](adr/008-multi-harness-broker-and-native-adapters.md) 与 [ADR-010](adr/010-antigravity-worker.md)，明确新增 `internal/harnesses`、`internal/workers` 与 `internal/automation` 的单一权威交界：

- **职责边界**：`internal/harnesses` 唯一拥有只读发现、按 `(harness × version × platform × access_mode)` 验证的能力矩阵、三开关配置、免登记项目路径规范化/敏感目录黑名单（含 `ValidateWorkspacePath`、`CheckArtifactPath` 与 `IsAllowedHarnessWorktreePath` 对用户主目录下 5 类白名单 harness `worktrees` 容器内单个合法 `.git` worktree 及其子目录的窄范围放行）及外部注册期望/观察对账（服务层按核心存储与策略更新 [service.go](../../internal/harnesses/service.go)、视图投影 [service_views.go](../../internal/harnesses/service_views.go)、MCP 观测与对账 [service_mcp.go](../../internal/harnesses/service_mcp.go)、调用方凭据管理 [service_credentials.go](../../internal/harnesses/service_credentials.go)、准入与工作区解析 [service_admit.go](../../internal/harnesses/service_admit.go) 及无状态路径校验 [path.go](../../internal/harnesses/path.go) 分层）；`internal/workers` 唯一拥有按规范化路径派生的项目内 Worker 身份（`(workspace_id, alias)` 唯一）、单 Worker 活跃轮次门禁（并发返回 `worker_busy`）、原生会话/轮次三元组映射、解析后工作树根写互斥、工作区限定的硬底线豁免（`isHardRedlinePath`/`hasSensitiveCredentialRef` 仅豁免当前 Worker 自身 `canonWS` 内无 `..` 穿越的路径引用，对同级 worktree、`.ssh`/`.aws`/`.claude.json` 等及各配置子目录保持强拦截）、长结果与日志有界存储及空闲进程回收（服务层按核心写入口 `service.go`、启停与常驻进程生命周期 `service_lifecycle.go`、单轮执行驱动 `service_runner.go`、对账与原子事务提交 `service_reconcile.go`、只读查询 `service_query.go`、单轮与多轮等待 `service_wait.go` 高内聚组织）；`internal/automation` 统一负责受限主体、全路径闸门、收据与等待预算。两者不修改现有 `Executor.Execute` 任务协议或 OpenClaw 持续会话路径。
- **官方原生双向协议与垂直闭环顺序**：`HarnessAdapter` 诚实声明防护级别（`os_sandbox_enforced` / `harness_tool_restricted` / `unsupported`）；Milestone 1—2 以纯 Go 直连 `codex app-server`（JSON-RPC 2.0 over stdio，基于 `generate-json-schema` 校验 `thread/start`、`thread/resume`、`thread/read`、`turn/start`、双 ID `turn/interrupt`、发前 `client_correlation_id` 关联匹配、按 `itemId`/`final_answer` 组装正文，并在首次建立线程时以 `NativeDefaultsCaptured` 持久化记录 `thread/start` 初始有效 `model`/`reasoningEffort`，含未显式配置强度时的原生自动空值；后续省略轮次按需在 `turn/start` 显式恢复，原生自动强度则保留当前协作模式与指令并通过 `collaborationMode.settings.reasoning_effort = null` 重置并同步本地缓存，避免 `turn/start` 覆盖延续到后续轮次）跑通只读与受控 `workspace_write` 并补齐四家发现、稳定转发入口与三开关矩阵；Milestone 3 已按同一接口接入 `ClaudeAdapter`（`claude -p --verbose --input-format stream-json --output-format stream-json`，预绑定 `--session-id` + `--resume`，对超过 `4 KiB` 的长 `role_hint` 改经受限权限临时文件通过 `--append-system-prompt-file` 传参并在关闭/强杀/异常时清理，避免触及 Windows `CreateProcessW` 32,767 UTF-16 代码单元或 `.cmd` 8,191 字符上限，同时 `spawnManagedProcess` 在拉起进程前对实际 Windows 命令行长度做显式预检拒绝，Windows 声明 `harness_tool_restricted`）与 `DeepSeekAdapter`（`dsh --profile acp` 标准 Agent Client Protocol v1 stdio JSON-RPC，`DSH_PERMISSION_MODE` + `mcpServers: []` 防递归，会话分别维护 ACP 原生默认配置、Worker 默认配置与当前会话激活配置，首次建立原生会话时将 `NativeDefaultsCaptured` 与原生默认模型/推理强度随 Worker 会话绑定持久化，跨空闲回收或重启执行 `session/resume` / `thread/resume` 时绝不以恢复出的上轮临时覆盖覆写或误回填初始默认值，每轮按“单轮覆盖 → Worker 默认 → 原生默认”独立解析模型与推理强度并仅在有效值变化时显式切换，确保单轮临时覆盖不延续到后续省略参数的轮次；对升级前已存在且未采集初始默认值的旧 Worker 仅凭其显式 Worker 默认配置生效、不从 `session/resume` / `thread/resume` 猜测回填，历史无法还原时需显式设置 Worker 默认值或新建 Worker，Windows 声明 `harness_tool_restricted`）；`AntigravityAdapter`（[ACP 会话](#deepseek-与-antigravity-的-acp-会话)与[模型探测](../../internal/workers/agy_model_probe.go)，复用 `acpWorkerAdapter` 直连 `agy acp --stdio --process-per-session`，以真实 `workspace_root` 为工作目录并默认继承 `~/.gemini`，按 Claude Code 对齐的原生 `auto`/`accept-edits`/`default` 审批模式、`_meta.antigravity.systemPrompt.append` 角色注入、`elicitation/create` 提问桥与并发 `session/prompt` 原生同轮插话运行，拒绝桌面 GUI `Antigravity.exe`）。[Antigravity Worker 决策](adr/010-antigravity-worker.md)
- **安全、预算、停机与恢复边界**：零第三方凭据读取或整文件备份；`workers_send` 为纯写立即返回 `turn_id`（`workers_create`、`workers_send` 与崩溃恢复将域内去重键 `OperationKey = Identity.NativeID()` 持久化在不可覆写的 SQL 索引列，同时在对外返回的 `Worker`/`Turn` 元数据保留原始公共 `operation_id` 供 `workers_get` 后直接用于 `operations_get` 并记录 `actor_id`，确保不同调用方使用相同裸 `operation_id` 互不碰撞，旧裸 ID 仅在领域记录自身携带可持久核验的 `actor_id`/`caller_id` 时复用，绝不依赖可被保留期清理的公共日志推算归属；接入 `reconcileAutomationOperation` 修复轮次落盘与公共收据间的崩溃窗口；派发前通过 `Store.SaveTurnAndWorker` 原子落盘初始 `WriteLockRoot`/`WriteLockKey` 与 Worker 归属；尚未发出 prompt 的前置启动失败（含适配器在写帧前即发现常驻会话已关闭或编码失败的 `ErrPreStartFailed`，经 `ForceKill` 确认进程停止后）直接记 `failed`（`adapter_start_failed`）并淘汰失效常驻句柄，不误锁 `reconciliation_required`（若 `ForceKill` 无法确认停止仍保留对账与写锁，写帧后丢失回执仍转 `turn_start_unacknowledged`）；每次接纳 `workspace_write` 轮次均在 `Service.mu` 临界区内实时重算新旧双方的 `WorktreeKey` 并校验双向目录包含关系以拦截建仓漂移与父子目录重叠写），等待走独立 `workers_wait` / `workers_wait_any`（上限 `30s`，返回 `elapsed_seconds`/`idle_seconds`/`stream_events`/`stream_bytes` 实时活跃遥测、结构化 `next_step` 引导、严格隔离思维链的有界 `commentaries` 中间反馈与 `after_commentary_seq`/`wake_on_commentary` 提前唤醒，及非成功终态下的 `after_vcs.changed_files` 提示；`workers_wait_any` 在 `buildWaitAnyItems` 中按整份序列化 JSON 字节数分配 `46 KiB` 预算，先保底 `triggered_turn_id` 与全部轮次核心状态（含深拷贝并在超预算时对批量视图内超大 `pending_interaction` 重字段分级压缩、保留 `request_id`/`kind`/处理方/有界摘要与 `details_truncated`/`inspect_hint` 而不改写人工审批与单轮查询所见完整命令），再公平水填分配 `answer_preview`/`commentaries`，分别按实际交付 UTF-8 字节数生成 `next_cursor` 及以 `commentaries_truncated`/`delivered_commentary_seq`（与 `latest_commentary_seq` 分离）提供无损续读游标，且 `workers_wait` 区分省略 `after_commentary_seq`（默认最近 2 条）与显式传入 `0`（按序分页返回缓冲区内序号 `> 0` 的条目），并按整份序列化 JSON 字节数实施 `46 KiB` 预算：优先按序交付完整旁白并返回 `delivered_commentary_seq`/`commentaries_truncated` 供逐页续读（单页至少保障交付一条完整旁白，必要时仅在本次响应视图内压缩超大 `pending_interaction` 重字段并保留 `request_id` 与全文查阅指引，不影响人工审批所见完整命令；未读分页旁白的 `next_step` 附带 `wake_on_commentary=true` 且 `WaitWithOptions` 对任意非终态的未读旁白均即时唤醒，CLI `wait` 同步优先按 `delivered_commentary_seq` 推进游标），剩余预算按 UTF-8 边界分配给答案预览与 `next_cursor`（余量不足时为 `"0"`，正文继续经 `workers_result` 读全），避免多轮长答案、超大审批命令、已完成轮次旁白与答案预览叠加或转义膨胀突破 `64 KiB` 响应上限与 `48 KiB` MCP 文本上限），对支持运行中插话的 Harness（Codex `turn/steer`、Claude Code `stream-json` 运行中 `user` 帧、Antigravity ACP 并发 `session/prompt` 返回 `delivery_mode="native_rpc"`，DeepSeek ACP 为 `supports_steer: false`）开放 `workers_steer` 注入指令并记录 `steer` 日志（会话传输和插话处理见 [Codex 适配器](../../internal/workers/codex_adapter.go)、[Claude Code 会话](#claude-code-会话)和[共享 ACP 会话](#deepseek-与-antigravity-的-acp-会话)），同时施加节点并发上限（默认 4）、单轮墙钟时限（默认 30 分钟，单轮可覆盖至 60 分钟）与无事件超时（默认 10 分钟，由适配器收到的流式消息片段刷新心跳；服务层 `handleTurnAdapterEvent` 对每个片段照常刷新内存心跳 `lastEventAt`、`stream_events` 与 `stream_bytes`，首次进入新可见进度时立即落盘并唤醒等待者，后续相同进度如 DeepSeek `agent_thought_chunk` 的 `"Thinking..."` 或等待审批/提问期间的非终态进度事件在内存中合并而不重复持锁读写 SQLite 或空唤醒等待者，旁白 `commentary`、工具切换、审批/提问流转、`workers_steer` 与终态/对账迁移继续即时发布并同步 `lastProgress`；并由同轮全部未解决 `request_id` 集合推导等待态、剩余队首进度文本与暂停计时，仅最后一项解决后才恢复 `running` 与计时），取消/超时/停机均经运行器统一裁决停止结果（`codexSession.close` 先执行 `proc.Kill()` 再以 `LocalClose`/`StopErr` 结束活跃通道，DeepSeek `readLoop` 本地断流在 `rpcReply.localClose` 上标记并在 `blockedCode` 分支同样透传 `LocalClose`；执行循环收到 `LocalClose` 或 `StopErr` 时一律按实例摘取失效常驻句柄，同时继续依据 `StopErr` 保留旧轮次写锁，避免对账或后续派发复用已关闭会话；`Service.Close` 超时时发 `signalForceKill` 让运行器执行 `ForceKill` 并先落盘再返回 `ErrProcessStopUnconfirmed`），`Kill()` 独立核验根进程退出与 Windows `JobObject` 终止/活跃进程清零（`QueryInformationJobObject(JobObjectBasicAccountingInformation)`），无法确认停止时转入 `reconciliation_required`（`process_stop_unconfirmed`）并持久化占锁范围与原因（`WriteLockRetained`/`WriteLockRoot`/`WriteLockKey`/`WriteLockReason`），服务启动接纳新任务前在 `markInterruptedOnStartup` 重建未解决的保留锁并保持派发时持久化的 `WriteLockKey` 不被嵌套建仓缩小（仅对缺失历史键的旧记录回填；中断的非终态写轮次亦保守保留锁）；所有状态迁移与自动解锁路径（含 `ReconcileTurn` 的撤权对账与 `ResolveTurn`）均通过 `commitTurnAndWorker`/`commitTurnAndWorkerLocked` 在单一 `Service.mu` 临界区与 SQLite 事务内校验 `cur.State == TurnReconcile` 与 `cur.ActiveTurnID == t.ID` 并同步完成常驻进程续期或摘取（锁外仅经 `closeDetachedResident` 关闭已摘取实例），常驻进程打开与登记经 `registerResidentLocked` 分配单调 `ThreadHandle.instanceID` 并在 `sameHandle` 中优先按实例 ID 比较（原始句柄回退 `reflect.Value.Comparable()`/`Equal` 防动态不可比较字段 panic），迟到对账绝不覆盖人工结论或覆盖/中断新轮次常驻进程；写库失败仅在运行器（`rt != nil`，含传入 `rt` 的 `turn_start_unacknowledged` 路径，仅当停止未确认时保留工作树写锁）首次持久化失败时记录 `pendingReconcile` 上下文并向上传播存储错误（已落盘为 `reconciliation_required` 的轮次在对账终态提交失败时直接返回错误并保留原对账记录与写锁范围不变），`CloseWorker` 在同一 `Service.mu` 临界区内重读 Worker、校验无活跃轮次及保留锁/待落盘对账并持久化 `closed` 后再于锁外回收已摘取进程，存储恢复后可由 `Cancel`/`ReconcileTurn`/`ResolveTurn` 经单临界区 `flushPendingReconcile`（以非终态且非对账态前置条件保护 Turn 与 Worker 整体提交，遇终态或已对账直接消费旧记录）在线完成落盘与解锁；终态保存（`finalizeTurn`/`finalizeRevoked`）合并至最新持久记录以保留增量 `Progress` 与 `LatestCommentarySeq`；异常终态自动淘汰常驻子进程防脏会话残留；`Workers` 接入 `App.RequestStop(confirmed)` 停机链，全部后台协程纳入 `WaitGroup` 并在全部退出后再关闭 SQLite `Store`（同时 `Store` 具备 `ErrStoreClosed` 守卫，防止超时场景下提前关库）；吊销整份凭据与仅关闭 `collab_caller_enabled`（保留剩余有效工具集并按当前权限过滤 `operations_get`）严格区分，撤销授权与普通 `Cancel` 均以可取消 `turnCtx` 贯穿 `OpenThread` 与 `StartTurn`，各适配器将编码、取会话锁与请求登记置于最终取消检查之前并在最后写入 stdin 前同步裁决，杜绝取消后仍写出任务帧；仅对 `completed` 成功轮次发布最终正文，中断/失败的 `partial_answer` 仅作部分输出（DeepSeek ACP 遇 `max_tokens`、`max_turn_requests`、`refusal` 等非 `end_turn` 结束原因时公开对应错误码、归为非成功终态并保持 `answer_available=false`，`partial_output` 保留 4 KiB 短预览的同时按同一 `2 MiB` 上限、7 天过期与 `64 MiB` 详情预算落盘完整部分正文，供 `workers_result` 以 `partial: true` 显式分页补读）；超过 `2 MiB` 存储上限的正文在 UTF-8 边界截尾后持久化 `result_truncated: true` 并在 `workers_wait`、`workers_wait_any` 与 `workers_result` 中对外透传（恰好 `2 MiB` 保持 `result_truncated: false`），正文采用 `16 KiB` 固定分块表 `turn_result_chunks(turn_id, chunk_idx)` 存储（保留 `turn_results` 元数据行与旧内联行回退），`workers_wait`/`workers_wait_any` 预览与 `workers_result` 分页共用 `Store.ReadResultRange` 按分块主键范围读取，使单页 SQLite 页访问量与 Go 堆分配均与正文总长解耦；受管 Worker B 优先原生侧禁用 `asterhand` MCP 并辅以服务端 `max_delegation_depth = 1` 兜底；审批与人机协作层接入正交 `approval_mode`（`auto` 默认 / `ask_human` / `strict_deny`）、按能力启用的原生自动审批及宿主双向审批与提问桥（Go 侧在 `Service.mu` 同一临界区内仲裁人工决定、主控回复、取消与超时的唯一赢家并负责 `SessionAutoApprove` 授予与撤销持久化，人工授予先检查未取消且写库成功再 `claim`/`deliver`，写库失败保留原待处理请求，冲突/失败绝不残留免审；原生回调仅消费已裁定赢家结果不再回写；Codex 固定单次 `accept`/`scope:"turn"`，DeepSeek 严格按 ACP `kind` 精确选择 `allow_once`/`reject_once` 不升级 `allow_always`）、统一硬底线规则引擎、`request_id` 幂等人工仲裁器、含 `is_secret` 提问直达人工 UI + 遮蔽输入与秘密选项隔离绕开普通草稿 + 持久日志脱敏，以及 `workers_reply`（通过 `ReplyTurnWithReceipt` 支持可选 `request_id`，直接响应与持久收据摘要 `Outcome.Summary` 均精确保存目标 `request_id`/`escalate_at` 以支持同 ID 重放与 `operations_get` 补读、A 代答、读取后 30s 缓冲、`defer_seconds` 核实续期与附带 `note` 显式升级人类）；节点重启不自动续跑未终结轮次，统一转入人工可核对状态；Worker 历史清理在启动恢复（`markInterruptedOnStartup`）与在线定时维护（`reapIdleResidents`）共用同一保留规则——7 天淘汰终态轮次的正文与详细日志、30 天淘汰终态轮次摘要（淘汰终态摘要前经 `BeforePruneTerminalTurns` 钩子先用现存轮次证据完成对应未终结 `workers_send` 公共收据对账，若收据落盘失败或收据库不可读则保守保留完成对账所需的轮次摘要，正文与日志仍按原期限清理），并在开库时一次性核算节点总详情字节数、写成功/清理提交后按增量维护内存计数，常规 `SaveResultText`/`AppendLog` 仅 O(1) 检查缓存计数而不扫描全库历史，仅在真正触发 `64 MiB`（`MaxTotalDetailBytes`）节点上限时事务性淘汰最旧的可清理终态详情（严禁淘汰活动轮次与 `reconciliation_required` 待对账证据）；`workers_wait`、`workers_wait_any` 与 `workers_result` 在正文（含非成功终态留存的部分正文，等待接口仅检查 `turn_results` 元数据行是否存在而不扫分块表）已淘汰时统一显式返回 `expired: true` 并保留历史 `result_bytes`（4 KiB `partial_output` 摘要由单轮 `workers_wait` 与 `workers_result` 保留并撤掉分页提示，批量 `workers_wait_any.items[]` 仅返回 `expired` 与 `result_bytes`、不携带 `partial_output` 以保持批量响应预算；`workers_get`、`workers_list`、`workers_create`、`workers_close`、`workers_logs` 及单轮写/控制返回均在公共层施加 `44 KiB` 序列化 JSON 预算（放得下时原样完整返回；超限时优先省略 `role_hint`/`warnings` 并写入 `Worker.details_omitted`、分级压缩重字段，最终仍超限则从空对象按显式白名单构造最小摘要，`workers_wait` 与 `workers_wait_any` 亦具备同源白名单最终兜底并保留精确 `next_cursor`/`delivered_commentary_seq`；`workers_list` 支持绑定主体、筛选与列表修订的键集游标分页 `cursor`/`has_more`/`next_cursor`（翻页期间目标列表变更时返回 `conflict` 提示重新查询，最小摘要保留 `session_auto_approve` 等授权状态），`workers_get` 整包超限时先省去 `role_hint`/`warnings` 并复测大小再决定是否压缩轮次历史，`workers_logs` 支持 `after_seq`/`next_after_seq` 正序与 `tail`/`before_seq`/`earlier_before_seq` 倒序双向预算分页并标注单条 `truncated`），彻底消除响应超限清空 `Data`；读库异常直接返回错误）；`workers_result` 按整页序列化 JSON 字节数施加 `46 KiB` 预算以保证公共响应与 MCP 文本通道均按实际交付 UTF-8 字节数推进游标、绝不因转义膨胀跳过整页。
- **轮次时间线与任务说明留存**（对应[编程协作者轮次时间线计划](../development/features/worker-turn-timeline/plan.md)与 `EXEC-HARNESS-11`）：`Service.Send` 在接纳临界区内分配 `turn_seq`，并经 `Store.SaveNewTurn` 在同一 SQLite 事务内写入轮次、Worker（含 `last_turn_seq`）与 `turn_prompts` 明细行；任务说明计入节点详情字节数，超出 64 MiB 预算时先按既有规则淘汰最旧终态详情，仍放不下则只保留预览、不拒绝派发。Worker 存储版本采用标准单向升级（`DBSchemaVersion = 2`，不向旧版二进制回滚；更高版本库由既有 `err.store.schema_newer` 守卫拒绝）：新建数据库直接创建完整 `v2` 表与索引，旧 `v1` 数据库在首次打开时一次性执行 `ALTER TABLE ADD COLUMN`（新增毫秒列 `turn_seq`、`started_at`、`finished_at`）、从轮次 JSON 回填起止时间并更新 `user_version = 2`，后续常规启动零迁移开销。`turns` 表配合索引 `(worker_id, started_at DESC, turn_seq DESC, turn_id DESC)` 支撑三列元组游标 `(started_at, turn_seq, turn_id) < (?, ?, ?)` 的深页直接定位与汇总，`SaveTurn` / `SaveTurnAndWorker` 每次写入同步刷新这些列；30 天摘要过期清理（`DeleteExpiredTerminalTurns`）在同一显式 SQLite 事务内按主键删除关联的 `turn_prompts`、`turn_results`、`turn_result_chunks`、`turn_logs` 明细并累加 `worker_history_pruned(worker_id)` 裁剪计数，确保无序号旧轮次被清理后 `TurnSummary.Partial` 与后续 `NextTurnSeq` 仍保持准确。历史无序号轮次通过 `Store.TurnRanks` 单次覆盖索引窗口查询推导全局时间序排名（筛选异常视图时亦保留完整历史中的序号）；单轮 `ElapsedSeconds`、时间线行与 `TurnSummary` 共用同一结束时刻规则（已结束取 `finished_at`，`prepared`/`running`/`waiting_approval`/`waiting_input` 活动轮次计到当前，待对账等非活动未结束轮次计到 `updated_at`）；`CaptureVCSSnapshot` 记录变更条目数 `ChangedCount`（`ChangedFiles` 继续保留最多 32 条样本），遇到 `git status --porcelain=v1` 折叠的未跟踪目录（如 `?? newdir/`）或缺少总数的旧快照存在暂存与未暂存重叠歧义、样本被 32 条上限截断且含未跟踪项时，显式标 `changed_count_lower_bound` / `changed_files_lower_bound: true`。查询入口位于 `service_turns.go`（`ListTurns`、`TurnSummary`、`ReadPrompt`），存储入口位于 `store_turns.go`。
- **[Claude Code Worker 的 MCP 配置](../development/features/claude-worker-mcp/plan.md)**：新建与恢复共用 `buildClaudeArgsWithPromptFile`。每个进程通过 `--settings` 传入 `{"deniedMcpServers":[{"serverName":"asterhand"}]}`，Chrome 和其他 MCP 的发现、认证、连接均由 Claude 按自身配置处理。Asterhand 启动 Worker 时不枚举服务或读取用户配置、凭据。内置工具仍按访问模式限制；第三方 MCP 的副作用由其服务端决定。
- **Worker 跨会话记忆控制**（对应[跨 Harness Worker 记忆控制计划](../development/features/worker-memory-control/plan.md)与 `EXEC-HARNESS-12`）：`harnesses.Capabilities` 新增 `supports_memory_control`（`codex`、`claude-code` 为 `true`，`deepseek-harness`、`antigravity` 为 `false`）；`workers.CreateInput`（含 `MemoryModeSet`） / `Worker` / `ThreadOpenSpec` 持久化创建期固定字段 `memory_mode`（经 `NormalizeMemoryMode` 严格校验：省略默认为 `default`，显式传值仅精确接受 `default` 或 `disabled`，旧记录为空时按继承宿主配置兼容），并在 `acquireHandle` 每次重启或空闲回收重建进程时透传至适配器：`CodexAdapter` 通过 `buildCodexAppServerArgs` 附加 `-c features.memories=false -c memories.use_memories=false -c memories.generate_memories=false`（不使用 `ephemeral: true` 以保留 `thread/resume`，不修改 `project_doc_max_bytes` 以保留 `AGENTS.md`）；`ClaudeAdapter` 通过 `buildClaudeWorkerEnv` 覆盖注入 `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1`（防止宿主 `=0` 覆写配置）并在 Worker 的同一份 `--settings` 中加入 `autoMemoryEnabled: false`（不使用 `--bare`/`--safe-mode`/`--restricted`/`--no-session-persistence`，保留用户认证、`CLAUDE.md` 与 `--resume`）；`DeepSeekAdapter` 因无跨会话记忆机制保持无额外参数的合法 no-op。Antigravity 的 `memory_mode=disabled` 返回 `unsupported_memory_mode`。
- **协作 Harness 原生实时模型列表只读探测**（对应[协作 Harness 原生实时模型列表查询计划](../development/features/harness-model-catalog/plan.md)与 `EXEC-HARNESS-13`）：`harnesses.Capabilities` 新增 `supports_model_catalog`（`codex` / `claude-code` / `antigravity` 为 `true`，`deepseek-harness` 为 `false`），`harnesses.Service` 将策略写盘（`saveStateLocked`）先于内存提交并在受 `mu` 保护的 `workerEpochs` 中随提交关闭或 `ManualPath` 变更递增代际，同时提供零 I/O 读锁回调 `WithWorkerPolicySnapshot` / `WithWorkerPolicyAdmit` 与快照解析 `ResolveWorkerExecutable`；`internal/workers/process_windows.go` 提供 `spawnManagedProcessWithAdmit` 接入 `userprocess.SpawnConfig` 的 `AfterSuspended` 与 `AdmitResume`（失败路径确保关闭 `res.Process`、`job` 与管道并在恢复后确认终止）。探测过程与结果处理见[模型目录查询与探测](#模型目录查询与探测)。
- **跨 Harness 点时上下文共享**（对应[跨 Harness 点时上下文共享计划](../development/features/worker-context-sharing/plan.md)、[ADR-009](adr/009-cross-harness-context-sharing.md) 与 `EXEC-HARNESS-14`）：新建独立包 `internal/contexts` 承担 Windows 句柄级防逃逸只读访问（父链固定 + `GENERIC_READ` + `OPEN_EXISTING` + `reparse==0` + `NumberOfLinks==1` + 叶段 `leafEndOffset` 冻结与身份复验，Antigravity `conversation_summaries.db` 经 Win32 SQLite DB/SHM 非阻塞共享字节锁镜像至私有临时目录查询并在节点启动时清扫残留临时目录）、严格同 `workspace_root` 校验、三家原生读取器（`codex_lineage.go` 与 `codex_reader.go` 分别承担物理 rollout ID 构图/血缘链穿透 `experimental_mode` 切窗与 `thread/revert` 及事件解析/白名单工具摘要、`claude_reader.go` 沿 `parentUuid`/`logicalParentUuid` 主祖先链穿透 `compact_boundary`/`isCompactSummary`、`antigravity_reader.go`）、固定正则脱敏（`redact.go`）与按 `xml.EscapeText` 转义后 UTF-8 字节实测裁剪（`budget.go`）；`internal/harnesses` 新增按平台声明的 `supports_context_source`/`supports_context_receive` 及覆盖 `UpdatePolicy`/`RevokeCallerCredential`/`IssueCallerCredential` 全入口的 `collabCallerEpochs`（在 `AuthenticateCaller` 读锁内写入 `Principal.CollabCallerEpoch`）与 `WithCollabPolicyAdmit`；`internal/workers` 将 `DBSchemaVersion` 升至 `3` 单事务新增 `worker_context_snapshots`（`UNIQUE(worker_id)`、`16 MiB` 正文配额、独立 7 天 TTL 清理与启动期全量反查 `dispatched`）及 `workers` 冲突安全部分唯一索引，按[上下文投递与恢复](#跨-harness-上下文投递与恢复)分工实现 `WorkerReader` 在同一只读事务中选择轮次并按需读取正文、共用全已知字段 JSON 编码计量 + `4 KiB` 有界包络预算校验（创建期保留 `16 KiB` 首轮任务头寸）、单请求用户消息前置段拼装、候选 SID 延迟晋升、七断点闭环、写帧结果 × 进程停止确认结果 2×2 正交单事务裁决（对齐 `EXEC-HARNESS-07`）及 `workers_resolve` 三路分支；Codex、Claude Code 和 ACP 的发送路径在写 stdin 前接入无阻塞 `BeforeWriteFrame()` 同步裁决与完整线帧 `<= 256 KiB` 断言，Claude/DSH 发射严格绑定 `(procInstanceID, nativeSessionID, attemptTurnID, sessionEpoch)` 的 `AdapterEvent{Kind: "turn_accepted"}`（含修补 DSH `session/update` 外层 `sessionId` 与合法 `stopReason` 校验）。

Antigravity 在受管进程（Windows 上为 `OrdinaryToken` + 具名 `JobObject`）中以真实 `workspace_root` 为工作目录直接运行 `agy acp --stdio --process-per-session`（Windows 不传 `--sandbox` 以避开 AppContainer `-1073741502` 崩溃；不传 `--gemini-dir` 以继承宿主 `~/.gemini` 的第三方 MCP、skills 与 rules，经 `ASTERHAND_MANAGED_WORKER=1` + `ASTERHAND_MANAGED_HARNESS=antigravity` 与 `session/request_permission` 硬拒绝双层阻断递归回调 `asterhand`）。`read_only` 档位通过临时 `--add-dir <dir> --agent asterhand-ro` 裁剪工具 Schema 为 `[read_file, run_command, ask_question, search_web]` 并对命令实施只读白名单与硬底线路径校验；`workspace_write` 档位按 Claude Code 对齐策略映射 `auto`/`accept-edits`/`default` 模式（`ask_human` 放行编辑与只读 `git status/diff/log`，其余命令入人工审批队列；`strict_deny` 中止整轮并发送 `session/cancel`）。角色提示通过 `_meta.antigravity.systemPrompt.append` 原生注入；`ask_question` 通过 `elicitation/create` 接入 `InteractionInput` 并透传 `is_other`/`required`/`explicit_required` 至 `workers_reply`、Web 与桌面交互浮窗；`workers_steer` 在写帧前同步复核原轮与插话调用方（`CheckCaller`）及目标策略授权，经并发 `session/prompt` 与单一 FIFO 回执通道实现原生交接（`delivery_mode="native_rpc"`）；工作树变更快照复用 `CaptureVCSSnapshot`。`harnesses_models` 在空目录调用一次 `agy models`，确认退出码后按制表符分隔的原生 ID 与显示名返回，复用目录缓存、刷新、撤权和停机准入。架构决策与边界见[Antigravity 适配器决策](adr/010-antigravity-worker.md)。
