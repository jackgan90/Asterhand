# Wave 3 平台原语沉淀与重复治理重构计划

## 1. 背景与范围

延续 [Wave 2 核心依赖反转解耦与泛型收口重构](../architecture-refactoring-wave2/plan.md)，本轮聚焦 Windows 平台原语沉淀与跨包重复逻辑收口，按三个并行工作包（3A、3B、3C）及最终集成收紧阶段，沉淀 4 个零内部业务包依赖的平台纯叶子包（`internal/platform/winfs`、`internal/platform/winacl`、`internal/platform/wincom`、`internal/platform/commandtext`），补齐 `internal/platform/userprocess` Job 排空原语与 `internal/platform/textcodec` UTF-8 截断/BOM 剥离原语，在 `internal/quickinput`、`internal/launch`、`internal/desktop` 就地具名消除裸 COM 槽位与 Win32 魔数并收敛同包对话框/剪贴板/浮窗重复逻辑，同时将 4 个新平台包正式锁定进 [internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go)。

涉及领域与权威文档：
- **开发治理（`docs/development`）**：[开发治理设计](../../design.md)、[开发治理需求](../../requirements.md)
- **执行器与工具（`docs/executors`）**：[执行器与工具设计](../../../executors/design.md)、[执行器与工具需求](../../../executors/requirements.md)
- **助手与模型（`docs/assistant`）**：[助手需求](../../../assistant/requirements.md)
- **测试与验收（`docs/testing`）**：[测试需求](../../../testing/requirements.md)

工作包范围：
- **3A `internal/platform/winfs` 与 `internal/platform/winacl` 底座建设与调用方收敛**：
  - 新增零内部业务依赖的 `internal/platform/winfs`（[path.go](../../../../internal/platform/winfs/path.go)、[path_windows.go](../../../../internal/platform/winfs/path_windows.go)、[path_other.go](../../../../internal/platform/winfs/path_other.go)、[handle_windows.go](../../../../internal/platform/winfs/handle_windows.go)、[atomic.go](../../../../internal/platform/winfs/atomic.go)、[atomic_windows.go](../../../../internal/platform/winfs/atomic_windows.go)、[atomic_other.go](../../../../internal/platform/winfs/atomic_other.go) 及双平台测试），提供小而可组合的原语，严禁构造参数膨胀的万能 `SafeOpen`；
  - 新增零内部业务依赖的 `internal/platform/winacl`（[acl_windows.go](../../../../internal/platform/winacl/acl_windows.go)、[acl_other.go](../../../../internal/platform/winacl/acl_other.go) 与 [acl_windows_test.go](../../../../internal/platform/winacl/acl_windows_test.go)），基于官方 `windows.GetAce`、`SetSecurityInfo`/`SetNamedSecurityInfo` 与 `InitializeAcl` 提供通用 DACL 遍历、授权匹配及 owner-only/reinherit 原语；
  - 迁移 5 处非重解析点 `NtCreateFile` 钉住路径、4 处 Windows 真值路径解析、3 处原子写盘及 4 处 ACL 读写路径，完整保留各调用方文件句柄生命周期、删除共享约束、硬链接检查、SQLite DB/SHM 字节锁与提交语义。
