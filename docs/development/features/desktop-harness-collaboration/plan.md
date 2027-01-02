# 桌面 Harness 原生协作总计划

在一个桌面开发会话里委派任务、看另一位协作者的工作过程、插话和处理待办。用户可以一直留在发起方的桌面应用内写代码。Asterhand 在后台运行目标 CLI，Web 和桌面交互浮窗继续独立可用。

**阶段**　[Codex Desktop 调用 Antigravity CLI](../codex-desktop-antigravity/plan.md) 与 [Antigravity App 调用 Codex CLI](../antigravity-desktop-codex/plan.md) 均已通过 Windows 桌面主流程验收（后者原型记录见 [preflight.md](../antigravity-desktop-codex/preflight.md)）；[能力交集解耦计划](../desktop-panel-capability-matrix/plan.md)已移除宿主×目标白名单，改由双侧能力交集驱动；[Claude Code CLI 协作者接入计划](../desktop-panel-claude-code/plan.md)在现有双侧能力交集上新增第三个受支持目标 CLI（形成 Codex Desktop / Antigravity App × AGY / Codex CLI / Claude Code CLI 的 2×3 能力矩阵，Codex Desktop 支持原生表单审批三者，Antigravity App 保持浮窗/Web 审批）。后续新宿主（如 Claude Desktop、DeepSeek Harness Desktop）与其余目标 CLI 仍按真实协议能力分别补齐契约后接入。

## 产品范围

基于[全局需求](../../../overview/requirements.md) R10、C06 和[整体设计](../../../overview/design.md)。沿用[多 Harness 中介](../multi-harness-broker/plan.md)、[跨 Harness 上下文](../worker-context-sharing/plan.md)、[轮次时间线](../worker-turn-timeline/plan.md)和[Antigravity Worker](../antigravity-worker/plan.md)。

| 编号 | 目标 | 可观察的结果 |
|---|---|---|
| DESKTOP-01 | 发起方限定本机 Windows 的四家 Desktop App | 在原生会话旁看协作者，关闭面板或切换会话不终止工作。交互式 CLI、IDE 和其他现有发起入口的界面、默认工具集和工作流保持不变，包括 Claude Code CLI |
| DESKTOP-02 | 被调用方继续用受管 CLI | 不启动目标 GUI。继续使用原有模型、工作区、工作树互斥、记忆及上下文能力、取消与恢复规则，受管 Worker 不能再次委派 |
| DESKTOP-03 | 在当前任务旁看到真实进度 | 可区分用户可见的阶段说明（commentary）、工具活动、生成中的正文、最终或中断结果。多任务可切换，恢复后不重复、不串会话，不展示思维链 |
| DESKTOP-04 | 继续协作并处理待办 | 在已有授权内插话、停止、回答普通提问、续聊。人工审批仍由人决定，所有入口看到同一结果。宿主能力不足时明确标明处理入口 |
| DESKTOP-05 | 随 Asterhand 交付 | Web 的每个发起方各有独立开关。无需另找插件、预装运行时或手改外部配置。首次启用以正常退出再启动后生效为验收下限 |
| DESKTOP-06 | 保留日常工作方式 | 现有 MCP、CLI、Web 详情与全局管理、桌面弹窗均可单独使用。安装失败或关闭面板功能后原有协作仍可用。关闭后旧面板不得继续取得新数据或发起操作 |

“接近原生”以完成开发任务为尺度。应能看懂执行顺序、当前在等谁、改了哪些文件、如何介入和继续。没有原生协议依据的终端全文、私有思考、厂商专有编辑器或所有历史界面的逐像素复刻不在范围内。不引入跨机面板、另一套会话系统或自动多跳编排。

## 四家桌面入口与交付顺序

