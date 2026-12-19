# Tailnet 去中心化节点组（替代两两配对）

## 基本信息

- 功能名称（目录使用语义明确的英文名称）：`tailnet-node-groups`
- 目标与用户价值：将跨设备协作准入机制由“两两双端同时打开窗口 + 6 位数字核对”（$O(N^2)$ 配对复杂度）演进为“基于 Tailnet 的无中心节点组”（$O(N)$ 入组复杂度）。新设备发现同 Tailnet 在线节点组后发起入组申请，组内任意在线成员一键批准即可全组互通，同时保留每台设备本地对其他成员的细粒度入站权限控制，并支持随时单方面退出节点组或移出组内成员。
- 状态：实现、三轮独立 Codex 审查收敛、Windows x64 工程验证及本机三节点用户验收已完成，真实多台 Windows 跨机 Tailscale/DERP 验收待进行。
- 关联 Rxx / Cxx / 领域需求 ID：`R05`、`R06`、`R07`、`C03`、`C04`、`C09`、`C11`、`NODE-01`–`NODE-11`、`NODE-NET-01`–`NODE-NET-04`、`NODE-CHAT-01`–`NODE-CHAT-03`、`NODE-AUTO-02`、`WEB-01`–`WEB-03`
- 相关领域 requirements / design 链接：
  - [节点需求](../../../node/requirements.md) / [节点设计](../../../node/design.md)
  - [Web 交互需求](../../../web/requirements.md) / [Web 设计](../../../web/design.md)
  - [自动化需求](../../../automation/requirements.md) / [覆盖清单](../../../automation/coverage.md)
  - [测试设计](../../../testing/design.md) / [脚本指南](../../../../scripts/README.md)
- ADR（仅有新决策时）：[ADR-NODE-006](../../../node/adr/006-tailnet-node-groups.md)（部分替代 [ADR-NODE-005](../../../node/adr/005-agent-network.md) 的双向 6 位数字配对与对称 Token 机制，延续节点证书身份、无中心、可选联网与接收端权限主权；同步替代 [ADR-NODE-003](../../../node/adr/003-verified-peer-metadata.md) 的双边 `/v1/metadata` 通知为成员表反熵同步）。

---

## 产品背景与设计前提（核心边界）

本功能面向 **单人自有并完全信任的多台设备** 场景，以下大前提作为全部协议与状态机设计的裁决准绳：

1. **95%+ 为单 Tailnet 单节点组**：协议允许同一 Tailnet 内存在多个独立节点组（为结构严谨和未来扩展预留），但默认绝大多数情况是用户所有设备加入同一个节点组，且该用户是唯一管理员。
2. **非对抗假设、简洁优先**：节点间不存在恶意篡改、拜占庭攻击或故意制造并发冲突的对手。临界状态（如审批瞬间断网、两边同时操作）只需**确定、简洁、不卡死、不破坏单节点单组不变量与本地数据完整性**，不为 0.1% 极端竞争堆砌复杂共识算法、跨重启补偿队列或加密签名链；最坏的极端情况允许用户直接退组/重加恢复。
3. **非现实故障排除**：不以硬件损坏导致 SQLite 写异常、操作系统突发崩溃、未知外部进程抢占数据文件等非产品场景作为协议设计驱动因素。
4. **单节点最多属于一个组（V1 硬约束）**：任一时刻，一个 Asterhand 节点最多归属一个节点组；想换组需先退出当前组。
5. **信任前提与未安装设备边界**：能加入同一 Tailnet 并运行 Asterhand 发起入组申请的节点视为身份可信，无需 6 位数字防中间人核对；Tailnet 中未运行 Asterhand 或未入组的设备绝不被视为 Asterhand 节点。
6. **最简全量同步升级**：不考虑新老节点混跑、热切换或旧两两配对自动转组。所有节点拉取最新代码并通过 `install-local` 同步升级后，旧两两配对记录与旧跨节点回信书签干净退役（本机聊天正文、角色、配置、命令、Worker、本机角色委派书签与凭据全部无损保留），用户重新建组入组即可。

---

## 范围

### 本次实现

#### 1. Peer Protocol 升级为 `v4` 与三层分路鉴权（双向 mTLS）

- 移除两两对称 Bearer Token（`OutboundToken` / `InboundHash`）与旧 `/v2/pair/*`、`/v1/metadata`、加密 `pair-finalizing` 恢复流程。
- 利用服务端已启用的 `ClientAuth: tls.RequestClientCert`（[peer_listener.go](../../../../internal/app/peer_listener.go)），将 `internal/peer` 的所有出站客户端构造改为 `(*Manager)` 方法并挂接本机证书 `Certificates: []tls.Certificate{m.TLS}`，在 TLS 1.3 握手层完成双方私钥持有校验，并由应用层显式要求非空客户端证书与固定证书字节比对。
- 兼容既有仅含 `ExtKeyUsageServerAuth` 的老 `node.crt`（无需重签即可作为 mTLS 客户端证书完成握手）；新生成的自签名证书同步补齐 `ExtKeyUsageClientAuth`。连接池复用键继续沿用现有 `(PairID, Endpoint, Certificate)`（因新 `PairID` 已由 `group_id` 派生，无需冗余加字段）。
- **三类 peer HTTP 入口严格分层校验**（避免同步修复被严格关系校验自锁，也确保 `410` 离线自愈分支可达）：

