# 执行器与工具需求

EXEC-CHAT-01 要求聊天工具提交的命令和编程协作者轮次可由节点在原回复结束后继续跟进。以具体运行或 Worker 轮次的真实终态生成回信，遵循原有并发、授权与停止规则。接纳不明时先核对，禁止因回信缺失重新启动。

## 本地快捷命令

自动化要求（已接入公共操作）：EXEC-AUTO-01 扩展本机命令的受授权 agent 管理和执行入口，三入口共用注册、路径校验、运行锁和执行监督；EXEC-AUTO-02 要求跨客户端可恢复的启动身份、精确 run ID、对象修订及结果/收据独立保留；EXEC-AUTO-03 要求完整图/批量局部编辑和可直接读取的有界日志文本。范围见[自动化需求](../automation/requirements.md)。下表原有手动入口和当前轮规则按[统一操作 ADR](../automation/adr/001-shared-operations.md)扩展为本机授权调用及有界历史，普通用户执行和停机清理不变；远程和内置模型启动仍后置。

| ID | 要求 |
|---|---|
| EXEC-CMD-01 | 本机用户通过快捷输入显式启动预注册 Windows bat/cmd/ps1；与模型生成、远端会话隔离 |
| EXEC-CMD-02 | 注册包含主名、别名、描述、图、allow_concurrent 与整图超时；脚本启动信息属于节点；名称唯一，不自动合并配置 |
| EXEC-CMD-03 | schema 4 原子保存、修订校验；旧格式不迁移、不自动清空；删除注册保留脚本 |
| EXEC-CMD-04 | 所有命令普通用户受管执行，节点退出停止，UI 关闭不停止；未知投递不自动重试 |
| EXEC-CMD-05 | 缺失项保留并可定位修复，执行前复核；路径、参数、权限、IPC 与认证由应用保证，脚本自身行为和依赖由用户负责 |
| EXEC-CMD-17 | 按显式集合批量删除，逐项校验对象修订与运行占用并返回可核对结果；部分失败不回滚成功项，不删除脚本文件 |
| EXEC-CMD-18 | 命令级 notify_on_completion 默认开启，当前格式缺失字段的旧命令按开启处理；显式关闭、修订保护、复制与 UI/CLI/MCP/草稿一致 |
| EXEC-CMD-19 | 整次运行完成保存后发布一次通知事实，按接纳时配置决定是否提醒；不因步骤退出、历史读取或重启核对而重复提醒，展示故障不影响执行 |

当前功能契约见[本地命令设计](local-commands.md)，实施状态见[功能计划](../development/features/local-quick-commands/plan.md)。

## 本地命令执行与日志

以下为所有本地命令的执行要求，当前有效设计见[统一命令计划](../development/features/unified-command-runs/plan.md)。

| ID | 要求 |
|---|---|
| EXEC-CMD-06 | 命令只有脚本图；取消托管/非托管、单脚本/图与终端类型；非交互执行，交互仅预留可选接口 |
| EXEC-CMD-07 | allow_concurrent 默认 false；按命令 ID 限制重叠，允许时每实例独立；接纳到收尾占用受控，具体上限见执行设计 |
| EXEC-CMD-08 | 持续保存各实例 stdout/stderr；最近按接纳顺序，其他当前轮日志到下一轮接纳才清理；容量超限可见失败，不静默截断 |
| EXEC-CMD-09 | 自然成功/失败按入口脚本退出码；执行完毕、执行出错和执行中断持久保存，正在执行/正在停止仅为活动阶段，stderr 内容不直接决定结果 |
| EXEC-CMD-10 | 按 run ID 强制停止；停止全部显式携带当时的实例集合，不影响后接纳者；重复停止幂等 |
| EXEC-CMD-11 | 托管注册可选整次执行超时，默认无；到期停止受管进程树并记失败/超时，日志保留；计时不因输出、界面或请求生命周期重置 |
| EXEC-CMD-12 | 节点退出统一停止托管执行，UI 关闭/重建不影响执行；异常退出恢复保留可确认原因和已落盘日志，结果不明标中断且说明，禁止自动重跑 |
| EXEC-CMD-13 | 任一实例未收尾禁止修改或删除；删除清理全部命令记录，保留脚本；持久清理意图保障恢复 |
| EXEC-CMD-14 | 完成、停止、超时和退出由同一状态机仲裁；进程树清理与日志收尾完成前不释放占用，启动/停止身份、恢复和存储故障不能产生双执行或虚假终态 |
| EXEC-CMD-15 | 公共命令/状态/日志契约与平台分离，脚本路径策略、执行监督、计时和必要文件操作通过窄接口注入；Windows 为首个实现，其他平台缺少必需能力时明确拒绝，不降级为非托管或伪报停止成功 |
| EXEC-CMD-16 | 查看日志先显示独立窗口，页面异步加载；关闭后有界缓存并暂停刷新，失败及时反馈且可显式重建，窗口或宿主恢复不改变命令执行 |

详细契约见[托管命令设计](managed-local-commands.md)，实施与验收见[托管命令计划](../development/features/managed-local-commands/plan.md)。

## 本地脚本图

