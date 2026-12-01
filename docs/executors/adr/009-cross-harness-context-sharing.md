# ADR-009：跨 Harness 点时上下文共享、内核锁只读镜像与单请求首轮投递

- 状态：accepted
- 日期：2026-12-01
- 所属领域与需求：执行器与工具（[执行器需求](../requirements.md) `EXEC-HARNESS-14`、关联 `R10`、`R19`、`R20`），自动化与 Web（[自动化需求](../../automation/requirements.md) `AUTO-HARNESS-09`、[Web 需求](../../web/requirements.md) `WEB-HARNESS-06`）
- 替代 / 被替代记录：延续 [执行器 ADR-008](008-multi-harness-broker-and-native-adapters.md)（不改变既有任务、聊天或无共享 Worker 的行为）

## 背景

在跨 Coding Harness 协作讨论（如发起方 A 提出设计方案、受控方 B 批判审查或给出替代方案）中，若无上下文共享机制，A 必须手工总结上下文并大段拼接至 `prompt`，既消耗 token 又容易丢失早期被推翻的前提；此外，Codex 在 `experimental_mode`（`token_budget`）下压缩会另起活跃上下文窗口，且受管 Worker B 禁用 `asterhand` MCP 并可能受目录沙箱隔离，不能依赖 B 自行调用外部工具回读 A 的本地会话。

## 决策

1. **`workers_create` 确定性点时冻结 + 首次 `workers_send` 单请求一次性投递（零 LLM、B 零工具依赖）**：
   - 在 `workers_create` 阶段由 Asterhand 本地完成来源归属核验、只读提取、确定性字段白名单清洗、固定正则脱敏与 `xml.EscapeText` 转义后字节预算裁剪，并将最终 `<shared_context_snapshot readonly="true">` 正文与元数据原子持久化至 SQLite `worker_context_snapshots`（`DBSchemaVersion = 3`）；
   - 在目标 Worker B 的首次有效 `workers_send` 时，将冻结快照与首轮业务提示词合并为**单条原生请求**（作为用户消息前置段，严禁写入 Codex `developerInstructions` 或 Claude `--append-system-prompt`）一次性投递给 B；第 2 轮起复用 B 的原生会话不再重发。
2. **放弃双步 `thread/inject_items` 与首版同厂商原生 fork**：
   - 预检（PF-05）证实 `thread/inject_items` 无独立幂等键，与 `turn/start` 叠加会引入“快照已注、首轮未发”的双副作用对账漏洞；单请求合成投递在 Codex（175 KiB）、Claude Code（145 KiB）与 DeepSeek Harness（110 KiB）均验证通过且具备唯一对账能力；
   - 首版不做同厂商原生 fork（Codex `thread/fork` / Claude `--fork-session`）：预检（PF-03 / PF-06）证实 Codex 切窗后 `thread/fork` 无法可靠还原切窗前窗口，且原生 fork 无法保证 `workers_create` 到首次 `workers_send` 之间的点时冻结与脱敏隔离。
3. **首版统一走可验证的逐请求/进程宿主原生会话身份，关闭无 `_meta` 模糊日志扫描回退**：
   - Codex MCP 走逐请求官方 `params._meta`（`threadId`/`turn_id`/`callId`），CLI 走 `CODEX_THREAD_ID`/`CODEX_TOOL_CALL_ID`；Claude Code MCP 与 CLI 均走官方注入的 `CLAUDE_CODE_SESSION_ID`；Antigravity CLI 走 `ANTIGRAVITY_CONVERSATION_ID`，MCP 仅接受逐请求 `_meta.conversationId`（绝不读进程环境变量，缺失即拒绝 `source_session_unverified`）；
   - 关闭无 `_meta` 的日志扫描回退，从原理上杜绝同 Actor 双窗错序刷盘导致的串窗风险，并避免为扫描引入额外认领表与窗口期冲突；`Request.SourceHint` 独立于 `operations.Hash`，重试重放不重新选源。