| 桌面发起方 | 首选的宿主接口 | 交付前需要证明 |
|---|---|---|
| Codex Desktop 本地线程 | [OpenAI MCP Extensions](https://developers.openai.com/plugins/build/extensions) 的会话标签页及本地 MCP App | 本地随包分发能渲染、关联原线程、持续读写。自动打开与手动打开分别验证 |
| Antigravity App | [MCP Apps](https://antigravity.google/docs/mcp-apps/) 的 `aux_pane` | 已完成原型验证（见[预检结论](../antigravity-desktop-codex/preflight.md)）：复用既有 `mcp_config.json` 受管入口、经 `antigravity.google/conversation_id` 隔离对话、经 `panel_open({})` 打开右侧标签页且 `styles.variables` 贴合主题；因宿主 `elicitation/create` 无表单弹窗，权限审批保持走 Asterhand 浮窗与 Web |
| Claude Desktop 本地 Code 页 | [Mods 的 Pane](https://code.claude.com/docs/en/plugins/mods/interface) | 同一 Mod 可能被终端加载，须在注册界面、命令、计时器和外部访问前判定宿主。无法限定到 Desktop 时先解决隔离，不为 CLI 另做界面 |
| DeepSeek Harness Desktop | [Web Client 会话右侧标签](https://deepseek-harness.github.io/deepseek-harness/reference/subsystems/sidebar-right)和[桌面专用插件管理](https://github.com/deepseek-ai/deepseek-harness/blob/master/apps/desktop/README.md) | 补齐受管发起方接入。由 Desktop 初始化配置后完全退出，再用随 Desktop 安装的 dsh 管理插件，单独验证客户端兼容性 |

1. **先跑通一个完整组合**。Codex Desktop → AGY。先验证最不确定的宿主界面与会话关联，再做产品集成。其他三家不加占位开关或空适配器。
2. **扩充被调用方**。以已验证的 Codex 面板接入 Claude Code、DeepSeek Harness 等目标，按实际能力校对流、工具、提问和插话。每家单独测试，不能插话时明确提示等待本轮结束后续聊。
3. **扩充桌面发起方**。优先验证第二个 MCP Apps 宿主 Antigravity，再分别落地 Claude、DeepSeek。先选一条已支持的目标 CLI 跑通，再扩至其他受支持组合。后续顺序可按实际验证结果调整。

每阶段维护“发起桌面、目标 CLI、功能、可用版本范围、已验收或受限项”的对应关系。能力以发起方能提供的交互、被调用方的协议能力与节点授权三者的交集决定。不能仅凭 CLI 安装成功或发现工具启用桌面支持。

## 数据与控制

1. 用户在原生会话自然语言派发。主控仍经受管 MCP 选择或创建 Worker，发送一次取得轮次。以服务端接纳的轮次关联展示，面板打开、重连、切换都不派发。
2. Asterhand 节点拥有执行、交互、日志、结果、收据及工作树写锁。受管适配器继续翻译原生协议，面板与 Web 是同一项工作的不同视图。参见[桌面协作入口决策](../../../automation/adr/007-desktop-harness-panels.md)。
3. 面板通过宿主允许的本地桥读取已授权视图，按需补增量。面板不替主控认领问题，不把滚动日志反复送入主控上下文。主控仍可等待、拉取结果和继续工作。面板刷新不依赖模型正在生成，不承诺宿主自动唤醒空闲模型。
4. 面板操作回到已有领域服务。显式选定 Worker 和轮次，回答再指定请求。权限、有效状态、唯一处理结果及恢复由节点裁决。接收状态未知按原操作核对，禁止自动重派。
5. Web 负责跨项目管理、设置与人工操作，桌面浮窗继续负责未打开面板时的交互。面板可显示待处理状态和安全摘要，能否在宿主内直接确认须逐家验证。宿主不可用不延误人工队列。

## 随包分发与开关

在 Web「设置 → 编程智能体」各家现有发起权限旁增加“在桌面应用显示协作面板”。默认关闭，首次开启由 Asterhand 安装或注册自己分发的组件。开关不授予调用或写入权限，也不替用户改变既有通用工具设置。未授权时提示所需权限，缺少目标 CLI 或登录时沿用原有诊断。

| 正常操作 | 节点责任与界面反馈 |
|---|---|
| 首次启用、稍后才安装宿主 | 检查已安装版本和接口。缺宿主时保留意愿并提示“未检测到”，下次发现时重试。支持本地安装即使用包内资源，不依赖公共市场上架 |
| 宿主已运行 | 可以在线准备的先准备。须退出时显示“等待退出”，可在下次启动生效时显示“需重启”。不结束用户进程，不把写入配置等同于界面已加载 |
| 关闭或撤销权限 | 节点先拒绝相应面板访问，已打开视图停止更新、清空当前显示并禁用控件。无法即时移除的入口明确提示重启。关闭展示不取消 Worker，不删除历史，不停用普通 MCP |
| 再次开启 | 已加载且允许刷新时直接恢复，否则下次启动加载。已有任务按身份补读，不因重新打开而重发。热切换是优化 |
| 升级、修复和卸载 | 复用稳定安装入口，按自身登记的来源和版本更新。用户已安装的同名项、其他 MCP 或市场必须保留。冲突提示由人处理。卸载只撤销本安装拥有的注册和资源 |

正式包与本地安装交付相同的面板资源，升级清理不得留下指向旧版本目录的入口。开发节点用隔离目录测试，不能自动改写日常 Harness。安装作用于当前 Windows 用户，沿用现有工具发现、配置冲突和人工授权规则。

## 桌面面板三级热更新（Best-Effort）

当前和后续桌面 Harness 均按以下顺序选择刷新方式。面板内刷新和定时轮询只更新业务数据。Codex 在[兼容引导页](../codex-panel-bridge-reload/plan.md)启动后回读一次固定资源，沿用既有授权和线程归属。桥和引导页更新需重新构建部署。

1. **Tier 1**　本地 Fast 默认绑定工作树的 `web/`。修改面板样式、脚本或已同步的词表后保存并重开页签，目标约一秒内可见，无需重新安装。
2. **Tier 2**　后端、视图数据结构变动或使用内嵌资源时，运行 `install-local` 或正常升级并重启节点。驻留 MCP 从新节点取页面，重开页签即可。
3. **Tier 3**　首次升级旧 MCP、修改协议壳层或宿主强制缓存时，优先单独刷新 Asterhand MCP 服务，必要时重启宿主。

| 驻留 MCP | 在线节点与宿主 | 兼容行为 |
|---|---|---|
| 旧版 | 新节点 | 仍使用旧进程内嵌页，首次按 Tier 3 升级 |
| 新版 | 旧节点 | 复核当前调用身份及面板权限后使用驻留进程内嵌页 |
| 新版 | 新节点，宿主直接加载最新响应 | 支持 Tier 1 和 Tier 2 |
| 新版 | 新节点，宿主按 URI 缓存页面或边读边用旧快照 | Codex 有兼容引导时仍支持业务内容一次重开更新。旧入口或不兼容引导需再开一次或使用 Tier 3 |

详见[热更新计划与分宿主验收](../desktop-panel-hot-reload/plan.md)。

## 职责和代码风格

| 所有者 | 负责 | 避免 |
|---|---|---|
| `internal/harnesses`、安装与启动器 | 能力与开关、安装期望和实际状态、受管注册归属、稳定启动路径 | 用命令退出码推断面板可用，或让 UI 写外部配置 |
| `internal/workers`、各家适配器 | 协议事件、轮次状态、短期可见输出、待处理请求与最终历史 | 携带 OpenAI 等桌面展示协议，持锁等待面板或为每个字符写数据库 |
| `internal/app`、`internal/automation` | 组合服务、身份与授权、只读投影、MCP 资源及宿主协议转换 | 第二份执行策略、匿名全权本机访问、重复注册整套工具 |
| 面板视图与现有 Web 模块 | 数据适配、原位渲染、输入焦点、订阅释放、国际化 | 通过翻译文案推断状态，复制审批规则或直接依赖 Web 整页 DOM |

采用[代码风格](../../code-style.md)与质量审计的结构要求。标识和游标使用含义明确的字段，成组传递轮次定位和读取位置，外部常量只在协议边界映射。按同一变更原因集中规则，保留各入口必要校验。先写首条路径，第二个真实宿主出现后再提取共用接口。避免统一插件框架、全量事件数据库、空转发层和大而全的控制器。

只新增计划文档，当前无代码规模例外。各阶段按修改后的实体行数评估，达到 800 行检查职责，超过文件 1000 行或函数 100 行记录理由。涉及超限文件的结构拆分先说明范围、影响与验证并取得同意。

## 领域契约与验收

| 领域 | 依据与实施前需明确的变化 |
|---|---|
| 协作者 | [需求 EXEC-HARNESS-03 至 16](../../../executors/requirements.md)和[执行器设计](../../../executors/design.md)。补齐显示所需的可见输出、轮次关联、数据寿命与恢复 |
| 自动化 | [需求 AUTO-19、20 和 AUTO-HARNESS-01 至 10](../../../automation/requirements.md)、[设计](../../../automation/design.md)和[覆盖清单](../../../automation/coverage.md)。登记可见视图与操作等价关系，人工专用入口保持隔离 |
| Web 与桌面 | [需求 WEB-HARNESS-01 至 09](../../../web/requirements.md)和[Web 设计](../../../web/design.md)。对照现有时间线、管理与交互逐项验收，写明宿主差异 |
| 安装 | [需求 INST-03、33、34、41](../../../installation/requirements.md)和[安装设计](../../../installation/design.md)。交付集成资源，不分发厂商 Harness，覆盖全新安装、重启、升级和卸载 |

每个组合先完成独立原型和差异表，再更新涉及领域的需求、设计、机器契约与使用说明，随后实现。按[开发流程](../../workflow.md)、[测试设计](../../../testing/design.md)和[测试入口](../../../../tests/README.md)分别检查协议、界面、真实桌面及跨入口回归。重点覆盖正常使用中的并行任务、切换、取消、审批、断开重开和版本升级。

实现后由不继承开发对话的独立审查者依据代码、计划和验证结果检查增量。只处理有正常触发路径、明确影响和证据的问题，修复后回归与复核。工程验证、用户验收、本地提交及发布分别记录。