| 入口类别 | 具体端点 | 校验与响应规则 |
|---|---|---|
| 未入组/申请期 | `GET /v4/group/discover`、`POST /v4/group/join/{request,cancel,commit,reject}` | 统一携带 `X-Asterhand-Endpoint`（本机非空发布地址），校验其满足 `AllowsCandidate` + `pairSourceMatches`；`join/*` 均要求客户端提供有效自签名 TLS 证书（CN 与节点身份一致），`commit` 额外校验批准方证书与快照中对应成员证书字节匹配。 |
| 组内反熵同步 | `POST /v4/group/sync` | 请求头携带 `X-Asterhand-Group`、`X-Asterhand-Generation` 与 `X-Asterhand-Endpoint`；校验非空客户端 TLS 证书。若本机当前不归属该 `group_id`，直接返回 `410 Gone` + `{code:"left_group", group_id, node_id}`。若本机归属该组：<br>1. **已知成员**（本机存在 `members[client_node_id]` 且客户端证书字节精确匹配）：若本地为 `removed` 且 `req_gen <= local.generation`，返回 `410 Gone` + `{code:"member_removed", group_id, node_id, generation}`；若本地为 `active`（无论 `join_id` 是否一致）或 `req_gen > local.generation`，放行合并并返回合并后的 `GroupState`。<br>2. **首次认识同组新成员**（本机尚无 `members[client_node_id]`，用于覆盖“老成员 B 离线错过 C 入组且批准方 A 随后退组”场景）：要求来源满足 `AllowsCandidate` + `pairSourceMatches`、对方快照中 `members[client_node_id]` 为 `active` 且证书与实际 TLS 客户端证书字节相等、且对方快照中精确包含本机当前 `(self.node_id, self.join_id, self.cert_pem)`（以高熵随机 `join_id` 作为同组引荐证明），全部满足则放行合并并返回合并后的 `GroupState`；否则拒绝（`401`）。 |
| 业务端点 | `GET /v1/info`、`POST /v2/chat`、`POST /v2/chat/replies`、`POST /v2/chat/images`、`POST /v2/chat/approvals` | 严格校验非空客户端 TLS 证书与本地活跃 `peer` 证书字节相等、`!peer.Revoked`、`X-Asterhand-Group == group.ID` 且 `X-Asterhand-Relation == peer.PairID`。 |

- `POST /v4/group/sync` 客户端单独解析结构化 `410` 响应（不经过会丢弃业务载荷的通用 `call()` 错误包装），并在 `groupMu` 锁内二次核对**发请求时的 `(group_id, self_gen / peer_gen)` 仍与当前状态一致**后，才执行本地清组或标记对端 `removed`，避免迟到响应误伤新关系。

#### 2. 组状态权威模型、同事务 `peer` 投影与锁边界

- **本地持久化结构（SQLite `records` 表）**：
  - `kind='group', id='current'`：保存当前节点组权威状态 `GroupState`：
    - `group_id`（不可变随机 ID，如 `grp_<16位小写十六进制>`）
    - `name`（1–80 字符）、`name_seq`（uint64，每次改名基于当前已合并序号 `+1`）、`name_updated_by`（node_id，同序号按字典序破平）
    - `members`（`map[node_id]GroupMember`）：`node_id`、`name`、`endpoint`、`cert_pem`、`generation`（uint64，从 1 起递增）、`join_id`（不可变随机 ID）、`status`（`"active"` | `"removed"`）、`meta_seq`（uint64，仅在同一次入组内比较，每次重加重置为 `1`）。
  - `kind='group-seq', id='self'`：保存本机单调不减的自身入组历史最大代际 `last_generation`（uint64，初始 `0`；退组、被移出均保留不重置；建组或 `join/commit` 落盘时同事务更新为 `max(last_generation, self.generation)`）。
- **同事务投影至 `peer` 表（下游零大改）**：
  - 每次变更 `group` 状态时，在单个 SQLite 事务内同步投影 `records(kind='peer', id=<member_node_id>)`：
    - 活跃成员（`status == "active"` 且非本机）：确定性派生 `PairID = deriveRelationID(group_id, self.join_id, member.join_id)`（两端计算结果一致）。新成员或 `PairID` 发生变化时，本地入站权限初始化为默认安全值（`Chat=true, Execute=false, Approve=false`，分配新 `Revision` 与 `ExecuteGrant`）；`PairID` 未变化时仅更新 `Name`/`Endpoint`，完整保留本机权限配置与 `Revision`。本地权限开关永不跨节点同步。
    - 已移出成员、主动退组或本机被移出时的原成员：同事务更新 `Peer.Revoked = true, Chat = false, Execute = false, Approve = false` 并刷新 `Revision`。
  - **关系替换与撤权全覆盖**：只要某既有未撤销 `Peer` 变为 `Revoked`，**或者仍为 `active` 但 `PairID` 发生直接替换**（例如 C 离线期间 B 被移出并重加，C 同步时直接从旧 `active` 跳到新 `active`），事务都返回所有失效的**旧 `Peer` 快照列表**；事务提交并释放锁后，统一对旧快照执行完整撤权（`InvalidatePeerApprovals(oldSource, oldGrant)`、`Chat.RevokePeer(oldSource)`、`clearPeerMedia(oldPeer)`、删除 `peer-info` 缓存与关闭旧连接池）。
- **锁层次与防死锁硬约束**：
  - `SetPermissions`、所有 `group` 写入与投影、`WithApprovalAccess` 共用 `Manager.groupMu`（并沿用 `SetPermissions` 中仅改审批权时保留 `ExecuteGrant` 的既有语义）。
  - `WithApprovalAccess` 持锁调用的下游只读校验链（`ReviewPeerApprovals → PendingPeerApproval → checkExecGrant → scopePolicy → App.checkChatTurn → Store.Get`）继续直接读取 SQLite 已提交的 `peer` 投影，**绝不重入 `groupMu`**。
  - 写操作锁序严格固定为：`groupMu → Store.mu → SQLite 事务`；因 [store.go](../../../../internal/store/store.go) 设置了 `SetMaxOpenConns(1)`，事务函数内只允许使用 `get(tx, ...)` / `put(tx, ...)` / `delete(tx, ...)`，禁止嵌套调用公开 `Store.Get/Put`。
  - 所有撤权回调、网络 I/O 与 `notifyRefresh()` 一律在**事务提交且释放 `groupMu` 之后**执行。

#### 3. 节点本地互斥状态机与“申请 → 审批 → 申请方提交”三步入组