| ID | 要求 |
|---|---|
| EXEC-GRAPH-01 | 命令统一为静态图，最小开始→脚本→结束；不迁移旧配置 |
| EXEC-GRAPH-02 | 唯一开始/结束、无环且所有节点位于开始到结束路径；服务端验证身份、边和容量 |
| EXEC-GRAPH-03 | 全部前置成功才调度；图内与本机节点并发有界，同命令实例并发受 allow_concurrent 控制 |
| EXEC-GRAPH-04 | 任一失败禁止新启动、停止活跃节点，清理确认和日志收尾后结束；错误策略独立于实际结果 |
| EXEC-GRAPH-05 | 整图与节点执行身份和结果分离；配置固定，节点超时与整图超时独立 |
| EXEC-GRAPH-06 | 每实例持久日志标记节点且独立解码，当前轮多实例完整读取；使用新存储格式，不承担旧格式兼容 |
| EXEC-GRAPH-07 | 崩溃恢复核对所有节点身份，不自动重跑，清理未知继续占用；窗口不拥有执行 |
| EXEC-GRAPH-08 | 连线仅表达依赖，无隐式数据传递、回滚、重试或常驻服务就绪语义；不增加远端/模型启动能力 |
| EXEC-GRAPH-09 | 日志支持按脚本节点独立读取历史、尾页和前后分页；校验运行/节点身份，读取量及响应有界，保留每实例合并读取与节点分页，不兼容旧持久格式 |

详细行为见[脚本图设计](script-graphs.md)。

## 运行时及本机诊断

旧文件任务的执行、派单和交互接口随[旧任务退役](../tasks/design.md)删除。保留本机模型诊断、运行时选择与真实能力检查。

| ID | 要求 |
|---|---|
| EXEC-01 | 运行时采用独立适配器契约，不依赖具体编程协作者的会话类型 |
| EXEC-03 | 能力明确区分工具回调、进程取消与不支持的原生事件、恢复和审批 |
| EXEC-06 | 模型替身用于可重复的本机诊断测试，真实模型验收独立执行 |
| EXEC-07 | Agent runtime 由工厂选择，adapter 自己管理执行、配置校验、安装布局发现和诊断；未知 runtime 不回退 |
| EXEC-08 | 适配器必须通过结果、失败、取消、工具模式和凭据边界契约；新增运行时不改变节点协议 |
| EXEC-09 | 公共配置/CLI 不声明提供者专用字段；运行时选项由适配器校验并声明全部已知受保护目录，公共授权检查拒绝重叠和目录别名绕过 |
| EXEC-10 | 功能配置检查归 executor/adapter，采用有界本地读取，不调用模型或启动运行时；聊天与诊断工具条件分别判断，真实执行继续校验运行时和工具契约 |

编程协作作为独立领域实现，沿用本节的执行器边界。当前适配器与其访问、取消、恢复能力见下文多 Coding Harness 需求及[Antigravity 适配器决策](adr/010-antigravity-worker.md)。

本机模型检查使用 `Execute(ctx, Run)`，仅接受 `probe` 模式和无副作用检查工具。旧文件任务的 EXEC-02、EXEC-04、EXEC-05 已退出。

## 会话运行时适配

当前源码已接入，验收边界见[本机持续聊天计划](../development/features/local-node-chat/plan.md)。

| ID | 要求 |
|---|---|
| EXEC-CHAT-01 | 持续会话能力与一次性诊断接口并列；创建/发送/历史/事件/状态核对/停止按产品语义适配，厂商 RPC、ID 与游标保持私有或不透明 |
| EXEC-CHAT-02 | 首个聊天 adapter 复用锁定 OpenClaw/provider，在独立 state 下管理 Gateway；默认允许受限工作区工具白名单，人工关闭后使用纯文本模式；关闭代码、skill 执行、管理命令及不受控插件/渠道，验证最终有效能力与拒绝路径 |
| EXEC-CHAT-03 | 新 harness 以能力及契约测试接入；可靠收据、历史和恢复不足时明确不支持；不使用空实现、静默 provider/runtime 回退或未验证持久化保证 |

- EXEC-PROMPT-01：会话适配器保留原生设定，优先使用配置与局部补充解决能力冲突，声明完整覆盖、补充或不支持并报告经确认的应用状态；append 已确认即为正常成功。OpenClaw 保留原生提示词与隔离工作区角色文件，通过受支持钩子补充当前入口约束，失败不得单独阻断聊天。后续 harness 遵循相同原则，工具定义以实际暴露集合为准。

## 持续会话工具执行

以下要求约束本机持续会话的 26 项工具。未设置权限时默认开启，脚本提权默认为按需询问，用户关闭总开关后保留纯文本模式。文件、脚本、联网、媒体读取与平台桥接边界见[本机工具能力设计](../assistant/runtime-capabilities.md)。

