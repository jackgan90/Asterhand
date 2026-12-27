# 开发治理设计

状态：规范生效，已建立 GitHub Actions CI 门禁、Go 架构依赖边界守卫及本地 Go/Node 测试与构建脚本。

[日常 CI](../../.github/workflows/ci.yml) 的检出与工具链准备使用 Node 24 运行的官方 Actions，按完整提交 SHA 固定内容。升级时核对上游发布标签、`action.yml` 的执行环境及输入和 MIT 许可证。当前使用 [checkout v6.1.0](https://github.com/actions/checkout/releases/tag/v6.1.0)、[setup-go v6.5.0](https://github.com/actions/setup-go/releases/tag/v6.5.0) 和 [setup-node v6.5.0](https://github.com/actions/setup-node/releases/tag/v6.5.0)。项目自身的 Go 和 Node 版本仍由[依赖清单](../../packaging/dependencies.json)确定。

## 文档权威

AGENTS.md 提供开发约束和入口；overview 描述产品目标与跨领域边界；各领域 requirements/design 是相应需求与当前设计的权威。ADR 保存已接受决定及替代关系。

feature 计划连接相关领域和验收用例，不复制完整需求。大型子功能可建立自己的子目录与 requirements/design/adr，需在领域导航明确权威范围。

## 状态与追溯

计划区分 proposed、ready、in_progress、implemented、verified、accepted、released 等概念；不要求所有任务机械使用全部状态，但必须分别说明实现、验证和用户验收。

原始 Rxx / Uxx 保留，当前新增 Cxx 及各领域 ID 用于定位。迁移和范围调整记录 ADR；不会为“让旧草稿看起来一致”删除长期需求。

## 检查机制

日常操作使用[覆盖清单](../automation/coverage.md)连接人类入口、公共操作、CLI、MCP 与测试；长期规则见 DEV-13—15。注册定义是 schema、帮助和工具描述的单一来源；[机器覆盖登记](../../contracts/automation-coverage.json)维护 UI/操作/测试对应关系。`build-application.ps1` 强制运行 Go 注册覆盖和 JS UI 入口守卫，常规全量测试也包含两项检查。

新增 UI 业务必须注册操作或声明经审查的敏感/展示例外；检查 CLI/MCP 是否指向同一操作定义、是否缺输出/错误 schema、是否缺行为测试关联。静态注册无法发现所有动态 UI 行为，审查仍对照需求和真实入口。业务等价测试比较持久结果、副作用和错误，不比较本地化文字或鼠标步骤。迁移前登记待办，已迁移领域与最终全覆盖的完成门槛由[自动化计划](features/agent-automation/plan.md)定义。

自动化 CI 门禁由 [.github/workflows/ci.yml](../../.github/workflows/ci.yml) 在 `push` 与 `pull_request` 上自动运行，锁定 Go 与 Node 版本并分为 `windows-default`（安装锁定 dev 依赖 `npm ci`、前端零构建静态类型检查 `npm run typecheck`、`go vet ./...`、`go test -count=1 ./...`、动态全量 `tests/*.test.mjs`、`scripts/check-i18n.ps1 -Go go`、`scripts/verify-frontend-assets.mjs` 以及编译真实 `asterhand.exe` 验证 CLI/MCP stdio 管道等价）、`linux-cross-build`（`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...`）与 `windows-native-build`（复用 `scripts/build-input-host.ps1` 构建并核验 `AsterhandInputHost.exe`/`input-host.json`、`AsterhandRecorder.exe`/`recorder.json` 与 `AsterhandMediaDecoder.exe`/`media-decoder.json` 全套助手二进制与清单）三项检查；[release.ps1](../../scripts/release.ps1) 在发布前同样强制执行 `go test -count=1 ./...` 并按文件名排序动态发现 `tests/*.test.mjs` 全部前端契约测试，避免新增单测漏检。

架构依赖边界守卫由纯测试包 [internal/archcheck/boundaries_test.go](../../internal/archcheck/boundaries_test.go) 随 `go test ./...` 自动执行：通过 `go list -deps -json ./...`（排除测试包）加载生产依赖图，同时校验直接导入（`Imports`）与传递依赖（`Deps`）：
- **零内部依赖纯叶子包**：锁定 `internal/buildinfo`、`internal/notifications/wire`、`internal/quickinput/assets`、`internal/operations`、`internal/model`、`internal/i18n`、`internal/roleidentity`、`internal/executor/workspaceplugin`、`internal/automation/core`、`internal/mediadecoder`、`internal/platform/privatedirs`、`internal/platform/winfs`、`internal/platform/winacl`、`internal/platform/wincom` 与 `internal/platform/commandtext` 不依赖任何项目内部包（其中 4 个平台原语包、`internal/mediadecoder` 及各桌面领域包均提供非 Windows 桩或跨平台实现，在 Windows 与 Linux 构建图下均受检，分别承担构建元信息、通知线缆、嵌入静态资源、专业纹理解码内核、非重解析点句柄/真值路径/原子写盘、`windows.GetAce`/owner-only/reinherit DACL、极简 `//go:uintptrescapes` COM vtable 分发及零策略命令词法/路径前缀预处理职责）；
- **基础包、平台层、解码器与开发者工具白名单**：锁定 `internal/hotkey`、`internal/platform/bundleverify`、`internal/platform/userprocess`、`internal/platform/shellopen` 仅允许依赖 `internal/i18n`；`cmd/asterhand-media-decoder` 仅允许依赖 `internal/mediadecoder`；`internal/platform/textcodec` 仅允许依赖 `internal/i18n` 与 `internal/platform/textcodec/encodingdata`；`internal/platform/sandbox` 仅允许依赖 `internal/platform/*` 与 `internal/i18n`（零业务域包、零 `internal/devnodes`）；`internal/workspace/contract` 仅直接依赖 `internal/platform/sandbox`；开发者本地安装工具包 `internal/devtool` 与 `cmd/asterhand-dev` 仅允许精确依赖 `internal/buildinfo`、`internal/platform/winfs`、`internal/platform/wincom`（及 `internal/devtool` 自身，与 `scripts/local-dev-tool.ps1` 引导哈希输入一致）；
- **跨层禁止依赖规则（覆盖模块内部与第三方包路径）**：禁止 `internal/desktop`、`internal/launch`、`internal/config`、`internal/automation`、`internal/automation/workerblock`、`internal/roles`、`internal/workers`、`internal/harnesses`、`internal/contexts`、`internal/workspace/...`、`internal/devtool`、`cmd/asterhand-launcher`、`cmd/asterhand-cli`、`cmd/asterhand-mcp`、`cmd/asterhand-dev`、`internal/mediadecoder`、`cmd/asterhand-media-decoder` 依赖 UI/Web 栈（`internal/quickinput`、`internal/quickinput/hdr`、`internal/webviewhost`、`internal/inputhost`、`internal/capture`、`internal/recording`、`internal/logwindow`、`internal/noticehost`、`internal/filepicker`、`web`、`github.com/wailsapp/go-webview2`）；禁止 `cmd/asterhand`、`internal/chatmedia`、`cmd/asterhand-cli`、`cmd/asterhand-mcp`、`cmd/asterhand-launcher`、`cmd/asterhand-input-host`、`cmd/asterhand-dev` 直接或传递依赖专业纹理解码第三方库及隔离内核（`github.com/kaiser-chris/dds-go`、`github.com/mrjoshuak/go-openexr`、`github.com/mrjoshuak/go-jpeg2000`、`internal/mediadecoder`）；禁止独立桌面输入宿主与通用 GUI 内核（`cmd/asterhand-input-host`、`internal/inputhost`、`internal/webviewhost`、`internal/quickinput/hostipc`、`internal/capture`、`internal/recording`、`internal/logwindow`、`internal/noticehost`）直接或传递依赖任何父级业务包（`internal/quickinput`、`internal/config`、`internal/llm`、`internal/roleidentity`、`internal/hotkey`、`internal/localcommands`、`internal/notifications`、`internal/app`、`internal/desktop`、`internal/launch`、`internal/store`、`internal/peer`、`internal/roles`、`internal/conversation`、`internal/executor`、`internal/workspace`、`internal/workers`、`internal/harnesses`、`internal/contexts`、`internal/automation`、`internal/operations`）；禁止 `internal/roles` 依赖 `internal/desktop` 子树或顶层 `internal/automation`；禁止薄转发入口与后端领域包（`cmd/asterhand-cli`、`cmd/asterhand-mcp`、`cmd/asterhand-launcher`、`internal/automation/workerblock`、`internal/workers`、`internal/harnesses`、`internal/contexts`）传递依赖顶层 `internal/automation`、`internal/desktop`、`internal/workspace`、`internal/platform/sandbox` 与 `internal/localcommands`；禁止 `internal/automation` 与 `internal/launch` 依赖 `internal/desktop`；禁止 `internal/config` 依赖 `internal/executor`；禁止 `internal/workspace/{exec,web,media,platformbridge,transport}` 五子包互相依赖或反依父包。同时 SQLite KV 桶名统一收口至 [internal/store/buckets.go](../../internal/store/buckets.go) 常量，消除跨包裸字符串引用。演进背景见[Wave 1 架构塑形计划](features/architecture-refactoring-wave1/plan.md)、[Wave 2 依赖解耦计划](features/architecture-refactoring-wave2/plan.md)、[Wave 3 平台原语沉淀计划](features/architecture-refactoring-wave3/plan.md)、[Wave 4A 契约加固与核心装配根塑形计划](features/architecture-refactoring-wave4a/plan.md)、[Wave 4B 工作区子包与 Worker 适配器塑形计划](features/architecture-refactoring-wave4b/plan.md)、[Wave 4C 桌面宿主解耦与零业务依赖重构计划](features/architecture-refactoring-wave4c/plan.md)、[Wave 5A 前端状态切片、异步原语、DOM 复用与静态类型检查重构计划](features/architecture-refactoring-wave5a/plan.md)、[Wave 5B 纯 Go 本地构建/脱离启动工具链化与脚本治理重构计划](features/architecture-refactoring-wave5b/plan.md)与[Wave 6 专业纹理解码进程隔离、共享包校验与录制引擎宏边界重构计划](features/architecture-refactoring-wave6/plan.md)。

后续 CI 将继续扩展 Markdown 链接、feature 文档关联、契约和生成文件一致性检查；每个 feature 仍须包含实质领域文档更新并由代码审查确认内容。

按[代码风格](code-style.md)区分提前评估和超限处理。变更后的手写文件达到 800 物理行时，检查是否有不同的变更原因、独立状态或可单独验证的逻辑。达到 1000 行仍属于提醒范围，超过 1000 行再执行超限文件拆分确认规则。规模检查报告物理行数与函数范围，函数检测使用对应语言的语法信息，生成及第三方排除规则必须可见。

超限例外、用户拆分许可及验证记录保存 feature 计划。CI 不因软阈值自动拒绝，也不能替代用户批准。

运行期国际化守卫共用 `internal/i18n/guard-rules.json` 单一规则源：`scripts/sync-i18n.mjs` 负责从 `internal/i18n/locales/` 确定性生成前端只读词表模块并按配置中的 `js_ui_sinks` 校验词表对称性、占位符一致性、HTML `data-i18n*` 绑定、显式映射字典与前端/桥接 JS 硬编码字面量；`internal/i18n/guard_test.go`（与同包 [guard_catalog_test.go](../../internal/i18n/guard_catalog_test.go)、[guard_go_ast_test.go](../../internal/i18n/guard_go_ast_test.go) 分工）负责按配置中的 `go_desktop_ui_sinks` 与 `go_symbol_exemptions` 校验词表对称性、全栈键引用对称性、死键并集与受检 Go/桌面源码字面量。应用与输入宿主构建脚本、`go test`、`node --test` 及提交前快捷入口 `scripts/check-i18n.ps1` 共同阻断违规；日常开发写法与守卫盲区见 [国际化开发指南](i18n-guide.md)。

## 文档与证据的生命周期

长期文档说明当前契约、设计原因、支持边界和可复现验证方法。链接文本使用功能名称，链接目标必须受版本控制；其他维护者只克隆仓库即可理解引用。

临时执行日志、截图、机器路径、进程状态、候选摘要和聊天授权属于执行记录，不写入长期文档。原始结果保存在忽略目录；需要公开的发布证据随版本发布物归档。Git 历史保存变更过程，ADR 保存设计决策。

功能说明只引用仓库测试源码、参数定义和复现入口。目录使用功能语义名称，不用临时编号代替功能描述；代码、测试、模板和文档同步维护。完整规则见 [AGENTS.md](../../AGENTS.md#文档长期可读性)。

## 源码仓库与许可证

源码仓库为 [jackgan90/Asterhand](https://github.com/jackgan90/Asterhand)，采用 [MIT License](../../LICENSE)。保留许可证原文、版权声明及第三方许可。

本地提交前检查暂存范围、内容、许可证、凭据误提交和差异格式。提交与推送分别授权，结果以 Git refs 为准；二进制发布通过对应 Release 记录。
