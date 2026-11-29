# Claude Code Worker 继承本机 MCP 配置

已完成实现、工程验证和独立审计，于 2026-11-29 通过用户验收。

## 范围与设计

受管 Claude Code Worker 在新建和恢复会话时按注册名屏蔽 `asterhand`，避免经 Asterhand MCP 继续创建 Worker。其他 MCP 和 Chrome 由 Claude Code 根据同一工作目录下的原生配置与策略决定。此行为适用于 `workers_create` 创建的 Worker 及后续 `workers_send` 触发的进程启动。关联[执行器需求](../../../executors/requirements.md)的 `EXEC-HARNESS-02`、`EXEC-HARNESS-08` 和 `EXEC-HARNESS-12`，以及[执行器设计](../../../executors/design.md)。

在 Claude Worker 共用的启动参数中传入一个内联 `--settings` JSON，通过 `deniedMcpServers` 拒绝注册名 `asterhand`。当 `memory_mode=disabled` 时，同一对象另设 `autoMemoryEnabled: false`。MCP 发现、配置合并及认证由 Claude 完成。Asterhand 启动 Worker 时只提供这份固定策略，不读取用户配置或凭据。模型目录探测使用独立的启动参数。公共 CLI、MCP 操作及参数见[自动化覆盖清单](../../../automation/coverage.md)。

## 验收与验证

- 运行 `go test -count=1 ./internal/workers`。检查新建、恢复和切换模型重启均只传一个设置对象，默认记忆沿用宿主配置，禁用记忆时两个设置同时生效。检查启动参数没有强制开关 Chrome，也没有覆盖其他 MCP 的配置来源。
- 在 Windows 临时用户配置目录注册两个无凭据的本地测试 MCP，分别命名为 `asterhand` 和 `ordinary`，各提供 `ping`。用 Claude Code 独立启动时确认两者可用，再用 Worker 参数新建和恢复会话，通过 `mcp_status` 检查 `ordinary` 保留 `ping`，并检查 `asterhand` 服务未启动。测试使用独立工作目录和临时会话，不需要个人凭据。
- Claude 继续执行宿主的 MCP 权限规则；Worker 的内置工具范围及审批模式由现有访问策略决定。第三方 MCP 工具的实际副作用取决于服务端。Chrome 能否连接取决于 Claude 的运行模式、宿主设置和浏览器环境。
