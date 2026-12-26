# Wave 5B 纯 Go 本地构建/脱离启动工具链化、薄层引导器与脚本治理重构计划

## 1. 背景与范围

延续 [Wave 5A 前端状态切片、异步原语、DOM 复用与零构建静态类型检查重构](../architecture-refactoring-wave5a/plan.md) 与 [Wave 3 平台原语沉淀](../architecture-refactoring-wave3/plan.md)，本轮重构聚焦工程构建与本地安装脚本层，分两步彻底消除 `scripts/local-*.ps1` 中约 750 行内联 C# `Add-Type` 与大段重复 PowerShell 逻辑，同时收口版本读取、AST 参数绑定与测试脚本公共原语：

- **Step 1（纯 Go 开发者工具二进制 + 版本/AST/测试公共原语收敛）**：
  - 新增纯 Go 内部实现包 [internal/devtool](../../../../internal/devtool/fs.go) 与开发者 CLI 入口 [cmd/asterhand-dev](../../../../cmd/asterhand-dev/main.go)（`CGO_ENABLED=0`，复用 Wave 3 零内部依赖纯叶子包 [internal/platform/winfs](../../../../internal/platform/winfs/handle_windows.go) 与 [internal/platform/wincom](../../../../internal/platform/wincom/wincom_windows.go)），完整承载共享构建缓存路径解析与隔离校验、无跟随句柄递归清理与目录树复制、Windows 共享占用重试改名、原子 JSON 写盘、文件摘要验证、Schema-2 应用缓存多条目 LRU 与旧 `application.json` 回退、Git worktree 主仓溯源、Go 工具链收据校验与单流 SHA-256 旧归档安全导入、Windows Job Object 检测、Explorer Shell COM 脱离启动、启动模式矩阵、启动器目标守卫及 `/health` + `/api/login` + `/api/info` 源码摘要核验；提供覆盖全子命令与 Windows 边界（junction 重解析点、遍历中途替换、`ReadOnly` 保留、句柄占用重试、真实本地 HTTP 节点端到端验证）的 Go 单元测试与非 Windows 跨平台桩（`fs_other.go`、`launch_other.go`）；
  - 在 [scripts/dependency-tools.ps1](../../../../scripts/dependency-tools.ps1) 收口单一应用版本读取函数 `Get-ApplicationVersion`（全仓 `scripts/` 与 `tests/` 下 `const Version =` 正则由多处重复收敛为唯一定义）与 PowerShell AST 参数默认值绑定函数 `Set-ScriptParameterDefault`（替代 `scripts/build.ps1` 脆弱正则替换）；
  - 新增兼容 PowerShell 5.1 / 7 的共享测试辅助库 [scripts/test-helpers.ps1](../../../../scripts/test-helpers.ps1)（`Assert`、`Expect-Failure`、`Resolve-TestPath`、`Initialize-TestOutputDirectory`、`New-TestTempDirectory`、`Write-TestReport`、`Read-ScriptAst`、`Get-ScriptFunctionAst`、`Get-ScriptFunctionsBlock`），统一接入安装、构建、依赖、发布与桌面回归测试脚本。
