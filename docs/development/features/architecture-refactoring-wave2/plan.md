# Wave 2 核心依赖反转解耦与泛型收口重构计划

## 1. 背景与范围

延续 [Wave 1 架构塑形与安全网重构](../architecture-refactoring-wave1/plan.md)，本轮聚焦 Go 后端依赖图的深层解耦，按两个并行工作包（2A、2B）与最终集成收紧阶段，消除 `desktop` ↔ `quickinput`、`platform` → 上层业务、`automation` → `quickinput`/UI 以及薄转发入口/后端领域包 → 顶层 `internal/automation` 的传递耦合，并以泛型 `Optional[T]` 收口可选输入字段解码，同时全面启用 [internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go) 的生产依赖守卫规则。

涉及领域与权威文档：
- **自动化、CLI 与 MCP（`docs/automation`）**：[自动化设计](../../../automation/design.md)
- **安装与环境（`docs/installation`）**：[安装与环境设计](../../../installation/design.md)
- **开发治理（`docs/development`）**：[开发治理设计](../../design.md)
- **测试与验收（`docs/testing`）**：[测试需求](../../../testing/requirements.md)

工作包范围：
- **2A 桌面 / 平台基础包解耦与依赖反转清理**：
  - 抽离平台无关热键原语包 [internal/hotkey/binding.go](../../../../internal/hotkey/binding.go)（`Binding`、`Registrar`、`RegistrationError`、`DefaultBinding` 及归一化/Win32 键码映射），[internal/quickinput/binding.go](../../../../internal/quickinput/binding.go) 改为透明类型别名；
  - 抽离无状态 OS Shell 打开与本地原生诊断框包 [internal/platform/shellopen/open_windows.go](../../../../internal/platform/shellopen/open_windows.go) / [open_other.go](../../../../internal/platform/shellopen/open_other.go)（`Open`、`Error`），替代此前 `cmd/asterhand-launcher`、`cmd/asterhand`、`internal/launch` 与 `internal/app` 对 `internal/desktop` 的直接依赖；
  - 在 [internal/desktop/desktop.go](../../../../internal/desktop/desktop.go) 引入窄接口 `InputHost` 与快照值类型 `InputStatus`，由装配层 [cmd/asterhand/node.go](../../../../cmd/asterhand/node.go) 的 `desktopInputAdapter` 桥接 `*quickinput.Controller`，彻底切断 `internal/desktop` 对 `internal/quickinput`、`web` 与 `go-webview2` 的依赖；
  - 解除平台层对上层业务包的依赖反转：[internal/platform/privatedirs/roots.go](../../../../internal/platform/privatedirs/roots.go) 的 `Common(nodeHome string, extraHomes ...string)` 改为显式入参注入额外受保护目录（移除对 `internal/devnodes` 的导入，由 [internal/harnesses/path.go](../../../../internal/harnesses/path.go) 与 [internal/workspace/host_read.go](../../../../internal/workspace/host_read.go) 传入 `devnodes.ProtectedRoots()...`），[internal/platform/sandbox/pathguard.go](../../../../internal/platform/sandbox/pathguard.go) 透传 `extraHomes`；[internal/platform/userprocess/spawn_windows.go](../../../../internal/platform/userprocess/spawn_windows.go) 将 `ErrCmdLineTooLong` 改为标准错误值，消除对业务错误键的硬耦合；将 `internal/hotkey` 与 `internal/platform/shellopen` 纳入 [internal/i18n/guard-rules.json](../../../../internal/i18n/guard-rules.json) 国际化守卫。