- **3B 极简 `internal/platform/wincom`、就地具名 COM/Win32 常量、`quickinput` 去重、`userprocess` Job 排空与 `textcodec` UTF-8/BOM 收口**：
  - 新增零内部及第三方依赖的 `internal/platform/wincom`（[wincom_windows.go](../../../../internal/platform/wincom/wincom_windows.go)、[wincom_other.go](../../../../internal/platform/wincom/wincom_other.go) 与 [wincom_windows_test.go](../../../../internal/platform/wincom/wincom_windows_test.go)），提供带 `//go:uintptrescapes` 的 `Call` 与 `Release`，COM VTable 槽位与 Win32 消息/样式/定时器常量就地归属各接口所属包（[internal/webviewhost/com_windows.go](../../../../internal/webviewhost/com_windows.go)、[internal/webviewhost/win32_consts_windows.go](../../../../internal/webviewhost/win32_consts_windows.go)、[internal/launch/shelllink_windows.go](../../../../internal/launch/shelllink_windows.go)、[internal/desktop/win32_windows.go](../../../../internal/desktop/win32_windows.go)）；
  - 在 `internal/quickinput` 新增 [dialog_clipboard_windows.go](../../../../internal/webviewhost/dialog_clipboard_windows.go) 与 [popup_surface_windows.go](../../../../internal/webviewhost/popup_surface_windows.go) 合并重复的 `OPENFILENAMEW` / 保存对话框、带 6×25ms `OpenClipboard` 重试的剪贴板写入及通知/交互浮窗圆角与事件逻辑；
  - 在 [internal/platform/userprocess/job_windows.go](../../../../internal/platform/userprocess/job_windows.go) 新增 `ErrJobDrainTimeout`、`WaitJobDrained`、`TerminateAndWaitJob`（配 [job_windows_test.go](../../../../internal/platform/userprocess/job_windows_test.go)），收敛 5 处 Job 清理实现并删除重复手写的 `queryJobActiveProcesses`/`hostJobProcessCount`；
  - 在 `internal/platform/textcodec` 新增 [utf8.go](../../../../internal/platform/textcodec/utf8.go)（`ClampUTF8Bytes`、`ClampUTF8String`、`TrimUTF8BOM`）与 [utf8_test.go](../../../../internal/platform/textcodec/utf8_test.go)，收敛全仓纯 UTF-8 字节截断与 BOM 剥离，保留各调用方原有 `TrimSpace`、省略号与预算语义。
- **3C `internal/platform/commandtext` 纯词法与路径预处理原语与 `privatedirs.HarnessHomes()` 单一权威源**：
  - 新增零内部及第三方依赖的 `internal/platform/commandtext`（[pathprefix.go](../../../../internal/platform/commandtext/pathprefix.go)、[tokens.go](../../../../internal/platform/commandtext/tokens.go) 与 [commandtext_test.go](../../../../internal/platform/commandtext/commandtext_test.go)），不引入新第三方依赖（如 `mvdan.cc/sh`）；
  - 仅在 `internal/platform/sandbox`、`internal/workspace/exec_command_parse.go` 与 `internal/workers/policy*` / `agy_commands.go` 间抽取等价词法与路径预处理纯函数，**严格保持三套领域命令策略完全独立**；
  - 将 [internal/workers/policy.go](../../../../internal/workers/policy.go) 与 [internal/harnesses/path.go](../../../../internal/harnesses/path.go) 散落的 Harness 用户主目录列表统一收敛至 `privatedirs.HarnessHomes()`，并使 [internal/workspace/types.go](../../../../internal/workspace/types.go) 的 `MaxExecPollBytes` / `MaxExecSessionBytes` 直接引用 `sandbox.MaxOutputPollBytes` / `sandbox.MaxOutputSessionBytes`。
- **集成核查与架构守卫收紧**：
  - 复核 [internal/platform/sandbox/sandbox_windows.go](../../../../internal/platform/sandbox/sandbox_windows.go)：其中 `[]byte{0xef, 0xbb, 0xbf}` 为写出 `.ps1` 回退脚本的 BOM 前缀而非剥离，三处 `TerminateJobObject` 均为 `s.mu` 锁内非阻塞信号（关闭收尾由 `s.done` 与管道关闭排空，`ProcessesStopped()` 已复用 `userprocess.JobProcessCount`），维持原实现以保护并发与锁语义；
  - 更新 [internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go)，将 `internal/platform/winfs`、`internal/platform/winacl`、`internal/platform/wincom`、`internal/platform/commandtext` 加入零内部依赖纯叶子包白名单（双平台存在且受检），确认 `internal/platform/sandbox` 继续严格仅允许 `internal/platform/*` 与 `internal/i18n`。

## 2. 需求与契约边界

