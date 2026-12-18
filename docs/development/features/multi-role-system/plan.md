# 单节点多角色系统（Multi-Role System）功能计划

## 基本信息

- **功能名称**：`multi-role-system`（单节点多角色系统）
- **目标与用户价值**：将 Asterhand 正式架构从“单节点单助手”演进为“单机单节点管理多个独立角色”。每个角色拥有独立的人格设定、长期记忆、工作区目录、可选模型覆盖与执行权限/信任边界，用户可在同一台机器上同时维护“全能助手”“英语老师”“数学研究者”等专精角色而无需启动多个节点实例（消除内存、端口与全局快捷键争抢）。跨端交互对象统一采用 `角色名(节点名)` 表达，支持同节点及跨节点角色单跳委派，并通过适配器层三方基线条件 CAS 机制防止宿主角色元数据与后端运行时私有文件漂移。
- **状态及实施授权范围**：**已完成 M0 原生预检（见 [M0 预检说明](preflight.md)）、M1–M4 实现、领域文档同步、工程验证、独立审查收敛与本机用户验收；双台 Windows 实机跨节点多角色委派/审批及全新安装专项留待后续验证**。推送与 Release 发布另行授权。
- **关联 Rxx / Cxx / 领域需求 ID**：
  - 全局需求：`R20`（同机或跨机多角色）、`R21`（专精角色）、`R23`（本地隔离记忆）、`C02`、`C03`、`C05`、`C12`、`C13`
  - 节点与权限：`NODE-05`、`NODE-06`、`NODE-NET-03`、`NODE-CHAT-01`–`03`、`NODE-TOOLS-01`
  - 助手与会话：`AST-UX-01`–`04`、`AST-PEER-01`–`05`、`AST-CHAT-01`–`12`、`AST-PROMPT-01`、`AST-TOOLS-01`–`16`
  - 自动化：`AUTO-PEER-01`、`AST-AUTO-01`–`02`、`NODE-AUTO-01`–`02`
- **相关领域 requirements / design 链接**：
  - [全局需求](../../../overview/requirements.md) · [全局设计](../../../overview/design.md)
  - [助手需求](../../../assistant/requirements.md) · [助手设计](../../../assistant/design.md) · [持续会话设计](../../../assistant/conversations.md) · [本机工具能力设计](../../../assistant/runtime-capabilities.md)
  - [节点需求](../../../node/requirements.md) · [节点设计](../../../node/design.md)
  - [Web 设计](../../../web/design.md)
  - [自动化覆盖清单](../../../automation/coverage.md)
- **关联 ADR**：
  - [ADR-AST-020：角色、发言者与会话归属](../../../assistant/adr/020-role-and-conversation-identity.md)（沿用与落地）
  - [ADR-AST-021：快捷输入、会话和跨节点人工确认](../../../assistant/adr/021-conversation-workspace.md)（沿用与扩展）
  - [ADR-AST-022：单节点多角色架构、权限隔离与设置分层](../../../assistant/adr/022-single-node-multi-role-architecture.md)（新增，accepted）
  - [ADR-AST-023：宿主权威与运行时适配器角色元数据防漂移同步契约](../../../assistant/adr/023-host-runtime-role-metadata-sync.md)（新增，accepted）

---

## 一、范围与产品边界

### 1.1 本次实现范围

1. **角色注册表与数据模型**：
   - 宿主 `config.json` 引入显式 `config_version`（v2）与版本化 `roles` 注册表（内置不可删除/不可归档的默认角色 `default`，承接原有“助手”）。
   - 初版角色属性：`role_id`（不可变，`default` 或定长 `r_<16位小写十六进制>`）、`name`（同节点活跃角色不区分大小写唯一，过滤格式与控制字符）、`description`（简介/专精）、`persona`（自定义角色指令）、`model_override`（可选，覆盖节点默认模型）、`tools`（逐角色独立的 2 档粗粒度开关：`Enabled` 开/关 + `standard`/`turbo` 执行模式与专属信任清单）、`archived`（归档状态）。
   - 物理工作区与版本库按角色完全隔离：`default` 沿用原有目录，新建角色隔离在 `conversations/runtime-<gen>/roles/<role_id>/{workspace,file-versions}`。
2. **设置体系重构（节点级 / 角色级 / 配对级）**：
   - 节点级（本机设施共享）：设备名、语言、主题、桌面图标、开机自启、全局快捷键、设备互联与配对、LLM Provider 与 API Key 池、节点默认模型、测试连接（Probe）、联网搜索服务与密钥、本地快捷命令、编程智能体、生图服务。
   - 角色级（逐角色独立）：角色基础属性与人设、模型覆盖、工具总开关、执行模式（按需询问 / 极速免审）、该角色专属“已始终允许”信任清单、独立工作区与记忆。
   - 配对级（设备互联）：保持设备级开关（`allow_chat` / `allow_execute` / `allow_approve`），有效能力遵循明确的 4 行权限矩阵与 5 行分级撤权契约。
   - Web 设置弹窗调整为 6 个分页：`通用`、`角色`（新增）、`模型与服务`（原「助手」演进）、`快捷输入`、`编程智能体`、`关于`。
3. **单 Gateway 多 Agent 运行时与逐角色并发**：
   - 单受管 OpenClaw Gateway 采用锁定版 `2026.10.7` 现行配置契约（`agents.ownership: "explicit"`、`agents.defaults.systemAgent`、`agents.entries`）托管多角色（经 M0 8 组硬性预检验实；保留每角色独立运行时作为 M0 阻塞降级预案）。
   - Go 侧维护逐角色 `workspace.Service`、宿主绑定的 5 类请求私有桥（含 `GatewayEpoch`）、逐角色并发槽 `roleSlot` 与节点级公平并发额度；Gateway 静态配置变更采用全路径 **L1 保守门禁**，角色普通元数据与信任规则按角色热生效。
4. **宿主 ↔ 后端运行时角色元数据防漂移同步（适配器层）**：
   - 运行时适配层抽象后端无关的 `RoleMetadataAdapter` 窄接口（含类型化基线 `NameBaseline`、类型化目标 `NameTarget` 与带 `expected SourceVersion` 的条件 CAS 写回），初版覆盖 `name` 字段。
   - OpenClaw 适配器精确解析与写回 `IDENTITY.md`（兼容锁定版原生 `- Name:`、`- **Name:**`、双行模板占位符及原生解析行为对齐），通过 `workspace` 内部宿主专用窄接口实现（工具关闭时仍可合法维护且复用路径安全、独占锁与版本前像）。
   - 统一经 `ReconcileRoleMetadata` 区分 `auto_reconcile`、`adopt_backend` 与 `keep_host` 三类操作；检测到后端改名或冲突时执行**显式人工确认（选项 A）**，绝不静默覆盖宿主配置。
5. **Peer Protocol v3 与同节点角色单跳委派**：
   - 升级要求为**全节点停机同步升级，无新老节点混跑**，保证旧版本停机升级后数据零丢失（含升级中断后的幂等续升）。
   - Peer Protocol 升级为 `v3`：`/v1/info` 下发节点活跃角色目录与 `roles_revision`；单节点 `inbox` 与 `pending_approvals` 支持 `Target.Role == ""` 聚合（保留 `resp.Target == r.Target` 强校验并校验内层精确条目），桌面跨设备审批总览采用独立视图/动作在本地汇总已校验的各节点结果。
   - 纳入**同节点角色间单跳委派**：以统一 `TurnOrigin{Kind, NodeID, RoleID, PairSource, Depth}` 表达来源，本机与跨节点统一落实 `delegation_depth = 1` 单跳限制、持久化不可变委派关系、独立于 `PeerListen` 的本地回信恢复，以及明确的人工后续追问边界。
6. **交互规范切换为 `角色名(节点名)` 与快捷输入记忆**：
   - 全界面所有对话对象展示统一为 `角色名(节点名)`；分离活跃角色目录与经授权的历史目标索引，确保归档历史可发现、只读且不混入 `@` 发送菜单。
   - 快捷输入通过 SQLite 独立本地偏好持久化 `last_local_role_id`（带 5 级选择优先级与串行修订），呼出空白快捷输入时自动定位上次选中的本机活跃角色。
