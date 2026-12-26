# Wave 4A 协议契约加固、角色领域抽离、声明式自动化注册与核心装配根塑形重构计划

## 1. 背景与范围

延续 [Wave 3 平台原语沉淀与重复治理重构](../architecture-refactoring-wave3/plan.md)，本轮重构分两步（Step 1 领域契约与子域底座、Step 2 核心装配根与声明式注册收敛）对核心服务层与跨节点/自动化契约实施结构性塑形，消除隐式协议拷贝、散落存储桶名与硬编码分发分支，同时严格保持全部对外接口、锁序原子性、三层预算与跨节点安全边界 100% 等价。

涉及领域与权威文档：
- **全局设计（`docs/overview`）**：[全局设计](../../../overview/design.md)、[全局需求](../../../overview/requirements.md)
- **助手与持续会话（`docs/assistant`）**：[持续会话设计](../../../assistant/conversations.md)、[助手需求](../../../assistant/requirements.md)
- **自动化、CLI 与 MCP（`docs/automation`）**：[自动化设计](../../../automation/design.md)、[自动化需求](../../../automation/requirements.md)、[覆盖清单](../../../automation/coverage.md)
- **节点与权限（`docs/node`）**：[节点需求](../../../node/requirements.md)
- **开发治理（`docs/development`）**：[开发治理设计](../../design.md)、[开发治理需求](../../requirements.md)

工作范围：
- **Step 1 领域契约与子域底座加固**：
  - **`internal/conversation/wire` 协议元数据与显式跨节点白名单 DTO**：新增 [actions.go](../../../../internal/conversation/wire/actions.go)（`ActionMeta` / `ActionTransferKind` / `IsPeerAction` / `AllowPeerRequest` 与声明式动作注册表）、[peer_dto.go](../../../../internal/conversation/wire/peer_dto.go)（`PeerRequest` / `PeerResponse` 显式跨节点白名单投影，隔离内部 `CallContext` 与本机专有字段）及配套单测（[actions_test.go](../../../../internal/conversation/wire/actions_test.go)、[peer_dto_test.go](../../../../internal/conversation/wire/peer_dto_test.go)），并在 [protocol.go](../../../../internal/conversation/wire/protocol.go) 收口 `CallContext`。
  - **`internal/conversation` 内部职责模块化**：在 [service.go](../../../../internal/conversation/service.go) 内部将标题调度（`titleCoordinator`）与媒体草稿/暂存协调（`mediaDraftManager`）从巨型字段中理清边界，补齐 [runtime_test.go](../../../../internal/conversation/runtime_test.go) 与多角色槽/撤权/草稿单测。
  - **共享模型键、集中桶常量与纯事务清理**：在 [internal/model/model.go](../../../../internal/model/model.go) 沉淀 `ConversationMediaRefKey`（配 [model_test.go](../../../../internal/model/model_test.go)）；在 [internal/store/buckets.go](../../../../internal/store/buckets.go) 集中声明全部 `Bucket*` 常量，并在 [internal/store/role_delete.go](../../../../internal/store/role_delete.go) 收敛纯 `*sql.Tx` 的 `PurgeRoleDataTx`（配 [role_delete_test.go](../../../../internal/store/role_delete_test.go)）。
  - **对端活性统一核验与共享日志解码分页器**：在 [internal/peer/peer.go](../../../../internal/peer/peer.go) 新增 `Manager.VerifyActive` 统一承载活跃配对核验；在 [internal/localcommands/log_pager.go](../../../../internal/localcommands/log_pager.go) 新增 `ReadDecodedLogPage` 与 `PaginateDecodedLogPage`（配 [log_pager_test.go](../../../../internal/localcommands/log_pager_test.go)），统一底层字符集解码、分块 coalescing/splitting 与预算截断原语。
