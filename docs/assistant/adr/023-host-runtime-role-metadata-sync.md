# ADR-AST-023：宿主权威与运行时适配器角色元数据防漂移同步契约

- 状态：accepted（M0-7 原生 `identity-file` 解析与实时快照预检已通过，见 [M0 预检说明](../../development/features/multi-role-system/preflight.md)）
- 日期：2026-12-17
- 所属领域与需求：助手与会话、模型与运行时边界（`C12`、`C13`、`AST-CHAT-05`、`AST-CHAT-06`、`AST-PROMPT-01`）
- 替代 / 被替代记录：补充 [ADR-AST-003](003-provider-runtime-bundle-boundaries.md) 与 [ADR-AST-022](022-single-node-multi-role-architecture.md)；对 [ADR-AST-007](007-preserve-native-harness-prompts.md) 的身份与人设条款作局部修订

## 背景

在多角色系统中，Asterhand 宿主必须作为角色配置的权威存储，以便未来接入或替换不同对话运行时后端（如 OpenClaw、Hermes、DeepSeek Harness 等），不能把宿主业务真相直接绑定在某个运行时的私有文件格式上。

然而，运行时后端通常允许角色在对话中维护原生身份文件（如 OpenClaw 工作区的 `IDENTITY.md`）。若用户在聊天中让角色改名，后端更新了 `IDENTITY.md` 而宿主配置未更新，就会产生角色信息漂移；反之，若允许模型写盘后自动静默修改宿主配置，或宿主改名时无条件覆盖尚未确认的后端改动，都会引入安全越权（间接 Prompt 注入改名、制造重名）或静默丢改动风险。

## 决策

1. **后端无关的条件 CAS 与类型化基线契约（`RoleMetadataAdapter`）**：
   - 将“提取后端角色元数据”与“按预期源版本条件写回”封装在运行时适配层，公共配置与会话层不依赖具体后端文件布局。
   - 适配器声明 `SupportedMetadataFields() []string`（初版为 `["name"]`，数据结构按字段快照扩展）。
   - 引入类型化名称基线 `NameBaseline{Kind: uninitialized | native_placeholder | literal, Value}` 与类型化写回目标 `NameTarget{Kind: native_placeholder | literal, Value}`，明确区分“未初始化”“原生占位”“字面名称”“字段被删除”。
   - 核心接口强制携带 `SourceVersion`（文件存在性、原始内容哈希与后端身份）以防 TOCTOU：
     - `ExtractRoleMetadata(ctx, roleID) (MetadataSnapshot, error)`：纯只读、零模型调用，返回类型化提取值、`SourceVersion` 与 `SourceKind`（`structured` / `absent` / `unparseable`）。
     - `PushRoleMetadata(ctx, roleID, expected SourceVersion, desired RoleMetadata) (MetadataSnapshot, error)`：仅在当前后端源文件仍匹配 `expected` 时原子写回（支持写入 `literal` 或恢复 `native_placeholder`），写盘前对候选文件内容执行兼容解析与 round-trip 验证，失配返回版本冲突。
2. **OpenClaw 适配器的原生解析对齐与宿主专用安全写入**：
   - 选定工作区 `IDENTITY.md` 的 `Name` 字段作为唯一同步落点（不猜测自由文本 `SOUL.md`）。
   - **对齐锁定版 OpenClaw `2026.10.7` 原生解析行为**：兼容 `- Name: <value>`、`- **Name:** <value>`（大小写不敏感）以及双行模板占位（`- **Name:**\n  _(pick something you like)_`）。鉴于锁定版原生 `parseIdentityMarkdown` 会识别裸 `Name:` 行、读取代码块内 `Name:` 并由后出现的有效行覆盖前者，**凡原生可识别、宿主拟忽略且可能影响 OpenClaw 最终名称的内容（包括代码块内 `Name:`、重复有效 `Name` 行、歧义结构、非法 UTF-8 或超限文件）一律判为 `unparseable`**，杜绝“宿主认为一致、OpenClaw 实际读到另一个名字”的静默漂移；写回保留原文件换行风格、BOM 与其他段落。
   - 宿主与适配器共享严格名称校验：禁止控制字符、换行、Bidi 控制符、会被原生解析器剥离的首尾 Markdown 强调语法（如 `_name_`、`*name*`）以及锁定版原生占位词归一化值（如 `not set yet`、`pick something you like`）。
   - **独立于模型工具开关的宿主专用写回**：在 `internal/workspace` 内新增仅限受信宿主调用的极窄接口 `ReadIdentityDocument(ctx)` 与 `ReplaceIdentityName(ctx, expectedRevision, target)`，复用路径/句柄安全校验、工作区独占锁、版本前像与修订 CAS，工具关闭的角色仍可合法同步身份文件；绝不在通用 `Mutate` 上开设绕过权限的标志。
