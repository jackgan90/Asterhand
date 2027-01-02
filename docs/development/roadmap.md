# 开发路线图

[桌面协作面板新增 Claude Code CLI 协作者](features/desktop-panel-claude-code/plan.md)（已完成实现、工程验证、三轮独立代码审查收敛与 Windows 本机 Codex Desktop / Antigravity App 实机用户验收）沿用双侧能力交集将受支持目标 CLI 由 2 家扩展至 3 家（Codex Desktop 与 Antigravity App 同步支持 AGY、Codex CLI 与 Claude Code CLI，形成 2×3 矩阵，Codex Desktop 原生表单审批覆盖三者，Antigravity 保持浮窗/Web；Claude Desktop 暂不作为面板宿主），补齐 Claude Code `stream_event` 可见流预览、多文本块唯一 `ItemID`、工具前阶段说明隔离与终答去重、审批详情归一化、含插话轮次保守常驻回收、候选终答横向滚动交接保活、工具边界插话提示及 LobeHub Claude 图标。

[桌面协作面板增量实时预览同步](features/desktop-panel-incremental-preview/plan.md)（已完成实现、工程验证与独立代码审查收敛，待宿主实机用户验收）将桌面协作侧栏运行中实时预览由 `16 KiB` 全量重传升级为三方能力协商（节点 + MCP + 页面）驱动的 `2 MiB` 有界缓冲与段代次 UTF-8 游标增量同步，支持折叠态零字节跳过、旁白优先的 `64 KiB` 整包无损预算裁剪、前端批次合并渲染的有界前向追赶，以及长预览向分页正式答案重绘保活的横向滚动位置移交。

[编程协作者动作生命周期原地更新与双端统一展示](features/worker-action-lifecycle-display/plan.md)（已完成并验收）对齐 Codex、Antigravity（AGY）、DeepSeek Harness（DSH）与 Claude Code 四家协作者及公共人工审批/提问的结构化动作生命周期字段（含 Codex `autoApprovalReview` `reviewId` 合并与精确 `guardianWarning` 去重、ACP 退出码与安全脱敏、Claude `tool_result` 完成态），在 `web/sharedweb/workers-action-log.mjs` 沉淀双端共享的按 `firstSeq` 定位原地动作归并模型，将桌面协作侧栏升级为去重后的「动作 / Actions」折叠摘要（运行中前置透出当前动作）并同步桌面管理中心/Web 界面的原地 DOM 复用、四家统一状态标签与红/绿/黄状态着色。

[桌面管理中心与统一窗口体系](features/desktop-management-center/plan.md)（**已完成 M1–M5 实现、工程验证、联合审查收敛与 Windows 本机用户验收**）将原浏览器 Web 管理页重构为独立非提权桌面管理窗口（`AsterhandManagementHost.exe` + `management-host.json`、类型化 `managementipc`、`internal/activation` 单实例激活、零构建原生 ESM 微内核与左侧 Navigation Rail 平级工作台），同步统一独立日志窗口星核/霜蓝主题标题栏、保留显式 `--browser` 兼容并预留 6 项 macOS 跨平台契约与未来「节点间文件传输」一级入口槽位；决策见 [Web ADR-003](../web/adr/003-desktop-management-center.md) 与 [安装 ADR-017](../installation/adr/017-management-host-process-and-activation.md)。

[Codex 协作者速度档位](features/codex-worker-service-tiers/plan.md)在能力画像中声明 `service_tiers`，统一模型目录的可下发速度档位，支持创建期默认与单轮临时覆盖。

[Codex 侧栏显示模式](features/codex-panel-fullscreen/plan.md)统一资源和页面的显示声明，仅提供 `fullscreen`。

[桌面协作侧栏流式 Markdown](features/desktop-panel-streaming-markdown/plan.md)让 Codex Desktop 和 Antigravity App 在生成期间显示表格、代码与段落格式，保留自适应逐字显示。两端宿主的实际使用体验待本机验收。

[桌面 Harness 原生协作](features/desktop-harness-collaboration/plan.md)首期 [Codex Desktop → Antigravity CLI](features/codex-desktop-antigravity/plan.md) 与二期 [Antigravity App → Codex CLI](features/antigravity-desktop-codex/plan.md) 均已通过 Windows 桌面主流程验收，由现有受管 MCP 提供线程/侧栏面板、宿主主题色板融合与人工审批入口（支持运行期免重启热开启与停用清屏）；[能力交集解耦](features/desktop-panel-capability-matrix/plan.md)将面板展示与审批收口为双侧能力交集模型，移除宿主×目标白名单使 Codex Desktop 与 Antigravity App 各自自由支持 AGY 与 Codex CLI（Codex Desktop 支持原生表单审批两类协作者，已完成工程验证与本机宿主用户验收）；[桌面协作面板前端交互体验优化](features/desktop-panel-ux-polish/plan.md)补充工具调用默认折叠展开、处理中 1→2→3 点循环动效、多 Worker 指针切换无残留外框与自适应流式吐字体验（已完成工程验证及 Windows 本机 Antigravity App 实机用户验收）。发起方 CLI 维持现状，后续分阶段扩展其余桌面应用和目标 CLI。

[Codex 侧栏热更新](features/codex-panel-bridge-reload/plan.md)通过 MCP Apps 桥在每次启动时读取最新业务内容。兼容引导生效后，Fast 保存修改并重开一次即可验证，Antigravity 保留直接加载。

[安装版本保留](features/installed-version-retention/plan.md)统一正式与本地安装成功后的旧版本清理，保护进程仍在使用的文件。

[本地安装的桌面作业识别](features/local-install-desktop-job/plan.md)区分双击入口的共享 Job 与 Codex 等宿主的受管 Job，保留脱离启动与版本核验。

[Windows CI 的路径兼容与测试隔离](features/windows-ci-portability/plan.md)覆盖 NTFS 长短名、目录所有者和无外部客户端时的回归验证。

[Windows 本地录屏](features/screen-recording/plan.md)的前两阶段覆盖独立录制引擎、取景控制、MP4/GIF 预览和本地保存。预览直发复用[通用文件附件](features/chat-file-attachments/plan.md)，模型视频输入另行评估。

[停止回复与旧会话恢复](features/chat-cancel-recovery/plan.md)按原轮次识别处理前取消，升级后自动释放被旧状态占用的角色，并限制超时停止次数。

