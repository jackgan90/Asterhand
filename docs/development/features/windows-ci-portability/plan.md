# Windows CI 的路径兼容与测试隔离

## 范围和约束

沿用 [TEST-01、TEST-02、TEST-03、TEST-06](../../../testing/requirements.md) 和 [DEV-02、DEV-04、DEV-11](../../requirements.md)。覆盖 Windows 文件路径、私有镜像目录、安装识别、沙箱、Worker、节点发现和工作区恢复测试。保持 CLI、MCP、持久化格式、发布门禁与手工验收范围不变。

## 设计

- [工作流依赖](../../design.md)使用原生 Node 24 的官方 Actions，保持只读权限、触发事件、工具链和超时不变。按[测试设计](../../../testing/design.md)单独运行启动器测试，在两台独立运行器上分组执行应用包并核对实际用例，其余包动态发现。

- 同一目录的 8.3 名和长名应得到一致的安装识别、目录归属和策略判定。仅展开已有目录的名字，保留联接路径检查、工作区内部别名拒绝及逐级句柄验证。
- 按 [WEB-MGMT-03、WEB-MGMT-08](../../../web/requirements.md) 和 [Windows 路径测试规范](../../code-style.md#windows-路径测试)验证原生文件选择、管理宿主拖放与本地引用、浏览器和桌面脚本选择。保留短名输入，分别检查所选对象、规范路径及保护目录拒绝结果。
- 新建私有镜像时明确指定当前用户为所有者。打开旧目录仍按实际所有者和重解析点检查，拒绝异主目录。
- 发现测试控制候选设备来源，写锁测试固定假适配器对应的可执行文件。保留真实监听、HTTP、数据库、跨重启互斥、快捷方式互操作和中文路径读写测试。
- 工作区故障注入前检查每个准备步骤，在失败或断言中止时也要解除锁和恢复注入状态。
- 大批量审批遵守 [EXEC-HARNESS-06、EXEC-HARNESS-09](../../../executors/requirements.md)，按[执行器设计](../../../executors/design.md)复用同一次评估的受保护目录解析结果，逐个解析目标。覆盖末尾敏感路径、联接变化、三条并发审批及单条完整命令和多条压缩响应。
- 并发问答和多轮审批用可推进的时钟检验等待期间暂停和恢复后的两种超时边界。保留单次拒绝、会话授权、自动批准及高风险命令必须人工决定的断言。真实 PowerShell 用例分别等待进程退出与后台记录完成，前台转后台时核对原会话的输出和锁释放。沿用产品的执行时限和 CI 作业时限。
- [后台执行测试](../../../../internal/workspace/exec_background_windows_test.go)直接在沙箱宿主执行脚本。另用[沙箱进程树测试](../../../../internal/platform/sandbox/sandbox_windows_test.go)确认真实子进程的创建、终止和输出管道收尾。
- 按 [AST-PEER-04、AST-CHAT-10](../../../assistant/requirements.md) 验证委派撤销。控制准备和派发的先后顺序，检查撤销返回时的消息状态、失败记录重试和运行时提交次数。直连与同机转交按[同一授权来源](../../../assistant/conversations.md)撤销。
- [提权脚本测试](../../../../internal/workspace/exec_escalation_verify_windows_test.go)在沙箱宿主直接执行脚本，覆盖前台和立即转后台。分别验证 PowerShell 的 `-File` 和 `-Command` 参数指向的脚本被正确识别和锁定。
- [安装器和启动器互斥锁测试](../../../../internal/launch/mutex_windows_test.go)按 [INST-20、INST-26](../../../installation/requirements.md)核对两种 PowerShell 下的五组目录。每个宿主分别初始化一次，每组重新获取和释放真实命名互斥量。
- [快捷输入草稿测试](../../../../tests/live-editors.test.mjs)等待实际编辑器回复并核对请求 ID，保留异步修订计算、草稿冲突、受限目标和提交次数断言。可单独运行 `node --test tests/live-editors.test.mjs`。
- [WEB-UX-08](../../../web/requirements.md) 要求操作控件的文字不可拖选。按[控件选择测试](../control-text-selection/plan.md)同时验证录屏的设备下拉框和播放速度控件。

## 验收

在仓库根目录用 PowerShell 7 分别运行 `./scripts/test-ci-go.ps1 -Group Default`、`./scripts/test-ci-go.ps1 -Group App1` 和 `./scripts/test-ci-go.ps1 -Group App2`。核对两组应用测试名称互斥且合计与 Go 发现的清单一致，启动器两种宿主和五种路径均执行。运行 `go test -count=5 -run 'Test(InteractionBridgeApprovalFlowsAndTimerPause|ConcurrentTwoQuestionsStayWaiting)' ./internal/workers` 检查暂停与恢复。

运行 `go test -count=5 -run 'Test(LocalDelegationPropagatesPeerAuthAndRevokes|PeerRevoke|ExecEscalationReauditFinalVerify|PowerShellScriptLock)' ./internal/app ./internal/conversation ./internal/workspace ./internal/workspace/exec`。撤销后立即按原操作查询，确认未派发消息被拒绝且不会提交。脚本须在最终校验、启动和规则写入时防止替换，正常退出后可再次写入。

运行 `go test -count=3 -run 'Test(InstallerLauncherMutexInterop|ExecDetachedUnpolled|DetachedExitCleansSandboxTemp|E2EnvScrubJobKillAndTLSHint|WindowsSessionDiagnostics)' ./internal/launch ./internal/workspace ./internal/platform/sandbox`。用 `-v` 查看互斥锁各阶段用时，确认路径组均执行，后台脚本的标记输出、日志、临时目录和进程树断言均通过。

在下述环境重复运行 `go test -count=3 -run 'Test(PublicWorkersWaitAnyOversized|WaitAnyBudgetOversized|ConcurrentTwoQuestions|ExecDetachedUnpolled|DetachedExitCleansSandboxTemp|ExecEscalationReauditFinalVerify|EvaluateInteractionRisk)' ./internal/app ./internal/workers ./internal/workspace`。核对每轮的结果和耗时，随后运行全量检查。

按[测试设计](../../../testing/design.md)在 Windows 运行 [CI](../../../../.github/workflows/ci.yml) 的完整命令，使用同一 NTFS 临时目录的长名和真实短名复测。确认同一工作区的文件可读写，保护目录拒绝、别名拒绝、联接替换拦截、所有者和 ACL 校验仍生效。没有 Tailscale 和 Codex 时也要执行监听和写锁断言。完整保留 Linux 交叉编译、Windows 原生构建和 CLI/MCP 实进程验证。

在仓库之外选择支持 8.3 名的用户临时目录，避免不同的临时项目继承同一个 Git 工作树。使用 PowerShell 分别在两个新进程中执行以下步骤。第一次使用 `$base.FullName`，第二次将 `$path` 换成 `$alias`。确认两种拼写确实不同，且测试日志中真实短名用例已执行。

```powershell
$base = New-Item -ItemType Directory -Force -Path (Join-Path ([IO.Path]::GetTempPath()) 'AsterhandCITest')
$alias = (New-Object -ComObject Scripting.FileSystemObject).GetFolder($base.FullName).ShortPath
if ($alias -eq $base.FullName) { throw 'NTFS alias required for this check' }
$path = $base.FullName
$env:TEMP = $env:TMP = $env:GOTMPDIR = $path
$env:ASTERHAND_CHAT_NODE = (Get-Command node).Source
$env:CGO_ENABLED = '0'
go test -count=1 ./...
```

在上述两种路径下运行 `go test -count=1 -v -run '^Test(FileDialogPaths|ManagementDropInspectionOffSTA|ManagementDropRootAliases|ManagementProtectedRootsCoverScriptsFilesAndDrops|ManagementNativeReferencesStayLocalAndExpire|ScriptPickerAPISelectionCancellationAndAuthentication|ManagementAppShutdown)$' ./internal/platform/filedialog ./internal/managementhost ./internal/app`。检查四种对话框模式、保护目录拒绝、引用过期和两种脚本选择入口，并确认真实短名用例已执行。

在上述两种路径下可单独运行 `go test -count=1 -run '^TestLiteralGitDirAndTrustedRoot$' ./internal/workers`。确认[只读 Git 信任测试](../../../../internal/workers/readonly_git_test.go)从仓库根和子目录得到同一个规范根目录，遇到 linked worktree 的 `.git` 文件时仍停止查找。

关键回归覆盖[目录别名与联接](../../../../internal/platform/winfs/winfs_windows_test.go)、[受保护目录与授权](../../../../internal/platform/sandbox/short_path_windows_test.go)、[新建父目录与短名拒绝](../../../../internal/workspace/short_path_windows_test.go)和[中文快捷方式](../../../../internal/launch/unicode_windows_test.go)。在不支持生成短名的位置，需到启用 8.3 名的 NTFS 卷另行运行别名测试。
