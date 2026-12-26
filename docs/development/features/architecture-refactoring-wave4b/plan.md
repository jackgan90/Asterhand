# Wave 4B 工作区子包解耦、OpenClaw 契约收敛与 Worker 适配器结构塑形重构计划

## 1. 背景与范围

延续 [Wave 4A 协议契约加固、角色领域抽离、声明式自动化注册与核心装配根塑形重构](../architecture-refactoring-wave4a/plan.md)，本轮重构沿两条独立主线并行实施后统一集成收口：
- **主线 1（工作区子包解耦与 OpenClaw 契约收敛）**：沉淀零内部依赖叶子包 `internal/roleidentity` 永久解除 `internal/config` 与 `internal/executor` 边界风险；按阶段拆解 `RoleMetadataCoordinator.reconcileLocked`；建立 OpenClaw 插件与 Go 侧共用的单一归一化规则源 `normalize-rules.json` 及跨语言黄金向量回归；将 `internal/workspace` 按高内聚职责重组为 `contract` 共享契约包及五个彼此零横向依赖的功能子包（`exec`、`web`、`media`、`platformbridge`、`transport`）。
- **主线 2（Worker 服务内部协作者与原生适配器结构塑形）**：将 `internal/workers.Service` 内部状态按职责收口为四个由 `Service.mu` 统一保护的内部协作者（`residentPool`、`interactionCoordinator`、`contextDeliveryCoordinator`、`modelCatalogManager`）；通过 `acpDialect` 接口彻底剥离通用 ACP 内核对 Antigravity / DeepSeek 的具体分支（`acp_*.go` 零 `agy` 引用）；引入声明式 `AdapterDescriptor` 消除服务层散落的 Harness ID 条件分支；沉淀帧级 `ndjsonRPCTransport` 供 Codex、ACP、Claude 与模型探测共享，同时保留各适配器专有的协议交互与投递语义。
- **架构守卫与治理收口**：收紧 `internal/archcheck/boundaries_test.go` 与 `internal/i18n/guard-rules.json`，同步更新全部受影响权威文档与相对链接，完成全量 Go/Node/跨平台/SDK 预检/CLI-MCP 工程验证门禁。

涉及领域与权威文档：
- **执行器与工具（`docs/executors`）**：[执行器与工具设计](../../../executors/design.md)、[执行器需求](../../../executors/requirements.md)
- **助手与本机工具能力（`docs/assistant`）**：[本机工具能力与运行时适配](../../../assistant/runtime-capabilities.md)、[助手设计](../../../assistant/design.md)、[助手需求](../../../assistant/requirements.md)
- **测试与验证（`docs/testing`）**：[测试设计](../../../testing/design.md)
- **开发治理（`docs/development`）**：[路线图](../../roadmap.md)、[文档导航](../../../README.md)、[代码风格](../../code-style.md)、[800 行职责评估决策](../../adr/003-file-size-review.md)

工作范围明细：
- **角色原生身份叶子包与元数据对账分解**：
  - 新增纯零内部依赖包 [internal/roleidentity/placeholder.go](../../../../internal/roleidentity/placeholder.go)（配 [placeholder_test.go](../../../../internal/roleidentity/placeholder_test.go)），集中维护锁定版 OpenClaw 2026.10.7 `NormalizeOpenClawIdentityValue` 与 `IsOpenClawIdentityPlaceholder`，由 [internal/config/roles.go](../../../../internal/config/roles.go) 与 [internal/executor/identity_doc.go](../../../../internal/executor/identity_doc.go) 共同复用，彻底杜绝 `internal/config` 依赖 `internal/executor`。
  - 在 [internal/executor/role_metadata.go](../../../../internal/executor/role_metadata.go) 将原 247 行 `RoleMetadataCoordinator.reconcileLocked` 分解为 8 个职责单一的阶段函数（`isInSyncCacheHit`、`handleExtractError`、`classifyAutoReconcile`、`tryAutoPushHostName`、`reconcileAutoLocked`、`verifyExpectedRevisions`、`handleAdoptBackend`、`handleKeepHost`），主分发函数收紧至 43 行。