7. **CLI / MCP 自动化一致性与防间接提权**：
   - 新增 `roles_list`、`roles_get`、`roles_create`、`roles_patch`、`roles_archive` 公共操作并明确完整的授权/收据/批处理矩阵；解除 `conversations_*`、`node_chat_*` 对 `role_id="default"` 的硬编码；多工作区读写/恢复继续要求精确工作区身份鉴权；草稿提交延续原自动化主体授权边界。

### 1.2 明确非目标

- 不做定时主动巡检 / 自主调度器（Scheduler，留待下一期独立 feature 挂载至 `(node_id, role_id)`）。
- 不做跨节点角色配置或记忆的云端同步与中心注册表。
- 不做配对页逐角色权限矩阵与单角色细粒度子工具开关矩阵。
- 不做新老版本节点混跑兼容或在线热升级。
- 不宣称单 Gateway 或 Windows `WRITE_RESTRICTED` / `OrdinaryToken` 提供多个相互敌对 OS 主体间的内核级隔离（见 [ADR-AST-022](../../../assistant/adr/022-single-node-multi-role-architecture.md)）。

---

## 二、详细技术设计

### 2.1 数据模型、修订分层与无损升级迁移

#### 角色配置与显式版本（`internal/config/roles.go`）

`Config` 顶层变更：
- 新增 `ConfigVersion int`（旧配置缺省视为 `1`，多角色迁移后置为 `2`）。禁止以 `len(Roles) == 0` 作为唯一迁移触发条件；若 `ConfigVersion >= 2` 且 `len(Roles) == 0` 或缺少 `default` 角色，直接返回配置损坏错误，绝不静默重造一套默认授权。
- 新增 `WebSearch WebSearchPolicy`（由原 `LocalTools.WebSearch` 提升至节点级，`/api/settings` 统一脱敏，不暴露内部 `CredentialRefs`；切换搜索密钥时通知全部已打开角色 `workspace.Service` 并等待全部旧密钥读取者排空后再回收旧凭据）。
- 新增 `Roles []RoleConfig` 与 `RolesRevision string`。
- 原 `LocalTools LocalToolPolicy` 仅在 `ConfigVersion < 2` 迁移路径读取，迁移后置空且 `v2` 的 `normalize()` 不再重新初始化旧 `LocalTools`。
- `Config.Get()` 与 `saveLocked()` 必须深复制 `Roles` 切片、每个角色的 `Tools.TrustRules` 及 `WebSearch.CredentialRefs`；`settings_api.go` 与 `automation_settings.go` 的局部更新必须保留最新 `Roles`、`RolesRevision` 与 `WebSearch`。
- **严禁清空既有网络监听**：`config.go` 中旧版 `PeerProtocol < 2` 清空 `PeerListen`/`Endpoint` 的迁移分支保持 `< 2` 不变，升级至 `PeerProtocol = 3` 完整保留原有 `PeerListen` 与 `Endpoint`。

`RoleConfig` 核心字段：

| 字段 | 类型 | 约束与语义 |
|---|---|---|
| `ID` | `string` | 不可变稳定 ID。内置默认角色固定 `"default"`；新建角色固定生成 `r_<16位小写十六进制>`（匹配 `^r_[0-9a-f]{16}$`，对应 OpenClaw `agentId = "role_r_<16>"` 仅 23 字符，规避 64 字符截断与 Windows NTFS 大小写冲突；生成时校验不与现有角色及永久删除墓碑重复，永不复用） |
| `Name` | `string` | 1–40 Unicode 字符，去首尾空白，禁止控制字符、换行、双向文本控制符（Bidi）、会被 OpenClaw 原生解析器剥离的首尾 Markdown 强调语法（如 `_name_`、`*name*`、`[x](y)`、反引号）以及锁定版原生占位词归一化值（如 `not set yet`、`pick something you like` 等）；同节点**活跃**角色不区分大小写唯一。当 `default` 处于 `NameDefault=true` 时，保留内置各语言默认显示名（`助手` / `Assistant`）不被其他活跃角色占用（创建、改名、恢复、采纳后端名统一校验），避免切换语言产生重名碰撞 |
| `NameDefault` | `bool` | 仅 `default` 角色在用户手动命名或采纳后端名之前为 `true`；界面随语言展示默认译文，切换语言不改写 `Role.Name`、不触发 `IDENTITY.md` 写回或任何修订变更 |
| `Description` | `string` | 可选，最多 200 字符（去控制字符与 Bidi 字符），用于 `@` 列表副标题与 `nodes_list` 提示 |
| `Persona` | `string` | 可选，最多 4096 UTF-8 字节，用户维护的角色行为指令，结构化注入系统提示词，独立于原生 `SOUL.md` |
| `ModelOverride` | `string` | 可选；空值继承节点 `Config.LLM.Model`，非空须通过当前节点 `Config.LLM.Provider` 校验（禁止借字段传端点、凭据或自定义运行时参数） |
| `Tools` | `RoleToolPolicy` | 逐角色独立：`Enabled`（Web 人工创建默认 `true`，CLI/MCP `roles_create` 与自动化草稿提交默认 `false`）、`Revision`、`ExecutionMode`（`standard`\|`turbo`）、`TrustRevision`、`TrustRules` |
| `Archived` | `bool` | 归档标志（与 `Tools.Enabled` 独立存储：归档期间有效工具权限强制为关，原 `Tools.Enabled` 保留供恢复）；`default` 角色禁止归档或删除 |
| `Revision` | `string` | 角色普通属性（名称、简介、人设、模型、归档状态）的 CAS 修订号 |
| `CreatedAt` / `UpdatedAt` / `ArchivedAt` | `string` | RFC3339Nano UTC |

容量护栏：单节点最多 **32 个活跃角色**、最多 **64 个总角色（含已归档）**。

#### 修订号职责矩阵

| 修订字段 | 变化触发条件 | 所属存储 |
|---|---|---|
| `nodeSettingsRevision` | 节点名称、默认模型/运行时、访问/监听地址 | `config.json`（计算值） |
| `RolesRevision` | 角色增删、归档/恢复、名称或简介变化（驱动 `peerSync` 与目录刷新） | `config.json` |
| `Role.Revision` | 单个角色普通属性变化 | `config.json` |
| `Role.Tools.Revision` | 单个角色工具总开关变化 | `config.json` |
| `Role.Tools.TrustRevision` | 单个角色执行模式（`standard`/`turbo`）或信任规则变化 | `config.json` |
| `WebSearch.Revision` | 节点级联网搜索源/端点/密钥变化 | `config.json` |
| `MetadataSync.Revision` | 单个角色元数据观察状态或基线变化 | SQLite `role-sync` |
| `UIPref.Revision` | 快捷输入 `last_local_role_id` 变化 | SQLite `ui-pref` |
| `GatewayEpoch` | 受管 OpenClaw Gateway 进程实例生命周期代次 | 进程内存 |

#### 存量无损升级迁移（停机升级 + 中断可恢复）

1. **`config.json`（v1 → v2）**：
   - `ConfigVersion < 2` 时原子迁移：创建 `default` 角色（承接原 `LocalTools` 的 `Enabled`/`Revision`/`ExecutionMode`/`TrustRevision`/`TrustRules`），提升 `LocalTools.WebSearch` 至 `Config.WebSearch`，置空旧 `LocalTools`，设置 `ConfigVersion = 2` 与 `PeerProtocol = 3`（保留原有 `PeerListen`/`Endpoint`），原子写盘。
   - 支持升级中断续升：`config.json` 升级与 SQLite 升级、首次元数据基线核对相互独立幂等。
