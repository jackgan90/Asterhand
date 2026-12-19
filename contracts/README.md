# 当前机器契约

## 公共自动化协议

[统一自动化计划](../docs/development/features/agent-automation/plan.md)定义独立版本化的日常业务协议，CLI/MCP 共用操作 schema、稳定错误、操作身份及结果查询方式。它适配现有领域服务，浏览器管理权限、私有宿主序号及原生 Gateway RPC 不向 agent 开放。具体规则见[自动化设计](../docs/automation/design.md)，通过 `asterhand automation schema` 查看当前输入输出；[覆盖登记](automation-coverage.json)关联全部公共操作、UI 入口和测试，使用方法见[指南](../docs/automation/usage.md)。

## 设备和会话

本机使用[会话协议](../internal/conversation/wire/protocol.go)与[聊天宿主接口](../internal/quickinput/hostipc/chat.go)，会话归属、消息和恢复见[持续会话设计](../docs/assistant/conversations.md)。浏览器通过本机 `/api` 访问配置和设备管理，使用会话和 CSRF 检查。模型诊断 `/internal/tool` 只接受本机有效探测令牌和 `asterhand_probe`。

[节点协议](../docs/node/design.md)在 Tailscale 或开发回环上使用 TLS 1.3 双向证书。Peer v4 的 `GET /v4/group/discover` 返回最小摘要，`POST /v4/group/join/{request,cancel,commit,reject}` 绑定申请和证书，`POST /v4/group/sync` 按组、证书和代际交换成员表。业务请求同时绑定组和关系。`/v1/info` 读取身份、角色目录与授权观察，`/v2/chat` 及其 replies、images、approvals 子路径由接收端按成员授权和会话归属检查。旧派单、回答、取消和文件访问路径已[退役](../docs/tasks/design.md)。

本地设置保存 `agent_runtime` 和 `llm:{provider,model,credential_ref,endpoint?}`，GET 返回可用 runtimes/providers 描述及 has_key；旧 model POST 保留兼容。节点间协议不携带模型凭据。runtime 接口与能力见 [执行器设计](../docs/executors/design.md)，模型迁移见 [助手设计](../docs/assistant/design.md)。
