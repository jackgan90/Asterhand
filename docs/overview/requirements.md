# 全局需求

## 多节点助手网络

[助手网络计划](../development/features/agent-node-network/plan.md)与[单节点多角色计划](../development/features/multi-role-system/plan.md)取代旧版一次性任务目标。正式拓扑为“单机单节点管理多个独立角色”，日常协作通过直聊与同节点/跨节点单跳角色委派完成，目标节点及目标角色拥有会话、独立工作区、记忆与执行权。既支持仅聊天的长期角色，也支持开启受控本机工具的角色。单机多实例保留为开发与跨节点协议测试基础设施。

本文定义首版范围，并保留 [原始需求](origin.md) 的追溯关系。实现支持边界见 [平台矩阵](../testing/platforms.md)，重要范围变化记录于 ADR。

## 产品目标

日常自动化扩展已实现并通过用户验收，要求见[自动化需求](../automation/requirements.md)：UI、CLI、MCP 业务结果一致并完整覆盖日常操作，允许更高效的组合与批处理；认证、秘密、加密和授权管理保留人工。本机与同组节点聊天都支持自动化，远端工作由目标助手按本机配置组织。

个人跨设备自然语言助手。每个节点都可作为长期交流对象。需要完成工作时，用户通过聊天委托目标助手。

支持在一台 Windows 上运行多套隔离开发实例，真实跨设备使用系统 Tailscale。

## 原始需求追溯

| ID | 原始需求 | 当前处理 |
|---|---|---|
| R01 | 个人 LLM 驱动的多终端助手 | 总目标，首版两机闭环 |
| R02 | Windows、MacBook、Android、iOS、Linux | Windows 完整节点；Linux 轻量验证；Mac 待实测；手机 Web |
| R03 | 单终端自然语言与本机任务 | 首版 OpenClaw + DeepSeek |
| R04 | 工具统一入口 | 文件工具与用户手动触发的本地快捷命令，其他工具后续接入 |
| R05 | 离线、上线为正常状态 | 首版必须覆盖 |
| R06 | 在线可达节点通信 | 发现 Tailnet 在线组、任一成员批准、同组直接通信 |
| R07 | 无固定中心，Linux 不必经 | 首版架构约束 |
| R08 | A 指定 B 执行 | 首版核心能力 |
| R09 | 跨节点回信 | 等待期间可继续聊天，由目标节点独立调度和回报结果 |
| R10 | 委托 coding harness | 使用目标节点已启用的编程协作者 |
| R11 | 本机命令 | 由人注册，可由本机或获准的目标助手启动，见[本地命令](../executors/local-commands.md) |
| R12 | 多仓库更新、冲突和回滚 | 后置，VCS 不预设全部为 Git |
| R13 | 自然语言精确文件搜索 | 后续增量；首版必验收为文件创建和读取 |
| R14 | Windows Everything | 可选连接器，非首版发布前置 |
| R15 | Coding harness memory manager | 后置 |
| R16 | Repository update scheduler | 后置 |
| R17 | 可配置 LLM provider | 配置边界清晰，仅 DeepSeek 为首版必测 provider |
| R18 | 默认 DeepSeek，重视速度成本 | 已确认；具体模型和版本按依赖清单验证 |
| R19 | Coding subscription 备选 | 具体 harness 接入后处理，首版无登录要求 |
| R20 | 多角色，同机或跨机 | 已纳入正式架构：单机单节点管理多角色（内置 `default` 与自定义角色），跨机按 `角色名(节点名)` 协作 |
| R21 | coder、teacher、advisor、news 等 | 支持逐角色自定义名称、简介、人设、可选模型覆盖与独立工具/记忆边界；定时巡检后置 |
| R22 | 按在线资源动态分配 | 首版明确指定节点，自动 placement 后置 |
| R23 | Skills 与 memory | 优先复用运行时，不自建同步系统 |
| R24 | 自进化、理解用户 | 长期候选经验、验证、版本发布、回滚；首版不自动修改核心 |
| R25 | 微信等通信渠道 | 后置 |
| R26 | 优先开源，减少生态绑定 | 全阶段；项目采用 [MIT License](../../LICENSE)，源码公开到 GitHub |
| R27 | 直接用运行时或薄编排层 | 已选 Asterhand 薄层 + OpenClaw |
| R28 | 先做原型，不追求大而全 | 首版范围最高优先原则 |
| R29 | 汇总 Markdown 交接材料 | 分层项目文档，持续维护 |

## 收敛后的产品与工程需求

