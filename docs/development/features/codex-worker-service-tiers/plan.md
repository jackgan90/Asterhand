# Codex 协作者速度档位

本功能覆盖[执行器需求](../../../executors/requirements.md) EXEC-HARNESS-13、17 和[自动化需求](../../../automation/requirements.md) AUTO-HARNESS-08、11。用户可经能力声明与模型目录查询可用速度档位，给支持该能力的 Worker（当前为 Codex）指定默认速度，并为单轮任务临时切换。速度独立于推理强度。

## 设计

- [执行器](../../../executors/design.md)通过 `harnesses.Capabilities.service_tiers` 声明各 Harness 支持的显式速度档位（当前 Codex 为 `standard` / `fast`，其他为空），并复用只读模型探测和原生线程协议。创建后首次打开线程及恢复线程时传递 Worker 默认值，单轮使用原生临时覆盖。继承时不写协议字段，不更改个人配置或覆盖旧会话。
- [自动化入口](../../../automation/design.md)与聊天工具共用服务校验，按 Harness 能力声明放行显式速度档位。模型目录统一使用可下发词汇表返回 `supported_service_tiers` 与可选 `default_service_tier`，目录不作为写操作的授权依据。
- Worker 记录保持创建时的意图，轮次单独记录显式覆盖。Web 管理页与桌面协作侧栏从两者展示指定的档位，原生继承值由底层 Harness 决定。历史记录不需要迁移。

## 验收与验证

1. 运行 `go test ./internal/harnesses ./internal/workers ./internal/app ./internal/automation ./internal/workspace/...`，覆盖能力声明、新旧模型目录、缓存隔离、CLI/MCP 参数、非法输入、继承、恢复和连续轮次。检查快照大小估计与实际协议字段一致。
2. 运行 `npm run typecheck` 和 `node --test tests/workers-*.test.mjs tests/desktop-panel-turn-ui.test.mjs`，确认协作视图展示与原有交互。
3. 在已授权并登录的 Codex 节点按[使用说明](../../../automation/usage.md)刷新目录。选择列出 Fast 的模型，分别以继承和显式档位创建 Worker，发送一次相反档位再省略参数。核对创建、轮次详情和恢复后的行为。真实模型请求会使用账号额度。

## 代码规模

新增测试按能力声明、模型目录、协议参数、线程恢复与自动化入口分开验证。既有模型查询测试 `TestCodexProbeModelsIsolationPaginationAndLastPageTruncation` 以及 `TestHarnessesModelsRealCLIAndMCPEndToEnd` 超过 100 行，分别依赖同一分页进程和同一临时节点上的 CLI、MCP 与缓存。保留原来的生命周期和清理顺序，只在已有结果旁核对速度字段。目录字节预算另设测试，以免混淆分页上限和响应大小限制。前端词表由 `scripts/sync-i18n.mjs` 生成。
