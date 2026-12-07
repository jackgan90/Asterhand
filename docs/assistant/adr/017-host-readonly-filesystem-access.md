# ADR-AST-017：个人助手的本机只读访问边界

- 状态：accepted
- 日期：2026-12-07
- 所属领域与需求：助手 AST-TOOLS-01、AST-TOOLS-02、AST-TOOLS-03、AST-TOOLS-09、AST-TOOLS-10、AST-TOOLS-13、AST-TOOLS-14、AST-TOOLS-15，执行器 EXEC-TOOLS-06
- 部分替代：[ADR-AST-010](010-local-runtime-capability-boundaries.md)、[ADR-AST-011](011-default-assistant-tools.md)的助手只读路径范围，以及 [ADR-AST-016](016-workspace-pdf-and-image-tools.md)的媒体读取路径范围。三份决策中的写入、记忆、凭据保护和人工管理规则继续适用，媒体处理仍遵循 ADR-AST-016。

## 背景

Asterhand 本机持续聊天服务单机个人用户。用户经常需要直接查看下载的 PDF、桌面截图和普通项目文件。要求把这些文件复制到助手工作区会增加操作步骤和副本。将这种读取交给脚本审批，还会把单纯的查看操作变成一次代码执行。

## 决策

1. **只读优先满足日常使用。** 当新只读或信息获取工具的外部路径范围未明确时，参考 Claude Code、Codex CLI、OpenClaw 和 Hermes Agent 的个人助手使用场景，默认允许访问普通本机路径，并明确排除有具体风险的目标。未来实现和审校以这一原则判定工具边界。
2. **两种模式使用同一读取规则。** 工具总开关开启时，`read_file`、`list_dir`、`search_files`、`read_pdf`、`read_image` 在按需询问（`standard`）和极速免审（`turbo`）下均可直接读取非敏感本机路径。支持盘符绝对路径、`~/` 与相对工作区的 `../`。用户可以在原位置读取，无需复制或申请脚本审批。
3. **用明确的路径和句柄检查保护敏感目标。** 始终排除 `DefaultProtectedDirs`，包括 Asterhand 节点主目录（其中独立授权的工作区走工作区规则）以及用户凭据目录和文件。拒绝字面 UNC、Windows 设备路径和 NTFS ADS。Windows 以只读句柄打开外部目标，使用 `GetFinalPathNameByHandle` 重新核验，拒绝指向 UNC、受保护位置、工作区或已封存范围以外的重定向。外部只读允许普通 NTFS 硬链接和 OneDrive 云目录，批量内容搜索跳过未落盘的云占位文件。
4. **按目标根调度。** 按词法落在工作区内的目标使用 `DefaultRoot`，与工作区写操作按路径协调。外部目标使用 `HostReadRoot` 与规范路径键，前台 `exec_command` 同时独占两个根。外部读取保持普通用户权限和独立的共享声明。
5. **写入、记忆和脚本各自维持既有边界。** `write_file`、`edit_file`、`apply_file_patch`、`memory_get` 和 `memory_search` 只在工作区运行。按需询问和极速免审用于裁决 `exec_command` 对工作区外目录和系统能力的访问。公共 CLI/MCP 工作区入口（`workspace_files.*`、`artifacts.read`）与受控启动读取 `workspace.bootstrap` 继续使用工作区根及既有授权。

## 备选与后果

| 方案 | 取舍 |
|---|---|
| 只读限定工作区 | 用户需要手工复制文件，日常查看依赖额外步骤 |
| 每次外部读取交给脚本审批 | 增加确认次数，同时引入脚本执行及其副作用 |
| 用同用户进程直接打开任意路径 | 接入简单，但无法落实凭据排除、最终身份复核和资源调度 |
| Go 受控的本机只读访问 | 保留日常可用性和集中授权，依赖 Windows 句柄语义。显式读取云文件可触发按需下载，批量内容搜索主动跳过占位文件 |

## 验证与关联

- [助手需求](../requirements.md#本机持续会话工具能力)与[本机只读访问和路径验证](../runtime-capabilities.md#本机只读访问和路径验证)定义当前行为、保护目标和错误。
- [测试设计](../../testing/design.md#本机路径只读访问)覆盖 Windows 句柄、调度及锁定版 Gateway。复现命令和本机人工验收见[功能计划](../../development/features/host-readonly-access/plan.md#验证与维护)。
