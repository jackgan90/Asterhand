# Antigravity App 协作面板原型验证方案与实测结论

本页是 [Antigravity App 调用 Codex CLI](plan.md) 的开发前置实验记录。依据[桌面 Harness 原生协作总计划](../desktop-harness-collaboration/plan.md)和[协作视图决策](../../../automation/adr/007-desktop-harness-panels.md)，在修改产品代码前，先通过独立的零依赖模拟 stdio MCP Apps 服务，在真实 Windows Antigravity Desktop App 中验证宿主载体、入口、自动打开、对话归属、并发刷新、主题融合与原生表单审批能力。

## 实测结论摘要

在 Windows 本机真实 Antigravity Desktop App 中，临时注册独立的模拟 stdio MCP 服务（写入用户级 `~/.gemini/config/mcp_config.json` 后热刷新，验证完毕立即移除）完成了 AP1 至 AP5 实测：

1. **普通 `mcp_config.json` 直接支持 `aux_pane`，无需独立插件目录（AP1 通过）**。Antigravity 发起握手时先探测 `server/discover`，回落 `initialize`（协议版本 `2025-11-25`），客户端能力完整携带：
   - `io.modelcontextprotocol/ui`（`mimeTypes: ["text/html;profile=mcp-app"]`）
   - `com.google.antigravity/ui`（`entrypoints: ["aux_pane", "global", "file"]`、`tabKeys: ["resourceUri"]`）
   - `elicitation`（`form: {}`、`url: {}`）
   现有受管入口 `asterhand-mcp.exe --caller antigravity` 可直接复用，不引入额外插件目录、市场依赖或独立安装步骤。
2. **零依赖桥、侧栏入口与宿主主题原生融合（AP1 通过）**。沿用 [desktop-panel-bridge-mcp.mjs](../../../../web/panel/desktop-panel-bridge-mcp.mjs) 的 `ui/initialize`（`protocolVersion: "2026-01-26"`）直接握手成功；宿主一次性下发 31 个标准 SEP-1865 CSS 主题变量（`--color-background-*`、`--color-text-*`、`--color-border-*`、`--color-ring-*`、`--font-sans`），面板自动贴合 Antigravity 外观；`hideFloatingComposer: true` 保证侧栏底部输入区不被宿主悬浮输入框遮挡；手动入口位于右侧面板的 **Plugins** 子菜单，共用同一 `resourceUri` 的入口自动复用单个侧栏标签页；`visibility: ["app"]` 的工具对模型隐藏且仍出现在 `Plugins` 菜单中。
3. **自动打开侧栏须走工具定义 `aux_pane` 入口（AP2 锁定路径 B）**。实测对照两种触发路径：
   - **路径 A（未生效）**：普通模型工具不在 `tools/list` 定义上声明 UI，仅在 `CallToolResult._meta.ui.resourceUri` 动态返回资源地址——Antigravity 不自动弹出侧栏，也不渲染内联卡片。
   - **路径 B（生效）**：工具定义声明 `_meta.ui.resourceUri`、`visibility: ["model", "app"]` 与 `_meta["com.google.antigravity/ui"].entrypoints = [{type: "aux_pane", title: "Asterhand", hideFloatingComposer: true}]`，模型调用该只读空参入口时，Antigravity **自动弹出右侧侧栏标签页且不渲染内联卡片**；用户关闭后可随时从右侧 `Plugins` 菜单手动空参重开。
4. **对话归属元数据键名为 `antigravity.google/conversation_id`（AP3 关键发现）**。抓包核实以下三类调用均稳定携带同一对话 UUID：
   - 模型调用普通工具与 `aux_pane` 入口；
   - 用户从右侧 `Plugins` 菜单手动打开；
   - 侧栏 iframe 经 `tools/call` 发起的读/写回调。
   现有 [source_hint.go](../../../../internal/automation/source_hint.go) 此前仅检查 `conversationId`，须调整为优先提取 `antigravity.google/conversation_id` 并保留 `conversationId` 兼容回退，继续禁止读取进程级环境变量。
