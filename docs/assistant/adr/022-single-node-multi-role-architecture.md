# ADR-AST-022：单节点多角色架构、权限隔离与设置分层

- 状态：accepted（M0 八组 OpenClaw `2026.10.7` 运行时预检已全部通过，见 [M0 预检说明](../../development/features/multi-role-system/preflight.md)）
- 日期：2026-12-17
- 所属领域与需求：助手与会话、节点与权限（`R20`、`R21`、`R23`、`NODE-05`、`NODE-06`、`NODE-CHAT-01`–`03`、`AST-UX-01`–`04`、`AST-PEER-01`–`05`、`AST-TOOLS-01`–`16`）
- 替代 / 被替代记录：延续并落地 [ADR-AST-020](020-role-and-conversation-identity.md) 与 [ADR-AST-021](021-conversation-workspace.md) 的多角色演进边界

## 背景

此前 Asterhand 每个节点只发布一个默认角色（`default`），用户想在同一台设备上维护多个专精角色（如全能助手、英语老师、数学研究者），只能启动多个独立节点实例。单机多节点虽然适合开发联调，但在正式使用中重复占用进程资源、产生多个系统托盘，并争抢 Windows 全局快捷键等系统级资源。

引入单节点多角色后，若继续共用单一工作区、单一记忆库、单一工具信任清单和单一生成槽，会导致角色间记忆串扰、权限越界和长轮次阻塞；同时必须明确单 Gateway 模式下应用层隔离与操作系统进程边界的真实承诺范围。

## 决策

1. **正式形态收敛为“单机单节点 + 单节点多角色”**：
   - 每台设备运行一个 Asterhand 节点实例，统一承载设备身份、配对信任、系统托盘、全局快捷键、本地命令、编程智能体及模型/搜索凭据池。
   - 单机多节点（`dev-nodes`）明确定位为开发与跨节点协议测试基础设施。
2. **角色实体宿主权威与物理隔离**：
   - `config.json` 引入显式 `config_version`（v2）与版本化 `roles` 注册表；保留不可删除/不可归档的内置默认角色 `default`（零搬迁承接原工作区与历史数据）。
   - 新建角色分配不可变定长 ID `r_<16位小写十六进制>`（对应 OpenClaw `agentId = "role_r_<16>"`，规避 64 字符规范化截断与 Windows NTFS 大小写碰撞，删除后通过墓碑永久不复用），隔离于 `conversations/runtime-<gen>/roles/<role_id>/{workspace,file-versions}`，拥有独立 `workspace.Service` 与长期记忆。
   - 节点级保留单一 `chatmedia.Store` 共享解码配额与内容去重，以逻辑 owner 按角色隔离草稿与引用计数。
3. **三层设置、跨节点权限矩阵与自动化编辑授权**：
   - **节点级（本机设施共享）**：外观、系统入口、快捷键、设备互联、LLM Provider 与 API Key、默认模型、连接测试、联网搜索服务与密钥、本地快捷命令、编程智能体。
   - **角色级（逐角色独立）**：名称、简介、自定义人设指令、模型覆盖、2 档粗粒度工具开关（`Enabled` 开/关）、执行确认模式（`standard`/`turbo`）、专属“已始终允许”信任清单与归档状态（`Archived` 与持久化 `Tools.Enabled` 分开存储，归档期有效工具权限强制为关）。
   - **跨节点配对级**：维持设备级 `allow_chat` / `allow_execute` / `allow_approve`；实际能力遵循严格 4 行矩阵——`allow_chat` 关则拒绝；角色 `Enabled` 关（或归档）则零工具；角色 `Enabled` 开且 `allow_execute` 关则保留既有受限长期记忆工具；两者皆开则按目标角色自身 `standard`/`turbo` 与信任规则执行。撤权遵循分级契约：仅关闭 `allow_approve` 只撤销远端审批资格并保留本机待批票据与执行授权；关闭 `allow_execute` 或 `allow_chat`/解除配对则遍历全部受影响角色工作区撤销对应执行授权与待批票据。
   - **自动化防间接提权与编辑授权**：Web 人工创建角色默认开启工具；CLI/MCP `roles_create` 与自动化草稿提交固定默认关闭工具；CLI/MCP `roles_archive` 可归档非默认角色但恢复 `Tools.Enabled == true` 的角色返回 `human_required`；修改工具开启角色的 `persona` 或 `model_override` 需同时具备 `edit` + `execute` 授权（且在 `Config.Manager.Update` 锁内复核最新工具状态）；草稿提交延续原自动化主体授权边界，不借 Web 编辑器提升为 `human:web` 身份。
