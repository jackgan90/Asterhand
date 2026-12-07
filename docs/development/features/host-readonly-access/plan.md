# 个人助手只读工具的本机路径访问

## 基本信息

- 状态：已完成实现、工程验证、联合审查收敛、权威文档同步与本机用户验收。
- 范围：Windows 本机持续聊天的 `read_file`、`list_dir`、`search_files`、`read_pdf`、`read_image`，共用「允许助手调用工具」总开关。
- 需求：[助手 AST-TOOLS-01、02、03、09、10、13、14、15](../../../assistant/requirements.md#本机持续会话工具能力)与[执行器 EXEC-TOOLS-02、04、06](../../../executors/requirements.md#持续会话工具执行)。
- 决策：[ADR-AST-017](../../../assistant/adr/017-host-readonly-filesystem-access.md)部分替代本机能力、默认工具和媒体工具 ADR 的只读路径范围。

## 产品规则

Asterhand 本机持续聊天面向单机个人用户。遇到只读或信息获取工具的外部路径范围未明确时，参考 Claude Code、Codex CLI、OpenClaw 和 Hermes Agent 的使用场景，优先支持访问普通本机数据，并针对明确风险限制目标。五项只读工具在按需询问（`standard`）与极速免审（`turbo`）下均支持盘符绝对路径、`~/` 和相对工作区的 `../`，可在文件原位置读取。

写入和记忆工具仅在工作区运行。两种执行模式用于裁决 `exec_command` 对工作区外目录和系统能力的访问。公共 CLI/MCP 工作区文件及产物入口与系统启动读取沿用原有工作区范围。规则和完整保护目标见[本机只读访问和路径验证](../../../assistant/runtime-capabilities.md#本机只读访问和路径验证)。

## 实现设计

- **封存目标**：Go 从真实用户主目录展开 `~/`，拒绝 UNC、设备路径、URL、盘符相对路径、保留设备名和 ADS。词法落在工作区内的目标归 `DefaultRoot`，使用原有父目录句柄保护；外部目标归 `HostReadRoot`，以规范化的绝对路径为键。外部链接指回工作区返回 `unsafe_link`，命中 `DefaultProtectedDirs` 返回 `sensitive_path_denied`。Go 在封存后用 `(Root, Key)` 校验实际请求，多图按规范身份判重。实现见[路径分类与外部遍历](../../../../internal/workspace/host_read.go)。
- **文件句柄**：Windows 以只读访问和完整共享打开外部目标，用 `GetFinalPathNameByHandle` 拒绝 UNC、非本地盘符形式、受保护目录、回指工作区及越出封存目标的重定向。允许普通 NTFS 硬链接及 OneDrive 云目录，批量内容搜索跳过未落盘云占位文件。目录列表和搜索过滤受保护、无法打开及名称替代型链接子项。分页没有进展时返回 `timeout`。见[Windows 外部只读实现](../../../../internal/workspace/host_read_windows.go)。
- **资源调度**：单文件与媒体声明精确共享，列表声明直接子项共享，搜索声明子树共享。工作区内的绝对路径与工作区写入按目标互斥。外部只读可与工作区写入并行；前台 `exec_command` 同时独占两个根，转后台按既有脚本规则释放。媒体读取继续使用原有的单文件、批次和解析预算。
- **插件与展示**：Go 将真实用户主目录传入插件 `userHome`，Gateway 保持独立 `HOME`。`readCodingToolConfig` 允许 SDK 读工具访问外部路径，单目标 `readBridge` 始终回传已封存的路径。`file_path` 在 SDK 执行前统一成 `path`。`writeCodingToolConfig` 对文件和补丁保持 `workspaceOnly=true`。工具摘要对外部目标显示文件名，对工作区目标显示相对路径。简体中文和英文设置提示使用同一权限说明，功能提示词说明可直接查看非敏感本机文件。

### 领域权威文档

- [助手需求](../../../assistant/requirements.md)、[助手设计](../../../assistant/design.md)、[持续会话设计](../../../assistant/conversations.md)和[运行时能力](../../../assistant/runtime-capabilities.md)维护个人助手准则和现行路径规则。
- [助手 ADR 索引](../../../assistant/adr/README.md)登记 [ADR-AST-017](../../../assistant/adr/017-host-readonly-filesystem-access.md)。[本机工具能力](../../../assistant/adr/010-local-runtime-capability-boundaries.md)、[默认工具权限](../../../assistant/adr/011-default-assistant-tools.md)和[媒体工具隔离](../../../assistant/adr/016-workspace-pdf-and-image-tools.md)记载各自的部分替代范围。
- [执行器需求](../../../executors/requirements.md)、[执行器设计](../../../executors/design.md)、[公共自动化覆盖](../../../automation/coverage.md)和[测试设计](../../../testing/design.md#本机路径只读访问)维护插件、资源声明、公共入口和验证边界。
- [开发路线图](../../roadmap.md)、[文档导航](../../../README.md)与[媒体工具计划](../chat-media-tools/plan.md)提供功能入口。

## 验证与维护

### 工程验证

- [Windows 文件系统测试](../../../../internal/workspace/host_read_windows_test.go)覆盖两种模式、外部及混合路径、普通硬链接、8.3 短名、敏感目标、真实目录 junction 和最终句柄复核。验证目录上限、循环、共享冲突、分页及工作区和外部根的调度。文件符号链接用例需系统允许创建符号链接，云占位规则由文件属性夹具验证。
- [SDK 预检](../../../../internal/executor/workspace_sdk_preflight_test.go)和[真实 Gateway](../../../../internal/executor/conversation_workspace_media_integration_test.go)使用锁定版运行时。Gateway 使用本机模型夹具，验证五项外部只读工具、`file_path`、`~/`、非常规扩展名、外部 PDF/图片、拒读受保护路径和拒绝外部写入，涵盖视觉与纯文本配置。
- [文件桥测试](../../../../tests/workspace-plugin.test.mjs)和[媒体工具测试](../../../../tests/chat-media-tools.test.mjs)覆盖用户主目录展开、单目标封存、路径归一化和外部目标摘要。并发矩阵与媒体资源回归见[媒体工具验证入口](../chat-media-tools/plan.md#验证与维护)。

在 Windows x64 从仓库根运行。完整 Gateway 集成须按[锁定运行时准备说明](../chat-media-tools/plan.md#工程验证前置条件)配置 `ASTERHAND_CHAT_RUNTIME`、`ASTERHAND_CHAT_NODE` 和 `ASTERHAND_CHAT_ENTRY`。测试使用临时非敏感夹具。

~~~powershell
go vet ./...
go test ./internal/llm ./internal/workspace ./internal/executor ./internal/app ./internal/conversation ./internal/prompt ./internal/i18n ./internal/quickinput ./internal/automation ./internal/platform/sandbox -count=1
go test ./internal/workspace -run '^TestHost' -count=1 -v
go test ./internal/executor -run '^(TestWorkspacePluginSDKPreflight|TestNativeWorkspaceMediaTools)$' -count=1 -v
node --test tests/*.test.mjs
pwsh -NoProfile -File ./scripts/check-i18n.ps1
git diff --check
~~~

跨平台构建分别设置 `GOOS=linux` 和 `GOOS=darwin`，并设置 `GOARCH=amd64`，运行 `go build -mod=readonly ./internal/workspace`。只读访问的运行验证面向 Windows。文档变更后检查全仓库 Markdown 本地路径和锚点。

### 本机人工验收

1. 在工作区外准备普通文本、PDF、图片及可搜索目录。在两种执行模式下用绝对路径、`~/` 或 `../` 直接查看。核对结果内容、无审批弹窗和活动只显示外部文件名。
2. 用测试目录和无敏感数据的夹具核对受保护目标、外部写入及公共 CLI/MCP 外部读取会被拒绝，再核对工作区内的写入和记忆仍可使用。
3. 切换视觉与纯文本模型，核对外部 PDF 和图片沿用媒体结果及降级规则。关闭工具总开关后，核对有效工具集为空。