- **Step 2（薄层 Go 引导器、无 `Add-Type` 包装层、架构守卫与黑盒回归收敛）**：
  - 新增薄层纯 PowerShell Go 引导器 [scripts/local-dev-tool.ps1](../../../../scripts/local-dev-tool.ps1)（含 Go 工具链收据校验与离线旧归档导入模块 [scripts/local-dev-tool-go.ps1](../../../../scripts/local-dev-tool-go.ps1)，导出 `Resolve-AsterhandDevTool` / `Invoke-AsterhandDevTool`），按 `$env:ASTERHAND_DEV_TOOL` 快路径 → 源码输入 `v2` 哈希命中并通过 PE `MZ` 头校验的 `<cacheRoot>/tools/asterhand-dev-v2-<hash16>.exe` → 定位可用 Go（显式 `-Go` / PATH `go` / 经 schema-2 `toolchain-receipt.json` 与关键文件校验的共享缓存工具链）→ 默认缓存下且 `toolchains/go/<ver>` 尚不存在时先离线校验导入旧 `out/local-install/go-*/go.zip` 与持锁只读复制 `out/cache/go-modules`（若目标目录已存在但损坏则跳过旧归档直接走官方校验修复；未预先存在 `<workspace>/go-build` 时首次冷启动亦使用临时 `GOCACHE`，避免在 `Import-LegacyGoCache` 之前提前创建空 `go-build` 阻断旧构建缓存迁移），缺失时再经 `scripts/prepare-local-go.ps1` 冷启动下载并锁定原生 `GOOS`/`GOARCH`/`CGO_ENABLED=0`/`GOAMD64=v1`/`GOTOOLCHAIN=local`/`GOWORK=off`/`GOFLAGS=''` 编译与原子发布；`install-local.ps1` 严格保证在完成纯 PowerShell 物理路径规范化（`ResolveLinkTarget($true)`，覆盖 `C:\Users\All Users`、自定义目录 junction 及 UTF-8 BOM `installation.json`）分离预校验并取得 `.run.lock` + `Start-Transcript` 之前绝不向外部 `$env:GOCACHE`/`$env:GOMODCACHE`、目标/默认缓存或旧 `out/cache` 落盘（`-NoPublish` 无条件使用隔离临时 `GOCACHE`/`GOMODCACHE`，仅将外部 `GOMODCACHE` 视作持锁只读拷贝源，并在编译前始终拒绝 `go-build`/`go-modules` 重解析点）；冷启动失败时 `finally` 使用纯 PowerShell 原子写盘 `Write-BootstrapAtomicJson` 记录 `timings.json`，避免二次引导或掩盖原始异常；
  - 将 [scripts/local-cache-fs.ps1](../../../../scripts/local-cache-fs.ps1)、[scripts/local-build-cache.ps1](../../../../scripts/local-build-cache.ps1)、[scripts/local-go-toolchain-cache.ps1](../../../../scripts/local-go-toolchain-cache.ps1) 与 [scripts/local-detached-launch.ps1](../../../../scripts/local-detached-launch.ps1) 全面改写为委托至 `cmd/asterhand-dev` 的薄包装（其中 `launch probe-job --target-pid $PID` 与 `launch start --caller-pid $PID` 直接探测调用方 PowerShell 进程 Job 归属，规避 `0x3000` `SILENT_BREAKAWAY_OK` 跨进程漏检并在调用方位于 Job 而脱离检查子进程不在该 Job 时保守上报 `query_unavailable` + warning；长耗时目录复制与旧缓存导入保持 5 秒心跳），**彻底清零 `scripts/local-*.ps1` 中全部内联 C# 与 `Add-Type` 声明**（`git grep -n "Add-Type" scripts/local-*.ps1` 归零），同时 100% 保持既有导出函数签名、返回属性名与 [scripts/install-local.ps1](../../../../scripts/install-local.ps1) 全量 CLI 参数、`.run.lock`、`.local-install.lock`、`timings.json`、`install.log` 契约兼容；
  - 更新 [scripts/test-local-install-entry.ps1](../../../../scripts/test-local-install-entry.ps1)（拆出引导器回归矩阵 [scripts/test-local-dev-tool-matrix.ps1](../../../../scripts/test-local-dev-tool-matrix.ps1)）、[scripts/test-fast-local-install.ps1](../../../../scripts/test-fast-local-install.ps1)、[scripts/test-local-candidate.ps1](../../../../scripts/test-local-candidate.ps1) 与 [scripts/test-local-source-rebuild.ps1](../../../../scripts/test-local-source-rebuild.ps1) 接入 `scripts/test-helpers.ps1` 并切换为黑盒契约验证（消除原 C# 类白盒调用与进程内 mock，覆盖缓存隔离/锁序、`ASTERHAND_LOCAL_CACHE_DIR`、UTF-8 BOM `installation.json`、物理 junction/`C:\Users\All Users` 规范化、`-NoPublish` 零落盘与旧 `out/.run.lock` 避让、`go-build`/`go-modules` junction 拒绝、损坏缓存 Go 工具链跳过旧归档并经 `prepare-local-go.ps1` 修复、冷启动失败不二次引导与原始异常保留、无网 `GOPROXY=off` 离线旧归档冷启动及外部 `GOOS=linux` + PE `MZ` 校验）；
  - 在 [internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go) 将 `internal/devtool` 与 `cmd/asterhand-dev` 精确锁定至与 `scripts/local-dev-tool.ps1` 哈希输入完全一致的内部包白名单（`internal/buildinfo`、`internal/platform/winfs`、`internal/platform/wincom` 与 `internal/devtool`）及 `non-ui-packages-no-ui-or-web-stack` 禁止规则，并将 `internal/devtool` 纳入 [internal/i18n/guard-rules.json](../../../../internal/i18n/guard-rules.json) 的 `go_checked_dirs`。