| ID | 要求 |
|---|---|
| EXEC-TOOLS-01 | 公共层按语义能力、支持/授权/就绪和执行约束表达；adapter 映射原生工具，不能落实的限制明确不可用 |
| EXEC-TOOLS-02 | 工作区内的文件操作校验真实工作区根、Windows 别名、链接和竞态。五项聊天只读工具另按 `HostReadRoot` 访问非敏感本机路径，必须检查受保护目录、最终句柄路径及封存目标。文件写入、记忆和公共工作区操作仅使用工作区授权。节点配置、凭据与运行时 state 维持保护，私有桥令牌通过环境注入 |
| EXEC-TOOLS-03 | 所有文件修改入口执行前持久保存完整前像并预留预算，具备外部并发保护（含同卷发布后恢复工作区继承 ACL）；第一阶段脚本进程仅能在工作区与受管 `<journal>/sandbox-temp` 内由内核放开 `Modify` 写入，第二阶段 Tier 2 以普通用户 `OrdinaryToken` + 具名 `JobObject` 在声明外部目录或原生 HTTPS 环境下执行，退出后均触发配额重算、reparse point 检测与文件修订冲突保护 |
| EXEC-TOOLS-04 | 同工作区工具轮次与恢复串行，轮次内按资源声明调度并发与等待（前台 `exec_command` 在等待切片窗同时独占 `DefaultRoot` 和 `HostReadRoot` 的文件子树，超出 `yieldMs` 持久化 `<journal>/es_*.json` 转由 `execManager` 后台托管后释放 `DomainFS` 锁放行只读、控制与多脚本并发，并通过 `exec_active` 写屏障延迟并发受管文件修改直至脚本退出，且待确认提权票据通过 `approval_pending` 写屏障保护引用脚本不被并发修改，`process_control` 使用独立控制域）；取消（`CancelCall`/`CancelTurn`）、轮次结束与崩溃均在锁外并行强制终止并排空 Turn 内全部在途/后台脚本及可取消搜索扫描，不自动重放未知副作用 |
| EXEC-TOOLS-05 | 文件大小、搜索扫描、工具调用、脚本时长/输出流/轮内会话数、`sandbox-temp` 磁盘配额、版本和事件存储有界，达到上限明确强杀该轮全部活动脚本并截断/锁存，不静默丢失活跃证据。工作区或临时目录超限导致的停止应保留 `workspace_limit` 或 `sandbox_temp_limit`，使用户能与主动取消区分。`"exec/start"`、`"exec/approval_wait"` 与 `"exec/poll"` 分片通过独立 `waitSlots`（24 槽）阻塞等待（单次切片 `<= 2.5s`），`"exec/kill"` 走 `controlSlots`（12 槽），`"exec/control"`（`status`/`log`/`list`）走 `ioSlots`（12 槽），避免耗尽通道或触发写超时 |
| EXEC-TOOLS-06 | 统一校验 26 项工具白名单、提示词钩子、原生权限和插件归属。`tools.web.search.enabled=false` 与 `tools.web.fetch.enabled=false` 抑制核心同名构造，`tools.deny` 屏蔽核心 `pdf`、`view_image`。`asterhand-workspace` 独占 `web_search`、`web_fetch`、`read_pdf` 与 `read_image`，总开关关闭时有效工具集为空。Go 绑定调用身份与规范化 Web 参数，掌握出站与搜索凭据。适配器将真实用户主目录注入 `userHome`。`readCodingToolConfig` 设置 `tools.fs.workspaceOnly=false`，`read_file` 和 `list_dir` 使用绑定单一封存目标的 `readBridge`。`writeCodingToolConfig` 对文件与补丁维持 `workspaceOnly=true`。外部只读目标由 Go 归入 `HostReadRoot`，按 `standard` 与 `turbo` 共用的路径规则裁决。适配器按已选模型派生 `modelHasVision`，写出 PDF Worker 后校验锁定的 Node、Worker 和 clawpdf 入口，经 `ConfigurePDFRuntime` 注入 Go 服务后才启动 Gateway。配置端点和密钥由人工管理。原生 `exec`、`process` 和 `code_execution` 保持拒绝，受控提权仍按 Go 策略和分片审批或 `turbo` 单次授权执行 |
| EXEC-TOOLS-07 | 提权策略独立保存于受限节点配置的 `ExecutionMode`（`standard`/`turbo`）、`TrustRevision` 与 `TrustRules`：按“系统硬底线 → 用户禁止 → 用户每次询问 → 会话/持久允许 → 模式兜底”五层执行，保守词法解析阻止复合连接符或裸通用解释器取得持久自动放行，修改模式或移除信任项目须在不重启 Gateway 的前提下毫秒热生效并同步清除被撤销/覆盖的会话级缓存 |
| EXEC-TOOLS-08 | 每次待确认审批票据设置 `5 分钟`最长等待上限、绑定工作目录/外部目录/可执行身份与引用工作区脚本 SHA-256 摘要，启动前复核任何篡改均返回 `approval_tampered`；用户拒绝返回非阻塞 `denied_by_user` 且不锁存 `reconciliation_required` |
| EXEC-SCHED-01 | 保留同工作区工具轮次串行，在轮次内允许无冲突工具同时执行；公共文件入口使用相同资源规则 |
| EXEC-SCHED-02 | 工具通过受信任描述登记效果、资源范围、兼容模式、容量和期限；未知工具或缺少声明时拒绝执行 |
| EXEC-SCHED-03 | 原生调用、文件桥、版本记录、取消和结果使用同一调用身份；跨调用、旧代次和身份缺失访问拒绝 |
| EXEC-SCHED-04 | 资源和执行名额一次取得，冲突等待有界且可取消；同资源按登记顺序公平执行，不阻塞不相关资源 |
| EXEC-SCHED-05 | 每次实际 I/O 前验证资源授权；未声明的访问在副作用前拒绝并记录，不能只检查工具注册信息 |
| EXEC-SCHED-06 | 保持 Windows 路径、句柄和外部修改保护；前像、容量预留、发布与逐文件收尾在并发下仍正确 |
| EXEC-SCHED-07 | 取消和超时不提前释放仍有实际工作的资源；未知副作用沿用显式核对，禁止自动重放 |
| EXEC-SCHED-08 | 记忆源文件、索引同步和索引代次有明确资源声明；搜索能看到此前已完成的记忆修改 |
| EXEC-SCHED-09 | 等待不占文件执行名额或耗尽传输通道；停止、收尾、核对和状态读取始终可进入 |
| EXEC-SCHED-10 | 每个工具有独立预期效果、组合测试和故障测试；漏声明、错误兼容模式和提前释放必须被测试发现 |
| EXEC-SCHED-11 | 并行完成顺序不改变聊天正文中的工具顺序；活动状态、分页与 CLI/MCP 可核对同一调用 |
| EXEC-SCHED-12 | 用真实 Windows 与锁定原生 Gateway 证明实际重叠、互斥和取消；性能结论附工作量与配置 |