2. **目录零搬迁**：
   - `default` 角色沿用 `<Home>/conversations/runtime-<gen>/workspace` 与 `file-versions`，`workspace_id` 保持 `Digest(nodeID + ":" + gen)[:32]`；
   - 新角色位于 `<Home>/conversations/runtime-<gen>/roles/<role_id>/workspace` 与 `file-versions`，`workspace_id = Digest(nodeID + ":" + gen + ":" + role_id)[:32]`。
3. **SQLite Schema v6 → v7（`internal/store/upgrade.go`）**：
   - 归一化 `records` 中旧 `chat-conversation`、`chat-turn`、`chat-intent` 缺失 `role_id` 的条目为 `"default"`；
   - `chat-watch`（`chatWork`）：在结构体新增独立 `RoleID` 字段（存量回填 `"default"`），**保留原 `Target`（命令/Worker 业务标识）不被覆盖**；
   - `chat-reply`（旧 `replyBookmark` → 新双端点书签）显式字段迁移映射（保留原书签 ID 与去重标识，未知发送只按原操作核对不重派）：

| 新双端点书签字段 | 旧 `chat-reply` 来源 |
|---|---|
| `SourceTarget` | `{Node: local_node_id, Role: "default"}` |
| `SourceConversation` / `SourceTurn` | `Conversation` / `Turn` |
| `DestinationTarget` | `{Node: Node, Role: "default"}` |
| `DestinationConversation` / `DestinationOperation` | `Query.Conversation` / `Query.Operation` |
| `TransportKind` | `"peer"` |
| `PairBinding` | `Pair` |
| `DestinationNodeName` | `Name`（保留为目标节点名称快照，避免升级后在途回信失去原展示名） |
| `Answered` / `After` | `Query.Answered` / `Query.After` |

   - **存量媒体引用账本与安全回收（防止跨角色共享内容哈希误删旧图）**：新增 SQLite 媒体引用账本表（按 `role_id, conversation_id, image_id, object_hash` 记录归属）及待回收表 `chat_media_gc`；v7 升级时结合既有会话、轮次元数据与文件系统 `conversations/images/turns/`、`refs/` 重建存量 `default` 角色引用，对无法可靠确认归属的旧 `objects/<hash>` 保守标记保留（核对前禁止回收）；后续写入同步维护账本，彻底删除角色时在 SQLite 事务内删引用并持久化待清理 `refs/`/`turns/` 定位信息与归零对象到 `chat_media_gc`，事务提交后再执行可重试的物理文件清理（GC 实际删底层对象前必须复核该哈希未重新获得有效引用，并与同哈希新写入串行处理）。

   - `chat_activity`、`chat_notice` 新增 `role_id TEXT NOT NULL DEFAULT ''` 列，迁移事务内显式回填存量行为 `'default'`；此后所有写入（`noteChatActivity`、`chat_results.go` 后台结果插入、回信事务、`MarkChatRead`）必须从权威 `conversation.Target.Role` 传入非空 `role_id`（拒绝空值），`MarkChatRead` 校验 `(conversation, reader, role_id)`；新增索引 `CREATE INDEX IF NOT EXISTS chat_unread_by_role ON chat_notice(reader, role_id, at DESC, conversation) WHERE seq > read_seq;`。
   - 新增持久化记录类别：`role-sync`（元数据同步状态）、`role-delete`（删除状态机与永久墓碑）、`ui-pref`（快捷输入 `last_local_role_id`）。
   - 完整保留既有 `peer` 配对记录，仅清理不含 `roles` 的旧 v2 `peer-info` 缓存，启动后由 `peerSync` 按 v3 自动刷新。

---

### 2.2 角色生命周期：创建、编辑、归档与可恢复删除

| 阶段 | 行为与不变量 |
|---|---|
| **创建** | 校验活跃/总数量上限、名称合法性与唯一性；生成定长 `r_<16 hex>` ID（校验不冲突现存角色与删除墓碑）与初始 `Tools.Revision`；Web 人工创建默认 `Tools.Enabled = true`，CLI/MCP `roles_create` 及自动化提交草稿固定 `Tools.Enabled = false`。通过全路径 **L1 静态配置门禁**后，创建角色工作区、初始化原生模板并写入初始 `IDENTITY.md` 名称基线（`Kind=literal`），原子保存配置与自动化发布结果（含 `role_id` 与 `role_revision` 供未知结果恢复），触发 `peerSync` 与桌面刷新。 |
| **编辑普通属性** | 校验 `expected_revision`；`roles_patch` 使用严格字段白名单（`name`、`description`、`persona`、`model_override`），在 `Config.Manager.Update` 锁内重新核验最新 `Tools.Enabled` 与归档/删除状态。仅修改 `name`/`description`/`persona` **零 Gateway 重启**；改名检查唯一性后统一调用 `ReconcileRoleMetadata(auto_reconcile)`（见 §2.5）；若角色存在未决 `backend_changed`/`conflict`，CLI/MCP `roles_patch` 修改 `name` 返回 `human_required`（防绕过人工同步裁决）。修改 `model_override` 需通过 **L1 静态配置门禁**。 |
| **归档（停用）** | 仅非 `default` 角色。通过 **L1 静态配置门禁**后置 `Archived = true`（保留原 `Tools.Enabled` 字段不改动，但归档期有效工具权限强制为关），立即撤回该角色全部待审批票据、从活跃目录与 `/v1/info` 移除、拒绝新 `prepare`/`enqueue`/`submit`/委派与工具调用。运行时保留只读可识别映射（经 M0-8 验证），会话投影新增独立 `role_archived: true`（与配对 `access_closed` 解耦），前端 `conversationAccess.locked()` 据此锁定输入。归档期禁止自动写回 `IDENTITY.md`（打开详情仅可只读检测偏移，恢复后再对账）。详细权限隔离见下表。若 `last_local_role_id` 指向该角色，快捷输入自动回退 `default`。 |
| **恢复（取消归档）** | 校验活跃上限、名称唯一性与 `role-delete` 非删除中；在 `Config.Manager.Update` 锁内复查最新 `Tools.Enabled`（若 `Tools.Enabled == true`，CLI/MCP 返回 `human_required`，仅本机 Web 人工可恢复）；通过 **L1 静态配置门禁**后置 `Archived = false`（完整保留原工具策略与信任清单）并触发一次只读元数据核对。 |
| **彻底删除（人工例外，分阶段可恢复状态机）** | 仅限本机 Web 人工删除**已归档且非 `default`** 的角色，需二次确认。采用持久化状态机 `archived → deleting → native_data_removed → host_data_removed → deleted`（进度存 SQLite `role-delete`），**严格按先排空内部引用再停运清理的顺序执行**：<br>1. 持久化进入 `deleting`，立即拒绝一切新外部读写、恢复、改名与新引用；<br>2. **排空已有内部引用**：允许已登记的 `replyBookmark`（含本机/跨节点回信读取原轮次与结果）、`chat-watch`、标题总结、历史回填与图片生成完成或写入明确终结状态，避免先禁读导致回信死锁；<br>3. 通过 **L1 门禁**停止受管运行时，由适配器清理该 Agent 的全部原生会话索引、transcript、记忆索引及宿主校验后的 `roles/<role_id>/` 目录（防御 junction/reparse point 越界），推进至 `native_data_removed`；<br>4. 在**单个 SQLite 事务**内删除该角色拥有的 `chat-conversation`、`chat-turn`、`chat-intent`、`chat_activity`、`chat_notice`、`chat_results`、`chat-peer-owner`、`role-sync` 及媒体引用账本行，并将引用归零（且非旧版保守保留）的底层对象哈希登记至 `chat_media_gc`，推进至 `host_data_removed`；事务提交后再幂等可重试地物理清理对应 `refs/`、`turns/` 与 `chat_media_gc` 中的底层对象文件（崩溃续删绝不会二次递减或误删其他角色共享图片）；<br>5. 从 `config.json` 移除条目、保留最小永久墓碑记录（`deleted`，供旧操作核对返回 `role_deleted` 且永不复用 ID）。其他角色已收到的委派回信、对端历史与自动化幂等收据不级联删除。 |