- **2B 自动化底座拆层、受管拦截抽离与泛型 `Optional[T]` 收口**：
  - 抽离零内部依赖的纯原语叶子包 `internal/automation/core`（[error.go](../../../../internal/automation/core/error.go) 与 [protocol.go](../../../../internal/automation/core/protocol.go)）：收敛错误码常量、`Error`/`Fail`、协议预算常量、`Toolset*`、`Principal` 及其权限判定方法和 `SchemaProvider` 接口；顶层 [internal/automation/protocol.go](../../../../internal/automation/protocol.go) 通过类型别名与常量转导保持向后兼容；
  - 抽离轻量受管拦截与参数辅助包 [internal/automation/workerblock/workerblock.go](../../../../internal/automation/workerblock/workerblock.go)（`ServeManagedWorkerMCP`、`CheckWorkerCLI`、`ExitError`、`HasHomeFlag`），使 [cmd/asterhand-cli/main.go](../../../../cmd/asterhand-cli/main.go) 与 [cmd/asterhand-mcp/main.go](../../../../cmd/asterhand-mcp/main.go) 不再导入重量级顶层 `internal/automation`；
  - 将 `internal/workers`、`internal/harnesses` 与 `internal/contexts` 全部迁移至 `internal/automation/core`，彻底切断后端领域包对顶层 `internal/automation`、`internal/workspace`、`internal/platform/sandbox` 与 `internal/localcommands` 的传递依赖；
  - 在 [internal/automation/schema.go](../../../../internal/automation/schema.go) 以单一泛型类型 `Optional[T any]`（及 `OptionalInt`、`OptionalInt64`、`OptionalString` 别名与 `Int`/`Int64`/`String` 构造器）替换重复的三份具体类型实现，并通过 `core.SchemaProvider` 统一生成底层 JSON Schema，配套全量行为与 Schema 回归测试 [internal/automation/optional_test.go](../../../../internal/automation/optional_test.go)。
- **集成收尾与架构守卫全面收紧**：
  - 将 [internal/automation/settings_types.go](../../../../internal/automation/settings_types.go) 与 [internal/automation/draft_types.go](../../../../internal/automation/draft_types.go) 最后两处 `quickinput.Binding` 切换至 `hotkey.Binding`，确保 `internal/automation` 零 UI/Web 依赖；
  - 全面启用 [internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go) 的叶子包、基础包、平台沙箱白名单与跨层禁止依赖规则（含第三方包 `github.com/wailsapp/go-webview2` 前缀校验与顶层 `internal/automation` 精确匹配）。

## 2. 需求与契约边界

- 关联既有需求 ID（本轮为纯架构解耦与边界锁定，不新增对外产品功能，严格守住既有契约与治理要求）：
  - [开发治理需求](../../requirements.md)：`DEV-02`（同步领域文档、计划与验证说明）、`DEV-04`（800 行职责评估与 1000 行/100 行软约束）、`DEV-10`（长期文档独立性与版本控制链接）、`DEV-11`（验证边界与可复现入口）、`DEV-12`（运行期文本词表与静态守卫）、`DEV-15`（公共操作定义、双入口与行为等价工程检查）
  - [自动化需求](../../../automation/requirements.md)：`AUTO-02`（CLI/MCP 与人类入口复用节点内唯一领域服务）、`AUTO-03`（双入口共用机器 Schema、错误码与协议版本）、`AUTO-HARNESS-02`（工具集分组、受限主体与受管 Antigravity 子进程零凭据前置拦截）
  - [安装与环境需求](../../../installation/requirements.md)：`INST-20`（Windows 原生无控制台启动器）、`INST-22`（Windows 节点原生托盘与独立生命周期）、`INST-33`（稳定无版本号 MCP 转发入口 `asterhand-mcp.exe`）、`INST-34`（稳定无版本号 CLI 转发入口 `asterhand-cli.exe`）
  - [测试需求](../../../testing/requirements.md)：`TEST-01`（单台 Windows 无模型 key 运行核心状态与回归测试）、`TEST-06`（平台分层与跳过边界显式记录）、`TEST-AUTO-01`（覆盖登记与 Schema 漂移阻断）、`TEST-AUTO-03`（真实 Windows 进程/管道与实际 MCP 客户端验证）
- 兼容性边界：
  - 不变更对外 CLI/MCP 操作名、JSON 线缆协议、错误码、配置 Schema、SQLite 数据库版本或 [覆盖清单](../../../automation/coverage.md) 业务映射；
  - `quickinput.Binding`/`Registrar`/`RegistrationError` 与 `automation.Error`/`Principal`/`SchemaProvider`/`OptionalInt`/`OptionalInt64`/`OptionalString` 全部采用 Go 类型别名保持既有调用点源码与反射兼容。