- **Step 2 `internal/automation` 声明式注册、`internal/roles` 独立领域包与 `internal/app` 装配根重塑**：
  - **`internal/automation` 声明式注册收敛**：在 [protocol.go](../../../../internal/automation/protocol.go)、[registry.go](../../../../internal/automation/registry.go)、[transport.go](../../../../internal/automation/transport.go)、[mcp.go](../../../../internal/automation/mcp.go) 与 [mcp_text.go](../../../../internal/automation/mcp_text.go) 中为 `Definition` 新增声明式元数据字段（`DataSchema`、`ScopeFamily`、`TimeoutPolicy`、`Reconciler`、`TextProjector`，均标记 `json:"-"` 保持线缆 JSON 与摘要稳定）；收敛 [transport.go](../../../../internal/automation/transport.go) 的裸操作名超时 `switch`、[automation_schemas.go](../../../../internal/app/automation_schemas.go) 的事后裸串回填、[automation.go](../../../../internal/app/automation.go) 的 `authorizeReceipt` 前缀猜测，并将 [automation_recovery.go](../../../../internal/app/automation_recovery.go) 原 162 行 `switch receipt.Name` 拆为 10 个分域恢复方法经 `Registry.ReconcileReceipt` 声明式分发；`AutomationDefinitions()` 支持零运行态副作用静态构造全部 109 项元数据。
  - **拆出独立领域包 `internal/roles`**：将原 `internal/app/role_service.go`（726 行，含 161 行 `PatchRole`）与 `internal/app/role_delete.go`（288 行）迁出为独立领域包 `internal/roles`（[service.go](../../../../internal/roles/service.go)、[metadata_sync.go](../../../../internal/roles/metadata_sync.go)、[delete.go](../../../../internal/roles/delete.go) 及 [service_test.go](../../../../internal/roles/service_test.go)），通过窄接口 `ChatBackend`/`RuntimeBackend`/`MetadataSyncer`/`Hooks` 依赖，零 UI/Web/WebView2/desktop/quickinput/顶层 `automation` 依赖；将 `PatchRole` 拆分为 `validatePatchInput`、`preparePatchPreconditions`、`applyPatchConfig`、`Patch`（均 ≤70 行）；完整保留角色硬删除跨原生数据/SQLite/配置更新的 L1 生命周期屏障与物理媒体 GC 阶段；`internal/app` 经 [roles_bridge.go](../../../../internal/app/roles_bridge.go) 持有 `*roles.Service` 并提供薄委托。
  - **重塑 `internal/app.App` 组合组件与正交私有锁**：在 [components.go](../../../../internal/app/components.go) 抽离 `shutdownCoordinator`、`webSessionStore`、`probeCoordinator`、`commandPickerState`、`batchTracker`，在 [role_directory.go](../../../../internal/app/role_directory.go) 抽离原 [local_delegation.go](../../../../internal/app/local_delegation.go) 前 244 行角色目录投影逻辑，`App` 结构体字段由 59 个降至 46 个。
  - **全量接入 Step 1 契约并消除平行重复**：[peer_chat.go](../../../../internal/app/peer_chat.go) / [peer_approvals.go](../../../../internal/app/peer_approvals.go) / [chat_agent_replies.go](../../../../internal/app/chat_agent_replies.go) / [automation_conversations.go](../../../../internal/app/automation_conversations.go) 全面切换至 `wire.PeerRequest`/`wire.PeerResponse` 白名单投影与 `Peers.VerifyActive`；[automation_logs.go](../../../../internal/app/automation_logs.go) 与 [chat_platform_command_logs.go](../../../../internal/app/chat_platform_command_logs.go) 接入 `localcommands` 共享日志分页器；[chat_platform_workers.go](../../../../internal/app/chat_platform_workers.go) 与 [automation_workers_wait.go](../../../../internal/app/automation_workers_wait.go) 用结构化 `workerHintFormatter` 取代正则改写英文提示词；[settings_service.go](../../../../internal/app/settings_service.go) 收口显式领域 `nodeConfigPatch` / `commitNodeConfigPatch` 消除两处 7 字段手动保活重复；[local_delegation.go](../../../../internal/app/local_delegation.go) 与 [chat_agent_replies.go](../../../../internal/app/chat_agent_replies.go) 共享委派回信抓取落库骨架；[batch_human.go](../../../../internal/app/batch_human.go) 为 [commands_batch_delete.go](../../../../internal/app/commands_batch_delete.go) 与 [workers_batch_close.go](../../../../internal/app/workers_batch_close.go) 提供轻量 1–32 项去重批处理辅助；`internal/app`、`internal/executor` 与 `internal/roles` 全量切换至 `store.Bucket*` 与 `http.Status*`。
  - **收紧架构与契约守卫**：在 [internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go) 将 `internal/roles` 纳入无 UI/Web/WebView2 守卫并新增专属规则，禁止 `internal/roles` 依赖 `internal/desktop` 子树或顶层 `internal/automation`；将 `internal/roles` 纳入 [guard-rules.json](../../../../internal/i18n/guard-rules.json) 的 `go_checked_dirs` 保持 i18n 四层守卫完整；将 [automation-coverage.json](../../../../contracts/automation-coverage.json) 与 [automation-coverage.test.mjs](../../../../tests/automation-coverage.test.mjs) 的 `native_actions` 权威入口同步指向 [actions.go](../../../../internal/conversation/wire/actions.go)。

