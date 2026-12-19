# 跨 Worktree 共享本地构建缓存与换行规范

## 目标与范围

将 `install-local` 的开发构建缓存从当前仓库 `out/` 子目录解耦，迁移到独立于 Git 工作树、遵循各操作系统标准用户缓存约定的共享目录，使位于磁盘任意位置的多个 Git worktree 共享锁定 Go 编译器、Go 编译/模块缓存、依赖准备缓存与按内容寻址的多版本应用缓存；同时消除因 CRLF/LF 行尾差异导致的运行时缓存静默分裂。

关联需求：`INST-25`、`INST-30`、`INST-31`、`INST-36`。权威要求见[安装需求](../../../installation/requirements.md)，权威设计见[安装设计](../../../installation/design.md)，既有快速本地安装契约见[快速本地安装计划](../fast-local-install/plan.md)与 [ADR-009](../../../installation/adr/009-fast-local-install.md)。

不在范围内：正式用户安装目录布局（`%LOCALAPPDATA%\Programs\Asterhand`）、节点用户数据目录（`%APPDATA%\Asterhand`）、正式 Release 构建记录（`out/latest-build.json`）及自动删除用户已有 `out/` 目录或历史安装版本。

## 设计要点

### 1. 跨平台共享缓存目录与覆盖顺序

本地构建缓存定位顺序：

1. 显式参数 `-CacheDir <path>`
2. 环境变量 `ASTERHAND_LOCAL_CACHE_DIR`
3. 操作系统默认用户缓存目录（与 `os.UserCacheDir()` 一致）：
   - Windows：`%LOCALAPPDATA%\Asterhand\Cache\local-build`
   - macOS：`~/Library/Caches/Asterhand/local-build`（为后续 macOS 入口预留统一路径约定）
   - Linux：`${XDG_CACHE_HOME:-~/.cache}/asterhand/local-build`（仅当 `XDG_CACHE_HOME` 为绝对路径时生效，为后续 Linux 入口预留统一路径约定）

路径解析通过 PowerShell FileSystem provider 规范化，按平台区分大小写与路径分隔符，显式传入空 `-CacheDir` 或空 `ASTERHAND_LOCAL_CACHE_DIR` 直接拒绝（不回落默认路径）；拒绝非 FileSystem 路径、卷根目录、用户主目录、路径祖先或托管子路径中的任何重解析点；写盘前按物理规范路径核对缓存目录不得等于或包含源码仓库、不得落入源码仓库非排除目录，且不得与 `-InstallDir` 或节点数据目录（含首次安装默认 `%APPDATA%\Asterhand` 及 `installation.json` 记录目录）重叠。

### 2. 目录结构与并发保护

```text
<CacheDir>/
  .run.lock                              # 共享入口互斥锁，跨 worktree 阻止并行踩踏
  toolchains/
    go/<version>/
      toolchain-receipt.json             # 锁定归档摘要及 bin/、pkg/tool/ 关键工具完整性收据
      toolchain/go/bin/go.exe            # 按锁定 Go 版本索引，不可变发布
  go-build/                              # 未设 GOCACHE 时的默认共享编译缓存
  go-modules/                            # 未设 GOMODCACHE 时的默认共享模块缓存
  prepared/                              # 受管依赖准备缓存（自动命中仅限本目录并核对 node/lock 摘要；显式 -PreparedPath 不写回）
  applications/
    <source-sha256>-<runtime-key>/       # 按内容哈希寻址的多条目应用产物缓存
  applications-index.json                # 单调序号 + UTC 时间 + 键三级确定性 LRU（保留最近 5 份）
  runs/<timestamp>-<guid>/               # 当次 install.log、timings.json 与 Full 临时包目录
```

