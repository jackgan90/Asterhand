# Harness Worktree 窄范围协作与 `install-local` 脱离启动

## 目标与范围

解决两项由安全性防护边界引起的日常易用性限制，同时保持既有安全底线与正式安装器契约不降级：

1. **Coding Harness Worktree 窄范围放行（`EXEC-HARNESS-06`、`EXEC-HARNESS-09`）**：允许将受支持 Coding Harness（Antigravity、Codex、Claude Code、DeepSeek Harness）在其用户主目录约定的 `worktrees` 容器下创建的真实 Git worktree 目录用作编程协作 `workspace_root`，并仅将该 Worker 自身的工作区从运行期路径红线中豁免；继续强拒绝容器根、无 `.git` 分组目录、同级其他 worktree、全部配置/会话/凭据目录及非法穿越。
2. **`install-local` 受限 Job 脱离启动（`INST-25`、`INST-30`、`INST-37`）**：当开发机由外部 Coding Agent（或任何 Windows Job Object 宿主，含单层与外层可能带 `KILL_ON_JOB_CLOSE` 的嵌套 Job）执行 `scripts/install-local.ps1` 时，自动（或按 `-LaunchMode Detached`）经当前用户交互式 Windows Explorer Desktop Shell COM 委托启动已校验的 `AsterhandLauncher.exe`，使安装后的节点进程树彻底脱离短命 Job 并在脚本退出后保持运行，供用户直接打开 Web/托盘验收；正式 `install.ps1` 保持不变。

不在范围内：放开 `~/.gemini/config`、`~/.gemini/antigravity/brain`、`~/.codex/sessions`、`~/.claude/projects`、`~/.claude.json`、`~/.ssh` 等敏感路径；放宽正式 `install.ps1` 行为或允许外部脚本通过 Explorer COM 启动任意路径/参数。

---

## 设计要点

### 1. Coding Harness Worktree 窄范围放行

- **白名单容器根与真实 Git Worktree 约束（`internal/harnesses/path.go`、`path_windows.go`、`path_other.go`）**：
  - 固定允许用户主目录下 5 个容器相对路径：`.gemini/antigravity/worktrees`、`.gemini/worktrees`、`.codex/worktrees`、`.claude/worktrees`、`.dsh/worktrees`。
  - 先经 `CanonicalPath` 解析全部符号链接与 Windows junction（`GetFinalPathNameByHandle`）再检查，同时以 `AbsCleanPath` 校验未解链原始入口（防止 `~/.gemini/config -> %TEMP%\...` 借临时目录例外绕过，并保证普通开发目录 junction 指向 `%LOCALAPPDATA%\Temp` 子目录仍可放行；并对 Windows 升级前的旧 junction 工作区提供 `LegacyCanonicalPath` / `WorkspaceIDMatchesRoot` 及 `workers` 查询/别名/回复兼容）：
    - 拒绝容器目录重解析点重定向到其他路径（要求解析后 `wtRoot` 与预期容器路径 `filepath.Join(canonUser, rel)` `SamePath` 一致，防止通过 junction 把白名单迁入 `~/.gemini/config` 或 `~/.ssh`）；
    - 拒绝容器根目录本身（如 `~/.gemini/antigravity/worktrees`）；
    - 沿规范路径向上遍历严格位于容器根之下的祖先目录，至少存在一处非符号链接/junction（含 `os.ModeSymlink|os.ModeIrregular`）`.git`（普通目录，或大小 `<= 4096` 字节且去除空白后以 `gitdir:` 开头的常规文件），从而拒绝容器根、分组目录（如 `worktrees/Asterhand`）与普通非 Git 目录。
  - 导出 `IsAllowedHarnessWorktreePath(rawPath string) bool`、`IsRepoHarnessWorktreePath(rawPath string) bool` 与 `MatchesSensitiveRootPath` 供 `internal/workers` 复用单一判定逻辑。