- **OpenClaw 共享参数归一化规则与跨语言黄金向量**：
  - 新增 [normalize-rules.json](../../../../internal/executor/workspaceplugin/normalize-rules.json)，在 [schema.go](../../../../internal/executor/workspaceplugin/schema.go) 中通过 `//go:embed` 导出 `NormalizeRules`；保持 [web-normalize.mjs](../../../../internal/executor/workspaceplugin/web-normalize.mjs)、[media-normalize.mjs](../../../../internal/executor/workspaceplugin/media-normalize.mjs)、[platform-normalize.mjs](../../../../internal/executor/workspaceplugin/platform-normalize.mjs) 的同步零 SDK 函数契约不变并从共享 JSON 读取规则边界，配套 Go 侧 [web/rules.go](../../../../internal/workspace/web/rules.go)、[media/rules.go](../../../../internal/workspace/media/rules.go)、[platformbridge/normalize.go](../../../../internal/workspace/platformbridge/normalize.go) 及跨语言黄金向量回归（[web-normalize-vectors.json](../../../../tests/web-normalize-vectors.json)、[media-normalize-vectors.json](../../../../tests/media-normalize-vectors.json)、[web-media-normalize.test.mjs](../../../../tests/web-media-normalize.test.mjs)、[web/normalize_test.go](../../../../internal/workspace/web/normalize_test.go)、[media/normalize_test.go](../../../../internal/workspace/media/normalize_test.go)、[platformbridge/normalize_test.go](../../../../internal/workspace/platformbridge/normalize_test.go)）。
- **`internal/workspace` 六子包拆分与窄适配器装配**：
  - [internal/workspace/contract](../../../../internal/workspace/contract/types.go)（`types.go`、`errors.go`、`exec_types.go`、`platform_types.go`、`summary.go`）：集中承载工作区公共 DTO、错误码与目标摘要规则，直接内部依赖仅限 `internal/platform/sandbox`。
  - 五个彼此零横向依赖、无父包反向依赖的功能子包：[internal/workspace/exec](../../../../internal/workspace/exec/service.go)（`service.go`、`manager.go`、`policy.go`、`policy_rules.go`、`approval.go`、`verify.go`、`command_parse.go`、`foreground.go`、`background.go`、`control.go`、`quota.go`、`result.go`、`shutdown.go`、`reparse_windows.go`、`reparse_other.go`）、[internal/workspace/web](../../../../internal/workspace/web/service.go)（`service.go`、`search.go`、`fetch.go`、`ssrf.go`、`rules.go`、`proxy_windows.go`、`proxy_other.go`）、[internal/workspace/media](../../../../internal/workspace/media/read.go)（`read.go`、`pdf.go`、`pdf_windows.go`、`pdf_other.go`、`rules.go`）、[internal/workspace/platformbridge](../../../../internal/workspace/platformbridge/dispatch.go)（`dispatch.go`、`normalize.go`）与 [internal/workspace/transport](../../../../internal/workspace/transport/transport.go)（`transport.go`、`multi.go`）。
  - 父包 `internal/workspace` 经窄宿主与适配器桥（[exec_host.go](../../../../internal/workspace/exec_host.go)、[web_adapter.go](../../../../internal/workspace/web_adapter.go)、[media_adapter.go](../../../../internal/workspace/media_adapter.go)、[transport_adapter.go](../../../../internal/workspace/transport_adapter.go)）装配五个子包并对外保持全部既有公共类型别名与方法签名 100% 兼容。