#### 归档角色的本机与远端访问权限表（严禁扩大跨节点授权）

| 归档后的能力 | 本机用户 | 原配对对端（每次读取重验配对、`allow_chat` 与会话归属） |
|---|---|---|
| 历史、消息全文、所属图片、已有后台结果 | 允许（只读） | 仅限本配对仍有权访问的会话（只读；重配不继承） |
| 更新已读位置（`mark_read`） | 允许 | 仅限自身 reader |
| 工作区文件、版本及目录 | 仅经本机授权只读 | **严禁访问** |
| 发起新轮次、工具调用、自动写回 `IDENTITY.md` | **禁止** | **禁止** |
| 已独立启动的后台工作补写结果 | 允许内部完成 | 仅可查看所属会话结果 |

---

### 2.3 单 Gateway 多 Agent 运行时、5 类私有桥安全与全路径 L1 门禁

#### OpenClaw `2026.10.7` 配置结构（`agents.entries`）

正式配置采用锁定版 `2026.10.7` 现行结构（不采用已标为旧配置的 `agents.list`）：

```json
{
  "agents": {
    "ownership": "explicit",
    "defaults": {
      "model": "deepseek/<node-default-model>",
      "systemAgent": { "agentId": "main" },
      "models": {
        "deepseek/<model-1>": { "agentRuntime": { "id": "openclaw" } },
        "deepseek/<model-2>": { "agentRuntime": { "id": "openclaw" } }
      }
    },
    "entries": {
      "main": {
        "workspace": "<default-workspace>",
        "model": "deepseek/<default-role-effective-model>"
      },
      "role_r_0123456789abcdef": {
        "workspace": "<role-workspace>",
        "model": "deepseek/<role-effective-model>"
      }
    }
  }
}
```

- `agents.defaults.models` 自动登记节点默认模型与全部活跃角色覆盖模型的去重并集。
- `role-map.json` 与 `GatewayEpoch` 不可变绑定，随每次受控启动原子发布；同步更新 `workspaceplugin/openclaw.plugin.json` 与 `promptplugin/openclaw.plugin.json` 的配置 Schema（均含 `additionalProperties: false`）。

#### 宿主绑定私有桥（5 类请求分类）与四层权限边界

Go 私有桥维护由宿主显式建立的 `RuntimeTurnBinding{GatewayEpoch, RoleID, AgentID, WorkspaceID, ConversationID, RunID, PolicyRevision}`，所有桥请求严格分为五类，**未知角色、过期 `GatewayEpoch` 或绑定失配一律拒绝，禁止回退 `default`**：

| 请求类别 | 必要绑定与校验规则 |
|---|---|
| 1. Bootstrap 读取 | 宿主按 `WorkspaceID` 预登记的只读绑定，仅开放规定的原生引导文件读取，与模型工具准入完全隔离 |
| 2. `chat/policy`、`chat/results` | 必须命中精确有效的 `(GatewayEpoch, RoleID, ConversationID, RunID)` 轮次绑定 |
| 3. `register`、合法的首次 `begin` | 命中精确有效轮次绑定，并原子建立 `(GatewayEpoch, AgentID, RunID, CallID)` 工具调用身份 |
| 4. `acquire`、文件读写、脚本、联网、媒体、平台工具 | 必须命中已登记调用的完整 `(CallID, RoleID, RunID, PolicyRevision, WorkspaceID)` |
| 5. `seal`、`end`、`cancel` | 必须命中原批次或原调用的完整所属关系；**`seal` 逐项复核归属与当前最新权限**，撤权后允许清理但严禁借封存准入任何新执行 |

- JS 插件工具执行身份：按角色隔离 `fileClient`、`memoryFiles`、`coordinator` 与 `registerAgentWorkspaceAccess(wsDir, ...)`；协调器内存登记键与桥请求信封绑定 `gateway_epoch + agent_id + run_id + native_tool_call_id`（M0-5 验证具上下文的工具工厂，绝不遍历队列盲配 `nativeID`），而持久化/投影的工具操作 ID 保持跨重启稳定的 `sha256(run_id:native_tool_call_id)` 以与 `timeline.mjs` 历史富化及前端实时→历史去重保持一致；`memory_search` 显式传入当前绑定 `agentId`。
- 四层职责：① Gateway Agent 静态配置（对工具关闭或归档角色声明 `tools.deny: ["*"]`）；② `before_prompt_build` 按精确轮次绑定收缩 `toolsAllow`；③ Go 私有桥做全部副作用最终授权；④ `llm_input` 仅负责观察核对与诊断证据。
- 跨节点有效权限 4 行矩阵：

| 目标角色 `Tools.Enabled`（未归档） | 配对 `allow_chat` | 配对 `allow_execute` | 实际有效能力 |
|---|---|---|---|
| 关 | 开 | 任意 | 仅聊天，模型零工具 |
| 开 | 开 | 关 | 聊天 + 既有受限记忆工具（`memory_search`/`memory_get` 与受限 `MEMORY.md`/`USER.md`/`memory/*.md`） |
| 开 | 开 | 开 | 该角色完整工具集，遵守该角色自身的 `standard`/`turbo` 模式与专属信任清单 |
| 任意 | 关 | 任意 | 拒绝该配对的全部聊天请求 |

#### 全路径 L1 保守门禁与分级撤权

- **热生效变更（零 Gateway 重启）**：角色 `name`、`description`、`persona`、`execution_mode`、`trust_rules`、元数据同步对齐、节点 `web_search`、节点 `name`/`locale`/`theme`。
- **静态配置变更（触发全路径 L1 门禁）**：创建角色、归档/恢复/彻底删除角色、修改角色 `model_override` 或 `tools.enabled`、修改节点默认模型/Provider/API Key。
- **全路径 `configuring` 门禁状态与严格锁序**：
  1. 原子置位节点级 `configuring` 屏障，**统一拦截所有 Gateway 进程获取与启动路径**：新轮次、会话创建、`PrepareRead` 历史预热、`connection`/`connect` 状态查询、标题回填、以及新的异步启动发布（仅允许已登记调用的清理回调与终结收尾完成）；
  2. 检查全节点无任何活跃/提交中/未对账轮次、无创建中会话与待发队列、各受影响工作区无在途调用/未排空桥操作、无运行中启动任务；任一不满足即释放 `configuring` 并返回结构化 `busy`（列出忙碌角色列表，保留前端表单）；
  3. **在释放 `workspaceMu`、角色槽锁和配置写锁之后**停止旧 Gateway 并等待 `chatProcess.close()` 与工作区排空（防重入死锁）；`runStartup()` 发布进程前复验 `GatewayEpoch`/配置代次，过期启动结果直接关闭；
  4. 执行配置 CAS 写盘与新静态配置发布（停止失败或配置 CAS 失败时回滚屏障并报告明确状态；配置已发布但后续冷启动失败时，保留新配置与可诊断启动错误，由下一次请求重试冷启动）；
  5. 清除 `configuring` 屏障，恢复全部入口按需冷启动新 Gateway。
- **配对分级撤权（不等待 L1 重启，即时生效）**：

| 撤权操作 | 精确行为 |
|---|---|
| 仅关闭 `allow_approve` | 立即撤销该对端的远端审批资格，**保留本机待批票据与原执行授权**（执行节点本机仍可决定旧票据） |
| 再次开启 `allow_approve` | 仅适用于新获得审批授权的轮次，旧票据不复活 |
| 关闭 `allow_execute` | 遍历该节点所有受影响角色与工作区，撤销原执行授权与对应待批票据；保留受限记忆与聊天 |
| 关闭 `allow_chat` 或解除配对 | 遍历所有受影响角色，撤销聊天准入与原执行授权、取消在途生成并清理未接纳请求与暂存图片 |
| 已独立启动的后台命令/Worker | 继续由目标节点按自身生命周期管理 |

#### M0 硬性技术预检清单（8 组）