- 关联既有需求 ID（本轮为纯平台原语沉淀与内部重复治理，不新增对外产品功能，严格守住既有契约与治理要求）：
  - [开发治理需求](../../requirements.md)：`DEV-02`（同步领域文档、计划与验证说明）、`DEV-04`（800 行职责评估与 1000 行/100 行软约束）、`DEV-10`（长期文档独立性与版本控制链接）、`DEV-11`（验证边界与可复现入口）、`DEV-12`（运行期文本词表与静态守卫）
  - [助手需求](../../../assistant/requirements.md)：`AST-TOOLS-07` / `AST-TOOLS-09`（受限工作区脚本与第二阶段 Tier 2 提权执行边界、凭据目录保护与 `FILE_SHARE_READ` 句柄锁定）、`AST-TOOLS-15`（本机只读路径访问、受保护目录与最终句柄路径核验）、`AST-CHAT-CAP` / `AST-CHAT-FILE`（截图/录屏另存与剪贴板交互、附件提取工作副本）
  - [执行器与工具需求](../../../executors/requirements.md)：`EXEC-CMD-04` / `EXEC-CMD-14` / `EXEC-CMD-15`（受管本地命令普通用户进程树清理、统一状态机仲裁与平台窄接口分离）、`EXEC-TOOLS-02` / `EXEC-TOOLS-03` / `EXEC-TOOLS-07`（工作区与外部只读句柄校验、非重解析点保护与保守命令词法/五层提权策略）、`EXEC-HARNESS-06` / `EXEC-HARNESS-07` / `EXEC-HARNESS-09` / `EXEC-HARNESS-14`（项目工作区与 5 类 Harness worktree 校验、Job 进程树终止与活跃进程清零核验、硬底线策略评估与 Windows 句柄级防逃逸/SQLite DB/SHM 共享字节锁上下文镜像）
  - [测试需求](../../../testing/requirements.md)：`TEST-01`（单台 Windows 无模型 key 运行核心状态与回归测试）、`TEST-02`（真实数据库与进程边界测试）、`TEST-06`（平台分层与跳过边界显式记录）、`TEST-TOOLS-01`（真实 Windows 验证路径、目录链接、硬链接、外部进程竞争与恢复修订）
- 兼容性边界：
  - 不变更对外 CLI/MCP 操作名、JSON 线缆协议、错误码、配置 Schema、SQLite 数据库版本或[覆盖清单](../../../automation/coverage.md)映射；
  - 聊天剪贴板写入并入共享 `writeClipboardItems` 后自然获得与截图/录屏一致的 6×25ms `OpenClipboard` 瞬时占用重试，`executor/path_windows.go` 复用 `winfs` 真值路径解析后自然支持 `>= 248` 字符长路径前缀（保留既有 `err.executor.path_too_long` 语义）。

## 3. 设计要点

