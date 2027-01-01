# P0 核心模块职责拆分与维护性重构计划

## 1. 背景与范围

依据[代码风格规范](../../code-style.md)、[文档与规模约束决策](../../adr/001-documentation-and-size.md)与[800 行职责评估决策](../../adr/003-file-size-review.md)，围绕超过 800 物理行且接近 1000 行上限的高变更核心文件，按完整职责边界整理 6 个工作包（含职责紧密耦合的相邻文件与对应测试），以结构清晰、职责单一和可维护性提升为目标，**严格保持重构前后业务语义、安全边界、并发锁顺序、错误码与契约等价**，不顺带修改既有限制或历史问题。

涉及领域与范围：
- **Web 与快捷输入（`docs/web`）**：[chat-ui.mjs](../../../../internal/quickinput/assets/chat-ui.mjs)（1000 → 540 行）拆出视口/滚动管理、队列与历史对账、提交与会话绑定三个模块并同步原生资源白名单；[roles-settings.mjs](../../../../web/roles-settings.mjs)（977 → 211 行）拆出表单纯状态、DOM 渲染与角色写操作三个模块并注册内嵌清单，同步拆分角色设置测试与共享夹具（[web-roles-settings.test.mjs](../../../../tests/web-roles-settings.test.mjs) 814 → 274 行）。
- **执行器与编程协作者（`docs/executors`）**：[policy.go](../../../../internal/workers/policy.go)（982 → 365 行）按硬底线策略裁决、命令路径/token 解析与命令 CWD 状态跟踪分层；[interactions.go](../../../../internal/workers/interactions.go)（805 → 564 行）拆出人工决策/查询入口并归位调用方回复类型；[interactions_test.go](../../../../internal/workers/interactions_test.go)（900 → 532 行）按策略矩阵、交互流转与同轮插话分文件；[service.go](../../../../internal/harnesses/service.go)（927 → 324 行）按策略存储/更新、视图投影（合并原 `worker_views.go`）、MCP 观测与对账、调用方凭据管理及准入/工作区解析拆分，并将无状态 `CheckArtifactPath` 迁至 [path.go](../../../../internal/harnesses/path.go)。
- **自动化与 MCP 测试（`docs/automation`、`docs/testing`）**：[automation_workers_test.go](../../../../internal/app/automation_workers_test.go)（955 → 321 行）与 [toolset_mcp_test.go](../../../../internal/automation/toolset_mcp_test.go)（927 → 260 行）按共享测试夹具、发现/策略、分页等待、MCP 实时同步与持久回执拆分为聚焦测试文件，并更新 [自动化覆盖清单](../../../../contracts/automation-coverage.json)。
- **Windows 单文件安装器（`docs/installation`）**：[install.ps1](../../../../install.ps1)（998 → 996 行）严格保留独立单文件引导契约（`INST-01` / `INST-15`），提取共享互斥锁、原子写盘、启动审批注册表键和 bundle 健康检查 helper，并将原 183 行顶层主流程分解为候选解析、版本安装、激活发布与暂存清理四个阶段函数；同步更新桌面与启动互斥锁回归中的 AST 提取函数清单。

## 2. 需求与契约边界

- 本次重构不新增对外需求、不改变 HTTP/IPC/CLI/MCP 协议字段、不改变错误码与本地化键、不修改既有安装器参数与命令行行为。
- 涉及既有契约约束：Web 静态模块闭包（[web/embed.go](../../../../web/embed.go)）、快捷输入资源白名单（[surface_resources.go](../../../../internal/inputassets/surface_resources.go)）、运行时国际化四层守卫（[国际化开发指南](../../i18n-guide.md)）、自动化覆盖登记（[automation-coverage.json](../../../../contracts/automation-coverage.json)）与安装器单文件及 PowerShell 5.1/7 兼容性（[安装与环境设计](../../../installation/design.md)）。
- **缺陷处理边界**：重构与独立审查仅修复本次重构引入的等价性回归；若在审查过程中发现既有缺陷，仅作记录、不在本次重构中顺带修复。

## 3. 模块职责划分与设计

### 3.1 快捷输入持续聊天前端（`internal/quickinput/assets/`）
- [chat-ui.mjs](../../../../internal/quickinput/assets/chat-ui.mjs)：状态协调器、原生桥消息分发、展开切换（`setExpanded`）、会话生命周期及模块装配。
- [chat-viewport.mjs](../../../../internal/quickinput/assets/chat-viewport.mjs)：底部吸附判定、加载期间滚动位置保持、标题栏会话名更新与消息区重绘。
- [chat-reconcile.mjs](../../../../internal/quickinput/assets/chat-reconcile.mjs)：本地队列/待确认回执/历史列表对账及目标归属同步（乐观气泡构建仍位于 [chat-outbox.mjs](../../../../internal/quickinput/assets/chat-outbox.mjs)）。
- [chat-submission.mjs](../../../../internal/quickinput/assets/chat-submission.mjs)：发送前目标校验、懒建会话与提交排队、显式取消与发送失败反馈。
- [surface_resources.go](../../../../internal/inputassets/surface_resources.go)：在资源白名单中登记上述三个新模块，维持独立非提权宿主零外部依赖契约。