涉及领域与权威文档：
- **安装与环境（`docs/installation`）**：[安装与环境需求](../../../installation/requirements.md)、[安装与环境设计](../../../installation/design.md)、[构建脚本指南](../../../../scripts/README.md)
- **开发治理（`docs/development`）**：[开发治理需求](../../requirements.md)、[开发治理设计](../../design.md)、[路线图](../../roadmap.md)、[文档导航](../../../README.md)、[代码风格](../../code-style.md)、[800 行职责评估决策](../../adr/003-file-size-review.md)

## 2. 需求与契约边界

- 关联既有需求 ID（本轮为纯工程实现迁移与工具链收口，保持全部产品与安装契约 100% 行为等价）：
  - [安装与环境需求](../../../installation/requirements.md)：`INST-25`（本地 Fast/Full 安装与数据保留）、`INST-30`（完整输入指纹与运行时 generation 隔离）、`INST-31`（阶段耗时与改名重试）、`INST-36`（跨 worktree 共享构建缓存、LRU、旧 `out/` 安全导入与 LF 守卫）、`INST-37`（Windows Job Object 检测与 Explorer Shell COM 脱离启动）；
  - [开发治理需求](../../requirements.md)：`DEV-02`（代码/测试/文档同一交付单元）、`DEV-04`（800 行提醒与 1000/100 行软约束）、`DEV-10`（长期文档链接全部进入版本控制且零死链）、`DEV-11`（明确验证方法与环境边界）、`DEV-12`（Go 包纳入 i18n 静态守卫）。
- 硬约束与不变量：
  - `scripts/local-*.ps1` 禁止出现任何 `Add-Type`（零内联 C#、零运行时 `csc` 编译开销）；
  - `install.ps1` 保持单文件自包含与既有远程引导契约，不受 `cmd/asterhand-dev` 影响；`cmd/asterhand-dev` 仅作为开发与本地安装构建工具，不进入正式 Release 平台包；
  - 冷启动无循环依赖：在未安装任何 Go 且未预置 `ASTERHAND_DEV_TOOL` 的干净 Windows 开发机上，引导器无需依赖 `asterhand-dev` 即可通过纯 PowerShell 下载校验锁定 Go 工具链并完成自举编译。

## 3. 设计要点与核心决策