### 3.1 3A：`internal/platform/winfs` 与 `internal/platform/winacl`
- **精悍可组合的文件系统原语（`winfs`）**：
  - [path.go](../../../../internal/platform/winfs/path.go) / [path_windows.go](../../../../internal/platform/winfs/path_windows.go) / [path_other.go](../../../../internal/platform/winfs/path_other.go) 统一 `LongPathThreshold = 248`、`StripExtendedPrefix`（兼容 `\\?\` 与 `\\?\UNC\`）、`ToExtendedPath`、`IsNotExist`、`FinalPathByHandle` 与 `ResolveExistingPath`，供 `harnesses/path_windows.go`、`platform/sandbox/sandbox_windows.go`、`executor/path_windows.go`、`workspace/files_windows.go` 复用；
  - [handle_windows.go](../../../../internal/platform/winfs/handle_windows.go) 提供 `RelativeOpenSpec`、`OpenRelative`（强制 `OBJ_CASE_INSENSITIVE` + `FILE_OPEN_REPARSE_POINT` 并将 `NTStatus` 映射为 Win32 errno）、`FileIdentity`、`InspectHandle`、`SplitDrivePath`、`OpenRootDir`、`PinDirChain`、`CloseFiles` 与 `MarkDeleteByHandle`；
  - 各调用方完整保留自身文件句柄语义：`contexts/{path_safety,mirror_root}_windows.go` 保留 SQLite DB/SHM 非阻塞共享字节锁偏移、`NumberOfLinks == 1` 硬链接拦截与镜像根安全清理，`workspace/{files,attachment_copy}_windows.go` 保留工作区删除共享限制、独占暂存创建与 canonical base 核对，`quickinput/record_source_windows.go` 保留录屏源文件钉住语义；
  - [atomic.go](../../../../internal/platform/winfs/atomic.go) / [atomic_windows.go](../../../../internal/platform/winfs/atomic_windows.go) / [atomic_other.go](../../../../internal/platform/winfs/atomic_other.go) 提供 `AtomicWriteFile`，通过显式 `WithReplaceMode` 区分 `ReplaceRename`（`config/config.go`、`launch/run.go` 保持 `Sync + Rename`）与 `ReplaceWriteThrough`（`quickinput/preferences.go` 保持 Windows `MoveFileExW(MOVEFILE_REPLACE_EXISTING|MOVEFILE_WRITE_THROUGH)`，顺势移除多余的 `preferences_{windows,other}.go`）。
- **基于官方 API 的 ACL 原语（`winacl`）**：
  - [acl_windows.go](../../../../internal/platform/winacl/acl_windows.go) 提供 `ForEachACE`（调用 `windows.GetAce`）、`ACESID`、`HasAccessGrant`（跳过 `INHERIT_ONLY_ACE` 与非允许项）、`CurrentUserSID`、`VerifyHandleOwnedByCurrentUser`、`ApplyOwnerOnlyDirDACLHandle`、`ApplyOwnerOnlyDirDACLPath`、`ReinheritHandleDACL` 与 `Supported`（配非 Windows 桩 [acl_other.go](../../../../internal/platform/winacl/acl_other.go)）；
  - [internal/workers/acl_windows.go](../../../../internal/workers/acl_windows.go) 彻底淘汰手写 `unsafe` ACE 偏移计算，[internal/platform/sandbox/acl_windows.go](../../../../internal/platform/sandbox/acl_windows.go)、[internal/contexts/mirror_root_windows.go](../../../../internal/contexts/mirror_root_windows.go) 与 [internal/config/secrets_windows.go](../../../../internal/config/secrets_windows.go) 共用底层原语，各领域继续独立掌握告警、授权与恢复策略。

### 3.2 3B：`wincom`、就地常量、`quickinput` 去重、`userprocess` Job 排空与 `textcodec` UTF-8/BOM
- **极简 `wincom` 与常量就地归属**：
  - [internal/platform/wincom/wincom_windows.go](../../../../internal/platform/wincom/wincom_windows.go) 仅依赖 stdlib `syscall`/`unsafe`（零内部/第三方依赖，配 [wincom_other.go](../../../../internal/platform/wincom/wincom_other.go) 非 Windows 桩），导出带 `//go:uintptrescapes` 的 `Call(obj, slot, args...) uintptr` 与 `Release(obj)`，避免 Go 栈增长导致原生输出指针失效；
  - 三套 COM 分发器复用底层 `wincom` 同时保留各自返回与线程约定：[internal/webviewhost/com_windows.go](../../../../internal/webviewhost/com_windows.go) 保持 HRESULT → error 转换，[internal/quickinput/hdr/native_windows.go](../../../../internal/quickinput/hdr/native_windows.go) 保持原始 `uintptr` 返回，[internal/launch/shelllink_windows.go](../../../../internal/launch/shelllink_windows.go) 保持 ShellLink + STA 绑定；
  - 不建立全局大杂烩 `platform/win32` 包：全部 COM VTable 槽位常量（含 `surface_content_windows.go` 原先的 `{8,10,12,14,16,18,20}` / `{24,26,28}` 裸数组及 `shelllink_windows.go` 槽位）与 Win32 消息/样式/SWP/OFN/剪贴板/菜单/定时器（`70/71/72`）/基准 DPI（`96`）常量就地定义在所属接口包（[internal/webviewhost/com_windows.go](../../../../internal/webviewhost/com_windows.go)、[internal/webviewhost/win32_consts_windows.go](../../../../internal/webviewhost/win32_consts_windows.go)、[internal/launch/shelllink_windows.go](../../../../internal/launch/shelllink_windows.go)、[internal/desktop/win32_windows.go](../../../../internal/desktop/win32_windows.go)）。
- **`quickinput` 对话框、剪贴板与浮窗去重**：
  - [dialog_clipboard_windows.go](../../../../internal/webviewhost/dialog_clipboard_windows.go) 统一 `openFileNameW`、`runSaveFileDialog` 与带 6×25ms 重试的 `writeClipboardItems`（覆盖截图导出、录屏另存/拖放、脚本选择与聊天剪贴板）；
  - [popup_surface_windows.go](../../../../internal/webviewhost/popup_surface_windows.go) 抽取 `popupGDI`、`positionLayeredPopup`、`applyRoundedPopupBounds` 与 `popupWindowEvent`，合并 [notification_surface_windows.go](../../../../internal/noticehost/surface_windows.go) 与 [worker_action_surface_windows.go](../../../../internal/noticehost/worker_action_surface_windows.go) 的重复浮窗逻辑，解除后者对 `notificationGDI` 的耦合。