## 3. 核心设计与依赖收敛

### 3.1 `hotkey`、`platform/shellopen` 与 `desktop.InputHost`
- **热键模型下沉（`internal/hotkey`）**：[binding.go](../../../../internal/hotkey/binding.go) 持有平台无关的 `Binding`、`Registrar`、`RegistrationError`、`DefaultBinding()`、`Normalize()`、`WindowsKeys()`，仅依赖 `internal/i18n`，并由 [binding_test.go](../../../../internal/hotkey/binding_test.go) 独立验证；`internal/desktop`、`internal/automation` 与 `internal/quickinput` 统一依赖 `internal/hotkey`。
- **Shell 打开与诊断框下沉（`internal/platform/shellopen`）**：[open_windows.go](../../../../internal/platform/shellopen/open_windows.go) 与 [open_other.go](../../../../internal/platform/shellopen/open_other.go) 提供无状态 `Open` 与 `Error`（仅依赖 `internal/i18n` 与 `x/sys/windows`），供 `cmd/asterhand-launcher`、`cmd/asterhand`、`internal/launch`、`internal/desktop` 与 `internal/app` 共享；`internal/desktop` 不再承担通用浏览器打开或启动器错误弹窗的入口角色。
- **托盘与快捷输入接口解耦（`desktop.InputHost`）**：[desktop.go](../../../../internal/desktop/desktop.go) 定义 `InputHost` 接口与 `InputStatus` 结构体，托盘逻辑（[tray_windows.go](../../../../internal/desktop/tray_windows.go)、[tray_menu_windows.go](../../../../internal/desktop/tray_menu_windows.go)、[hotkey_windows.go](../../../../internal/desktop/hotkey_windows.go)）仅面向该窄接口编程；由 [cmd/asterhand/node.go](../../../../cmd/asterhand/node.go) 的 `desktopInputAdapter` 适配 `*quickinput.Controller`（回归覆盖见 [cmd/asterhand/desktop_input_test.go](../../../../cmd/asterhand/desktop_input_test.go) 与 [internal/desktop/tray_windows_test.go](../../../../internal/desktop/tray_windows_test.go)）。

### 3.2 `privatedirs` / `userprocess` / `sandbox` 依赖反转解除
- [internal/platform/privatedirs/roots.go](../../../../internal/platform/privatedirs/roots.go) 移除对 `internal/devnodes` 的导入，成为零内部依赖纯叶子包；`Common(nodeHome string, extraHomes ...string)` 由上层调用方显式注入 `devnodes.ProtectedRoots()...`（[internal/harnesses/path.go](../../../../internal/harnesses/path.go) 与 [internal/workspace/host_read.go](../../../../internal/workspace/host_read.go) 经 [internal/platform/sandbox/pathguard.go](../../../../internal/platform/sandbox/pathguard.go) 透传），由 [roots_test.go](../../../../internal/platform/privatedirs/roots_test.go) 与 [private_dirs_test.go](../../../../internal/platform/sandbox/private_dirs_test.go) 锁定行为。
- [internal/platform/userprocess/spawn_windows.go](../../../../internal/platform/userprocess/spawn_windows.go) 的 `ErrCmdLineTooLong` 不再硬编码 `internal/localcommands` 的业务文案键（保留包内 `token_windows.go` 对 `internal/i18n` 的窄依赖），由 [spawn_windows_test.go](../../../../internal/platform/userprocess/spawn_windows_test.go) 回归覆盖。
- 由此 `internal/platform/sandbox` 的全部直接与传递内部依赖收口为 `internal/platform/*` 与 `internal/i18n`，实现零业务域包、零 `internal/devnodes` 耦合。

