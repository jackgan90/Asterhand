# 离线配对节点历史拉取与侧栏交互优化

## 基本信息

- 功能名称：`offline-peer-history-ux`
- 目标与用户价值：多设备个人助手场景下，另一台配对设备关机或休眠是常态。此前每次打开或唤起聊天窗口，侧栏顶部都会反复插入“正在读取 / 暂时无法读取”横幅与整行大号“重试”按钮，并向离线 Tailscale 节点发起最长 20–25 秒超时拨号。本次改为后端离线快判、前后端共享节点可达性与冷却退避、窗口恢复后台静默刷新，并将离线状态收口为侧栏底部的极简单行脚标与小号刷新图标，消除干扰与布局跳动。
- 状态及实施授权范围：已完成实现、工程验证与本机用户验收。
- 关联需求 ID：`WEB-CHAT-03`、`WEB-CHAT-04`、`WEB-CHAT-15`、`WEB-UX-01`、`WEB-UX-04`、`WEB-UX-07`、`AST-PEER-01`、`AST-PEER-02`、`AST-PEER-05`。
- 相关领域文档：[持续会话设计](../../../assistant/conversations.md)、[Web 设计](../../../web/design.md)、[Web 需求](../../../web/requirements.md)、[聊天历史内存缓存计划](../chat-history-cache/plan.md)。
- ADR：无新增架构决策（沿用 [ADR-AST-005](../../../assistant/adr/005-conversation-runtime-and-transport-boundaries.md) 与 [ADR-AST-021](../../../assistant/adr/021-conversation-workspace.md)）。

## 范围

- 本次实现：
  1. **后端可达性快判与只读提示**：
     - 在 [devices.go](../../../../internal/network/devices.go) 与 [tailscale.go](../../../../internal/network/tailscale.go) 暴露基于已有 2 秒 Tailscale 状态缓存的 `EndpointReachability` 查询，零额外对端网络拨号；回环/开发模式返回未知。
     - 在 [peer.go](../../../../internal/peer/peer.go) 为 `Manager` 增加内存态近期传输观测与 `ReachableHint(ctx, p)`（优先读取网络层 `Online == false`，其次复核 60 秒内最近一次对端调用成败；父 context 取消不误标离线）。
     - 在本地专用 [NodeChoice](../../../../internal/conversation/wire/protocol.go) 增加可选字段 `reachable`（`"online"` / `"offline"`，缺省表示未知；不进入跨节点 `PeerResponse` 白名单，不影响权限判断），由 [peer_chat.go](../../../../internal/app/peer_chat.go) 本地 `hello` 响应在有界超时内填充。
  2. **前端共享节点可达性、退避与静默刷新**：
     - 在 [chat-participants.mjs](../../../../internal/quickinput/assets/chat-participants.mjs) 集中维护每个远端节点的在线/离线/无权限状态、Tailnet 离线提示与共享指数退避冷却（6s → 12s → 24s → 48s）。
     - [chat-history-list.mjs](../../../../internal/quickinput/assets/chat-history-list.mjs) 窗口隐藏再唤起时对已有列表改为后台静默刷新，不清空条目、不顶出加载提示、不重置滚动位置；被动打开或筛选跳过冷却期内或网络提示离线的节点；同一节点下多个角色按节点串行探测并在首条不可达时短路其余角色；区分离线（`unavailable`）、无权限（`forbidden`，不展示重试）与本机读取失败（真故障错误态）。
     - [chat-unread.mjs](../../../../internal/quickinput/assets/chat-unread.mjs) 复用同一节点可达性状态：对网络提示离线的节点定期经轻量本地目录查询感知上线，避免每轮 25 秒超时阻塞；对其他离线节点沿用指数退避 `inbox` 探测，一旦上线自动静默刷新侧栏列表并清除底部离线脚标；对无权限节点停止重复轮询。
     - [chat-navigation.mjs](../../../../internal/quickinput/assets/chat-navigation.mjs) 的 `@` 与新对话选择器跳过已知离线节点的近期话题预拉取，并对离线设备展示轻量离线标识而不阻止选择。
  3. **侧栏方案 A 低打扰交互（底部极简单行脚标）**：
     - 将 `#chat-list-status` 与 `#chat-list-retry` 从顶部 `#chat-filters` 移至侧栏最底部独立容器 `#chat-list-footer`，顶部搜索与筛选区不再插入横幅或大按钮。
     - 默认“全部”视图下仅远端离线时，底栏展示单行低对比度脚标（单节点 `{node} 离线`，多节点 `{count} 台设备离线` 并于悬停列出完整设备名）及右侧小号刷新图标按钮（刷新中原地旋转，尊重减少动态效果设置）；全部在线且空闲时底栏隐藏。
     - 用户主动筛选该离线节点或角色时，保留本机入站共享或缓存条目并展示语境化底栏提示（`仅本机记录` / `显示上次缓存`）；结果为空时在列表空态温和提示 `{node} 当前不在线`（或无权限说明），并允许通过刷新按钮跳过冷却主动复查。
     - 筛选下拉框中的离线参与设备标注 `（离线）`，方便识别。