- **Job 排空与 UTF-8/BOM 原语收口**：
  - [internal/platform/userprocess/job_windows.go](../../../../internal/platform/userprocess/job_windows.go) 新增 `ErrJobDrainTimeout`、`WaitJobDrained`、`TerminateAndWaitJob`；删除 `workers/process_windows.go` 手写的 `queryJobActiveProcesses`/`waitJobEmpty` 及 `quickinput/host_process_windows.go` 重复的 `hostJobProcessCount`/`newHostJob`，统一收敛 5 处 Job 清理并严格维持各自等待与错误语义：`workers/process_windows.go`、`localcommands/execution_windows.go` 与 `quickinput/host_process_windows.go` 保持既有有界排空轮询，而 `executor/process_windows.go`（`TerminateAndWaitJob(job, 1, 0, 0)` 后关闭句柄）与 `workspace/media_pdf_windows.go`（`defer windows.CloseHandle(job)` 配合零等待终止回调）严格维持原零等待清理语义，不引入额外轮询耗时；
  - [internal/platform/textcodec/utf8.go](../../../../internal/platform/textcodec/utf8.go) 新增零分配 `ClampUTF8Bytes`、`ClampUTF8String` 与 `TrimUTF8BOM`，收敛 `textcodec/stream.go`、`workers/{text_budget,codex_protocol,model_catalog_budget}.go`、`contexts/types.go`、`automation/mcp_text_budget.go`、`app/{automation_logs,automation_message_preview,automation_workers_wait_budget,chat_agent_replies,chat_platform_budget,local_delegation}.go`、`workspace/web_fetch.go`、`harnesses/mcp_antigravity.go`、`executor/identity_doc.go`、`launch/installation.go`（`workspace/descriptor.go` 具备 rune+byte 双上限与空白折叠语义，保持原实现不动）。

### 3.3 3C：`internal/platform/commandtext` 与 `privatedirs.HarnessHomes()`
- **零策略词法与路径预处理原语（`commandtext`）**：
  - [pathprefix.go](../../../../internal/platform/commandtext/pathprefix.go) 提供 `ASCIILower`、`HasWindowsDrivePrefix`、`StripFileURIPrefix`（忽略 ASCII 大小写，供 `workers` 与 `sandbox` 的 `unquotedAllowedSpanCandidates` 使用）、`StripFileURIPrefixExact`（严格小写 `file:///` / `file://`，供 `sandbox` 的 `stripTokenPathPrefixes` 与 `workspace` 的 `normalizeCandidatePathToken` 使用，确保大写/混合大小写 `FILE:///`、`File:///` 保持基线 Tier 1 语义而不误切 Tier 2 或触发 `policy_denied`）、`StripTildePrefix`、`StripHomePrefix`、`ExpandEnvVars`、`ExpandKnownPathEnvVars`、`HasDotDotSegment`、`TrimShellQuotes`、`SplitAssignmentValue`、`ExtractFlagArgValue`、`TrimTokenEnclosure`；
  - [tokens.go](../../../../internal/platform/commandtext/tokens.go) 提供 `IsStatementBreak`、`IsShellStmtSeparatorAt`、`CollectQuotedSpans`、`ScanLooseTokens`、`SplitStatementSegments`、`SplitShellTokens`、`SplitQuotedArgs`；
  - **三套领域策略保持严格独立**：`internal/platform/sandbox/{pathguard,elevation}.go` 继续独自持有沙箱敏感路径与提权动词判定；`internal/workspace/exec_command_parse.go` 继续独自持有 PowerShell 直接调用语义、审批、信任与执行前复核；`internal/workers/{policy,policy_cmd_paths,policy_cmd_cwd,agy_commands}.go` 继续独自持有 Harness 风险评估、工作目录追踪与 worktree 例外。