3. **统一 `ReconcileRoleMetadata` 三类操作与完整三方状态机**：
   - 宿主在 SQLite 独立记录（`role-sync`，含独立 `SyncRevision`，不污染 `config.json` 修订）中持久化 `SyncedBase (NameBaseline)`、`SyncedSourceHash`、`ObservedBackend`、`ObservedSourceHash`、`ObservedKind`、`Status`、`PendingWrite`、`AdapterVersion`。
   - 归档角色禁止自动写回（打开详情仅只读检测，恢复后再对账）。按角色串行化宿主改名、人工裁决与同步补偿；文件 CAS 成功但 SQLite 基线写回前崩溃时，重启先核对 `Host == Backend` 再推进基线。
   - 入口统一区分三种操作（彻底消除自动写回与人工覆盖的条款冲突）：
     - **`auto_reconcile`**（宿主改名、新建初始化、空闲补偿）：仅当角色未归档且后端仍匹配 `SyncedBase`（或可证明的新建非默认角色初始化）时才执行条件 CAS 写回；若后端已变化则转 `conflict`。角色忙时置 `host_ahead` + `PendingWrite=true`，待轮次完全释放后重新提取并三方比对。
     - **`adopt_backend`**（人工采纳后端名）：重新提取后端快照，在 `Config.Manager.Update` 锁内复核角色修订、名称合法性与活跃角色唯一性（含默认名保留检查）→ 更新宿主名并置 `NameDefault=false` → 推进基线 → 触发 `peerSync` 与桌面刷新。
     - **`keep_host`**（人工确认保持宿主名并写回）：允许覆盖已向用户展示并确认的 `backend_changed` / `conflict` 差异；要求角色空闲且当前完整 `SourceVersion` 仍与确认快照一致（确认后文件再变则拒绝并刷新状态，绝不延迟盲写）。若角色处于 `NameDefault=true`，`keep_host` 写回 `native_placeholder` 恢复原生占位并继续保持 `NameDefault=true`。若状态为 `unparseable`（如重复字段/代码块冲突/非法编码/超限），禁止通用 `keep_host` 自动覆盖，须先人工修复文件或通过明确展示修改范围的专用修复动作处理。
   - 完整状态转移表（`NameDefault=true` 时，宿主参与比较的值为 `native_placeholder`）：

| 场景 / 条件 | 状态 | 宿主动作 |
|---|---|---|
| 后端不支持该字段 | `unsupported` | 仅按规则注入系统提示词 |
| 文件读取失败、被占用或运行时暂不可用 | `unavailable` | 保留原基线，待后续事件复核 |
| 文件存在但含重复/代码块冲突/歧义/非法编码/超限 | `unparseable` | 禁止自动与通用覆盖，提示人工修复 |
| 全新安装或 v1 升级，`default` 为原生占位（`NameDefault=true`） | `in_sync` | 持久化 `native_placeholder` 基线，不写文件；切换界面语言不变更任何修订 |
| v1 升级首启，后端已有有效字面名（含 `Name: 助手` / `Name: Assistant`） | `backend_changed` | 保留宿主当前设置并等待人工一键确认 |
| 新建非默认角色，文件/字段尚未初始化 | `host_ahead` | 仅限可证明的新建初始化流程，安全写入并建 `literal` 基线 |
| 用户手动输入与当前默认译文相同的文字，或把已改名角色改回“助手” | `host_ahead` → `in_sync` | 视为明确字面命名，置 `NameDefault=false` 并走 `auto_reconcile` 写回 |
| 已有有效 `literal` 基线，后端 `Name` 字段被删除 | `backend_changed` | 禁止自动补写，等待人工确认恢复 |
| 宿主改名期间后端同时删除 `Name` 字段 | `conflict` | 等待人工显式裁决 |
| `Host == Backend`（同为 `native_placeholder` 或同 `literal` 值） | `in_sync` | 推进基线与哈希 |
| 仅 `Host` 相对基线变化（`Backend == SyncedBase`） | `host_ahead` | 经 `auto_reconcile` 条件 CAS 写回并推进基线 |
| 仅 `Backend` 相对基线变化（`Host == SyncedBase`） | `backend_changed` | 等待人工显式裁决 |
| `Host` 与 `Backend` 相对基线均变化且不同 | `conflict` | 等待人工显式裁决 |

   - 快速缓存跳过仅适用于稳定 `in_sync` 且 `PendingWrite == false`（同时匹配 `ObservedSourceHash`、`HostRoleRevision`、`SyncedBase`、`AdapterVersion`）；`host_ahead`、`unavailable`、`PendingWrite=true` 必须允许重新对账。