- 明确非目标：
  - 不持久化远端聊天正文到本地数据库，不新增离线发送队列。
  - 不改变现有 `PeerRequest` / `PeerResponse` 跨节点协议与 CLI/MCP 公共操作契约。
  - 手动点击刷新、打开远端话题或发送消息时不因 Tailscale 缓存提示而硬拦截真实连接。
- 验收用例及预期可见结果：
  1. 配对节点离线时打开会话列表，本机对话直接紧贴筛选区显示，顶部无提示文字与大号“重试”按钮；侧栏底部显示单行弱化离线脚标与小刷新图标。
  2. 反复隐藏再呼出窗口，不向冷却中或 Tailscale 标记离线的节点发无效请求，列表零闪烁、零跳动。
  3. 主动点击底栏刷新图标，忽略冷却立刻重查并原地轻转；对端上线后（手动或后台自动探测）会话无缝合入，底栏自动隐藏。
  4. 筛选离线节点时保留本机往来/缓存并给出对应说明；筛选结果为空时展示清晰离线空态而非空白。
  5. 对方关闭聊天权限时不再显示无效“重试”；本机列表故障时底栏仍以错误色清晰告警并支持重试。
  6. 中英文双语及星核/霜蓝双主题切换无损更新文案与样式。

## 实施与文档同步

- 实施步骤：
  1. 编写本计划并同步 [持续会话设计](../../../assistant/conversations.md)、[Web 设计](../../../web/design.md) 与 [文档导航](../../../README.md)。
  2. 实现 `internal/network`、`internal/peer`、`internal/conversation/wire` 与 `internal/app/peer_chat.go` 的离线快判与单测。
  3. 重构 `internal/quickinput/assets/` 前端模块、HTML/CSS 布局与中英双语词表，补充 JSDoc 静态类型标注及前端单元测试。
  4. 运行 Go 测试/vet、前端单测、`npm run typecheck`、`scripts/check-i18n.ps1` 与链接检查。
- 必须更新的领域文档及实质内容：
  - [持续会话设计](../../../assistant/conversations.md)：补充侧栏底栏离线呈现、窗口恢复静默刷新、节点级可达性与冷却共享、多角色短路及 `hello.nodes[].reachable` 只读提示语义。
  - [Web 设计](../../../web/design.md)：更新快捷输入侧栏底栏状态脚标、小号刷新图标、筛选离线标识及错误分级交互。
  - [文档导航](../../../README.md)：登记本功能计划入口。
- 自动化覆盖说明：本次为桌面快捷输入侧栏展示优化与本地 `hello` 响应只读提示补充，不新增或改变公共 CLI/MCP 业务操作，[日常操作覆盖清单](../../../automation/coverage.md) 既有契约保持不变。

## 规模与拆分评估

- 所有修改后的手写文件均低于 800 物理行（最大为 `chat-ui.mjs` 708 行、`chat-history-list.mjs` 590 行、`peer.go` 558 行、`chat.css` 530 行、`protocol.go` 484 行），无需触发超限拆分确认。
- 节点可达性逻辑内聚于 `chat-participants.mjs` 中的独立辅助状态（按节点 ID 索引），避免在 `chat-history-list.mjs`、`chat-unread.mjs`、`chat-navigation.mjs` 间复制状态或引入全局单例。

## 验证与维护

- 仓库测试与守卫命令：
  - `node ./scripts/sync-i18n.mjs`
  - `pwsh -NoProfile -File ./scripts/check-i18n.ps1`
  - `npm run typecheck`
  - `node --test "tests/chat-*.test.mjs"`
  - `go test ./internal/network/... ./internal/peer/... ./internal/conversation/... ./internal/app ./internal/quickinput/... ./internal/archcheck/...`
  - `go vet ./internal/network/... ./internal/peer/... ./internal/conversation/... ./internal/app ./internal/quickinput/...`
- 支持与验收边界：已覆盖 Windows 快捷输入本机与离线配对节点实机验收及自动化单测；跨平台（macOS/Linux）客户端支持边界沿用[平台矩阵](../../../testing/platforms.md)。