- 本地 3 态严格互斥：`ungrouped` / `joining`（**仅内存态，带 5 分钟 TTL，重启自动回 `ungrouped`**）/ `grouped`（落盘 SQLite）。
- **发现**：`POST /api/group/discover` 仅在 `peer_listen_state == "listening"` 允许；对 `network.Candidates()` 中在线设备（正式模式跳过 `Online == false` 的离线 Tailscale 设备，`devnodes` 全探）并发调用 `GET /v4/group/discover`（携带 `X-Asterhand-Endpoint`，并发度 6、单设备超时 **20 秒**并与 `TLSHandshakeTimeout` 对齐以兼容 DERP 慢握手）。因 `discover` 仅读最小公开摘要、不发送凭据，采用**单次 TLS 握手**（在 `VerifyConnection` 中校验合法自签名证书并记录证书与 CN，收到 HTTP 响应后核对 `node_id == CN`，同时保留证书供后续 `join/request` 固定连接；`join/*` 单次交换沿用 45 秒预算以兼容慢连接测试）。按实际探测返回 `in_group == true` 的节点以 `group_id` 聚合展示在线组摘要（组名、实际探测在线数、代表节点名、短 ID）。按组名和组 ID 升序排列，取同组在线节点中 ID 最小者作为代表。摘要不暴露成员列表、证书、角色或会话。
- **申请**：未入组节点切入 `joining(request_id, group_id, group_name, targets, expires_at)`，携带本机持久化的 `last_generation` 与客户端自签名证书向目标组探测到的在线成员并发发送 `POST /v4/group/join/request`；至少 1 台成功接收即进入等待态。接收方在检查待批列表前忽略本地成员代际大于 `last_generation` 的迟到申请，同代允许重新申请。有效申请写入内存 `pending_requests`（最多 16 条，同 `node_id` 覆盖旧申请，5 分钟过期，重启清空）并触发 `notifyRefresh()`。若其他成员返回较慢，申请方已提交加入目标组时不再广播取消，以保留批准方的幂等重试机会。
- **批准（锁内快照 + 幂等 Commit 重试）**：
  - 组内任意在线成员点击「批准加入」时，在 `groupMu` 内检查并复制未过期的 `pending_requests[request_id]` 快照，并在该 pending 项上**首次生成并固定**本次分配的 `generation = max(req.last_generation, local_member.generation) + 1`（无论本地旧记录是缺失、`active` 还是 `removed`）与全新 `join_id`，随后**释放 `groupMu`** 发起 `POST /v4/group/join/commit`（携带包含新成员的候选 `GroupState`）。
  - 申请方在 `groupMu` 内处理 `commit`：
    - 若仍在 `joining(request_id)` 且未取消未过期、`group_id` 匹配、`snapshot.members[self]` 身份/证书/代际合法 → 同事务落盘 `group`、`group-seq` 与 `peer` 投影，返回 `200 OK`；
    - **幂等核对**：若本机已落盘为 `grouped` 且正是同一 `(group_id, self.join_id)`（上次 `200` 回包在网络丢失后批准方重试）→ 幂等返回 `200 OK`；
    - 否则（已取消、已超时、已重启或已加入他组）→ 返回 `409 Conflict`。
  - 批准方处理回调结果：
    - 收到 `200 OK`：只要批准方仍在原组，即使待批记录刚过期，也在 `groupMu` 内按全序合并已确认的成员并落盘、移除 `pending_requests[request_id]`、释放锁后执行旧关系撤权（如有）与 `notifyRefresh()`，并异步并发推送 `sync` 给其他在线成员；
    - 收到明确 `409`：立即移除该 pending 项并向 UI 提示申请已失效；
    - 网络超时/回包丢失（结果未知）：保留 pending 至 TTL 结束（不落盘、无后台重试队列），允许用户在当次有效期内再次点「批准加入」用同一 `(request_id, join_id)` 幂等核对，并明确提示“未能确认对方是否入组，可重试批准或让对方退组重加”。
- **取消与拒绝**：
  - 申请方随时可点「取消申请」立即回到 `ungrouped`，并尽力向 `targets` 发送 `POST /v4/group/join/cancel`；
  - 组内任意成员点「拒绝」删除本地 pending 并尽力向申请方发送 `POST /v4/group/join/reject`；申请方校验匹配后立即退回 `ungrouped`（展示已拒绝提示），并顺手向其余 `targets` 发送 `join/cancel`，自动消除组内其他成员残留的待批横幅。后台取消、拒绝和成员表即时推送分别限时 25 秒。

#### 4. 成员表合并、即时通知、周期反熵与 `/v1/info` 分工

- **成员表确定性合并规则（全序比较，严格满足交换律、结合律、幂等性）**：
  1. 仅合并相同 `group_id`。
  2. 组名按完整全序三元组 `(name_seq, name_updated_by, name)` 取较大者。
  3. 逐 `node_id` 按完整全序元组 `(generation, status == "removed", join_id, meta_seq, name, endpoint, cert_pem)` 比较取较大者：
     - 高 `generation` 胜出；
     - 同 `generation` 内，`status == "removed"` 墓碑永远胜出 `"active"`；
     - 同 `generation` 同状态（含同代两份 `active` 或同代两份 `removed` 墓碑）：依次按 `join_id`、`meta_seq`、`name`、`endpoint`、`cert_pem` 确定性比较收敛；
     - 同步过来的 `endpoint` 拒绝非 loopback 远端推送的 loopback 地址，外连前始终校验 `AllowsCandidate`。
  4. 合并后若本机在表中变为同代际 `removed`，自动清组并撤权；若某 `node_id` 在合并后变为新 `active`，自动清除本地内存中该节点的 `pending_requests`。
- **移出与退出的变更前目标快照（确保在线成员即时收到）**：
  - **单方面移出成员**：在写本地墓碑前先保存当前发送目标快照（含所有活跃成员及**被移出的目标节点 B 及其原证书/地址**），提交本地事务并执行本机对 B 的撤权后，立刻向快照内所有节点（含 B）并发推送含墓碑的 `GroupState`，使在线的 B 即时收拢退组；离线成员与离线 B 通过后续反熵与 `410` 收敛。
  - **单方面主动退出**：在清组前先保存原活跃成员目标快照与一份含 `self = removed` 的最终 `GroupState`；本地清组并完成全量撤权后，尽力向原活跃成员并发推送一次 `/v4/group/sync`（带原 `X-Asterhand-Group` 与本机 mTLS 证书）；离线成员后续来连时由 `410 left_group` 自动收敛。