4. **Windows `GENERIC_READ` + Win32 SQLite DB/SHM 共享字节锁私有镜像（绝对零写入 + 跨进程事务一致）**：
   - 仓库锁定的 `modernc.org/sqlite v1.61.0` 在原位 `mode=ro` 打开含已有 `-shm` 的活跃 WAL 库时仍会可写映射更新 `aReadMark`，缺失 `-shm` 时更会隐式创建 `-shm`；
   - 改为严格禁止在宿主目录原位打开 SQLite：通过逐级固定父目录的 OS `GENERIC_READ` + `OPEN_EXISTING` 句柄（校验非 reparse point 且 `NumberOfLinks == 1`），配合 SQLite Win32 标准非阻塞共享字节锁 `LockFileEx(LOCKFILE_FAIL_IMMEDIATELY)`（`.db` `SHARED_FIRST` + 已有 `-shm` 字节 `120..123` 与 `128`，无写权限、无内存映射）在持锁期间将 `.db` 与 `-wal` 拷贝至 Asterhand 私有临时目录后立即解锁查询并删除，PF-15 已在 `modernc.org/sqlite` 与原生 C `sqlite3 3.51.2` 跨进程证实拷贝期间内核阻断并发写入与 `wal_checkpoint(TRUNCATE)`、不阻塞并发读且宿主三文件哈希与纳秒 `mtime` 100% 零变化；非 Windows 平台在实现等价防逃逸与只读锁原语前诚实声明 `supports_context_source: false`。
5. **候选 SID 延迟晋升、认证绑定 `CollabCallerEpoch` 与正交断点裁决**：
   - PF-09 证实 Claude 仅 `initialize` 未写首帧时不生成 `.jsonl`、后续 `--resume` 会失败；故带有 `pending` 快照的新会话仅将候选 SID 记于尝试记录，**仅在收到绑定 `(procInstanceID, nativeSessionID, attemptTurnID, sessionEpoch)` 的真实原生业务接纳证据后**（彻底区分 Claude/DSH 写完 stdin 立即返回的本地 `ClientCorrelationID`）同事务晋升 `Worker.NativeSessionID` 与 `delivered`；
   - `AuthenticateCaller` 在策略读锁内写入仅限 `ToolsetCollab` 的 `Principal.CollabCallerEpoch`，贯通 `Create` / `Send` 至三家适配器写 stdin 前的同步裁决点 `BeforeWriteFrame()`；
   - 写帧结果（决定快照 `pending` / `delivery_uncertain`）与进程树停止确认结果（对齐 `EXEC-HARNESS-07` 决定工作树写锁保留）两维度正交单事务裁决；`workers_resolve` 按快照状态三路分支并在未确认分支中释放正文、驱逐常驻句柄与递增 `SessionEpoch`。
6. **诚实信任边界（沿用 `EXEC-HARNESS-10`）**：
   - 同 Windows 当前用户账户下，受管入口提供面向合作型外部 Harness 的防串窗、OS 只读最小白名单与可撤销策略执行，不宣称阻断同账户恶意进程伪造环境变量或自构请求；不读取或解密任何第三方凭据及 OpenAI 远端加密笔记（`gAAAAAB...`）。

## 备选与后果

- **备选 A：向 B 暴露冷快照文件或额外 Context MCP**：违反首版 B 禁用 `asterhand` MCP 且零工具调用依赖的前提，且受项目目录沙箱约束，予以否决。
- **备选 B：双通哈希复核无锁复制 SQLite DB/WAL**：在可复现内存 VFS 测试中证实两遍读取内部发生同构 `checkpoint(TRUNCATE)` + 回退交错时仍可能接受从未提交的跨页撕裂状态 `(0,1)`，已由 Win32 SQLite 共享字节锁方案替代。
- **后果与限制**：首版不支持 `workers_send` 增量同步（delta）、`deepseek-harness` 宿主来源及非 Windows 平台来源读取；Antigravity 在宿主提供逐请求 `_meta.conversationId` 前需经 CLI（`asterhand-cli --caller antigravity`）或 `mode="worker"` 触发共享。

## 验证与关联

- 关联计划：[跨 Harness 点时上下文共享计划](../../development/features/worker-context-sharing/plan.md)
- 前置验证：[协议与存储前置验证记录（PF-01～PF-15）](../../development/features/worker-context-sharing/preflight.md)
- 关联文档：[执行器需求](../requirements.md) · [执行器设计](../design.md) · [自动化需求](../../automation/requirements.md) · [Web 需求](../../web/requirements.md)
