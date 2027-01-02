# 文档导航

[编程协作者动作生命周期原地更新与双端统一展示](development/features/worker-action-lifecycle-display/plan.md)（已完成并验收）统一四家受控协作者（Codex、AGY、DSH、Claude Code）与人工交互的结构化动作生命周期事件，沉淀跨端共享动作归并模块 `web/sharedweb/workers-action-log.mjs`，让桌面协作侧栏（「动作 / Actions」去重计数与运行中当前动作前置透出）与桌面管理中心/Web 界面（「运行日志」原地更新、四家统一状态标签与红/绿/黄着色）呈现一致的单行原位演化体验。

[桌面管理中心与统一窗口体系](development/features/desktop-management-center/plan.md)（已完成 M1–M5 开发，待用户验收）将原浏览器管理页演进为独立非提权桌面管理窗口（`AsterhandManagementHost.exe`、类型化 `managementipc`、单实例激活与平级桌面工作台），同步统一独立日志窗主题标题栏并预留 macOS 跨平台契约与未来文件传输入口；架构取舍见 [Web ADR-003](web/adr/003-desktop-management-center.md) 与 [安装 ADR-017](installation/adr/017-management-host-process-and-activation.md)，验证边界见[验证说明](development/features/desktop-management-center/validation.md)。

[Codex 协作者速度档位](development/features/codex-worker-service-tiers/plan.md)通过 `capabilities.service_tiers`、`harnesses_models` 与 `workers_create`/`workers_send` 的 `service_tier` 支持 Worker 默认速度与单轮临时覆盖。

[Codex 侧栏显示模式](development/features/codex-panel-fullscreen/plan.md)说明侧栏关闭、重开与旧对话的验证方法。

[桌面协作侧栏流式 Markdown](development/features/desktop-panel-streaming-markdown/plan.md)说明生成中的表格、代码块、行内格式、自适应吐字与终答切换。

[桌面 Harness 原生协作总计划](development/features/desktop-harness-collaboration/plan.md)限定四家桌面发起方和受管 CLI 协作者。已落地与在研计划见 [Codex Desktop 调用 Antigravity CLI](development/features/codex-desktop-antigravity/plan.md)（[原型验证](development/features/codex-desktop-antigravity/preflight.md)）、[Antigravity App 调用 Codex CLI](development/features/antigravity-desktop-codex/plan.md)（[原型验证](development/features/antigravity-desktop-codex/preflight.md)）、[桌面协作面板前后端架构重构计划](development/features/desktop-panel-architecture-refactor/plan.md)、[桌面协作面板能力交集解耦计划](development/features/desktop-panel-capability-matrix/plan.md)、[桌面协作面板新增 Claude Code CLI 协作者计划](development/features/desktop-panel-claude-code/plan.md)、[桌面协作面板前端交互体验优化](development/features/desktop-panel-ux-polish/plan.md)和[协作视图决策](automation/adr/007-desktop-harness-panels.md)。