- **敏感 Harness 主目录单一权威源与常量对齐**：
  - [internal/workers/policy.go](../../../../internal/workers/policy.go) 与 [internal/harnesses/path.go](../../../../internal/harnesses/path.go) 统一复用 `privatedirs.HarnessHomes()`，同时各自保留专有附加项（`alwaysBlockedMarkers`、`AppData`、`.gemini/antigravity/worktrees`），并在 [internal/harnesses/path_test.go](../../../../internal/harnesses/path_test.go) 增补一致性单测；
  - [internal/workspace/types.go](../../../../internal/workspace/types.go) 将 `MaxExecPollBytes`/`MaxExecSessionBytes` 直接指向 `sandbox.MaxOutputPollBytes`/`sandbox.MaxOutputSessionBytes`。

### 3.4 架构守卫收紧
[internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go) 在 `allowedInternalImports` 与 `allowedInternalDeps` 中新增 4 个零内部依赖纯叶子包：
- `internal/platform/winfs`
- `internal/platform/winacl`
- `internal/platform/wincom`
- `internal/platform/commandtext`

上述 4 个包均包含跨平台文件或非 Windows 桩文件，不列入 `windowsOnlyPackages`，因此在 Windows 与 Linux 生产依赖图中均存在且必须满足零项目内部包依赖；同时 `internal/platform/sandbox` 继续严格锁定为仅允许 `internal/platform/*` 与 `internal/i18n`（0 业务域包）。

## 4. 文件与函数规模评估