- **`internal/workers` 服务协作者与适配器解耦**：
  - 将 `workers.Service` 内部字段收口为四个由 `Service.mu` 保护的协作者：[service_residents.go](../../../../internal/workers/service_residents.go)（`residentPool`）、[service_interactions.go](../../../../internal/workers/service_interactions.go)（`interactionCoordinator`）、[service_context_delivery.go](../../../../internal/workers/service_context_delivery.go)（`contextDeliveryCoordinator`）与 [service_model_catalog.go](../../../../internal/workers/service_model_catalog.go)（`modelCatalogManager`）。
  - 新增 [acp_dialect.go](../../../../internal/workers/acp_dialect.go) 定义 `acpDialect` 接口，由 [deepseek_adapter.go](../../../../internal/workers/deepseek_adapter.go) 与 [agy_adapter.go](../../../../internal/workers/agy_adapter.go) 各自实现方言逻辑，`acp_session.go` / `acp_transport.go` / `acp_turn.go` / `acp_updates.go` / `acp_result.go` / `acp_config.go` / `acp_interactions.go` 实现彻底 Harness 无关（零 `agy` 引用）。
  - 新增 [adapter_descriptor.go](../../../../internal/workers/adapter_descriptor.go) 定义声明式 `AdapterDescriptor` / `DescribedAdapter`，集中声明各 Harness 能力标志、启动超时、线缆帧预估、工作区写 ACL 校验与启动错误分类。
  - 新增 [ndjson_rpc_transport.go](../../../../internal/workers/ndjson_rpc_transport.go) 与 [codex_session.go](../../../../internal/workers/codex_session.go)，由 Codex、ACP、Claude 与 Codex 模型探测共享帧级 NDJSON 扫描、写前校验/上限帧写入、整型请求 ID 待回包映射、stderr 尾缓冲与关闭排空（配套 [adapter_descriptor_and_transport_test.go](../../../../internal/workers/adapter_descriptor_and_transport_test.go)）。
- **架构与国际化守卫收紧**：
  - [internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go) 将 `internal/roleidentity` 与 `internal/executor/workspaceplugin` 锁定为零内部依赖纯叶子包，将 `internal/workspace/contract` 锁定为最小平台依赖，新增 `config-no-executor`、`workspace-subpackages-no-parent-or-upper-layers` 及五个子包互不依赖规则，并将 `internal/config` 与 `internal/workspace/...` 纳入无 UI/Web/WebView2 守卫。
  - [internal/i18n/guard-rules.json](../../../../internal/i18n/guard-rules.json) 新增 `internal/roleidentity` 至 `go_checked_dirs`（`internal/workspace` 已通过递归遍历覆盖全部 6 个新子包）。

## 2. 需求与契约边界

- 关联既有需求 ID（本轮为纯结构塑形与边界加固，不改变任何对外产品行为、API 契约、权限语义或存储 Schema）：
  - [执行器需求](../../../executors/requirements.md)：`EXEC-TOOLS-01` / `EXEC-TOOLS-06`（工作区文件/脚本/联网/媒体/平台桥受控执行与取消排空）、`EXEC-HARNESS-01` / `EXEC-HARNESS-05` / `EXEC-HARNESS-07` / `EXEC-HARNESS-08` / `EXEC-HARNESS-13` / `EXEC-HARNESS-14`（多 Harness 适配器契约、交互仲裁、停机对账、模型目录与上下文投递）
  - [助手需求](../../../assistant/requirements.md)：`AST-TOOLS-01` / `AST-TOOLS-11` / `AST-TOOLS-12`（本机工具能力与 OpenClaw 插件规范化契约）
  - [开发治理需求](../../requirements.md)：`DEV-02`（代码/测试/文档同一交付单元）、`DEV-04`（800 行职责评估与 1000 行/100 行软约束）、`DEV-10`（长期文档独立性与版本控制链接）、`DEV-11`（验证边界与可复现入口）
- 兼容性边界：
  - `internal/workspace` 对外保留全部既有导出符号与类型别名，`internal/workers` 对外保留全部既有接口、错误码、SQLite Schema v3 与 44/46 KiB 预算策略，OpenClaw 插件保留全部 26 项工具名、同步归一化契约及 SDK 预检不变量。

## 3. 设计要点与核心不变量（含计划评审约束落实）

### 3.1 同步 JS 归一化契约保留与共享 `normalize-rules.json`
- 拒绝将 OpenClaw 插件内的 `web-normalize.mjs`、`media-normalize.mjs`、`platform-normalize.mjs` 改为异步加载，保持所有参数规范化函数为**纯同步、零 SDK 依赖**导出，避免在工具 `before_tool_call` / 同步参数校验路径引入微任务竞态；
- 数值范围、枚举值、别名表、编码映射与正则模式统一沉淀于 [normalize-rules.json](../../../../internal/executor/workspaceplugin/normalize-rules.json)，Node 侧直接静态读取、Go 侧通过 `//go:embed` 嵌入，并由黄金向量单测双端交叉验证完全一致。