> M0 使用独立可控模型夹具与最小适配原型验证锁定版 OpenClaw `2026.10.7` 的运行时可行性；对应的产品级安全不变量在 M2 正式实现中用同组契约复验。M1 落地数据模型与槽位期间，在 M2 私有桥隔离通过前不对外开放真实多角色并发生成。

| 编号 | 预检内容 | 通过标准 |
|---|---|---|
| M0-1 | `agents.entries`、`ownership: "explicit"`、`defaults.systemAgent` 与全量 `defaults.models` | 锁定版正常启动，无旧配置迁移告警、隐式覆盖或错误回退 |
| M0-2 | 原 `main` 默认角色兼容 | 旧版 `main` 原生会话、记忆、图片与全文正常可读并可继续对话 |
| M0-3 | 沙箱与工作区路由 | `registerSandboxBackend`（`sessionKey`/`workspaceDir`/`agentWorkspaceDir`）、`registerAgentWorkspaceAccess`、bootstrap 读取与 `memory-core` 索引均精确命中各自角色，零串库 |
| M0-4 | 启用与禁用工具角色同 Gateway 混跑 | 检查最终发给 Provider 的真实工具定义：禁用角色零工具，启用角色无额外原生能力 |
| M0-5 | 工具执行身份绑定 | 双角色并发调用同名工具、相同 `native_tool_call_id`、乱序完成与取消均严格隔离 |
| M0-6 | 并发与故障恢复 | 1/2/4 角色并发、长短轮次混合（16+ 短轮次不淘汰活跃长轮次状态）、取消、断线与异常退出无串流或重复执行 |
| M0-7 | 原生身份解析与提示词快照 | 覆盖双行模板、`- Name: not set yet`、裸 `Name: Alice`、代码块内 `Name:`、重复 `Name` 行、原生 `mergeIdentityMarkdownContent` 兼容解析与 round-trip 验证、人设热更新按轮固定快照 |
| M0-8 | 归档只读与彻底删除 | 归档角色禁止生成与工具但原历史/全文/图片仍可读；删除能定位全部所属原生数据且不影响其他角色 |

> 降级预案：仅当 M0 证明单 Gateway 在 M0-3/M0-4/M0-5/M0-8 存在无法绕过的运行时缺陷时，启用“单 Asterhand 节点按角色托管独立运行时进程”，上层产品与协议契约不变。

---

### 2.4 逐角色并发、会话服务、媒体存储与 JS 运行时缓存

1. **`conversation.Service` 拆分为逐角色槽 + 节点共享层**：
   - **逐角色独立（`roleSlot`）**：`active`、`dispatching`、`creating`、`queue`（各自 8 条 / 128 KiB）、`queueFailures`、`queuePaused`、`queueRevision`、`queueWake`、`queueStarted`、独立 `observe` 互斥锁、`dispatchImages`、角色级配置门禁与角色级恢复故障隔离。
   - **节点共享**：`stopping`/生命周期 `ctx`、节点级总活跃并发额度（默认 4，受 M0-6 实测约束；轮转公平派发，等待额度时不持角色锁）、单一 `chatmedia.Store`、单一 SQLite `Store`、节点级标题总结并发预算（2 槽）与全路径 L1 `configuring` 门禁。
2. **启动恢复与节点级全局 `operation_id` 幂等**：
   - `recoverCatalog` 一次扫描全部 `chat-turn` 按角色分组恢复：每角色最多 1 条 `Unsettled`，同角色多条仅隔离该角色；重启后并发额度收紧时仍允许全部旧未结算轮次完成对账后再放行新发送。
   - 通过 SQLite 原子插入/冲突检查保证节点范围 `operation_id` 全局唯一；请求摘要纳入不可变身份字段（目标角色、委派深度、来源角色、发言者类别）并保留旧收据摘要版本化核对。
3. **单一媒体 Store 与完整角色图片归属**：
   - 保留节点级单一 `chatmedia.Store` 共享解码配额与内容去重（禁止每角色独立实例化以防互相清空 `pending`/`cache`）；逻辑引用按统一 owner `caller + target_node + target_role + conversation_or_draft_scope` 严格隔离，引用扫描汇总全部角色槽。
   - 同步改造 `automation_chat_images.go`、`peer_chat_images.go`（`peerImageHeader` 携带精确目标并从持久会话反查归属，移除 `editPeerDraft` 替换默认 Target 逻辑）、`peer_image_receipts.go`、`peer_image_reads.go`。
4. **角色有效配置解析与连接/缓存修复**：
   - `Runtime.Describe(roleID)` 与 `EffectiveRoleConfig(roleID)` 按角色有效模型驱动视觉能力校验、Turn 落盘模型、标题总结（`title.go`）与后台结果总结（`results.go`）。
   - `chatbridge/connection.mjs` 保持 Gateway 网络连接节点共享，模型请求失败状态按角色有效模型/配置版本独立跟踪。
   - `StreamState`、`PromptMonitor` 与 `promptplugin` `observations`：**活跃轮次永不被 16 项 LRU 淘汰**，仅已终结轮次进入有界 LRU；键值绑定 `(sessionKey, runId)`；每轮固定 `PromptMonitor` 的 `(role_id, persona_revision, prompt_revision, policy_revision)` 快照；`conversation_process.go` 为 `cancel` 与终态对账预留独立桥容量。

---

### 2.5 宿主 ↔ 后端运行时角色元数据防漂移同步（详见 [ADR-AST-023](../../../assistant/adr/023-host-runtime-role-metadata-sync.md)）

1. **条件 CAS 与类型化基线契约**：
   - 引入类型化名称基线 `NameBaseline{Kind: uninitialized | native_placeholder | literal, Value}` 与类型化目标 `NameTarget{Kind: native_placeholder | literal, Value}`，彻底区分“未初始化”“原生占位”“已设字面值”“已被删除”。
   - 适配器接口 `RoleMetadataAdapter` 提供 `SupportedMetadataFields()`、`ExtractRoleMetadata(ctx, roleID) (MetadataSnapshot, error)` 与 `PushRoleMetadata(ctx, roleID, expected SourceVersion, desired RoleMetadata) (MetadataSnapshot, error)`。
2. **统一 `ReconcileRoleMetadata` 三类操作（消除 `keep_host` 矛盾）**：
   - **`auto_reconcile`（宿主改名、新建初始化、空闲补偿）**：仅在角色未归档且后端仍匹配 `SyncedBase`（或可证明的新建非默认角色初始化）时执行条件 CAS 写回；若后端已独立变更则转入 `conflict`，绝不静默覆盖。角色忙时置 `host_ahead` + `PendingWrite=true`，待轮次释放后重新提取三方比对。
   - **`adopt_backend`（人工采纳后端名）**：重新提取最新后端快照，在 `Config.Manager.Update` 锁内复核角色修订、名称合法性与活跃角色唯一性（含默认名称保留检查）→ 更新宿主名称并置 `NameDefault=false` → 推进基线 → 通知 `peerSync` 与桌面刷新。
   - **`keep_host`（人工保持宿主名并写回）**：允许覆盖用户明确确认的 `backend_changed`/`conflict` 差异；要求角色空闲且当前完整 `SourceVersion` 仍与确认快照一致（确认后文件若再变则拒绝并刷新最新状态，不延迟盲写）。若目标角色处于 `NameDefault=true`，`keep_host` 写回 `native_placeholder` 恢复原生占位并保持 `NameDefault=true`（不固化当前界面语言）。对于重复字段、结构歧义、非法 UTF-8 或超限文件导致的 `unparseable`，禁止通用 `keep_host` 自动改写，提示用户人工修复文件或经显式展示修改范围的专用修复确认。