- **单一元数据入口与周期并发同步**：
  - **消除双写**：`internal/peer/metadata.go` 的 `verifyUpdate()` / `Refresh()` 不再直接修改 `peer.Name` 或 `peer.Endpoint`——名称与地址统一由 Group 成员表权威维护；`/v1/info` 专注身份/协议校验、活跃/归档角色目录与对方授权观察（写入 `peer-info` 缓存，继续复用现有单飞机制）。
  - **统一捕捉本机名称/地址变更**：在同步入口（`peerSyncLoop` 及组快照组装前）统一比对 `Config.Name`、`Config.Endpoint` 与 `group.members[self]`，仅当名称变化或新 `Endpoint` 非空且变化时在 `groupMu` 内更新本机成员记录并递增 `meta_seq`（自动覆盖 Web 改名、自动化改名、IP 变更与重启，避免多处散落写钩子，也避免关闭联网清空 `Endpoint` 时把空地址发布到成员表）。
  - **并发化 `peerSyncLoop`**：将 [peer_metadata.go](../../../../internal/app/peer_metadata.go) 现有 20 秒串行同步改为有界并发（6 并发），每轮先执行 `/v4/group/sync` 双向反熵，再按需刷新在线活跃成员的 `/v1/info` 角色目录与远端权限缓存，防止单个慢节点阻塞全组同步。
- **网络关闭与降级语义**：
  - `/api/network/switch` 从旧 `pairAPI()` 独立迁出保留。
  - `disabled` 与 `degraded` 状态下：允许 `GET /api/group`、主动退组（`POST /api/group/leave`）与本地移出成员（`POST /api/group/remove`，本地写墓碑并等恢复联网后同步）；阻止需要网络通信的 `discover` / `join` / 批准入组。关闭或切换网络时取消内存态 `joining` 与清理内存态 `pending_requests`，完整保留已入组状态。

#### 5. 本地 Web API、前端交互与双语同步

- 新增 9 个本机人工 Web API（均受登录 Cookie + Origin + CSRF 保护，前端使用完整静态路径字面量以通过自动化覆盖守卫）：
  - `GET /api/group`、`POST /api/group/discover`、`POST /api/group/create`、`POST /api/group/rename`、`POST /api/group/join`、`POST /api/group/join/cancel`、`POST /api/group/join/decision`、`POST /api/group/leave`、`POST /api/group/remove`。
- 保留 `GET /api/peers`（`?cached=1` + 单飞实时探活）与 `POST /api/peers`（修改逐节点权限）；移除 `DELETE /api/peers` 与全部 `/api/pair*`。
- 前端实现（[web/index.html](../../../../web/index.html)、[web/node-controller.mjs](../../../../web/node-controller.mjs)、`web/node-group.mjs` 替换 `web/node-pairing.mjs`、[web/embed.go](../../../../web/embed.go)、[web/node-network.css](../../../../web/node-network.css)）：
  - 复用现有 SSE `event: refresh` 与 `refreshPeers()`：`refreshPeers()` 前置并行拉取 `GET /api/group` 与 `GET /api/peers?cached=1`，待审批横幅立即显示申请节点名、地址和短指纹。仅在确认入组或被拒时提前解除申请期间的操作限制，忽略迟到的申请回包。普通未入组刷新保留当前请求，待提交失败后显示错误并允许重试。拒绝时关闭向导以显示本机卡片提示。
  - `applyLivePeers()` 仅补充 `online`、`info`、`checked`、`error`，不再覆盖缓存投影的 `name`/`endpoint`（同步将 `name`/`endpoint` 纳入 `peerStateSignature()`），杜绝慢探测回包覆盖刚同步的新元数据；
  - 本机三态节点组卡片中的组名输入框在用户聚焦编辑态受保护，不被每 2 秒的 `refresh` 覆盖；
  - 保留 `resume` / `stop` / `relocalize` 生命周期接口，彻底移除旧弹窗关闭即自动拒绝的逻辑（申请发出后关闭弹窗保留等待态）；
  - 新增的节点组管理操作中，仅「退出节点组」和「移出节点组」需要二次确认弹窗；既有修改逐节点权限时首次开启执行权限的确认流程及默认勾选「允许从这台设备审批」行为保持不变。
- 同步更新 `internal/i18n/locales/zh-CN.json`、`en-US.json` 并运行 `node ./scripts/sync-i18n.mjs` 生成 `web/i18n-catalog.mjs`。

#### 6. 数据库与配置离线升级（Schema v7 → v8，Peer Protocol v3 → v4）

- [internal/store/upgrade.go](../../../../internal/store/upgrade.go) 新增 `upgradeToV8`：
  - 清空旧配对记录：`DELETE FROM records WHERE kind IN ('peer', 'peer-info', 'pair-finalizing', 'group')`；
  - 同步退役旧跨节点回信书签（删除 `kind='chat-reply'` 且非 `transport_kind == 'local'` 的旧记录），避免 [chat_agent_replies.go](../../../../internal/app/chat_agent_replies.go) 对已清理旧 Peer 无限重试；完整保留本机角色委派书签、历史聊天正文、原会话归属、多角色配置、本地命令、Worker 与密钥凭据；
  - 推进 `PRAGMA user_version = 8`。
- [internal/config/roles.go](../../../../internal/config/roles.go) 更新 `CurrentPeerProtocol = 4`；[internal/config/config.go](../../../../internal/config/config.go) 在保留原有 `< 2` 旧监听清理护栏不变的前提下，当已有 Config v2 的 `PeerProtocol < CurrentPeerProtocol` 时自动推进并持久化为 `4`（不清空 `PeerListen` / `Endpoint`）。

#### 7. `dev-nodes` 本地多节点模拟维护