### 3.2 `internal/roleidentity` 纯叶子包与 `config-no-executor` 永久隔离
- [internal/roleidentity](../../../../internal/roleidentity/placeholder.go) 仅依赖 Go 标准库 `strings`，向 `internal/config/roles.go` 与 `internal/executor/identity_doc.go` 提供同一份 OpenClaw 2026.10.7 占位符归一化逻辑；
- `internal/archcheck` 同时锁定 `internal/roleidentity` 零内部依赖以及 `internal/config` 禁止直接或传递依赖 `internal/executor/...`，彻底堵死配置层反向耦合执行器层的风险。

### 3.3 `internal/workspace` 六子包边界与锁序不变量
- 依赖方向严格单向收敛：`internal/workspace`（装配协调根）→ `{exec, web, media, platformbridge, transport}`（五子包彼此零横向依赖、零父包依赖、零 UI/Web/desktop/app/executor 依赖）→ `internal/workspace/contract`（最小平台依赖）→ `internal/platform/*`；
- **锁外封存准备不变量**：[batch_seal.go](../../../../internal/workspace/batch_seal.go) 的 `prepareSealPlans` 坚持在释放 `Service.mu` 与 `sched.mu` 后执行桥接预检与路径规划，再按 `Service.mu -> sched.mu` 锁序复核提交，不因拆分引入长持锁；
- **无锁读取 Peer DB 不变量**：[peer_approval.go](../../../../internal/workspace/peer_approval.go) 的 `checkExecGrant` 严格在工作区与执行器锁之外调用策略回调查询对端授权修订，避免锁嵌套死锁；
- **错误码原样透传**：`*sandbox.Error`（如 `sensitive_path_denied`）经 `workspace/exec`、父包 `exec_host.go` 与 `workspace/transport` 完整保留错误码而不折叠为 `io_error`。

### 3.4 `workers.Service` 统一 `Service.mu` 下的 `*Locked` 内部协作者
- `residentPool`、`interactionCoordinator`、`contextDeliveryCoordinator` 与 `modelCatalogManager` 均设计为无独立互斥锁的包内状态协作者，所有变更方法以 `*Locked` 后缀显式要求调用方持有 `Service.mu`；
- 由此保证常驻进程摘取与续期、交互仲裁与 `SessionAutoApprove` 落盘、未落盘对账/迟到 ACK 冲刷以及模型目录策略代际撤权继续在单一临界区内与轮次、工作树写锁和 SQLite 事务保持原子一致，零新增锁序死锁风险。

### 3.5 `acpDialect` 零 `agy` 耦合、声明式 `AdapterDescriptor` 与帧级 `ndjsonRPCTransport`
- `acpDialect` 覆盖启动、能力声明、初始化校验、会话元数据、会话/轮次配置、角色提示前缀、首条审批事件、回包等待（含 Antigravity 同轮插话交接）、错误映射、流式更新过滤、服务端请求处理及未知停止原因分类，确保 `internal/workers/acp_*.go` 中 `agy` 引用数为 **0**；
- `AdapterDescriptor` 声明式承载能力位、默认/自定义启动超时（如 Antigravity 90s）、线缆帧预估器、工作区 ACL 检查器与启动错误分类器，新接入 Harness 无需在 `service_*.go` 中散落增加 `switch harnessID`；
- `ndjsonRPCTransport` 严格限定在**帧级传输边界**（stdout 行扫描上限、带 `maxWireBytes` 与 `beforeWrite` 门禁的写帧、整型请求 ID 待回包映射、stderr 尾缓冲与 `closeAndDrain`），绝不强行抽象各协议差异化的握手、ACK 等待、通知路由、迟到回执恢复与上下文投递状态机。