### 3.1 薄层 Go 引导器（`scripts/local-dev-tool.ps1` + `scripts/local-dev-tool-go.ps1`）避免冷启动鸡生蛋
- **隔离校验与 `.run.lock` 优先次序**：`install-local.ps1` 先用纯 PowerShell 解析有效缓存目录（`-CacheDir` > `$env:ASTERHAND_LOCAL_CACHE_DIR` > OS 默认路径）并通过原生 `ResolveLinkTarget($true)` 规范化物理路径预校验分离（拦截 `C:\Users\All Users`、自定义数据目录 junction 与 PowerShell 5.1 UTF-8 BOM `installation.json`）；若 `asterhand-dev` 尚未缓存但本机有可用 Go，先以 `-NoPublish` 模式在隔离临时目录（含独立临时 `GOCACHE`/`GOMODCACHE`，只读复制模块且绝不写入目标缓存或旧 `out/cache`）编译并用其完成 `Resolve-LocalBuildCacheDir` 与 `Assert-LocalBuildCacheSeparate`，待创建工作目录、持有 `.run.lock` 与开启 `Start-Transcript` 后才原子发布至 `<workspace>/tools/asterhand-dev-v2-<hash16>.exe`；若本机完全无可用 Go（真实冷启动），则在持有 `.run.lock`、开启 `Start-Transcript` 并进入 `Measure-LocalStage` 后再执行离线旧归档导入或 `prepare-local-go.ps1` 下载与编译，且失败时在 `finally` 直接以纯 PowerShell `Write-BootstrapAtomicJson` 写盘 `timings.json`，确保 `install.log`、`timings.json` 完整可观测、原始异常不被掩盖且非法/重叠路径绝不提前落盘；每次编译前均先对 `<workspace>/go-build` 与 `<workspace>/go-modules` 执行重解析点拒绝校验。
- **内容寻址二进制缓存、原生环境锁定与 PE `MZ` 校验**：对 `cmd/asterhand-dev`、`internal/devtool`、`internal/buildinfo`、`internal/platform/winfs`、`internal/platform/wincom` 的非测试 `.go` 文件及 `go.mod`、`go.sum` 计算带 `schema:v2` 与 `target:<os>/<arch>` 前缀的确定性 SHA-256（取前 16 位），缓存在 `<cacheRoot>/tools/asterhand-dev-v2-<hash16>.exe`；编译期间强制锁定原生 `GOOS`、`GOARCH`、`CGO_ENABLED=0`、`GOAMD64=v1`、`GOTOOLCHAIN=local`、`GOWORK=off`、`GOFLAGS=''` 并在 `finally` 完整恢复，复用或发布前均校验 Windows PE `MZ` 魔数（`0x4D 0x5A`），防止被外部交叉编译环境变量或损坏文件污染。
- **无循环冷启动 Go 定位顺序**：
  1. 显式 `-Go`（非 `.ps1` 替身脚本，满足 `go.mod` 最低版本或按需匹配锁定版本）；
  2. `PATH` 上的系统 `go`（验证版本满足 `go.mod` 最低版本）；
  3. 共享缓存中已存在的 `<cacheRoot>/toolchains/go/<pinnedVer>`：复用前在纯 PowerShell 中完整核验 schema-2 `toolchain-receipt.json`（版本、归档 SHA-256、精确文件集合及逐文件长度/SHA-256，包含 `bin/go.exe`、`bin/gofmt.exe` 与 `pkg/tool/windows_amd64/{compile,link,asm}.exe`），任一缺失或损坏立即拒绝并进入修复；
  4. 仅当使用默认缓存（`is_default = true`，绝不作用于显式 `-CacheDir` 或 `ASTERHAND_LOCAL_CACHE_DIR`）且目标目录 `toolchains/go/<pinnedVer>` 尚不存在时，先扫描当前仓库与主 Git worktree 的旧 `out/local-install/go-*/go.zip`（单流校验固定 SHA-256 后经 PS7 原生 `[IO.Compression.ZipFile]` 安全解压并写回 schema-2 收据），同时在检测旧 `out/.run.lock` / `out/local-install/.run.lock` / `out/cache/.run.lock` 未被占用且无重解析点后只读复制 `out/cache/go-modules` 所需的 `golang.org/x/sys` 缓存至临时目录以支持 `GOPROXY=off` 完全离线自举（绝不修改旧 `out/cache`）；若 `toolchains/go/<pinnedVer>` 已存在但校验损坏，跳过旧归档直接进入步骤 5 修复；
  5. 以上均缺失时调用不依赖任何 `local-*.ps1` 的 [scripts/prepare-local-go.ps1](../../../../scripts/prepare-local-go.ps1) 下载校验锁定 Go 工具链并写入 schema-2 收据。