## 2. 需求与契约边界

- 关联既有需求 ID（本轮为内部契约加固与职责塑形，不变更产品对外行为与覆盖映射）：
  - [全局需求](../../../overview/requirements.md)：`C07`（本机与配对节点一致会话与后台工作边界）、`C08`（单跳委派与停止语义）、`C10`（关闭执行权限后原审批失效且已启动后台工作继续）
  - [开发治理需求](../../requirements.md)：`DEV-02`（代码/测试/文档同一交付单元）、`DEV-04`（800 行职责评估与 1000 行/100 行软约束）、`DEV-10`（长期文档独立性与版本控制链接）、`DEV-11`（验证边界与可复现入口）、`DEV-13` / `DEV-14` / `DEV-15`（人类入口与 CLI/MCP 覆盖与单一权威规则）
  - [助手需求](../../../assistant/requirements.md)：`AST-CHAT-01` / `AST-CHAT-02` / `AST-CHAT-03` / `AST-CHAT-06` / `AST-CHAT-08` / `AST-CHAT-10` / `AST-CHAT-11` / `AST-CHAT-12`（持续会话多角色绑定、队列/收据/恢复、标题与后台结果）、`AST-PEER-01` / `AST-PEER-04` / `AST-PEER-05`（跨节点直聊、单跳委派与跨节点媒体传输）
  - [节点需求](../../../node/requirements.md)：`NODE-05` / `NODE-06` / `NODE-09`（目标节点权限/归属校验、人工审批边界、统一停机收尾）、`NODE-CHAT-01` / `NODE-CHAT-03`、`NODE-TOOLS-01`（多角色工具权限与 L1 门禁）
  - [自动化需求](../../../automation/requirements.md)：`AUTO-02` / `AUTO-03` / `AUTO-08` / `AUTO-09` / `AUTO-10` / `AUTO-12` / `AUTO-13` / `AUTO-14` / `AUTO-18`（共享领域服务、统一定义与 Schema、日志解码分页、批处理与预算限制、崩溃恢复对账）
- 兼容性边界：
  - 不变更任何对外 CLI/MCP 操作名（109 项与 [automation-coverage.json](../../../../contracts/automation-coverage.json) 1:1 保持一致）、HTTP 路由、JSON 线缆结构、错误码、配置 Schema 版本或 SQLite Schema 版本。

## 3. 设计要点与核心不变量

### 3.1 停机准入锁序原子性与正交私有锁（W4A-01）
- [components.go](../../../../internal/app/components.go) 的 `shutdownCoordinator` 严格保留原有嵌套停机准入锁序：`shutdown.mu -> (probes.IsRunning() || batches.Active()) -> Commands.BeginStop -> Chat.BeginStop -> Workers.BeginStop`，确保 `RequestStop` 与新后台任务/命令/聊天/Worker 准入之间的原子互斥不被撕裂；
- 正交无跨子域耦合的状态拆入各自私有叶子锁：`webSessionStore`（`sessions.mu`）、`probeCoordinator`（`probes.mu`）、`commandPickerState`（`picker.mu`）、`batchTracker`（`batches.mu`）及 `requestGate`（`requests.mu`），所有叶子锁绝不反向获取 `shutdown.mu`；`executeProbe` 在锁外执行 `Config.Update` 避免锁嵌套死锁。

