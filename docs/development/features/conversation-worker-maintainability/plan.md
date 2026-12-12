# 会话标题与编程协作者模块维护

## 目标与边界

按变更原因组织已有实现，保留 Go 包、对外接口、持久化格式、依赖和运行时行为。遵循[全局约束 C08](../../../overview/requirements.md)与[开发要求 DEV-04、DEV-05](../../requirements.md)。根据[开发 ADR-003](../../adr/003-file-size-review.md)，[代码风格](../../code-style.md)将 800 物理行作为主动评估提醒，保留文件和函数软上限及超限确认规则。

### 会话与 Worker 核心

- 按[会话需求 AST-CHAT-11](../../../assistant/requirements.md)和[持续会话设计](../../../assistant/conversations.md)分开标题文本处理、会话活动、历史回填与后台总结。沿用[标题决策](../../../assistant/adr/014-chat-history-lazy-creation-and-titles.md)，保留统一服务锁和停止顺序。
- 按[执行器需求 EXEC-HARNESS-05、07](../../../executors/requirements.md)和[执行器设计](../../../executors/design.md)整理查询、等待、响应裁剪及数据库访问。按[适配器决策](../../../executors/adr/008-multi-harness-broker-and-native-adapters.md)保持服务与适配器边界。操作身份、回答选取与各组契约分开维护。
- 测试按行为分组，移动对应[自动化测试登记](../../../../contracts/automation-coverage.json)及[国际化规则](../../../../internal/i18n/guard-rules.json)的源码引用。沿用[自动化覆盖](../../../automation/coverage.md)，没有新增业务操作、配置或平台能力。

### HTTP 与自动化入口

- 按[自动化需求 AUTO-HARNESS-03、05、06](../../../automation/requirements.md)和[自动化设计](../../../automation/design.md)，将 14 项 Worker 操作按生命周期、查询、等待、输出与交互组织，保留统一注册入口和结果 schema。延续[公共操作决策](../../../automation/adr/001-shared-operations.md)与[等待和 MCP 决策](../../../automation/adr/006-long-wait-cli-and-mcp-usability.md)，独立维护通用文本大小限制、Worker 续读提示与模型目录精简逻辑。
- 按[Web 需求 WEB-01、WEB-HARNESS-03 至 05、07](../../../web/requirements.md)和[Web 设计](../../../web/design.md)组织设置、设备、任务、事件流和编程协作者 HTTP 处理器。沿用[统一节点 UI](../../../web/adr/001-unified-node-ui.md)，保留方法限制、状态码、消息本地化和人工专用操作。
- 与核心拆分分别构建和验收。继续使用相同的服务、操作身份、输入输出、错误码和权限规则，公共操作覆盖范围不变。

### Web 与快捷输入前端

- 按[轮次时间线 WEB-HARNESS-05、聊天历史 WEB-CHAT-04 和 WEB-CHAT-17](../../../web/requirements.md)与[Web 设计](../../../web/design.md)分离轮次数据、增量日志和视图。保持原来的导出、请求顺序、筛选与翻页游标、展开状态、滚动位置和语言切换行为。
- 按[会话标题决策](../../../assistant/adr/014-chat-history-lazy-creation-and-titles.md)分开标题刷新和历史列表。面板保留草稿、会话选择和发送队列。列表请求和标题定时器各自检查请求是否仍然有效。
- 按[前端维护计划](../web-ui-maintainability/plan.md)沿用静态资源加载与 WebView2 白名单。按原顺序拆出业务样式，保留主题、窄屏和无障碍规则。按行为分组测试，抽出共享夹具，保留测试对滚动、禁用按钮和元素移除的不同模拟。
- 纯前端拆分沿用已有业务操作和权限边界。同步[覆盖清单](../../../../contracts/automation-coverage.json)、[Web 嵌入清单](../../../../web/embed.go)和[快捷输入资源清单](../../../../internal/quickinput/surface_resources.go)。

### 编程协作者适配器

根据[执行器需求 EXEC-HARNESS-04、08、09、12、13、14](../../../executors/requirements.md)、[原生协议决策](../../../executors/adr/008-multi-harness-broker-and-native-adapters.md)与[Antigravity 接入决策](../../../executors/adr/010-antigravity-worker.md)，在现有 Go 包内分阶段整理。各阶段单独验证，沿用[执行器设计](../../../executors/design.md)中的原生能力、权限与恢复语义。