- 保持 [internal/devnodes/instances.go](../../../../internal/devnodes/instances.go) 与 [scripts/dev-nodes.ps1](../../../../scripts/dev-nodes.ps1) 现有的 `2..3` 节点支持（不扩至 4 节点，3 节点 A/B/C 及退组复用足以覆盖全部节点组与多组测试场景）。
- 完整升级 [scripts/test-dev-nodes.ps1](../../../../scripts/test-dev-nodes.ps1) 与 [tests/dev-nodes-browser.mjs](../../../../tests/dev-nodes-browser.mjs)：
  - 改为 `-Count 3`、探测 6 个连续回环端口、包含 C 的独立登录与身份校验；
  - 用 3 节点真实进程完整验证：建组 → 发现 → 申请/取消 → 非创建者审批 → A↔C 零握手互通 → 单节点停机离线同步 → 主动退组 → 单方面移除 → 逐节点入站权限开关；
  - 浏览器测试分支同步迁移为创建组、顶部横幅审批、方向权限与单方面移出，继续保留 Worker 隔离、Cookie 隔离与权限版本冲突断言。

---

### 明确非目标

- 不支持单节点同时加入多个节点组（V1 明确限制最多单组）。
- 不支持新老版本节点混跑、热升级或自动将历史两两配对迁移成节点组。
- 不引入中心目录服务器、Raft/Paxos 共识、组共享对称密钥（及 Rekey）、成员变更数字签名链、跨重启入组申请持久化队列、墓碑 GC 或复杂分区回滚。
- 不在 V1 新增入组待审批的 Windows 原生系统托盘/桌面气泡通知（仅在 Web 主页面顶部通过既有 SSE 实时横幅呈现）。
- 不向外部 CLI/MCP 或内置模型开放建组、改组名、申请/审批入组、退组、移出成员或修改节点入站权限的写入口（按 `AUTO-19` / `NODE-AUTO-02` 保留人工管理边界）。
- 不改变逐节点本地权限语义（默认仅开聊天、执行与审批默认关）、不跨节点同步任何权限开关或会话正文。

### 依赖和待验证假设

- **无新增第三方依赖**：完全基于 Go 标准库 `crypto/tls`、`crypto/x509`、纯 Go SQLite 与原生 ES Module。
- **关键验证项**：
  1. 既有仅含 `ExtKeyUsageServerAuth` 的旧 `node.crt` 在 Go 1.27 系列 TLS 1.3 客户端 `Certificates: []tls.Certificate{m.TLS}` 与服务端 `ClientAuth: tls.RequestClientCert` 下可正常完成双向握手，并严格通过私钥持有验证（单元测试显式构造旧证书覆盖）。
  2. 普通 Go 单元测试夹具（临时回环端口，`network.Candidates()` 默认为空）通过可注入测试候选地址覆盖发现逻辑，真实无注入发现由 3 进程 `test-dev-nodes.ps1` 覆盖。
  3. [integration_test.go](../../../../internal/app/integration_test.go) 的 `pairNodes()` 改造为支持向已有组增量加入多节点的夹具，所有既有跨节点聊天/审批/图片/角色集成测试全部回归通过。

### 验收用例及预期可见结果

1. **首台建组与单端一键审批入组**：A 创建节点组 → B 发现并发起申请 → A 无需开弹窗在 Web 顶部横幅一键批准 → 双方立刻互通（默认仅聊天）。
2. **全员管理员与三节点零握手互通**：C 申请加入并由 B（非创建者）批准 → A、B、C 三方无需二次配对即双向互通，三方各自独立维护对另外两台的入站权限。
3. **申请临界态不卡死与单组互斥**：C 申请加入组 G 后主动取消并自建组 H → G 内成员尝试批准旧申请时返回失效且不写入 C，C 仅归属组 H。
4. **通过成员表过期的节点重加不被旧墓碑踢出**：C 离线期间 B 通过 A 入组又被移出（A 存 `gen=1 removed`）→ A 离线、C 上线 → B 通过 C 重加（C 分配 `max(B.last_gen=1, 0)+1 = 2`）→ A 上线同步后保留 B `gen=2 active`，不误踢。
5. **离线期间重加后仅非批准方在线恢复互通**：C 离线期间 B 通过 A 退组重加（新 `PairID`）→ A 关机，仅 B、C 在线 → `/v4/group/sync` 分层鉴权放行已知证书的新代际同步，B、C 立刻恢复互通，且 C 自动对旧 `PairID` 执行完整撤权（旧待批、生成与暂存附件全部失效）。
6. **老成员离线错过首次入组且批准方随后退组后自动互通**：A、B 已组网且 B 离线 → C 通过 A 首次入组 → A 主动退组 → B 上线后仅剩 B、C 在线 → B 对 A 收到 `410 left_group` 移出 A，C 向 B 发起 `/v4/group/sync` 经“首次认识同组新成员”校验（同 `group_id` + 合法候选来源 + 快照精确含 B 当前 `join_id`/证书）放行合并，B、C 自动互通，不发生永久分组。
7. **Commit 已落盘但回包丢失的幂等核对**：模拟申请方已提交入组但 `200` 响应丢失 → 批准方在 TTL 内用同一 `(request_id, join_id)` 再次核对/重试批准，申请方幂等返回成功，双方一致入组。
8. **单方面退出（含 2 人组离线）与单方面移出（含在线即时踢出与离线自愈）**：
   - A 移出在线成员 B 时，变更前目标快照立即将墓碑推送给 B 与其他在线成员，B 即时清组；
   - B 离线被移出后上线，首次同步收到权威 `410 member_removed` 立即清组且不复活；
   - 仅剩 A、B 时 A 离线期间 B 主动退组，A 上线后通过 `410 left_group` 自动收敛标 B 移除。
9. **重加权限重置与真实旧会话隔离**：在 Go 集成测试中建立真实跨节点会话（参照 [shared_chat_test.go](../../../../internal/app/shared_chat_test.go)），B 退组/被移出后重加同组，入站权限重置为默认安全值，旧会话归属、旧附件与旧待批均不继承给新关系。
10. **关网/降级边界与升级兼容**：`disabled`/`degraded` 下保留组查看、退组与本地移出且不发空地址；从 v7 升级至 v8 后旧配对与旧跨节点 `chat-reply` 书签清理干净，本机数据与本机角色委派书签完好保留。

---

## 实施与文档同步

### 实施步骤

