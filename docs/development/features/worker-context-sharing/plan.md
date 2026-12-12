# 跨 Harness 点时上下文共享计划（`worker-context-sharing`）

## 基本信息

- **功能名称**：`worker-context-sharing`（跨 Harness 协作时的点时上下文冻结、确定性清洗与首轮单请求原子投递）
- **目标与用户价值**：
  1. 解决跨 Harness 协作讨论（如 A 提出方案、B 批判反驳或给出替代方案）时，发起方 A 必须手工总结并大段拼接背景的 token 浪费与信息失真问题；
  2. 在 `workers_create` 时刻由 Asterhand 服务端按已验证来源在本地冻结 A 当前活动分支（或同工作区既有 Asterhand Worker）截至该截点、允许共享的可见对话历史，穿透上下文压缩与切窗边界完成零 LLM 成本的确定性清洗、脱敏与编码后预算裁剪并原子落盘；
  3. 在该 Worker 首次有效 `workers_send` 启动目标 B 时，将冻结快照与首轮业务提示词合并为**单条原生请求**一次性投递给 B；**B 零工具调用依赖**（禁用 `asterhand` MCP，不读取 A 的源目录或凭据目录，不污染项目工作树），第 2 轮起自动复用 B 的原生会话不再重发。
- **状态**：**已完成实现、工程验证、独立代码审查收敛、本机 Windows x64 跨厂商实机测试与用户验收**。
- **关联 Rxx / Cxx / 领域需求 ID**：
  - 关联既有需求：`R10`、`R19`、`R20`；
  - 新增领域需求：`EXEC-HARNESS-14`（[执行器需求](../../../executors/requirements.md)）、`AUTO-HARNESS-09`（[自动化需求](../../../automation/requirements.md)）、`WEB-HARNESS-06`（[Web 需求](../../../web/requirements.md)；`WEB-HARNESS-05` 已分配给轮次时间线）。
- **相关领域 requirements / design 链接**：
  - [执行器需求](../../../executors/requirements.md)、[执行器设计](../../../executors/design.md)
  - [自动化需求](../../../automation/requirements.md)、[自动化设计](../../../automation/design.md)、[日常操作覆盖清单](../../../automation/coverage.md)、[CLI 与 MCP 使用](../../../automation/usage.md)
  - [Web 需求](../../../web/requirements.md)、[Web 设计](../../../web/design.md)
  - [多 Coding Harness 中介计划](../multi-harness-broker/plan.md)、[跨 Harness Worker 记忆控制计划](../worker-memory-control/plan.md)、[开发路线图](../../roadmap.md)
  - [前置验证记录](preflight.md)
- **ADR**：[ADR-009：跨 Harness 点时上下文共享](../../../executors/adr/009-cross-harness-context-sharing.md)，记录放弃双步 `thread/inject_items`、首版暂不做同厂商原生 fork、以 OS `GENERIC_READ` + Win32 SQLite SHM 共享字节锁镜像实现绝对零写入事务一致读、首版关闭无 `_meta` 扫描回退及面向合作型同账户 Harness 的会话来源边界取舍。

---

## 范围

### 本次实现（首版 MVP）

#### 1. 可测产品承诺与信任边界
- **产品承诺**：在 `workers_create` 确认的合法来源和冻结截点（`frozen_at`）上，Asterhand 提取该活动分支允许共享的可见对话历史，标明压缩切窗、缺失与裁剪，在该 Worker 的首次有效 `workers_send` 中以单请求一次性向指定 B 投递；B 无需读取 A 的源文件或调用 Asterhand 工具即可引用原方案、指出已推翻的前提并给出替代意见，同时保证不串窗、不纳入截点之后或已撤回分支的内容、不污染原任务正文。
- **诚实信任边界（沿用 `EXEC-HARNESS-10`）**：本机 Windows 同当前用户账户下，外部 Harness 与 Asterhand 运行于同一 OS 用户空间。受管入口（`harness:<id>`）提供的是**面向合作型外部 Harness 的防串窗、防误选、OS 只读最小白名单读盘与可撤销策略执行**，不宣称能阻断同一 Windows 账户下的恶意进程伪造环境变量或自构请求；无 `--caller` 入口对应 `asterhand-local-user`（本机当前用户显式全量自动化入口，不将其等同于“人类在场”）。

#### 2. 平台与能力画像拆分声明（`internal/harnesses`）
`Capabilities` 新增两项正交只读能力声明：
- `supports_context_source: bool`：表示**当前运行平台与适配器已实现该 Harness 的安全只读来源读取**（不代表单次具体调用必然验证成功）；非 Windows 平台在实现对应句柄防逃逸原语前一律返回 `false`。
- `supports_context_receive: bool`：表示该 Harness 作为目标 Worker B 支持接收首轮单请求冻结上下文快照。

Windows x64 首版静态能力矩阵（依据[前置验证](preflight.md)）：

| Harness | `supports_context_source`（Windows x64 / 其他平台） | `supports_context_receive` | 说明 |
|---|---|---|---|
| `antigravity` | `true` / `false` | `true` | [官方 CLI Worker](../antigravity-worker/plan.md) 可接收首轮快照。作为发起方时 CLI 走官方环境变量，MCP 仅接受逐请求 `_meta.conversationId`（缺失即拒返回 `source_session_unverified`） |
| `codex` | `true` / `false` | `true` | MCP 走逐请求官方 `params._meta`（`threadId` + `turn_id` + `callId`）；CLI 走官方环境变量；支持 `paginated`（含 `history_base`、revert 物理分段与切窗穿透） |
| `claude-code` | `true` / `false` | `true` | MCP/CLI 均走官方注入的 `CLAUDE_CODE_SESSION_ID`；支持主祖先链与穿透 `compact_boundary`/`isCompactSummary` |
| `deepseek-harness` | `false` / `false` | `true` | `caller_managed=false`，首版不作为宿主来源，可作为 B 接收其他 Harness 快照 |

#### 3. 公共 API / CLI / MCP 契约与幂等边界（`internal/automation` & `internal/app`）
- **向后兼容与严格解码**：
  - `workers_create` 省略 `context_source` 时行为与现状完全一致（无共享）；旧库缺失快照记录按无共享解释；
  - 在 Go 解码与领域校验层严格拒绝 `"context_source": null`、`{}`（缺 `mode`）、非法枚举、互斥字段、非规范大小写、未知字段与重复键，一律返回 `invalid_parameters`；
  - **保持 `workers_create` 不支持 `batches_submit`**（`Batch: false`，`PrepareItem` 预检直接返回 `invalid_parameters`，零扫描、零 Worker、零快照）。
- **`workers_create` 新增可选字段 `context_source`**：
  - `mode="caller_session"` 示例（受管调用可省略 `source_harness` 与 `source_session_id`；严禁出现 `source_worker_id`）：
    ```json
    {
      "mode": "caller_session",
      "max_bytes": 65536
    }
    ```
  - `mode="worker"` 示例（仅传 `source_worker_id` 与可选 `max_bytes`；严禁出现 `source_harness` / `source_session_id`）：
    ```json
    {
      "mode": "worker",
      "source_worker_id": "wkr_...",
      "max_bytes": 65536
    }
    ```
  - 字段规则：
    - `mode`（传了 `context_source` 时必填字面枚举：`"none"` | `"caller_session"` | `"worker"`）；`"none"` 时其余子字段均须省略；
    - `mode="caller_session"`：
      - 受管调用（`Principal.CallerID != ""`）：`source_harness` 可省略或必须等于 `Principal.CallerID`（不等返回 `forbidden`），且该 Harness 在当前平台须 `supports_context_source == true`；
      - 本机全量入口（`Principal.CallerID == ""`，无 `--caller`）：必须显式传入 `source_harness` 与 `source_session_id`（不依赖模糊扫描，也不套用任何 `CollabCallerEpoch`）；
    - `mode="worker"`：
      - 读取源 Worker 复用 `workers_get` 同等读授权：**要求 `Principal.Role("read")` 且 `Principal.Require("workers", source_worker_id)`**（按源 `WorkerID` 而非 `HarnessID` 鉴权），并校验源 Worker 与目标具有相同的规范化 `workspace_root` / `workspace_id`；创建目标 Worker 另按既有 `execute` + `Require("workers", target_harness_id)` 鉴权；
    - `max_bytes`（可选整数，`4096..131072`，默认 `65536`）：**脱敏并经 `xml.EscapeText` 转义封装后的最终完整快照 XML 的 UTF-8 字节上限**。