### 3.6 架构与 i18n 守卫规则汇总
[internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go) 本轮新增守卫在 Windows 与 Linux 生产依赖图上均通过验证：
- 纯叶子包新增：`internal/roleidentity: nil`、`internal/executor/workspaceplugin: nil`；
- 契约包锁定：`internal/workspace/contract` 直接内部导入仅允许 `internal/platform/sandbox`，传递内部依赖仅允许 `internal/platform/*` 与 `internal/i18n`；
- 跨层与横向禁止规则新增：`config-no-executor`、`workspace-subpackages-no-parent-or-upper-layers`（禁止父包 `internal/workspace`、精确 `internal/executor` 及 UI/Web/desktop/app 子树）、`workspace-{web,exec,media,platformbridge,transport}-no-siblings`（五子包两两隔离），并将 `internal/config` 与 `internal/workspace/...` 纳入 `non-ui-packages-no-ui-or-web-stack`。

## 4. 文件与函数规模评估

按[代码风格规范](../../code-style.md)与[800 行职责评估决策](../../adr/003-file-size-review.md)对 Wave 4B 全部 167 个新增/修改的代码、测试与规则配置文件（另有新增 1 个、同步更新 12 个 Markdown 文档文件）执行真实物理行数（含注释与空行）与 Go AST 函数规模核查：
- **零文件达到 800 物理行提醒值或 1000 行软上限**：
  - 全部非文档改动/新增文件中行数最高的前五位依次为 [context_delivery_test.go](../../../../internal/workers/context_delivery_test.go)（766 行）、[context_round2_fixes_test.go](../../../../internal/workers/context_round2_fixes_test.go)（764 行）、[process_windows_test.go](../../../../internal/workers/process_windows_test.go)（760 行）、[host_read_windows_test.go](../../../../internal/workspace/host_read_windows_test.go)（744 行）与 [role_metadata.go](../../../../internal/executor/role_metadata.go)（733 行，较 Wave 4A 净缩短 13 行）；
  - 全部生产文件中最大者为 [role_metadata.go](../../../../internal/executor/role_metadata.go)（733 行），其余核心新建/重构文件均保持紧凑（[codex_session.go](../../../../internal/workers/codex_session.go) 608 行、[boundaries_test.go](../../../../internal/archcheck/boundaries_test.go) 585 行、[exec_host.go](../../../../internal/workspace/exec_host.go) 435 行、[transport.go](../../../../internal/workspace/transport/transport.go) 381 行、[ndjson_rpc_transport.go](../../../../internal/workers/ndjson_rpc_transport.go) 380 行、[service.go](../../../../internal/workers/service.go) 362 行、[service_residents.go](../../../../internal/workers/service_residents.go) 335 行、[contract/types.go](../../../../internal/workspace/contract/types.go) 321 行、[service_model_catalog.go](../../../../internal/workers/service_model_catalog.go) 265 行、[adapter_descriptor.go](../../../../internal/workers/adapter_descriptor.go) 212 行、[service_interactions.go](../../../../internal/workers/service_interactions.go) 167 行、[service_context_delivery.go](../../../../internal/workers/service_context_delivery.go) 153 行、[normalize-rules.json](../../../../internal/executor/workspaceplugin/normalize-rules.json) 143 行、[acp_dialect.go](../../../../internal/workers/acp_dialect.go) 45 行、[placeholder.go](../../../../internal/roleidentity/placeholder.go) 38 行）。
- **经 Go AST 核实，本轮新增或扩张的超 100 物理行生产函数数量为 0**：原 247 行 `(*RoleMetadataCoordinator).reconcileLocked` 已拆解为 43 行主入口及 8 个 ≤75 行阶段函数；全部新增生产函数均 ≤100 物理行。
- **存量超 100 物理行生产函数在本次改动文件中的分布核对**（共 3 项，均维持原长零扩张）：

