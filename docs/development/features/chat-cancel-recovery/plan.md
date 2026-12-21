# 停止回复与旧会话恢复

落实 [AST-CHAT-04、AST-CHAT-08](../../../assistant/requirements.md) 和 [WEB-CHAT-14](../../../web/requirements.md)。涉及[会话服务与 OpenClaw 适配器](../../../assistant/conversations.md#openclaw-首个适配器)、[自动化操作](../../../automation/coverage.md)。沿用原有停止与查询接口。

## 范围和设计

OpenClaw 在写入聊天正文前就能接收并取消输入。会话级的未消费记录数量包含已取消项。适配器按会话绑定与轮次身份核对回执、活动状态和历史，区分取消、仍在排队及已完成。停止请求本身不提前释放角色。

节点启动沿用原有未结束轮次恢复机制，无需变更旧记录或重新提交正文。超过生成时限先核对结果，未结束时按轮次限制自动停止次数，保留手动停止、后台核对和工作区清理。目标节点对本地和配对聊天使用同一规则。

## 验收与验证

1. 模拟旧目录中已接收、仍在运行、超过十分钟的轮次。原生输入已取消，尚未写入历史。启动后无需用户交互就应保存取消终态，清除忙状态，无重发或额外超时取消。再次启动保持结果。
2. 在接收图片后立即停止，检查侧栏、状态栏和停止按钮。继续向同一话题发消息，确认旧记录不阻挡新回复。切换话题、重启和配对发起方查询时仍按原轮次核对。
3. 覆盖活动轮次、真正排队的输入、其他轮次的取消回执及正常结束与停止竞争。超时自动停止有次数上限，密集轮询和重启不重置预算。停止未确认时继续核对，保留主动停止。
4. 运行 `node --test tests/chat-model.test.mjs tests/chat-receipt.test.mjs`、`go test ./internal/conversation/... ./internal/executor ./internal/app -run "Cancel|Timeout|Stop|Recover"`。按[持续会话验证说明](../local-node-chat/validation.md)设置 `ASTERHAND_CHAT_RUNTIME`、`ASTERHAND_CHAT_NODE`、`ASTERHAND_CHAT_ENTRY` 后运行 `go test ./internal/executor -run "TestNativeConversation(RecoverCancelledImage|StopReplyContinuesQueue|SendBeforeReply)" -count=1`。使用隔离的 OpenClaw 和本机模拟模型，保留旧适配器的错误观察结果，重启后由实际适配器读取原生取消记录。真实双机与升级实例分别验收。