- **受控传输线索与 `operations.Hash` 幂等分离**：
  - `automation.Request`（`internal/automation/protocol.go`）顶层新增可选定型结构体：
    ```go
    type SourceHint struct {
        SessionID string `json:"session_id,omitempty"` // <= 128B，严格字符集校验
        TurnID    string `json:"turn_id,omitempty"`    // <= 128B（如 Codex _meta.x-codex-turn-metadata.turn_id）
        CallID    string `json:"call_id,omitempty"`    // <= 128B（如 Codex _meta.callId 或 CODEX_TOOL_CALL_ID）
        Origin    string `json:"origin,omitempty"`     // "mcp_meta" | "mcp_env" | "cli_env"
    }
    ```
  - 经 `Client.remoteCall` → `transport.go` `Decode[Request]` → `automation.Call.SourceHint` 透传；**严禁透传任何客户端目录路径**（如 `ANTIGRAVITY_APP_DATA_DIR`），所有读盘根由服务端基于 `os.UserHomeDir()` 固定构造；服务端绝不因 `origin="cli_env"` 放宽授权或工作区校验；
  - **幂等隔离**：`operations.Hash(value)` 仅计算规范化业务参数（`workerCreateInput`），**绝不包含 `Request.SourceHint`、扫描时间或文件长度**；`registry.go` 仅对 `fresh == true` 执行选源与冻结，已有收据重放（`!fresh`）直接返回原收据或对账，即使重试时换窗、环境变量为空或 A 源文件已删改也绝不重新选源。
- **收据摘要、实时视图与原任务正文隔离**：
  - `workers_create` 响应收据与 `OperationLookup` 共用同一不可变投影 `CreateContextSummary`（仅存不可变创建事实：`snapshot_id`、`source_mode`、`source_harness`、`frozen_bytes`、`source_windows`、`compaction_mode`、`truncated`），绝不混入事后变化的实时交付状态；
  - `Worker.ContextSnapshot` 实时视图（`workers_get` / `workers_list` / `minimalWorkerSummary` / MCP 双通道投影）统一从权威表 `worker_context_snapshots` 投影实时五态 `status`、`source_ref`（<= 80B）、`warnings`（最多 8 条、单条 <= 160B）、`turns_included`、`turns_omitted`、`source_turns_expired`、`budget_version`、`frozen_at`、`expires_at`、`attempt_turn_id`、`delivered_turn_id`、`body_purged`，严守 8 KiB 收据、44 KiB 领域视图与 48 KiB MCP 文本预算；
  - **原任务正文存储边界**：首轮发起方提交的原始 `prompt` 继续由 `turn_prompts` 表保存，`Turn.PromptPreview` 按既有 240B 上限截取，`workers_result(part="prompt")` 仅返回原始 `prompt`，操作收据仅存 <= 8 KiB 有界摘要；冻结快照正文绝不写入 `turn_prompts`、操作收据、运行日志或错误回显。

#### 4. 分厂商原生窗口归属机制（基于 PF-01 / PF-12 / PF-14 实证）
彻底取消任何模糊日志扫描回退，三家来源全部统一走**可验证的逐请求或进程级宿主原生会话身份**：

1. **Codex（`codex-cli 0.171.0`）**：
   - **MCP 入口**：`asterhand-mcp` 从 `request.Params.Meta` 提取 `threadId`（回落 `sessionId` / `x-codex-turn-metadata.thread_id`）、`x-codex-turn-metadata.turn_id` 与 `callId` 写入 `SourceHint`（`origin="mcp_meta"`），逐请求原生隔离，零扫描；
   - **CLI 入口**：`asterhand-cli` 仅当显式 `--caller codex` 且开启 `caller_session` 时读取 `CODEX_THREAD_ID`（回落 `CODEX_SESSION_ID`）与 `CODEX_TOOL_CALL_ID` 写入 `SourceHint`（`origin="cli_env"`）。
2. **Claude Code（`claude 2.1.330`）**：
   - **MCP 入口**：`asterhand-mcp` 在 `caller=="claude-code"` 时直接读取宿主注入的进程环境变量 `CLAUDE_CODE_SESSION_ID` 写入 `SourceHint`（`origin="mcp_env"`），零扫描；
   - **CLI 入口**：`asterhand-cli` 仅当显式 `--caller claude-code` 时读取 `CLAUDE_CODE_SESSION_ID` 写入 `SourceHint`（`origin="cli_env"`）。
3. **Antigravity（`1.5.13`）**：
   - **CLI 入口**：`asterhand-cli` 仅当显式 `--caller antigravity` 时读取 `ANTIGRAVITY_CONVERSATION_ID` 写入 `SourceHint`（`origin="cli_env"`），零扫描；
   - **MCP 入口**：**仅接受逐请求 `request.Params.Meta` 携带的 `conversationId`**（`origin="mcp_meta"`），**绝不读取 MCP 进程环境变量 `ANTIGRAVITY_CONVERSATION_ID`**，且首版关闭无 `_meta` 日志扫描回退——请求缺失 `_meta.conversationId` 时（即便进程环境变量非空）一律明确拒绝返回 `source_session_unverified`（提示改用 `asterhand-cli --caller antigravity` 或 `mode="worker"`）。
4. **显式 `source_session_id` 一致性核验**：
   - 受管调用（`Principal.CallerID != ""`）：若同时有已证来源（`SourceHint.SessionID`）与显式 `source_session_id`，两者不等直接拒绝 `source_session_mismatch`；若受管入口无 `SourceHint.SessionID`，直接拒绝返回 `source_session_unverified`。

#### 5. OS 内核级只读读盘、Win32 共享锁零写入 WAL 镜像与工作区校验（依据 PF-11 / PF-13 / PF-15）
新建独立包 `internal/contexts`，不放宽 `harnesses.ValidateWorkspacePath` 对 Worker 项目目录的拦截：
- **服务端固定受信根与白名单文件**：
  - Codex：`<UserHome>/.codex/sessions/<YYYY>/<MM>/<DD>/rollout-*.jsonl`；
  - Claude：`<UserHome>/.claude/projects/<encoded-cwd>/<uuid>.jsonl`；
  - Antigravity：`<UserHome>/.gemini/antigravity/conversation_summaries.db`（及伴随 `-wal`、仅用于只读字节锁的已有 `-shm`）与 `<UserHome>/.gemini/antigravity/brain/<uuid>/.system_generated/logs/transcript.jsonl`；
  - 严禁打开任何认证、配置或全局状态文件（`auth.json`、`config.toml`、`.claude.json`、`.credentials.yaml`、`state_*.sqlite` 等）。
- **Windows 句柄级防逃逸（复用 `internal/workspace/files_windows.go` 原语）**：
  - 逐级固定父目录句柄（`FILE_FLAG_OPEN_REPARSE_POINT` 拒绝目录级 symlink/junction）；
  - 所有文件一律仅以 **`GENERIC_READ`** + 共享读/写/删权限 + `OPEN_EXISTING` 打开（绝不创建文件、绝无写权限、绝不映射宿主文件内存），校验 `FILE_ATTRIBUTE_REPARSE_POINT == 0` 且 `BY_HANDLE_FILE_INFORMATION.NumberOfLinks == 1`（阻断硬链接），再从同一句柄操作（零 TOCTOU）。