4. **单 Gateway 多 Agent（`agents.entries`）+ 逐角色并发 + 全路径 L1 静态配置门禁**：
   - 首选单受管 OpenClaw Gateway，使用锁定版 `2026.10.7` 现行 `agents.ownership: "explicit"`、`agents.defaults.systemAgent` 与 `agents.entries` 配置契约，配合宿主绑定 5 类请求私有桥（含 `GatewayEpoch`）与按角色隔离的 `conversation` 并发槽（配节点级公平并发上限）。
   - 静态配置变更（建角色、归档/恢复/删除、切模型覆盖、开关工具、改节点默认模型/密钥）初版采用 **全路径 L1 保守门禁**：通过节点级 `configuring` 屏障统一拦截新轮次、会话创建、历史预热（`PrepareRead`）、连接查询（`connection`/`connect`）、标题回填与异步启动发布，在锁外排空并停止旧 Gateway，发布前复验代次。角色名称/简介/人设/执行模式/信任清单/搜索源保持按角色热生效；配对分级撤权不依赖 L1 重启即时生效。
   - 仅当 M0 8 组硬性预检证明单 Gateway 在工具身份绑定、原生能力隔离或归档只读上存在不可绕过缺陷时，降级为“单 Asterhand 节点按角色托管独立运行时进程”，产品与协议契约保持不变。
5. **归档权限边界与可恢复分阶段删除**：
   - **归档不扩大跨节点授权**：归档角色在运行时保留只读可识别映射（禁生成、禁工具），本机用户可只读查看历史、图片、结果与受本机授权的工作区文件；原配对对端**严禁访问工作区文件、版本与目录**，仅可在本配对仍有权访问的原会话内只读查看历史、图片、结果并更新自身已读位置。归档期禁止自动写回 `IDENTITY.md`，会话以独立 `role_archived` 标志区分于 `access_closed` 并锁定输入。
   - **可恢复删除**：彻底删除仅限本机 Web 人工操作已归档非默认角色，先持久化 `deleting` 拦截新读写与新引用、再排空已有内部引用（`replyBookmark`/`chat-watch`/标题/回填）、随后经 L1 停运清理原生 Agent 数据与受验工作区目录、在单个 SQLite 事务内清理宿主元数据及存量重建后的媒体引用账本并将归零对象登记至 `chat_media_gc`（事务提交后幂等物理回收，保守保留未核实归属的旧对象），最终保留最小永久墓碑。
6. **统一 `TurnOrigin`、持久委派关系与 Peer Protocol v3**：
   - 引入显式 `TurnOrigin{Kind, NodeID, RoleID, PairSource, Depth}` 取代凭 `Source == ""` 推断本机全权，本机与跨节点统一落实 `delegation_depth = 1` 单跳限制；目标会话持久化不可变委派关系用于续聊鉴权；本机人类在委派会话接续发言后（`Depth=0, Kind=human`）自动关闭该会话的模型委派续写以防上下文间接回流；本机回信轮询脱离 `PeerListen` 独立运行。
   - 全界面对象统一采用 `角色名(节点名)` 格式；分离活跃目录、经授权的历史目标索引与历史名称摘要；快捷输入通过 SQLite 独立本地偏好持久化 `last_local_role_id`。
   - 按全节点停机同步升级设计，Peer Protocol 升级为 `v3`（不清空既有 `PeerListen`）；单节点 `inbox` 与 `pending_approvals` 支持 `Target.Role == ""` 聚合（严格保持 `resp.Target == r.Target` 且内层条目 `Node == r.Target.Node`），桌面跨设备审批总览采用独立视图/动作本地汇总已核验的各节点结果。

## 安全边界与承诺范围

- 本架构在应用层严格隔离各角色的工作区根、文件版本库、长期记忆索引、会话归属、执行模式、信任清单与审批票据。
- 单 Gateway 属于同一可信个人操作边界；在 Windows 上，受限脚本使用 `WRITE_RESTRICTED`，提权脚本使用当前用户的 `OrdinaryToken`，且本地快捷命令、编程协作者与宿主机非敏感只读能力属于节点共享能力——本方案**不宣称**为同机多个相互敌对 OS 主体提供内核级进程/用户隔离。

## 备选与后果

- **备选 A：初版直接实现 L2 Gateway 懒重启**
  - 缺点：连接轮询、历史预热与新消息 `ensure()` 均可触发指纹替换，若无双代配置状态机极易中断在途轮次。初版采用全路径 L1 门禁稳妥落地，热更新已覆盖全部高频编辑操作。
- **备选 B：彻底删除角色时保留脱壳历史标题**
  - 缺点：正文权威在 OpenClaw 原生存储，保留脱壳元数据只会产生永久不可读的死会话；只读保留历史由“归档”完整承担，彻底删除应干净清理原生与宿主数据。
- **后果与限制**：
  - 静态配置变更在同节点其他角色忙碌时返回结构化 `busy`（列出忙碌角色名），需待其完成或停止后再提交。
  - 定时主动巡检（Scheduler）明确留待后续版本挂载至 `(node_id, role_id)`。

## 验证与关联

- 功能计划：[multi-role-system/plan.md](../../development/features/multi-role-system/plan.md)
- 关联决策：[ADR-AST-020](020-role-and-conversation-identity.md)、[ADR-AST-021](021-conversation-workspace.md)、[ADR-AST-023](023-host-runtime-role-metadata-sync.md)
- 必过前置验证：M0 8 组预检（锁定版 OpenClaw `2026.10.7` 的 `agents.entries`、沙箱路由、禁用混跑、工具调用身份、并发淘汰、身份解析与归档删除）。
