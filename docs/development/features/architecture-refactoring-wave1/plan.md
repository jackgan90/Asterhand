# Wave 1 架构塑形与安全网重构计划

## 1. 背景与范围

延续 [P1 模块职责拆分与测试结构重构](../p1-module-structure-refactoring/plan.md)，在引入新架构治理门禁的前提下，按四个并行工作包（1A–1D）收口全仓安全网、低风险 Go 逻辑重复与包归位、桌面开关四层公共骨架以及前端运行期与交互纯逻辑单源模型。

涉及领域与权威文档：
- **开发治理（`docs/development`）**：[开发治理设计](../../design.md)
- **测试框架（`docs/testing`）**：[测试框架设计](../../../testing/design.md)
- **Web 交互（`docs/web`）**：[Web 设计](../../../web/design.md)
- **自动化与编码数据（`docs/automation`）**：[自动化设计](../../../automation/design.md)

工作包范围：
- **1A 安全网、CI、架构边界守卫与空目录清理**：新增 [.github/workflows/ci.yml](../../../../.github/workflows/ci.yml) 与纯测试依赖边界守卫 [internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go)，加固 [scripts/release.ps1](../../../../scripts/release.ps1) 的测试运行与动态前端单测发现，清理 12 个仅含空 `.gitkeep` 的历史遗留目录。
- **1B Go 去重与 `encodingdata` 归位**：抽取 `operations.CompletePublication`、`workers.spawnProbeProcess`、中立 `firstNonEmpty`、参数化 `workers.CloneInteractionView` / `CompactInteractionView` 与 `harnesses.reconcileCLIMCP`；将 `internal/localcommands/encodingdata` 整体归位至 `internal/platform/textcodec/encodingdata` 并启用 `internal/platform/textcodec` 架构边界规则。
- **1C Desktop Toggle（`autostart` + `shortcut`）四层收口**：在缓存层（[toggle_cache.go](../../../../internal/launch/toggle_cache.go)）、平台目标解析与锁内授权层（[shortcut_windows.go](../../../../internal/launch/shortcut_windows.go)、[autostart_windows.go](../../../../internal/launch/autostart_windows.go)）、HTTP 骨架层（[desktop_api.go](../../../../internal/app/desktop_api.go)）与前端控制器层（[desktop-toggle.mjs](../../../../web/desktop-toggle.mjs)）收口双开关共享流程，同步收紧 `POST /api/desktop/shortcut` 参数必填与锁内停机授权语义。
- **1D 前端单源工厂、纯逻辑模型与聚焦修复**：抽取无状态国际化工厂 [i18n-runtime.mjs](../../../../web/sharedassets/i18n-runtime.mjs) 与跨端 Worker 交互纯逻辑模型 [worker-interaction-model.mjs](../../../../web/sharedassets/worker-interaction-model.mjs)，维护快捷输入与截图 origin 最小共享白名单，并修复桌面端必填普通文本输入校验失败后的焦点定位。

## 2. 需求与契约边界

- 关联既有需求 ID（本次塑形不新增对外需求，严格守住既有契约与治理要求）：
  - [开发治理需求](../../requirements.md)：`DEV-02`（同步领域文档、计划与验证说明）、`DEV-04`（800 行职责评估与 1000 行/100 行软约束）、`DEV-10`（长期文档独立性与版本控制链接）、`DEV-11`（验证边界与可复现入口）、`DEV-12`（运行期文本词表与静态守卫）
  - [测试需求](../../../testing/requirements.md)：`TEST-06`（能力分层与跳过原因显式记录）、`TEST-07`（发布必测项门禁与外部环境跳过边界）
  - [Web 交互需求](../../../web/requirements.md)：`WEB-14`（通用页桌面图标即时开关）、`WEB-15`（通用页开机自启即时开关与 `disabled_by_os` 反馈）、`WEB-I18N-05`（单一权威词表与静态守卫）、`WEB-HARNESS-04`（桌面交互浮窗与 Web 编程协作者同步队列）
