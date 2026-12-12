# 会话标题与编程协作者模块维护

## 目标与边界

按变更原因组织已有实现，保留 Go 包、对外接口、持久化格式、依赖和运行时行为。遵循[全局约束 C08](../../../overview/requirements.md)与[开发要求 DEV-04、DEV-05](../../requirements.md)。根据[开发 ADR-003](../../adr/003-file-size-review.md)，[代码风格](../../code-style.md)将 800 物理行作为主动评估提醒，保留文件和函数软上限及超限确认规则。

### 会话与 Worker 核心

- 按[会话需求 AST-CHAT-11](../../../assistant/requirements.md)和[持续会话设计](../../../assistant/conversations.md)分开标题文本处理、会话活动、历史回填与后台总结。沿用[标题决策](../../../assistant/adr/014-chat-history-lazy-creation-and-titles.md)，保留统一服务锁和停止顺序。
- 按[执行器需求 EXEC-HARNESS-05、07](../../../executors/requirements.md)和[执行器设计](../../../executors/design.md)整理查询、等待、响应裁剪及数据库访问。按[适配器决策](../../../executors/adr/008-multi-harness-broker-and-native-adapters.md)保持服务与适配器边界。操作身份、回答选取与各组契约分开维护。
- 测试按行为分组，移动对应[自动化测试登记](../../../../contracts/automation-coverage.json)及[国际化规则](../../../../internal/i18n/guard-rules.json)的源码引用。沿用[自动化覆盖](../../../automation/coverage.md)，没有新增业务操作、配置或平台能力。

### HTTP 与自动化入口

- 按[自动化需求 AUTO-HARNESS-03、05、06](../../../automation/requirements.md)和[自动化设计](../../../automation/design.md)，将 14 项 Worker 操作按生命周期、查询、等待、输出与交互组织，保留统一注册入口和结果 schema。延续[公共操作决策](../../../automation/adr/001-shared-operations.md)与[等待和 MCP 决策](../../../automation/adr/006-long-wait-cli-and-mcp-usability.md)，独立维护通用文本大小限制、Worker 续读提示与模型目录精简逻辑。
- 按[Web 需求 WEB-01、WEB-HARNESS-03 至 05、07](../../../web/requirements.md)和[Web 设计](../../../web/design.md)组织设置、设备、任务、事件流和编程协作者 HTTP 处理器。沿用[统一节点 UI](../../../web/adr/001-unified-node-ui.md)，保留方法限制、状态码、消息本地化和人工专用操作。
- 与核心拆分分别构建和验收。继续使用相同的服务、操作身份、输入输出、错误码和权限规则，公共操作覆盖范围不变。

## 规模与拆分评估

标题实现和测试原为 1078、1289 行。文本算法可独立验证，历史翻页与模型调用拥有不同的触发方式。查询、存储和类型原为 998、997、806 行，服务测试为 937 行。按读写对象、生命周期与协议归属拆分，保持原有接收者、事务、同步顺序和测试断言。跨步骤的并发测试保留完整时序，共享的测试运行时由各用例分别实例化。

核心拆分涉及的手写文件均低于 800 行。保留以下超过 100 行的原有函数。

- [数据库打开流程](../../../../internal/workers/store.go)中的 `openStoreWithHook` 为 114 行，包含连续的建表 SQL。版本检查、建表、迁移、索引和只读连接按顺序完成，失败时沿原路径关闭连接。
- [标题采样与跨页主题](../../../../internal/conversation/title_test.go)的 148 行测试覆盖同轮消息匹配和早期主题。[后台任务释放](../../../../internal/conversation/title_queue_test.go)的 171 行测试对照总结与回填的先后时序，验证旧任务退出时不会清掉新任务的等待状态。
- [轮次对账](../../../../internal/workers/service_reconcile_test.go)的 117 行测试用相同提示词验证两轮身份。[工作树写互斥](../../../../internal/workers/service_workspace_test.go)的 150 行测试在同一个仓库中连续验证取消、快照和撤权。[服务启动与退出](../../../../internal/workers/service_test.go)的 122 行测试跟踪异常退出和进程后续复用。这些用例依赖同一环境中的先后变化，按完整场景保留。

HTTP 与自动化入口中，Worker 注册原为 805 行，公共 HTTP 入口、Worker HTTP 入口和 MCP 文本处理分别为 561、299、678 行。注册定义随操作契约变化，HTTP 处理器随各自的业务入口变化，文本提示与大小控制也有独立的验证方式。按这些职责拆分后，路由和注册顺序仍可在各自的入口集中查看。

## 验证与验收

[HTTP 路由测试](../../../../internal/app/workers_api_test.go)检查方法限制、未知路径和服务不可用时的响应，并用同一轮任务验证 Web 与自动化接口之间的中文提示词续读和归档状态。[MCP 文本测试](../../../../internal/automation/mcp_text_test.go)检查正文可见时保留原提示，正文超出限制时从当前页重试，结构化响应继续保留原游标。

在 Windows 开发环境执行 `go test ./...`、`go vet ./...`、`pwsh -NoProfile -File ./scripts/check-i18n.ps1` 与[前端全量回归](../../../../tests/README.md)。按[本地安装指南](../../../../scripts/README.md#本地一键安装)运行 `./scripts/install-local.ps1` 后验证以下可见行为。

1. 新建空会话后历史列表不增加空记录。首次发送后可见占位标题，后台总结成功后更新，失败时保留已有标题。重新打开历史对话，标题与正文仍对应原会话。
2. 编程协作者列表、轮次和日志可查看。等待单个或多个轮次可取得中间反馈和最终回答，分页续读不丢字。重启后已持久化的结果仍可查看。
3. 核对 CLI、MCP 和 Web 的同一业务操作结果，检查响应裁剪后仍能按游标继续读取。真实模型和桌面交互需在已配置的安装节点验收。
