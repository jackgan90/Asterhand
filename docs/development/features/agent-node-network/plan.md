# 多节点助手网络与聊天协作

## 目标

每个节点是独立助手，既可长期充当老师、朋友，也可接受其他节点的工作委托。节点之间只交换获准的聊天内容，不提供远程命令、文件浏览或 Worker 管理接口。用户从任意设备联系同一位助手，原会话上下文与其他会话各自独立，助手记忆在目标节点延续。

代码已接入，等待真实模型和跨设备验收。工程验证、交互验收与发布独立记录。取代旧版一次性文件任务的交付目标，关联 R01、R03、R05–09、R20、R23、C02–04、C09、C11、NODE-CHAT-01–03、NODE-NET-01–04、AST-PEER-01–05、AUTO-PEER-01。

## 交付范围与回归重点

1. NODE-NET-01–04 覆盖开发组隔离、受保护目录、监听恢复、双向配对中断恢复与撤权。验收时保留同机正常节点，核对开发组之间互不接管设置或工作树写锁。
2. AST-PEER-01–05 覆盖快速切换、发送确认、图片归档与分块读取、单跳委派和后台回信。对照本机和配对会话，验证冷启动、延迟应答、重连和授权收紧时的行为。
3. AUTO-PEER-01 要求 CLI 和 MCP 对同一会话产生一致结果。覆盖引用命令、单会话收据、纯文本裁切后的续读。升级保留混合批次中的有效记录。
4. 在同机开发组验证协议和恢复，再由两台 Windows 经 Tailscale 验收真实设备发现、实际模型与跨机传输。工程检查不替代人工验收。

补充回归覆盖配对临近过期时的确认和取消、撤权后的本机审批记录、系统目录变量解析、多图中途断线补传，以及快速工具调用与历史交接。CLI 和 MCP 对照检查节点详情、能力和增量工具记录。旧数据升级同时覆盖点号和下划线两种批次名称。

## 中继链路回归（NODE-NET-02）

先用真实回环 TLS 延迟首包，覆盖两次建连累计超过 15 秒、确认超过 10 秒的配对，检查双方核对码、紧凑曲线协商（`X25519`）、HTTP/2 多路复用（含图片上传）、配对客户端 45 秒总预算、提交连接复用与信任落盘。再验证 `GET /api/peers?cached=1` 快照即时渲染与前端单飞探活防丢弃、本机关闭设备互联提示、自动化大图预算对齐、`reconcile` 入队窗口可见性、中断分类、撤销后提示失效和慢设备不影响本机与其他设备。真实中继仍按双机验收流程验证。