3. **OpenClaw 原生解析对齐与宿主专用安全写入**：
   - 鉴于锁定版 `parseIdentityMarkdown` 会识别裸 `Name:` 行、读取代码块内 `Name:` 并由后出现的有效行覆盖前者，适配器采取严格一致守卫：**任何原生可识别、宿主拟忽略且可能影响 OpenClaw 最终解析结果的内容（如代码块内 `Name:` 或重复 `Name` 行）一律判为 `unparseable`**；写盘前对候选文件内容执行兼容解析与 round-trip 验证，确保写回后 OpenClaw 实际读出的名称与宿主完全一致。
   - 在 `internal/workspace` 内提供极窄宿主专用方法 `ReadIdentityDocument(ctx)` 与 `ReplaceIdentityName(ctx, expectedRevision, target)`：复用路径/句柄安全校验、独占写锁、版本前像与修订 CAS，**允许工具关闭的角色合法维护身份文件**，绝不向通用 `Mutate` 开放绕过权限开关。
   - 快速缓存跳过仅在稳定 `in_sync` 且 `PendingWrite == false`、同时 `(ObservedSourceHash, HostRoleRevision, SyncedBase, AdapterVersion)` 全部匹配时生效；`host_ahead`、`unavailable`、`PendingWrite=true` 始终允许重新对账；按角色串行化改名、裁决与补偿，崩溃重启先比对 `Host == Backend` 再推进基线。
   - **与 [ADR-AST-007](../../../assistant/adr/007-preserve-native-harness-prompts.md) 的显式局部修订及安全承诺边界**：保留原生系统提示词和角色文件；明确登记的宿主字面名与用户自定义人设通过 `appendSystemContext` 补充；`NameDefault=true` 且后端为原生占位时，不向模型强制注入本地化词“助手”。**未经人工确认的后端候选名称不得被宿主作为权威登记名、人设指令或配对公开名称注入与发布；OpenClaw 原生工作区上下文可能仍包含用户或模型修改后的身份文件内容，该内容不具备宿主授权效力，不参与工具授权、路由身份或信任决策**。
   - 触发路径覆盖：工具修改 `IDENTITY.md`、`exec_command` 轮后对账、CLI/MCP `workspace_files_mutate`、版本恢复、节点启动恢复、打开本机角色聊天或 Web 角色详情时的轻量复核（归档角色仅只读检测，不触发自动写回）。

---

### 2.6 Peer Protocol v3、跨节点聚合分层与同节点单跳委派

1. **统一轮次来源 `TurnOrigin` 与持久化委派关系**：
   - 以 `TurnOrigin{Kind (human|automation|agent), NodeID, RoleID, PairSource, Depth}` 取代凭 `Source == ""` 推断本机全权（内部 `Kind=human` 投影为 `author_kind="user"`，`Kind=agent` 投影为 `"agent"`）。
   - `Depth` 对本机与跨节点统一五重校验（`toolsForTurn`、Go `permitBridge`、批次封存、`callPlatform`、`chatNodeSend`）。
   - **持久化不可变委派关系与来源身份传输契约**：在目标会话 `prepare` 或首次受控接纳时写入不可变元数据 `{SourceNode, SourceRole, SourceConversation/HostRelationID, DestinationNode, DestinationRole, DestinationConversation, PairBinding}`（不再依赖临时书签或易失 `firstAuthor`）。Peer v3 与本机的委派准备（`prepare`）及发送请求（`enqueue`/`submit`）显式携带 `source_role_id` 与受信宿主生成的委派关系标识：普通直聊（`depth = 0`）禁止声明 `source_role_id`，委派请求（`depth = 1`）必须提供完整合法来源；跨节点来源节点及配对身份由接收端从已认证连接取得，来源角色由发送端宿主依据实际轮次绑定产生；**禁止本机角色自委派**（`target_node_id == local_node_id && target_role_id == source_role_id`）。同步更新 `wire.Request.Validate`（允许 `prepare` 携带委派来源）与 `platform-schema.json`（放开并校验目标 `role_id`），不得依靠操作 ID 前缀（`agent_`）建立来源身份。模型后续指定 `conversation_id` 续聊委派时必须精确匹配原持久化关系（区分同一角色 A 的不同来源会话），严禁向其他角色的用户私聊或无关共享会话注入消息。
   - **本机委派（`Shared=false, Delegated=true`）的人工后续追问与未读策略**：
     - 本机用户打开本机 `A → B` 委派会话时，顶栏与列表摘要均展示 `A(本机) → B(本机)`，原委派消息标为 `author_kind="agent"`；
     - 本机用户可直接追问（`Depth=0, Kind=human`，无需 `join_shared`）；**一旦本机人类在该会话接续发言，即持久化、单向且与人工轮次接纳原子完成关闭该会话的模型委派续写资格，并在队列实际派发前再次核验**（重启后或已有排队委派也不会重新开放续写；A 后续再委派 B 将另建新会话，防止人类私聊追问经新书签间接回流到 A 或跨节点共享会话），原未完成书签与后台结果仍按原 `TurnID` 正常完成；
     - 未读规则：原委派轮次在 B 更新 `chat_activity`，镜像回信在 A 产生本地未读（不因同一次本机委派制造重复未读）；B 上的后续人工追问按普通本机轮次产生未读；仅存在 `chat-peer-owner` 时生成 peer 通知；回信到达绝不触发新模型推理。
   - **本机回信脱离 `PeerListen`**：`startPeerReplies` 先读取全部 `chat-reply` 书签再按 `TransportKind` 分派：`local` 书签始终由本机协调完成（关闭设备互联的单机用户同样可靠收到本机委派回信），仅 `peer` 书签检查 `PeerListen` 与配对状态。
2. **Peer Protocol v3、单节点聚合与桌面跨节点总览分层**：
   - `peer.ProtocolVersion = 3`。`/v1/info` 下发经字节预算校验的活跃 `roles` 与 `roles_revision`；桌面 `hello` 与 `pairedNodeView` 改用经核验的对端缓存。
   - **单节点聚合契约**（Peer 与 `conversation.Service` 层）：仅 `inbox` 与 `pending_approvals` 接受 `Target{Node: X, Role: ""}`，响应回填 `resp.Target == r.Target`，内层条目强制满足 `item.Target.Node == r.Target.Node` 且 `item.Target.Role` 非空合法。
   - **桌面跨节点总览分层**：桌面汇总本机 + 所有配对节点的待审批总览采用独立桌面视图/聚合动作（不复用单节点 `pending_approvals` 的单节点强校验路径），汇总前先逐节点通过单节点校验，卡片保留完整精确 `Target` 供点击跳转。
   - **精确审批契约**：`approval_details` 绑定精确 `(Node, Role, Conversation)` 返回该会话该配对仍可处理的全部待批卡；`approve_tool` 强制绑定精确 `(Node, Role, Conversation, Operation, ApprovalID)`（补齐 `wire.Validate` 对 `approve_tool` 的 `needsOperation` 校验与 `chat-ui.mjs` 卡片直接绑定 `operation_id`），并在 `conversation/workspace.go` 与 `exec_approval.go` 临界区内先完成全部角色/会话/轮次/操作/票据一致性复核再执行决定。
   - **载荷预算防护**：`/v1/info` 校验角色目录总字节上限；`nodes_list` 支持角色级分页与简介裁剪（适配平台桥 32 KiB 上限）；`hello` 返回轻量活跃目录与按需历史摘要（适配 `hostipc` 128 KiB 帧上限）。

---

### 2.7 前端与桌面交互设计

1. **三类目录严格分离 + 统一 `角色名(节点名)` 格式化**：
   - **活跃目录（`hello.nodes[].roles`）**：仅含活跃可发送角色，供 `@`、新对话与委派菜单使用；
   - **授权历史目标索引（`history_targets`）**：按调用方授权生成（本机含仍有历史的归档角色，远端仅含该配对有权查看的历史目标），驱动 [chat-history-list.mjs](../../../../internal/quickinput/assets/chat-history-list.mjs) 加载归档历史，**绝不进入 `@` 或新建菜单**；
   - **历史角色名称摘要与会话快照**：保障已归档/已删角色在历史视图稳定显示名称与归档标记，不经 `/v1/info` 广播完整归档名单。
   - 共享 [chat-participants.mjs](../../../../internal/quickinput/assets/chat-participants.mjs) 统一格式化 `角色名(节点名)`（过滤控制符与 Bidi 字符，同名节点保留后 6 位 ID 消歧），补齐 `summary()` 非共享委派分支、`conversationAccess.locked()` 对 `role_archived` 锁定、[chat-attention.mjs](../../../../internal/quickinput/assets/chat-attention.mjs) 待审批展示、`chat-unread.mjs` 跳转目标、`chat_agent_replies.go` 回信前缀与 `desktop_inbox.go` 导航目标。