范围、预算、原生可行性门槛和后续 harness 接入见[能力设计](../assistant/runtime-capabilities.md)；轮内资源调度的设计与测试入口见[工作区工具细粒度并发计划](../development/features/workspace-tool-concurrency/plan.md)。

## 多 Coding Harness 本地中介与协作（已完成实现与本机用户验收）

EXEC-HARNESS-06、07、08、09 的[统一只读协作者](../development/features/unified-readonly-workers/plan.md)保持四家主进程统一使用 `OrdinaryToken` 与各自原生用户目录；AGY 与 Claude Code 只读移除原生写工具、原生终端与第三方 MCP（Claude Code 只读通过 `--strict-mcp-config` 仅加载受管端点，可写保留用户 MCP），通过会话级本机 HTTP MCP 复用 Windows 写受限令牌命令执行器（保护标准 ACL 项目与全局目录，支持跨仓读取、管道、脚本、复合查询、只读 Git 历史与显式输出截断标记）；四家共享工作区及所属普通仓库根的进程级只读 Git 信任，Codex 仅在只读模式启用 Windows 非提权兼容沙箱（`prefer_mxc` 搭配 `unelevated` 回退）。保留敏感路径、提权与递归调用防护；沙箱能力缺失、启动或恢复失败时禁止降级为无沙箱开放终端、静默重建会话或自动重放，缺少命令执行器时保护等级如实回退为 `harness_tool_restricted`。

以下需求对应[多 Coding Harness 中介计划](../development/features/multi-harness-broker/plan.md)与 [ADR-008](adr/008-multi-harness-broker-and-native-adapters.md)：Milestone 1—2、Milestone 3 第 1—2 步、Milestone 4.1 与双 Agent 实时协作增强（`workers_steer`、`commentaries`/`wake_on_commentary` 与 `waiting_input` 认领续期）均已完成实现、工程验证及本机用户验收；后续按序推进 Milestone 4.2（`isolated_worktree`）与角色模板，不改变既有 OpenClaw 持续会话契约。

