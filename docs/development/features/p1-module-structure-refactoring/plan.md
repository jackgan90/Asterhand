# P1 模块职责拆分与测试结构重构计划

## 1. 背景与范围

延续 [P0 核心模块职责拆分与维护性重构](../p0-module-structure-refactoring/plan.md)，依据[代码风格规范](../../code-style.md)、[文档与规模约束决策](../../adr/001-documentation-and-size.md)与[800 行职责评估决策](../../adr/003-file-size-review.md)，围绕剩余超过 800 物理行的脚本、产品代码与按历史评审轮次堆叠的测试文件（共 9 个原超 800 行文件及其紧密耦合的同包模块），按完整领域职责边界组织 6 个工作包。全过程**严格保持行为、安全边界、错误码、锁序、构建标签与契约完全等价**，不顺带修改既有缺陷。

涉及领域与范围：
- **本地构建缓存脚本（`docs/installation`）**：[local-build-cache.ps1](../../../../scripts/local-build-cache.ps1)（928 → 220 行）拆出 Win32 文件系统与安全路径原语 [local-cache-fs.ps1](../../../../scripts/local-cache-fs.ps1)（427 行）及 Go 工具链缓存与旧 `out/` 导入 [local-go-toolchain-cache.ps1](../../../../scripts/local-go-toolchain-cache.ps1)（284 行），顶层自动 dot-source 保持外部调用方零破坏，同步更新 [test-local-install-entry.ps1](../../../../scripts/test-local-install-entry.ps1)（498 → 500 行）的隔离夹具复制清单。
- **沙箱路径与提权守卫（`docs/assistant`）**：[pathguard.go](../../../../internal/platform/sandbox/pathguard.go)（841 → 579 行）拆出显式提权动词检测 [elevation.go](../../../../internal/platform/sandbox/elevation.go)（78 行）与规范路径及工作目录解析 [path_resolve.go](../../../../internal/platform/sandbox/path_resolve.go)（167 行），保留 `DefaultProtectedDirs` 于 `pathguard.go`，消除重复工作目录校验、路径前缀剥离及三个薄转发函数。
- **工作区受控提权复审测试（`docs/assistant`、`docs/testing`）**：原按审计轮次堆积的 `internal/workspace/exec_escalation_reaudit_windows_test.go`（907 行）移除，按命令解析/PowerShell 参数边界与终审锁持/取消/限额拆为 [exec_escalation_parse_windows_test.go](../../../../internal/workspace/exec_escalation_parse_windows_test.go)（442 行）与 [exec_escalation_verify_windows_test.go](../../../../internal/workspace/exec_escalation_verify_windows_test.go)（480 行）。
- **国际化静态守卫测试（`docs/development`、`docs/testing`）**：[guard_test.go](../../../../internal/i18n/guard_test.go)（879 → 208 行）拆出规则配置与 G1 词表/生成模块校验 [guard_catalog_test.go](../../../../internal/i18n/guard_catalog_test.go)（362 行）及 Go AST 扫描与桌面出口守卫 [guard_go_ast_test.go](../../../../internal/i18n/guard_go_ast_test.go)（331 行，提炼 `collectProtocolNamePositions` 消除 >100 行函数），保留 `guard_test.go` 作为 JS/HTML 扫描与全栈守卫入口。
- **Worker 默认配置、对账与常驻进程测试（`docs/executors`、`docs/testing`）**：[turn_defaults_test.go](../../../../internal/workers/turn_defaults_test.go)（877 → 539 行）抽离共享 `codexDefaultsPeer` 与 `sendAndWaitDefaultsTurn`，拆出 DeepSeek 默认配置回归 [turn_defaults_deepseek_test.go](../../../../internal/workers/turn_defaults_deepseek_test.go)（289 行）；移除历史跨模块评审补丁合集 `internal/workers/context_round3_fixes_test.go`（829 行）并同步拆分 [reconcile_resident_test.go](../../../../internal/workers/reconcile_resident_test.go)（806 → 436 行），按被测领域归位至 [reconcile_revocation_test.go](../../../../internal/workers/reconcile_revocation_test.go)（564 行）、[resident_lifecycle_test.go](../../../../internal/workers/resident_lifecycle_test.go)（364 行）、[claude_events_test.go](../../../../internal/workers/claude_events_test.go)（174 → 313 行）、[context_adapters_and_reader_test.go](../../../../internal/workers/context_adapters_and_reader_test.go)（394 → 462 行）与 [process_fixture_test.go](../../../../internal/workers/process_fixture_test.go)（57 → 99 行）。
- **跨 Harness 上下文 Codex 读取器与加固测试（`docs/executors`、`docs/testing`）**：[codex_reader.go](../../../../internal/contexts/codex_reader.go)（801 → 517 行）拆出 rollout 分段发现与血缘链构造 [codex_lineage.go](../../../../internal/contexts/codex_lineage.go)（299 行）并收口 `codexParseState`（收敛原 11 参数解析函数与 `verifyCodexSegmentSessionMeta`）；移除 `internal/contexts/contexts_hardening_test.go`（849 行），拆为原生读取器与预算加固 [readers_hardening_windows_test.go](../../../../internal/contexts/readers_hardening_windows_test.go)（377 行）与 Windows SQLite 镜像及 PF-15 跨进程锁验证 [mirror_hardening_windows_test.go](../../../../internal/contexts/mirror_hardening_windows_test.go)（496 行）。

