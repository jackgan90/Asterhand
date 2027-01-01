# 测试框架设计

## Windows 环境与进程验证

按变更涉及的系统行为选择下列场景。先显式构造环境差异，再核对业务结果和安全限制。清理与等待遵循[测试编写规范](../development/code-style.md#异步测试与资源清理)。

| 场景 | 构造方式与检查重点 |
|---|---|
| 路径与权限 | 对同一临时目录分别使用长名和 NTFS 实际分配的 8.3 短名，覆盖中文、空格和目录联接。核对可信根目录识别、根内请求、敏感目录和同级路径的授权结果。创建私有目录时显式指定当前用户为所有者，再从句柄核验所有者的安全标识符（SID）。 |
| 外部客户端 | 在未安装 Tailscale、Codex 的环境也能测试设备发现与写锁。注入候选设备列表，指定测试适配器对应的可执行文件，保留真实监听、HTTP、持久化与跨重启互斥检查。 |
| [安装器与启动器互斥](../../internal/launch/mutex_windows_test.go) | Windows PowerShell 与 PowerShell 7 各解析真实安装脚本、编译一次辅助代码。通过标准输入逐项传递独立临时目录。每项等到持锁信号再验证冲突，收到释放信号后验证可重新取得锁。各阶段独立限时，保留宿主总时限和启动器实际锁等待策略。失败时报告最后等待的事件、耗时和宿主退出信息。 |
| [后台命令](../../internal/workspace/exec_background_windows_test.go)与[进程树](../../internal/platform/sandbox/sandbox_windows_test.go) | 在现有沙箱宿主直接执行脚本，先等进程退出，再单独限时检查日志终态和输出，避免轮询接口代为收尾。验证整树终止时，另起真实子进程，等待就绪后再取消。 |
| [提权脚本](../../internal/workspace/exec_escalation_verify_windows_test.go) | 在沙箱宿主直接调用审核过的脚本，验证前台和立即转后台时的持锁与释放。返回会话 ID 时从原会话起始偏移读取输出并核对退出码。[独立用例](../../internal/workspace/exec/verify_windows_test.go)用 `-File` 和 `-Command` 分别验证脚本摘要、持锁拒写和释放后可写。 |

按 [Windows CI 复测步骤](../development/features/windows-ci-portability/plan.md#验收)，在同一 PowerShell 进程中将 `TEMP`、`TMP`、`GOTMPDIR` 一起设为同一目录的长名或短名，分别运行 `go test -count=1 ./...`。Go 1.27 的 `t.TempDir()` 优先使用 `GOTMPDIR`。卷上没有实际短名时，标明该场景未验证，另选支持的 NTFS 卷复测。

按 [Windows 路径测试规范](../development/code-style.md#windows-路径测试)区分文件身份、规范路径与原始输入。[文件对话框](../../internal/platform/filedialog/dialog_windows_test.go)逐项核对选择对象及顺序。[脚本选择 API](../../internal/app/commands_picker_test.go)、[桌面管理窗口](../../internal/app/management_windows_test.go)和[宿主引用](../../internal/managementhost/selection_test.go)使用独立解析的期望路径，取消或拒绝时仍检查空路径。[拖放检查](../../internal/managementhost/files_windows_test.go)沿用管理控制器的 `privatedirs.SelectionRoots`，同时验证保护根与拖入项使用不同长短名时的拒绝行为。

[只读 Worker 的 Git 信任测试](../../internal/workers/readonly_git_test.go)沿用 [Worker 创建时的工作区校验](../../internal/harnesses/service_admit.go)，用 `ValidateWorkspacePath` 返回的规范路径构造仓库和子目录。单独验证 `literalGitDir` 拒绝带 `~` 的原始路径，避免把临时目录的短名直接当作 Git 信任配置。

## 附件与桌面测试

[聊天文件附件](../development/features/chat-file-attachments/plan.md)用可重复生成的分块字节验证发送方、接收方和下载结果的长度与摘要。通过配对回环实例模拟响应丢失与撤权。原生网关连接隔离的本机模型夹具，分别核对文件元数据、图片像素和用户正文，验证历史恢复不泄漏传输标记。用本机模型夹具通过多角色网关按 ID 提取合成 ZIP，再经受限命令解压，逐字节核对压缩包和解出内容，改写副本后从会话读回原件。另以无头浏览器验证文件控件及取消后的草稿。

[本地录屏](../development/features/screen-recording/plan.md)以合成源验证写盘、两种格式及时间轴，以隔离的输入宿主测试协议、交互与回收。直发验证分为预览及聊天选择器、原生跨窗口协议、临时节点配对传输和接收端原件核验。实机采集独立批量执行，记录并发负载，人工验收另列。

[录屏实验](../development/features/screen-recording/plan.md)将合成样片检查和显式桌面测试分开。前者可解码核对画面、音轨和时间戳。后者集中运行，实际屏幕内容和声音不写文件，只保留计数、计时及负载。测试不中断其他程序，不向前台发送输入。负载变化、静止画面和采集后端限制分别评估。

[离线复核](../../tests/recording/verify.mjs)检查完整测试矩阵、硬件编码器、封装帧数、时间戳和控制栏下方的解码像素。动态色块驱动桌面刷新，用采集时间戳判断新帧，单列画面复用和迟交，不以文件标称帧率替代实测。设备收包和合成音画标记分别验收，真实双路混音需另做同步检查。

[截图测试](../development/features/screen-capture/validation.md)用确定性图案核对共享缓冲区和 BMP 回退的像素与裁剪，用真实窗口检查隐藏、焦点和多屏，用受控连接延迟检查附件归属和恢复。合成 4K 用例单独测量编辑器响应和空闲内存，真实按键到可框选耗时及光标形态由桌面验收复核。常规自动化套件使用合成源，不采集开发者桌面或覆盖真实剪贴板。

## 三入口等价验证

同一业务案例分别经过 UI 的 HTTP/IPC、实际 CLI 进程和 MCP 工具调用，比较归一化持久结果、副作用计数、权限拒绝与恢复状态；不只比较 schema 或直接调用服务方法。守卫检查公共操作定义、CLI/MCP 和[覆盖清单](../automation/coverage.md)，接入统一构建/验证入口。计划与故障注入窗口见[自动化验证说明](../development/features/agent-automation/validation.md)；已接入的测试和仍需真实设备验证的项目分别列明，不能用隔离测试替代产品验收。

## 托管本地命令测试层

[托管命令计划](../development/features/managed-local-commands/plan.md)的 MC-01—25 定义验收矩阵。状态与存储层用可控时钟/进程替身确定性覆盖完成、中断、超时、节点退出、日志故障、迟到请求与恢复；只把进程树退出且收尾完成视为可再次启动。

Windows 层使用隔离的真实 bat/cmd/ps1 和受控子进程验证普通用户权限、创建时 Job 绑定、双流大输出、无换行/中文编码、强制清理、退出码与日志尾部。真实睡眠/休眠、普通/管理员节点和进程终止确认单独记录；替身不能代替这些边界。

UI 层分别覆盖注册/列表操作与独立日志窗口：类型/超时、停止不误触启动、窗口去重、分块补读、大小/DPI、主题/语言、宿主重建和资源归还。安装回归证明在线停止托管脚本、数据保留与新宿主完整性校验；非托管退出后继续运行必须回归。本功能不调用模型，不把本机通过记为原有双机或真实模型验收通过。

平台边界从首个实现检查：核心/协议无 Windows 或具体 WebView 依赖，注入不同路径等价规则、信号退出/未知证据、含睡眠时钟和文件操作失败的替身，同一页面通过替身 bridge 验证。能力缺失明确拒绝/降级，不伪造成功。macOS/Linux 构建与 unsupported 入口只证明代码隔离；未来原生实现须运行相同核心契约并补进程监督、宿主死亡、桌面、睡眠及安装实测。

## 持续聊天测试层

[本机持续聊天验证](../development/features/local-node-chat/validation.md)定义 G1—G5 可行性门槛和 LC01—20 验收矩阵。会话目录/故障测试、原生 Gateway 本地模型夹具、真实 WebView2 工作流与生产宿主恢复分层验证；真实 DeepSeek、实体 IME、安装升级和完整成本验收另列，不能用夹具替代。

契约层以 fixture 验证请求身份、快照/增量衔接、目标与 runtime 隔离、错误和有界传输；服务层覆盖目录与原生持久化之间的失败窗口、重复请求、停止竞争及独立准入。锁定 OpenClaw 实测负责原生收据、重启历史、最终工具面、无模型凭据只读及进程生命周期；真实 DeepSeek 验证多轮上下文和流式回复。桌面层使用真实 Windows/WebView2/IME 验证焦点、固定显示、分页、Markdown 与隐藏成本。

回归沿快捷输入桥、设置、设备管理、托盘退出与安装升级检查；保留现有 UI 预算和未通过项，新增 Gateway 资源单列。未来 harness/远程传输的 fixture 只验证抽象契约，平台支持必须有对应真实环境证据。

[提示词与交互验证](../development/features/chat-prompt-interaction/validation.md)补充通用计划、原生插件实际输入证据、非阻断降级和有界本地发送快照。原生模式测试通过本地模型端点检查最终工具列表与可见正文；真实模型检查实际提示词应用状态。按键测试与实体输入法验收分层，历史截断只对可见正文下结论。

## 已有测试框架

状态：已有可执行 Go/Node 单元测试、架构依赖边界守卫、GitHub Actions CI 门禁、发布前动态全量单测与本机真实模型验证；完整协议故障注入框架仍是后续设计。

## 分层与运行条件

| 层级 | 环境与工具 | 内容 | 时机 |
|---|---|---|---|
| 状态与存储 | Go testing，单机无 key | 状态迁移、事务、幂等、交互、迁移、期限 | 相关修改 |
| 单机多节点 | Windows 独立 A/B/C 进程 | HTTP、SQLite、SSE、断线、重试、崩溃 | 日常回归 |
| 跨 OS | Windows + WSL2 / Linux | 路径、权限、网络、进程、部署 | 平台代码变化 |
| Adapter 契约 | 协议 fixture + 真实 OpenClaw | 消息、工具、问答、审批、取消、恢复限制 | adapter / 依赖变化 |
| Web | Playwright | 设备列表、节点组审批、设置、重连 | 相关 UI 变化 |
| 真实产品 | 两 Windows + DeepSeek | [安装、聊天、离线与权限验收](acceptance.md) | 功能验收 / 发布前 |
| 安装 | 干净 VM 或独立测试环境 | 新安装、已有依赖、中断重试、升级边界 | 发布前 |

基础命令为 `go test -count=1 ./...` 和 `go vet ./...`（自动包含 [internal/archcheck/boundaries_test.go](../../internal/archcheck/boundaries_test.go) 生产依赖边界守卫，校验 `internal/operations`、`internal/model`、`internal/i18n` 零内部包依赖及 `internal/platform/textcodec` 仅依赖 `internal/i18n` 与 `internal/platform/textcodec/encodingdata`）；发布前门禁 [scripts/release.ps1](../../scripts/release.ps1) 执行无缓存 Go 单测并动态发现 `tests/*.test.mjs` 全部前端测试；完整依赖门槛由 `scripts/verify-dependencies.ps1` 编排，依赖锁定见 `packaging/dependencies.json`。功能验证方法见[多节点网络](../development/features/agent-node-network/plan.md)与[单机实例](../development/features/local-node-instances/plan.md)。

## Test controller

控制器创建临时根目录，为节点分配独立身份、配置、数据库、聊天工作区、运行时 home 和动态端口。提供启动、停止、等待检查点、断链和证据收集。

清理只针对本次创建的根目录和进程；保留失败证据。不能复用真实个人 OpenClaw home 或用户目录。单机节点隔离是逻辑隔离，需要验证 OS 权限边界时使用 VM / WSL，并明确宿主挂载权限。

## FakeExecutor 与 fixture

[节点集成测试](../../internal/app/integration_test.go)使用独立的运行时夹具和本机模型检查替身，真实走 HTTP/TLS、申请、审批与移出。开发脚本提供独立进程，按[单机多节点计划](../development/features/local-node-instances/plan.md)检查进程和数据隔离。

单元测试可使用内存 fake，故障测试使用真实进程和 SQLite。OpenClaw 协议 fixture 应来自已验证版本的脱敏交互，并与真实 adapter 契约测试交叉验证，防止实现与模拟器共同漂移。

真实模型行为有变化时，产品测试断言文件字节、工具调用和状态等可观察结果，不断言模型必须逐字输出固定句子。记录模型与配置。

## 故障注入

协议代理按检查点故意丢弃持久接收后的响应、延迟请求、切断 SSE 或阻断单向链路。它作用于应用消息边界，不依赖 TCP 随机丢包碰运气。

进程故障分别注入 A 服务、B 服务、B runtime、工具子进程；明确是正常退出、强制结束还是整机重启。不可混称“断线”。

磁盘写失败、事务失败、日志过量、慢客户端、取消与完成竞争、审批失效都需覆盖。详见 [矩阵](matrix.md)。

### 暂停与恢复后的超时边界

用可控时钟验证排队、交互期限、退避和时间偏差。[多轮审批](../../internal/workers/interactions_test.go)和[并发问答](../../internal/workers/interaction_safety_test.go)先确认计时开始且请求可见。在等待审批或仅回答了两个问题中的一个时，推进时钟越过无进展和总执行时限，调用实际的 `turnTimeout` 并检查轮次仍在等待。

最后一个请求解决后，核对最终答案和决策。用已完成轮次的计时状态验证恢复后的边界，避免后台计时器干扰。无进展时限前一纳秒仍可执行，恰到时限返回 `stall_timeout`，两种时限都达到时优先返回 `wall_clock_timeout`。

### 撤销与派发的先后顺序

[撤销测试](../../internal/conversation/peer_revoke_test.go)让队列停在准备阶段。撤销授权返回后，先保持阻塞，立即按原操作 ID 查询并重复入队。两条路径都要返回同一轮次的拒绝结果。放行后模拟终态写入失败，恢复后检查只补写元数据，向运行时提交的次数仍为零。若派发已开始，则核对取消请求指向原轮次。对直连和[同机转交](../../internal/app/local_delegation_test.go)分别验证授权归属，检查其他配对不受影响。

### 批量审批的性能与安全

[并发审批测试](../../internal/app/automation_workers_wait_any_test.go)保留原始命令规模，等三条请求全部可见后，分别检查单条响应保留完整命令、多条响应保留必要审批信息，且都在响应大小上限内。受保护目录的解析结果只在同一次评估中复用，仍需逐个校验目标。[受保护目录测试](../../internal/workers/policy_worktree_test.go)将普通路径放在最后一个参数，再用目录联接将凭据目录指向该路径。保持命令不变，重新评估时必须识别出新的敏感目标。

## 可用性与发布门槛

测试用例声明 requires：OS / 架构、runtime、网络、凭据、真机数、是否消耗模型额度。controller 预检查后运行；缺少条件记录 skipped 或 blocked 及原因。

passed / failed / skipped / blocked 为执行状态；计划未执行的用例用 not_run，避免将未开始误报为跳过。

日常回归不强制所有设备在线。发布配置列明必测用例和平台：必测不可用则阻止发布，不能把 skipped 算成功。真实模型测试显式选择并设置预算，普通测试不调用计费 API。

## 证据与检查

执行记录包含 commit、OS/架构、工具版本、模型、用例、实际命令、结果与失败/跳过原因。长期文档按 [验证说明模板](../development/templates/validation.md) 描述前提、测试入口和预期行为。

异步失败应报告所处阶段、已用时间、等待上限、预期条件、最后观测值和错误码。按故障类型补足定位信息。进程测试可参考[沙箱诊断](../../internal/platform/sandbox/sandbox_windows.go)分别记录根进程退出状态、Job 活跃进程数和输出管道是否读完。网络测试区分建立连接、提交与等待回执，数据库测试区分等锁、写入与提交。只记录排查所需的脱敏字段，避免输出命令正文、环境变量、管道内容或凭据。

调整测试分组或并发度时，在同一提交和相同平台上比较完整清单与各组实际运行的名称。分组并集应覆盖全部目标，各组间无意外重复。再对照子测试、跳过原因、断言、输入规模和真实依赖，防止名称一致却漏测行为。Go 的 `run` 事件只证明用例开始执行，结果仍按 `pass`、`fail`、`skip` 和命令退出状态核对。失败时遵循 [CI 失败排查](../development/workflow.md#ci-失败排查)。

原始执行数据保存在忽略目录，发布所需证据随对应版本发布物归档。功能文档不得包含本机路径、临时流水或仅本机可见的证据链接。

[日常 CI](../../.github/workflows/ci.yml) 的 Windows 作业共同覆盖 `go test -count=1 ./...`。`windows-default` 先单独运行 `internal/launch`，避免 PowerShell 编译安装辅助代码时与其他包争用资源。随后用 `go list ./...` 发现其余包，除单独执行的启动器与应用包外全部运行，包含架构依赖边界守卫。前端全量检查、Go vet、真实 CLI/MCP stdio、Linux 交叉编译和 Windows 原生构建见[开发治理设计](../development/design.md)。

`windows-app` 的两组作业独立检出相同提交。[测试脚本](../../scripts/test-ci-go.ps1) 用 Go 列出应用包的顶层测试、示例和模糊测试种子入口，按清单顺序交替分配。每组使用完整名称匹配，保留全部子测试和每次 Go 测试默认的十分钟上限。按运行事件核对实际执行的顶层名称，缺失、重复、多跑或空组均失败，日志保留逐项耗时。双机、真实模型、桌面验收和文档审查独立进行。

当前多节点集成测试在一个测试进程内运行独立 App/SQLite/HTTP/TLS 实例，A 退出测试关闭完整 App。Windows 进程树测试另外启动真实父子进程。Worker 等模块已使用可控时钟，完整的多节点协议故障代理、跨进程时钟控制和整机崩溃测试仍需单独验证。

## 契约与升级门槛

增加提供者中立契约：异名 fixture 的受保护路径与目录别名拒绝、逐一包目标分派及失败传播、通用依赖集合/未知安装技术拒绝、旧配置迁移与 JSON 快照隔离、CLI 无效选择在持久化前拒绝、设置接口拒绝已退役的文件任务目录字段。真实模型仍使用生产唯一实现；旧候选升级必须保留身份、凭据字节和工作数据，未支持提供者不计为已验证。

模型契约覆盖当前模型列表、未知 provider、跨 provider 模型与未支持 endpoint。配置契约覆盖 flat model 迁移、原位 DPAPI 保留、凭据引用路径拒绝、不同引用隔离；设置 API 测试保证拒绝发生在凭据写入前、设置修改使就绪失效且不返回密钥。

runtime 契约用真实子进程 fixture 验证 JSON 成功/失败/无效输出、凭据脱敏、运行中取消、stdin 阻塞取消；工具模式同时在 Go 配置和 JS 注册测试中检查。检查诊断插件仅在本机 probe 模式注册，旧执行和路由模式均不再可用。原生 resume/审批/事件能力声明为 false，Fake 不参与真实模型通过判定。

统一入口 `scripts/verify-dependencies.ps1`；真实层 `verify-live.ps1` 核对运行版本，使用本机 API 调用一次无副作用模型诊断。跨节点聊天另按[人工验收](acceptance.md)验证。安装层 `test-install.ps1` 使用合成凭据检查旧候选到新候选的数据保留，绝不复制用户模型 key。

报告绑定源码、依赖清单、lock 摘要；未运行条件标 skipped，全部必要工程层通过才允许 upgrade_ready=true。这是本机候选工程状态，双 Windows/NAT、用户验收和发布仍单独记录。

## 审计回归

Web 维护性回归分为可注入客户端与生命周期、模拟 DOM 操作序列、真实嵌入资源和真实宿主四层。连接资源用可控事件源与时钟验证，页面操作测试确认不再读取旧任务或发件箱。资源测试从 HTML 沿静态 import 检查完整闭包，主 Web 验证 GET/HEAD/MIME/nosniff，浮层验证原生 GET 白名单与禁网。独立 fixture 使用真实 App/SQLite/TLS 和 FakeExecutor，单独 opt-in，不调用模型、不读现有节点数据；[可执行方法与浏览器步骤](../development/features/web-ui-maintainability/validation.md)明确各层证据和未验证平台边界。

安装入口专项回归见 [路径解析说明](../development/features/installer-path-resolution/plan.md)：PS5.1 内先 Set-Location，再人为设置不同的进程 CurrentDirectory，使用真实 ZIP 验证相对包/清单/程序/数据路径。绝对路径测试不能覆盖此交互式安装行为。test-install-paths.ps1 负责该场景，已接入 test-install.ps1，随完整安装/升级门槛运行。

- 在临时 SQLite 中构造旧任务、未发队列、配对、混合自动化回执及其他业务数据，验证[迁移](../../internal/store/store_test.go)只清理目标数据。触发器制造失败时应回滚，成功升级后重开保留新成员关系。另用[组存储测试](../../internal/store/group_test.go)检查 v8 清理范围及事务回滚，用[三节点测试](../../internal/app/group_test.go)检查离线重加与旧附件隔离。
- [节点测试](../../internal/app/integration_test.go)确认本机与对端旧接口无法再派单，[平台工具测试](../../internal/app/chat_platform_nodes_test.go)确认节点分页仍可用、已撤销节点不可见，旧工具请求直接拒绝。
- 配置通过保存、重新打开、发现、验证失效检查，覆盖显式自定义路径、显式完整其他包、旧自定义路径、旧完整包与新自动包迁移。执行选项/模型变化、缺少旧验证摘要必须重新 probe，不相关 runtime 选项不影响当前验证。
- Windows PS5.1 新装、重复与上一兼容版本升级分别执行。付费模型、两机/NAT 与平台实测按实际执行状态记录。

## 双机交互回归

快捷输入覆盖本地配置事务故障、注册冲突、录制租约、草稿版本与字节边界、认证 API、静态模块入包、真实 WebView2 与隔离供应商安装边界。桌面测试须显式启用；普通回归不将桌面 skipped 计为通过。入口和成本预算见[快捷输入验证](../development/features/global-hotkey-quick-input/validation.md)。

Go 用独立 HTTP/TLS 双实例覆盖节点改名、身份、固定证书、双向确认、撤销与连接失败。开发日常使用回环实例，物理双机另行验收 Tailscale 发现、权限和断线恢复。

## 国际化契约与守卫回归

国际化回归分为静态守卫层、语言状态与故障隔离层、无损局部刷新层及升级兼容层：
- **静态守卫层**：`scripts/sync-i18n.mjs --check`、`tests/i18n-guard.test.mjs` 与 `internal/i18n/guard*_test.go`（[guard_catalog_test.go](../../internal/i18n/guard_catalog_test.go)、[guard_go_ast_test.go](../../internal/i18n/guard_go_ast_test.go)、[guard_test.go](../../internal/i18n/guard_test.go)）基于 `internal/i18n/guard-rules.json` 校验注册表与词表对称性、`disallow_cjk` 语种脚本约束、全栈双向键引用、HTML 静态绑定及受检源码 UI 字面量，并模拟第三语言扩展（含汉字语种）免改代码通过验证。
- **语言状态与故障隔离层**：覆盖系统优先/浏览器次选/`en-US` 回退、未登录 `sessionStorage` 隔离、`POST /api/desktop/locale` 在无交互桌面/宿主失败/热键冲突/录制租约下的独立提交、跨页面并发 `formBaseline` 保护、写盘后响应丢失对账，以及延迟旧请求在服务端被 `expected_revision` 以 `409` 拦截的确定性时序。
- **无损局部刷新与升级兼容层**：验证设备管理、本地命令编辑、热键录制、IME 组合、多行草稿、历史分页、流式回复与默认设备名未编辑保存期间切换语言不丢失状态且不重跑数学公式排版；验证保留桌面配置与现有节点身份。首次升级清除旧文件任务、队列与配对，旧版提交和回答均被拒绝。

## 本机工具测试层

[`TestOrderedToolPairMatrix`](../../internal/workspace/concurrency_matrix_windows_test.go) 遍历 `AssistantToolNames()` 返回的全部工具，对每个有序配对分别检查同范围和互不相交范围的资源冲突。[批次测试](../../internal/workspace/batch_registration_windows_test.go)另行检查重复登记的票号与预算、整批撤销、部分拒绝后的真实文件读取和轮次释放。实际 I/O 轨迹、确定性交错、固定种子重放与故意错误变异见[工作区并发验证](../development/features/workspace-tool-concurrency/validation.md)。

[文件工具验证](../development/features/local-runtime-tools/validation.md)按真实 Windows 文件系统、锁定 Gateway、本地模型夹具、公共注册与 UI 分层。独立测试子进程制造外部写入竞争，文件前像与实际字节直接核对，junction 和硬链接使用真实文件系统。

| 联网验证层 | 覆盖范围 |
|---|---|
| [Go 网络与代理](../../internal/workspace/web/http_test.go) | 全量 DNS 答案、混合地址、映射 IPv6、精确 IP 拨号与 Host/SNI、逐跳重定向、Fake-IP、静态代理与绕过规则、SearXNG 直连、MIME、转码及解压上限 |
| [Go 搜索源](../../internal/workspace/web/search_test.go) | 五个 provider 离线夹具、Bing HTML/RSS、域名复核、参数与日期映射、空结果和脱敏错误 |
| [Windows 调度与恢复](../../internal/workspace/web_service_windows_test.go) | 封存身份、单次准入、Web 子限额、传输池、取消排空、孤儿终态、日志故障、缓存隔离与搜索热切换 |
| [生产配置 SDK 预检](../../internal/executor/workspace_sdk_preflight_test.go) | 由实际配置生成代码导出视觉模型启用、纯文本模型启用、总开关关闭三种配置。验证核心同名工具缺失、插件归属、15 项与空集合，以及 SDK 信封与 UTF-8 字节预算。必须提供锁定运行时，否则用例跳过 |
| [锁定 Gateway 集成](../../internal/executor/conversation_workspace_web_integration_test.go) | `ASTERHAND_CHAT_RUNTIME=1` 下使用本机模型和 SearXNG 夹具。模型实际收到恰好 15 项工具，搜索到达 Go 客户端，抓取由 Go 拦截回环地址 |
| [人工 API 与 CLI/MCP](../../internal/app/workspace_web_search_windows_test.go)、[前端](../../tests/chat-web-tools.test.mjs) | 认证、Origin、CSRF、修订冲突、DPAPI 替换失败回滚、只读状态投影、参数别名、批次摘要、设置交互、摘要脱敏与双语折叠文案 |

复现命令与运行时准备见[联网工具计划](../development/features/chat-web-tools/plan.md#工程验证)。离线夹具覆盖契约，用户验收另检查真实 DeepSeek、公网服务与本机界面。

### 本机路径只读访问

- [Windows 文件句柄与调度测试](../../internal/workspace/host_read_windows_test.go)通过 `TestHost*` 覆盖两种执行模式、工作区与外部混合路径、`~/`、`../`、普通硬链接与 8.3 短名。使用真实目录 junction 验证工作区回指、凭据保护以及目标变更后的最终句柄复核。文件符号链接子用例需本机允许创建符号链接。云占位跳过规则使用属性夹具验证。
- 同组测试核对目录上限、共享冲突过滤、循环链接、分页游标与零进展超时，并验证外部只读与工作区写入并行、与前台 `exec_command` 互斥。指向工作区的绝对路径仍与工作区写操作按目标互斥，写入、记忆与公共文件操作继续使用工作区范围。
- [锁定 Gateway 集成](../../internal/executor/conversation_workspace_media_integration_test.go)的 `TestNativeWorkspaceMediaTools` 在视觉和纯文本配置下使用本机模型夹具，检查五项工具读取外部文件与目录，涵盖 `file_path`、`~/`、`.doccodex` 文件、PDF、PNG，以及受保护节点目录和外部写入被拒。[离线文件桥测试](../../tests/workspace-plugin.test.mjs)和[媒体工具测试](../../tests/chat-media-tools.test.mjs)检查单目标桥、路径归一化和外部文件名摘要。

复现和本机人工验收见[本机只读访问计划](../development/features/host-readonly-access/plan.md#验证与维护)。

### 工作区 PDF 与图片工具

| 验证层 | 目的与边界 |
|---|---|
| [Windows 媒体读取与运行期调度](../../internal/workspace/media_read_windows_test.go) | 执行真实 `Acquire → media/read` 或 `media/read_pdf → End` 调用路径。验证多图第二路径写冲突、PDF 与图片并行、媒体和 PDF 满槽时仍可准入 `read_file` 与 `web_search`，以及前台脚本独占和转后台后的放行。校验工作区路径和调用身份、junction/ADS 拒绝、魔数、读前原子预留、重复读取、文件增长探测与错误归还预算。PDF 调度夹具隔离解析实现 |
| [Windows PDF Job Object](../../internal/workspace/media_pdf_windows_test.go) | 用锁定 Node 子进程实测 512 MiB 内存上限、1 个活动进程、最小环境、超时和管道预算。用 4 MiB 输入覆盖 Worker 提前退出及 stdout 超过 16 MiB 上限，核对进程退出与下一轮 PDF 槽位可用。覆盖启动失败仍返回非零进程句柄、取消后等待 `WAIT_OBJECT_0` 才释放媒体/PDF 槽、重复 `End`、落盘失败与重启后只读记录不锁定工作区 |
| [生产配置 SDK 预检](../../internal/executor/workspace_sdk_preflight_test.go) | 用锁定版 SDK 检查视觉模型、纯文本模型、工具关闭三组配置。确认视觉标志、媒体工具 schema、15 项有效工具及插件归属，排除 `pdf`、`view_image` 等核心工具，关闭时集合为空 |
| [锁定 Gateway 媒体集成](../../internal/executor/conversation_workspace_media_integration_test.go) | 真实 Gateway、Windows Go 桥和 clawpdf 处理本地夹具。覆盖 `read_file` 文本及小图兼容、PDF 文本/扫描页/加密错误、五种位图、`maxSide`、像素限制、视觉块透传、纯文本降级以及通过生产 `ConversationRuntime.Cancel` 停止运行中的 PDF 并排空。对隔离运行时的已落盘 `toolResult` 检查一张原始图像大于 1 MiB，再跨页读取 `chat.history`，核对游标推进、消息顺序、工具状态和无重复漏项，重启后重读比较并核验历史读取未调用模型 |
| [Node 媒体工具](../../tests/chat-media-tools.test.mjs)、[PDF Worker](../../tests/chat-pdf-worker.test.mjs) | 离线验证页码惰性展开、多路径去重、独立编码槽在连续取消后达到 `media_encoder_busy` 并随底层结算恢复、迟到拒绝的处理、PDF 总期限与模式、损坏图片与预算截断的区分、UTF-8 摘要预算与双语状态。Worker 夹具验证向上取整的像素上限、降档重试、累计 PNG 预算、纯文本降级、密码错误、PDFium 分配失败与释放顺序 |

前置条件与执行命令见[媒体工具验证入口](../development/features/chat-media-tools/plan.md#验证与维护)。Gateway 测试使用本地模型夹具验证传输与持久历史。本机人工验收另使用真实模型和快捷聊天窗口。Linux、macOS 的工作区检查为交叉编译。