| ID | 要求 |
|---|---|
| EXEC-HARNESS-01 | 多 Coding Harness 协作作为独立于内置持续聊天的领域服务运行，不占用聊天生成槽 |
| EXEC-HARNESS-02 | 自动发现本机已安装的受支持 Coding Harness（支持人工路径覆盖、`PATH`、合规安装目录/注册表与只读版本检查），绝不读取、复制或代理任何第三方 OAuth/API 凭据文件 |
| EXEC-HARNESS-03 | 区分发起方（A）与被控方（B）能力边界：Antigravity、Codex、Claude Code、DeepSeek Harness 均可分别作为发起方与协作者。Antigravity Worker 通过标准本机发现与只读版本检查调用官方 `agy`（拒绝桌面 GUI `Antigravity.exe`）。调用者需有发起权限，目标需另行开启被调用权限。登录由各官方 CLI 自行管理，见 [ADR-010](adr/010-antigravity-worker.md) |
| EXEC-HARNESS-04 | 被控方适配器直接采用各家官方长期双向协议（Codex `codex app-server`、Claude Code `stream-json` 双向协议、DeepSeek Harness 的 `acp`、Antigravity 的 `agy acp --stdio`），不做一次性过渡实现，并如实声明能力矩阵 |
| EXEC-HARNESS-05 | 为被调 Worker 维护绑定规范化授权工作区的三层稳定身份（`(workspace_id, alias)` 唯一 `worker_id`、`session_epoch`/`native_session_id`、映射发前持久 `client_correlation_id` / 原生轮次与幂等 `operation_id` 的 `turn_id`）；单 Worker 同时最多 1 个活跃轮次（并发返回 `worker_busy`），`cancel`/事件/终态均核对三元组，回执丢失仅凭唯一持久关联键匹配（禁止按正文猜测），原生会话不可恢复时明确报错；按 `(threadId, turnId, itemId)` 幂等归集，仅对 `completed` 成功轮次按“优先 `final_answer` → 排除 `commentary`/工具后取最后一条无 `phase` 或 `partial_answer` 助手消息 → 无候选显式标不可用”发布最终正文，中断/失败轮次的 `partial_answer` 仅作部分输出不冒充完成结论 |
| EXEC-HARNESS-06 | 任意常规本地项目目录免逐项目登记即可协作，由服务端对规范化路径派生稳定 `workspace_id` 并内置拦截盘符根、用户主目录、节点数据目录、系统及常见凭据目录（其中用户主目录下 `.gemini/antigravity/worktrees`、`.gemini/worktrees`、`.codex/worktrees`、`.claude/worktrees`、`.dsh/worktrees` 五类白名单容器内经规范路径与非符号链接 `.git` 校验确认的单个真实 Git worktree 及其子目录允许作为协作工作区，容器根与无 `.git` 分组目录及所有配置/会话/凭据子目录保持拦截；`artifact_paths` 严格约束在对应项目根内，不宣称 Codex `readOnly` 在 Windows 上构成目录级只读 chroot）；按 `(harness × version × platform × access_mode)` 实测并声明 `os_sandbox_enforced`、`harness_tool_restricted` 或 `unsupported`；`workspace_write` 在 Milestone 2 首次开放，并在每次接纳写轮次的同一临界区内实时重算当前工作树根与路径包含关系（覆盖建 Worker 后父目录 `git init`、运行中建仓及非 Git 父子目录重叠）实施写互斥，附带诚实标注外部并发可能性的工作树/Git 快照（涵盖 staged/unstaged/untracked 及非 Git 目录）；关闭全部发起方开关或吊销凭据使旧连接全失效、仅关闭 `collab_caller_enabled` 保留剩余有效工具集并过滤旧协作收据；关闭被控方 B 的 `collab_worker_enabled` 或主动取消轮次覆盖发前、`OpenThread`/`turn/start` 待回执（取消上下文全链路贯通，各适配器在完成取锁与编码后于最后写入 stdin 前同步裁决绝不写出已取消任务帧，迟到回执不逆转已撤权状态）与运行中三窗口并受控停止 |
| EXEC-HARNESS-07 | `workers_send` 为纯写接纳立即返回 `turn_id`（接入领域收据恢复，不混合等待参数），等待统一走 `workers_wait` / `workers_wait_any`（上限 `30s`，返回实时流式活跃遥测、结构化 `next_step` 与严格隔离思维链的面向用户 `commentaries` 中间反馈，并支持 `after_commentary_seq` / `wake_on_commentary` 事件驱动提前唤醒）；对声明 `supports_steer: true` 的 Harness 提供 `workers_steer` 在 `running` 轮次内注入补充指令（Codex `turn/steer`、Claude Code `stream-json` 运行中 `user` 帧、Antigravity 原生 ACP 并发 `session/prompt` 返回 `delivery_mode="native_rpc"`；不支持时显式返回 `unsupported_steer`，不暗中取消重跑）；强制节点级活跃轮次上限（默认 4）、单轮墙钟时限（默认 30 分钟）与无事件超时（默认 10 分钟，由全量流式 delta/chunk 心跳刷新），超时、取消或停机由运行器统一裁决停止结果，区分本地断流/关闭通知与原生终态确认（含 DeepSeek 策略阻止审批后遇 ACP 本地 EOF 仍透传 `LocalClose` 核验进程树），先原生中断再同步回收 `JobObject` 并独立核验根进程退出与 Job 活跃进程清零（Windows 下 `TerminateJobObject` 失败且无法确认 `ActiveProcesses == 0` 时即使根进程已退仍返回 `process_stop_unconfirmed`，停机 `Close` 先持久化待核对状态与保锁再返回该错误）；`workspace_write` 轮次在派发前持久化初始占锁范围（`WriteLockRoot`/`WriteLockKey`）作为该次执行的固定事实，重启恢复保留原键（仅对缺失历史键的旧记录回填，不因嵌套建仓缩小范围）并对中断的非终态写轮次保守保留写锁；轮次状态、Worker 归属、保锁元数据与常驻进程摘取通过同一原子临界区提交并校验前提（`ReconcileTurn` 仅在旧轮次仍处于 `reconciliation_required` 且 Worker 仍归属该轮次时提交并在释放空闲的同一锁内摘取待回收实例、锁外仅关闭已摘取实例；常驻进程打开、登记与驱逐按服务分配实例 ID 识别，迟到对账绝不覆盖人工结论、清空新轮次归属、覆盖或误杀新轮次常驻进程）；持久化成功后再解锁并传播存储错误；临时写库故障（含进程已确认停止但启动回执丢失的 `turn_start_unacknowledged`）仅在运行器首次落盘失败时保留待持久化对账上下文，按停止核验结果决定是否保留工作树写锁，在完成对账前拦截同 Worker 新派发与 `CloseWorker`，存储恢复后经 `Cancel`/`ReconcileTurn`/`ResolveTurn` 在同一临界区校验非终态与非对账态前提并在线完成落盘与解锁（已持久化为 `reconciliation_required` 的轮次若后续对账终态提交失败则直接返回存储错误、保持原停机证据与写锁范围不变，绝不误标保锁或将已人工关闭的终态轮次重新挂回 Worker）；收到本地断流/关闭通知（含同时伴随 `StopErr`）时按实例摘取失效常驻句柄同时按 `StopErr` 保留旧轮次写锁，确保后续对账或获准新轮次重新打开健康会话；`CloseWorker` 在同一临界区重读 Worker、校验无活跃轮次及保留锁并提交关闭后再于锁外关闭已摘取进程；终态保存与最新持久记录合并以保留增量进度与 `latest_commentary_seq`；接入 `App.RequestStop` 原子停机判断，关库前等待所有访问存储的协程收尾（Store 提供关闭守卫，超时未收尾时不提前释放正在使用的数据库句柄）；长审查正文与运行日志独立于 8 KiB 收据有界落盘并同步提供分页 `workers_result` 与 `workers_logs`；受管子进程以非提权 `OrdinaryToken` + 具名 kill-on-close `JobObject` 运行（只读命令沙箱运行在 `readonly_exec` 或 Harness 原生按命令沙箱的子进程边界），支持空闲进程回收与重启对账 |
| EXEC-HARNESS-08 | 受管启动的 Worker B 优先通过原生参数或受管环境变量禁用其加载 `asterhand` MCP，并辅以服务端 `max_delegation_depth = 1` 与屏蔽 `general` 工具集兜底。Claude Code 与 Antigravity Worker 均继承各自原生用户配置并屏蔽递归调用 `asterhand`（只读模式额外注入与常规 `asterhand` 隔离的单工具 `asterhand_ro` HTTP MCP 并在权限回调中拒绝其他第三方写 MCP）；Chrome 与其他第三方 MCP 在可写模式跟随各宿主原生配置和策略 |
| EXEC-HARNESS-09 | 可写 Worker 支持正交 `approval_mode`（`auto` 默认 / `ask_human` / `strict_deny`；`read_only` 始终自动拒绝提权仅放行业务提问）：支持原生辅助审单的 Harness（Codex `approvalsReviewer="auto_review"`、Claude Code `--permission-mode auto --permission-prompt-tool stdio`、Antigravity ACP `mode="auto"` 并在不可用时回落 `accept-edits`/`default` 并通知 `approval_mode`）默认启用官方自动审批，不支持者（DeepSeek Harness）诚实声明 `supports_auto_approval: false` 并回落 `ask_human`；进入宿主审批桥的高危权限请求（`waiting_approval`）必须经 Asterhand 统一硬底线过滤并直接呈交人类本人确认（当路径/命令触及 `.gemini`/`.codex`/`.claude`/`.dsh` 时，仅当引用严格位于当前 Worker 自身已允许的 worktree `workspace_root` 内且不含 `..` 穿越时予以豁免，同级其他 worktree 与全部凭据/配置目录继续触发硬底线；严禁暴露给发起方 A 的模型代批或自行开启会话免审）；会话免审由 Go 服务端作为唯一可撤销权威，人工决定、主控回复、取消与超时在同一同步边界内裁定唯一赢家（仅获胜的人工授予 `allow_session` 先完成持久化成功再消耗并投递决定，写库失败保留原待处理请求并返回错误，冲突或失败绝不残留免审；原生回调仅消费已裁定的同一决定，不再覆写持久化标志），并逐次批准原生单次请求（Codex 固定 `accept` / `scope:"turn"`，DeepSeek/Antigravity 严格按 ACP `kind` 精确选择 `allow_once`/`reject_once` 不升级 `allow_always`），Web 撤销立即生效并回收空闲常驻进程；普通业务提问（`waiting_input`，含 Antigravity 原生 `elicitation/create`）优先回传发起方 A 经 `workers_reply`（支持可选 `request_id`，直接响应与持久收据摘要均精确保存目标 `request_id` 与 `escalate_at` 以支持同 ID 重放与 `operations_get` 补读）回答，支持“未读 15s 兜底 → A 读取后 30s 反应缓冲 → `defer_seconds`（30..300s）显式续期核实 → 附 `note` 显式升级或超时自动兜底转人工”两阶段流转（Web 保持透明可见并允许人类随时抢答）；含 `is_secret` 的秘密提问跳过 A 宽限期直达人工 UI、`workers_reply` 返回 `forbidden`、Web 与桌面浮窗的秘密文本与秘密选项均采用仅限当前卡片生命周期的遮蔽/隔离状态且不落入普通草稿、持久日志仅记录脱敏处理结果；同一轮次存在多项并发待处理交互时按 `request_id` 集合推导轮次状态（审批优先、确定性排序，且保留剩余队首进度文本而非误显 `resuming...`），仅在最后一项解决后才恢复 `running` 与超时计时 |
| EXEC-HARNESS-10 | 明确同 Windows 用户账户下的诚实信任边界，区分面向合作型 Harness 的托管策略与 OS 账户级隔离 |
| EXEC-HARNESS-11 | 每个轮次在接纳时持久化发起方原始任务说明：不超过 128 KiB 的完整正文与结果正文共用 7 天详情保留期和 64 MiB 节点详情预算，轮次摘要另存单行预览 `prompt_preview`（不超过 240 字节）与 `prompt_bytes`，随摘要保留 30 天；同一 Worker 内的轮次分配连续递增序号 `turn_seq`（取 Worker 已分配最大序号、库内最大序号与现存轮次数三者最大值加一，旧轮次被清理后不回退），本功能之前的历史轮次按开始时间推导序号并标 `turn_seq_derived`；轮次列表按 `started_at` 与 `turn_id` 稳定排序，对账或迟到更新不改变位置；Worker 提供保留期内的协作汇总：轮次数、各状态计数、需关注轮次数、首轮开始与末轮结束时间、累计轮次时长（各轮开始到结束之和，含等待审批与回答的时间，运行中轮次计到当前）与墙钟时长（创建到关闭或当前），存在已清理轮次时标 `partial` |
| EXEC-HARNESS-12 | `workers_create` 支持创建期固定枚举参数 `memory_mode`（`default` 缺省 / `disabled`），用于按 Worker 禁用受控 Harness 自身的跨会话历史记忆注入与提取（Codex `codex app-server` 传 `-c features.memories=false -c memories.use_memories=false -c memories.generate_memories=false`，Claude Code 传 `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1` 并在本次进程的 `--settings` 中设置 `autoMemoryEnabled: false`，DeepSeek Harness 无原生跨会话记忆记为合法 no-op，Antigravity 的 `disabled` 在创建时拒绝），同时保留静态仓库规范文件（`AGENTS.md` / `CLAUDE.md`）、同 Worker 跨轮及空闲回收重连的原生会话恢复和宿主原有认证配置；`harnesses_list` / `harnesses_get` 在能力画像中如实声明 `supports_memory_control` |
| EXEC-HARNESS-13 | `harnesses.Capabilities` 如实声明只读字段 `supports_model_catalog`（`codex` / `claude-code` / `antigravity` 为 `true`，`deepseek-harness` 因固定版本 ACP 无只读零落盘模型列表 RPC 且 `--dump-config` 会将完整配置树含潜在明文 `apiKey` 输出至 stdout 而声明为 `false`）；支持该能力的适配器实现 `ModelCatalogAdapter`，仅在 `collab_worker_enabled == true` 且经 `OrdinaryToken` + 具名 `JobObject` + `AdmitResume` 准入后，在空临时隔离目录执行零提示词只读协议探测（Codex `initialize` → `initialized` → `account/read({"refreshToken":false})` → `model/list`，禁用 `hooks`/`plugins`/`apps`/`memories`/`asterhand` 且不调用 `config/read`；Antigravity 执行 `agy models`，按实际返回的 ID 和显示名列出原生变体，默认值及强度以会话协商为准；Claude Code `initialize` 携带 `--setting-sources user --disable-slash-commands --tools "" --strict-mcp-config --mcp-config '{"mcpServers":{}}' --settings '{"disableAllHooks":true}'`，诚实声明 CLI 标志不覆写宿主企业级 `managed-*` 策略，且白名单解码绝不提取 `account` 邮箱/token）；所有公开错误使用固定脱敏文案；`UpdatePolicy` 关闭 `collab_worker_enabled` 时在同一写锁临界区内递增 `workerEpochs`，`AdmitResume` 与写入缓存/发布结果前均持 `workers.Service.mu` 嵌套 `WithWorkerPolicyAdmit` 在双锁临界区内校验停机状态、开关与代际，撤权/停机/超时触发时异步 `Kill()` 打断同步阻塞 I/O，`ErrProcessStopUnconfirmed` 可观测且禁止写缓存；同键并发按 singleflight 合并且调用方取消不误杀同组等待者，同 Harness 跨视图通过单槽 FIFO 排队，内存缓存（5 分钟 TTL / 16 键 LRU）绑定二进制静默指纹与代际，不从生产会话被动回填且绝不硬拦截 `workers_create` / `workers_send` 传入的模型名 |
| EXEC-HARNESS-14 | `harnesses.Capabilities` 按平台如实声明只读字段 `supports_context_source`（Windows x64 首版 `antigravity`/`codex`/`claude-code` 为 `true`、`deepseek-harness` 为 `false`，非 Windows 平台为 `false`）与 `supports_context_receive`（`codex`/`claude-code`/`deepseek-harness`/`antigravity` 均为 `true`）；支持在 `workers_create` 时刻按可验证逐请求/进程宿主原生会话身份（Codex MCP `_meta`/CLI 环境变量、Claude MCP/CLI `CLAUDE_CODE_SESSION_ID`、Antigravity CLI `ANTIGRAVITY_CONVERSATION_ID` 或 MCP 逐请求 `_meta["antigravity.google/conversation_id"]` / 回退 `_meta.conversationId`，首版关闭无 `_meta` 模糊扫描回退）或同工作区既有 Worker（复用 `workers_get` 按源 `WorkerID` 读授权）在锁外以 OS `GENERIC_READ` + 父链防逃逸 + 非 hardlink 校验（Antigravity 索引经 Win32 SQLite DB/SHM 非阻塞共享字节锁镜像至私有临时目录查询，保证宿主目录 100% 零写入且阻断跨页撕裂）严格冻结同 `workspace_root` 活动分支（Codex 按物理 rollout ID 构图穿透 `experimental_mode` 切窗与 `thread/revert`，Claude 按 `parentUuid`/`logicalParentUuid` 主祖先链穿透 `compact_boundary`/`isCompactSummary`，叶段固定 `leafEndOffset` 防读取后追加）；零 LLM 清洗、先脱敏再按 `xml.EscapeText` 转义后 UTF-8 字节裁剪（`4 KiB..128 KiB`，默认 `64 KiB`），并按目标适配器共用 JSON 编码计量全部已知字段（含 DSH `role_hint`、Codex `model`/`effort`/`cwd`/`writableRoots`）+ `4 KiB` 有界包络满足 `<= 256 KiB`（创建期预留 `16 KiB` 首轮任务头寸）；SQLite 升至 `DBSchemaVersion = 3` 单事务持久化 `worker_context_snapshots`（含 `UNIQUE(worker_id)`、`16 MiB` 节点正文配额与独立 7 天 TTL 清理），首轮 `workers_send` 将快照与首轮业务提示词合并为单条原生用户消息前置段原子投递（B 零工具调用依赖，绝不污染 `turn_prompts` 或收据正文，第 2 轮起自动复用 B 原生会话不重发）；认证读锁内绑定仅限 `ToolsetCollab` 的 `Principal.CollabCallerEpoch` 贯通至写 stdin 前同步裁决点 `BeforeWriteFrame()`；候选 SID 仅在收到绑定 `(procInstanceID, nativeSessionID, attemptTurnID, sessionEpoch)` 的真实原生接纳证据（绝不以 Claude/DSH 本地 `ClientCorrelationID` 推断）后同事务晋升 `Worker.NativeSessionID` 与 `delivered`；断点 ③ 按“写帧结果”与“进程树停止确认结果（`EXEC-HARNESS-07`）”两正交维度单事务裁决，`watchLateStartResult` 绝不改写轮次终态，`workers_resolve` 按 `pending`/`delivered`/未确认尝试三路分支（未确认分支立即释放正文归还配额、驱逐常驻句柄并递增 `SessionEpoch` 隔离迟到旧 ACK） |