按[代码风格规范](../../code-style.md)与[800 行职责评估决策](../../adr/003-file-size-review.md)对本轮全部 116 个改动/新增/删除的代码与测试文件（新增 24、修改 90、删除 2，另含 5 个同步更新的文档文件，合计 121 个文件）执行全量行数统计与 Go AST 函数规模核查：
- **零文件达到 800 行提醒值或 1000 行软上限**：全仓所有新增及修改文件均远低于 800 物理行，无需触发 800 行职责提醒或超限拆分确认流程。改动/新增代码与测试文件中行数最高的前五位依次为 [internal/platform/sandbox/sandbox_windows.go](../../../../internal/platform/sandbox/sandbox_windows.go)（641 行）、[internal/contexts/path_safety_windows.go](../../../../internal/contexts/path_safety_windows.go)（550 行）、[internal/webviewhost/surface_windows.go](../../../../internal/webviewhost/surface_windows.go)（538 行）、[internal/app/local_delegation.go](../../../../internal/app/local_delegation.go)（535 行）与 [internal/workspace/exec/command_parse.go](../../../../internal/workspace/exec/command_parse.go)（原 `internal/workspace/exec_command_parse.go`，522 行）；新增文件中最长者为 [internal/platform/commandtext/commandtext_test.go](../../../../internal/platform/commandtext/commandtext_test.go)（448 行），核心新增生产文件均保持紧凑（`pathprefix.go` 263 行、`tokens.go` 256 行、`handle_windows.go` 224 行、`acl_windows.go` 190 行、`dialog_clipboard_windows.go` 162 行、`win32_consts_windows.go` 134 行、`popup_surface_windows.go` 120 行、`wincom_windows.go` 59 行、`utf8.go` 48 行）。
- **经 Go AST 核实，本轮新增或实质修改的超 100 物理行函数数量为 0**：全部新增 Go 函数均 ≤ 80 物理行（最长新增函数为 `TestForEachACEAndHasAccessGrant`，[acl_windows_test.go#L14-L93](../../../../internal/platform/winacl/acl_windows_test.go#L14-L93)，80 行；新增领域回归测试 `TestExecFileURICaseSensitivityKeepsTier1Baseline` 为 69 行、`TestFileURIPrefixCaseSensitivityBoundaries` 为 37 行、`TestStripFileURIPrefixExact` 为 25 行）。
- **存量超 100 物理行函数在本次改动文件中的分布核对**：全部 116 个改动 Go 文件中共存在 6 个既有的超 100 行函数，均未增长且无实质控制流扩张：

| 函数 | 位置 | 物理行数（变化） | 本轮触及情况与内聚性评估 |
|---|---|---:|---|
| `(*App).readAutomationLog` | [automation_logs.go#L141-L246](../../../../internal/app/automation_logs.go#L141-L246) | 106（原 112，**-6**） | 仅以 `textcodec.ClampUTF8String` 机械替换两处手写 UTF-8 截断循环（净缩短 6 行），保持日志游标解码与分块截断状态机内聚 |
| `ParseIdentityMarkdown` | [identity_doc.go#L114-L215](../../../../internal/executor/identity_doc.go#L114-L215) | 102（原 102，**0**） | 仅 1 行机械替换为 `textcodec.TrimUTF8BOM`，保持 `IDENTITY.md` 解析状态机完整内聚 |
| `RewriteIdentityName` | [identity_doc.go#L275-L390](../../../../internal/executor/identity_doc.go#L275-L390) | 116（原 118，**-2**） | 仅 4 行机械替换为 `textcodec.TrimUTF8BOM` 并保留原 BOM 写回（净缩短 2 行），保持行区间定位与往返校验内聚 |
| `TestValidateWorkspacePathAllowsOnlyValidHarnessGitWorktrees` | [path_test.go#L37-L272](../../../../internal/harnesses/path_test.go#L37-L272) | 236（原 236，**0**） | 函数体 0 行改动（仅同文件末尾新增 24 行 `HarnessHomes` 一致性测试），不越界重构 |
| `TestPathGuardRootAndEmptyTempBoundaries` | [path_resolve_test.go#L56-L193](../../../../internal/platform/sandbox/path_resolve_test.go#L56-L193) | 138（原 138，**0**） | 函数体 0 行改动（仅同文件末尾新增 37 行 `file:///` 大小写边界测试），不越界重构 |
| `spawnManagedProcessWithAdmit` | [process_windows.go#L59-L163](../../../../internal/workers/process_windows.go#L59-L163) | 105（原 105，**0**） | 函数体 0 行改动（仅同文件其他清理函数迁移至 `userprocess` 原语），不越界重构 |

## 5. 验收条件与可复现验证命令

验收条件：
1. `internal/archcheck/boundaries_test.go` 锁定 4 个新平台纯叶子包（`winfs`、`winacl`、`wincom`、`commandtext`）与 `sandbox` 规则并在 Windows/Linux 依赖图上均成立。
2. 全仓 `go vet ./...`、`go test -count=1 ./...` 与 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...` 全绿，覆盖 `internal/platform/...`、`internal/workspace`、`internal/contexts`、`internal/workers`、`internal/quickinput/...`、`internal/archcheck` 等全部包。
3. 动态发现的全量前端单测（`tests/*.test.mjs`）、四层 i18n 守卫与前端静态资源校验全部通过；全部改动 Go 文件满足 `gofmt` 且无空白/格式问题。
4. 本轮新增与更新的全部 Markdown 文档相对链接与行号/标题锚点零死链，且链接目标均进入版本控制。

可复现验证命令（均在仓库根目录执行）：
- Go 静态检查、全量单测与架构守卫：`go vet ./...`、`go test -count=1 ./...`
- 平台新包零内部依赖核验：`go list -f '{{.ImportPath}} -> {{.Deps}}' ./internal/platform/winfs ./internal/platform/winacl ./internal/platform/wincom ./internal/platform/commandtext`
- Linux 交叉编译：`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...`
- 动态全量前端单测：
  ```powershell
  $tests = @(Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File | Sort-Object Name | ForEach-Object { $_.FullName })
  node --test @tests
  ```
- 国际化四层守卫与前端资源完整性：`pwsh -NoProfile -File ./scripts/check-i18n.ps1 -Go go`、`node ./scripts/verify-frontend-assets.mjs`

验证边界：
- 本轮工程验证在 Windows x64 仓库根目录执行（含全仓 `internal/workspace` 与真实 Windows 句柄/ACL/Job/COM 原语测试）；Linux 侧验证覆盖交叉编译（`CGO_ENABLED=0`）与 `go list` 构建标签及零内部依赖核查，未在真实 Linux/macOS 宿主执行原生运行时测试；
- Playwright 浏览器测试与录屏原生引擎测试的环境变量跳过边界沿用 [Wave 1 计划](../architecture-refactoring-wave1/plan.md#5-验收条件与可复现验证命令)；双机跨节点与真实在线模型验收沿用既有领域验收流程。