- **Antigravity 活跃 WAL 绝对零写入与内核锁事务一致镜像（依据 PF-13 / PF-15 实证）**：
  - 针对锁定驱动 `modernc.org/sqlite v1.61.0` 原位打开含 `-shm` 的 WAL 库会可写映射更新 `aReadMark` 的行为，**严禁在 `~/.gemini/antigravity` 原位打开 SQLite**；
  - 统一经上述 `GENERIC_READ` 只读安全句柄（总上限 `64 MiB`，无任何写权限或内存映射）配合 **SQLite Win32 标准共享字节锁**（`LockFileEx(LOCKFILE_FAIL_IMMEDIATELY)`，仅需 `GENERIC_READ`）锁定拷贝窗口：
    1. **打开 `hDB` 并加 SQLite DB 共享锁**：按 Win32 SQLite 协议先对 `PENDING_BYTE`（`0x40000000`, 1B）加共享锁 → 对 `SHARED_FIRST`（`0x40000002`, 510B）加共享锁 → 释放 `PENDING_BYTE`，阻断任何回滚日志写、`locking_mode=EXCLUSIVE` 及 WAL 关闭/恢复的排他锁；
    2. **分支 1（已有 `-shm`，活跃 WAL）**：以 `GENERIC_READ + OPEN_EXISTING` 打开已有 `hSHM`（绝不创建 `-shm`、绝不 `CreateFileMapping`），对 `WIN_SHM_DMS`（字节 `128`, 1B）及 `WAL_WRITE_LOCK`/`WAL_CKPT_LOCK`/`WAL_RECOVER_LOCK`/`WAL_READ_LOCK(0)`（字节 `120..123`, 4B）加非阻塞共享锁；随后经固定父目录复验 `.db` 与 `-shm` 仍指向完全相同的 `(VolumeSerialNumber, FileIndex)`（排除锁前被解链换代）且不存在活跃 `-journal`；**在持锁期间**打开可选 `hWAL`（`GENERIC_READ`），将 `.db` 与 `-wal` 拷贝至 Asterhand 独占私有临时目录后立即解锁关闭全部宿主句柄；
    3. **分支 2（无 `-shm`，空闲库或非 WAL）**：在持有 DB 共享锁期间核验 `-shm` 与活跃 `-journal` 均不存在，拷贝 `.db` 与可选 `-wal` 至私有临时目录；**释放 DB 共享锁前再次复验** `-shm` 与 `-journal` 仍不存在且 `.db`/`-wal` 文件身份与大小未变（若期间有写者新建了 `-shm` 则放弃副本并按分支 1 重试）；
    4. **隔离查询与清扫**：在 Asterhand 私有临时目录打开副本 `tmp/db`（私有 `-shm` 仅生成于私有临时目录，打开后立即设 `PRAGMA query_only = ON` 执行只读 `SELECT` 并关闭删除；节点启动时清扫异常崩溃遗留的 `asterhand-ctxmirror-*` 临时目录）；
    5. **忙退与诚实降级**：遇非阻塞锁冲突（`ERROR_LOCK_VIOLATION`）、`-shm` 解链换代、活跃 `-journal` 或副本异常时有界重试最多 3 次（退避 `30ms`/`60ms`/`100ms`），仍无法取得稳定锁截面则诚实返回 `source_index_unavailable`。PF-15 已在 `modernc.org/sqlite v1.61.0` 与独立原生 C `sqlite3 3.51.2` 跨进程实证：拷贝期间内核阻断并发写入与 `wal_checkpoint(TRUNCATE)`、不阻塞并发读、且宿主 `.db`/`.db-wal`/`.db-shm` 哈希与纳秒 `mtime` **100% 零变化、零新文件创建**。
- **严格同工作区归属裁决（不使用 `WorktreeKey`）**：
  - 源会话（含 Codex `history_base` 祖先链每一段）记录的 `cwd` / `workspace_uris` 必须与目标 Worker 的规范化 `workspace_root` **完全相同（`harnesses.SamePath`）**；
  - Antigravity `workspace_uris` 仅允许解析后为单一工作区且与 `workspace_root` 相同，多根工作区首版拒绝返回 `context_workspace_mismatch`。
- **披露权限与脱敏边界**：
  - 认证文件靠白名单与 `GENERIC_READ` 句柄校验保证零接触；可见对话文本按固定确定性正则脱敏（Bearer Token、OpenAI/Anthropic/GitHub/AWS Key、PEM 私钥块替换为 `[REDACTED:<kind>]`），不宣称识别任意无特征人工口令；
  - 带有 `pending` 快照的 Worker 仅允许创建者同一 `ActorID`（或本机全权 `asterhand-local-user`）触发首次 `workers_send`；一旦快照投递给 B，任何拥有该 B 读取或续问权限的主体（按 `workers_get` / `workers_send` 实际主体与 scope 授权，可选 `workspace_id` 参数仅作防误控核验、本身不构成授权）均可能从 B 的回复中间接看到 B 引用的历史论据。

#### 6. 精确活动分支还原、冻结时点与叶段字节上限、实际线帧三层预算
- **明确冻结截点、叶段排他字节上限与 `frozen_at` 定义**：
  - 打开活动叶段 `GENERIC_READ` 句柄后立即在同一句柄上调用 `GetFileInformationByHandle` 固定其文件身份 `(VolumeSerialNumber, FileIndex)`、当前物理大小 **`leafEndOffset`** 与冻结时间戳 `frozen_at`，并通过 `io.LimitReader(file, leafEndOffset)` 严格限定**绝不读取超过 `leafEndOffset` 的任何后续追加字节**；读取结束后再次核验同一句柄与固定父目录下路径的文件身份未变且 `currentSize >= leafEndOffset`（若中途被截短或换代替换则拒绝导出，返回 `source_lineage_incomplete`）；
  - 在 `[0, leafEndOffset)` 内仅解析完整换行结束行（仅活动叶段允许忽略 `leafEndOffset` 处的未写完半行；祖先段仍强制校验完整记录边界），并按 `SourceHint.CallID` / `TurnID` 精确排除本次正在执行的工具调用自身；若无法唯一确定活动分支，明确拒绝返回 `source_branch_ambiguous`。
- **四类确定性 `SourceReader`**：
  1. **CodexReader（依据 PF-03 / PF-04 / PF-10 / PF-14）**：
     - 解析每个 rollout 文件的**物理 rollout ID**（文件名后缀 `_<physical_id>` 优先，否则 `<logical_id>`），按 `session_meta.id == <logical_id>` 收集全部属于该逻辑线程的物理分段并按 `history_base.thread_id`（物理 ID）建图；
     - 定位唯一活动物理叶段：若只有 1 个出度为 0 的叶段则直接选中；若存在多个兄弟叶段（如多次 `thread/revert` 产生分支），凭 `SourceHint.TurnID`（匹配 `task_started.turn_id`）或 `SourceHint.CallID` 锁定唯一活跃叶段，仍无法唯一确定则拒绝 `source_branch_ambiguous`；
     - 沿 `history_base` 递归回溯祖先物理段（最大链深 `16`，防环检测），每个父段**严格按 `end_byte_offset` 精确落在完整记录边界并逐行校验累计 `ordinal < end_ordinal_exclusive`**；仅允许活动叶段忽略末尾未写完半行；缺父段或边界失配返回 `source_lineage_incomplete`；
     - `history_mode == "paginated"` 仅以 `event_msg:item_completed`（`UserMessage`/`AgentMessage`）为对话权威（消除 `response_item:message` 重复）；传统非 `paginated` rollout 仅取真实 `user`/`assistant` `response_item:message` 并支持 `event_msg:thread_rolled_back` 按 `num_turns` 裁剪已撤回轮次；
     - 穿透所有 `compacted` 边界记录窗口与压缩模式，流式跳过超大行中的加密块与工具 schema（单行 `32 MiB`、全链 `64 MiB` 上限）；白名单提取明文 `update_plan`、文件补丁与命令执行为单行摘要；严格丢弃 `reasoning` 与 `notes.*`/`history.*` 密文参数（`gAAAAAB...`），并在 `warnings` 注明远端加密笔记未包含。
  2. **ClaudeReader（依据 PF-06）**：
     - 字节级预判跳过 `api-request-blob`/`attachment`/`atis-latch` 巨型噪音行；
     - 过滤 `isSidechain == true` 与 `thinking` 块，依据最后一条 `last-prompt.leafUuid`（或验证后的最新主干节点 `uuid`）沿 `parentUuid`（遇 `compact_boundary` 时沿 `logicalParentUuid` 穿透压缩边界）反向追溯**唯一主祖先链**再正序输出，确保已分叉/撤回死分支绝不混入；断链或无法确定活动叶节点拒绝 `source_branch_ambiguous`；
     - 识别 `system:compact_boundary` 划分窗口，将紧随的 `user(isCompactSummary == true)` 标为历史摘要（与原文分列不重复计数），同时穿透保留压缩前原始对话；工具调用折为单行摘要。
  3. **AntigravityReader（依据 PF-07）**：
     - 白名单提取 `USER_INPUT`、`PLANNER_RESPONSE.content`（排除 `thinking`），`GENERIC` 与 `tool_calls` 折为单行摘要。
  4. **WorkerReader（`mode="worker"`）**：
     - 通过单次受限只读查询（绝不在持游标期间重入单连接 `Store`）读取源 Worker 历史 `completed` 轮次（按 `turn_seq` 升序，旧轮次按 `started_at/turn_id` 推导），仅导出 `turn_prompts` 原文 + `final_answer`，过滤 `is_secret` 交互、未完成与待核对轮次；分别记录 `source_turns_expired`（源历史正文已被淘汰）与 `truncated`（本次预算裁剪）；零可导出轮次返回 `context_source_empty`。