### 3.3 `automation/core`、`workerblock` 与泛型 `Optional[T]`
- **`internal/automation/core` 纯原语包**：集中定义机器错误码（`Code*`）、`Error`/`Fail`、协议常量（`APIVersion`、`MaxRequest`、`MaxResponse`、`MaxWait`、`Toolset*`）、`Principal` 权限判定方法及 `SchemaProvider` 接口，零内部包依赖，测试覆盖见 [core_test.go](../../../../internal/automation/core/core_test.go)。
- **`internal/automation/workerblock` 轻量受管拦截包**：承载 `ServeManagedWorkerMCP`、`CheckWorkerCLI`、`ExitError` 与 `HasHomeFlag`（消除原 `cmd/asterhand-cli` 与 `cmd/asterhand-mcp` 各自重复的 `hasHomeFlag`），仅依赖 `internal/automation/core`、`internal/config`、`internal/launch` 与官方 MCP SDK，测试覆盖见 [workerblock_test.go](../../../../internal/automation/workerblock/workerblock_test.go)。
- **泛型 `Optional[T]` 与 `SchemaProvider`**：[internal/automation/schema.go](../../../../internal/automation/schema.go) 将原有三套重复 `OptionalInt`/`OptionalInt64`/`OptionalString` 方法收口为单一泛型 `Optional[T any]`，保持 `null` 拒绝、类型校验错误、JSON 省略/显式零值区分与底层 JSON Schema 生成一致，由 [internal/automation/optional_test.go](../../../../internal/automation/optional_test.go) 覆盖 CLI/MCP/Schema 一致性。

### 3.4 架构守卫收紧与重构前后依赖图对比
[internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go) 基于 `go list -deps -json ./...`（不含 `-test`，同时核验 `Imports` 与 `Deps`）正式启用 Wave 2 全部规则：
1. **零内部依赖纯叶子包**：`internal/operations`、`internal/model`、`internal/i18n`、`internal/automation/core`、`internal/platform/privatedirs`。
2. **仅允许 `internal/i18n` 的基础包**：`internal/hotkey`、`internal/platform/userprocess`（Windows 专有构建文件，在 Windows 必检）、`internal/platform/shellopen`。
3. **`internal/platform/textcodec`**：仅允许 `internal/i18n` 与 `internal/platform/textcodec/encodingdata`。
4. **`internal/platform/sandbox`**：仅允许 `internal/platform/*` 与 `internal/i18n`（通过通配白名单 `internal/platform/*` 锁定零业务域、零 `devnodes`）。
5. **跨层禁止依赖规则（同时覆盖模块内部包与第三方包路径）**：
   - `non-ui-packages-no-ui-or-web-stack`：禁止 `internal/desktop`、`internal/launch`、`internal/automation`、`internal/automation/workerblock`、`internal/workers`、`internal/harnesses`、`internal/contexts`、`cmd/asterhand-launcher`、`cmd/asterhand-cli`、`cmd/asterhand-mcp` 依赖 `internal/quickinput`、`internal/quickinput/hdr`、`web`、`github.com/wailsapp/go-webview2`；
   - `thin-entrypoints-and-backend-domains-no-heavy-layers`：禁止 `cmd/asterhand-cli`、`cmd/asterhand-mcp`、`cmd/asterhand-launcher`、`internal/automation/workerblock`、`internal/workers`、`internal/harnesses`、`internal/contexts` 依赖精确顶层 `internal/automation`（保留 `internal/automation/core` 与 `internal/automation/workerblock`）以及 `internal/desktop`、`internal/workspace`、`internal/platform/sandbox`、`internal/localcommands` 子树；
   - `automation-and-launch-no-desktop`：禁止 `internal/automation` 与 `internal/launch` 依赖 `internal/desktop`。

Windows 生产依赖图（`go list -deps -json ./...`）在 Wave 2 前后的量化收敛如下：