### 3.2 声明式自动化注册、三层独立预算与动态超时（W4A-02）
- `automation.Definition` 声明式承载 `DataSchema`、`ScopeFamily`（`ScopeNode`/`ScopeCommands`/`ScopeConversations`/`ScopeWorkspaces`/`ScopeWorkers`/`ScopeRoles`/`ScopeNodeChat`/`ScopeNone`）、`TimeoutPolicy func(json.RawMessage) time.Duration`、`Reconciler` 与 `TextProjector`，全部标记 `json:"-"` 确保 `/v1/definitions` 线缆载荷与 Schema 摘要完全不变；
- **三层独立预算严格保留**：Automation 公共响应预算（64 KiB 普通 / 1 MiB `Large` / 44 KiB 业务视图预算）、MCP 48 KiB 文本投影预算（`maxMCPTextBytes`）及 Worker wait/平台工具预算（46 KiB / `workspace.PlatformResultBytes-1024`）各自独立执行；
- **动态超时策略不退化**：`MediaSendTimeoutPolicy`（按 `image_ids`/`attachment_ids` 数量动态调用 `wire.ChatTimeout`）、`NodeChatReadTimeoutPolicy`（`action=image_read|file_read` 动态放宽）与 `FixedChatTimeoutPolicy` 均在客户端与 `Server.ServeHTTP -> Registry.WriteTimeout` 两侧共用，且 `automation_coverage_test.go` 守卫全部 109 项 `ScopeFamily`、双端超时一致性与 15 项 `Reconciler` 声明；
- `reconcileAutomationOperationContext` 通过 `Registry.ReconcileReceipt` 派发至 10 个分域恢复方法，保留 `reconcileReceiptsBeforeTurnPrune` 与全部 15 个写操作的崩溃对账等价性。

### 3.3 跨节点显式白名单投影与配对/授权边界（W4A-04）
- [peer_chat.go](../../../../internal/app/peer_chat.go) 彻底消除 3 处手工置零黑名单字段，发送与接收均走 `wire.Request.ToPeerRequest()` / `wire.PeerRequest.ToRequest()` 与 `wire.Response.ToPeerResponse()` / `wire.PeerResponse.ToResponse()` 白名单投影，并统一经 `wire.AllowPeerRequest` 校验动作准入；
- 配对来源匹配（`pairSourceMatches` + `network.AllowsCandidate`）、`Peers.VerifyActive` 活性复核（收发两端及 `peer_approvals.go` / `chat_agent_replies.go` 统一调用，消除 3 处绕过 `peer.Manager` 的裸 `Store.Get("peer")`）、执行权限与审批修订核对、会话/附件所有权及响应到达后的二次配对活性复核 100% 保留。

### 3.4 独立领域包 `internal/roles` 与轻量去重边界（W4A-05）
- `internal/roles` 按完整角色领域内聚组织为 [service.go](../../../../internal/roles/service.go)（CRUD、归档/恢复、L1 屏障与拆解后的 `Patch` 四步子流程）、[metadata_sync.go](../../../../internal/roles/metadata_sync.go)（元数据漂移对账与 `last_local_role_id` 偏好）与 [delete.go](../../../../internal/roles/delete.go)（跨原生数据 → SQLite `PurgeRoleDataTx` → 配置移除 → `deleted` 墓碑及屏障外 `DrainMediaGC` 的可恢复删除状态机）；
- `Config` 设置修改使用 [settings_service.go](../../../../internal/app/settings_service.go) 的显式领域结构 `nodeConfigPatch` + `commitNodeConfigPatch`，拒绝反射通用合并，完整保留修订校验、凭据状态切换、诊断失效与 `Publication` 原子提交顺序；
- `automation_logs.go` 与 `chat_platform_command_logs.go` 复用 `localcommands.ReadDecodedLogPage` / `PaginateDecodedLogPage`，各自保留游标签发/鉴权/初始位置与 `prev_cursor` 预算计算语义；
- `chat_platform_workers.go` 与 `chat_platform_worker_pages.go` 通过结构化 `workerHintFormatter` 回调直接生成平台工具调用指引，彻底淘汰脆弱正则；
- `batch_human.go` 仅提供 60 行轻量泛型 `runHumanItemBatch[T any]` 处理 1–32 项去重校验与顺序 `DispatchHuman` 收集，不构造通用批处理框架。