- **脱敏 → XML 转义实测裁剪 → 同编码器全已知字段 + 有界运行时包络预留三层硬预算**：
  - 管线顺序：**① 对完整字段脱敏 → ② 实时按 `xml.EscapeText` 转义（转义 `&`/`<`/`>`/`"`/`'` 并剥离非法 XML 控制字符）后的实际最终 XML UTF-8 字节数计费裁剪**，确保落盘的最终完整 `<shared_context_snapshot>...</shared_context_snapshot>` 块严格 **`<= max_bytes <= 128 KiB`**；
  - **共用编码计量 + 仅对有界运行时字段使用固定预留**：抽出与三家适配器写 stdin 完全一致的 JSON 编码计量器 `measureEncodedTurnPayloadBytes(...)`（复用 Go `json.Marshal` 含 `&`/`<`/`>` 六字节转义），在 `create` 与 `send` 接纳前将**全部已知输入与环境字段**按实际编码计费——包括 `final_snapshot_xml`、首轮业务提示词（`create` 期按 16 KiB 常规任务头寸、`send` 期按实际 `composedPrompt`）、DSH `[Role Instructions]\n<role_hint>\n\n` 前缀，以及 Codex `turn/start` 中所有无固定上限的已知字段（`model` 覆盖值、`effort`、`cwd`/`workspace_root`、`sandboxPolicy.writableRoots`）；仅对有明确长度上限的运行时动态字段（`threadId`/`sessionId` <= 128B、RPC `id` <= 20B、`clientUserMessageId` <= 64B、策略枚举与 JSON 键名框架）叠加固定保守预留 `envelopeReserve = 4 KiB`（单测核验远大于真实动态外壳），写出前再检查完整线帧（彻底杜绝 48 KiB 全 `&` 的 DSH `role_hint` 或 50 KiB 全 `&` 的 `workers_send.model` 穿透接纳检查的漏洞）；
  - **三层硬预算**：
    1. **冻结最终 XML 预算**：`len(final_snapshot_xml) <= max_bytes`（默认 `64 KiB`，范围 `4 KiB..128 KiB`）；
    2. **创建期最小可用余量断言 & 发送期组合预算**：
       - 在 `workers_create` 冻结时同时断言：① 文本层 `len(final_snapshot_xml) + len(target_fixed_prefix) + 16 KiB <= 192 KiB`；② **编码线帧层 `measureEncodedTurnPayloadBytes(target, knownCreateFields + 16KiB_prompt_reserve) + 4 KiB <= 256 KiB`**（超限直接在 `create` 拒绝 `prompt_too_large`，零创建）；
       - 在 `workers_send` 接纳（`SaveNewTurn`）前用同一计量器复核实际组合文本 **`<= 192 KiB`** 且**全部已知字段（含逐轮 `model`/`effort` 覆盖与 `cwd`/`writableRoots`）实际编码字节 + `4 KiB` 有界运行时包络 `<= 256 KiB`**，超限直接拒绝本次 `send` 返回 `prompt_too_large`（零新 Turn、快照保持 `pending`；无快照路径保持既有 `128 KiB` 原契约）；
    3. **适配器写前完整线帧断言**：组装好真实动态 `threadId`/`sessionId`/RPC `id` 后、写 stdin 前对最终完整线帧再做一次 **`<= 256 KiB`** 硬断言，超限返回 `ErrPreStartFailed` 且零写回退 `pending`。
  - **4 KiB 极端小预算降级顺序**：元信息头与安全护栏（<= 512 B）→ Window 0 首条用户消息（<= 25% 预算，按转义后 UTF-8 字符边界安全截断）→ 倒序纳入最近轮次问答 → 剩余空间纳入最新明文摘要/`update_plan` 与中间旧窗口骨架；绝不截破 UTF-8、XML 标签或当前任务。
  - 始终作为**用户轮次消息前置段**投递，**严禁写入 Codex `developerInstructions` 或 Claude `--append-system-prompt`**。

#### 7. 认证绑定的协作代际裁决、SQLite Schema v3 与七断点恢复闭环
- **认证期绑定 `Principal.CollabCallerEpoch`（限定协作工具集）+ 锁外提取 + 写前共同生效点**：
  - `automation.Principal` 新增仅服务端写入、绝不参与线协议反序列化的 `CollabCallerEpoch uint64`（`json:"-"`）；`harnesses.Service` 维护从 `1` 起始的 `collabCallerEpochs[id]`，**`UpdatePolicy`（关闭 `collab_caller_enabled`）、`RevokeCallerCredential`、`IssueCallerCredential`（凭据轮换）**均在同一写锁 `s.mu.Lock()` 内递增 `collabCallerEpochs[id]`；
  - `harnesses.Service.AuthenticateCaller(token)` 在核验 `CredentialHash` 的**同一把读锁 `s.mu.RLock()` 内**将当前 `s.collabCallerEpochs[id]` 写入返回的 `Principal.CollabCallerEpoch`（本机全权主体 `CallerID == ""` 的 `CollabCallerEpoch == 0`，不套用协作代际）；
  - **严格限定比较范围（不误伤通用操作）**：`registry.go` 的 `check()` **仅当 `d.EffectiveToolset() == automation.ToolsetCollab` 且 `p.CallerID != ""` 时**复核 `current.CollabCallerEpoch == p.CollabCallerEpoch`；保持 `general=true` 仅关闭 `collab` 时，正在执行的通用操作仍按自身凭据、角色及工具集正常返回结果与收据（而凭据撤销/轮换因 `CredentialHash` 变更仍会由 `authorize()` 正常拦截旧凭据通用操作）；
  - `Service.Create` 与 `Service.Send` **绝不在进入领域服务后重新采样协作代际**，一律沿用 `call.Principal.CollabCallerEpoch` 贯通全路径（消除 `registry` `check()` 之后、进入 `Service` 之前发生 `IssueCallerCredential` 轮换使旧凭据采样到新代际的竞态）；轮换后携带**新凭据**发起的新 `workers_send` 经 `AuthenticateCaller` 获得新 `CollabCallerEpoch` 可正常执行，而任何携带旧凭据的在途 `Create` / `Send` 在提交前与 `BeforeWriteFrame()` 均必因代际失配被拒绝；
  - `Service.Create` 含共享请求时：先在 `Service.mu` 内检查停机、采样目标 B 的 `workerEpoch`（受管调用携带 `call.Principal.CollabCallerEpoch`）、登记活跃提取任务（接入 `Service.Close` 的取消上下文与 `wg.Wait()`）；释放 `Service.mu` 后在全局 `2` 槽信号量 + `10s` 总预算（含排队）下执行锁外只读提取；
  - 提交前按固定锁顺序（`Service.mu` 嵌套 `harnesses.WithCollabPolicyAdmit`）原子复核停机、目标 B 开关与 `workerEpoch`、以及受管调用 A 开关、`CredentialHash != ""` 与 `call.Principal.CollabCallerEpoch`，并在**同一单 SQLite 事务**内提交 `workers`、`worker_context_snapshots` 与 16 MiB 配额核验；任一校验失败整体回滚，零残留 Worker 与快照；
  - **首发写前共同生效点（`BeforeWriteFrame`）**：三家适配器在锁外完成进程启动、配置与帧编码后，于**首个业务帧写入 stdin 前的同步裁决点**调用无阻塞内存回调 `TurnStartSpec.BeforeWriteFrame() error`，与撤权/轮换（校验 `sendPrincipal.CollabCallerEpoch` 与 `workerEpoch`）/停机/取消串行裁决：
    - 撤权、轮换或取消先获胜 → 返回 `ErrPreStartFailed`，适配器**零字节写出 stdin**，确定零披露；
    - 许可先获胜 → 立即进入 `stdin.Write`（此点后撤权走运行中中断并诚实声明无法收回已写出数据）。