| 目标包 | Wave 1 内部传递依赖数 | Wave 2 内部传递依赖数 | Wave 1 总依赖数 | Wave 2 总依赖数 | 关键变化 |
|---|---:|---:|---:|---:|---|
| `internal/platform/privatedirs` | 7 | **0** | 134 | **61** | 彻底剥离 `devnodes`/`config`/`llm`，成为纯叶子包 |
| `internal/platform/sandbox` | 11 | **5** | 149 | **136** | 仅剩 `internal/platform/*` + `internal/i18n`（0 `devnodes`） |
| `internal/desktop` | 21（含 UI/Web） | **3** | 209 | **96** | 彻底脱离 `quickinput`/`web`/`go-webview2`，仅剩 `hotkey`/`i18n`/`shellopen` |
| `internal/launch` | 22（含 UI/Web） | **7** | 280 | **212** | 彻底脱离 `desktop`/`quickinput`/`web`/`go-webview2` |
| `internal/automation` | 29（含 UI/Web） | **24** | 333 | **321** | 彻底脱离 `desktop`/`quickinput`/`web`/`go-webview2` |
| `internal/workers` | 32（含 UI/Web） | **14** | 336 | **247** | 彻底脱离顶层 `automation`/`desktop`/`workspace`/`sandbox`/`localcommands`/UI |
| `internal/harnesses` | 30（含 UI/Web） | **11** | 334 | **216** | 彻底脱离顶层 `automation`/`desktop`/`workspace`/`sandbox`/`localcommands`/UI |
| `internal/contexts` | 31（含 UI/Web） | **12** | 335 | **245** | 彻底脱离顶层 `automation`/`desktop`/`workspace`/`sandbox`/`localcommands`/UI |
| `cmd/asterhand-launcher` | 23（含 UI/Web） | **8** | 281 | **214** | 零 `desktop`/UI/Web 传递依赖 |
| `cmd/asterhand-cli` | 30（含 UI/Web） | **10** | 334 | **249** | 零顶层 `automation`/`desktop`/`workspace`/`sandbox`/`localcommands`/UI 传递依赖 |
| `cmd/asterhand-mcp` | 30（含 UI/Web） | **10** | 334 | **249** | 零顶层 `automation`/`desktop`/`workspace`/`sandbox`/`localcommands`/UI 传递依赖 |

## 4. 文件与函数规模评估