- **工作区限定运行期硬底线豁免（`internal/workers/policy.go`、`agy_commands.go`）**：
  - `isHardRedlineTarget(canon, rawAbs, nodeHome, canonWS)`：`.ssh`、`.aws`、`.gnupg`、`.kube`、`.azure`、`.config/gcloud`、`.claude.json`、用户主目录本身、`nodeHome` 与系统目录永不豁免（含原位置与重定位真实目标双重比对）；仅当命中的用户主目录 harness 路径严格位于 `canonWS` 之内且 `canonWS` 自身通过 `IsAllowedHarnessWorktreePath` 时才放行。跨向同级 worktree 或 `.gemini/config` 仍触发 `HardRedline`。
  - `hasSensitiveCredentialRef(cmd, canonWS)`：对 `/.gemini/`、`/.codex/`、`/.claude/`、`/.dsh/` 逐处提取所属路径片段（支持带空格和单 `&` 文件夹名如 `Research & Development` 的引号路径与 `~`/`%USERPROFILE%`/`$env:USERPROFILE`/`$HOME` 展开），要求无 `..` 穿越且规范化后严格等于 `canonWS` 或以 `canonWS + "/"` 为前缀；`extractCommandPaths` 按外层 shell 可执行程序及脚本标志（如 `pwsh -Command`、`bash -c`、`cmd /c`）保留嵌入式脚本扫描并豁免 `go test -C` / `rg -e` 等普通路径参数；`extractTrackedCommandPaths` 按 `InteractionRequest.Workdir` 与逐语句 `cd`/`Set-Location` 状态评估相对路径（涵盖 Antigravity `AccessReadOnly` 的 `dir/file` 路径）。已知静态解析边界：复合条件链如 `cd A || cd B; ...` 与不同 shell 方言在 `(...)` 分组下的 `cwd` 作用域差异仍以保守静态规则处理。同命令中若混入其他凭据目录、同级 worktree 或穿越片段仍直接拒绝。非用户主目录下的仓库内置 worktree 仅在 `IsRepoHarnessWorktreePath` 确认当前工作区自身处于合法 `worktrees` 布局且非硬底线路径时放行其内部路径引用，普通仓库根保持原基线拦截。

### 2. `install-local` 脱离启动

- **Job 检测与启动模式解析（`scripts/local-detached-launch.ps1`、`scripts/install-local.ps1`）**：
  - `install-local.ps1` 新增 `-LaunchMode`（`Auto` 默认 / `Direct` / `Detached`）与 `-NoBrowser` 开关，并保持独立于正式 `install.ps1`（`install.ps1` 零改动）。
  - `Test-LocalProcessInKillOnCloseJob` 通过 Win32 `IsProcessInJob` 判定当前进程是否位于 Windows Job Object（含单层与嵌套 Job；因内核 `QueryInformationJobObject(IntPtr.Zero)` 仅返回最内层标志且最内层 `SILENT_BREAKAWAY_OK` 仍可能落入外层 `KILL_ON_JOB_CLOSE` Job）。
  - `Test-LocalDesktopShellAvailable` 在交互用户会话中通过专用 STA 线程探测 `CShellWindows` -> `FindWindowSW(SWC_DESKTOP)` -> `IServiceProvider.QueryService(SID_STopLevelBrowser)` -> `IShellBrowser.QueryActiveShellView()` -> `IShellView.GetItemObject(SVGIO_BACKGROUND)` -> `IShellFolderViewDual.get_Application()` -> `IShellDispatch2`（兼容无 `Shell_TrayWnd` 的隔离桌面）。
  - `Resolve-LocalLaunchMode`：`Auto` 在进程处于 Windows Job 且桌面 Shell 可用时选择 `detached`；无可用桌面 Shell 时回退 `direct` 并输出明确警告；不在 Job 中（`InJob=$false`）时保持 `direct`（人工双击零变化）；显式 `Detached` 在无桌面 Shell 时先记录拒绝原因再报错拒绝。