1. **领域文档与 ADR 同步（实现前）**：
   - 新建 `docs/node/adr/006-tailnet-node-groups.md`，更新 [节点需求](../../../node/requirements.md)、[节点设计](../../../node/design.md)、[Web 需求](../../../web/requirements.md)、[Web 设计](../../../web/design.md)、[自动化覆盖清单](../../../automation/coverage.md) 及 [contracts/automation-coverage.json](../../../../contracts/automation-coverage.json)。
2. **数据模型、配置与存储升级（`internal/model`、`internal/config`、`internal/store`）**：
   - 在 `internal/model` 定义 `GroupState`、`GroupMember`、`JoinRequestView` 等结构，移除 `Peer.OutboundToken`、`Peer.InboundHash`。
   - 更新 `internal/config/roles.go`（`CurrentPeerProtocol = 4`）与 `internal/config/config.go`（Config v2 推进 `PeerProtocol` 且保持 `< 2` 护栏）。
   - 在 `internal/store/store.go` 与 `upgrade.go` 升级 `SchemaVersion` 至 `8`，实现 `upgradeToV8`（清旧 `peer`/`peer-info`/`pair-finalizing`/`group` 与非本机 `chat-reply` 书签）与单事务投影写入方法 `SaveGroupAndPeers`。
3. **Peer 节点组引擎与双向 mTLS（`internal/peer`）**：
   - 从旧 `pairing.go` 迁出需保留能力：`identity`、`certificateText`、证书验证迁至 `internal/peer/cert.go`，单次握手的 `candidate` 与并发探测放在 `group_discovery.go`；`Access`、`SetPermissions`（保留 `ExecuteGrant` 延续语义）迁至 `internal/peer/permissions.go`；随后移除 `pairing.go`、`pair_finalization.go`、`internal/store/pairing.go`。
   - 新增 `internal/peer/group.go`（状态读写、合并算法、`deriveRelationID`、同事务 `peer` 投影与旧快照收集、建组/改名/退组/移出）、`group_join.go`（内存态申请与待批、锁内快照 + 幂等 `commit`）、`group_sync.go`（Push-Pull 反熵与 `410` 权威解析）。
   - 更新 `internal/peer/peer.go`（客户端方法化挂接 `m.TLS`、`AuthenticateTLS`、`AuthenticateGroupSync`、保留既有连接池 key、新证书补 `ClientAuth`、`WithApprovalAccess` 改用 `groupMu`）与 `internal/peer/metadata.go`（`ProtocolVersion = 4`，`verifyUpdate()` 仅更新 `peer-info` 缓存、不写 `peer.Name`/`Endpoint`）。
4. **应用层路由与生命周期对接（`internal/app`）**：
   - 更新 [http.go](../../../../internal/app/http.go) 实现三层分路鉴权与 `/v4/group/*` 路由，同步更新 [api.go](../../../../internal/app/api.go) 挂载 `groupAPI()` 并移除旧 `/api/pair*` 路由。
   - 新增 `internal/app/group_api.go` 承接 9 个 `/api/group*` 端点；[node_network.go](../../../../internal/app/node_network.go) 迁出独立的 `/api/network/switch` 并改调 `CancelJoin()`；[peers_api.go](../../../../internal/app/peers_api.go) 保留 `GET`/`POST /api/peers` 并移除 `DELETE`；抽出统一撤权助手供改权、退组、移出、同步替换与 `410` 收敛共用。
   - 更新 [peer_metadata.go](../../../../internal/app/peer_metadata.go)：同步入口统一比对更新本机 `name`/`endpoint`（非空）与 `meta_seq`，`peerSyncLoop` 改为 6 并发先 `sync` 再刷 `/v1/info`。
5. **前端 UI、构建清单与双语同步（`web/`、`internal/i18n/`）**：
   - 将 `web/node-pairing.mjs` 替换为 `web/node-group.mjs`，同步更新 [web/embed.go](../../../../web/embed.go)、[web/index.html](../../../../web/index.html)、[web/node-controller.mjs](../../../../web/node-controller.mjs) 与 [web/node-network.css](../../../../web/node-network.css)。
   - 更新中英双语词表并运行 `node ./scripts/sync-i18n.mjs`。
6. **测试、`dev-nodes` 与发布脚本迁移**：
   - 更新 [scripts/release.ps1](../../../../scripts/release.ps1)（替换 `web-node-pairing` → `web-node-group`）、[scripts/test-dev-nodes.ps1](../../../../scripts/test-dev-nodes.ps1)（`-Count 3` 与 6 端口）、[tests/dev-nodes-browser.mjs](../../../../tests/dev-nodes-browser.mjs)。
   - 更新既有受影响 Go 测试（[peer_upgrade_test.go](../../../../internal/store/peer_upgrade_test.go)、[v7_upgrade_test.go](../../../../internal/store/v7_upgrade_test.go)、[integration_test.go](../../../../internal/app/integration_test.go)、[peer_listener_test.go](../../../../internal/app/peer_listener_test.go)、[peer_metadata_test.go](../../../../internal/app/peer_metadata_test.go)、[pair_recovery_test.go](../../../../internal/app/pair_recovery_test.go) 等）与前端测试 `tests/web-node-group.test.mjs`，补充全部新增验收用例覆盖（其中 `peer_metadata_test.go` 改为验证 `/v1/info` 仅更新缓存，名称与地址由 `group sync` 权威更新）。
   - 同步更新总览与用户文档（[README.md](../../../../README.md)、[docs/README.md](../../../README.md)、[全局需求](../../../overview/requirements.md)、[全局设计](../../../overview/design.md)、[路线图](../../roadmap.md)、[脚本指南](../../../../scripts/README.md)、[安装指南](../../../installation/quickstart.md)、[人工验收](../../../testing/acceptance.md)）。

### 必须更新的领域文档及实质内容