- 入口互斥锁 `.run.lock` 位于共享 `<CacheDir>` 根目录：两个 worktree 不小心并行触发 `install-local` 时，后启动者在入口即被拒绝并提示等待，不损坏缓存或已安装节点。
- 若调用方手动传入不同的 `-CacheDir` 指向同一 `-InstallDir`，`install-local` 在 `InitializeLocalCache` 核验安装归属并确认目录有效后，无条件持有 `<InstallDir>\.local-install.lock` 串行化激活、启动与 `/api/info` 源码核对，且不改变 `install.ps1` 在启动前释放 `.activation.lock` 与 `service.lock` 的既有契约。
- 应用缓存按 `<source-sha256>-<runtime-key>` 强校验键格式并独立存放，默认保留最近 5 份。淘汰时严格从待淘汰键推导 `applications/<key>` 直属目录，绝不信任索引内任意路径；索引单条损坏与孤儿直属目录纳管均逐条容错，Windows 递归清理通过无跟随句柄（`FILE_FLAG_OPEN_REPARSE_POINT` + `FileDispositionInfo`）抵御遍历期间的并发 junction 替换；删除失败保留条目待下次重试。兼容旧单条 `application.json` 只读查询，不参与删除。

### 3. 旧仓库 `out/` 的安全按需导入（Legacy 迁移）

仅当本次运行使用**默认共享缓存目录**（未显式传入 `-CacheDir` 且未设置 `ASTERHAND_LOCAL_CACHE_DIR`）且目标缓存路径**尚不存在**时，才按以下候选顺序探测旧仓库缓存：当前仓库根目录，以及仅在可由 Git 元数据确认（`core.worktree` 或 `git worktree list --porcelain` 首条且 canonical common dir 与当前仓库一致）时的主工作树根目录；不纳入其他兄弟 worktree。当 Git 使用 `--separate-git-dir` 且未配置 `core.worktree` 导致无法定位主工作树时，仅探测当前工作树。

