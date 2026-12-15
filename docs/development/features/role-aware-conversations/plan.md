# 角色寻址与共享会话

## 目标与范围

落实 [NODE-CHAT-01–03](../../../node/requirements.md)、[AST-CHAT-06、AST-PEER-01–05](../../../assistant/requirements.md) 与 [AUTO-PEER-01](../../../automation/requirements.md)。A、B 两端从与对方相关的记录找到同一段对话，发送前能确认发言来源、负责回复的角色和可见范围。设备保管授权与执行，角色承载人格与记忆，会话固定回复目标。实现范围限于稳定的默认角色，不开放第二个运行中角色、角色编辑、独立模型配置、跨角色调度或记忆迁移。

## 开发顺序

1. [节点与协议](../../../node/design.md) 保留现有目标、会话 ID 和配对归属。集中解析默认角色，提供角色目录。会话记录来源，消息按真实轮次标注用户、助手、委派及自动化。历史不明的来源不冒认当前用户。
2. [会话与交互](../../../assistant/conversations.md) 共用本机和远端时间线，历史可按节点关系与角色查找，反向对话保持独立。打开收到的共享会话默认查看和审批，明确加入后才能在其中发言。仅本机新建、离线恢复、草稿和跨目标切换有独立验收。
3. [人工审批与活动](../../../testing/acceptance.md) 独立于当前选择。待审批可直达原会话，撤权、处理和超时后移除。空闲窗口也要发现其他入口发起的短轮次，更新可见会话，不抢占焦点或重发。
4. [自动化](../../../automation/design.md) 保持旧参数兼容，CLI/MCP 同源提供角色、来源、共享范围与明确加入参数。审批决定限于[获准的人工界面](../conversation-workspace/plan.md)，自动化无权批准。
5. 修正模型配置变化引起的连接误报、委派提示与实际工具差异和配对刷新跳动。统一 [OpenClaw 运行时](../../../assistant/runtime-capabilities.md) 适配中的默认身份映射。多角色并行、Gateway 资源测量和角色管理另行设计。

## 验证与验收

- 运行 `go test -count=1 ./...`、`go vet ./...`、`node --test "tests/*.test.mjs"` 以及[双节点脚本](../../../../scripts/test-dev-nodes.ps1)。验证同一配对两端可发现、不同配对互不可见、原发起者显示、默认只读、明确加入、角色校验、断线和撤权。用两个模拟角色验证同节点不同会话目标不会混用，实际运行只支持默认角色。
- 在 A 发起面向 B 的对话，B 保持另一段草稿，进入通知并处理审批，返回原草稿。在 B 加入后发言，A 读到 B 的来源。B 从“新对话”选择本机助手，A 看不到这段本机记录。B 撤销后旧会话不转给重配的 A。检查模型切换、配对刷新和受限工具提示。
- 真实模型、桌面通知与跨机验收按[人工验收](../../../testing/acceptance.md)独立进行。
- 设置 `ASTERHAND_PLAYWRIGHT_MODULE` 指向 Playwright 入口，`ASTERHAND_BROWSER_EXECUTABLE` 指向 Edge，运行 `node tests/chat-participants-browser.mjs`，以模拟桌面桥加载实际聊天页面，覆盖中英文、标准和窄窗口、来往记录、加入与权限变化。该验证独立于系统托盘及真实模型验收。
- 设置 `ASTERHAND_CHAT_RUNTIME=1`、`ASTERHAND_CHAT_NODE` 和 `ASTERHAND_CHAT_ENTRY` 指向锁定运行时后，运行 `go test -count=1 ./internal/executor -run 'TestNativePeerMemoryAcrossChats|TestNativeDelegationPrompt'`。使用本地模型夹具验证历史作者关联、记忆和委派轮次的能力提示。

## 实现边界与维护

[架构决策](../../../assistant/adr/020-role-and-conversation-identity.md)说明角色接口的扩展方向。默认角色之外的路由在所有公开入口拒绝。保留原配对、旧会话与原生会话键，通过原轮次索引推导显示身份。不同调用者读取历史不触发正文迁移、跨节点同步或模型调用。

- `chat-ui.mjs` 超过 800 行。`chatPanel` 仍以同一闭包协调编辑器、草稿、选择序号、异步回执与窗口生命周期。此次将作者、共享提示、历史筛选和审批入口分别放到可独立验证的模块，避免保留第二份可变选择状态。`chatImages`、`conversationClient`、`createHistoryList` 和 `chatAttention` 分别保存单个视图的上传、请求、分页与通知状态，内部回调共享取消条件和视图版本。`nodePairing` 的请求、候选列表和对照码同样共用弹窗生命周期。上述闭包按业务职责验证，不按回调行数拆成跨模块状态。
- `Service.Call` 和 `readOrCancel` 集中执行协议分派、能力校验、统一返回投影与错误处理。`reserve` 和 `reconcile` 各自保证准入或原轮次对账中的锁和落盘顺序。`peersAPI` 保留权限更新与通知的先后关系。`chatController.decorate` 和 `hostipc.Message.Validate` 分别集中核对收据与封闭消息字段，避免分支漏判。身份索引、实时版本及审批查询已独立验证。
- 原生 Gateway、长轮次审批与界面夹具中的较长测试保留完整准备、等待、断言和清理顺序。两个 `i18n-catalog.mjs` 是词表生成物，由同步脚本维护。