- **结构化进程调用与进度心跳**：`Invoke-AsterhandDevTool` 使用 `.NET ProcessStartInfo.ArgumentList`（带 `[AllowEmptyString()]`）和异步 stdout/stderr 读取防止管道死锁，stdin 以 UTF-8 无 BOM 字节写入，支持 `-ProgressLabel` 在 `Copy-LocalCacheTree`、`Import-LegacyGoCache` 与 `go build` 期间每 5 秒输出 `[running] ... elapsed` 心跳且保持 stdout 为纯 JSON，非零退出码将 stderr 抛出为清晰 PowerShell 异常，成功时解析 JSON 输出（支持 `-AsHashtable` 维持 `Read-LocalApplicationIndex` 的 `[hashtable]` 契约）。

### 3.2 `cmd/asterhand-dev` 与 `internal/devtool` 架构边界
- `internal/devtool` 按四大职责拆分：`fs.go` / `fs_windows.go` / `fs_other.go`（路径解析、Windows 大小写无关的 `out`/`OUT` 排除目录判断、UTF-8 BOM 兼容的 `installation.json` 读取、重解析点校验、无跟随句柄删除、属性保留复制、占用重试改名、原子 JSON 写盘与摘要校验）、`appcache.go`（Schema-1 应用收据、Schema-2 `json.RawMessage` 逐条容错索引/孤儿纳管/序号压缩/LRU 淘汰与旧 `application.json` 回退）、`gocache.go`（Git 主仓 worktree 溯源、Go 版本/收据校验、单流 SHA-256 校验安全解压与旧缓存持锁导入）以及 `launch.go` / `launch_windows.go` / `launch_other.go`（支持 `--target-pid` / `--caller-pid` 直接探测调用方 PowerShell 进程 Job 归属以应对 `0x3000` `SILENT_BREAKAWAY_OK` 并在脱离检查子进程不在调用方 Job 内时返回 `query_unavailable` + warning、Explorer COM `IShellDispatch2::ShellExecute`、启动模式决策、启动器目标校验与本地节点 `/health` + `/api/login` + `/api/info` 核验）。
- `cmd/asterhand-dev` 提供 `cache`（19 个子命令，含 `app-index`）、`launch`（5 个子命令，其中 `probe-job` 支持 `--target-pid` 与 `--pid`）与 `version` 三个顶层命令组，全部以 UTF-8 JSON 输出至 stdout、错误输出至 stderr。
- 依赖边界永久锁定于 [internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go)：
  - `internal/devtool` 直接与传递内部依赖精确锁定为 `internal/buildinfo`、`internal/platform/winfs`、`internal/platform/wincom`；
  - `cmd/asterhand-dev` 直接与传递内部依赖精确锁定为 `internal/buildinfo`、`internal/devtool`、`internal/platform/winfs`、`internal/platform/wincom`（与引导器哈希源码目录严格一致）；
  - 二者同时纳入 `non-ui-packages-no-ui-or-web-stack`，禁止触碰任何 UI/Web/WebView2 或业务域包；
  - `internal/devtool` 纳入 [internal/i18n/guard-rules.json](../../../../internal/i18n/guard-rules.json) 的 `go_checked_dirs`，与 `internal/devnodes` 保持一致（`cmd/asterhand-dev` 作为纯英文工程 CLI 工具，与 `cmd/asterhand-cli` / `cmd/asterhand-mcp` 保持相同豁免边界）。

### 3.3 脚本公共原语与黑盒测试迁移
- **版本单一源与 AST 绑定**：[scripts/dependency-tools.ps1](../../../../scripts/dependency-tools.ps1) 的 `Get-ApplicationVersion` 统一从 [internal/buildinfo/buildinfo.go](../../../../internal/buildinfo/buildinfo.go) 提取版本；`Set-ScriptParameterDefault` 使用 PowerShell 语言解析器 AST 定位唯一参数节点并重写单引号字面量，写回前再次经 AST 解析校验零语法错误，彻底替代正则文本替换。
- **共享测试辅助库**：[scripts/test-helpers.ps1](../../../../scripts/test-helpers.ps1) 保持 PowerShell 5.1 与 7 双兼容、严格模式安全，统一被安装、构建、发布、依赖、防火墙与本地安装回归脚本引用。
- **黑盒测试契约**：
  - `scripts/local-detached-launch.ps1` 的 `Get-LocalProcessJobInfo` 使用 `[Alias('Pid')][int]$ProcessId = 0`（避免触碰 PowerShell 只读自动变量 `$PID`）并新增 `Test-LocalProcessInCurrentJob`，供 `test-local-install-entry.ps1` 黑盒验证 `PID 0` 行为；
  - `scripts/test-fast-local-install.ps1` 移除进程内 `Start-Sleep`、`[Action[string]]` 与 `Test-LocalGoVersion` mock，改以真实句柄占用失败/释放恢复、真实子目录 junction 拒绝及编译最小真实 `go.exe` 替身验证 `Import-LegacyLocalGo` / `Test-LocalGoToolchain`，确定性 100/200/400/800ms 重试序列与遍历中途 junction 替换钩子由 `internal/devtool/fs_windows_test.go` 在进程内精确覆盖。