2. **前端聚合未读与按需预加载**：
   - `chat-unread.mjs` 按节点 ID 维护单次聚合未读快照（避免 N 角色 N 倍请求与重复累加），跳转使用 `item.latest.target`；`chat-navigation.mjs` 的“继续上次”按需读取。
3. **快捷输入 `last_local_role_id` 5 级选择优先级**：
   1. 用户明确打开的审批、通知或历史会话；
   2. 宿主重建时原有选中会话及待核对发送请求（待核对角色若已归档，保留原目标与正文并只读提示，不转给 `default`）；
   3. 已有未发送草稿绑定的原角色；
   4. 新呼出的空白快捷输入采用 `last_local_role_id`；
   5. 偏好缺失或角色已归档时回退 `default`。
   - 仅用户显式选择本机角色时串行带修订更新偏好；`hello`、恢复握手、回执与审批跳转不覆写。
4. **Web 设置弹窗 6 分页**：
   - `通用`、`角色`（新增：左栏角色列表 + 归档折叠 + 新建；右栏编辑态移除中部保存按钮，角色名称失焦/Enter 与模型覆盖切换即时生效并支持失败回滚与 `✓ 已保存` 轻提示，配合纯文本元数据同步条、2 档工具开关及专属信任清单、归档/恢复与彻底删除，页尾默认折叠的「高级设置」收纳简介与人设指令并在有未保存改动时展示局部「保存修改 / 取消」；新建角色态在页尾统一展示「创建角色 / 取消」）、`模型与服务`（原「助手」演进）、`快捷输入`、`编程智能体`、`关于`。

---

### 2.8 CLI / MCP 自动化、完整授权矩阵与覆盖守卫

| 操作 / 入口 | 公共操作（CLI / MCP） | 最低授权与 Scope | 批处理 | 收据 Target 与恢复 / 安全规则 |
|---|---|---|---|---|
| 查看角色列表与详情（含只读 `metadata_sync`、`workspace_id`） | `roles_list`、`roles_get` | `read` + 本机节点 scope | 否 | 只读，不含密钥、原生路径或内部 token |
| 新建角色 | `roles_create` | `edit` + 本机节点 scope | 否 | 固定初始 `Tools.Enabled = false`；收据 Target 为本机节点，发布日志保存 `{role_id, role_revision}` 供 `operations_get` 恢复未知创建结果 |
| 修改角色名称或简介 | `roles_patch`（`name`/`description`） | `edit` + 本机节点 scope | 否 | 严格字段白名单；收据 Target 为 `role:<role_id>`（`authorizeReceipt()` 单独解析 `role:` 前缀并按收据内真实节点与授权范围复核，避免误入 `node` 分支把角色 ID 当节点 ID）；存在未决 `backend_changed`/`conflict` 时改 `name` 返回 `human_required` |
| 修改角色人设或模型覆盖 | `roles_patch`（`persona`/`model_override`） | 工具关闭角色：`edit` + 本机节点；**工具开启角色：`edit` + `execute` + 对应授权范围** | 否 | 在 `Config.Manager.Update` 锁内复核最新 `Tools.Enabled`；模型须属已配置 Provider 合法列表；普通模型窄平台桥绝不暴露 `roles_*` |
| 归档 / 恢复角色 | `roles_archive` | 归档：`edit` + 本机节点（不因工具开启额外要求人工，仍受非默认/修订/删除态/L1 约束）；恢复工具关闭角色：`edit` + 本机节点；**恢复工具开启角色：`human_required`** | 否 | 收据 Target 为 `role:<role_id>`；在 `Config.Manager.Update` 锁内复核最新 `Tools.Enabled`，恢复不篡改原工具策略与信任清单 |
| 会话、轮次、消息、图片、后台结果 | `conversations_*`、`turns_*`、`messages_*`、`node_chat_*`、`conversation_results` | 沿用既有 `read`/`edit`/`execute` + `conversations`/`node` scope | 沿用 | 放开 `role_id`；`conversations_list` 游标与 `ListRelated` 绑定 `role_id`；`conversation/automation.go` 创建恢复按记录的真实 `Target`（不再硬编码 `s.Target()`） |
| 工作区能力、文件、版本、活动、产物 | `workspaces_get`、`conversations_capabilities`、`workspace_files_*`、`workspace_versions_*`、`workspace_operations_*`、`artifacts_*`、`turn_activities_*` | `read`/`edit` + 精确 `workspaces`（及适用 `conversations`）scope | 沿用 | `workspaces_get`/能力查询可缺省 `default`；文件读写/搜索/版本/产物须定位唯一工作区；修改/恢复/异常处理保留精确 `workspace_id` 与 `policy` 修订；同时传 `role_id` 与 `workspace_id` 必校验一致；`automation_recovery.go` 与 `automation_activities.go` 按真实工作区鉴权 |
| 角色草稿接手（若接入实时编辑器） | `drafts_update`、`drafts_commit` | 延续原自动化调用主体授权，**不借 Web 编辑器提升为 `human:web` 身份** | 否 | 仅接受普通白名单字段，禁带工具权限/信任/高权恢复/同步裁决；自动化提交新角色草稿强制 `Tools.Enabled = false`；绑定真实节点、角色、会话与编辑修订；`drafts_commit` 子收据恢复按原自动化主体查询（不固定查询 `human:web`） |
| 开关工具权限、`standard`/`turbo`、移除信任规则、恢复工具开启角色、彻底删除角色、裁决元数据冲突、API/搜索密钥、配对授权、待审批决定 | 无（Web/桌面专用人工入口） | **人工例外（`human`）** | 否 | 本机认证会话 + Origin + CSRF；`contracts/automation-coverage.json` 与 `tests/automation-coverage.test.mjs` 升级为按 `HTTP Method + 规范化路径模板`（如 `PATCH /api/roles/{id}`、`POST /api/roles/{id}/workspace/permission`、`POST /api/roles/{id}/metadata-sync/resolve`、`DELETE /api/roles/{id}`）精确守卫 |

---

## 三、实施步骤、文档同步与验证计划

### 3.1 分阶段实施路线

1. **设计收敛（已完成）**：完成独立架构评审与契约锁定。
2. **M0（OpenClaw `2026.10.7` 8 组硬性预检）**：独立夹具与最小原型验证运行时可行性并输出 `preflight.md`；**M0 通过后、M1 编码前先行同步核心领域权威文档**（角色生命周期、权限矩阵、Peer v3 协议、元数据同步与恢复契约）。
3. **M1（核心数据模型、无损迁移与逐角色并发底座）**：`config` v2 与深拷贝、`store` Schema v7（含 `chat-reply` 双端点迁移、`chat-watch.RoleID`、`chat_activity`/`chat_notice` 角色列与索引）、`conversation` 逐角色 `roleSlot` / 全局 `operation_id` / 单一媒体 Store / `Describe(roleID)`、全路径 L1 `configuring` 门禁与 `agents.entries` 生成（此时多角色真实生成入口保持受门控直至 M2 隔离完成）。
4. **M2（5 类私有桥隔离、JS 缓存修复、元数据同步、归档只读与可恢复删除）**：`RuntimeTurnBinding` 5 类桥校验、插件 Schema 与工具身份绑定、`StreamState`/`PromptMonitor`/`connection.mjs` 并发修复、`RoleMetadataAdapter` + OpenClaw `IDENTITY.md` 原生对齐解析/宿主专用写回/三方基线、归档权限收口与可恢复分阶段删除。
5. **M3（Peer v3、同节点单跳委派、审批分层与 CLI/MCP 自动化）**：`TurnOrigin`、持久化委派关系、独立于 `PeerListen` 的本机回信、人工追问关闭委派续写、分级撤权表、单节点聚合 vs 桌面审批总览分层、CLI/MCP `roles_*` 与完整授权/草稿/收据/路由模板守卫。
6. **M4（Web 设置 6 分页、快捷输入 `角色名(节点名)` 全量切换、双语词表与全链路验证）**：Web 角色管理与「模型与服务」分页、快捷输入 `last_local_role_id` 优先级与前端聚合未读修复、授权历史目标索引、同步剩余 UI/使用说明文档与双语词表、全量工程验证与双节点开发组联调。

