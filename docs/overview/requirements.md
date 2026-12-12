# 全局需求

本文定义首版范围，并保留 [原始需求](origin.md) 的追溯关系。实现支持边界见 [平台矩阵](../testing/platforms.md)，重要范围变化记录于 ADR。

## 产品目标

日常自动化扩展已实现并通过用户验收，要求见[自动化需求](../automation/requirements.md)：UI、CLI、MCP 业务结果一致并完整覆盖日常操作，允许更高效的组合与批处理；认证、秘密、加密和授权管理保留人工。本次扩展提供本机自动化和现有远端任务操作，远程脚本与远程持续聊天仍属于后续范围；内置助手已增加下文的受限本机工作区工具。

个人跨设备自然语言助手。完整节点独立运行，在线节点直接协作；用户在任意可用入口调用授权工具，观察远端任务并回答问题。

首版交付两台 Windows 的可见闭环：安装、模型配置、配对、本机和远端文件创建、断线继续、事件补读、远程问答、取消与重启对账。测试通过是工程证据，真实用户操作和文件结果是产品验收。

## 原始需求追溯

| ID | 原始需求 | 当前处理 |
|---|---|---|
| R01 | 个人 LLM 驱动的多终端助手 | 总目标，首版两机闭环 |
| R02 | Windows、MacBook、Android、iOS、Linux | Windows 完整节点；Linux 轻量验证；Mac 待实测；手机 Web |
| R03 | 单终端自然语言与本机任务 | 首版 OpenClaw + DeepSeek |
| R04 | 工具统一入口 | 文件工具与用户手动触发的本地快捷命令，其他工具后续接入 |
| R05 | 离线、上线为正常状态 | 首版必须覆盖 |
| R06 | 在线可达节点通信 | 静态配对、直接通信 |
| R07 | 无固定中心，Linux 不必经 | 首版架构约束 |
| R08 | A 指定 B 执行 | 首版核心能力 |
| R09 | 远端执行进度监控 | 首版结构化事件与 Web 任务卡片 |
| R10 | 委托 coding harness | 首版只保留接口；具体集成后置 |
| R11 | 编写与执行脚本 | Web 注册本机现有 bat/cmd/ps1，快捷输入手动启动；不开放模型调用或任意远程 shell，见[本地命令](../executors/local-commands.md) |
| R12 | 多仓库更新、冲突和回滚 | 后置，VCS 不预设全部为 Git |
| R13 | 自然语言精确文件搜索 | 后续增量；首版必验收为文件创建和读取 |
| R14 | Windows Everything | 可选连接器，非首版发布前置 |
| R15 | Coding harness memory manager | 后置 |
| R16 | Repository update scheduler | 后置 |
| R17 | 可配置 LLM provider | 配置边界清晰，仅 DeepSeek 为首版必测 provider |
| R18 | 默认 DeepSeek，重视速度成本 | 已确认；具体模型和版本按依赖清单验证 |
| R19 | Coding subscription 备选 | 具体 harness 接入后处理，首版无登录要求 |
| R20 | 多角色，同机或跨机 | 首版通用助手；角色扩展保留边界 |
| R21 | coder、teacher、advisor、news 等 | 后续按场景实现 |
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
| C03 | 真机 hello-world、断线继续和远程问答 | [验收](../testing/acceptance.md) |
| C04 | 全新节点安装、诊断、初始化和配对 | [安装](../installation/requirements.md) |
| C05 | OpenClaw + DeepSeek 及本地 key 配置 | [助手](../assistant/requirements.md) |
| C06 | 具体 coding harness 全后置，仅留接口 | [执行器](../executors/requirements.md) |
| C07 | 按主要领域分层文档，feature 强制同步 | [开发治理](../development/requirements.md) |
| C08 | 手写文件达到 800 行时评估职责，文件 1000 行、函数 100 行为软限制。超限文件可安全拆分时先确认 | [代码风格](../development/code-style.md) |
| C09 | 单 Windows 快测、两 Windows 验收、低配 Linux、无 Mac | [测试平台](../testing/platforms.md) |
| C10 | 先建立分层文档和工程规范，再按功能维护实现范围 | [项目结构与文档治理](../development/features/project-structure/plan.md) |
| C11 | 跨 NAT 可选使用 Tailscale（按需安装，不阻塞纯本地使用与启动） | [节点设计](../node/design.md) |
| C12 | 模型 provider、agent runtime 和依赖升级验证职责分离 | [模型、运行时与依赖边界](../development/features/provider-runtime-boundaries/plan.md) |
| C13 | 公共配置、目录保护和包描述通过契约分派；首版只实现 DeepSeek + OpenClaw | [提供者无关的公共流程](../development/features/provider-neutral-flows/plan.md) |

## 明确排除

[本机持续聊天](../development/features/local-node-chat/plan.md)首版只交付当前节点默认助手的文本会话、展开回复、流式/停止和持久历史；当前源码已接入，验收状态见功能验证说明。本机工作区工具按本机工具计划接入；后续 harness、代码执行、单机多节点、多角色及 `@` 远程聊天只预留边界。会话正文由所属目标节点的 harness 管理，远程访问不扩展为全网复制；详细新增需求见[助手需求](../assistant/requirements.md)。

首版不交付具体 coding harness、真实编码演示、自动节点选择、跨节点任务接管、全网强一致数据库、跨节点通用 DAG、A2A 兼容层、原生手机 App、微信、主动推送、全网会话同步、完整多仓库更新、自动知识发布。本地手动触发的静态脚本 DAG 作为快捷命令扩展，范围见[脚本图设计](../executors/script-graphs.md)。

不承诺外部副作用 exactly-once，不将执行节点重启解释为原进程必然续跑，不要求每个参与节点具备完整助手能力。

## 支持与完成标准

- Go 服务 + 本地 SQLite + OpenClaw + DeepSeek + 统一 Web；网络使用已有 LAN / Tailnet。
- 支持矩阵细到 OS、架构、依赖版本与能力，语言支持平台不能替代产品验证。
- 实现、工程测试、真实设备验收、用户接受、发布分别记录。
- 密钥、对话和活跃数据库保留本地，默认不跨节点复制。

## 实现范围与验收

主验收为 B 安装、配置并启动，A 用自然语言让 B 创建 hello-world.txt。跨 NAT 协作可选使用 Tailscale（需显式 `-InstallTailscale` 或手动准备）；纯本地能力（本机聊天、本地快捷命令、多 Harness 协作）不依赖 Tailscale 或外部网络监听。

手机远程登录、运行时无缝恢复、远端审批和完整 Linux 助手尚未交付。支持边界见 [平台矩阵](../testing/platforms.md)，操作规程见 [人工验收](../testing/acceptance.md)。

## 产品演进顺序

工具建设优先完善本机持续聊天，再评估远程持续聊天。[首批本机工具](../development/features/local-runtime-tools/plan.md)提供工作区文件、搜索、记忆、进度、产物及文件恢复。新增本机只读能力后，聊天中的五项文件与媒体工具均可直接访问非敏感本机路径。当前脚本、联网和媒体支持范围、默认权限及保护规则见[本机工具能力设计](../assistant/runtime-capabilities.md)，分批验收状态见[开发路线图](../development/roadmap.md)。

原 Web 发送 route/execute job 的方式作为兼容能力保留，长期由持续聊天工作方式替代；本批不删除入口或迁移历史。OpenClaw 是首个 adapter，公共设计保留 Hermes、DeepSeek Harness 及自定义 harness 的独立接入能力。
