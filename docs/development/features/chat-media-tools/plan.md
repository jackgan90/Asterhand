# 本机持续会话工作区 PDF 与图片读取

## 基本信息

- **状态**：已完成实现、工程验证、联合审查收敛、权威文档同步与本机用户验收。
- **范围**：P0-2。Windows 本机持续会话的默认助手可读取 PDF 文本、渲染选定页或扫描页，并查看一张或多张图片。两项能力共用「允许助手调用工具」总开关。
- **需求**：R03、R04、R26、R27，[AST-TOOLS-13 与 AST-TOOLS-14](../../../assistant/requirements.md)及 [EXEC-TOOLS-06](../../../executors/requirements.md)。
- **架构决策**：[ADR-AST-016](../../../assistant/adr/016-workspace-pdf-and-image-tools.md)。当前路径范围见[个人助手本机只读访问决策](../../../assistant/adr/017-host-readonly-filesystem-access.md)。
- **支持边界**：支持工作区和非敏感本机路径上的 PDF、PNG、JPEG、GIF、WebP 与 BMP。只读路径按[本机路径访问计划](../host-readonly-access/plan.md)处理，支持绝对路径、`~/` 与相对工作区的 `../`。聊天图片展示与发送、远程图片 URL、独立 OCR、Office 解析及模型传入 PDF 密码超出此功能范围。

## 实现范围与设计

- **工具接入**：`asterhand-workspace` 的白名单共 15 项，`tools.deny` 屏蔽核心 `pdf` 和 `view_image`。`read_file` 保留 2 MiB 文件桥、文本和 SDK 单张小图兼容行为。工具模式先写出插件和 `pdf-worker.mjs`，校验选定的 Node、Worker 与同一锁定运行时的 clawpdf 入口，再用 `ConfigurePDFRuntime` 注入 Go 服务并启动 Gateway。
- **模型能力**：`llm.SupportsImages` 从已选模型派生 `modelHasVision`，随 Gateway 指纹更新。当前视觉模型为 `deepseek/deepseek-flash`，两个 V4 模型和未知模型按纯文本处理。纯文本模型按模式收到元信息、可提取文本及 `model_no_vision`。
- **Go 媒体读入**：`media/read` 和 `media/read_pdf` 按工具身份绑定会话、轮次、策略和封存的精确共享路径。Go 按 `DefaultRoot` 或 `HostReadRoot` 打开并核验文件。固定文件句柄、读前原子预算和头部魔数限制读盘范围。PDF 20 MiB，单图 10 MiB，每次最多四张，累计 20 MiB。媒体并发上限 2，PDF 单槽，同时受全局调用限额约束。
- **PDF Worker**：通过锁定版 `clawpdf` 公开接口提取文本和渲染页面。Go 以独立 Job Object 限制 512 MiB 进程提交内存和单个活动进程，Go 的 25 秒上下文覆盖 PDF 执行，插件的 25 秒截止时间覆盖私有桥等待和 JPEG 回退。取消和故障后以 `WAIT_OBJECT_0` 确认退出，才释放在途计数。PDF 参数支持有界页码范围和 `auto`、`text`、`images` 三种模式，结构化结果包含规范化模式。加密文件提示在本地解密。
- **图像编码与返回**：Go 读入后以 SDK 探测正宽高与 2500 万像素上限。`read_image` 使用单次 20 秒截止时间，PNG/BMP/GIF 优先压成 PNG，JPEG/WebP 与回退使用 JPEG。两条路径均校验输出 `maxSide`。尺寸和字节超限可截断，所有编码路径均因解码失败时返回 `invalid_image`。插件图像编码另限 4 项，在实际 Promise 结算后才归还槽位，持续满额返回 `media_encoder_busy`。媒体图像块合计最多 3 MiB，结构化首块最多 48 KiB，base64 只放在图像内容块。
- **取消、展示和恢复**：停止按 `CloseTurnAdmission → chat.abort → CancelTurn` 顺序关闭准入、通知 Gateway 并排空 Go I/O。只读遗留调用在运行时停止或重启后记为取消，不锁定工作区。PDF 目标摘要附页码，图片摘要合并去重目标，外部媒体摘要仅显示文件名，快捷聊天以双语查看组显示。公共历史仍按原生顺序展示文本和工具活动。