- [节点需求](../../../node/requirements.md) / [节点设计](../../../node/design.md) / `docs/node/adr/006-tailnet-node-groups.md`：更新 `NODE-02`、`NODE-08`、`NODE-NET-02`、`NODE-NET-04` 与协议架构为 Peer Protocol v4、Tailnet 去中心化节点组、三层分路 mTLS、三步入组、成员表反熵同步与 `groupMu → Store.mu` 锁层次契约。
- [Web 交互需求](../../../web/requirements.md) / [Web 设计](../../../web/design.md)：记录节点组边栏、SSE 实时待审批横幅、本机三态卡片、移出成员确认、组名输入防覆盖及节点组向导弹窗。
- [自动化覆盖清单](../../../automation/coverage.md) 与 [contracts/automation-coverage.json](../../../../contracts/automation-coverage.json)：替换 `/api/pair*` 为 9 个 `/api/group*` 人工例外登记，`/api/peers` 保持 `"node"`，替换测试索引 `tests/web-node-pairing.test.mjs` → `tests/web-node-group.test.mjs`。
- [项目 README](../../../../README.md)、[全局需求](../../../overview/requirements.md)、[全局设计](../../../overview/design.md)、[文档导航](../../../README.md)、[开发路线图](../../roadmap.md)、[脚本指南](../../../../scripts/README.md)、[安装指南](../../../installation/quickstart.md)、[人工验收](../../../testing/acceptance.md)：全面切换至节点组使用与 3 节点 `dev-nodes` 验证说明。

### 契约、配置、安装、测试和用户说明变化

- **Peer 协议版本**：`3 → 4`（不支持新老混跑）。
- **SQLite Schema 版本**：`7 → 8`（启动自动清理旧两两配对与非本机 `chat-reply` 书签，保留所有本机数据）。
- **配置文件 `config.json`**：字段不变，Config v2 启动自动推进 `PeerProtocol` 至 `4` 且保留原 `peer_listen`/`endpoint`。
- **安装脚本**：`install.ps1` 与 `install-local.ps1` 无需新增参数，继续按现有方式同步安装与配置 `17433` 防火墙规则。

### 日常操作的人类入口、公共操作、CLI/MCP 与等价测试

- **人工例外（`human`，见 [coverage.md](../../../automation/coverage.md) 与 `AUTO-19` / `NODE-AUTO-02`）**：
  - Web 新增 9 个端点 `/api/group`、`/api/group/discover`、`/api/group/create`、`/api/group/rename`、`/api/group/join`、`/api/group/join/cancel`、`/api/group/join/decision`、`/api/group/leave`、`/api/group/remove` 全部在 [contracts/automation-coverage.json](../../../../contracts/automation-coverage.json) 登记为 `"human"`——原因：涉及设备群组信任建立、撤销与成员变更，必须由本机认证 Web 人工操作。
  - `/api/peers` 继续登记为 `"node"`（读取由 `nodes_list`/`nodes_get` 覆盖，修改逐节点权限保留人工入口）。
- **既有公共读取与跨节点聊天操作保持不变**：
  - `nodes_list`、`nodes_get`、`nodes_capabilities` 与 `node_chat_read/send/stop/image_upload` 继续通过同事务投影的 `peer` 表对外暴露当前同组活跃成员及其角色目录与跨节点聊天能力，CLI/MCP 与 UI 结果一致。

---

## 规模与拆分评估

按物理行统计，包含注释与空行。新增后端按证书、权限、成员表、发现、申请和同步分开，分别为 52、42、237、151、335、212 行。组模型 39 行、单事务存储 71 行、HTTP 路由 161 行。Web 向导、组卡片和审批横幅合计 198 行。组专项测试分别为 peer 326、app 259、store 85、Web 296 行。

- 手写代码、脚本与测试均低于 800 行，最长为 656 行的 `internal/config/roles.go`。没有新增超过 100 行的函数。两份扁平 JSON 词表各 1375 行，保持统一键集以便占位符与死键检查。Web 与快捷输入的生成词表分别为 2128、1758 行，按生成文件排除。
- 既有较长函数保留原职责。`internal/app/app.go` 的 New（113 行）集中组装服务及回调，拆开会分散初始化次序。`web/node-controller.mjs` 的 nodeController（247 行）是共享选择、探活和写入代次的闭包工厂，已将组操作独立，继续拆分会扩大可变状态的传递范围。
- `internal/store/upgrade.go` 中既有 migrateV7Records（151 行）负责旧格式逐项转换，v8 单独实现，保留已有迁移逻辑。`internal/store/v7_upgrade_test.go` 的 TestV6ToV7LosslessUpgradeAndMediaLedger（129 行）复用同一旧库与媒体布局，顺序验证各表和媒体引用，避免重复造库。`internal/app/peer_listener_test.go` 的 TestLeadingZeroPortAllowsDiscoveryAndInFlightRetryCancelsOnClose（142 行）沿用原监听、关闭和重试生命周期，仅调整协议入口。未拆分既有超限文件。

---

## 验证与维护

### 验收场景与回归定位

