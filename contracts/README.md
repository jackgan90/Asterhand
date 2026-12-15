# 当前机器契约

## 公共自动化协议

[统一自动化计划](../docs/development/features/agent-automation/plan.md)定义独立版本化的日常业务协议，CLI/MCP 共用操作 schema、稳定错误、操作身份及结果查询方式。它适配现有领域服务，浏览器管理权限、私有宿主序号及原生 Gateway RPC 不向 agent 开放。具体规则见[自动化设计](../docs/automation/design.md)，通过 `asterhand automation schema` 查看当前输入输出；[覆盖登记](automation-coverage.json)关联全部公共操作、UI 入口和测试，使用方法见[指南](../docs/automation/usage.md)。

## 设备和会话

本机使用[会话协议](../internal/conversation/wire/protocol.go)与[聊天宿主接口](../internal/quickinput/hostipc/chat.go)，会话归属、消息和恢复见[持续会话设计](../docs/assistant/conversations.md)。浏览器通过本机 `/api` 访问配置和设备管理，使用会话和 CSRF 检查。模型诊断 `/internal/tool` 只接受本机有效探测令牌和 `asterhand_probe`。

[节点协议](../docs/node/design.md)在 Tailscale 或开发回环连接上使用 TLS。`/v2/pair/start` 和 `/v2/pair/confirm` 处理配对，双方核对数字后分别确认。配对后使用固定证书和独立凭据。`/v1/info` 返回节点 ID、名称、地址、协议版本和对本次调用方开放的聊天、执行范围，`/v1/metadata` 触发身份回查。`/v2/chat` 与 `/v2/chat/replies` 处理聊天和委派回复，接收端按当前配对和会话归属检查。旧派单、回答、取消和文件访问路径已[退役](../docs/tasks/design.md)。

本地设置保存 `agent_runtime` 和 `llm:{provider,model,credential_ref,endpoint?}`，GET 返回可用 runtimes/providers 描述及 has_key；旧 model POST 保留兼容。节点间协议不携带模型凭据。runtime 接口与能力见 [执行器设计](../docs/executors/design.md)，模型迁移见 [助手设计](../docs/assistant/design.md)。