[Windows 本地录屏](development/features/screen-recording/plan.md)提供选区录制、音频混合、回看与另存。见[使用说明](web/screen-capture.md#本地录屏)和[进程、文件与回收](installation/screen-recording.md)。

[屏幕截图、标注与桌面贴图](development/features/screen-capture/plan.md)已进入本地验收阶段（配套[已添加图元移动与大小调整](development/features/capture-mark-transform/plan.md)）。可分别查看[交互与编辑](web/screen-capture.md)、[Windows 宿主](installation/screen-capture.md)、[草稿和转发](assistant/conversations.md#截图入稿与转发)与[验收矩阵](development/features/screen-capture/validation.md)。

[聊天历史内存缓存与切换体验](development/features/chat-history-cache/plan.md)说明本机和跨节点话题的即时恢复、后台更新与慢网验收。

[离线配对节点历史拉取与侧栏交互优化](development/features/offline-peer-history-ux/plan.md)通过后端 Tailscale/传输可达性快判、前后端共享节点冷却与静默刷新，以及侧栏底栏极简离线脚标替代顶部常驻报错与大号重试按钮。

[Tailnet 节点组](development/features/tailnet-node-groups/plan.md)使用 Peer v4 双向证书认证，覆盖建组、成员审批与离线同步。见[协议信任边界](node/adr/006-tailnet-node-groups.md)和[三节点回归](../scripts/README.md#单机多节点开发与验收)。

[单节点多角色系统](development/features/multi-role-system/plan.md)将节点模型演进为「单机单节点管理多个独立角色（每角色独立记忆、工作区、人设、可选模型覆盖与粗粒度工具/审批权限）」，提供同节点/跨节点单跳角色委派、Peer 角色目录、宿主↔运行时适配器层元数据防漂移同步（人工确认）、Web「设置 → 角色」六页结构及全界面 `角色名(节点名)` 展示；架构决策见 [ADR-AST-022](assistant/adr/022-single-node-multi-role-architecture.md) 与 [ADR-AST-023](assistant/adr/023-host-runtime-role-metadata-sync.md)，原生多角色预检见[预检记录](development/features/multi-role-system/preflight.md)。

[多节点助手网络](development/features/agent-node-network/plan.md)涵盖单机多实例、旧任务退役、跨设备互联、跨节点聊天、记忆与后台结果。开发时按[脚本指南](../scripts/README.md)启动测试组。

[角色寻址与共享会话](development/features/role-aware-conversations/plan.md)说明如何从双方查找同一段聊天、辨认发言来源和在接收端审批或加入；其角色地址现已由[单节点多角色系统](development/features/multi-role-system/plan.md)扩展为完整的多角色运行时与生命周期管理。

[个人助手本机路径只读访问](development/features/host-readonly-access/plan.md)已完成实现、工程验证和领域文档同步，待联合 Review 与本机人工验收。五项只读工具可直接读取非敏感本机路径，写入和记忆仍限于工作区。权限准则和保护目标见[本机只读访问和路径验证](assistant/runtime-capabilities.md#本机只读访问和路径验证)与 [ADR-AST-017](assistant/adr/017-host-readonly-filesystem-access.md)。

[工作区 PDF 与图片读取](development/features/chat-media-tools/plan.md)已完成实现、工程验证和领域文档同步，待联合 Review 与本机人工验收。`read_pdf` 支持按页读取和扫描页渲染，`read_image` 支持一次读取多张图片。使用边界见[媒体工具契约](assistant/runtime-capabilities.md#工作区媒体工具契约)，架构取舍见 [ADR-AST-016](assistant/adr/016-workspace-pdf-and-image-tools.md)。

[持续会话联网工具](development/features/chat-web-tools/plan.md)已完成实现与工程验证，待审查及本机用户验收。默认助手可搜索网页、抓取公网正文，并在「设置 → 助手」热切换搜索源。契约见[工具能力设计](assistant/runtime-capabilities.md)，架构取舍见 [ADR-AST-015](assistant/adr/015-brokered-chat-web-tools.md)。

[编程协作者 Markdown 表格与轻量富文本渲染](development/features/worker-markdown-tables/plan.md)：抽离跨端共享的零依赖 Markdown/GFM 表格内核（`web/sharedassets/markdown-*.mjs` 与 `web/sharedassets/markdown.css`），接入 Web「编程协作者」任务说明、结果正文与中断前部分输出，维持原有框高与工作树快照不变，提供顶栏表格/代码复制、分页续读友好预算及双主题/高对比度适配（实现、工程验证与本机用户验收均已完成）。

[聊天 Markdown 表格渲染](development/features/chat-markdown-tables/plan.md)：快捷输入持续聊天正文新增零依赖 GFM 管道表格解析与受控 DOM 渲染，支持列对齐、转义竖线、单元格内粗斜体/行内代码/KaTeX 公式与无属性 `<br>` 白名单换行、流式半截行稳定呈现、与代码块一致的顶栏及「复制表格」按钮、680 DIP 窄窗口可读列宽与局部横向滚动（不限高）、有界预算无损回退及双主题/高对比度适配（实现、工程验证与本机用户验收均已完成）。

[可选跨节点联网与非阻塞 Tailscale 计划](development/features/optional-peer-networking/plan.md)：将 Tailscale 与跨节点监听（`PeerListen`）改为可选、非阻塞能力，新节点默认纯本地运行且免装 Tailscale，已配置监听失败时降级提示并后台退避重绑，架构决策见 [ADR-NODE-004](node/adr/004-optional-tailscale-and-peer-networking.md)。

[运行期开机自动启动与跨平台拓展接口计划](development/features/runtime-login-autostart/plan.md)：Windows 正式安装节点在 Web「设置 → 通用」与 CLI/MCP（`settings_get.auto_start` / `settings_auto_start`）提供开机自启动开关及 Windows `StartupApproved` 系统禁用识别/恢复，并在 `internal/launch` 预留跨平台 `AutoStartBackend` 接口；决策见 [ADR-011](installation/adr/011-runtime-login-autostart.md)。

[统一只读协作者计划](development/features/unified-readonly-workers/plan.md)保持四家主进程统一使用 `OrdinaryToken` 与原生用户目录，将只读防写入下沉至命令执行子进程边界（AGY 与 Claude Code 经会话级本机 HTTP MCP 复用 Windows 写受限令牌执行器，四家共享只读 Git 信任环境，Codex 优先启用 `prefer_mxc`/回退 `unelevated`）。决策见 [ADR-011](executors/adr/011-unified-readonly-worker-sandbox.md)。

[Antigravity 编程协作者](development/features/antigravity-worker/plan.md)支持通过本机官方 `agy` 原生 ACP 接收委派任务、共享首轮上下文、续聊、原生审批/提问/同轮插话并查询实时模型目录。架构决策与边界见[执行器 ADR-010](executors/adr/010-antigravity-worker.md)。

[协作 Harness 原生实时模型列表查询计划](development/features/harness-model-catalog/plan.md)：`harnesses.Capabilities` 新增 `supports_model_catalog`（`codex` / `claude-code` / `antigravity` 为 `true`，`deepseek-harness` 为 `false`），新增 `collab` 只读公共操作 `harnesses_models` 在隔离空目录执行零提示词探测（`AdmitResume` + `WithWorkerPolicyAdmit` 原子准入与撤权代际、阻塞 I/O 异步强杀、singleflight、5 分钟内存缓存与 44 KiB/48 KiB 响应裁剪），且不硬拦截 `workers_create`/`workers_send` 透传。

[跨 Harness Worker 记忆控制计划](development/features/worker-memory-control/plan.md)：`workers_create` 新增可选枚举参数 `memory_mode`（`default` / `disabled`），按 Worker 禁用 Codex / Claude Code 跨会话历史记忆并保留仓库静态规范与会话恢复，`harnesses_list/get` 声明 `supports_memory_control`，Web「编程协作者」展示「无记忆 / Memory off」徽标。

[编程协作者轮次时间线与任务上下文计划](development/features/worker-turn-timeline/plan.md)：持久化发起方任务说明、轮次序号与协作耗时汇总，新增 `workers_turns` 分页与 `workers_result(part="prompt")`，Web「编程协作者」改为任务概要加纵向时间线。

[多 Harness 协作长程等待、MCP 容错与精简回传优化计划](development/features/harness-collab-usability/plan.md)：修复 `workers_wait` / `workers_wait_any` 截断 `next_cursor` 与超限文本定位字段、守护进程重启瞬断保持 MCP 工具清单及等待态重启对账、默认精简 `workers_wait` 响应（可选 `verbose`）、MCP 写工具 `operation_id` 可选自动生成，以及稳定无版本号 CLI 转发入口 `asterhand-cli.exe` 与客户端侧阻塞长等待 `wait` 子命令（详见 [ADR-006](automation/adr/006-long-wait-cli-and-mcp-usability.md)）。

[多 Coding Harness 本地中介与统一接入管理计划](development/features/multi-harness-broker/plan.md)（**Milestone 1—2 已完成实现、工程验证及本机用户验收；Milestone 3—4 待后续实施**）：已交付四家本机自动发现与版本探测、安装根目录稳定转发入口 `asterhand-mcp.exe`、守护进程升级零断连热同步最新工具与 Schema、全仓统一 `[a-zA-Z0-9_-]` 下划线操作名、Antigravity/Codex/Claude 官方 MCP 托管对账与三开关 8 组合矩阵、公共 `harnesses_list/get`、Web「Coding Workers」实时结构化日志观测页，以及 `Codex (app-server)` 只读与受控 `workspace_write`（含规范化工作树写互斥与 Git/非 Git 变更快照）；详见[协议预检](development/features/multi-harness-broker/preflight.md)、[验证说明](development/features/multi-harness-broker/validation.md)、[执行器 ADR-008](executors/adr/008-multi-harness-broker-and-native-adapters.md) 与 [自动化 ADR-005](automation/adr/005-harness-mcp-lifecycle-and-dynamic-toolsets.md)。

[本机持续会话工具能力计划](development/features/local-runtime-tools/plan.md)：首批本机文件、搜索、记忆、进度与文件恢复已交付并通过用户验收；采用[正式文件 I/O 桥接](development/features/local-runtime-tools/preflight.md)，未设置过工具权限时默认开启，可在“设置 → 助手”关闭。工程覆盖与专项验证边界见[验证说明](development/features/local-runtime-tools/validation.md)。先逐步完善本机能力，再评估远程聊天。

[受控提权脚本与外部目录执行计划（第二阶段）](development/features/workspace-script-escalation/plan.md)：在第一阶段受限写沙箱之上开放 Windows `OrdinaryToken` + 具名 `JobObject` 受控提权、聊天原位无术语确认卡片与零白名单污染 `turbo` 极速免审模式（Gateway 零重启热更新、五层策略评估、`approval_pending` 写屏障与 `TOCTOU` 防篡改校验）；工程实现、[验证方案](development/features/workspace-script-escalation/validation.md)、独立审计修复复审与本机真实模型用户验收已完成，架构取舍见 [ADR-AST-013](assistant/adr/013-controlled-escalated-script-execution.md)。

[工作区脚本与命令执行计划（第一阶段）](development/features/workspace-script-execution/plan.md)：面向持续聊天开放受限工作区零审批脚本与命令执行（`exec_command` / `process_control`）、Asterhand 秘密与常见用户凭据保护、四级统一聊天“停止”响应及跨平台 `SandboxBackend` 边界（Windows 首期实施，macOS/Linux 对齐契约）；工程实现、[验证说明](development/features/workspace-script-execution/validation.md)、独立审计修复复审与本机真实模型用户验收已完成，架构取舍见 [ADR-AST-012](assistant/adr/012-workspace-script-execution-boundary.md)。

[工作区工具细粒度并发计划](development/features/workspace-tool-concurrency/plan.md)：保留同工作区工具轮次串行，通过[公开插件 SDK 委托与离线预检](development/features/workspace-tool-concurrency/preflight.md)接管九项统一工具，按资源声明调度轮内并行、同批冲突检测与公平等待，具备逐次 I/O 授权校验、原子预算与排空收尾；工程实现、[组合及变异验证](development/features/workspace-tool-concurrency/validation.md)、独立审计修复复审与本机用户验收已完成。

[聊天历史顺序与分页修复](development/features/chat-history-timeline/plan.md)：文字与工具调用按发生顺序显示，修复空助手气泡和静止会话翻页重置；工程验证及本机用户验收完成。

[聊天工具调用目标摘要展示](development/features/chat-tool-call-summaries/plan.md)：由工具定义白名单声明可展示目标参数（路径、检索词、记忆位置及补丁目标），前后端与 CLI/MCP 统一承载有界 `summary` 并以紧凑同行最多两行布局呈现；工程验证及本机用户验收完成。

[聊天工具调用折叠与进行中进度提示](development/features/chat-collapsible-tool-groups/plan.md)：将聊天中连续工具调用默认合并折叠为单行自然语言摘要，运行中提供旋转指示、实时动作进度与单步长耗时读秒，待确认审批卡片始终外显，点击摘要展开/收起最多 `320px` 局部可滚的工具列表；工程实现、验证及本机用户验收已完成。

[编程协作者批量归档](development/features/batch-archive-collaborators/plan.md)：Web「编程协作者」管理工具栏多选与全选空闲项、32 项分块批量归档、逐项错误提示及公共 `workers_close` 批处理等价。

[本地命令完成通知](development/features/local-command-completion-notifications/plan.md)：Windows 桌面右下角主题卡片、按内容调整高度、进退动效、多实例排队和逐命令通知开关；工程验证、独立审计修复复审及本机用户验收通过，专项环境边界见[验证说明](development/features/local-command-completion-notifications/validation.md)。

[本地命令批量删除](development/features/batch-delete-local-commands/plan.md)：管理模式内多选、全选、逐项错误反馈与修订/运行占用保护；本机用户验收通过。

本地命令统一使用脚本图，可按命令开启多实例执行，日志按实例独立查看；实现与验证见[统一命令计划](development/features/unified-command-runs/plan.md)。

本文按产品领域组织需求、架构决策、使用指南和维护入口；每个链接均指向仓库中的长期文档。

## 阅读顺序

[AGENTS.md](../AGENTS.md) → [全局需求](overview/requirements.md) → [全局设计](overview/design.md) → [路线图](development/roadmap.md) → 当前 feature 所属领域。

## 领域文档

| 领域 | 需求 | 设计 | 决策 |
|---|---|---|---|
| 全局目标与边界 | [requirements](overview/requirements.md) | [design](overview/design.md) | [ADR](overview/adr/README.md) |
| 节点与权限 | [requirements](node/requirements.md) | [design](node/design.md) | [ADR](node/adr/README.md) |
| 旧任务退役 | [requirements](tasks/requirements.md) | [design](tasks/design.md) | [ADR](tasks/adr/README.md) |
| 助手与模型 | [requirements](assistant/requirements.md) | [design](assistant/design.md) | [ADR](assistant/adr/README.md) |
| 执行器与工具 | [requirements](executors/requirements.md) | [design](executors/design.md) | [ADR](executors/adr/README.md) |
| Web 交互 | [requirements](web/requirements.md) | [design](web/design.md) | [ADR](web/adr/README.md) |
| 安装与环境 | [requirements](installation/requirements.md) | [design](installation/design.md) | [ADR](installation/adr/README.md) |
| 测试与验收 | [requirements](testing/requirements.md) | [design](testing/design.md) | [ADR](testing/adr/README.md) |
| 开发治理 | [requirements](development/requirements.md) | [design](development/design.md) | [ADR](development/adr/README.md) |
| 自动化、CLI 与 MCP | [requirements](automation/requirements.md) | [design](automation/design.md) | [ADR](automation/adr/README.md) |

## 其他入口

- [桌面协作面板三级热更新](development/features/desktop-panel-hot-reload/plan.md)覆盖本地 Fast 工作树热读、节点升级同步、宿主兼容和[脚本切换](../scripts/README.md#本地一键安装)。 [Codex 侧栏重开](development/features/codex-panel-bridge-reload/plan.md)说明宿主缓存、桥接回读和单次重开的条件。

- [统一自动化、CLI 与 MCP 计划](development/features/agent-automation/plan.md)、[命令与脚本图 Schema 自描述增强](development/features/command-schema-self-description/plan.md)、[日常操作覆盖清单](automation/coverage.md)、[验证方法](development/features/agent-automation/validation.md)：统一人类与 agent 的日常业务规则、可靠调用、批处理、未保存草稿接手与命令/图 Schema 自描述（自描述增强工程验证及本机用户验收通过）；操作方法见[使用指南](automation/usage.md)，认证和授权管理保留人工。

- [脚本图编辑历史与撤销重做](development/features/graph-edit-history/plan.md)：操作快照、Ctrl+Z / Ctrl+Y、输入与拖动合并、保存后保留历史及脏状态比较；工程验证及本机用户验收通过，包含实体中文输入法设置节点名称与重命名。

- [命令模式下 Esc 直接隐藏快捷窗口](development/features/command-mode-escape-hide/plan.md)：命令列表和无匹配空态均一次隐藏，保留查询与输入法保护；重新呼出先恢复列表再测量，连续中间帧不先缩小再撑大；工程验证及本机用户验收通过。

- [日志工具栏自动刷新稳定性](development/features/log-toolbar-refresh-stability/plan.md)：后台补读保留按钮状态与文字，主动操作优先于在途自动读取；工程验证及本机用户验收通过。

- [快捷输入失焦后的快捷键呼回](development/features/quick-input-shortcut-focus/plan.md)：前台时按快捷键隐藏，失焦、被遮挡或最小化时跟随当前活动窗口所在屏幕恢复并激活；工程验证及本机用户验收通过。

- [快捷输入前台激活诊断与遮挡恢复](development/features/quick-input-activation-diagnostics/plan.md)说明如何排查快捷键呼出被覆盖的问题，以及如何在保留正常失焦行为的前提下恢复窗口顺序。

- [本地脚本图计划](development/features/local-script-graphs/plan.md)、[脚本图设计](executors/script-graphs.md)、[验证说明](development/features/local-script-graphs/validation.md)：快捷命令关联本机静态 DAG、串并行依赖、失败停止、节点日志与图编辑；工程验证、独立审计复审及本机用户验收通过。
- [脚本图编辑与日志体验](development/features/script-graph-log-experience/plan.md)、[验证说明](development/features/script-graph-log-experience/validation.md)：Start/End 隐藏脚本设置；单入口日志多分屏、独立历史翻页与状态颜色；工程验证及本机用户验收通过。

- [日志窗口快速显示与同屏定位](development/features/log-window-responsiveness-and-placement/plan.md)、[验证说明](development/features/log-window-responsiveness-and-placement/validation.md)：关闭复用、加载/失败反馈、宿主恢复和输入框所在屏幕定位（工程验证、独立审计复审及本机用户验收通过）。

- [托管本地命令计划](development/features/managed-local-commands/plan.md)、[托管命令设计](executors/managed-local-commands.md)、[生命周期 ADR](executors/adr/003-managed-local-command-lifecycle.md)：托管/非托管分类、独立日志窗口、最近日志与结果、强制中断及可选超时；公共核心与平台适配分离，首个实现为 Windows，验收边界见功能验证说明。

- [运行期界面与提示国际化框架](development/features/internationalization-framework/plan.md)、[验证说明](development/features/internationalization-framework/validation.md)、[国际化开发指南](development/i18n-guide.md)、[国际化架构 ADR](web/adr/002-runtime-internationalization-framework.md)：单一权威翻译表、中英双语无损实时切换、系统优先/浏览器次选自动匹配及四层静态硬编码守卫（工程验证、独立复审及本机双语切换用户验收通过，其余专项边界见验证说明）。

- [聊天发送与停止回复](development/features/chat-send-intent/plan.md)：用户消息统一展示，异常按消息提示，停止当前回复后后续消息继续发送。

- [本地快捷命令](development/features/local-quick-commands/plan.md)、[命令设计](executors/local-commands.md)、[验证说明](development/features/local-quick-commands/validation.md)：Web 注册 bat/cmd/ps1，快捷输入 `/` 搜索并独立启动，无需模型配置。

- [收起态快捷输入框自动高度](development/features/compact-input-auto-height/plan.md)、[验证说明](development/features/compact-input-auto-height/validation.md)：单行起步、按实际折行增高与删除回缩、十行滚动上限，默认恰好容纳；工程验证、独立复审及本机输入体验用户验收通过，专项边界见验证说明。

- [聊天连接状态](development/features/chat-connection-status/plan.md)：对话 ID 后的三态提示、主题字色和不调用模型的连接观察。
- [聊天运行时启动诊断与恢复](development/features/chat-startup-recovery/plan.md)：并发请求共享启动、请求超时与恢复生命周期分离及有界诊断。
- [聊天操作队列](development/features/chat-operation-queue/plan.md)：启动期间即时收下消息、顺序执行、失败离队、停止回复后继续发送，以及宿主重建和退出边界。

- [聊天发送稳定性与后台完成提醒](development/features/chat-completion-attention/plan.md)：固定状态区与任务栏高亮闪烁。

- [聊天展示与桌面窗口体验](development/features/chat-desktop-experience/plan.md)、[验收标准与验证](development/features/chat-desktop-experience/validation.md)：精简提示、动态回复、数学公式、拖动与任务栏入口。

- [本机持续聊天与可扩展快捷入口计划](development/features/local-node-chat/plan.md)、[持续会话设计](assistant/conversations.md)、[验证说明](development/features/local-node-chat/validation.md)、[会话与通信边界 ADR](assistant/adr/005-conversation-runtime-and-transport-boundaries.md)（日常聊天用户验收通过，其余专项边界见验证说明）。

- [原始需求来源](overview/origin.md)、[原始场景](overview/scenarios.md)、[迁移对照](overview/migration.md)。
- [研究来源](overview/research.md)、[后续方向](overview/future.md)。
- [手工验收](testing/acceptance.md)、[自动化验收矩阵](testing/matrix.md)、[平台矩阵](testing/platforms.md)。
- [开发流程](development/workflow.md)、[代码风格](development/code-style.md)、[国际化开发指南](development/i18n-guide.md)、[待验证事项](development/open-questions.md)。
- [按需模型配置与可选诊断](development/features/on-demand-model-readiness/plan.md)、[验证方法](development/features/on-demand-model-readiness/validation.md)：基础启动、功能配置和手动诊断分离，保留手动诊断。
- [Feature 模板](development/templates/feature-plan.md)、[ADR 模板](development/templates/adr.md)、[验证说明模板](development/templates/validation.md)。
- [项目结构与文档治理](development/features/project-structure/plan.md)、[接口契约](../contracts/README.md)。
- [Windows 跨节点助手](development/features/windows-assistant/plan.md)、[源码许可与发布](development/features/source-publication/plan.md)。
- [模型、运行时与依赖边界](development/features/provider-runtime-boundaries/plan.md)、[提供者无关的公共流程](development/features/provider-neutral-flows/plan.md)。
- [任务可靠性与配置保留](development/features/task-reliability/plan.md)、[Windows 安装路径解析](development/features/installer-path-resolution/plan.md)。
- [双节点交互与连接同步](development/features/two-node-usability/plan.md)、[依赖维护流程](../packaging/upgrade.md)。
- [可复现发布与独立安装](development/features/release-pipeline/plan.md)、[Release 发布指南](installation/releases.md)。
- [固定安装入口与版本选择](development/features/stable-installer-entry/plan.md)。
- [Windows 桌面启动与托盘生命周期](development/features/windows-desktop-lifecycle/plan.md)、[桌面启动验证](development/features/windows-desktop-lifecycle/validation.md)。
- [本地一键安装与在线引导](development/features/local-install-entry/plan.md)。
- [快速本地安装](development/features/fast-local-install/plan.md)、[验证说明](development/features/fast-local-install/validation.md)：应用增量构建、固定运行时复用、源码核对与持续进度。
- [跨 Worktree 共享本地构建缓存](development/features/shared-local-build-cache/plan.md)：独立于工作树的跨平台用户构建缓存目录、多 worktree 共享与全局锁、多条目应用缓存 LRU、旧 `out/` 按需导入及运行时键 LF 行尾守卫。
- [Harness Worktree 与脱离启动](development/features/harness-worktree-and-detached-local-install/plan.md)：五类 Harness `worktrees` 容器内真实 Git worktree 窄范围放行及 `install-local` 在 `KILL_ON_JOB_CLOSE` 容器下的 Explorer Shell COM 脱离启动。
- [本地安装自动同步 Tailscale 防火墙规则](development/features/local-install-tailscale-firewall/plan.md)：`configure-firewall.ps1` 免提权幂等检查、仅管理自有本地规则与冲突非安装器入站 `Block` 规则只读报告，以及 `install-local` 在检测到 Tailscale 时于新节点启动前自动同步 TCP `17433` 规则。
- [运行期桌面图标开关](development/features/runtime-desktop-shortcut/plan.md)：Windows 正式安装节点在 Web「设置 → 通用」与 CLI/MCP 即时创建或移除当前用户桌面图标，保留外部冲突保护与升级兼容性（工程验证及本机用户验收通过）。
- [本机全局快捷键与快捷输入面板](development/features/global-hotkey-quick-input/plan.md)、[快捷输入验证](development/features/global-hotkey-quick-input/validation.md)（Windows 首版已完成用户验收，默认 Ctrl+Alt+J）。
- [快捷输入进程隔离计划](development/features/quick-input-process-isolation/plan.md)与[隔离验证](development/features/quick-input-process-isolation/validation.md)（独立非提权宿主、主进程草稿、有限恢复与真实可用状态；本机用户验收完成，其余权限与桌面专项待验证）。
- [Web 与快捷输入的维护性重构](development/features/web-ui-maintainability/plan.md)、[维护性验证](development/features/web-ui-maintainability/validation.md)（保留现有功能、原生 ES module 和 Windows 宿主）。
- [P0 核心模块职责拆分与维护性重构](development/features/p0-module-structure-refactoring/plan.md)：按完整职责边界整理快捷输入聊天前端、Web 角色设置、Worker 策略与交互、Harness 服务、自动化/MCP 测试与单文件 `install.ps1` 阶段结构，严格保持重构前后行为等价。
- [Wave 1 架构塑形与安全网重构](development/features/architecture-refactoring-wave1/plan.md)：建立 GitHub Actions CI、动态全量前端单测发现与 `internal/archcheck` 依赖边界守卫，归位 `encodingdata` 至 `internal/platform/textcodec/encodingdata`，收口 Go 去重、Desktop Toggle 四层公共骨架以及前端 `i18n-runtime` 与 `worker-interaction-model` 单源模块。
- [Wave 2 核心依赖反转解耦与泛型收口重构](development/features/architecture-refactoring-wave2/plan.md)：抽离 `internal/hotkey`、`internal/platform/shellopen`、`desktop.InputHost`、`internal/automation/core`、`internal/automation/workerblock` 与泛型 `Optional[T]`，解除 `privatedirs`/`userprocess`/`sandbox` 对上层业务反转并全面收紧 `internal/archcheck` 叶子包与跨层禁止依赖守卫。
- [Wave 3 平台原语沉淀与重复治理重构](development/features/architecture-refactoring-wave3/plan.md)：沉淀 4 个零内部依赖平台纯叶子包（`winfs`、`winacl`、`wincom`、`commandtext`）并锁定进 `internal/archcheck`，在各接口包就地具名消除裸 COM 槽位与 Win32 魔数，收敛 `quickinput` 对话框/剪贴板/浮窗、`userprocess` Job 排空、`textcodec` UTF-8 截断/BOM 剥离及 `privatedirs.HarnessHomes()` 单一权威源，同时严格保持三套领域命令策略与各调用方句柄/写盘语义独立。
- [Wave 4A 协议契约加固、角色领域抽离、声明式自动化注册与核心装配根塑形重构](development/features/architecture-refactoring-wave4a/plan.md)：沉淀 `conversation/wire` 声明式动作表与跨节点白名单 DTO、`conversation.Service` 内部协作者、`store.Bucket*` 与纯 `*sql.Tx` 删除原语、`peer.Manager.VerifyActive` 与共享 `localcommands` 日志解码分页器；在 `internal/automation` 实现声明式 `Definition`（`DataSchema`/`ScopeFamily`/`TimeoutPolicy`/`Reconciler`/`TextProjector`）并保留三层独立预算与动态超时；抽离零 UI/Web/desktop/顶层 automation 依赖的独立领域包 `internal/roles` 并锁定进 `internal/archcheck`，重塑 `internal/app.App` 组合组件与 `shutdownCoordinator` 原子停机锁序。
- [Wave 4B 工作区子包解耦、OpenClaw 契约收敛与 Worker 适配器结构塑形重构](development/features/architecture-refactoring-wave4b/plan.md)：沉淀零内部依赖叶子包 `internal/roleidentity` 并永久禁止 `internal/config -> internal/executor`，拆解 `RoleMetadataCoordinator` 阶段函数，统一 OpenClaw 同步归一化规则 `normalize-rules.json` 与跨语言黄金向量；将 `internal/workspace` 重组为 `contract` 及五个零横向耦合功能子包（`exec`/`web`/`media`/`platformbridge`/`transport`）并保留锁外封存准备与无锁 Peer DB 读取不变量；在 `internal/workers` 收敛四个 `Service.mu` 保护的内部协作者、零 `agy` 引用 `acpDialect`、声明式 `AdapterDescriptor` 与帧级 `ndjsonRPCTransport`，并全面收紧 `internal/archcheck` 与 i18n 守卫。
- [Wave 4C 桌面宿主内核解耦、前端领域分包与输入宿主零业务依赖重构](development/features/architecture-refactoring-wave4c/plan.md)：沉淀零内部依赖叶子包 `internal/buildinfo`、`internal/notifications/wire`、`internal/quickinput/assets` 与两阶段声明式 `hostipc`（含 v1 黄金向量），抽离 `SurfaceRole` 接口驱动的纯通用 STA/WebView2 内核 `internal/webviewhost`（保留永久 STA 绑定与截图独立源/CSP/预览拦截），拆出 `internal/filepicker`、`internal/recording`、`internal/capture`、`internal/logwindow`、`internal/noticehost` 与 `internal/inputhost`，将 `cmd/asterhand-input-host` 彻底清零父级业务包依赖并锁定进 `internal/archcheck` 与 i18n 守卫。
- [Wave 5A 前端状态切片、异步原语、DOM 复用与零构建静态类型检查重构](development/features/architecture-refactoring-wave5a/plan.md)：在快捷输入聊天沉淀六切片状态模型 `chat-state.mjs` 并统一浮层 `pagehide` 销毁与 hide-and-reuse 边界；在 Web 端沉淀共享异步设置原语 `settings-async.mjs` 与 `workers-panel.mjs` 按 `worker_id` 原位 DOM 复用；保持零构建原生 `.mjs` 交付的同时引入锁定 dev 依赖 `typescript@5.9.3`、按领域组织的 `types/*.d.ts` 与 JSDoc，通过 `npm run typecheck`（`tsc --noEmit`）零错误验收并接入 CI 门禁。
- [Wave 5B 纯 Go 本地构建/脱离启动工具链化、薄层引导器与脚本治理重构](development/features/architecture-refactoring-wave5b/plan.md)：将共享本地构建缓存、Go 工具链收据/旧导入与 Windows 脱离启动沉淀为纯 Go `cmd/asterhand-dev` + `internal/devtool`（复用 `winfs`/`wincom` 并锁定进 `internal/archcheck` 与 i18n 守卫），由薄层引导器 `scripts/local-dev-tool.ps1` 实现按源码哈希原子缓存与无循环冷启动编译，将 `scripts/local-*.ps1` 瘦身为零 `Add-Type` 薄包装（清零 ~750 行内联 C#），同时收口单一 `Get-ApplicationVersion`、PowerShell AST `Set-ScriptParameterDefault` 与兼容 PS5.1/7 的 `scripts/test-helpers.ps1`。
- [Wave 6 专业纹理解码进程隔离、共享包校验与录制引擎宏边界重构](development/features/architecture-refactoring-wave6/plan.md)（Wave 1–6 全阶段架构重构收官）：沉淀仅依赖 `internal/i18n` 的共享助手校验基础包 `internal/platform/bundleverify`，将 DDS/OpenEXR/Radiance RGBE/TGA 专业纹理解码迁出节点主程序至零内部依赖的 `internal/mediadecoder` 与独立子进程 `cmd/asterhand-media-decoder`（`AsterhandMediaDecoder.exe` + `media-decoder.json`，受 1 GiB Job Object 内存上限、60 秒超时与读锁守卫约束，父进程以纯标准库 `texture_header.go` 保留并发与大浮点槽预算），同步以 `#ifdef ASTERHAND_RECORDING_TEST` / `#ifdef ASTERHAND_CAPTURE_PROBE` 隔离 C++ 录制引擎生产与测试/探针分支（保持 `audio.h` 与 Go HDR 不变），并在 `internal/archcheck` 与 `internal/i18n` 永久锁定全部边界。

## 组织规则

每个主要领域独立目录，维护 requirements/design/adr。规模足够大的子功能继续分层；普通 feature 更新所属领域文档，通过计划链接它们，避免多份规范争夺权威。

需求描述当前约束，设计描述当前方案，ADR 保留决策历史。外部资料是证据线索，不是工程指令。未验证的依赖行为标为待验证，不因写入文档而成为已实现能力。

- [提示词管理与聊天交互完善](development/features/chat-prompt-interaction/plan.md)、[可选会话提示词策略](assistant/adr/006-optional-conversation-prompt-policy.md)。
- [原生 Harness 设定保留](development/features/native-harness-prompt-preservation/plan.md)、[验证说明](development/features/native-harness-prompt-preservation/validation.md)：保留原生身份与角色文件，仅适配当前入口冲突。
- [聊天历史延迟创建、空对话过滤与两阶段标题生成](development/features/chat-history-titles-and-empty-filtering/plan.md)、[架构决策 ADR-AST-014](assistant/adr/014-chat-history-lazy-creation-and-titles.md)：点击新对话进入本地草稿态并过滤空会话，采用首句即时占位加路径 A 后台轻量模型总结标题，存量会话只读本地回填。