### 3.5 架构依赖守卫收紧
[internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go) 将 `internal/roles` 加入 `non-ui-packages-no-ui-or-web-stack`（禁止依赖 `internal/quickinput`、`internal/quickinput/hdr`、`web`、`github.com/wailsapp/go-webview2`），并新增 `roles-domain-no-desktop-or-top-automation` 规则禁止 `internal/roles` 依赖 `internal/desktop` 子树或顶层 `internal/automation`。

## 4. 文件与函数规模评估

按[代码风格规范](../../code-style.md)与[800 行职责评估决策](../../adr/003-file-size-review.md)对 Wave 4A 全部 158 个代码、测试与契约/守卫配置文件（新增 18、修改 138、删除 2，另含 7 个同步更新的文档文件，合计 165 个文件）执行物理行数统计与 Go AST 函数规模核查：
- **零文件达到 800 行提醒值或 1000 行软上限**：`App` 结构体字段由 59 个降至 46 个，原 726 行 `role_service.go` 与 288 行 `role_delete.go` 迁出并拆分为 `internal/roles/{service.go(625), delete.go(230), metadata_sync.go(204)}`；全部 158 个非文档改动/新增文件中行数最高的前五位依次为 [internal/executor/role_metadata.go](../../../../internal/executor/role_metadata.go)（746 行）、[internal/conversation/service.go](../../../../internal/conversation/service.go)（741 行）、[internal/localcommands/log_pager.go](../../../../internal/localcommands/log_pager.go)（716 行）、[internal/chatmedia/store.go](../../../../internal/chatmedia/store.go)（649 行）与 [internal/roles/service.go](../../../../internal/roles/service.go)（625 行），全部严格低于 800 行。
- **经 Go AST 核实，本轮新增或扩张的超 100 物理行函数数量为 0**：原 161 行 `PatchRole` 拆为 4 个 ≤70 行子步骤，原 162 行 `reconcileAutomationOperationContext` 拆为 10 个分域恢复方法，5 个声明式注册函数同步收紧至 ≤95 行。
- **存量超 100 物理行函数在本次改动文件中的分布核对**：全部改动 Go 文件中共存在 11 个既有超 100 行函数，均未增长（2 个净缩短，9 个维持原长）：