[桌面会话查询与草稿预览](features/draft-preview-availability/plan.md)在窗口反复显隐时合并相同的会话列表和未读查询，为本机暂存的草稿大图保留独立读取名额。

[屏幕截图、标注与桌面贴图](features/screen-capture/plan.md)已实现截图到草稿、标注与贴图、查看器二次编辑。[已添加图元移动与大小调整](features/capture-mark-transform/plan.md)为截屏和二次编辑提供矩形、椭圆、箭头与文字的选中、无限平面拖拽移动、8向/端点/四角字号缩放、`Delete`/`Backspace` 删除与完整撤销重做。[窗口预选](features/capture-window-selection/plan.md)支持单击选窗口、拖动选区域。全局和聊天截图均可用右键或 Esc 取消。[连续截图响应优化](features/screen-capture/plan.md#连续截图响应优化)复用窗口、加快底图传递并回收空闲内存。桌面验收覆盖本机与配对聊天、首帧、启动光标及[全屏应用最小化时的焦点处理](../installation/screen-capture.md#全屏应用最小化)。录屏、OCR 和图片翻译不在本期。

[HDR 截图](features/capture-hdr/plan.md)在 Windows 取景时自动将高亮画面映射为 SDR，沿用现有编辑与输出。验收覆盖游戏高光、普通桌面、混合显示器和设备回退。

[退组历史筛选](features/former-membership-history/plan.md)支持按设备分别查看退组前和重新入组后的会话。

[快捷输入与聊天窗口交互](features/input-window-layout/plan.md)涵盖显隐、尺寸、分栏和 Web 入口。窗口呼出与隐藏时避免闪现系统粗边框，打开图片预览时仍可拖动窗口四边和四角调整大小。

[按钮文字选择](features/control-text-selection/plan.md)统一桌面窗口和 Web 管理页的行为，拖动鼠标时不会选中按钮文字。

[聊天启动与历史恢复](features/chat-runtime-admission/plan.md)覆盖正常退出、重启后按角色检查历史可读性和初始化冲突恢复。

[聊天历史内存缓存与切换体验](features/chat-history-cache/plan.md)覆盖快捷输入绘制职责整理、列表与正文即时恢复、缩略图复用和远端断线补读。

[单节点多角色系统](features/multi-role-system/plan.md)（**已完成 M0 原生预检、M1–M4 实现、领域文档同步、工程验证、独立审查收敛与本机用户验收，待双机实机跨节点验收**）：每个节点支持 `default` 与最多 32 个活跃（64 个总计）独立角色，按角色隔离 OpenClaw agent、工作区、记忆、会话槽、文件版本与工具/审批策略，支持无损离线 v1→v2 配置与 SQLite v6→v7 迁移、同节点与跨节点单跳角色委派、Peer 角色目录（当前协议为 v4）、五类工作区桥隔离、宿主↔运行时 `RoleMetadataAdapter` 元数据漂移人工确认同步、Web 设置六页（含独立「角色」页与「模型与服务」页）、CLI/MCP `roles_*` 防提权自动化操作，以及快捷输入全界面 `角色名(节点名)` 展示与 `last_local_role_id` 记忆；决策见 [ADR-AST-022](../assistant/adr/022-single-node-multi-role-architecture.md) 与 [ADR-AST-023](../assistant/adr/023-host-runtime-role-metadata-sync.md)。

当前推进[快捷输入、会话和跨节点人工审批](features/conversation-workspace/plan.md)。按话题导航，执行设备统一处理本机和发起设备上的人工决定。快捷输入和聊天共用一套输入语法。桌面验收覆盖两种视图的命令与助手选择、托盘重开的首帧、托盘和聊天随待审批列表显示或隐藏入口、未读筛选与列表局部更新、快速切换话题、历史读取拥堵时自动恢复和独立的连接状态。

[角色寻址与共享会话](features/role-aware-conversations/plan.md) 分离节点、助手和发言来源，支持接收端查看、审批和明确加入，并已由[单节点多角色系统](features/multi-role-system/plan.md)扩展为完整的多角色支持。

[Tailnet 节点组](features/tailnet-node-groups/plan.md)（**已完成实现、工程验证、三轮独立 Codex 审查收敛与本机三节点用户验收，待双机真实 Tailscale/DERP 实机验收**）：将设备准入升级到 Peer v4，任一成员可审批，按本机授权互通；三节点开发环境覆盖离线同步与快捷输入目录实时刷新，真实跨机和 DERP 由[人工验收](../testing/acceptance.md)覆盖。

[多节点助手网络](features/agent-node-network/plan.md)已接入，待真实模型和跨设备验收。[单机多实例](features/local-node-instances/plan.md)支持逐节点配置编程智能体、重复启用确认和跨进程工作树写入互斥。旧任务退役、设备入组、异步回信、跨节点聊天、助手委派及节点记忆分阶段验证。

[会话标题与编程协作者模块维护](features/conversation-worker-maintainability/plan.md)按会话与 Worker 核心、HTTP 与自动化入口、Web 与快捷输入前端分别整理职责。适配器依次整理进程与交互协议、Claude 会话、DeepSeek 与 Antigravity 共用的 ACP 会话。模型目录按[查询、缓存、并发探测与进程回收](../executors/design.md#模型目录查询与探测)分工。变更后的手写文件达到 800 行时，按[职责评估决策](adr/003-file-size-review.md)检查拆分边界。[P0 核心模块职责拆分与维护性重构](features/p0-module-structure-refactoring/plan.md)进一步按完整职责边界整理快捷输入聊天、Web 角色设置、Worker 策略与交互、Harness 服务、自动化/MCP 测试及单文件 `install.ps1` 阶段结构，[P1 模块职责拆分与测试结构重构](features/p1-module-structure-refactoring/plan.md)继续整理本地构建缓存脚本、沙箱路径与提权守卫、Codex 上下文血缘与解析及对应分域测试，均保持行为完全等价。[Wave 1 架构塑形与安全网重构](features/architecture-refactoring-wave1/plan.md)进一步建立 CI 门禁、`scripts/release.ps1` 动态前端测试发现与 `internal/archcheck` 生产依赖边界守卫，清理 12 个历史空目录，完成 `encodingdata` 归位与 Go 去重、Desktop Toggle 四层收口及前端 `i18n-runtime` / `worker-interaction-model` 单源收敛。[Wave 2 核心依赖反转解耦与泛型收口重构](features/architecture-refactoring-wave2/plan.md)进一步抽离 `internal/hotkey`、`internal/platform/shellopen`、`desktop.InputHost`、`internal/automation/core`、`internal/automation/workerblock` 与泛型 `Optional[T]`，解除 `privatedirs`/`userprocess`/`sandbox` 依赖反转，彻底切断薄入口、`desktop`、`launch`、`automation` 与后端领域包对 UI/Web/WebView2 及重型层的传递依赖，并全面收紧 `internal/archcheck` 生产依赖守卫。[Wave 3 平台原语沉淀与重复治理重构](features/architecture-refactoring-wave3/plan.md)进一步沉淀 `internal/platform/{winfs,winacl,wincom,commandtext}` 四个零内部依赖纯叶子平台包并锁定进 `internal/archcheck`，在所属接口包内就地具名消除裸 COM 槽位与 Win32 魔数，收敛 `quickinput` 对话框/剪贴板/浮窗、`userprocess` Job 排空、`textcodec` UTF-8/BOM 原语与 `privatedirs.HarnessHomes()` 单一权威源，同时保持三套领域命令策略及各调用方文件句柄与原子写盘语义独立。[Wave 4A 协议契约加固、角色领域抽离、声明式自动化注册与核心装配根塑形重构](features/architecture-refactoring-wave4a/plan.md)继续在 Step 1 沉淀 `conversation/wire` 声明式 `ActionMeta` 与跨节点白名单 `PeerRequest`/`PeerResponse`、`conversation.Service` 内部协作者、`store.Bucket*` 与纯 `*sql.Tx` 删除清理、`peer.Manager.VerifyActive` 及共享 `localcommands` 日志解码分页器，并在 Step 2 完成 `internal/automation` 声明式 `Definition`（保留三层独立预算与动态超时）、独立角色领域包 `internal/roles`（纳入 `internal/archcheck` 守卫）与 `internal/app.App` 正交组件及 `shutdownCoordinator` 原子停机锁序重塑。[Wave 4B 工作区子包解耦、OpenClaw 契约收敛与 Worker 适配器结构塑形重构](features/architecture-refactoring-wave4b/plan.md)进一步沉淀零内部依赖叶子包 `internal/roleidentity`（永久解除 `internal/config -> internal/executor` 依赖）与 `RoleMetadataCoordinator` 阶段分解、OpenClaw 同步归一化器共享规则 `normalize-rules.json`、将 `internal/workspace` 拆分为 `contract` 与五个互不耦合子包（`exec`/`web`/`media`/`platformbridge`/`transport`），并在 `internal/workers` 中沉淀四个 `Service.mu` 保护的内部协作者、零 `agy` 引用 `acpDialect` 接口、声明式 `AdapterDescriptor` 及帧级 `ndjsonRPCTransport`，同时全面收紧 `internal/archcheck` 与 i18n 守卫。[Wave 4C 桌面宿主内核解耦、前端领域分包与输入宿主零业务依赖重构](features/architecture-refactoring-wave4c/plan.md)进一步沉淀零内部依赖叶子包 `internal/buildinfo`、`internal/notifications/wire`、`internal/quickinput/assets` 与两阶段按 `Kind` 声明式校验的 `hostipc`（配 v1 黄金向量），抽离 `SurfaceRole` 驱动的通用 Win32 STA/WebView2 内核 `internal/webviewhost`，将桌面前端领域拆分为 `internal/filepicker`、`internal/recording`、`internal/capture`、`internal/logwindow`、`internal/noticehost` 与 `internal/inputhost`，将 `cmd/asterhand-input-host` 彻底焊接至零父级业务包依赖并由 `internal/archcheck` 与 i18n 守卫永久锁定。[Wave 5A 前端状态切片、异步设置原语、列表 DOM 复用与零构建静态类型检查重构](features/architecture-refactoring-wave5a/plan.md)进一步在快捷输入聊天中将运行时状态收敛为 `chat-state.mjs` 六个内聚切片并区分 hide-and-reuse 与 `pagehide` 销毁边界，在 Web 端沉淀共享异步原语 `settings-async.mjs` 与 `workers-panel.mjs` 按 `worker_id` 原位 DOM 复用，同时在不引入前端构建步骤的前提下以锁定版 `typescript@5.9.3`、按领域组织的 `types/*.d.ts` 与 JSDoc 建立 `tsc --noEmit` 全量类型检查并接入 CI。[Wave 5B 纯 Go 本地构建/脱离启动工具链化、薄层引导器与脚本治理重构](features/architecture-refactoring-wave5b/plan.md)进一步将本地构建缓存安全原语、多条目应用缓存 LRU、Go 工具链收据与旧 `out/` 导入、Windows Job Object 探测与 Explorer Shell COM 脱离启动收敛为纯 Go 工具 `cmd/asterhand-dev` + `internal/devtool`（由薄层纯 PowerShell 引导器 `scripts/local-dev-tool.ps1` 负责无循环冷启动编译与内容哈希缓存），彻底清零 `scripts/local-*.ps1` 全部约 750 行内联 C# `Add-Type`，同时在 `scripts/dependency-tools.ps1` 收口单一 `Get-ApplicationVersion` 与 AST 参数默认绑定 `Set-ScriptParameterDefault`、沉淀兼容 PS5.1/7 的 `scripts/test-helpers.ps1` 并收紧 `internal/archcheck` 与 i18n 守卫。[Wave 6 专业纹理解码进程隔离、共享包校验与录制引擎宏边界重构](features/architecture-refactoring-wave6/plan.md)完成全阶段（Wave 1–6）架构塑形收官：抽离仅依赖 `internal/i18n` 的共享助手校验基础包 `internal/platform/bundleverify`，将 DDS/OpenEXR/Radiance RGBE/TGA 专业解码迁出主节点至零内部依赖的 `internal/mediadecoder` 与独立短生命周期子进程 `cmd/asterhand-media-decoder`（`AsterhandMediaDecoder.exe` + `media-decoder.json`，受 Windows 1 GiB 进程内存上限 Job Object、60 秒超时及只读守卫约束，父进程经 stdlib `texture_header.go` 保持并发与大浮点槽调度，2048×2048 EXR 父进程堆分配降低 99.7%），以 `#ifdef ASTERHAND_RECORDING_TEST` / `#ifdef ASTERHAND_CAPTURE_PROBE` 彻底隔离 C++ 录制引擎生产代码与测试/探针分支（保持 `audio.h` 与 Go HDR 不变），并在 `internal/archcheck` 永久禁止专业纹理第三方库与 `internal/mediadecoder` 进入 `cmd/asterhand`、`internal/chatmedia` 及所有非解码器入口。

[编程协作者 Markdown 表格与轻量富文本渲染](features/worker-markdown-tables/plan.md)（**已完成实现、工程验证与本机用户验收**）：将持续聊天的零依赖 GFM 管道表格与安全 Markdown 渲染能力抽离为 `web/` 共享内核（`markdown-markup.mjs`、`markdown-table.mjs`、`markdown-render.mjs`、`markdown.css`），统一接入 Web「编程协作者」的任务说明、结果正文与中断前部分输出，保持原有框高（`160px` / `340px`）与工作树快照纯文本不变，支持关闭 `$` 公式误解析、适配 32 KiB 分页续读与 64 KiB 顶栏表格/代码复制。

[聊天 Markdown 表格渲染](features/chat-markdown-tables/plan.md)（**已完成实现、工程验证与本机用户验收**）：快捷输入持续聊天新增独立零依赖 `chat-table.mjs`，在保持无 `innerHTML` 安全边界与代码/公式词法保护的前提下渲染 GFM 管道表格，支持左/中/右对齐、单元格内白名单 `<br>` 换行与行内代码/公式、流式半截数据行稳定过渡、与代码块一致的顶栏与「复制表格」按钮、680 DIP 窄窗口最小列宽与局部横向滚动（不限高）、表级/消息级有界回退（富文本标记阈值调整为 `1024`）以及星核/霜蓝双主题与高对比度适配。

[聊天工具调用折叠与进行中进度提示](features/chat-collapsible-tool-groups/plan.md)（**已完成实现、工程验证与本机用户验收**）：快捷输入持续聊天界面将两段可见正文间的连续工具调用（含跨相邻纯工具消息、混合消息首尾衔接工具及实时 `transient: 'tool'` 活动）默认合并并折叠为单行自然语言摘要，运行中提供旋转加载环、实时动作进度、完成计数与单步 ≥ 3 秒读秒（隐藏自动停表），待确认审批卡片始终外显于摘要下方不因折叠被遮挡，异常终态在摘要尾标出异常计数，点击摘要行展开或收起最大 `320px` 局部可滚的完整工具列表并跨 500ms 轮询、落盘交接、翻页合并与中英双语切换稳定保留状态。

[编程协作者批量归档](features/batch-archive-collaborators/plan.md)（**已完成实现、工程验证、两轮独立 Codex 审查与本机用户验收**）：在 Web「编程协作者」工具栏右侧新增「管理 / 完成」模式切换，提供仅限 `idle` 空闲协作者的多选/全选、32 项分块批量归档、响应丢失后原 `operation_id` 核对与逐项本地化错误反馈，并开放公共 `workers_close` 的 `batches_submit` 等价批处理。

[Web 设置即时生效与无闪烁重构](features/settings-apply-semantics/plan.md)（**已完成实现与工程验证，待用户验收**）：移除跨分页统一保存栏，设备名、模型、快捷输入录制及启用开关等改为即时生效，仅 API 密钥卡片、高级手动选键与独立的“跨设备任务（旧版）”分页保留显式确认；同步新增 `/api/settings/credential` 人工端点、收窄旧版任务锁对改名的阻断，并消除设置页异步操作与重开时的控件闪烁。

[可选跨节点联网与非阻塞 Tailscale](features/optional-peer-networking/plan.md)（**已完成实现、工程验证、三轮独立 Codex 审查与用户验收**）：将 Tailscale 与跨节点 `PeerListen` 由安装/启动硬依赖调整为可选、非阻塞能力——新节点默认纯本地运行（`PeerListen == ""`），`install.ps1` 默认跳过 Tailscale（保留显式 `-InstallTailscale` 按需安装与 `-SkipTailscale` 兼容），已配置监听绑定失败时保持本地服务与功能就绪并按 `2s..30s` 指数退避后台重绑；架构决策见 [ADR-NODE-004](../node/adr/004-optional-tailscale-and-peer-networking.md)。

[Antigravity 编程协作者](features/antigravity-worker/plan.md)（**已完成实现、工程验证、三轮独立代码审查收敛、本机 Windows 实机集成验证与用户验收**）：扩展第四种完整受控 Worker，直连已登录的官方 `agy acp --stdio` 与 `agy models`，按与 Claude Code 对齐的原生工具集、自动/人工审批模式、业务提问（`elicitation/create`）、原生同轮插话（`native_rpc`）与默认 `~/.gemini` 配置继承运行，详见[协议预检与实测记录](features/antigravity-worker/preflight.md)与[执行器 ADR-010](../executors/adr/010-antigravity-worker.md)。

## 本机助手工具能力优先

[持续会话平台窄工具桥](features/chat-platform-bridge/plan.md)已完成实现、工程验证、联合审查收敛、权威文档同步，以及本机预注册命令与编程协作者的本机用户验收（配对跨节点任务属于即将下线的旧版能力，仅完成自动化工程测试、未做双机实机人工验收）。11 项窄工具将预注册命令、编程协作者及配对节点任务接入默认聊天助手，支持跨轮次按 ID 回查、32 KiB 批量合并日志翻页与分动作参数自描述校验，人工审批继续通过桌面和 Web 处理。相关契约与边界见[平台工具契约](../assistant/runtime-capabilities.md#持续会话平台工具)、[ADR-AST-018](../assistant/adr/018-chat-platform-narrow-tool-bridge.md)与[验收范围](features/chat-platform-bridge/plan.md#8-验证与验收计划)。

[工作区 PDF 与图片读取](features/chat-media-tools/plan.md)已完成实现、工程验证、联合审查收敛、权威文档同步与本机用户验收。默认助手可提取 PDF 文本，在视觉模型下查看扫描页与图片。纯文本模型按契约返回元信息和降级提示。相关边界见[媒体工具契约](../assistant/runtime-capabilities.md#工作区媒体工具契约)与 [ADR-AST-016](../assistant/adr/016-workspace-pdf-and-image-tools.md)。

[个人助手本机路径只读访问](features/host-readonly-access/plan.md)已完成实现、工程验证、联合审查收敛、权威文档同步与本机用户验收。五项只读工具在两种执行模式下可在原位置读取非敏感本机路径。Go 始终保护凭据及节点主目录，并复核 Windows 最终句柄路径。写入、记忆和公共工作区入口保持原有范围。见[本机只读访问决策](../assistant/adr/017-host-readonly-filesystem-access.md)。

[持续会话联网工具](features/chat-web-tools/plan.md)已完成实现、工程验证、联合审查收敛、权威文档同步与本机用户验收。默认助手可使用 Go 经纪的 `web_search` 与 `web_fetch`。搜索源及版本化 DPAPI 凭据在「设置 → 助手」保存后即时生效。出站、清洗和取消边界见[能力设计](../assistant/runtime-capabilities.md)与 [ADR-AST-015](../assistant/adr/015-brokered-chat-web-tools.md)。

[跨 Harness 点时上下文共享](features/worker-context-sharing/plan.md)（**已完成实现、工程验证、独立代码审查收敛、本机 Windows 跨厂商实测与用户验收**）：`harnesses_list/get` 按平台声明 `supports_context_source` / `supports_context_receive`；`workers_create` 新增可选 `context_source`（`none` / `caller_session` / `worker`）在创建时刻以 OS 只读防逃逸与 Win32 SQLite DB/SHM 共享字节锁镜像确定性冻结发起方活动分支（穿透 Codex `experimental_mode` 切窗、`thread/revert` 物理分段与 Claude `/compact` 祖先链，零 LLM 清洗、脱敏与编码后三层预算裁剪），在首轮 `workers_send` 合并单条原生用户消息一次性投递给 B（B 零工具调用依赖），配套 SQLite Schema v3、认证绑定 `CollabCallerEpoch` 写前同步裁决、候选 SID 延迟晋升、七断点正交恢复与 Web 五态徽标；详见[前置验证](features/worker-context-sharing/preflight.md)与 [ADR-009](../executors/adr/009-cross-harness-context-sharing.md)。

[协作 Harness 原生实时模型列表查询](features/harness-model-catalog/plan.md)（**已完成实现、工程测试、本机真实 CLI 验证、独立代码审查收敛与用户验收**）：`harnesses_list/get` 声明 `supports_model_catalog`（支持 `codex`、`claude-code` 与 `antigravity`，`deepseek-harness` 为 `false`）；新增 `collab` 只读公共操作 `harnesses_models` 在空临时隔离目录执行零凭据、零提示词原生协议探测，具备 `AdmitResume` + `WithWorkerPolicySnapshot` 原子准入与撤权代际、阻塞 I/O 异步强杀、singleflight、5 分钟内存缓存及 44 KiB 领域预算裁剪。

[跨 Harness Worker 记忆控制](features/worker-memory-control/plan.md)（**已完成实现与工程验证，待用户验收**）：`harnesses_list/get` 声明 `supports_memory_control`；`workers_create` 新增创建期枚举参数 `memory_mode`（`default` / `disabled`），按 Worker 屏蔽 Codex 与 Claude Code 的跨会话历史记忆（DeepSeek Harness 为合法 no-op），同时保留 `AGENTS.md`/`CLAUDE.md`、同 Worker 多轮恢复与宿主认证；Web「编程协作者」头部显示本地化「无记忆 / Memory off」徽标。

[编程协作者轮次时间线与任务上下文](features/worker-turn-timeline/plan.md)（**已完成实现与工程验证，待用户验收**）：持久化发起方任务说明与轮次序号、提供 Worker 协作耗时汇总、新增 `workers_turns` 分页与 `workers_result(part="prompt")`，Web「编程协作者」改为任务概要加纵向时间线，解决超过 10 轮的历史不可见与轮次顺序不稳定的问题。

[多 Coding Harness 本地中介与统一接入管理计划](features/multi-harness-broker/plan.md)（**Milestone 1—2、Milestone 3 第 1—2 步、Milestone 4.1 与双 Agent 实时协作增强均已完成实现、工程验证与本机用户验收；当前同步推进[长程等待、MCP 容错与精简回传优化计划](features/harness-collab-usability/plan.md)，后续按序推进 Milestone 4.2 与后置的 Worker 角色模板**）：已交付四家本机发现（Antigravity / Codex / Claude Code / DeepSeek Harness）、透传 `--home <Data>` 的稳定无版本号 `asterhand-mcp.exe`、守护进程升级零断连热同步最新工具与 Schema、全仓统一 `[a-zA-Z0-9_-]` 下划线操作名与三开关全矩阵动态工具集过滤、Antigravity/Codex/Claude 官方 MCP 托管与冲突保护、公共 `harnesses_list/get`（含 `caller_credential_active`、`supports_auto_approval`、`supports_steer` 能力画像）、中文 UI「编程智能体 / 协作者 / 编程协作者」实时日志观测页、免逐项目登记的自动项目隔离与敏感路径拦截、面向模型的双通道 MCP 结果回传、纯写 `workers_send`（可选 `wall_clock_seconds` 30..3600s）+ 独立 `workers_wait`（含结构化 `next_step`、有界 `commentaries` 与 `after_commentary_seq`/`wake_on_commentary` 提前唤醒）/ 批量 `workers_wait_any` / 运行中插话 `workers_steer` / `workers_reply`（支持两阶段认领、`defer_seconds` 续期核实与附 `note` 转人工）/ `workers_result` / `workers_logs(tail=true)`、Codex、Claude Code、DeepSeek Harness 和 Antigravity 四家[受控 Worker 适配器](../executors/design.md#原生进程与交互协议)，以及正交 `approval_mode`（`auto` 默认 / `ask_human` / `strict_deny`）、按能力启用的原生自动审批及双向审批/提问协议桥、统一硬底线规则引擎、等待态超时暂停、`session_auto_approve` 人类专用会话免审与即时撤销、右下角单一置顶交互浮窗（含本地命令通知避让、两阶段扩高防闪跳、跨项防误触保护与主控核实说明展示）和 Web「编程协作者」SSE 实时同步队列（含不打断输入的原位 1 秒倒计时与人类提前抢答）；详见[协议预检](features/multi-harness-broker/preflight.md)、[验证说明](features/multi-harness-broker/validation.md)、[执行器 ADR-008](../executors/adr/008-multi-harness-broker-and-native-adapters.md)、[自动化 ADR-005](../automation/adr/005-harness-mcp-lifecycle-and-dynamic-toolsets.md) 与 [自动化 ADR-006](../automation/adr/006-long-wait-cli-and-mcp-usability.md)。

[受控提权脚本与外部目录执行（第二阶段 / Tier 2 + 极速免审）](features/workspace-script-escalation/plan.md)已完成实现、工程验证、独立审计修复复审与本机真实模型用户验收：在保留第一阶段零审批工作区沙箱之上，面向非技术用户提供快捷输入原位交互确认卡片（零术语、用完即收起）与“按需询问 / 自动允许（极速）”双选（含零污染单次自动授权与空态隐藏的一键移除信任清单）；Go 服务端通过 `OrdinaryToken()` + 具名 `JobObject`、五层优先级评估、分片 `exec/approval_wait`、`approval_pending` 写屏障及启动前 `TOCTOU` 防篡改校验保障零 UAC 管理员提权与核心凭据隔离，并经独立 `TrustRevision` 实现 Gateway 零重启热切换；验证入口见[验证方案](features/workspace-script-escalation/validation.md)。

[工作区脚本与命令执行（第一阶段）](features/workspace-script-execution/plan.md)已完成实现、工程验证、独立审计修复复审与本机真实模型用户验收：在保持零频繁审批、出站网络可用及完整主流脚本工具链能力的前提下，通过 Go 服务经纪的 Windows `WRITE_RESTRICTED` 内核写沙箱、工作区控制桥令牌零落盘与敏感凭据保护、Turn 级进程树租约、`reconcileAfterExec` 配额与版本协调、四级统一聊天“停止”中断及跨平台 `SandboxBackend` 边界接入 `exec_command` 与 `process_control`；验证入口与双机/跨平台专项边界见[验证方案](features/workspace-script-execution/validation.md)。

[工作区工具细粒度并发](features/workspace-tool-concurrency/plan.md)已完成实现、工程验证、独立审计修复复审与本机真实模型用户验收。同工作区的工具轮次串行执行，轮内按 `(rootID, relPath)` 资源声明调度文件、记忆与进度操作，拦截同批盲覆写冲突。轮次释放、批次登记与封存的锁顺序见[执行器设计](../executors/design.md#轮次释放与批次调度的锁顺序)，工具有序配对、取消与公平性检查见[验证方案](features/workspace-tool-concurrency/validation.md)。

[聊天历史顺序与分页修复](features/chat-history-timeline/plan.md)已完成实现、工程验证与本机用户验收：文字/工具按顺序显示，工具状态原位更新，原生跨页与重启读取保留最初消息。

[聊天工具调用目标摘要展示](features/chat-tool-call-summaries/plan.md)已完成实现、工程验证与本机用户验收：由工具定义白名单声明可展示目标参数并生成有界单行 `summary`（兼容历史旧工具名，排除写入正文、编辑前后文本和补丁差异正文），聊天界面按紧凑同行最多两行显示目标与状态并同步至 CLI/MCP。

[本机工具计划](features/local-runtime-tools/plan.md)首批交付文件读写与发现、记忆、产物和版本恢复，已完成工程回归、审查与验收。脚本、联网、媒体和本机路径读取见本节对应条目，委派与后台工作按独立计划演进。底层文件 I/O 方案见[正式文件桥接](features/local-runtime-tools/preflight.md)，验证范围见[工具验证说明](features/local-runtime-tools/validation.md)。

本地命令统一脚本图与多实例执行已实现并通过用户验收；范围和验证见[统一命令计划](features/unified-command-runs/plan.md)。

路线图区分现有能力和后续工作。具体行为以各领域 requirements/design 为准，验证方式见 [测试指南](../../tests/README.md)，平台边界见 [支持矩阵](../testing/platforms.md)。

## 日常自动化、CLI 与 MCP

[本地命令批量删除](features/batch-delete-local-commands/plan.md)：提供 Web“管理”模式中的多选、全选、逐项删除结果及 CLI/MCP 等价组合，批量删除及管理界面调整已通过本机用户验收。

[统一自动化计划](features/agent-automation/plan.md)的实现、工程验证、独立审核及用户验收已完成。CLI/MCP 已覆盖[日常业务操作](../automation/coverage.md)和未保存草稿，客户端与 Web 保留原有呈现和交互；验证方法及专项环境边界见[验证说明](features/agent-automation/validation.md)。后续补充了[命令与脚本图 Schema 自描述增强](features/command-schema-self-description/plan.md)（工程验证及本机用户验收通过）。

## 本地命令完成通知

[本地命令完成通知](features/local-command-completion-notifications/plan.md)：Windows 桌面右下角显示跟随主题的完成卡片，默认可读停留 3 秒，提供按内容调整的紧凑高度、自然进退动画、有限堆叠、溢出排队和命令级默认开启的通知开关；公共规则与平台展示分离，macOS/Linux 后续接入。实现、相关工程验证、独立审计修复复审及本机用户验收已完成，专项环境边界见[验证说明](features/local-command-completion-notifications/validation.md)。

普通应用遮挡通知的修复已通过桌面层级、命中和宿主恢复回归，以及安装后的本机用户验收。

## 已实现的 Windows 助手基础

脚本图编辑历史的实现、工程验证与本机用户验收已完成，包含实体中文输入法切换后的节点名称设置与重命名，见[撤销重做计划](features/graph-edit-history/plan.md)。

| 能力 | 设计与维护入口 |
|---|---|
| 跨 Git worktree 共享本地构建缓存与 LF 行尾守卫：解耦 `$repo/out/` 为 OS 标准用户缓存目录（支持 `-CacheDir` / `ASTERHAND_LOCAL_CACHE_DIR`）、全局 `.run.lock` 与跨缓存 `.local-install.lock`、多条目应用缓存确定性 LRU、旧 `out/` 按需安全导入及运行时键 CR/CRLF 单读拒绝（已完成实现、受控边界/入口回归验证及本机用户验收） | [跨 Worktree 共享本地构建缓存](features/shared-local-build-cache/plan.md) |
| Harness Worktree 窄范围协作与 `install-local` 脱离启动：白名单放行五类 Harness `worktrees` 容器内真实 `.git` worktree 及工作区限定硬底线豁免；`install-local` 在 `KILL_ON_JOB_CLOSE` 容器内自动经 Explorer Shell COM 脱离启动并保留 `/api/info` 源码校验（已完成实现与工程验证，待本机用户验收） | [Harness Worktree 与脱离启动](features/harness-worktree-and-detached-local-install/plan.md) |
| 本地安装自动同步 Tailscale 防火墙规则：`configure-firewall.ps1` 支持免提权幂等 `-Check`、`-NoPrompt`，仅自动管理安装器自有本地规则并对冲突非安装器入站 `Block` 规则只报告不删除；`install-local.ps1` 新增 `-Firewall`（默认 `Auto`），在检测到 Tailscale 时于激活后、启动新节点前自动同步 TCP `17433` 规则（已完成实现与受控脚本回归，待双机实机验收） | [本地安装自动同步 Tailscale 防火墙规则](features/local-install-tailscale-firewall/plan.md) |
| Windows 正式安装节点运行期开机自动启动开关（`Startup\Asterhand.lnk --no-browser` + `StartupApproved` 识别恢复）与跨平台 `AutoStartBackend` 拓展接口（已完成文档、实现、三轮独立 Codex 审查、全量工程验证与本机用户验收） | [运行期开机自动启动](features/runtime-login-autostart/plan.md) |
| 命令模式下 Esc 一次隐藏整个快捷窗口，保留查询和输入法保护，连续呼出不先缩小再撑大（含中间帧的工程验证及本机用户验收通过） | [命令模式 Esc](features/command-mode-escape-hide/plan.md) |
| 日志后台补读保留分页按钮文字、可用状态和焦点，主动翻页优先于在途自动读取（工程验证及本机用户验收通过） | [日志工具栏稳定性](features/log-toolbar-refresh-stability/plan.md) |
| 快捷输入按前台状态处理快捷键：前台隐藏，失焦/遮挡或最小化后跟随当前工作屏幕恢复激活（工程验证及本机用户验收通过） | [快捷键焦点修复](features/quick-input-shortcut-focus/plan.md) |
| Windows 快捷输入的前台授权、窗口激活诊断和呼出时的遮挡恢复 | [快捷输入前台激活诊断与遮挡恢复](features/quick-input-activation-diagnostics/plan.md) |
| 普通消息发送、异常气泡与独立停止回复（工程验证及本机用户验收通过） | [聊天发送与停止回复](features/chat-send-intent/plan.md) |
| Web 管理本机脚本、快捷输入 `/` 列表与模糊搜索、普通用户独立启动（工程验证及本机用户验收通过） | [本地快捷命令](features/local-quick-commands/plan.md)、[验证说明](features/local-quick-commands/validation.md) |
| 本地脚本图编辑、静态串并行调度、节点失败停止和并行日志查看（工程验证、独立审计修复复审及本机用户验收通过） | [本地脚本图](features/local-script-graphs/plan.md)、[验证说明](features/local-script-graphs/validation.md) |
| 脚本图结构节点隐藏设置、日志自动/固定多分屏、独立翻页与状态颜色（工程验证及本机用户验收通过） | [脚本图日志体验](features/script-graph-log-experience/plan.md)、[验证说明](features/script-graph-log-experience/validation.md) |
| 本地与远端自然语言文件任务、问答、取消 | [Windows 跨节点助手](features/windows-assistant/plan.md) |
| 模型配置、执行器契约、依赖锁定 | [模型、运行时与依赖边界](features/provider-runtime-boundaries/plan.md) |
| 无模型配置启动、按功能准入与可选模型工具诊断（工程验证、独立审计及本机聊天验收通过，其余专项见验证说明） | [按需模型配置](features/on-demand-model-readiness/plan.md)、[验证说明](features/on-demand-model-readiness/validation.md) |
| 运行时专用选项、受保护目录、通用包描述 | [提供者无关的公共流程](features/provider-neutral-flows/plan.md) |
| 日志预算、取消竞争、文件证据与配置迁移 | [任务可靠性与配置保留](features/task-reliability/plan.md) |
| Windows 安装、升级、相对路径与数据保留 | [安装路径解析](features/installer-path-resolution/plan.md) |
| 任务排序、节点名称/地址同步、就绪保持 | [双节点交互与连接同步](features/two-node-usability/plan.md) |
| 统一发布、单脚本下载安装与平台扩展接口 | [可复现发布与独立安装](features/release-pipeline/plan.md) |
| 仓库固定安装入口、默认 Latest 与显式版本选择 | [固定安装入口](features/stable-installer-entry/plan.md) |
| 原生双击启动、可选桌面入口、节点托盘和统一退出 | [Windows 桌面启动与托盘生命周期](features/windows-desktop-lifecycle/plan.md) |
| 当前源码双击安装、显式停止与安装后启动、PowerShell 下载引导 | [本地一键安装与在线引导](features/local-install-entry/plan.md) |
| Ctrl+Alt+J 全局呼出、本地自定义与冲突检测、科技风文本浮层（首版用户验收完成） | [本机全局快捷输入](features/global-hotkey-quick-input/plan.md) |
| 独立非提权输入宿主、主进程草稿、有限恢复和真实可用状态（本机用户验收完成） | [快捷输入进程隔离](features/quick-input-process-isolation/plan.md) |
| 原生 Web 同源客户端、生命周期、任务/节点/设置职责与独立 WebView2 桥；保持现有功能和平台范围 | [Web 与快捷输入维护性重构](features/web-ui-maintainability/plan.md) |
| 本机持续聊天：真实消息发送、历史查询、新对话、展开/收起（用户验收通过） | [持续聊天](features/local-node-chat/plan.md) |
| 聊天历史延迟创建、空对话过滤与两阶段标题生成（已完成实现、工程验证、独立 Codex 审查修复与本机用户验收） | [聊天历史优化计划](features/chat-history-titles-and-empty-filtering/plan.md)、[ADR-AST-014](../assistant/adr/014-chat-history-lazy-creation-and-titles.md) |
| 收起态输入按实际文本增高与删除回缩、单行起步与十行滚动上限；默认恰好容纳，额外一行可供实测调整（工程验证、独立复审及本机输入体验用户验收通过） | [自动高度](features/compact-input-auto-height/plan.md)、[验证说明](features/compact-input-auto-height/validation.md) |
| 聊天连接中、已连接、无法连接三态提示（工程验证及本机桌面用户验收通过） | [连接状态](features/chat-connection-status/plan.md) |
| 聊天启动诊断、共享冷启动与已有状态恢复（工程验证及本机聊天使用验收通过） | [启动恢复](features/chat-startup-recovery/plan.md) |
| 聊天启动操作队列与统一发送体验（工程验证及本机桌面用户验收通过） | [操作队列](features/chat-operation-queue/plan.md) |
| 聊天发送反馈、快捷键与正文展示；提示词保留原生身份和角色设定，局部补充能力约束 | [聊天交互](features/chat-prompt-interaction/plan.md)、[原生提示词保留](features/native-harness-prompt-preservation/plan.md) |
| 精简提示、动态回复、本地数学公式、标题拖动和任务栏入口（本机日常交互用户验收通过） | [聊天展示与桌面窗口体验](features/chat-desktop-experience/plan.md) |
| 正常发送状态与气泡稳定、提示词诊断退出聊天展示、后台完成任务栏提醒（本机用户验收通过） | [聊天发送稳定性与后台完成提醒](features/chat-completion-attention/plan.md) |
| 快速本地安装：应用与运行时分开更新、目录候选、源码核对及持续进度（工程验证、独立复审和本地提速效果用户验收完成） | [快速本地安装](features/fast-local-install/plan.md)、[验证说明](features/fast-local-install/validation.md) |
| Web 管理页与快捷面板统一视觉、随面板主题切换、面向普通用户精简文案（用户验收通过） | [Web 管理页视觉升级](features/web-console-visual-refresh/plan.md) |
| 运行期界面与状态/错误提示中英双语实时无损切换、系统语言优先/浏览器语言次选自动匹配、单一权威词表与四层静态硬编码守卫（工程验证、独立复审及本机双语切换用户验收通过） | [运行期国际化框架](features/internationalization-framework/plan.md)、[验证说明](features/internationalization-framework/validation.md)、[国际化开发指南](i18n-guide.md) |
| 日志窗口快速显示与关闭复用、初始化失败恢复和同屏定位（工程验证、独立审计修复复审及本机日志体验与双屏用户验收通过） | [日志窗口响应与定位](features/log-window-responsiveness-and-placement/plan.md)、[验证说明](features/log-window-responsiveness-and-placement/validation.md) |
| 前端信息精简第一阶段：状态图标化、日志窗口与设置页重组、首次显示语言、日志窗口前台、面板圆角与合并日志按行标注（工程验证、本机用户验收及独立评审复审通过） | [前端信息精简与显示修复](features/frontend-cognitive-simplification/plan.md) |
| 前端信息精简第二阶段：脚本图编辑器节点式交互，画布平移缩放与全屏、右键菜单、端口拖线、原地改名、属性面板，负坐标编辑与保存前布局平移（工程验证、本机用户验收及独立评审复审通过） | [前端信息精简与显示修复](features/frontend-cognitive-simplification/plan.md) |
| Windows 正式安装节点运行期桌面图标开关：Web「设置 → 通用」即时切换与 CLI/MCP `settings.desktop_shortcut` 等价操作，外部同名快捷方式冲突保护与升级保留（工程验证及本机用户验收通过） | [运行期桌面图标开关](features/runtime-desktop-shortcut/plan.md) |

## 后续验证与功能

- 脚本图编辑器在 Windows 中文输入法下的原地改名候选确认，按[前端信息精简计划](features/frontend-cognitive-simplification/plan.md)的验证说明在实体输入法中复核。

- [托管本地命令](features/managed-local-commands/plan.md)：实现、工程检查、独立审计修复复审及用户验收已完成，真实环境专项和平台支持边界见功能验证说明。新增托管/非托管类型、独立 Asterhand 日志窗口、最近执行结果和完整日志、按命令单实例、强制中断及可选超时；退出节点停止托管脚本，非托管行为保持。首个实现为 Windows，注册策略、执行/计时、窗口/传输及文件操作留出窄平台边界，macOS/Linux 接入后独立验收。

- 运行期国际化的本机双语切换已通过用户验收；实体输入法、多屏/DPI 及双机跨节点任务专项按[验证说明](features/internationalization-framework/validation.md)独立确认。

- 收起态自动高度的本机输入体验及默认恰好容纳策略已通过用户验收；实体输入法、鼠标滚动条、多屏/DPI等专项按[验证说明](features/compact-input-auto-height/validation.md)单独验证，后续调整额外一行策略时重新检查相关体验。

- 快速本地安装的真实联网依赖修复与干净环境安装继续按[验证说明](features/fast-local-install/validation.md)完成专项验证。

- 持续聊天的实体 IME、多屏/DPI/RDP、跨应用交互、实际升级、并行真实文件任务与成本专项继续按[验证说明](features/local-node-chat/validation.md)记录；日常聊天用户验收已完成。

- 快捷输入的隐藏 CPU 成本优化，以及其余权限配置、多屏/DPI/锁屏/RDP、干净 Windows Runtime 安装和双机专项验证，范围见[隔离验证](features/quick-input-process-isolation/validation.md)与[快捷输入验证](features/global-hotkey-quick-input/validation.md)。
- Windows 桌面专项验收：Explorer 重启、注销、深浅主题与 DPI，以及两台 Windows + OpenClaw + DeepSeek 下的退出与恢复；工程测试和合成系统消息的边界见 [桌面启动验证](features/windows-desktop-lifecycle/validation.md)。
- Linux/macOS 平台准备器、构建器、安装入口与原生系统验证；平台注册表在验证前保持禁用。
- 手机远程访问的认证、部署方式和物理设备测试。
- 物理断线与重启、复杂 NAT 环境、长历史规模的系统化可复现测试。
- 协议故障代理、可控时钟和持续集成；现有覆盖见 [测试设计](../testing/design.md)。
- 根据实际需求扩展工具和模型/运行时适配器。具体 coding harness、自动调度、全网会话同步等见 [后续方向](../overview/future.md)。

这些条目需要分别确定范围与授权。新增功能先建立语义明确的功能计划，再同步领域文档、实现和验证方法。用户验收、本地提交、推送与发布各自确认，不以路线图状态替代授权。

## 通用聊天文件

[聊天文件附件](features/chat-file-attachments/plan.md)覆盖本机与配对目标的原件传输、下载与授权助手按需提取工作副本。

## 本机聊天图片

[图片与纹理](features/chat-images/plan.md)按双向附件、纹理查看与导出、专业视图与生图三阶段推进。