### 3.2 Web 角色设置页与测试（`web/`、`tests/`）
- [roles-settings.mjs](../../../../web/roles-settings.mjs)：控制器装配、共享状态与高级区未保存状态判定、生命周期切换与跨视图事件协调。
- [roles-form-state.mjs](../../../../web/roles-form-state.mjs)：角色表单基线、字段校验、未保存字段合并、归档名称消歧及元数据漂移状态判断。
- [roles-view.mjs](../../../../web/roles-view.mjs)：左侧活跃/归档列表、右侧编辑与新建态 DOM 渲染（含工具授权状态与执行模式展示）、纯文本漂移横幅及局部国际化刷新。
- [roles-actions.mjs](../../../../web/roles-actions.mjs)：串行写入队列（`writeChain` / `enqueue`）与角色加载、改名、模型切换、简介/人设保存、工具权限提交与修订校验、归档/恢复、两步删除及元数据漂移人工裁决。
- [web/embed.go](../../../../web/embed.go)：内嵌全部新增模块，通过模块依赖闭包与 MIME 测试。
- [web-roles-fixture.mjs](../../../../tests/web-roles-fixture.mjs)、[web-roles-settings.test.mjs](../../../../tests/web-roles-settings.test.mjs) 与 [web-roles-sync-concurrency.test.mjs](../../../../tests/web-roles-sync-concurrency.test.mjs)：共享 DOM/API 夹具，分别验证核心表单/CRUD 与并发保存/漂移同步。

### 3.3 Worker 策略与交互模块（`internal/workers/`）
- [policy.go](../../../../internal/workers/policy.go)：审批模式归一化、高风险硬底线规则评估与工作区限定豁免。
- [policy_cmd_paths.go](../../../../internal/workers/policy_cmd_paths.go)：命令字符串分词、路径引用提取及家目录前缀统一归一化。
- [policy_cmd_cwd.go](../../../../internal/workers/policy_cmd_cwd.go)：跨复合命令的当前工作目录跟踪器与受控命令路径解析。
- [interactions.go](../../../../internal/workers/interactions.go)：轮内交互等待、自动审批决策、超时暂停与升级计时协调。
- [interaction_human.go](../../../../internal/workers/interaction_human.go)：人工查询列表、排序、观察者通知、人工决定与会话免审开关。
- [interaction_reply.go](../../../../internal/workers/interaction_reply.go)：调用方 `workers_reply` 输入/结果定义、两阶段认领、延期续期与升级处理。
- [interactions_test.go](../../../../internal/workers/interactions_test.go)、[policy_test.go](../../../../internal/workers/policy_test.go) 与 [service_steer_test.go](../../../../internal/workers/service_steer_test.go)：按交互生命周期、硬底线策略矩阵与运行中插话拆分为独立测试套件。

### 3.4 Harness 服务模块（`internal/harnesses/`）
- [service.go](../../../../internal/harnesses/service.go)：`Service` 生命周期、配置加载/原子持久化、共享状态克隆与代次递增 helper、策略更新事务。
- [service_views.go](../../../../internal/harnesses/service_views.go)：统一策略快照、`Status`、`Get`、`buildHarnessView` 与合并后的轻量 `WorkerViews`（移除原单函数文件 `worker_views.go`）。
- [service_mcp.go](../../../../internal/harnesses/service_mcp.go)：稳定 `asterhand-mcp.exe` 入口解析、MCP 观测缓存、外部配置对账与启动刷新。
- [service_credentials.go](../../../../internal/harnesses/service_credentials.go)：调用方令牌生成与哈希、认证主体投影、签发轮换与即时撤销。
- [service_admit.go](../../../../internal/harnesses/service_admit.go)：协同/Worker 策略原子准入锁、访问级别上限与项目工作区路径解析。
- [path.go](../../../../internal/harnesses/path.go)：归集无状态工作区与产物路径校验（接收原 `service.go` 中的 `CheckArtifactPath`）。