| ID | 已确认要求 | 权威文档 |
|---|---|---|
| C01 | 项目名称 Asterhand，中文星伴 | 本文 |
| C02 | 每节点统一 Web，自然语言选择执行节点 | [Web](../web/requirements.md) |
| C03 | 跨节点对话、记忆、委派与断线补读 | [验收](../testing/acceptance.md) |
| C04 | 全新节点安装、诊断、初始化和入组 | [安装](../installation/requirements.md) |
| C05 | OpenClaw + DeepSeek 及本地 key 配置 | [助手](../assistant/requirements.md) |
| C06 | 按本机配置选择编程协作者 | [执行器](../executors/requirements.md) |
| C07 | 按主要领域分层文档，feature 强制同步 | [开发治理](../development/requirements.md) |
| C08 | 手写文件达到 800 行时评估职责，文件 1000 行、函数 100 行为软限制。超限文件可安全拆分时先确认 | [代码风格](../development/code-style.md) |
| C09 | 单 Windows 快测、两 Windows 验收、低配 Linux、无 Mac | [测试平台](../testing/platforms.md) |
| C10 | 先建立分层文档和工程规范，再按功能维护实现范围 | [项目结构与文档治理](../development/features/project-structure/plan.md) |
| C11 | 跨 NAT 可选使用 Tailscale（按需安装，不阻塞纯本地使用与启动） | [节点设计](../node/design.md) |
| C12 | 模型 provider、agent runtime 和依赖升级验证职责分离 | [模型、运行时与依赖边界](../development/features/provider-runtime-boundaries/plan.md) |
| C13 | 公共配置、目录保护和包描述通过契约分派；首版只实现 DeepSeek + OpenClaw | [提供者无关的公共流程](../development/features/provider-neutral-flows/plan.md) |

## 明确排除

每个节点以内置 `default` 角色承接原有默认助手，并支持管理多个独立角色（每节点最多 32 个活跃角色、64 个总角色）。快捷输入和会话按 `角色名(节点名)` 选择本机或同组节点上的活跃角色，支持同节点与跨节点单跳委派；定时主动巡检（Scheduler）、跨节点角色配置/记忆云同步、配对页逐角色权限矩阵与新老节点混跑兼容不在本期范围。详细边界见[助手需求](../assistant/requirements.md)、[单节点多角色计划](../development/features/multi-role-system/plan.md)和 [ADR-AST-022](../assistant/adr/022-single-node-multi-role-architecture.md)。

不自动选择目标，不提供全局调度、跨节点任务接管、全网强一致数据库、跨节点通用 DAG、A2A 兼容层、原生手机 App、微信、主动推送、全网会话同步、完整多仓库更新、自动知识发布。本地手动触发的静态脚本 DAG 作为快捷命令扩展，范围见[脚本图设计](../executors/script-graphs.md)。

不承诺外部副作用 exactly-once，不将执行节点重启解释为原进程必然续跑，不要求每个参与节点具备完整助手能力。

## 支持与完成标准

- Go 服务 + 本地 SQLite + OpenClaw + DeepSeek + 统一 Web；网络使用已有 LAN / Tailnet。
- 支持矩阵细到 OS、架构、依赖版本与能力，语言支持平台不能替代产品验证。
- 实现、工程测试、真实设备验收、用户接受、发布分别记录。
- 密钥、对话和活跃数据库保留本地，默认不跨节点复制。

## 实现范围与验收

本机三节点验证建组、非创建者审批、离线移出与重加、断线、聊天与权限。提交并推送后，两台已配置的 Windows 验收真实组网、角色长期记忆、后台 CI 和后续回信。本机功能无需 Tailscale。

手机远程登录、运行时无缝恢复、第三台设备代批和完整 Linux 助手尚未交付。支持边界见 [平台矩阵](../testing/platforms.md)，操作规程见 [人工验收](../testing/acceptance.md)。

## 产品演进顺序

[首批本机工具](../development/features/local-runtime-tools/plan.md)提供工作区文件、搜索、记忆、进度、产物及文件恢复。新增本机只读能力后，聊天中的五项文件与媒体工具均可直接访问非敏感本机路径。当前脚本、联网和媒体支持范围、默认权限及保护规则见[本机工具能力设计](../assistant/runtime-capabilities.md)，分批验收状态见[开发路线图](../development/roadmap.md)。

旧版一次性文件任务、两两配对与远端回信书签在升级时退役。跨节点入口为持续聊天和单跳委派，后台命令和编程协作者由目标节点管理。OpenClaw 负责当前助手会话。