1. 公共进程与交互协议。将受管进程接口、两种启动函数、标准错误尾部缓冲及 RPC 回包类型从具体适配器中移出。按 Codex、Claude 和 ACP 分开原生请求解析与回复构造。人工和调用方的回答继续使用同一套参数校验。保持进程启动与退出、交互决策和取消顺序。
2. Claude 会话。适配器保留进程启动与切换、轮次生命周期、退出清理。按行读写、双向控制请求、流式事件和终态转换分别维护。沿用同一会话实例和锁，保持写入前检查、控制回复与中断顺序、旧进程消息过滤、最终结果和原生会话恢复语义。
3. ACP 会话。DeepSeek 与 Antigravity 共用会话生命周期、请求与回包匹配、轮次取消、流式更新和结果转换。两家分别维护启动参数、配置覆盖和原生交互，只有 Antigravity 暴露同轮插话。保留进程与会话身份检查、接纳条件和回调顺序，按行为组织协议测试。

### 模型目录查询与探测

沿用[执行器需求 EXEC-HARNESS-13](../../../executors/requirements.md)、[自动化需求 AUTO-HARNESS-08](../../../automation/requirements.md)和[模型列表查询计划](../harness-model-catalog/plan.md)。在同一 Worker 服务内分开查询入口、缓存、并发请求合并、探测执行和进程回收。保留现有适配器协议、工具参数、错误优先级、返回预算和授权检查。模型选择器、聊天工具、CLI 和 MCP 继续使用同一查询入口，不增加公共操作。