4. **对 [ADR-AST-007](007-preserve-native-harness-prompts.md) 的局部修订、安全承诺边界与全路径触发**：
   - 保留原生系统提示词和工作区角色文件；已明确登记的宿主字面名与用户自定义人设通过 `appendSystemContext` 补充；当 `NameDefault=true` 且后端仍为原生占位时，不向模型强制声明本地化名称“助手”。
   - **安全承诺边界**：未经人工确认的后端候选名称不得被宿主作为权威登记名、人设指令或配对公开名称注入与发布。OpenClaw 原生工作区上下文可能仍包含用户或模型修改后的身份文件内容，该内容不具备宿主授权效力，不参与工具授权、路由身份或信任决策。
   - 每轮固定 `(role_id, persona_revision, prompt_revision, policy_revision)` 提示词快照。
   - 触发点覆盖：工具修改 `IDENTITY.md`、`exec_command` 轮后对账、CLI/MCP `workspace_files_mutate`、文件版本恢复、节点启动恢复、进入本机角色聊天或打开 Web 角色详情时的轻量复核。
5. **显式人工确认与防自动化绕过（选项 A，`human` 例外）**：
   - 聊天顶栏（仅本机用户可见，远端隐藏）与 Web「设置 → 角色」以纯文本展示同步条，经专用人工端点 `POST /api/roles/{id}/metadata-sync/resolve`（本机登录 + Origin/CSRF，同时校验 `expected_role_revision`、`expected_source_hash`、`expected_sync_revision`）提交 `adopt_backend` 或 `keep_host`。
   - 当存在未决 `backend_changed` 或 `conflict` 时，CLI/MCP `roles_patch` 禁止修改 `name` 字段（返回 `human_required`），防止自动化读取候选名后经普通改名接口绕过人工裁决。

## 备选与后果

- **备选 A：以 OpenClaw 工作区文件作为唯一权威源**
  - 缺点：强耦合 OpenClaw 私有格式，多运行时难以扩展；关闭工具或目录异常时破坏路由权威；模型可直接篡改全局角色目录。
- **备选 B：本机直聊触发后端改名时自动同步回宿主**
  - 缺点：网页抓取或外部文档读取仍可能通过间接 Prompt 注入诱导模型修改 `IDENTITY.md`，且角色名会广播给全部配对设备并出现在全局 `@` 与审批卡片中；显式一键确认以极低交互成本守住安全边界。
- **备选 C：宿主改名时无条件覆盖 `IDENTITY.md`**
  - 缺点：会静默抹掉用户在聊天中刚做过、尚未点击同步确认的后端改名。
- **后果与限制**：
  - 聊天中要求角色改名后需点击一次同步条「采纳新名称」才能同步到宿主全局与配对设备；同步前偏移状态明确可见，不发生隐性漂移。
  - 不支持结构化身份提取的未来运行时返回空字段列表，状态记为 `unsupported`，由宿主配置与系统提示词单向主导。

## 验证与关联

- 功能计划：[multi-role-system/plan.md](../../development/features/multi-role-system/plan.md)
- 关联决策：[ADR-AST-003](003-provider-runtime-bundle-boundaries.md)、[ADR-AST-007](007-preserve-native-harness-prompts.md)、[ADR-AST-022](022-single-node-multi-role-architecture.md)
- 验证要点：单测覆盖全部 13 行三方状态机转移、`NameBaseline`/`NameTarget` 类型化占位与 `keep_host` 恢复占位、`IDENTITY.md` 原生解析一致性（含 `- Name:`、`- **Name:**`、双行占位、裸标签、代码块内 `Name:` 与重复行判 `unparseable`）、round-trip 写前验证、工具关闭态宿主专用写回、角色忙延迟对账、归档只读禁写回、三修订 TOCTOU 拒绝及 CLI/MCP 防绕过拦截。