- **SQLite Schema 升级为 v3（修正真实列名与原子迁移）**：
  - `DBSchemaVersion` 从 `2` 升级为 `3`（既有门禁保证旧二进制打开 v3 明确拒绝）；
  - v2 → v3 迁移在**单 SQLite 事务**内原子提交新建表、索引与 `PRAGMA user_version = 3`（任一步失败整体回滚，原 v2 库仍可打开）：
    1. `worker_context_snapshots`（`snapshot_id TEXT PRIMARY KEY`, `worker_id TEXT NOT NULL UNIQUE`, `status TEXT NOT NULL`, `body BLOB NOT NULL`, `byte_len INTEGER NOT NULL`, `body_purged INTEGER NOT NULL DEFAULT 0`, `meta_json BLOB NOT NULL`, `attempt_turn_id TEXT NOT NULL DEFAULT ''`, `attempt_epoch INTEGER NOT NULL DEFAULT 0`, `attempt_native_session_id TEXT NOT NULL DEFAULT ''`, `delivered_turn_id TEXT NOT NULL DEFAULT ''`, `delivered_at INTEGER NOT NULL DEFAULT 0`, `frozen_at INTEGER NOT NULL`, `expires_at INTEGER NOT NULL`, `updated_at INTEGER NOT NULL`），作为快照正文与交付状态的**唯一权威来源**；
    2. 基于现有 `workers` 表**真实列 `operation_id`** 与 `(workspace_id, alias)`：事务内先预检历史旧行是否存在重复；无冲突时创建部分唯一索引 `UNIQUE(operation_id) WHERE operation_id <> ''` 与 `UNIQUE(workspace_id, alias) WHERE alias <> '' AND state <> 'closed'`；若历史库存在旧重复行则记录告警日志、不静默合并或删改旧行、保持单连接事务内显式查重（严格区分 `ErrNotFound` 与 DB 错误，并沿用 `service_reconcile.go:217` 的旧裸 ID 归属核验），同时 `worker_context_snapshots(worker_id)` 始终强制数据库级唯一约束。
- **严格区分原生业务接纳证据、本地跟踪 ID 与轮次终态联动**：
  - 每次原生接纳事件必须绑定 `(procInstanceID, nativeSessionID, attemptTurnID, sessionEpoch)`（RPC 响应另核对请求 `id`），彻底隔离旧进程迟到事件与错误会话通知：
    - **Codex**：`turn/start` RPC 收到匹配请求 ID 的合法响应并带**远端原生 `turn.id`**（或对账 `thread/turns/list` 凭唯一 `clientUserMessageId` 命中）；
    - **Claude Code**：`StartTurn` 写完 stdin 立即返回的 `ClientCorrelationID` 仅作本地追踪写入 `t.NativeTurnID`，**绝不作为原生接纳证据**；仅当当前活跃进程实例收到本轮的 **`stream_event:message_start`、`assistant` 或 `result(is_error==false)`** 事件（`system:init`、写 stdin 返回、以及纯 `is_error:true && num_turns==0` 均**不足以**确认接纳），适配器发射 `AdapterEvent{Kind: "turn_accepted"}` 才确认原生接纳；
    - **DeepSeek Harness**：`StartTurn` 返回的 `ClientCorrelationID` 同样仅作本地追踪写入 `t.NativeTurnID`，**绝不作为原生接纳证据**；仅当 `session/update` 校验外层 **`params.sessionId == s.sessionID`** 后收到业务更新（`agent_thought_chunk`/`agent_message_chunk`/`tool_call`），或 `session/prompt` 匹配请求 ID 的响应成功解码合法 `stopReason`（解码失败或缺 `stopReason` 绝不确认接纳），适配器发射 `AdapterEvent{Kind: "turn_accepted"}` 才确认原生接纳。
  - **七个故障断点全闭环（合并候选 SID 延迟晋升与终态裁决）**：
    1. **断点 ① + ②（首次新会话候选 SID 与 `dispatched` 单事务原子登记）**：当 `w.NativeSessionID == ""` 且存在 `pending` 快照时，`acquireHandle` 得到的新会话 ID **跳过 `applyOpenedHandle` 对 `Worker.NativeSessionID` 的提前落盘**；完成拼装与线帧预算校验后，在**同一 SQLite 条件事务**（`WHERE snapshot_id=? AND worker_id=? AND status='pending'` 且核对 `w.ActiveTurnID == t.ID`）内原子写入 `snapshot.status='dispatched'`、`attempt_turn_id=t.ID`、`attempt_epoch=w.SessionEpoch`、`attempt_native_session_id=handle.NativeSessionID`、`t.NativeSessionID=handle.NativeSessionID` 及原生默认模型字段；若事务失败或提交未知，零写业务帧、驱逐并销毁本次常驻句柄，快照与 `Worker.NativeSessionID` 均不被污染（`Worker.NativeSessionID` 仍为空）；
    2. **断点 ③（按“写帧结果”与“进程树停止结果”两正交维度单事务裁决，严格对齐 `EXEC-HARNESS-07`）**：驱逐并销毁本次常驻句柄后，在**同一次单 SQLite 事务**内按以下 2×2 规则联合提交 `Snapshot`、`Turn`、`Worker` 与 `workspace_write` 写锁状态：
       - **确定零写（`ErrPreStartFailed`）且进程树已确认停止（`killErr == nil`）**：按条件 `WHERE status='dispatched' AND attempt_turn_id=?` 将快照回退 `pending`、清空 `attempt_*` 与 `t.NativeSessionID`、保持 `Worker.NativeSessionID == ""`（消除 Claude 零写孤儿 `--resume` 失败），正常终结轮次解锁 `WorkerIdle` 并释放写锁；
       - **确定零写（`ErrPreStartFailed`）但进程树停止未确认（`killErr != nil`）**：快照同样回退 `pending`、清空 `attempt_*` 与 `t.NativeSessionID`、保持 `Worker.NativeSessionID == ""`，但 `Turn/Worker` 走 `enterReconciliationRetained` 进入 `reconciliation_required`（`process_stop_unconfirmed`）并**保留** `workspace_write` 写锁（后续 `workers_resolve` 走分支 A 保留 `pending` 正文）；
       - **可能已写、尚无原生接纳证据（匹配当前 `attempt_turn_id` 且快照为 `dispatched` 或 `delivery_uncertain`，涵盖 `handleCancelDuringStart`、超时、部分写及 Claude 仅返回 `result(is_error=true, num_turns=0)`）且进程树已确认停止（`killErr == nil`）**：快照统一提交 `delivery_uncertain`（保留 `attempt_*` 与 `Worker.NativeSessionID == ""`），`Turn/Worker` 走 `enterReconciliation` 进入 `reconciliation_required`（保留取消/撤权/错误原因，严禁经 `finalizeTurn`/`finalizeRevoked` 解锁 `idle`），同时**释放** `workspace_write` 工作树写锁（允许同工作树其他 Worker 写入）；
       - **可能已写、尚无原生接纳证据且进程树停止未确认（`killErr != nil`）**：快照统一提交 `delivery_uncertain`，`Turn/Worker` 走 `enterReconciliationRetained` 进入 `reconciliation_required`（`process_stop_unconfirmed`）并**保留** `workspace_write` 工作树写锁；
    3. **接纳晋升与迟到 ACK 保护（绝不改写轮次终态、绝不跨代际重绑）**：
       - **Codex 正常启动（含取消宽限期内先收到远端 `turn.id`）**：收到 `turn/start` 远端 `nativeTurnID` 时，在**同一 SQLite 事务**内原子提交 `t.NativeTurnID = nativeTurnID`、**仅当 `cur.State == TurnPrepared` 时推进 `cur.State = TurnRunning`**（保留既有对终态、待核对与等待交互状态的保护）、`Worker.NativeSessionID = attempt_native_session_id`、`snapshot.status = 'delivered'`、`delivered_turn_id = t.ID`、`delivered_at = now`；
       - **Codex `watchLateStartResult`（写后取消/撤权/超时强杀后的迟到远端 ACK）**：仅在匹配 `snapshot.attempt_turn_id == turnID && w.SessionEpoch == snapshot.attempt_epoch` 且快照为 `dispatched`/`delivery_uncertain` 时，原子补记 `t.NativeTurnID`（若空）、将快照补记为 `delivered`（含 `delivered_turn_id`/`delivered_at`）并在 `w.NativeSessionID == ""` 时晋升 `Worker.NativeSessionID`，**严禁修改 `t.State`**（人工处理前到达时 `Turn` 保持 `reconciliation_required`；若已先执行 `workers_resolve`，因 `SessionEpoch` 已递增，迟到旧 ACK 被直接拒绝，既不重绑旧 SID 也不改动已终结 `Turn`）；
       - **Claude / DSH**：`awaitTurnExecution` 写入本地跟踪 ID 到 `t.NativeTurnID` 时**不改写 `snapshot.status`（保持 `dispatched`）且不晋升 `Worker.NativeSessionID`**；仅在 `handleTurnAdapterEvent` 收到绑定本次 `(procInstanceID, nativeSessionID, attemptTurnID, sessionEpoch)` 的 `turn_accepted` 时，在**同一 SQLite 事务**内原子提交 `Worker.NativeSessionID = attempt_native_session_id`、`snapshot.status = 'delivered'`、`delivered_turn_id = t.ID`、`delivered_at = now`（`watchLateStartResult` 对 Claude/DSH 绝不触发 `delivered`）；若未收到 `turn_accepted` 即进入收尾，一律走断点 ③ 的“写后未确认统一裁决”转入 `delivery_uncertain` + `reconciliation_required`；
       - 若接纳写库临时失败，立即将已确认接纳事实与 `attempt_native_session_id` 记入 `pendingReconcileInfo`（见断点 ⑤）；
    4. **断点 ④（已写、丢回执、节点重启）**：`markInterruptedOnStartup` 除处理所有未终结轮次外，还**按 `worker_context_snapshots` 表反查全部残余 `status='dispatched'` 记录**（覆盖关联 Turn 已终结的极端异常场景），且**绝不以 `t.NativeTurnID != ""` 推断 Claude/DSH 已接纳**：
       - 磁盘上已持久化为 `status='delivered'` 的快照保持 `delivered` 且保留正式 `Worker.NativeSessionID`（后续撤权绝不降级）；
       - 磁盘上仍为 `status='pending'` 的快照（如 `SaveNewTurn` 已落盘 `prepared` 轮次但尚未写 `dispatched` 即宕机）保持 `pending` 与完整正文；
       - 磁盘上全部残余 `status='dispatched'` 的快照（含 Claude/DSH 已落盘本地 `t.NativeTurnID` 但尚未持久化 `turn_accepted`、ACK 仅在内存未落盘即崩溃、或关联轮次已终结），**一律保守转为 `delivery_uncertain`** 并保留 `attempt_native_session_id` 供对账（绝不晋升 `Worker.NativeSessionID`，绝不自动新建会话重发；若关联轮次尚未终结则随启动恢复进入 `reconciliation_required`，若关联轮次意外已终结则同步清理正文归还配额并保留 `delivery_uncertain` 审计事实、确保不会卡死无核对入口）；
       - Codex `ReconcileTurn` 在 `w.NativeSessionID == ""` 时回落读取 `snapshot.attempt_native_session_id` 调用 `thread/turns/list`：凭唯一 `client_correlation_id` 命中时（无论目标轮次终态、非终态或带 `RevocationRequested`），均在同事务中补记 `delivered` 并晋升 `Worker.NativeSessionID`（同时保持 `RevocationRequested` 既有的撤权轮次状态机不变）；Claude/DSH 无原生历史查询，缺乏持久化 `delivered` 事实时保留 `delivery_uncertain`；
    5. **断点 ⑤（临时写库失败 / `pendingReconcile`）**：`pendingReconcileInfo` 携带尝试关联、候选 SID 与已确认接纳证据（覆盖“ACK 已到但写 `running/delivered` 失败”），存储恢复刷新时同事务提交 Turn + Worker + Snapshot 再解锁；若在刷盘前进程崩溃丢内存，则按断点 ④ 磁盘 `dispatched` 保守恢复为 `delivery_uncertain`；
    6. **断点 ⑥（`workers_resolve` 按快照三态精确分支、驱逐旧 resident 与递增 `SessionEpoch`）**：明确 `workers_resolve` 不代表人类确认过上下文到达；在关闭待核对轮次解锁 Worker 的同一事务内按快照当前状态三路分支：
       - **分支 A（`snapshot.status == 'pending'`，`prepared` 期宕机尚未 `dispatched`）**：保留 `status='pending'` 与完整正文、`Worker.NativeSessionID == ""`，驱逐可能残留的 resident 句柄；下次 `workers_send` 可正常执行首轮共享投递（仍核验 TTL）；
       - **分支 B（`snapshot.status == 'delivered'`，已确认接纳后运行中宕机或后续轮次待核对）**：严格保留 `status='delivered'`、交付审计字段与正式 `Worker.NativeSessionID`，绝不清空或改写已发生的接纳事实；
       - **分支 C（`snapshot.status` 为 `'dispatched'` / `'delivery_uncertain'` 且 `attempt_turn_id == turnID`）**：保持/转入 `status='delivery_uncertain'` 与 `attempt_*` 审计身份（绝不自动补发），保持 `Worker.NativeSessionID == ""`（不盲目晋升未确认会话，避免 Claude `--resume` 失败），**立即释放 `body` 正文并设 `byte_len=0, body_purged=1` 归还 16 MiB 配额**，**改用 `residentActionEvict` 立即驱逐并关闭旧常驻句柄**（而非既有 `residentActionNone`，防止下次 `acquireHandle` 静默复用旧 resident），同时在同事务内**递增 `Worker.SessionEpoch++`** 以彻底隔离任何迟到旧 ACK；后续若继续对该已解锁 Worker 执行 `workers_send`，保证以全新无共享原生会话继续，且 `workers_get` / `workers_send` 显式提示“原上下文到达未确认，已以无共享新会话继续（如需可靠共享请新建 Worker）”；
    7. **断点 ⑦（`CloseWorker`、16 MiB 配额与独立 TTL 清理）**：首次 `SaveNewTurn` 接纳轮次时在同一事务内核验 `pending` 快照未过期（到期返回 `context_snapshot_expired`）并锁定防淘汰；清理保护 `prepared`/`running`/`waiting_input`/`waiting_approval`/`reconciliation_required` 及 `pendingReconcile` 关联快照；新增独立于轮次的快照 TTL 定时/触发扫描（解决 `pruneHistory` 无过期轮次提前返回的问题）；关闭含 `pending` 快照的 Worker 时原子清空正文并标 `expired`；已 `delivered` 快照 7 天到期只清正文（`body_purged=1`）、永久保留 `delivered` 事实。
  - `OpenThread` 绝不承担任何快照注入逻辑。