按[代码风格规范](../../code-style.md)与[800 行职责评估决策](../../adr/003-file-size-review.md)逐一核查本轮全部 98 个新增及修改的源码、测试与配置文件：
- **零文件达到 800 行提醒值或 1000 行软上限**：本轮全部新增与修改文件均低于 800 物理行，无需触发 800 行提醒评估或超限拆分确认流程。全仓本次变更文件中行数最高者为 [internal/workers/context_delivery_test.go](../../../../internal/workers/context_delivery_test.go)（766 物理行，仅作 `internal/automation` → `internal/automation/core` 导入替换与 `testErrCode` 适配），其次为 [internal/workers/retention_and_result_budget_test.go](../../../../internal/workers/retention_and_result_budget_test.go)（738 行）、`internal/workspace/exec_policy.go`（728 行，后于 Wave 4B 拆迁至 [internal/workspace/exec/policy.go](../../../../internal/workspace/exec/policy.go) 与 [policy_rules.go](../../../../internal/workspace/exec/policy_rules.go)）与 [internal/harnesses/service_test.go](../../../../internal/harnesses/service_test.go)（715 行）。本轮新增或实质重构的核心文件均保持紧凑（[internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go) 449 行、[internal/automation/schema.go](../../../../internal/automation/schema.go) 372 行、[internal/automation/optional_test.go](../../../../internal/automation/optional_test.go) 331 行、[internal/hotkey/binding.go](../../../../internal/hotkey/binding.go) 120 行、[internal/automation/core/protocol.go](../../../../internal/automation/core/protocol.go) 82 行、[internal/automation/workerblock/workerblock.go](../../../../internal/automation/workerblock/workerblock.go) 71 行）。
- **零新增或显著修改函数超过 100 物理行**：本轮全部新增函数均不超过 100 物理行（最长新增函数为 `TestOptionalRejectsNullAndWrongTypes`，[optional_test.go#L110-L201](../../../../internal/automation/optional_test.go#L110-L201)，92 行；最长实质重构函数为 `typeSchema`，[schema.go#L202-L281](../../../../internal/automation/schema.go#L202-L281)，80 行；`TestBoundaryEvaluators` 为 [boundaries_test.go#L175-L248](../../../../internal/archcheck/boundaries_test.go#L175-L248)，74 行）。
- **存量超 100 行函数在本次改动中的触及情况核对**：在全部改动文件中，仅有 2 个既有超 100 行函数在函数体内进行了极少量机械包名替换（零逻辑增减，不构成显著修改，维持原有完整状态机/实测场景内聚性）：

| 函数 | 位置 | 物理行数 | 本轮触及情况与内聚性评估 |
|---|---|---:|---|
| `(*Service).ReconcileTurn` | [service_reconcile.go#L15-L172](../../../../internal/workers/service_reconcile.go#L15-L172) | 158 | 仅机械替换 3 处 `automation.Fail` → `core.Fail`，零控制流变更；保持轮次对账锁序与多分支状态核对内聚于同一函数 |
| `TestModelCatalogLive` | [model_catalog_live_test.go#L17-L352](../../../../internal/workers/model_catalog_live_test.go#L17-L352) | 336 | 仅机械替换 1 处 `*automation.Error` → `*core.Error`，零测试逻辑变更；端到端串行覆盖多家真实 CLI 探测与回退 |

其余位于改动文件中的 13 个存量超 100 行函数（`RunCLI`、`commitTerminalMatch` 及 `internal/harnesses`/`internal/workers` 中的 11 个既有测试函数）函数体内均**无逻辑改动**（仅其所在文件顶部 `import`、同文件其他函数包名切换或 `gofmt` 对齐），本轮不越界重构。

## 5. 验收条件与可复现验证命令

验收条件：
1. [internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go) 启用全部 Wave 2 白名单与跨层禁止依赖规则并通过，全仓 `go vet ./...`、`go test -count=1 ./...` 与 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...` 全绿。
2. 动态发现的全量前端单测、四层 i18n 守卫（覆盖新增的 `internal/hotkey` 与 `internal/platform/shellopen` 扫描目录）与前端静态资源校验全部通过。
3. 真实编译产物 `asterhand.exe` 与 `AsterhandLauncher.exe` 通过 CLI/MCP stdio 管道业务等价回归及桌面启动/托盘链路脚本测试。
4. 本轮新增与更新的全部 Markdown 文档相对链接与行号/标题锚点零死链，且链接目标均进入版本控制。

可复现验证命令（均在仓库根目录执行，临时编译与测试产物放在受忽略的 `out/` 下）：
- Go 静态检查、全量单测与架构守卫：`go vet ./...`、`go test -count=1 ./...`
- Linux 交叉编译：`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...`
- 动态全量前端单测：
  ```powershell
  $tests = @(Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File | Sort-Object Name | ForEach-Object { $_.FullName })
  node --test @tests
  ```
- 国际化四层守卫与前端资源完整性：`pwsh -NoProfile -File ./scripts/check-i18n.ps1 -Go go`、`node ./scripts/verify-frontend-assets.mjs`
- 真实二进制 CLI/MCP stdio 管道与桌面启动回归（先构建 `out/<verify-bin>/asterhand.exe` 与 `out/<verify-bin>/AsterhandLauncher.exe`）：
  - 设置环境变量 `ASTERHAND_AUTOMATION_BINARY` 指向构建产物后执行：`go test -count=1 ./internal/app -run '^TestCLIAndRealMCPStdioSharePipeBusinessOperation$'`
  - 执行桌面启动验证：`powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./scripts/test-desktop-launch.ps1 -NodeExecutable ./out/<verify-bin>/asterhand.exe -LauncherExecutable ./out/<verify-bin>/AsterhandLauncher.exe -OutputDirectory ./out/<verify-launch>`

验证边界：
- 本轮工程验证在 Windows x64 本地环境执行；Linux 侧覆盖交叉编译（`CGO_ENABLED=0`）与 `go list` 构建标签核查，未在真实 Linux/macOS 宿主执行原生运行时测试；
- Playwright 浏览器测试与录屏原生引擎测试的环境变量跳过边界沿用 [Wave 1 计划](../architecture-refactoring-wave1/plan.md#5-验收条件与可复现验证命令)；双机跨节点与真实在线模型验收沿用既有领域验收流程。