## 4. 文件与函数规模评估

按[代码风格规范](../../code-style.md)与[800 行职责评估决策](../../adr/003-file-size-review.md)对 Wave 5B 全量新增与修改的 53 个非文档文件执行物理行数与 AST 函数规模审计：

### 4.1 `scripts/local-*.ps1` 瘦身前后对比

| 脚本文件 | 重构前行数 | 重构后行数 | 净变化 | 内联 C# / `Add-Type` |
|---|---:|---:|---:|---|
| [scripts/local-cache-fs.ps1](../../../../scripts/local-cache-fs.ps1) | 443 | 137 | -306 | 0（原 164 行 `LocalCacheNative` 已移除） |
| [scripts/local-build-cache.ps1](../../../../scripts/local-build-cache.ps1) | 208 | 64 | -144 | 0 |
| [scripts/local-go-toolchain-cache.ps1](../../../../scripts/local-go-toolchain-cache.ps1) | 291 | 80 | -211 | 0（原 ZIP `Add-Type` 已移除） |
| [scripts/local-detached-launch.ps1](../../../../scripts/local-detached-launch.ps1) | 651 | 90 | -561 | 0（原 ~355 行 `LocalDetachedLaunchNative` 已移除） |
| **原有 4 个脚本合计** | **1,593** | **371** | **-1,222 (-76.7%)** | **0 处匹配** |
| 新增 [scripts/local-dev-tool.ps1](../../../../scripts/local-dev-tool.ps1) | — | 526 | +526 | 0（薄层引导器入口/物理路径校验/编译/调用） |
| 新增 [scripts/local-dev-tool-go.ps1](../../../../scripts/local-dev-tool-go.ps1) | — | 501 | +501 | 0（Go 收据校验/离线旧归档与只读模块缓存引导） |

### 4.2 全量文件与函数软阈值审计
- **文件规模**：Wave 5B 涉及的全部 53 个非文档文件均**严格低于 800 物理行提醒值**，最大文件为 [internal/devtool/gocache.go](../../../../internal/devtool/gocache.go)（756 行）、[internal/devtool/fs.go](../../../../internal/devtool/fs.go)（708 行）、[internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go)（672 行）与 [internal/devtool/launch.go](../../../../internal/devtool/launch.go)（642 行）；
- **函数规模**：全部新增与修改的 Go 生产函数均 `<= 100` 行；全部新增与修改的 PowerShell 函数均 `<= 100` 行（最大 86 行）；无任何超限例外需要记录。

## 5. 验收条件与可复现验证命令