参数、诊断错误、各级预算及恢复规则见[工作区媒体工具契约](../../../assistant/runtime-capabilities.md#工作区媒体工具契约)。

## 领域权威文档

- [助手需求](../../../assistant/requirements.md)、[助手设计](../../../assistant/design.md)和[持续会话设计](../../../assistant/conversations.md)说明工具范围、模型能力派生和结果投影。
- [本机工具能力设计](../../../assistant/runtime-capabilities.md)维护 15 项工具映射、`read_file` 兼容、媒体读入、Windows Job Object、图像编码和只读收尾契约。
- [执行器需求](../../../executors/requirements.md)与[执行器设计](../../../executors/design.md)维护工具归属、冲突抑制及 PDF 运行时注入顺序。
- [助手 ADR 索引](../../../assistant/adr/README.md)登记[工作区 PDF 与图片读取的隔离边界](../../../assistant/adr/016-workspace-pdf-and-image-tools.md)。 当前宿主路径规则见 [ADR-AST-017](../../../assistant/adr/017-host-readonly-filesystem-access.md)。
- [自动化覆盖清单](../../../automation/coverage.md)记录 `workspaces_get`、`conversations_capabilities` 的只读能力、限额及沿用的活动入口。
- [测试设计](../../../testing/design.md#工作区-pdf-与图片工具)说明 Windows 运行期并发、进程退出确认、SDK 预检和真实 Gateway 验证分层。
- [开发路线图](../../roadmap.md)与[文档导航](../../../README.md)提供功能入口与交付状态。

## 规模与拆分评估

新增产品代码按读盘授权、PDF 生命周期、Windows 进程、插件参数、编码和 Worker 拆分。以下为此媒体功能初次交付时的物理行数，包含空行与注释。

| 范围 | 文件与物理行数 |
|---|---|
| Go 主要改动 | `internal/workspace/service.go` 808，`call_io.go` 663，`descriptor.go` 509，`transport.go` 427，`descriptor_registry.go` 419，`scheduler.go` 388。`internal/executor/conversation_workspace.go` 344，`internal/llm/provider.go` 69 |
| Go 媒体模块 | `media_read.go` 201，`media_pdf.go` 88，`media_pdf_windows.go` 201，`media_pdf_other.go` 12 |
| 插件与展示 | `media-normalize.mjs` 72，`media.mjs` 229，`pdf-worker.mjs` 178，`tool-display.mjs` 452，`chat-tool-group.mjs` 431 |
| 主要测试 | `concurrency_matrix_windows_test.go` 646，`media_read_windows_test.go` 364，`media_pdf_windows_test.go` 328，`conversation_workspace_media_integration_test.go` 573，`chat-media-tools.test.mjs` 313，`chat-pdf-worker.test.mjs` 103 |
| 集中维护的源词表 | `internal/i18n/locales/zh-CN.json` 与 `en-US.json` 各 1275 行，按单源加载与双语对称校验契约维护 |
| 生成词表 | `internal/quickinput/assets/i18n-catalog.mjs` 1612，`web/i18n-catalog.mjs` 2174，由 `node scripts/sync-i18n.mjs` 生成 |

新增函数在 100 行软阈值内。`BeginContext`（104 行）、`prepareGrantedCall`（101 行）既有流程保持整段的持锁、准备与错误清理语义，仅更新工具判定及准备状态命名。既有 `TestNativeWorkspaceTools`（218 行）保留其完整场景，媒体集成采用独立测试及分职责辅助函数。

## 验证与维护

### Windows 工程验证入口

- [Go 媒体读取与调度](../../../../internal/workspace/media_read_windows_test.go)、[Windows Job Object](../../../../internal/workspace/media_pdf_windows_test.go)和[15×15 并发矩阵](../../../../internal/workspace/concurrency_matrix_windows_test.go)验证输入拒绝、共享与冲突声明、读入配额、真实运行期并发、管道压力及内核退出确认。
- [SDK 预检](../../../../internal/executor/workspace_sdk_preflight_test.go)验证两种模型及关闭工具三组配置。[真实 Gateway 媒体集成](../../../../internal/executor/conversation_workspace_media_integration_test.go)使用本地模型夹具，检查媒体结果透传、纯文本降级、取消排空，以及大于 1 MiB 的落盘图片工具结果跨页 `chat.history` 和重启后一致性。
- [离线 Node 媒体测试](../../../../tests/chat-media-tools.test.mjs)和 [PDF Worker 测试](../../../../tests/chat-pdf-worker.test.mjs)覆盖参数、编码准入、结果预算、双语活动和 Worker 清理。

### 工程验证前置条件

在 Windows x64 从仓库根运行，使用 [依赖清单](../../../../packaging/dependencies.json)与[运行时锁](../../../../packaging/runtime-lock.json)对应的 Node、OpenClaw 与 clawpdf。完整 Gateway 集成需设置 `ASTERHAND_CHAT_RUNTIME=1`，将 `ASTERHAND_CHAT_NODE` 设为锁定 `node.exe` 的路径，`ASTERHAND_CHAT_ENTRY` 设为同一锁定运行时的 `node_modules/openclaw/openclaw.mjs` 路径。准备方法见[脚本指南](../../../../scripts/README.md)。

~~~powershell
go test ./internal/llm ./internal/workspace ./internal/executor ./internal/app ./internal/conversation ./internal/prompt ./internal/i18n -count=1
go test ./internal/executor -run '^(TestWorkspacePluginSDKPreflight|TestNativeWorkspaceMediaTools)$' -count=1 -v
go vet ./...
node --test tests/*.test.mjs
pwsh -NoProfile -File ./scripts/check-i18n.ps1
~~~

Linux 和 macOS 验证工作区包交叉编译。分别将 `GOOS` 设为 `linux` 或 `darwin`，设置 `GOARCH=amd64` 后运行 `go build -mod=readonly ./internal/workspace`。完整的媒体运行和人工验收面向 Windows x64。

### 本机人工验收

1. 在工作区放入多页 PDF，请助手总结指定页码。核对答案引用的页、PDF 读取状态和 `report.pdf (p.1-3)` 形式的相对目标摘要。
2. 选用 `deepseek/deepseek-flash`，分别读取扫描 PDF 和一组工作区图片。核对模型能描述画面，活动显示去重目标。
3. 切换纯文本模型重试，核对图片返回元信息、扫描页提示缺少视觉以及可提取的 PDF 文本仍可使用。
4. 从普通外部目录直接读取 PDF 或图片，核对模型结果和活动中的外部文件名摘要。再用受保护路径、UNC 或 ADS、超限文件、伪装成 PNG 的 SVG 和加密 PDF 核对拒绝或本地解密提示。解析 PDF 期间停止回复，核对下一轮可继续使用工具。
5. 关闭「允许助手调用工具」后发送文本，核对有效工具集为空。

