# 聊天中的后台工作与主动回报

属于[多节点助手网络](../agent-node-network/plan.md)的会话阶段。需求涉及 AST-CHAT-12、EXEC-CHAT-01、NODE-CHAT-03 及自动化覆盖。按[会话设计](../../../assistant/conversations.md)、[执行器设计](../../../executors/design.md)和[自动化覆盖清单](../../../automation/coverage.md)实现。

## 目标

助手启动 CI 或交给编程协作者后可以立即回复。用户在同一对话追加问题或发起另一项工作时，原有工作继续。两项工作可以逆序结束，每份结果仍关联发起它的那条消息。命令多实例限制、工作树写互斥、人工审批与取消由执行节点原有服务负责。

## 方案与边界

1. 平台桥从已验证的工具调用取得会话和轮次。命令启动或 Worker 发送前记录关联意图，接纳后按实际运行或轮次 ID 跟进。执行结果属于原会话，切换窗口、关闭桌面提示或停止当前聊天回复都不会改变归属。
2. 根据命令历史、Worker 记录或对应操作收据核对。在目标节点持久追加带稳定身份的结果，原生聊天历史和独立结果序列分别分页。重复观察、响应丢失与重连按结果 ID 去重。重启时只核对原执行，缺少结论时提示核对。
3. 结果给出实际终态、可识别的工作名称和简短说明。仅在支持且可用时使用执行节点模型做无工具摘要，失败保留事实。执行输出是数据，不触发下一次执行。原始命令日志、工作目录、模型凭据和人工审批资料不随结果回传。
4. 快捷聊天在原历史里按时间显示结果。独立的读取路径可在回复生成期间使用，脱离桌面通知开关。CLI/MCP 用 `conversation_results` 按会话补读。远端通过已授权的会话通道补读。
5. 工具启用时，OpenClaw 在后续轮次仅取得同一会话最近四条结果的摘录，作为非指令性的用户上下文。工作区工具关闭时仍可查看已保存的后台消息。助手可用 `node_chat_send` 向另一节点发出委派，回复与后续结果回到发出委派的会话，不触发自动对答。CLI/MCP 通过同名公共操作向已配对节点发消息，用 `node_chat_read` 和 `node_chat_stop` 查询与停止原轮次，详见[示例](../../../automation/usage.md)。

## 验证

Windows 上备好[固定运行时](../../../../scripts/README.md)后，执行 `$env:ASTERHAND_CHAT_RUNTIME='1'` 并运行 `go test ./internal/executor -run 'TestWorkspacePluginSDKPreflight|TestNativeWorkspacePlatformBridge|TestSummarizeTitle' -count=1 -v`。测试使用临时节点、真实 Gateway 和本机模拟模型，验证工作区插件工具清单、会话与轮次关联、结果摘录只进入用户上下文、无工具模式隔离及摘要无工具请求。执行 `go test ./internal/automation ./internal/app -run 'NodeChat|AutomationCoverage|PeerAgent' -count=1` 验证公共接口、纯文本 MCP 回应和双节点委派。真实模型、独立物理设备和用户交互另行验收。

在仓库根目录运行 `go test ./internal/conversation/... ./internal/app ./internal/workspace ./internal/executor ./internal/store`、`node --test tests/chat-background-results.test.mjs`、`node scripts/verify-frontend-assets.mjs` 和 `pwsh -File scripts/check-i18n.ps1`。覆盖并发、逆序完成、重复写入、游标、错误归属、重启和关闭桌面通知。实际验收在配置模型和可用命令、Worker 的节点发起慢 CI，紧接着追问并启动短任务。短任务先完成，慢任务结束前断开入口。重连后两条消息应各出现一次，且可继续追问。跨机验证单列于上级计划。