EXEC-HARNESS-06 与 EXEC-HARNESS-09 的路径保护适用于批量命令的每一个目标，包括最后一个参数和切换工作目录后的相对路径。若审批期间发现受保护目录的指向变化，当前请求不得沿用会话自动批准。每次审批均须按当前目录重新评估。

EXEC-HARNESS-09 的 Antigravity 多选提问应按原始顺序提供全部选项，并将选中项逐个还原为原生选项值。表单提供“其他”字段时，自定义文本与预设选项可以一并提交，不能将已选项拼入自定义文本。

### 协作者速度档位

EXEC-HARNESS-17  Harness 能力画像应声明支持的显式速度档位，支持该能力的模型目录（当前为 Codex）应列出每个模型可指定的速度档位与归一化默认档位。Worker 创建时可指定目标 Harness 声明的速度档位，省略或 `inherit` 时继承原生设置。恢复线程保留 Worker 的选择，单次派发可独立覆盖速度，后续省略时继续继承。速度选择不改变模型、推理强度、用户配置或其他线程。未声明支持该档位的 Harness 拒绝显式速度设置。

## 桌面宿主中的协作者面板（Codex Desktop 与 Antigravity App）

EXEC-HARNESS-15  桌面集成已启用且来源可核对时，由发起方宿主桌面面板能力（`SupportsDesktopPanel`）与目标协作者面板视图能力（`SupportsPanelView`）交集决定是否记录发起线程关联（不再通过宿主×目标白名单限制；当前 Codex Desktop 与 Antigravity App 均可展示 AGY、Codex CLI 与 Claude Code CLI，形成 2×3 能力交集，含同系与同对话混用组合；Claude Desktop 暂不作为面板宿主）。同一对话仅首个接纳的受支持轮次可请求自动展示，手动先打开后不再请求。展示只包含该线程的轮次、统计、活动和待办。复用同一协作者不转移历史归属，缺少来源的旧轮次继续在原入口查看。面板读取不认领提问，不改变审批和转人工计时，不触发执行。仅当发起宿主支持原生审批表单（`SupportsDesktopPanelReview`）且目标支持面板审批（`SupportsPanelApproval`）时（当前 Codex Desktop 可原生审批 AGY、Codex CLI 与 Claude Code CLI），宿主表单可对该线程当前待审批请求允许本次或拒绝本次；发起宿主或目标不支持表单审批时（含 Antigravity App 下的 AGY、Codex 与 Claude Code 权限审批），完整权限详情（含工作目录、分列读写路径、网络请求与原生审批原因）供面板与 Web 展示并由原人工浮窗/Web 零延迟处理。原人工队列与其他入口共用，只有首次有效决定生效。桌面浮窗仅按面板实际展示且可就地处理的请求去重，不得影响 Web 队列、秘密提醒或不支持面板审批的权限请求。

EXEC-HARNESS-16  面板可读受支持目标 CLI（AGY、Codex CLI 与 Claude Code CLI）正在生成的有界可见文字。工具调用前的说明保留原条目标识，工具进展按结构化协议状态与退出码显示（不暴露工具输出原文）。终态以正式结果或中断前部分输出为准，并持久化入选终答条目标识避免面板日志与结果区重复。思考内容、子代理转发帧、秘密问题、命令原始 stdout 流和原始协议帧不进入预览。参见[Codex 首期设计](../development/features/codex-desktop-antigravity/plan.md)、[Antigravity App 接入计划](../development/features/antigravity-desktop-codex/plan.md)与[Claude Code 协作者接入计划](../development/features/desktop-panel-claude-code/plan.md)。

## 同机开发节点

EXEC-DEV-01 同一开发组内各节点独立保存 Worker 授权、写入许可与路径，禁用调用方和用户级 MCP 注册。启用同一协作者须提示并允许确认。同工作树或重叠目录上的可写 Worker 轮次跨进程互斥，拒绝时指出占用节点。不同工作树且目录不重叠的写入及只读任务可并行。