验收条件：
1. `git grep -n "Add-Type" scripts/local-*.ps1` 返回 **0 匹配**；`git grep -n 'const Version =' scripts/ tests/` 仅返回唯一 1 处匹配（[scripts/dependency-tools.ps1](../../../../scripts/dependency-tools.ps1)）。
2. 全仓 `scripts/*.ps1` 与 `tests/recording/ui-build.ps1` PowerShell AST 语法解析 **0 错误**。
3. `go vet ./...`、`go test -count=1 ./internal/devtool/... ./cmd/asterhand-dev/... ./internal/devnodes/... ./internal/archcheck/... ./internal/i18n/... ./internal/buildinfo/...` 以及 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...` 全部通过。
4. 本地安装与安装器 PowerShell 回归套件（`test-local-install-entry.ps1`、`test-fast-local-install.ps1`、`test-installer-bootstrap.ps1`、`test-dependency-tools.ps1`、`test-release.ps1`、`test-installer-release-selection.ps1`、`test-installer-webview2.ps1`、`test-icon-resources.ps1`、`test-installer-desktop.ps1`、`test-installer-system-dependencies.ps1`，以及前置就绪时的 `test-local-candidate.ps1` + `test-local-source-rebuild.ps1`）全部通过。
5. `npm run typecheck`、`scripts/check-i18n.ps1`、`node scripts/verify-frontend-assets.mjs` 与动态全量 `tests/*.test.mjs` 全部通过。
6. 全仓 Markdown 相对链接检查 **0 死链、0 未入库目标**；`gofmt -l` 与 `git diff --cached --check` 零问题。

可复现验证命令（均在仓库根目录执行，示例临时输出目录使用占位路径并在验证后清理）：
- 静态约束与 PowerShell AST 检查：
  ```powershell
  git grep -n "Add-Type" scripts/local-*.ps1
  git grep -n 'const Version =' scripts/ tests/
  @(Get-ChildItem scripts -Filter '*.ps1' -File) + @(Get-Item tests/recording/ui-build.ps1) | ForEach-Object {
      $t=$null; $e=$null; $null = [System.Management.Automation.Language.Parser]::ParseFile($_.FullName, [ref]$t, [ref]$e)
      if ($e.Count -gt 0) { throw "$($_.FullName): $($e[0].Message)" }
  }
  ```
- Go 静态检查、工具链/架构守卫单测与 Linux 交叉编译：
  ```powershell
  go vet ./...
  go test -count=1 -p=4 ./internal/devtool/... ./cmd/asterhand-dev/... ./internal/devnodes/... ./internal/archcheck/... ./internal/i18n/... ./internal/buildinfo/...
  $env:GOOS='linux'; $env:GOARCH='amd64'; $env:CGO_ENABLED='0'; go build ./...
  ```
- PowerShell 回归套件（所有 `<temp-dir>` 由执行者指定隔离新目录，测后清理）：
  ```powershell
  pwsh -NoProfile -File ./scripts/test-local-install-entry.ps1 -OutputDirectory <temp-dir>/local-entry
  pwsh -NoProfile -File ./scripts/test-fast-local-install.ps1 -OutputDirectory <temp-dir>/fast-local
  pwsh -NoProfile -File ./scripts/test-dependency-tools.ps1 -OutputDirectory <temp-dir>/dep-tools
  pwsh -NoProfile -File ./scripts/test-release.ps1 -OutputDirectory <temp-dir>/release
  powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./scripts/test-installer-bootstrap.ps1 -OutputDirectory <temp-dir>/bootstrap
  powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./scripts/test-installer-release-selection.ps1 -OutputDirectory <temp-dir>/release-sel
  powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./scripts/test-installer-webview2.ps1 -OutputDirectory <temp-dir>/webview2
  powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./scripts/test-icon-resources.ps1 -Go go -OutputDirectory <temp-dir>/icons
  ```
- 前端类型检查、i18n 四层守卫、资源完整性与全量 Node 契约测试：
  ```powershell
  npm run typecheck
  pwsh -NoProfile -File ./scripts/check-i18n.ps1
  node ./scripts/verify-frontend-assets.mjs
  $tests = @(Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File | Sort-Object Name | ForEach-Object { $_.FullName })
  node --test @tests
  ```

验证边界：
- 工程验证覆盖纯 Go `internal/devtool` / `cmd/asterhand-dev` 单测与 CLI 集成、跨平台 Linux 编译、`internal/archcheck` 依赖边界、PowerShell 5.1/7 安装/发布/依赖/缓存/脱离启动边界回归、薄层引导器缓存复用以及可选的隔离候选与源重建回归；
- 真实冷启动（完全未安装 Go 且首次联网下载锁定 Go 工具链）以及交互 Windows 桌面下经 Explorer Shell COM 脱离启动真实正式节点的端到端人工验收，需在对应目标桌面环境独立确认。