- 本轮以架构塑形、依赖边界锁定与消除重复维护为主，不新增用户功能，不变更 CLI/MCP 操作名、数据落盘格式或既有配置 Schema，不触碰 [覆盖清单](../../../automation/coverage.md) 中的业务操作映射。
- 两项明确且受测试锁定的契约收紧 / 缺陷收敛：
  1. **`POST /api/desktop/shortcut` 参数与锁内授权收紧（1C）**：`enabled` 字段由 `bool` 升级为 `*bool`，缺失或 `null` 时返回 `400` 且不改写桌面快捷方式（与 `POST /api/desktop/autostart` 对齐），显式 `false` 正常关闭；同时为 `ShortcutChange` 增加 `Authorize func() error`，在取得启动互斥锁后、写入或删除 `.lnk` 前复核节点停机状态，消除停机竞态期间落盘。两者的幂等重放差异保持不变（`AutoStart` 重读实时状态，`Shortcut` 返回缓存状态）。
  2. **桌面交互浮窗缺失项聚焦修复（1D）**：[worker-action.mjs](../../../../internal/quickinput/assets/worker-action.mjs) 登记 `questionInputs`、`questionChips` 与 `firstInputFocusTarget`，提交校验缺少必填项时按 `secretInputs -> questionInputs -> questionChips` 聚焦首个缺失控件，修复逐题或混合卡片中普通必填文本输入框校验失败后无法自动聚焦的问题，并对齐混合卡片的选项清空与秘密保留态控件更新。

## 3. 设计要点