## 2. 需求与契约边界

- 本次重构不新增对外需求、不改变公共 HTTP/IPC/CLI/MCP 协议字段、错误码、本地化键与安装脚本入口参数。
- 涉及既有契约约束：`scripts/local-build-cache.ps1` 单一 dot-source 入口与 PowerShell 隔离夹具复制清单（[安装与环境设计](../../../installation/design.md)）、`internal/platform/sandbox` 导出 API 与 `DefaultProtectedDirs` 位置（[助手运行能力设计](../../../assistant/runtime-capabilities.md)）、国际化四层静态守卫（[开发治理设计](../../design.md)）、非 Windows 构建兼容性（`GOOS=linux` 交叉编译 `internal/contexts`）与测试函数名完整保留。
- **缺陷处理边界**：重构与独立审查仅修复本次重构引入的等价性回归；审查或重构中发现的既有缺陷仅作记录、不在本次重构中顺带修复（例如 `internal/contexts/codex_reader.go` 中叶段 `FrozenAt` 沿用既有 `time.Now().UTC()` 语义）。

## 3. 模块职责划分与设计

### 3.1 本地构建缓存脚本（`scripts/`）
- [local-cache-fs.ps1](../../../../scripts/local-cache-fs.ps1)：Win32 `LocalCacheNative` 互操作、共享缓存根目录解析与目录隔离检查（`Get-DefaultLocalBuildCacheDir` / `Resolve-LocalBuildCacheDir` / `Assert-LocalBuildCacheSeparate`）、绝对/规范路径及重解析点防逃逸校验、原子记录写入、受控目录树复制/无跟随递归清理、文件摘要校验。
- [local-go-toolchain-cache.ps1](../../../../scripts/local-go-toolchain-cache.ps1)：Git 主工作树识别、Go 工具链收据校验与安全解压、旧 `out/` Go 压缩包与构建/模块缓存受控单向导入。
- [local-build-cache.ps1](../../../../scripts/local-build-cache.ps1)：自动 dot-source 上述两个同目录子模块保持外部入口兼容，负责应用内容寻址目录发布与确定性 LRU 索引维护。
- [test-local-install-entry.ps1](../../../../scripts/test-local-install-entry.ps1)：同步将上述两个子模块复制到隔离测试夹具目录。

### 3.2 沙箱路径保护与提权检测（`internal/platform/sandbox/`）
- [elevation.go](../../../../internal/platform/sandbox/elevation.go)：PowerShell/Shell 显式提权动词正则、`CheckElevationVerbs` 与引号外提权命令扫描。
- [path_resolve.go](../../../../internal/platform/sandbox/path_resolve.go)：规范路径与符号链接目标解析（`CanonicalExistingPath`、`ResolveRealishPath`、`PathWithin`）及工作目录候选统一解析（`resolveExistingWorkdirCandidate`）。
- [pathguard.go](../../../../internal/platform/sandbox/pathguard.go)：`DefaultProtectedDirs`、受保护目录及宽泛范围判定、命令路径 token 提取与共享前缀剥离（`stripTokenPathPrefixes`）、工作目录与外部目录策略校验。