| 场景 | 源码与断言 |
| --- | --- |
| 1 建组、发现、单端批准 | [三进程验证](../../../../scripts/test-dev-nodes.ps1) Test-DevGroup、Join-DevGroup，[集成夹具](../../../../internal/app/integration_test.go) requestJoin、pairNodes、TestTLSIdentityRevocationAndRetiredJobProtocol |
| 2 非创建者审批、三方互通 | Test-DevGroup、Test-DevChatAccess、Test-DevPermissions，[三标签页](../../../../tests/dev-nodes-browser.mjs) requestGroup、checkThemes、testWorkers、revoke |
| 3 取消、拒绝与互斥 | [组集成](../../../../internal/app/group_test.go) TestGroupCancelAndReject，[协议测试](../../../../internal/peer/group_test.go) TestGroupRequestExpiryAndRestart |
| 4 旧成员批准重加 | 组集成 TestGroupRejoinThroughStaleMember，协议测试 TestGroupMergeTotalOrder |
| 5 离线后直接替换关系 | 组集成 TestGroupReplacementDiscardsStagedImage，[审批](../../../../internal/app/peer_approvals_windows_test.go) TestGroupRejoinInvalidatesRealPendingApproval 在重新授权前校验原票据已撤销、原生成轮次收到取消 |
| 6 未见过的新成员与批准方离组 | 组集成 TestGroupUnknownMemberAfterApproverLeaves，协议测试 TestGroupIntroductionRequiresCurrentJoinAndCertificate |
| 7 提交回包丢失、并发申请与过期 | [提交恢复](../../../../internal/app/pair_recovery_test.go) TestJoinCommitRecoveryAfterAcknowledgementLoss、TestJoinLateRequestPreservesUnconfirmedApproval、TestJoinRequestArrivingAfterMembershipSync（迟到请求与同代重加），协议测试 TestGroupCommitAcknowledgedAfterPendingExpiry |
| 8 在线移出、离线退组与移出 | Test-DevGroup、[三进程主流程](../../../../scripts/test-dev-nodes.ps1)、组集成 TestGroupOfflineRemovalAndLeave、协议测试 TestGroupStaleGoneAndLockedApproval |
| 9 已有会话与旧授权隔离 | [共享聊天](../../../../internal/app/shared_chat_test.go) TestSharedChatRequiresExplicitJoinAndRetainsAuthors、checkReplacedPairing，另见场景 5 |
| 10 关闭、降级与升级 | 组集成 TestGroupDisabledLocalManagement、TestGroupDegradedManagement，[存储](../../../../internal/store/group_test.go) TestV8RetiresOnlyOldTrustAndRemoteBookmarks、TestGroupProjectionRollsBackAsOneTransaction，[配置](../../../../internal/config/roles_test.go) TestConfigV2PersistsV4AndKeepsListener |
| 证书、慢链路和元数据 | 协议测试 TestGroupLegacyClientSingleHandshake、TestGroupDiscoveryStableOrder，组集成 TestGroupBusinessRequiresCertificateGroupAndRelation，[握手](../../../../internal/app/pair_latency_test.go) TestJoinAcrossSlowTLSConnections 分别延迟发现与提交握手 11 秒，[元数据](../../../../internal/app/peer_metadata_test.go) TestPeerInfoRefreshOnlyCachesNameAndRejectsWrongNodeID |
| Web 与快捷输入 | [页面回归](../../../../tests/web-node-group.test.mjs) 覆盖关闭保留、慢请求取消、入组与拒绝后解锁、未入组刷新后仍显示申请失败、拒绝提示、SSE 横幅地址和编辑保护、权限方向、执行确认与默认审批、旧授权和迟到探测；[快捷输入回归](../../../../tests/chat-workspace.test.mjs) 覆盖退组/入组后收起态与 `@` 选择器实时刷新目录、清理残留 `recent` 及空白远端草稿回退本机；[覆盖守卫](../../../../tests/automation-coverage.test.mjs)核对 9 项人工例外、成员读取分类和模型工具限制。 |

### 仓库测试入口、复现方法和预期结果

- **后端 Go 单测与集成测试**：`go test ./...` 与 `go vet ./...`
  - 覆盖：成员表合并交换律/结合律/幂等性与墓碑/破平规则；老 `ServerAuth`-only 证书的双向 mTLS 握手与私钥校验；`WithApprovalAccess` 与组写入/投影无重入死锁；通过成员表过期节点重加不被旧墓碑误踢；离线重加后仅非批准方在线经 `/v4/group/sync` 恢复互通并对旧关系撤权；`commit` 回包丢失幂等核对；2 人组离线主动退组与离线被移出 `410` 收敛；真实跨节点会话重加隔离；Schema v7 → v8 升级保留本机数据并清旧回信书签。
- **前端与自动化覆盖守卫**：
  - `node ./scripts/sync-i18n.mjs`、`pwsh -NoProfile -File ./scripts/check-i18n.ps1`
  - `node ./scripts/verify-frontend-assets.mjs`、`node --test tests/*.test.mjs`（包含 `tests/automation-coverage.test.mjs` 与新建 `tests/web-node-group.test.mjs`）
- **本机 3 节点真实进程端到端验证**：
  - `pwsh -NoProfile -File ./scripts/test-dev-nodes.ps1`（及 `-Browser` 浏览器验证：真实隔离 3 进程、真实 TCP/mTLS/SQLite/Cookie，验证建组、发现、申请/取消、非创建者批准、A↔C 互通、单节点离线重启同步、主动退组、单方面移出、逐节点权限与 Worker/Cookie 隔离）。

### 工程验证结果

- 已在 Windows x64 上验证，使用 Go 1.27.4、Node.js v24.14.0、PowerShell 7.6.11。浏览器分支使用已有的 Playwright 1.66.0-alpha-2026-11-18 和 Edge 159.0.4402.55。
- 上述词表同步、双语检查、64 项前端资源校验、Go 静态检查与全包测试均通过。Node 测试 582 项通过，无失败或跳过。改动 Go 文件格式、差异空白和仓库 Markdown 相对链接及章节锚点检查通过。
- 三节点脚本的默认分支与 `-Browser` 分支均通过，覆盖独立身份、申请与审批、成员间通信、停机重启后同步、退组、移出、入站权限和 Worker 隔离。浏览器另验证双语、两种主题、窄屏和首次授权默认值。

### 前置环境和未覆盖平台

- 工程验证与 3 节点 `dev-nodes` 验证运行于 Windows x64；真实多台 Windows 经系统 Tailscale（含 DERP 中继）的跨机建组/入组/退组/移除留待用户实机验收。
- Linux/macOS 原生桌面与手机端仍遵循 [平台矩阵](../../../testing/platforms.md) 既有支持边界。

### 相关功能与领域文档链接

- [多节点助手网络](../agent-node-network/plan.md) · [可选跨节点联网与非阻塞 Tailscale](../optional-peer-networking/plan.md) · [单节点多角色系统](../multi-role-system/plan.md)
- [节点需求](../../../node/requirements.md) · [节点设计](../../../node/design.md) · [ADR-NODE-005](../../../node/adr/005-agent-network.md)

### 当前能力边界及后续工作

- V1 聚焦单节点最多单组、单人可信 Tailnet 与最简可靠同步；未来如有多组归属需求（一机同属工作组与家庭组）或原生桌面待审批气泡通知，可在本协议 v4 基础上增量扩展。