- **Go 编译器**：仅当 `<CacheDir>\toolchains\go\<version>` 尚不存在时，在受信任的旧 `<root>\out\local-install\` 内查找 `go.zip`（`go.json` 仅作可选提示，损坏时不阻断 `go-*/go.zip` 枚举），单流复制至私有 staging 同时按依赖清单 `windows_amd64_sha256` 校验归档完整性（消除双开 TOCTOU），通过后再安全解压、写入覆盖 `bin/` 与 `pkg/tool/` 的 `toolchain-receipt.json` 并原子发布，**绝不执行未经摘要验信的外部 `go.exe`**。若目标版本目录已存在但收据或子工具损坏，跳过 Legacy 导入并直接走官方 URL 校验下载重建。版本探测统一设置 `GOTOOLCHAIN=local` 并捕获启动异常。
- **Go 模块与编译缓存**：当用户未显式设置 `GOMODCACHE` / `GOCACHE` 且新缓存对应目录尚不存在（已有空目录不覆盖）时，先预检确认旧 `out/local-install` 与非空待导入缓存目录均存在且无重解析点（预检发现源目录缺失或为空时不创建锁文件），再以 `OpenOrCreate` 独占打开旧 `.run.lock` 阻止旧入口并发写入；持锁后复核源目录（复核失败时跳过导入，已创建的锁文件可能保留），随后复制到临时目录并经重试原子重命名导入；`scripts/release.ps1` 默认使用独立 `out/release-cache/` 目录避免与旧 `out/cache/` 竞争；全部探测与复制纳入失败容错，不阻断安装。
- **不移动、不删除、不改写旧 `out/` 缓存内容**：`out/` 可能包含测试数据、发布记录（`out/latest-build.json`）或节点数据目录，因此绝不搬移、删除或改写原有缓存与归档内容（仅在通过上述非空预检后按 `OpenOrCreate` 持有旧 `out/local-install/.run.lock`）；导入后明确输出提示，告知旧 `out/local-install` 与 `out/cache` 可按需手动清理。
- **运行时无需迁移**：`local-runtimes/` 原本即位于安装目录内并跨 worktree 共享。

### 4. 运行时键输入文件 LF 行尾强守卫（方案 A）

- 将仓库内 `.gitattributes` 声明为 `eol=lf` 但工作区残留 CRLF 的文件恢复为纯 LF。
- 在 `Get-LocalRuntimeKey` 计算前，对参与 runtime key 的 6 个文件单次读取原始字节同时完成 CR/CRLF 检查与 SHA-256 计算（避免双读 TOCTOU）。发现 CR 或 CRLF 时立即报错并提示在编辑器中保留改动转为 LF（或在未改动时重新检出），禁止静默算出不同 runtime key 并重复准备依赖。

## 验收条件与验证方式

- 应用缓存发布（INST-31、INST-36）：在 `test-fast-local-install.ps1` 中打开临时目录内的文件，验证重试期间释放句柄后可完成改名，持续占用时保留原始错误且不生成目标目录。
- 默认共享缓存定位与边界：未传 `-CacheDir` 且未设 `ASTERHAND_LOCAL_CACHE_DIR` 时解析到 OS 默认路径；`-CacheDir` 优先于环境变量；拒绝根目录、用户主目录、祖先/托管子路径重解析点及与源码/`InstallDir`/`DataDir` 重叠。
- 多 worktree 共享复用：两个独立源码目录指向同一共享缓存与安装目录，先后构建不同源码状态后各自独立生成应用缓存，切回前者直接命中应用缓存（零重新编译）；LRU 淘汰按受管键推导路径、抵抗恶意索引篡改、支持句柄占用重试与孤儿纳管。
- 并行保护：共享缓存 `.run.lock` 阻止同缓存并发；`<InstallDir>\.local-install.lock` 阻止跨不同 `-CacheDir` 指向同一 `-InstallDir` 的激活与源码核对竞争。
- Legacy 按需导入与隔离：默认缓存端到端验证实际导入且不删旧目录，`-CacheDir` 与 `ASTERHAND_LOCAL_CACHE_DIR` 各自跳过导入；旧 `go.zip` 仅在 SHA-256 匹配清单后解压建信；已有空目录或持旧 `.run.lock` 时跳过；`--separate-git-dir` worktree 可发现主工作树；显式 `-PreparedPath` 不写回共享 `prepared.json`。
- CRLF/CR 守卫：任一 runtime key 输入文件包含 CRLF 或孤立 CR 时立即拒绝；规范为 LF 后跨工作树得到完全一致的 runtime key。
- 工程验证入口与边界：
  - `pwsh.exe -NoProfile -File ./scripts/test-fast-local-install.ps1 -OutputDirectory <new-dir>`（真实路径/重解析点/压缩归档/LRU/Git `--separate-git-dir` worktree/CRLF 守卫；运行时准备与部分 Go 版本输出为受控替身）
  - `pwsh.exe -NoProfile -File ./scripts/test-local-install-entry.ps1 -OutputDirectory <new-dir>`（端到端入口参数、跨 worktree 共享、默认/覆盖迁移开关、全局与跨缓存锁；构建器与安装器为受控夹具，含真实 `test-installer-bootstrap.ps1`）
  - 真实完整构建、跨卷实机覆盖安装与 macOS/Linux 原生运行按[快速本地安装验证](../fast-local-install/validation.md)与实机验收独立执行，不以受控桩回归替代。

## 规模与同步清单

本次功能分布在 `scripts/local-build-cache.ps1`（兼容入口与应用 LRU 缓存）、`scripts/local-cache-fs.ps1`（Win32 无跟随删除、规范路径、带重试目录改名与缓存目录解析）、`scripts/local-go-toolchain-cache.ps1`（Go 工具链校验与旧 `out/` 导入）、`scripts/local-runtime-cache.ps1`、`scripts/install-local.ps1` 及相关回归测试，各脚本文件总行数均远低于 800 行阈值；`Initialize-LocalCacheNative` 集中内嵌 Windows P/Invoke 定义（保持单一内嵌类型以便编译与复用），其余 PowerShell 函数均保持精简。同步更新 `docs/installation/requirements.md`、`docs/installation/design.md`、`docs/installation/quickstart.md`、`scripts/README.md`、`tests/README.md`、`docs/development/roadmap.md` 与 `docs/README.md`。