### 3.2 验证命令与专项覆盖

- **常规全量工程检查**：`go test -count=1 -timeout 8m ./...`、`go vet ./...`、`node --test "tests/*.test.mjs"`、`pwsh -NoProfile -File scripts/check-i18n.ps1`。
- **M0 原生运行时预检**：使用锁定版 OpenClaw `2026.10.7` + 本地可控模型夹具运行 M0-1 至 M0-8。
- **升级、并发与崩溃中断回归**：旧版 v1 `config.json` + v6 `asterhand.db` 完整升级与中途断电续升（验证 `PeerListen` 保留、`chat-reply` 双端点及名称快照迁移、`chat-watch` 原 Target 保留、旧 `IDENTITY.md` 不静默覆盖）；**v6 默认角色与升级后新建角色共用同一内容哈希的图片，彻底删除新角色并在删除各阶段模拟中断重启，验证原默认角色历史图片始终可读完整原图**；L1 切换期间并发历史预热/连接查询拦截。
- **安全与载荷边界验证**：32 活跃角色近上限中英/4 字节 Unicode/JSON 转义载荷边界（`hostipc` 128 KiB、`nodes_list` 32 KiB）；纯本地关闭 `PeerListen` 时的同节点委派回信；人工追问后禁止模型继续委派至原会话；CLI/MCP 与草稿提交防间接提权及动态路由覆盖守卫。
- **浏览器与双节点联调**：Playwright 覆盖中英文宽窄窗口 `角色名(节点名)` 全展示位、归档历史发现与只读锁定、设置 6 分页与元数据同步条；`scripts/test-dev-nodes.ps1` 验证双节点 v3 角色目录同步、聚合未读、分级撤权、跨节点审批与委派。
- **真实模型与双机 Windows 验收**：独立于工程验证，由用户实机确认。

---

## 四、规模与拆分评估

- 所有新增职责按独立模块新建文件，避免继续膨胀已达或超 800 行的既有文件：
  - Go 后端新增：`internal/config/roles.go`、`internal/executor/role_workspaces.go`、`internal/executor/role_metadata.go`、`internal/executor/openclaw_roles.go`、`internal/executor/identity_doc.go`、`internal/workspace/identity_file.go`、`internal/conversation/role_slots.go`、`internal/app/roles_api.go`、`internal/app/automation_roles.go`、`internal/app/local_delegation.go`、`internal/app/role_delete.go`；
  - 前端新增：`web/roles-settings.mjs`、`web/roles.css`、`internal/quickinput/assets/chat-role-sync.mjs`。
- **800 行职责评估**：
  - `web/roles-settings.mjs`（977 物理行，未达 1000 行上限）：集中承担设置「角色」分页的状态机、列表/详情渲染、串行队列即时提交与生命周期/漂移同步控制，所有子函数均控制在 75 行以内；其内部共享 `items`、`formBaseline`、`readGen`/`writeGen` 与 `enqueue` 串行链，强行拆分会增加跨模块状态同步与回滚复杂度，当前保持单文件高内聚。
  - `tests/web-roles-settings.test.mjs`（814 物理行，未达 1000 行上限）：单文件集中覆盖角色设置分页的全部交互、即时保存回滚、跨端冲突与元数据漂移回归用例，共享同一轻量 DOM 夹具，保持单文件便于定位与回归。
- 实施过程中若需对既有超 1000 行文件做结构化拆分，将按[开发规范](../../../../AGENTS.md)先评估并征得用户同意后再实施。

---

## 五、必须同步的领域文档清单

- **M0 通过后、M1 编码前先行同步核心契约（已完成）**：[全局需求](../../../overview/requirements.md)、[全局设计](../../../overview/design.md)、[助手需求](../../../assistant/requirements.md)、[助手设计](../../../assistant/design.md)、[持续会话设计](../../../assistant/conversations.md)、[本机工具能力设计](../../../assistant/runtime-capabilities.md)、[节点需求](../../../node/requirements.md)、[节点设计](../../../node/design.md)、[ADR-AST-022](../../../assistant/adr/022-single-node-multi-role-architecture.md) 与 [ADR-AST-023](../../../assistant/adr/023-host-runtime-role-metadata-sync.md)（均已置为 `accepted`）。
- **随 M3 / M4 同步收口（已完成）**：[Web 设计](../../../web/design.md)、[自动化覆盖清单](../../../automation/coverage.md)、[contracts/automation-coverage.json](../../../../contracts/automation-coverage.json)、[文档导航](../../../README.md) 与 [路线图](../../roadmap.md)。

---

## 六、实现与验证入口

- **里程碑交付状态**：M0（原生 OpenClaw 8 组预检，见[预检记录](preflight.md)）、M1（数据模型、v1→v2 与 SQLite v6→v7 无损离线迁移、逐角色 `roleSlot`、L1 `configuring` 屏障）、M2（五类桥隔离、独立插件包与受活跃轮保护的 LRU、宿主↔运行时元数据防漂移同步与两步可恢复物理删除）、M3（同节点单跳角色委派、Peer 协议 v3、分级撤权、精确审批路由与防提权 CLI/MCP `roles_*`）、M4（Web 六页设置与「角色」管理页、快捷输入 `角色名(节点名)`/`last_local_role_id`/归档锁定/漂移提示栏与中英双语 i18n）均已完成工程实现与文档同步。
- **核心自动化测试入口**：
  - 数据模型与迁移：`internal/config/roles_test.go`、`internal/store/v7_upgrade_test.go`、`internal/conversation/role_slots_test.go`
  - 隔离、元数据同步与生命周期：`internal/workspace/transport_multi_test.go`、`internal/executor/openclaw_roles_test.go`、`internal/executor/role_metadata_test.go`、`internal/app/role_lifecycle_test.go`、`tests/chat-multi-role.test.mjs`
  - 同节点委派、Peer v3、精确审批与自动化：`internal/app/local_delegation_test.go`、`internal/app/automation_roles_test.go`、`internal/app/peer_chat_test.go`、`internal/app/peer_approvals_windows_test.go`、`internal/app/peer_image_lifetime_test.go`、`internal/conversation/peer_revoke_test.go`、`tests/automation-coverage.test.mjs`
  - Web 与快捷输入 UI：`internal/app/roles_api_test.go`、`tests/web-roles-settings.test.mjs`、`tests/chat-multi-role-ui.test.mjs`、`tests/chat-participants.test.mjs`、`tests/chat-attention.test.mjs`
  - 原生锁定 OpenClaw 运行时预检：`internal/executor/multi_role_preflight_test.go`、`internal/executor/workspace_sdk_preflight_test.go`（需设置 `ASTERHAND_CHAT_RUNTIME=1`、`ASTERHAND_CHAT_NODE` 与 `ASTERHAND_CHAT_ENTRY`）
- **可复现校验命令**：
  - `go vet ./...`
  - `go test -count=1 ./...`
  - `node --test tests/*.test.mjs`
  - `pwsh -NoProfile -File scripts/check-i18n.ps1`
- **人工验收边界**：本机 Windows 部署与界面/功能用户验收已通过；双台 Windows 实机 Tailscale 配对跨节点多角色委派/审批及全新干净安装专项留待双机同步升级后继续验证。