### 3.5 应用与自动化 MCP 测试（`internal/app/`、`internal/automation/`）
- [automation_workers_fixture_test.go](../../../../internal/app/automation_workers_fixture_test.go)：`stubWorkerAdapter` 与 `setupM1WorkerNode` 共享节点测试夹具。
- [automation_workers_test.go](../../../../internal/app/automation_workers_test.go)、[automation_harnesses_test.go](../../../../internal/app/automation_harnesses_test.go)、[automation_workers_wait_test.go](../../../../internal/app/automation_workers_wait_test.go)、[automation_mcp_sync_test.go](../../../../internal/app/automation_mcp_sync_test.go) 与 [automation_workers_interaction_test.go](../../../../internal/app/automation_workers_interaction_test.go)：按端到端与批量撤权、Harness 发现与写策略、精简等待与分页、Schema 零抖动同步及持久回复回执分组。
- [mcp_test_helpers_test.go](../../../../internal/automation/mcp_test_helpers_test.go)、[toolset_mcp_test.go](../../../../internal/automation/toolset_mcp_test.go) 与 [mcp_host_sync_test.go](../../../../internal/automation/mcp_host_sync_test.go)：抽取内存 MCP 传输连接与工具名读取 helper，分离工具集/写操作文本格式化与宿主热同步/容错测试。

### 3.6 Windows 单文件安装器（`install.ps1`）
- [install.ps1](../../../../install.ps1) 保持单文件交付以满足远程一键引导 `irm ... | iex` 与免附带脚本要求。
- 抽取 `Get-StartupApprovalSubkey`、`Enter-InstallMutex`、`Get-InstallMutexName`、`Write-AtomicInstallFile` 与 `Assert-InstallBundleHealthy` 消除互斥锁获取、原子替换写盘与版本/依赖校验重复；将主流程拆分为 `Resolve-InstallCandidate`、`Install-CandidateVersion`、`Publish-InstallActivation` 与 `Remove-InstallStaging`。
- 保持所有被专项回归按 PowerShell AST 独立提取的函数（`Get-InstallRelease`、`Initialize-VCRuntime`、`Initialize-WebView2`、`Test-WindowsNativeModules`、`Initialize-Tailscale`）及顶层 `-InstallTailscale` 门禁不变；在 [test-installer-desktop.ps1](../../../../scripts/test-installer-desktop.ps1) 与 [mutex_windows_test.go](../../../../internal/launch/mutex_windows_test.go) 同步登记共享 helper 函数名。

## 4. 文件与函数规模评估

重构后所有多文件模块均远低于 800 物理行阈值（最高为 `interactions.go` 564 行、`chat-ui.mjs` 540 行、`interactions_test.go` 532 行、`mcp_host_sync_test.go` 522 行、`roles-actions.mjs` 485 行）。

- **`install.ps1`（996 物理行）**：为唯一超过 800 行的目标文件，原因如下：该文件承担 Windows 远程一键引导独立入口契约（`INST-01` / `INST-15`），必须单文件自包含且内嵌 Win32 `Add-Type` P/Invoke 定义与 PowerShell 5.1/7 兼容逻辑，不可拆分为多文件模块；重构后全文件控制在 1000 行以内且顶层主流程与各阶段函数均低于 100 行，维持单一可读入口。
- **个别超过 100 行的测试与状态机函数**：既有端到端集成测试（如 `TestM1EndToEndWorkerFlowHotSwitchMidFlightReceiptRevocationAndStopChain`、`TestM2HarnessesDiscoveryOpsAndWorkspaceWritePolicy`）与顺序状态机流程按原连续业务场景保留断言完整性，避免机械切片割裂共享状态与时序验证。

## 5. 验证方式与验收边界

可复现工程验证命令（均在仓库根目录运行）：
- Go 静态检查与全量单测：`go vet ./...`、`go test ./...`
- 国际化四层守卫：`pwsh -NoProfile -File ./scripts/check-i18n.ps1 -Go go`
- 前端与覆盖清单单测：`node --test tests/*.test.mjs`
- Windows 安装器回归（隔离输出目录，无真实系统依赖修改）：
  - `powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./scripts/test-installer-bootstrap.ps1 -OutputDirectory <new-dir>`
  - `powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./scripts/test-installer-desktop.ps1 -OutputDirectory <new-dir>`
  - `powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./scripts/test-installer-release-selection.ps1 -OutputDirectory <new-dir>`
  - `pwsh -NoProfile -File ./scripts/test-installer-system-dependencies.ps1 -OutputDirectory <new-dir>`
  - `powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./scripts/test-installer-webview2.ps1 -OutputDirectory <new-dir>`
  - `pwsh -NoProfile -File ./scripts/test-fast-local-install.ps1 -OutputDirectory <new-dir>`
- 独立代码等价性审查：通过 Asterhand 启动独立 Codex 只读 reviewer 逐项核对改动前后行为等价性，仅修复本次重构引入的问题并单独记录既有问题。

验证边界：本轮工程验证覆盖全部 Go/Node 单测、i18n 守卫、Web 内嵌模块闭包与 Windows 安装器受控回归；真实跨节点双机及真实在线模型验收沿用既有领域验证流程，不因纯结构重构新增人工依赖。