5. **主控阻塞等待期间侧栏轮询完全非阻塞（AP4 通过）**。在主控调用 5 秒阻塞等待工具期间，侧栏每秒自动轮询的 5 次只读回调全部并发即时返回（实测单次往返约 2–16 ms），底栏中文输入法与 Enter 发送正常。
6. **宿主不支持侧栏回调触发原生人工审批表单（AP5 明确边界）**。尽管 Antigravity 握手声明了 `elicitation.form`，但侧栏回调向宿主发出 `elicitation/create` 必选枚举表单后，宿主在 **1 毫秒内**未展示任何界面即自动返回 `{"action": "cancel"}`。依据 [ADR-007](../../../automation/adr/007-desktop-harness-panels.md) 决策 5 与 [ADR-008](../../../automation/adr/008-codex-desktop-approval.md)，Antigravity 宿主禁止挂载 `panel_review`，权限审批保留在 Asterhand 右下角浮窗与 Web「编程协作者」，且不得对审批项引入无谓的 6 秒浮窗延迟。

## 实验矩阵与状态

| 实验 | 验证目标 | 结论与状态 |
|---|---|---|
| AP1 · 载体、入口与主题 | 验证 `~/.gemini/config/mcp_config.json` stdio 直连能否注册 `aux_pane`、完成零依赖桥握手、接收 `styles.variables` 与 `hideFloatingComposer` | **passed**（`mcp_config.json` 直连可行，31 个主题变量生效，`visibility:["app"]` 对模型隐藏且可进 `Plugins` 菜单） |
| AP2 · 首次自动打开 | 对比结果级 `_meta.ui.resourceUri`（路径 A）与工具定义 `aux_pane` 只读入口（路径 B）在侧栏关闭态下的自动弹出表现 | **passed**（路径 A 无效，路径 B 自动弹出右侧标签页且无内联卡片） |
| AP3 · 对话归属传递 | 核对模型调用、手动打开、iframe 读/写三类请求中的 `_meta` 键名与一致性 | **passed**（三类请求统一携带 `antigravity.google/conversation_id`；跨双对话实机隔离纳入最终桌面验收） |
| AP4 · 独立非阻塞刷新 | 验证主控长阻塞等待期间 iframe 持续轮询与写入是否并发返回，以及中文 IME 输入 | **passed**（5s 阻塞期 5/5 并发读通过，RTT 2–16ms，中文输入提交正常） |
| AP5 · 原生审批表单 | 验证侧栏 `tools/call` 内发出 `elicitation/create` 能否弹出必须人工点击的原生表单 | **passed（确认不支持）**（宿主 1ms 内自动返回 `cancel`，产品设计显式禁用 Antigravity 表单审批并零延迟弹浮窗） |
| AP6 · CLI 隔离与真实 Codex 联调 | 验证无 UI 连接（交互式 CLI / 受管 Worker）隔离、Go SDK `server/discover` 握手行为及真实 `codex app-server` 端到端协作 | **passed**（已完成本机 Windows 真实 Antigravity App × Codex CLI 端到端与 Codex Desktop 回归验收，含热开启与停用清屏闭环） |

## 对正式实现的关键约束

1. **宿主能力门禁不能仅看客户端 `elicitation` 握手**：`panelHostProfile` 必须显式配置 `AllowApprovalForms`（Codex 为 `true`，Antigravity 为 `false`），避免宿主声明 `elicitation` 却静默取消时误暴露失效审批按钮或抑制浮窗。
2. **保持交互式 `agy` CLI 零侵入**：由于 Antigravity 路径 B 要求 `panel_open` 对模型可见（`visibility: ["model", "app"]`），`panelHostProfile` 必须区分 `ListEntryWithoutUICapability`（Codex 为 `true`，Antigravity 为 `false`），确保未声明 `io.modelcontextprotocol/ui` 的终端 CLI 看不到任何面板工具。
3. **验证 Go SDK v1.7.0 `server/discover` 路径**：原型使用纯 Node.js 拒绝 `server/discover` 并触发 `initialize`；正式 `asterhand-mcp.exe` 使用 Go SDK v1.7.0，须在单元测试与真实 Antigravity App 中核验 `server/discover` 与 `initialize` 下 UI 能力探测与 `tools/list_changed` 热同步的一致性。
4. **生命周期无 `ui/resource-teardown`**：Antigravity 关闭或重载面板时不发送 teardown 通知并直接中止在途请求，前端沿用既有无状态节点持久化与 `pagehide` 清理，不依赖 teardown 回调或浏览器本地存储。