#### 8. Web 观测与双语国际化（`WEB-HARNESS-06`）
- 新建 `web/workers-context.mjs`（由 `web/workers-panel.mjs` 引入，不改动 974 行的 `web/workers-timeline.mjs`），五个持久状态各自具备唯一中英双语主文案：
  - `pending`：「上下文已冻结 · 待投递 / Context frozen · pending」
  - `dispatched`：「上下文投递确认中 / Context delivery confirming」
  - `delivered`：「已共享上下文 · `<来源>` / Shared context · `<source>`」
  - `delivery_uncertain`：「上下文交付待核对 / Context delivery uncertain」
  - `expired`：「上下文快照已过期 / Context snapshot expired」
- 仅展示元数据摘要（来源、窗口数、字节数、是否截断、告警），不渲染原始快照正文；全量纳入 `internal/i18n/locales/{zh-CN,en}.json` 与静态守卫检查。

---

### 明确非目标（首版不做）

1. 不做 A 与 B 实时双向同步或聊天界面合并；
2. 不做 `workers_send` 增量同步（delta 留待后续迭代）；
3. 首版不做同厂商原生 fork（Codex `thread/fork` / Claude `--fork-session`）及双步 `thread/inject_items`；
4. 首版关闭 Antigravity 无 `_meta` 时的日志扫描回退（仅接受可验证的逐请求/进程宿主原生会话身份）；
5. 不引入大模型做中间摘要清洗，也不暴露冷快照文件或额外 Context MCP；
6. 不支持 `workers_create` 经 `batches_submit` 批量创建，不支持运行时热修改已有 Worker 的 `context_source`；
7. 不为 `deepseek-harness` 开启 `supports_context_source`，不为非 Windows 平台开启 `supports_context_source`；
8. 不读取或解密任何第三方凭据文件及 OpenAI 远端加密笔记（`gAAAAAB...`）。

---

### 验收用例及预期可见结果