### 3.1 1A 安全网、CI、架构守卫与空目录清理
- **自动化 CI 门禁（[.github/workflows/ci.yml](../../../../.github/workflows/ci.yml)）**：在 `push` 与 `pull_request` 触发，锁定 Go `1.27.3`、Node `24.22.1` 与 `CGO_ENABLED=0`，拆分三个并行 Job：
  - `windows-default`：注入 `ASTERHAND_CHAT_NODE`，依次执行 `go vet ./...`、`go test -count=1 ./...`、动态发现全量 `tests/*.test.mjs` 运行 `node --test`、`scripts/check-i18n.ps1 -Go go`、`scripts/verify-frontend-assets.mjs`，并编译真实 `asterhand.exe` 设置 `ASTERHAND_AUTOMATION_BINARY` 验证 `TestCLIAndRealMCPStdioSharePipeBusinessOperation`。
  - `linux-cross-build`：在 `ubuntu-latest` 执行 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...` 守卫非 Windows 交叉编译隔离。
  - `windows-native-build`：复用 `scripts/build-input-host.ps1` 构建并核验 `AsterhandRecorder.exe` 与 `AsterhandInputHost.exe`。
- **发布脚本全量前端发现与边界记录（[scripts/release.ps1](../../../../scripts/release.ps1)）**：`go test` 强制追加 `-count=1` 禁用测试缓存；前端契约单测由静态 7 文件清单改为按文件名排序动态扫描 `tests/*.test.mjs`（若列表为空直接失败）。产物 `validation.json` 保留既有 `node_contracts = 'passed'`，同时新增 `browser_tests`（按环境变量 `ASTERHAND_PLAYWRIGHT_MODULE`、`ASTERHAND_BROWSER_EXECUTABLE` 与可选 `ASTERHAND_RECORD_MP4` 显式区分 `passed` / `skipped` 与前提说明）及 `recording_engine_tests`（显式记 `skipped`，说明 `tests/recording/engine-test.mjs` 独立于根目录 `tests/*.test.mjs`，需按[本地录屏验证](../screen-recording/validation.md)专项执行）。
- **架构依赖边界守卫（[internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go)）**：纯测试包（零生产代码、零项目内部包 import），通过 `go list -deps -json ./...` 解析生产依赖图，表驱动校验直接导入（`allowedInternalImports`）与传递依赖（`allowedInternalDeps`）：
  - 锁定 `internal/operations`、`internal/model`、`internal/i18n` 不依赖任何项目内部包；
  - 随着 1B 完成 `encodingdata` 归位，正式启用 `internal/platform/textcodec` 规则，仅允许依赖 `internal/i18n` 与 `internal/platform/textcodec/encodingdata`，禁止依赖 `internal/localcommands` 或其他上层包；
  - 预留层间禁止依赖规则引擎 `forbiddenInternalDeps`（供后续阶段启用），并由 `TestBoundaryEvaluators` 覆盖判定逻辑本身。
- **空目录清理**：删除 12 个仅含 0 字节 `.gitkeep` 的历史骨架目录（`cmd/asterhandd`、`internal/api`、`internal/artifacts`、`internal/assistant`、`internal/domain`、`internal/events`、`internal/executors/openclaw` 及其变空的父目录 `internal/executors`、`internal/interactions`、`internal/peers`、`internal/tools`、`tests/e2e`、`tests/integration`），保留其他有效脚本与资源文件不变。

### 3.2 1B Go 去重与 `encodingdata` 归位
- **统一发布收尾（`internal/operations`）**：在 [operation.go](../../../../internal/operations/operation.go) 抽取零领域依赖的 `CompletePublication(journal, identity, result, now)`，收口收据查询、保留期外缺失忽略、保留期内缺失报错、操作身份冲突校验、已终态跳过及单次置 `completed` 逻辑；[internal/config/operations.go](../../../../internal/config/operations.go)、[internal/quickinput/operations.go](../../../../internal/quickinput/operations.go)、[internal/localcommands/automation.go](../../../../internal/localcommands/automation.go) 与 [internal/localcommands/run_operations.go](../../../../internal/localcommands/run_operations.go) 接入复用并保留各自 nil 检查、领域错误映射与 `RunReference` 构造，由 [internal/operations/publication_test.go](../../../../internal/operations/publication_test.go) 与 [internal/localcommands/publication_test.go](../../../../internal/localcommands/publication_test.go) 锁定恢复语义。
- **Worker 与 App 去重**：
  - 在 [model_catalog_probe.go](../../../../internal/workers/model_catalog_probe.go) 合并 Codex 与 Claude 完全一致的 `spawnProbeProcess`（保持 Antigravity 探活实现独立）；
  - 将 `firstNonEmpty` 从 `claude_protocol.go` 迁至中立文件 [text_budget.go](../../../../internal/workers/text_budget.go)，删除重复的 `firstNonEmptyStr` 并完成全仓替换；
  - 新增 [interaction_view.go](../../../../internal/workers/interaction_view.go) 导出 `CloneInteractionView` 与参数化 `CompactInteractionView`（通过 `CompactInteractionOptions` 注入裁剪与提示回调），消除 [automation_workers_wait_budget.go](../../../../internal/app/automation_workers_wait_budget.go) 与 `internal/workers` 内部的重复深拷贝/裁剪逻辑，同时精确保留两端差异：`workers` 批次等待按 `truncateSummary` 去首尾空白并区分输入/审批提示，`app` 单次等待按 `truncateWaitText` 保留首尾空白并输出单次等待提示，由 [interaction_view_test.go](../../../../internal/workers/interaction_view_test.go) 与 [automation_workers_wait_budget_test.go](../../../../internal/app/automation_workers_wait_budget_test.go) 验证。
- **Harness CLI MCP 对账骨架（`internal/harnesses`）**：新增 [mcp_cli.go](../../../../internal/harnesses/mcp_cli.go) 抽取流程级 `reconcileCLIMCP`，由 `mcp_claude.go` 与 `mcp_codex.go` 注入 `observe` / `remove` / `add` / `configPath` 回调，完整保留 `--scope user`、`mcp get --json` 与外部配置冲突保护，在 [service_test.go](../../../../internal/harnesses/service_test.go) 补充参数与错误语义回归。
- **`encodingdata` 归位**：将 `internal/localcommands/encodingdata`（`tables.go`、3 份 `.bin` 索引、`LICENSE`、`README.md`）完整迁移至 `internal/platform/textcodec/encodingdata`，同步更新 [codec.go](../../../../internal/platform/textcodec/codec.go)、[encodingdata/README.md](../../../../internal/platform/textcodec/encodingdata/README.md)、[build-application.ps1](../../../../scripts/build-application.ps1)（`licenses/whatwg-encoding` 打包路径）、[generate-log-encoding.mjs](../../../../scripts/generate-log-encoding.mjs)、[legacy-log-tables.mjs](../../../../internal/quickinput/assets/legacy-log-tables.mjs) 与 [自动化设计](../../../automation/design.md)。

### 3.3 1C Desktop Toggle 四层收口
- **幂等缓存层**：新增 [toggle_cache.go](../../../../internal/launch/toggle_cache.go) 提供泛型 `toggleOpCache[S any]`（10 分钟 TTL、256 容量按最早过期淘汰、同 ID 参数冲突识别）与 `validToggleOperationID`，供 [shortcut.go](../../../../internal/launch/shortcut.go) 与 [autostart.go](../../../../internal/launch/autostart.go) 共用。
- **平台解析与锁内授权层**：在 [shortcut_windows.go](../../../../internal/launch/shortcut_windows.go) 与 [autostart_windows.go](../../../../internal/launch/autostart_windows.go) 抽取共享 `resolveInstalledLauncherTarget`，并使 `ShortcutManager` 在取得启动锁后先执行 `Authorize` 再变更 `.lnk`；独立平台写入、历史 `start.ps1` 识别、`--no-browser` 与 `StartupApproved` 逻辑继续各自隔离。
- **HTTP 骨架层**：在 [desktop_api.go](../../../../internal/app/desktop_api.go) 抽取泛型 `serveDesktopToggleAPI`，统一 GET/POST 方法检查、停机前/后 `Authorize`、`readDesktop`（16 KiB/未知字段/尾随 JSON 拒绝）、`*bool` 必填校验、请求语言本地化与 `shortcut` / `autostart` 错误负载字段。
- **前端控制器层**：新增 [desktop-toggle.mjs](../../../../web/desktop-toggle.mjs) 导出 `createDesktopToggleController`，统一乐观更新、`queuedDesired` 串行队列、断网 GET 核对、状态渲染与语言刷新；[desktop-shortcut.mjs](../../../../web/desktop-shortcut.mjs) 与 [desktop-autostart.mjs](../../../../web/desktop-autostart.mjs) 保留原导出名、静态端点字面量及 `disabled_by_os` 专属提示。

### 3.4 1D 前端单源工厂、纯逻辑模型与最小白名单
- **无状态 i18n 运行时工厂**：新增 [i18n-runtime.mjs](../../../../web/sharedassets/i18n-runtime.mjs) 导出 `createI18nRuntime({catalog, defaultFallback, locales})`；[web/sharedweb/i18n.mjs](../../../../web/sharedweb/i18n.mjs) 与 [internal/quickinput/assets/i18n.mjs](../../../../internal/quickinput/assets/i18n.mjs) 分别注入各自生成的只读词表并维护独立语言状态与监听器（[i18n-runtime.test.mjs](../../../../tests/i18n-runtime.test.mjs) 验证同进程双实例隔离）。
- **跨端 Worker 交互纯逻辑模型**：新增 [worker-interaction-model.mjs](../../../../web/sharedassets/worker-interaction-model.mjs)，提供纯函数与常量（`INTERACTION_SWITCH_GUARD_MS`、`isInteractionGuarded`、`shouldArmSwitchGuard`、`COMMAND_WRAP_THRESHOLD`、`shouldWrapCommand`、`classifyInteractionRisk`、`workspaceFolderName`、`interactionQuestions`、`hasSecretQuestions`、`isPerQuestionMode`、`shouldPreserveSecretInputs`、`collectAnswers`、`validateAnswers`）；DOM 渲染、计时器、IME 与秘密输入缓存留在 [workers-interactions.mjs](../../../../web/workers-interactions.mjs) 与 [worker-action.mjs](../../../../internal/quickinput/assets/worker-action.mjs) 各自视图层，[workers-panel.mjs](../../../../web/workers-panel.mjs) 同步复用 `workspaceFolderName`，由 [worker-interaction-model.test.mjs](../../../../tests/worker-interaction-model.test.mjs) 覆盖纯逻辑与双端一致性。
- **各 origin 最小共享白名单**：[web/embed.go](../../../../web/embed.go) 内嵌 `desktop-toggle.mjs`、`i18n-runtime.mjs` 与 `worker-interaction-model.mjs`；快捷输入宿主在 [surface_resources.go](../../../../internal/inputassets/surface_resources.go) 的 `sharedWebAssets` 中精确放行所需 `/web/` 模块（补充 `i18n-runtime.mjs`、`worker-interaction-model.mjs`）；截图宿主在 [capture_surface_windows.go](../../../../internal/capture/surface_windows.go) 仅精确放行 `web/sharedassets/i18n-runtime.mjs`，拒绝访问其他 `/web/` 资源并由静态模块闭包及 `403` 测试锁定。

## 4. 文件与函数规模评估

按[代码风格规范](../../code-style.md)与[800 行职责评估决策](../../adr/003-file-size-review.md)核查本轮全部改动及新增文件：
- **无超 1000 物理行文件**：本次全部修改及新增代码、测试与脚本文件均低于 1000 物理行软上限，无需触发超限拆分确认流程。
- **唯一达到 800 行提醒值的文件**：[internal/app/automation_workers_wait_budget_test.go](../../../../internal/app/automation_workers_wait_budget_test.go) 由原 798 物理行增至 **871 物理行**（+73 行，用于补齐 `CompactInteractionView` 在单次等待保留空白与中文跨 200 字节边界下的回归测试）。经职责评估：该测试文件单一聚焦 `workers_wait` 响应预算与紧凑视图契约，全部用例共用同一组裁剪夹具与断言辅助函数，当前拆分会割裂预算边界对照且引入重复 fixture，故本轮保持内聚不拆分；后续若继续新增用例接近 1000 行，再按「正文/日志预算」与「交互视图紧凑裁剪」边界评估拆分。
- **其余文件规模**：所有其余新增与修改文件均低于 800 物理行（其中 `internal/workers/codex_adapter.go` 781 行仅替换 1 处 `firstNonEmpty` 调用，其余核心重构与新增文件均远低于 800 行）。
- **函数级超 100 物理行评估**：本次新增及显著修改的函数中，以下 8 个函数超过 100 物理行软上限，均因单一内聚闭包或完整端到端契约场景而不作机械拆分：

| 函数 / 测试用例 | 位置 | 物理行数 | 内聚性与保留理由 |
|---|---|---:|---|
| `createDesktopToggleController` | [desktop-toggle.mjs](../../../../web/desktop-toggle.mjs#L5-L227) | 223 | 单一桌面开关控制器闭包，封装内部状态（`current`/`inflight`/`queuedDesired`/`pending`/`viewSeq`/`postSeq`）及 `paint`/`applySnapshot`/`open`/`submitToggle`/`relocalize`/`stop` 子函数，对外仅暴露 `{open, relocalize, stop}`，拆散闭包会破坏状态封装或迫使状态外泄 |
| `createI18nRuntime` | [i18n-runtime.mjs](../../../../web/sharedassets/i18n-runtime.mjs#L11-L167) | 157 | 无状态国际化运行时工厂，以闭包隔离单端 `activeLocale` 与 `listeners`，内部各方法（`matchLocale`/`setLocale`/`t`/`applyI18n` 等）均短小单一，整体合于同一工厂以保证主 Web 与快捷输入/截图端零共享可变状态 |
| `Web and Desktop worker Q&A enforce identical required validation, focus targets, answer payloads, and secret isolation` | [worker-interaction-model.test.mjs](../../../../tests/worker-interaction-model.test.mjs#L167-L325) | 159 | 同题双端一致性集成单测，串联普通必填、秘密必填、可选题与后台刷新/切卡清空在 Web 与 Desktop 两端的对照断言，保持单用例完整上下文便于直观看清双端等价关系 |
| `TestDesktopShortcutHTTPValidationExplicitDisableAndPostLockStop` | [desktop_shortcut_test.go](../../../../internal/app/desktop_shortcut_test.go#L204-L331) | 128 | 验证 `POST /api/desktop/shortcut` 的 `*bool` 缺省/`null` 拒绝、显式 `false` 关闭与取得启动锁后停机拒绝写盘，复用同一隔离安装与桌面夹具 |
| `TestDesktopAutoStartHTTPAndAutomationEquivalence` | [desktop_autostart_test.go](../../../../internal/app/desktop_autostart_test.go#L58-L183) | 126 | 覆盖开机自启在 HTTP 与自动化注册入口的等价校验、显式 `false` 与 `autostart` 错误负载字段，共享同一隔离启动项夹具 |
| `TestCompletePublicationRecoverySemantics` | [publication_test.go](../../../../internal/operations/publication_test.go#L54-L166) | 113 | 表/子测试集中覆盖 `operations.CompletePublication` 全部 7 条恢复语义（nil、未过期缺失、过期缺失、非缺失错误、身份冲突、已终态跳过、未终态单次完成），便于对照核查状态机边界 |
| `TestRegistryCompletePublicationSemantics` | [publication_test.go](../../../../internal/localcommands/publication_test.go#L50-L152) | 103 | 校验 `localcommands` 注册表复用 `CompletePublication` 时保留 `unavailable/err.localcmd.config_unreadable` 领域映射与命令记录 `CommandReference` 构造（`RunReference` 由同文件后续用例验证），单用例串联完整注册收尾链路 |
| `TestCloneAndCompactInteractionDetailsContract` | [interaction_view_test.go](../../../../internal/workers/interaction_view_test.go#L10-L111) | 102 | 端到端验证 `CloneInteractionView` 指针与切片深拷贝隔离、`workers` 批次裁剪（`dropQuestions=false/true`、输入/审批提示差异与 UTF-8 边界）及原对象不变性，共享同一构造夹具 |

## 5. 验收条件与可复现验证命令

验收条件：
1. 架构依赖守卫启用 `internal/platform/textcodec` 规则并通过全仓 `go vet`、`go test -count=1 ./...` 与 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...`。
2. 动态发现的全量前端单测（含新增 `worker-interaction-model.test.mjs` 与扩展 `i18n-runtime.test.mjs`）、四层 i18n 守卫及前端静态资源校验全部通过。
3. 真实编译产物 `asterhand.exe` 通过 CLI/MCP stdio 管道等价测试，安装器桌面入口测试与快速本地安装应用边界测试（指纹与缓存完整性）通过，且 [build-application.ps1](../../../../scripts/build-application.ps1) 的 `licenses/whatwg-encoding` 源路径指向迁移后的 `internal/platform/textcodec/encodingdata/` 文件。
4. 本轮新增与更新的文档本地相对链接零死链，且所有链接目标均进入版本控制。

可复现验证命令（均在仓库根目录执行，临时产物目录置于受忽略的 `out/` 下）：
- Go 静态检查、全量单测与架构守卫：`go vet ./...`、`go test -count=1 ./...`
- Linux 交叉编译：`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...`
- 动态全量前端测试：
  ```powershell
  $tests = @(Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File | Sort-Object Name | ForEach-Object { $_.FullName })
  node --test @tests
  ```
- 国际化四层守卫与前端资源完整性：`pwsh -NoProfile -File ./scripts/check-i18n.ps1 -Go go`、`node ./scripts/verify-frontend-assets.mjs`
- 真实二进制 CLI/MCP stdio 管道测试：编译 `out/wave1-verify-bin/asterhand.exe` 并设置环境变量 `ASTERHAND_AUTOMATION_BINARY` 后执行 `go test -count=1 ./internal/app -run '^TestCLIAndRealMCPStdioSharePipeBusinessOperation$'`
- 安装器与应用构建回归（使用新建隔离输出目录）：
  - `powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./scripts/test-installer-desktop.ps1 -OutputDirectory <new-dir>`
  - `pwsh -NoProfile -File ./scripts/test-fast-local-install.ps1 -OutputDirectory <new-dir> -ApplicationOnly`

验证边界：
- 本轮工程验证在 Windows x64 本地环境完成，Linux 检查为交叉编译；GitHub Actions 三 Job 远端实跑于推送分支或拉取请求后在 CI 环境中触发验证，真机跨节点与真实在线模型验收沿用既有领域流程。
- **Playwright 浏览器测试边界**：根目录 `tests/*.test.mjs` 中的 4 项浏览器用例（`tests/button-selection-browser.test.mjs`、`tests/capture-browser.test.mjs`、`tests/chat-files-browser.test.mjs` 与 `tests/recording-ui.test.mjs` 浏览器套件）在未配置环境变量 `ASTERHAND_PLAYWRIGHT_MODULE` 与 `ASTERHAND_BROWSER_EXECUTABLE` 时自动跳过（`recording-ui.test.mjs` 的 `movie` 子用例另需设置 `ASTERHAND_RECORD_MP4` 指向合成样片）；发布脚本 [scripts/release.ps1](../../../../scripts/release.ps1) 在 `validation.json` 的 `browser_tests` 字段中按环境实际配置记录 `passed` / `skipped` 与前提。
- **录屏原生引擎测试边界**：[tests/recording/engine-test.mjs](../../../../tests/recording/engine-test.mjs) 位于子目录而非根目录 `tests/*.test.mjs`，不会随动态前端单测或发布脚本自动执行，须按[本地录屏验证](../screen-recording/validation.md)在具备 D3D11、MSVC 与 FFmpeg 的环境专项运行；发布脚本 `validation.json` 已通过 `recording_engine_tests` 字段显式标为 `skipped`。