候选列表验证移动平台过滤不改变地址校验。安装器在升级后提示检查防火墙程序路径，使用隔离安装测试验证脚本，实际规则由设备所有者按需更新。具体步骤见[双机验收](../../../testing/acceptance.md#高延迟-tailscale-链路)。

## 开发顺序与验收

1. [单机多节点](../local-node-instances/plan.md)。正式实例按数据目录隔离，开发入口一键起停 A/B/C，可重复打开各自聊天，避免默认桌面、托管注册与个人工作区相互干扰。首次配对后重启能继续使用。回环测试走同一证书、配对、授权和会话协议。
2. [旧任务退役](../retire-job-service/plan.md)。旧 Web 本机/远程任务、收发协议、队列、模型工具和自动化入口一并移除。升级只清理旧数据与配对，无历史归档、不再执行未确认操作。保留本机聊天、身份、命令、Worker 与诊断。用户已有的普通工作文件不删除。
3. [节点发现与信任](../../../node/design.md)。Tailscale 负责可达性和候选设备，两端核对相同六位数字后建立应用身份信任。测试实例从开发清单选对端。无需输入长码，不自动信任同网设备。配对由人管理，授权按入站方向配置，支持拒绝、过期、撤销和重新配对。
4. [本机后台工作与结果](../chat-background-results/plan.md)。本地命令和 Worker 独立于模型回复。接受 CI 后继续问答，第二项可先完成，结果仍引用原消息。停止回复不取消已启动的工作，取消工作由 B 根据新请求执行。超限或冲突遵守 B 既有并发规则。
5. [远程会话](../../../assistant/conversations.md)。选择节点绑定稳定 ID，直聊仅调用目标模型。提供独立历史、图文和纯图发送、补读、停止当前轮。A 掉线不改变 B 已接收工作的状态，回连按原操作核对。A 可以展开本会话的工具调用，查看工具名、状态和可分享摘要。A 不直接读取 B 的工作区、其他会话、工具记录和日志。B 持有审批票据，获准的用户也可在[发起设备](../conversation-workspace/plan.md)决定本次操作。
6. Agent 委派。A 的助手在原会话中向指定 B 发送任务说明，释放本机轮次。B 自主执行，结果消息回原会话，支持后续追问、掉线补读、防回环和去重。无隐式整段历史同步。
7. [节点助手记忆](../../../assistant/runtime-capabilities.md)。仅聊天也使用 B 的人格和记忆，允许自然积累与更新。沿用受管 OpenClaw 记忆，不建立新记忆库，不与 Coding Harness 记忆合并。以跨会话记住学习进度、纠正过时偏好、拒绝调用非记忆工具为例验收。

## 涉及领域

[全局](../../../overview/requirements.md)、[节点](../../../node/requirements.md)、[助手](../../../assistant/requirements.md)、[执行器](../../../executors/design.md)、[Web](../../../web/design.md)、[安装](../../../installation/design.md)、[自动化](../../../automation/coverage.md)、[测试](../../../testing/design.md)。关键选择见[节点协议决策](../../../node/adr/005-agent-network.md)。

不引入中心服务、通用任务调度、全网历史复制或无条件离线重发。默认使用系统 Tailscale。独立 tsnet 身份作为可选测试后端的后续评估项，不增加正式版登录依赖。

## 工程验证

- 按 AST-CHAT-IMG、AST-PEER-05、NODE-CHAT-02 和 AUTO-PEER-01 验证远程图片。A 暂存，发送时通过原配对链路向 B 传原件，B 按会话归档并用自己的视觉模型处理。沿用本机的四图上限、质量选择和预览。用 `go test ./internal/chatmedia ./internal/conversation/... ./internal/app` 和 `node --test tests/chat-images.test.mjs tests/chat-peer-images.test.mjs tests/chat-peer.test.mjs` 检查分块、顺序、文本模型拒绝、错误保留、会话隔离和重复提交。两个开发实例之间发送带已知图案的图片，检查 B 收到的内容、A 刷新后的缩略图与原件。审批、图片生成和文件浏览不通过附件通道开放。

- 按 AST-PEER-01 与 AUTO-PEER-01 验证工具展示。运行 `go test ./internal/app -run 'PeerChat|AutomationNodeChat'` 和 `node --test tests/chat-peer.test.mjs tests/chat-tool-group.test.mjs`。检查多条连续消息含多次调用、有失败、混排正文、审批等待、实时转历史、旧版空消息和刷新补读。对比 B 本机与 A 远端的工具数与状态，确保工具展示不含审批票据和 B 的私有数据。

- Go 测试覆盖两节点 TLS、双端确认、权限变更、错误身份、跨会话隔离、出错重连、并发工作和结果补读。运行 `go test ./...`、`go vet ./...`。
- 前端运行 `node --test tests/*.test.mjs`、`node scripts/verify-frontend-assets.mjs`、`pwsh -File scripts/check-i18n.ps1`。检查文档本地链接、CLI/MCP 操作清单、两种语言和桌面聊天。
- 开发与自动化验收使用本机独立进程，运行 `pwsh -NoProfile -File scripts/test-dev-nodes.ps1 -Browser`。提交与推送后由使用者在另一台 Windows 拉取相同版本，完成真实 Tailscale 与模型验收。无模型时验证配对、开关、撤销、启动隔离；B 配置真实模型后验证直聊、角色记忆、执行许可、跨轮并行、逆序完成与离线补读。A 配置模型后再验收委派。实机测试独立记录，不把模拟结果计入人工验收。

## 测试入口与边界

- [双进程脚本](../../../../scripts/test-dev-nodes.ps1)和[浏览器检查](../../../../tests/dev-nodes-browser.mjs)覆盖真实回环 TLS、双端登录、配对、显示双方权限、重启、CLI 会话列表和撤销。指定浏览器依赖的方法见[脚本指南](../../../../scripts/README.md)。
- [跨节点对话测试](../../../../internal/app/peer_chat_test.go)通过两套独立服务和可控的模型响应验证直聊、权限变更、结果乱序、最终消息选择及去重。[权限测试](../../../../internal/workspace/peer_policy_test.go)验证受管记忆和普通文件之间的区别。
- [真实 OpenClaw 记忆测试](../../../../internal/executor/conversation_peer_memory_test.go)需要将 `ASTERHAND_CHAT_RUNTIME` 设为 `1`，并将 `ASTERHAND_CHAT_NODE` 和 `ASTERHAND_CHAT_ENTRY` 指向锁定运行包的 Node 可执行文件和 OpenClaw 入口。运行 `go test ./internal/executor -run '^TestNativePeerMemoryAcrossChats$' -count=1`。本地模拟模型在不同原生会话中分别请求写入和检索学习记录，此项只验证实际运行时的读写能力。自然学习与主动回信按[人工验收](../../../testing/acceptance.md)单独判断。
- [编程智能体配置与写入互斥](../local-node-instances/plan.md)使用独立测试组同时启用同一客户端，验证重复确认、授权与注册隔离、写冲突、重启后核对和解除占用。
- [快捷输入切换](../../../../tests/chat-peer.test.mjs)和[宿主重建](../../../../tests/chat-node-recovery.test.mjs)检查目标固定、离线重连、草稿和迟到的响应。跨设备验收还需覆盖防火墙、用户实际 Tailnet、模型、命令和真实 Worker。

## 规模

协议、发现、授权、聊天接入和界面按职责分别维护。中英文词表由既有 manifest 统一生成客户端副本，生成文件不计入手写代码规模。手写文件超过 800 行的评估如下。

- `chat-ui.mjs` 约 860 行。`chatPanel` 是组装面板的长闭包，内部函数共同管理当前目标、请求版本、输入焦点和宿主销毁。连接、队列、图片、结果及消息合并分别由独立模块处理。保留单一的状态归属，方便在切换和恢复时一起作废旧请求，避免多个控制器分别维护当前目标。通过迟到响应、窗口重建和提交顺序用例约束行为。
- `workers/policy.go` 约 980 行，命令分词、工作目录和目标判定在同一调用链中，拆开会增加各处解释路径的差异。`platform/sandbox/pathguard.go` 约 840 行，保留归一化与目录授权的关联判断。共同使用的目录规则在 `platform/privatedirs` 中维护，两端分别验证具体操作。
- `harnesses/service.go` 约 930 行，保留配置版本、持久化与状态通知的先后顺序。跨进程互斥由独立的 `devnodes` 包处理。验证范围见[实例计划](../local-node-instances/plan.md)。