1. **能力画像、严格解码与 batch 守卫**：`harnesses_list/get` 返回按平台声明的 `supports_context_source` / `supports_context_receive`；`context_source` 省略兼容现状、`null`/`{}`/非法枚举/互斥字段/未知字段/越界 `max_bytes` 在 CLI 与 MCP 一致报 `invalid_parameters`；`batches_submit` 包含 `workers_create` 在预检直接拒绝且零扫描、零 Worker。
2. **三家双窗口防串窗与原生身份隔离验收**：同目录甲乙双窗并发——Codex MCP 凭 `params._meta`（`threadId`+`turn_id`）逐请求零误选（含空 alias、同参数及 revert 后）；Claude Code MCP（含 `resume`/`fork` 后）凭进程 `CLAUDE_CODE_SESSION_ID` 零误选；Antigravity CLI 凭各自进程 `ANTIGRAVITY_CONVERSATION_ID` 零误选，Antigravity MCP 缺失 `_meta.conversationId` 时（**含进程环境变量 `ANTIGRAVITY_CONVERSATION_ID` 非空的反例**）一律拒返回 `source_session_unverified`（零串窗）；受管调用甲传乙 `source_session_id` 报 `source_session_mismatch`；CLI 嵌套环境下 `--caller codex` 不误读外层 `ANTIGRAVITY_CONVERSATION_ID`；无 `--caller` 入口必须显式传 `source_harness` + `source_session_id`。
3. **活动分支、叶段上限冻结、Codex 切窗/revert 与 Claude 祖先链验收**：开柄后在屏障处向活动叶段追加唯一消息，断言该消息绝不进入快照；开柄后截短或替换叶段断言拒返回 `source_lineage_incomplete`；`G → P → experimental_mode 切窗 / 普通 compact → Fork C` + `P-late` + `C-late` 严格输出 `G`/`P`/`C`、零 `P-late`/`C-late`/`gAAAAAB...`/隐藏推理；Codex `paginated` 下 `thread/revert` 后精确跟随新物理分段不复活被撤回轮次（多兄弟叶子歧义拒返回 `source_branch_ambiguous`）；传统 rollout `thread_rolled_back` 撤回内容不复活；Claude 按 `parentUuid`/`logicalParentUuid` 主祖先链导出并与原生视图逐条对照（排除死分支与 `isSidechain=true`、`compact_boundary`+`isCompactSummary` 不重复计数）。
4. **OS 只读零写入、WAL 内核锁一致性、句柄防逃逸与精准撤权/轮换验收**：
   - 合成目录放假认证文件、junction、硬链接（`NumberOfLinks>1`）、跨项目父段、Antigravity 多根 `workspace_uris` 及活跃 WAL+已有 `-shm` 未 checkpoint 新帧，验证宿主 `.db`/`.db-wal`/`.db-shm` 哈希与纳秒时间戳零变化、零新文件创建、零打开认证文件；
   - 覆盖活跃 WAL（PF-15 锁拷贝期间外部写事务与 `wal_checkpoint(TRUNCATE)` 均被内核阻断，绝不产生跨页 `(0,1)` 混合截面，并发读不阻塞）、无 `-shm` 空闲库、`-shm` 锁前解链换代以及 `locking_mode=EXCLUSIVE` 忙退返回 `source_index_unavailable` 四类场景；
   - 分别在 **`registry` 最后一次 `check()` 后、进入 `Service.Create`/`Service.Send` 前** 以及 **`BeforeWriteFrame()` 屏障处** 执行 `IssueCallerCredential` 轮换凭据、`RevokeCallerCredential` 与关闭 A/B，断言零创建、零业务帧写出且快照保持 `pending`；同时验证保持 `general=true` 仅关闭 `collab` 时，正在执行的通用操作正常返回结果与收据不受误伤；`mode="worker"` 按 `Require("workers", sourceWorkerID)` + `read` 角色鉴权。
5. **原子冻结、Schema v3、配额与幂等重放验收**：覆盖全新库、正常 v2 升级、含历史重复旧行的 v2 升级（不静默合并）、迁移中断回滚后旧版本仍可打开、旧二进制打开 v3 明确拒绝；`create` 后改删 A 源文件并重启，同 `operation_id`（即使换窗或环境为空）返回原 Worker 与不可变收据摘要、同 ID 改业务参数报冲突；16 MiB 配额满报 `storage_full` 且零残留 Worker；慢扫描期间另一 Worker `cancel` 不阻塞。
6. **七断点恢复、迟到 ACK 保护、Claude 错结果裁决与 `workers_resolve` 三分支验收**：
   - 覆盖断点 ①+② 成功、② 失败、③ 零写取消（验证 Claude 零写后 `Worker.NativeSessionID == ""`、重启后可正常首发）、④ 发后丢回执重启对账（重点覆盖 **Claude/DSH 已将本地追踪 ID 写入 `t.NativeTurnID` 但首个业务 `turn_accepted` 尚未到达即杀节点**，断言重启恢复为 `delivery_uncertain` 且绝不误判 `delivered` 或晋升 SID，以及启动反查 `worker_context_snapshots WHERE status='dispatched'` 覆盖关联 Turn 已终结的异常残留）、⑤ ACK 已到写库失败的 `pendingReconcile` 刷新；
   - **断点 ③ 2×2 正交裁决与双时序验收（对齐 `EXEC-HARNESS-07`）**：
     - 确定零写 + `ForceKill` 未确认停止 → 断言快照回退 `pending`、清空候选 SID，同时 `Turn/Worker` 进入 `reconciliation_required`（`process_stop_unconfirmed`）并保留写锁阻止同工作树其他 Worker 写入（扩展既有 Windows 进程树停止测试）；
     - 可能已写缺 ACK + `ForceKill` 确认停止 → 断言同事务进入 `snapshot=delivery_uncertain` + `Turn/Worker=reconciliation_required`（保留取消/撤权原因，绝不解锁 `idle`），同时**释放**工作树写锁允许同工作树其他 Worker 写入（扩展既有恢复测试）；并分别验证迟到 `turn/start` ACK：① 人工处理前到达 → 只补记 `delivered` 与匹配原生身份、`Turn` 保持 `reconciliation_required`（绝不改回 `running`）；② 先执行 `workers_resolve`（`SessionEpoch++`、清正文、终结 `Turn`）再送达旧 ACK → 代际失配阻止旧 SID 重绑、已终结 `Turn` 保持终态；
   - **Claude 已写首帧后仅返回 `result(is_error=true, num_turns=0)`**：断言不静默解锁 `idle` 残留 `dispatched`，而是走统一裁决同事务转入 `delivery_uncertain` + `reconciliation_required` 并提供可用 `workers_resolve` 入口；
   - 分别验收 `workers_resolve` 三分支：① `prepared` 宕机（`pending` 保留正文可正常首发）；② 已 `delivered` 后运行中宕机（保留 `delivered` 与正式 SID）；③ 未确认尝试（保持 `delivery_uncertain`、立即清正文归还配额、驱逐旧 resident 并递增 `SessionEpoch`，后续 `workers_send` 确实打开全新无共享原生会话且旧进程迟到 ACK 被屏蔽）；
   - 覆盖断点 ⑦ `CloseWorker` 与独立 7 天 TTL 清理（含异常遗留镜像临时目录清扫）；覆盖旧进程迟到事件、错误 DSH `sessionId`、缺 `stopReason`、仅 Claude `is_error:true` 四项反例不产生假 `delivered`；真机 B（禁用 `asterhand` MCP）首轮能引用原方案、指出已推翻前提并反驳且拦截历史 prompt injection，重启/回收 `resume` 后第 2 轮不重发快照自然追问、`workers_result(part="prompt")` 仅含原任务正文。
7. **同编码器线帧预算、双通道与 Web 验收**：全 `&`/引号/中文极端输入下冻结 XML 仍严格 `<= max_bytes`；用 **48 KiB 全 `&` 的 DSH `role_hint` + 4 KiB 快照**验证在 `workers_create` 即被 `prompt_too_large` 拦截（零 Worker 创建）；用 **50 KiB 全 `&` 的 `workers_send.model` 覆盖 + 短任务**（经 Go JSON 编码后超 300 KiB）验证在 `workers_send` 接纳前（`SaveNewTurn` 前）即返回 `prompt_too_large`、零新 Turn 且快照保持 `pending`；验证三家适配器有界运行时动态外壳均落在 4 KiB 预留内；`4 KiB` 极端预算产出有效完整 XML；8 KiB 收据 / 44 KiB 视图 / 48 KiB MCP 文本与 `structuredContent` 一致；Web 五态本地化徽标与文案通过 `check-i18n` 与覆盖守卫。