### 3.3 工作区受控提权测试（`internal/workspace/`）
- [exec_escalation_parse_windows_test.go](../../../../internal/workspace/exec_escalation_parse_windows_test.go)：共享 `interceptSpawnBackend` 探针，覆盖多行/子表达式拦截、大纯数据文件与脚本区分、近上限多行预检延迟、PowerShell 命名/开关/本地化/类型参数与引号字面量/弯引号 `PATH` 边界。
- [exec_escalation_verify_windows_test.go](../../../../internal/workspace/exec_escalation_verify_windows_test.go)：覆盖终审锁持与后置规则发布、认领后及挂起恢复门禁处取消串行化、规则写盘失败保留结果、审批元数据与 `cmd /c` / `USERPROFILE` 子目录范围及单轮 500 次调用限额。

### 3.4 国际化静态守卫测试（`internal/i18n/`）
- [guard_catalog_test.go](../../../../internal/i18n/guard_catalog_test.go)：`guard-rules.json` 规则加载与反序列化、占位符提取、G1 词表对称性与生成 JS 模块字节一致校验、无 `disallow_cjk` 汉字语种扩展测试。
- [guard_go_ast_test.go](../../../../internal/i18n/guard_go_ast_test.go)：Go AST 字符串与桌面 UI 出口检查、协议名位置豁免收集（`collectProtocolNamePositions`）、`i18n.*` 调用键校验与合成违规测试。
- [guard_test.go](../../../../internal/i18n/guard_test.go)：JS 注释剥离与键扫描、HTML `data-i18n*` 扫描及全栈 G2/G4 守卫总入口 `TestG2AndG4FullStackGuardrails`。

### 3.5 Worker 默认配置、对账与常驻生命周期测试（`internal/workers/`）
- [turn_defaults_test.go](../../../../internal/workers/turn_defaults_test.go)：共享 `setupHarnessForDefaultsTest`、`sendAndWaitDefaultsTurn` 与 `codexDefaultsPeer`，覆盖 Codex 同进程、跨进程空闲回收、服务重启及隐式 `reasoning_effort` 重置回归。
- [turn_defaults_deepseek_test.go](../../../../internal/workers/turn_defaults_deepseek_test.go)：共享 `deepSeekDefaultsPeer`，覆盖 DeepSeek 跨空闲回收与重启默认配置恢复及旧未采集 Worker 恢复防污染。
- [reconcile_revocation_test.go](../../../../internal/workers/reconcile_revocation_test.go)：覆盖运行中撤权保锁、迟到对账防覆写人工结论或新轮次、撤权非成功终态防部分输出泄露，以及将原 272 行 `TestFinal3EnterReconciliationAtomicRevocationMerge` 拆解为三段独立验证 helper。
- [reconcile_resident_test.go](../../../../internal/workers/reconcile_resident_test.go)：聚焦对账与常驻进程并发竞争（迟到 `OpenThread` 不覆写新轮常驻、失败对账原子摘除旧常驻、`flushPendingReconcile` 不重挂已关闭轮次）。
- [resident_lifecycle_test.go](../../../../internal/workers/resident_lifecycle_test.go)：聚焦 `CloseWorker` 原子提交顺序、`sameHandle` 不可比较字段防 panic、`ManualPath` 变更淘汰空闲常驻、`Service.Close` 取消阻塞探针与终态迟到 ACK 刷盘报错。
- [claude_events_test.go](../../../../internal/workers/claude_events_test.go)、[context_adapters_and_reader_test.go](../../../../internal/workers/context_adapters_and_reader_test.go) 与 [process_fixture_test.go](../../../../internal/workers/process_fixture_test.go)：分别承接原合集中的 Claude 块校验/错会话丢弃测试、`WorkerReader` 单事务排除回退正文测试及共享 `blockingStdinProc` 假进程夹具。

### 3.6 跨 Harness 上下文读取器与加固测试（`internal/contexts/`）
- [codex_lineage.go](../../../../internal/contexts/codex_lineage.go)：Codex rollout 分段扫描、`session_meta` 头部解析、物理 ID 推导、活动叶段筛选与回退提示匹配、祖先血缘链构建。
- [codex_reader.go](../../../../internal/contexts/codex_reader.go)：`codexParseState` 状态收口、`readCodexConversation` 编排、`verifyCodexSegmentSessionMeta` 与 `parseCodexSegment` 事件/压缩/旧版回滚解析及白名单工具摘要。
- [readers_hardening_windows_test.go](../../../../internal/contexts/readers_hardening_windows_test.go)：Codex 文件替换与 `session_meta` 复验、Claude 主链 `cwd` 与 `compact_boundary` 逻辑父节点、旧版回滚与工具脱敏、JSONL 严格字节预算加固测试（随依赖的 Windows 固定句柄与测试夹具维持 `//go:build windows`）。
- [mirror_hardening_windows_test.go](../../../../internal/contexts/mirror_hardening_windows_test.go)：SQLite 热回滚日志与死 PID 镜像清理、私有镜像根属主/junction 拦截、PF-15 跨进程共享字节锁证明与 SHM 替换恢复测试（将原 207 行主测试拆为阶段性 helper）。