| 函数 | 位置 | 物理行数（变化） | 本轮触及情况与内聚性评估 |
|---|---|---:|---|
| `New` | [app.go#L92-L207](../../../../internal/app/app.go#L92-L207) | 116（原 120，**-4**） | 装配 `*roles.Service` 与正交组件（净缩短 4 行），保持装配根初始化顺序清晰内聚 |
| `(*Registry).dispatchAuthorized` | [registry.go#L142-L278](../../../../internal/automation/registry.go#L142-L278) | 137（原 137，**0**） | 仅 1 处将重放对账改为调用 `r.ReconcileReceipt`，保持认证/幂等/限流/收据提交主流程完整内聚 |
| `(*RoleMetadataCoordinator).reconcileLocked` | [role_metadata.go#L357-L603](../../../../internal/executor/role_metadata.go#L357-L603) | 247（原 247，**0**） | 仅机械替换 1 处原始桶名为 `store.BucketRoleSync`，不越界重构元数据对账状态机 |
| `TestHarnessesModelsCLIMCPParityOverBudgetAndHotSync` | [automation_harnesses_models_test.go#L94-L301](../../../../internal/app/automation_harnesses_models_test.go#L94-L301) | 208（原 209，**-1**） | 仅移除多余的 `describeHarnessAutomationResults(reg)` 调用（净缩短 1 行），不越界拆分既有端到端测试 |
| `TestHarnessesModelsRealCLIAndMCPEndToEnd` | [automation_harnesses_models_test.go#L303-L487](../../../../internal/app/automation_harnesses_models_test.go#L303-L487) | 185（原 185，**0**） | 函数体 0 行改动，仅同文件修改其他测试 |
| `TestRoleLifecycleCreatePatchArchiveDeleteAndRecovery` | [role_lifecycle_test.go#L41-L196](../../../../internal/app/role_lifecycle_test.go#L41-L196) | 156（原 156，**0**） | 仅适配 `store.Bucket*` 常量，保持完整角色生命周期集成测试内聚 |
| `TestDeleteRoleCombinedIntegrityWatchDelegationPeerReplyAndDrafts` | [role_lifecycle_test.go#L328-L443](../../../../internal/app/role_lifecycle_test.go#L328-L443) | 116（原 116，**0**） | 仅适配 `store.Bucket*` 常量，保持删除完整性断言连贯 |
| `TestCrossNodeDelegationDeleteNoticeAfterInitialAnswer` | [role_lifecycle_test.go#L445-L548](../../../../internal/app/role_lifecycle_test.go#L445-L548) | 104（原 104，**0**） | 函数体 0 行改动，仅同文件修改其他测试 |
| `TestWebRolesAPIAndUIPrefLastLocalRole` | [roles_api_test.go#L66-L280](../../../../internal/app/roles_api_test.go#L66-L280) | 215（原 215，**0**） | 函数体 0 行改动，仅同文件末尾追加 `TestWebRolePatchValidationOrderHTTP` |
| `TestTitleJobReleaseDoesNotClearSubsequentInFlightForSameConversation` | [title_queue_test.go#L80-L250](../../../../internal/conversation/title_queue_test.go#L80-L250) | 171（原 171，**0**） | 仅适配 `s.titles` 内部字段路径，保持标题并发队列竞争测试完整 |
| `TestV6ToV7LosslessUpgradeAndMediaLedger` | [v7_upgrade_test.go#L14-L142](../../../../internal/store/v7_upgrade_test.go#L14-L142) | 129（原 129，**0**） | 仅适配 `store.Bucket*` 常量，保持无损迁移端到端校验连贯 |

## 5. 验收条件与可复现验证命令

验收条件：
1. `internal/archcheck/boundaries_test.go` 锁定 `internal/roles` 无 UI/Web/WebView2、无 `internal/desktop`、无顶层 `internal/automation` 依赖，并维持 Wave 1—3 全部既有依赖守卫通过。
2. 全仓 `go vet ./...`、`go test -count=1 ./...` 与 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...` 全绿，覆盖 `internal/roles`、`internal/archcheck`、`internal/store`、`internal/conversation/...`、`internal/localcommands`、`internal/peer`、`internal/automation/...` 与 `internal/app`（含 109 项 `TestAutomationCoverage` 声明式元数据守卫）。
3. 动态全量前端单测（`tests/*.test.mjs`）、四层 i18n 守卫与前端资源完整性校验全部通过。
4. 真实编译二进制 CLI/MCP 管道等价测试（`TestCLIAndRealMCPStdioSharePipeBusinessOperation`）与三节点回环回归（[test-dev-nodes.ps1](../../../../scripts/test-dev-nodes.ps1)）全部通过。
5. 全仓改动满足 `gofmt` 与 `git diff --cached --check`，全部新增/修改 Markdown 文档相对链接与锚点零死链且目标均受版本控制。

可复现验证命令（均在仓库根目录执行）：
- Go 静态检查、全量单测与架构守卫：`go vet ./...`、`go test -count=1 ./...`
- Linux 交叉编译：`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...`
- 动态全量前端单测：
  ```powershell
  $tests = @(Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File | Sort-Object Name | ForEach-Object { $_.FullName })
  node --test @tests
  ```
- 国际化四层守卫与前端资源完整性：`pwsh -NoProfile -File ./scripts/check-i18n.ps1 -Go go`、`node ./scripts/verify-frontend-assets.mjs`
- 真实二进制 CLI/MCP 管道等价验证：
  ```powershell
  go build -o out/wave4a-verify-bin/asterhand.exe ./cmd/asterhand
  $env:ASTERHAND_AUTOMATION_BINARY = (Resolve-Path out/wave4a-verify-bin/asterhand.exe).Path
  go test -count=1 ./internal/app -run '^TestCLIAndRealMCPStdioSharePipeBusinessOperation$'
  ```
- 三节点回环回归：`pwsh -NoProfile -File ./scripts/test-dev-nodes.ps1`

验证边界：
- 本轮工程验证在 Windows x64 仓库根目录执行，覆盖全仓 Go 单测、真实 Windows 命名管道 CLI/MCP 进程集成测试及三节点回环组网协议回归；Linux 侧覆盖 `CGO_ENABLED=0` 交叉编译与构建标签核查，未在真实 Linux/macOS 宿主执行原生运行时测试；
- 双机真实 Tailscale 跨节点与在线模型端到端验收沿用既有领域人工验收流程。