---

## 实施与文档同步

### 实施步骤（待用户确认本计划后按序执行）
1. **领域文档与覆盖契约先行**：同步更新 `docs/executors/requirements.md`（`EXEC-HARNESS-14`）、`docs/executors/design.md`、`docs/executors/adr/009-cross-harness-context-sharing.md`、`docs/automation/requirements.md`（`AUTO-HARNESS-09`）、`docs/automation/design.md`、`docs/automation/coverage.md`、`docs/automation/usage.md`、`docs/web/requirements.md`（`WEB-HARNESS-06`）、`docs/web/design.md`、`contracts/automation-coverage.json` 与 `docs/development/roadmap.md`。
2. **传输层与主体策略底座（`internal/automation`, `internal/harnesses`）**：
   - `automation/{protocol,client,transport,registry,cli,mcp}.go`：新增仅服务端使用的 `Principal.CollabCallerEpoch`（`json:"-"`）及仅限 `ToolsetCollab` 的 `check()` 代际核验；新增定型 `Request.SourceHint`（不入 `operations.Hash`）、CLI 按 `--caller` 白名单读取会话环境变量、MCP 读取 Codex `params._meta` / Claude 进程 `CLAUDE_CODE_SESSION_ID` / Antigravity 逐请求 `_meta.conversationId`（绝不读进程环境变量）；
   - `harnesses/{types,service}.go`：新增按平台诚实声明的 `supports_context_source` / `supports_context_receive`、覆盖 `UpdatePolicy`/`RevokeCallerCredential`/`IssueCallerCredential` 全入口的 `collabCallerEpochs`（从 1 起始），在 `AuthenticateCaller` 读锁内写入 `Principal.CollabCallerEpoch`，并扩展 `WithCollabPolicyAdmit`。
3. **新建 `internal/contexts` 包**：
   - `types.go`、`path_safety_windows.go`（父链固定 + `GENERIC_READ` + `reparse==0` + `NumberOfLinks==1` + 叶段 `leafEndOffset` 冻结与身份复验 + PF-15 Win32 SQLite DB/SHM 共享字节锁零写入私有镜像查询及启动期临时目录清扫）、`path_safety_other.go`、`locator.go`、`codex_reader.go`（物理 rollout ID DAG + `history_base` + 切窗穿透）、`claude_reader.go`（`parentUuid`/`logicalParentUuid` 主祖先链）、`antigravity_reader.go`、`redact.go`、`budget.go`（脱敏 + `xml.EscapeText` 编码后实测字节裁剪）及完备单测。
4. **Worker 存储 v3、交付状态机与适配器接纳证据（`internal/workers`）**：
   - `store.go`（单事务 Schema v3 迁移与历史冲突预检）、新文件 `store_contexts.go`（`worker_context_snapshots` 含 `UNIQUE(worker_id)`、16 MiB 配额、独立 TTL 清理与启动期 `status='dispatched'` 全量反查）；
   - 新文件 `context_delivery.go`（`WorkerReader` 有界单查询、共用全已知字段编码计量 + 4 KiB 有界运行时包络预留预算校验、单请求拼装、候选 SID 延迟晋升、七断点、写后未确认统一裁决与 `workers_resolve` 三分支流转）；
   - `codex_adapter.go` / `claude_adapter.go` / `acp_turn.go`（写入与接纳检查见[适配器设计](../../../executors/design.md#原生进程与交互协议)）：抽出共用全已知字段（含 `model`/`effort`/`cwd`/`writableRoots`）JSON 编码计量器 `measureEncodedTurnPayloadBytes` 与写前完整线帧校验；统一在写业务帧前接入无阻塞 `BeforeWriteFrame()` 同步裁决点；Claude/DSH 补齐严格绑定 `(procInstanceID, nativeSessionID, attemptTurnID, sessionEpoch)` 的 `AdapterEvent{Kind: "turn_accepted"}`（含修补 DSH `session/update` 外层 `sessionId` 核验与合法 `stopReason` 校验）；
   - `service.go`、`service_runner.go`、`service_reconcile.go`、`service_lifecycle.go`：接入 `Principal.CollabCallerEpoch` 透传、锁外提取、原子提交、单事务尝试登记与接纳晋升、断点 ③ 按写帧结果与进程树停止结果两正交维度单事务裁决（对齐 `EXEC-HARNESS-07` `enterReconciliation` / `enterReconciliationRetained`）、`watchLateStartResult` 终态与代际保护、启动期反查残余 `dispatched`、`workers_resolve` 三分支与驱逐 resident + 递增 `SessionEpoch`、及独立 TTL 清理。
5. **公共操作封装与双通道投影（`internal/app`, `internal/automation`）**：
   - 新文件 `app/automation_workers_context.go` + 窄改动 `app/automation_workers.go`、`app/automation_workers_view_budget.go`、`app/automation_recovery.go`、`automation/mcp_text.go`：严格解码、按源 `WorkerID` 读授权、不可变收据投影与实时视图投影、MCP 文本摘要与行为回归测试。
6. **Web 与 i18n**：新建 `web/workers-context.mjs` 渲染五态本地化徽标与元数据摘要，接入 `web/workers-panel.mjs` 与双语词表。
7. **全量工程验证与真机多窗口协作验收**。

---

## 规模与拆分评估

- **文件规模控制（严守 1000 物理行软上限）**：
  - `internal/workers/service_runner.go`（901 行）：仅接入辅助调用（净增 < 30 行，约 930 行）；
  - `internal/workers/store.go`（838 行）：仅接入 v3 迁移入口（净增 < 25 行），全部快照读写与配额 SQL 放入新文件 `internal/workers/store_contexts.go`；
  - `internal/workers/service.go`（717 行）：提取编排放入 `context_delivery.go`（净增 < 35 行）；
  - `internal/app/automation_workers.go`（787 行）：校验与投影辅助放独立文件 `automation_workers_context.go`（净增 < 30 行）；
  - `web/workers-timeline.mjs`（974 行）：**零改动**，新建 `web/workers-context.mjs` 并由 `web/workers-panel.mjs`（487 行）调用；
  - 新包 `internal/contexts/*` 每个文件控制在 150–450 行、新函数均控制在 100 行内。
- **既有已超 100 行函数的处理说明**：
  - `Service.Send`（122 行）、`awaitTurnStart`（104 行）、`awaitTurnExecution`（116 行）、`ReconcileTurn`（119 行）、`registerAutomationWorkers`（473 行）：均为既有核心调度/注册函数，本次仅各接入 2–8 行委托调用，所有新增规则沉入新文件中 `< 100` 行的独立函数；不顺手大重构，避免扩大回归面。

---

## 验证与维护

- **工程验证命令**：
  - `go test -count=1 ./internal/contexts ./internal/harnesses ./internal/workers ./internal/app ./internal/automation ./internal/i18n`
  - `go vet ./...`
  - `go test -count=1 ./...`
  - `pwsh -File scripts/check-i18n.ps1`
  - `node --test tests/workers-panel.test.mjs tests/workers-context.test.mjs tests/automation-coverage.test.mjs tests/i18n-guard.test.mjs tests/i18n-runtime.test.mjs`
  - `node scripts/verify-frontend-assets.mjs`
- **真机验收入口与边界**（源码见 `internal/workers/context_live_test.go`）：
  - 隔离临时目录运行 `ASTERHAND_LIVE_CONTEXT=1 go test -v -count=1 ./internal/workers -run TestContextSharingLive`（可选设置 `ASTERHAND_LIVE_ANTIGRAVITY_CONV` 与 `ASTERHAND_LIVE_WORKSPACE` 覆盖活体 Antigravity PF-15 只读镜像验证），覆盖真实 Codex / Claude Code 首轮零工具调用上下文共享、防提示词注入、跨进程重启后次轮原生 `resume` 不重发及 `workers_result(part="prompt")` 纯净性；
  - DeepSeek Harness 若本机未安装则实机侧跳过（单元测试已覆盖 `sessionId` 校验、`stopReason` 校验、48 KiB 全 `&` `role_hint` 线帧预算与 `BeforeWriteFrame` 屏障）；
  - macOS / Linux 为未覆盖平台，能力矩阵如实声明 `supports_context_source: false`。
- **后续方向**：`workers_send` 增量同步（delta）、满足冻结截点与清洗前提的同厂商原生 fork 优化、DeepSeek Harness 托管发起方接入后的 `supports_context_source` 支持。