## 4. 文件与函数规模评估

重构后本次 WP1–WP6 涉及的全部 24 个保留及新增代码、脚本与测试文件均显著低于 800 物理行阈值（最高为 `pathguard.go` 579 行、`reconcile_revocation_test.go` 564 行、`turn_defaults_test.go` 539 行、`codex_reader.go` 517 行、`test-local-install-entry.ps1` 500 行、`mirror_hardening_windows_test.go` 496 行）。全部涉及的 Go 产品代码中无超过 100 物理行的函数；仍超过 100 物理行的脚本与测试函数及保留理由如下：

- **`scripts/local-cache-fs.ps1` 中的 `Initialize-LocalCacheNative`（163 行）**：沿用[跨 Worktree 共享本地构建缓存计划](../shared-local-build-cache/plan.md)的既有说明，主体为单一内嵌 Win32 C# P/Invoke 类型定义，不可拆散类型边界。
- **并发竞争与锁交错测试（`reconcile_resident_test.go` 中的 `TestLateReconcileOpenThreadDoesNotOverwriteNewTurnResident` 134 行、`TestReconcileEvictsResidentAtomicallyBeforeNewSend` 153 行、`TestConcurrentFlushPendingReconcileDoesNotReattachClosedTurn` 118 行，及 `reconcile_revocation_test.go` 中的 `TestLateReconcileDoesNotOverwriteManualResolveOrNewTurn` 133 行）**：单个连续的通道同步与状态交错验证流程保留完整时序与本地通道声明，避免机械切片引入隐蔽竞态或降低可读性。
- **`internal/workers/turn_defaults_test.go` 中的 `TestCodexAdapterPerTurnConfigOverridesDoNotLeakAcrossTurns`（145 行）**：本次已通过共享 `codexDefaultsPeer` 从原 297 行收敛至 145 行，内部包含三个同主题 `t.Run` 子测试以保留原有顶层测试名与 `-run` 过滤兼容性，无需为行数强行拆分。
- **既有承接文件中的未改写长测试（`internal/workers/claude_events_test.go` 中的 `TestClaudeAdapterStreamEventHeartbeatAndResumeAfterInterrupt` 125 行、`internal/workers/context_adapters_and_reader_test.go` 中的 `TestP24CompleteBreakpoint3MatrixAndRealAdapterWireFrames` 209 行）**：本轮仅向两份目标文件归位相邻领域测试，未改动这两个既有端到端协议测试的原始结构与断言。

## 5. 验证方式与验收边界

可复现工程验证命令（均在仓库根目录运行）：
- Go 静态检查、全量单测与跨平台编译：`go vet ./...`、`go test -count=1 ./...`、`GOOS=linux GOARCH=amd64 go vet ./internal/contexts && GOOS=linux GOARCH=amd64 go test -c ./internal/contexts`
- 国际化四层守卫：`pwsh -NoProfile -File ./scripts/check-i18n.ps1 -Go go`
- 前端与覆盖清单单测：`node --test tests/*.test.mjs`
- 本地缓存与入口脚本回归（隔离输出目录）：
  - `pwsh -NoProfile -File ./scripts/test-fast-local-install.ps1 -OutputDirectory <new-dir>`
  - `pwsh -NoProfile -File ./scripts/test-local-install-entry.ps1 -OutputDirectory <new-dir>`
- 独立代码等价性审查：通过 Asterhand 启动独立 Codex 只读 reviewer 逐项核对改动前后行为等价性，仅修复本次重构引入的等价性问题，既有问题单独记录不顺带修改。

验证边界：本轮工程验证覆盖全部 Go/Node 单测、Linux `internal/contexts` 交叉编译、i18n 四层守卫与 Windows 本地构建缓存/入口脚本受控回归；真实双机跨节点及在线模型验收沿用既有领域验证流程。