- **受限目标校验与启动后闭环验证**：
  - 启用外部启动（`detached` 或 `-NoBrowser`）时，`install-local.ps1` 向 `install.ps1` 传入 `StartAfterInstall=$false` 完成校验、旧节点正常停机与激活；在继续独占持有 `<InstallDir>\.local-install.lock` 期间调用 `Start-LocalInstalledNode`。
  - `Assert-LocalDetachedLauncherTarget` 强制限制目标必须是规范化 `$InstallDir` 直属非重解析点文件 `AsterhandLauncher.exe`，且参数仅允许 `--quiet` 或 `--quiet --no-browser`。
  - 经 `IShellDispatch2.ShellExecute(..., "open", SW_HIDE)` 委托 `explorer.exe` 启动后，轮询等待目标进程就绪并执行完整核验，检查 `installation.json`、进程路径与创建时间、`JobObjectBasicProcessIdList` 成员关系、loopback `/health` 节点身份、`/api/login` 认证与 `/api/info` 的 `source_sha256`。同 Job 默认拒绝，仅 Auto 识别到[桌面共享作业](../local-install-desktop-job/plan.md)时继续验证。`launcher.log` 增量出现早期失败且 `launch-state.json` 进程未存活时立即中止并透传诊断摘要。

---

## 验收条件

1. 通过 `workers_create` 在 `~/.gemini/antigravity/worktrees/<repo>/<wt>`、`~/.codex/worktrees/<id>/<repo>`、`~/.claude/worktrees/<wt>` 等合法 `.git` worktree 内可正常创建 `read_only` / `workspace_write` Worker，且运行期访问本 worktree 内路径及相对目录 `.` 不再误触发 `HardRedline`。
2. 容器根（如 `~/.gemini/antigravity/worktrees`）、分组父目录（如 `worktrees/<repo>`）、无合法非链接 `.git` 的目录、同级其他 worktree、`..` 穿越以及 `~/.gemini/config`、`~/.codex/sessions`、`~/.claude/projects`、`~/.claude.json`、`~/.ssh` 仍 100% 拒绝。
3. 在受管 Windows Job Object（含单层与嵌套 Job）环境中执行 `install-local.ps1`（默认 `-LaunchMode Auto`）时，构建、停机、激活仍保持原验证门禁，节点改由 `explorer.exe` COM 脱离启动并完成 `/api/info` 源码摘要核对；脚本退出后节点保持存活。
4. 现有 `install-local` 缓存、锁顺序与正式 `install.ps1` 行为在 `-LaunchMode Direct` 与无限制宿主环境下保持不变。

---

## 验证方式与边界

- **Go 单元与安全测试**：
  - `go test -count=1 ./internal/harnesses/... ./internal/workers/...`
  - `go test ./...`
  - `go vet ./...`
- **PowerShell 入口与构建回归**（受控夹具与模拟边界，不触发真实本机覆盖安装）：
  - `pwsh -NoProfile -File ./scripts/test-local-install-entry.ps1 -OutputDirectory .\out\test-local-entry-detached`
  - `pwsh -NoProfile -File ./scripts/test-fast-local-install.ps1 -OutputDirectory .\out\test-fast-local-detached`
- **真机环境边界**：受控测试不执行真实 `ShellExecuteViaExplorer` 拉起实机进程；真实 agent shell 下运行 `scripts/install-local.ps1` 并确认脚本退出后托盘/Web 在线及多 Harness worktree 互评留待本机用户验收确认。
- **当前状态**：已完成实现、全量 Go 测试（`go test ./...`、`go vet ./...`）与本地安装入口回归（`test-local-install-entry.ps1` 12 项、`test-fast-local-install.ps1` 11 组），待本机用户验收。

---

## 文件规模与同步清单

- **文件规模与已知边界**：`install.ps1` 保持 999 物理行零修改；新增 `scripts/local-detached-launch.ps1` 为 651 行，`internal/workers/policy.go` 为 987 行，`internal/workers/store.go` 为 997 行，所有修改与新增文件均不超过 1000 行软约束并保持 LF 换行。若在节点运行期间手动将工作区 junction 重指到其他非敏感目录，进程内存中的旧 ID 列表映射将在重启后刷新（授权校验仍实时解析当前目标并拒绝敏感路径）。
- 同步更新：`docs/executors/requirements.md`、`docs/executors/design.md`、`docs/installation/requirements.md`、`docs/installation/design.md`、`scripts/README.md`、`tests/README.md`、`docs/development/roadmap.md`、`docs/README.md`。