| 函数 | 位置 | 物理行数（变化） | 本轮触及情况与内聚性评估 |
|---|---|---:|---|
| `ParseIdentityMarkdown` | [identity_doc.go#L115-L216](../../../../internal/executor/identity_doc.go#L115-L216) | 102（原 102，**0**） | 仅将占位符判定委派至 `roleidentity.IsOpenClawIdentityPlaceholder`，保持 `IDENTITY.md` 解析状态机完整内聚 |
| `RewriteIdentityName` | [identity_doc.go#L276-L391](../../../../internal/executor/identity_doc.go#L276-L391) | 116（原 116，**0**） | 函数体无逻辑扩张，保持行区间定位、BOM 保留与往返核验内聚 |
| `(*Service).commitSealedBatch` | [batch_seal.go#L121-L222](../../../../internal/workspace/batch_seal.go#L121-L222) | 102（原 102，**0**） | 仅配合锁外 `prepareSealPlans` 与子包类型别名适配，保持批次原子提交、冲突检测与释放调度器锁后落盘顺序完整内聚 |

- **存量超 100 物理行测试函数核对**：改动测试文件中共有 28 个既有超 100 行集成/竞态测试函数（位于 `internal/workers/*_test.go`），全部仅做内部字段路径适配或零逻辑扩张（其中 `TestCodexLocalEOFWithUnconfirmedJobEvictsDeadResident` 与 `TestCodexIdleEOFBetweenTurnsFailsCleanlyAndNextTurnReopens` 均净缩短 1 行），不越界拆分既有端到端测试。

## 5. 验收条件与可复现验证命令

验收条件：
1. `internal/archcheck/boundaries_test.go` 在 Windows 与 Linux 生产依赖图上均通过，永久锁定 `internal/roleidentity`、`internal/executor/workspaceplugin`、`internal/workspace/contract`、`config-no-executor` 及 `internal/workspace/*` 五子包互不依赖与跨层隔离。
2. 全仓 `go vet ./...`、`go test -count=1 ./...`（含 `internal/workspace` 全量及 `TestExecSensitivePathDeniedPropagatesErrorCode`）与 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...` 全绿。
3. 使用本机锁定 OpenClaw 运行时包的 `TestWorkspacePluginSDKPreflight` 通过（覆盖视觉模型、纯文本模型与工具关闭三种生产配置）。
4. 全量 Node 单测（`tests/*.test.mjs`，含新增 `web-media-normalize.test.mjs`）、四层 i18n 守卫（`scripts/check-i18n.ps1`）与前端资源校验（`scripts/verify-frontend-assets.mjs`）全部通过。
5. 真实 CLI/MCP 编译烟测及 `internal/automation/...` / `cmd/...` 测试通过；`git grep -n "agy" internal/workers/acp_*.go` 零命中；全仓所有 Markdown 相对链接零死链且目标均受版本控制。

可复现验证命令（均在仓库根目录执行）：
- Go 静态检查、全量单测与架构守卫：`go vet ./...`、`go test -count=1 ./...`
- 锁定 OpenClaw 运行时 SDK 离线预检：`go test -v -count=1 ./internal/executor -run '^TestWorkspacePluginSDKPreflight$'`（自动探测 `out/local-install/dependencies-*` 或通过 `ASTERHAND_CHAT_NODE` / `ASTERHAND_CHAT_ENTRY` 指定）
- Linux 交叉编译：`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...`
- 动态全量前端与归一化黄金向量单测：
  ```powershell
  $tests = @(Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File | Sort-Object Name | ForEach-Object { $_.FullName })
  node --test @tests
  ```
- 国际化四层守卫与前端资源完整性：`pwsh -NoProfile -File ./scripts/check-i18n.ps1`、`node ./scripts/verify-frontend-assets.mjs`
- 真实 CLI/MCP 二进制构建与自动化回归：
  ```powershell
  go build -o out/wave4b-verify-bin/asterhand-cli.exe ./cmd/asterhand-cli
  go build -o out/wave4b-verify-bin/asterhand-mcp.exe ./cmd/asterhand-mcp
  go test -count=1 ./internal/automation/... ./cmd/...
  ```
- ACP 方言静态隔离核查：`git grep -n "agy" internal/workers/acp_*.go`（期望无命中，退出码 1）

验证边界：
- 本轮工程验证在 Windows x64 仓库根目录执行，覆盖全仓 Go 单测、锁定 OpenClaw 2026.10.7 + Node 24.22.1 离线 SDK 预检、全量 Node 契约与黄金向量单测、四层 i18n 守卫及真实 CLI/MCP 构建回归；Linux 侧覆盖 `CGO_ENABLED=0` 交叉编译与依赖图核查，未在真实 Linux/macOS 宿主执行原生运行时测试；
- 涉及真实双机 Tailscale 跨节点、真实在线模型对话及 Playwright 桌面浏览器 UI 用例继续沿用既有领域人工与专项验收流程。