重点验证普通查询与强制刷新的复用方向、多个等待者分别取消、授权变化和停机期间的进程清理。保持可执行文件解析与进程停止在服务锁外，保留锁内的策略复核和结果提交顺序。具体职责见[模型目录设计](../../../executors/design.md#模型目录查询与探测)。

### 编程协作者轮次执行

按[执行器需求 EXEC-HARNESS-05、07、09、14](../../../executors/requirements.md)，保留本机 Worker 的先落库后执行、等待、审批、取消和上下文接收语义。适配器协议与任务存储格式保持不变。轮次与协作者的锁顺序见[执行器设计](../../../executors/design.md#worker-轮次接纳与执行)。

## 规模与拆分评估

标题实现和测试原为 1078、1289 行。文本算法可独立验证，历史翻页与模型调用拥有不同的触发方式。查询、存储和类型原为 998、997、806 行，服务测试为 937 行。按读写对象、生命周期与协议归属拆分，保持原有接收者、事务、同步顺序和测试断言。跨步骤的并发测试保留完整时序，共享的测试运行时由各用例分别实例化。

核心拆分涉及的手写文件均低于 800 行。保留以下超过 100 行的原有函数。

- [数据库打开流程](../../../../internal/workers/store.go)中的 `openStoreWithHook` 为 114 行，包含连续的建表 SQL。版本检查、建表、迁移、索引和只读连接按顺序完成，失败时沿原路径关闭连接。
- [标题采样与跨页主题](../../../../internal/conversation/title_test.go)的 148 行测试覆盖同轮消息匹配和早期主题。[后台任务释放](../../../../internal/conversation/title_queue_test.go)的 171 行测试对照总结与回填的先后时序，验证旧任务退出时不会清掉新任务的等待状态。
- [轮次对账](../../../../internal/workers/service_reconcile_test.go)的 117 行测试用相同提示词验证两轮身份。[工作树写互斥](../../../../internal/workers/service_workspace_test.go)的 150 行测试在同一个仓库中连续验证取消、快照和撤权。[服务启动与退出](../../../../internal/workers/service_test.go)的 122 行测试跟踪异常退出和进程后续复用。这些用例依赖同一环境中的先后变化，按完整场景保留。

HTTP 与自动化入口中，Worker 注册原为 805 行，公共 HTTP 入口、Worker HTTP 入口和 MCP 文本处理分别为 561、299、678 行。注册定义随操作契约变化，HTTP 处理器随各自的业务入口变化，文本提示与大小控制也有独立的验证方式。按这些职责拆分后，路由和注册顺序仍可在各自的入口集中查看。

原有轮次时间线、聊天面板和主样式表分别为 987、870 和 902 行。聊天、Web 交互、协作者面板及时间线测试分别为 1234、1218、1136 和 996 行。按状态所有者、样式用途和测试场景分组，测试夹具为每个用例新建环境。

前端拆分涉及的手写代码和测试文件均低于 800 行。以下函数超过 100 行，按共享状态和验证场景保留。

- [聊天面板](../../../../internal/quickinput/assets/chat-ui.mjs)的 `chatPanel` 负责一次面板会话中的连接、选择、草稿和发送。选择改变时，多处异步回调需要核对同一次选择。[标题刷新](../../../../internal/quickinput/assets/chat-title-refresh.mjs)的 `createTitleRefresh` 统一管理预览、待刷新目标和计时器，避免在面板与列表中分别重试。
- [轮次控制器](../../../../web/workers-timeline.mjs)的 `createTurnTimeline` 将查询序号、筛选、已加载页与展开集合保留在同一协作者实例内。视图与详情通过回调读取当前状态，切换筛选或关闭后统一丢弃过期响应。
- [设置并发测试](../../../../tests/web-settings-concurrency.test.mjs)的三组用例依赖同一表单中请求返回、关闭重开与编辑的顺序。[审批防误触](../../../../tests/workers-approval.test.mjs)、[敏感问题卡片](../../../../tests/workers-questions.test.mjs)和[筛选切换](../../../../tests/workers-timeline.test.mjs)各有一个长用例，需要连续观察计时器、输入框或分页状态。[原生聊天工作流](../../../../internal/quickinput/surface_chat_windows_test.go)在同一窗口按操作顺序验证发送、切换与恢复。

编程协作者适配器按进程、会话、协议和测试场景分别评估。

- [Claude 适配器](../../../../internal/workers/claude_adapter.go)从 911 行降至 397 行。[按行读写](../../../../internal/workers/claude_transport.go)、[控制消息](../../../../internal/workers/claude_control.go)和[事件转换](../../../../internal/workers/claude_events.go)沿用同一会话的进程和锁。`handleControlRequest` 将没有交互处理器时的拒绝与中断交给独立方法。拆分后的 Claude 产品函数均未超过 100 行。
- 原有 Claude 测试中，[会话复用与模型切换](../../../../internal/workers/claude_adapter_test.go)的 151 行用例在三个轮次间比较启动参数和会话 ID。[中断与会话缺失](../../../../internal/workers/claude_control_test.go)的 124 行用例验证两种退出原因。[流式事件与中断后恢复](../../../../internal/workers/claude_events_test.go)的 125 行用例跟踪心跳、中断和后续恢复。保留各场景的原生消息顺序与断言，复用[管道进程夹具](../../../../internal/workers/process_fixture_test.go)。
- [DeepSeek 适配器](../../../../internal/workers/deepseek_adapter.go)原为 999 行，[Antigravity 适配器](../../../../internal/workers/agy_adapter.go)原为 755 行。两者按协议共用[会话和进程](../../../../internal/workers/acp_session.go)、[轮次](../../../../internal/workers/acp_turn.go)与[通信](../../../../internal/workers/acp_transport.go)，保留同一组锁、请求表和回包等待循环。原来 170 行的 `handleSessionUpdate` 将锁内记录和锁外工具通知分开，[工具摘要](../../../../internal/workers/acp_tools.go)单独维护。原来 129 行的 `awaitPromptResponse` 将有效停止原因的处理提取到独立方法。拆分后的 ACP 产品函数均未超过 100 行。
- 原有 DeepSeek 与 Antigravity 适配器测试分别为 898、994 行。按会话、配置、消息更新、交互和插话归类后，各文件均低于 800 行。超过 100 行的用例保留完整场景。两家会话和配置测试需要在同一进程或恢复的会话上核对多轮默认值、审批及取消。[流式更新测试](../../../../internal/workers/acp_updates_test.go)按原始消息顺序区分中间文本、工具结果与最终回答。[提问测试](../../../../internal/workers/agy_interactions_test.go)连续处理多题回答与取消，[插话测试](../../../../internal/workers/agy_steer_test.go)跟踪并发写入、超时、回包和中断的先后顺序。已有上下文投递与启动取消用例仅同步私有类型名。
- [Codex 适配器](../../../../internal/workers/codex_adapter.go)的 `handleNotification` 为 111 行，[Codex 交互](../../../../internal/workers/codex_interactions.go)的 `parseCodexInteractionRequest` 为 132 行。两个函数分别按原生通知、请求的方法名分派，保留每个分支的字段回退和处理顺序。
- [服务交互测试](../../../../internal/workers/interactions_test.go)从 947 行降至 900 行。策略矩阵沿用同一工作区夹具，计时、两阶段认领和插话测试保留连续的操作顺序。[交互并发测试](../../../../internal/workers/interaction_safety_test.go)和[协议测试](../../../../internal/workers/adapter_interactions_test.go)分别保留跨回调和会话撤销的完整场景。这些超过 100 行的测试依赖同一服务或授权状态，按原场景保留断言。

模型目录入口原为 915 行，既有回归测试文件为 882 行。缓存失效、查询等待与进程停止有不同的触发条件。按上述职责拆分后，模型目录的产品函数均不超过 100 行。查询复用与等待者计数仍在同一次加锁期间完成，探测进程恢复与缓存提交分别在原有授权检查范围内执行。

以下超过 100 行的模型目录测试保留完整的执行顺序。

- [协议测试](../../../../internal/workers/model_catalog_test.go)在同一进程上验证分页、输出顺序或异常响应。[结果预算测试](../../../../internal/workers/model_catalog_budget_test.go)对照多种边界输入，核对默认项、完整 ID 与序列化字节数。
- [并发查询测试](../../../../internal/workers/model_catalog_flight_test.go)让普通查询和刷新同时等待并分别取消。[生命周期测试](../../../../internal/workers/model_catalog_lifecycle_test.go)复用同一套受管进程和策略变更夹具，比较撤权前后、超时与停机时的结果。
- [Windows 进程测试](../../../../internal/workers/model_catalog_process_test.go)通过测试程序自身启动子进程，依次验证启动准入、管道阻塞、停止确认与服务关闭时的错误传递。

- [服务入口](../../../../internal/workers/service.go)与[轮次驱动](../../../../internal/workers/service_runner.go)原为 822、941 行。[发送接纳](../../../../internal/workers/service_send.go)分开策略复核、事务提交与运行中轮次登记，[取消与插话](../../../../internal/workers/service_control.go)保留原有操作入口。启动与执行两个等待循环分别保留一个 `select`，将各分支的处理移到独立函数，避免修改某个出口时影响其他出口。

## 验证与验收

轮次回归在支持竞态检测的 Windows 环境执行 `go test -race -count=1 -run '^Test(TurnAdmission|TurnStop|CancelDuring|InFlightTurn|StallTimeout|WaitAnyLogs|PreStartError|WorkspaceWriteLocking|FinalizeTurn|LateReconcile)' ./internal/workers`。验证重复提交只执行一次、启动取消不会补发、停止未确认时保留写锁，正常结束和超时后仍能继续工作。

[HTTP 路由测试](../../../../internal/app/workers_api_test.go)检查方法限制、未知路径和服务不可用时的响应，并用同一轮任务验证 Web 与自动化接口之间的中文提示词续读和归档状态。[MCP 文本测试](../../../../internal/automation/mcp_text_test.go)检查正文可见时保留原提示，正文超出限制时从当前页重试，结构化响应继续保留原游标。

[标题和列表测试](../../../../tests/chat-title.test.mjs)让旧的第二页请求在列表重开后返回，检查新列表没有混入旧页。[协作者筛选测试](../../../../tests/workers-timeline.test.mjs)在加载更早轮次时切换到“只看异常”，等新列表显示后再返回旧页，检查普通轮次和旧的翻页按钮都不会重新出现。

[Web 资源测试](../../../../internal/app/web_assets_test.go)从内嵌首页读取样式表和模块引用，验证实际响应的内容类型。Windows 交互桌面的原生聊天发送和面板测试见[测试指南](../../../../tests/README.md)。

[进程测试](../../../../internal/workers/process_test.go)覆盖跨次写入、超长写入和按字节保留标准错误尾部。[回答校验测试](../../../../internal/workers/interaction_validation_test.go)覆盖问题 ID、题面、自由文本补答及必填兼容规则。结合[原生交互与启动取消测试](../multi-harness-broker/validation.md)，在具备 Go 竞态检测工具链的 Windows 环境执行 `go test -race -count=1 -run 'Test(TailBuffer|ValidateInputReplyAnswers|CodexClaudeDeepSeekInteractionPayloads|CodexAndDeepSeekApprovalScope|AgyPermission|AgyElicitation|ClaudeAdapterApproval|DeepSeekAdapterPermission|ClaudeAndDeepSeekCancel)' ./internal/workers`。

Claude 专项可在同一工具链执行 `go test -race -count=1 -run '^Test(ClaudeAdapter(BuildArgs|Stream|Approval|Interrupt|Steer|MemoryMode)|ClaudeControl|ClaudeReplacedProcess|ClaudeLongRoleHint|ClaudeAndDeepSeek)' ./internal/workers`。检查控制回复乱序、重复到达时只唤醒对应请求，恢复相同会话 ID 后旧进程的消息和退出通知不影响新轮次。真实 CLI 的使用条件见[多 Harness 验证指南](../multi-harness-broker/validation.md)。

ACP 专项可执行 `go test -race -shuffle=1212 -count=1 -run '^Test(Agy.*|ACP.*|.*DeepSeek.*|Antigravity(ModelProbeFailure|ProbeModelsOffline)|ParseAntigravityModelList)$' -skip Live ./internal/workers`。用[会话测试](../../../../internal/workers/acp_session_test.go)检查旧进程、乱序和重复回包，以及未知停止原因的不同错误码和部分输出。用[更新测试](../../../../internal/workers/acp_updates_test.go)核对两家对缺失会话 ID 的处理、接纳事件去重和锁外回调。[DeepSeek](../../../../internal/workers/deepseek_config_test.go)和 [Antigravity](../../../../internal/workers/agy_config_test.go)分别验证临时覆盖与默认值恢复。真实 CLI 验收条件见[多 Harness 验证指南](../multi-harness-broker/validation.md)与 [Antigravity 验证指南](../antigravity-worker/preflight.md)。

模型目录专项在支持竞态检测的 Windows 环境执行 `go test -race -count=1 -run 'Test(.*ModelCatalog|.*ProbeModels|WindowsManagedProbe|CodexUnknownCursorLimit|CodexAndClaudeStrictSchema|ClaudeProbeWhitelist|ParseAntigravityModelList|AntigravityModelProbeFailure)' -skip Live ./internal/workers`。[缓存测试](../../../../internal/workers/model_catalog_cache_test.go)使用固定时间核对返回副本、有效期、按最近使用时间淘汰和授权版本变化。并发查询测试核对普通查询加入刷新后，先取消刷新调用方仍保留探测，最后一个调用方取消时结束探测且不缓存。结合[自动化入口测试](../../../../internal/app/automation_harnesses_models_test.go)核对 CLI 与 MCP 结果。

在 Windows 开发环境执行 `go test ./...`、`go vet ./...`、`pwsh -NoProfile -File ./scripts/check-i18n.ps1` 与[前端全量回归](../../../../tests/README.md)。按[本地安装指南](../../../../scripts/README.md#本地一键安装)运行 `./scripts/install-local.ps1` 后验证以下可见行为。

1. 新建空会话后历史列表不增加空记录。首次发送后可见占位标题，后台总结成功后更新，失败时保留已有标题。重新打开历史对话，标题与正文仍对应原会话。
2. 编程协作者列表、轮次和日志可查看。等待单个或多个轮次可取得中间反馈和最终回答，分页续读不丢字。重启后已持久化的结果仍可查看。
3. 核对 CLI、MCP 和 Web 的同一业务操作结果，检查响应裁剪后仍能按游标继续读取。真实模型和桌面交互需在已配置的安装节点验收。
4. 快速切换协作者和筛选条件，加载更早轮次，展开正文和日志。刷新时保留已读位置，正在查看末尾的日志跟随新增内容。关闭历史列表后，迟到的分页响应不会将其重新打开。隐藏再显示聊天面板后，检查草稿和标题仍属于当前会话。
5. 切换主题、收窄窗口，查看任务、设置、配对和本地命令界面。检查各样式表、Web 模块和聊天模块均可从内嵌资源加载。
6. 在已配置的编程协作者上发起任务、回答提问并检查审批结果。取消运行中的任务后，确认状态更新且后续轮次仍可正常使用。在支持实时模型目录的适配器上刷新可用模型。
7. 使用 Claude Code 连续对话，在运行中插话或中断，再继续同一会话。在具备多个可用模型或推理强度的环境中切换配置，检查原会话可以恢复、流式进度正常且最终回答属于当前轮次。
8. 分别使用 DeepSeek 和 Antigravity 连续对话，单轮切换模型或推理强度后省略配置，检查默认值恢复。运行中取消后继续发送，检查部分输出和新回答归属。使用 Antigravity 追加同轮提示，检查插话后只有一个最终结果。
9. 在已配置的协作者上打开模型列表，重复查询并主动刷新。检查默认模型和可选推理强度，核对聊天工具及 `harnesses_models` 返回的同一视图。未提供模型目录的 Harness 仍允许省略模型使用原生默认值。
