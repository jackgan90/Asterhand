# ADR-AST-014：持续会话延迟创建、空会话过滤与路径 A 后台标题总结

- 状态：accepted（架构决策已采用；工程验证与产品验收状态见功能计划）
- 日期：2026-12-06
- 所属领域与需求：助手 `AST-CHAT-02`、`AST-CHAT-11`；Web `WEB-CHAT-04`、`WEB-CHAT-17`；自动化 `AST-AUTO-01`；功能计划[聊天历史延迟创建、空对话过滤与两阶段标题生成](../../development/features/chat-history-titles-and-empty-filtering/plan.md)。
- 关联与演进：[ADR-AST-005](005-conversation-runtime-and-transport-boundaries.md) 规定首版目录不衍生正文标题、不额外调用模型生成标题。本决策在该边界上作受控演进：允许在目录中保存有界、清洗后的短标题元数据，并在保留零正文副本、零排队文本落盘及运行时隔离原则的前提下引入两阶段标题生成。

## 背景

首版持续聊天接入后暴露两个体验问题：
1. 点击「新对话」会立即向 SQLite 和 OpenClaw 创建一条空会话，即使用户未发送任何消息，这些空对话也会长期滞留在历史列表中；
2. 历史列表和顶部会话栏仅展示创建时间和 8 位十六进制 ID，无法让用户快速识别对话主题。

同时，产品明确了三项边界：
- 标题必须由模型在后台总结主题（不仅限于截断首句），同时避免在用户刚发出首句时出现空白或原始 ID；
- 存量无标题历史会话不得在只读列表或打开历史时批量调用付费模型；
- 本期不引入手动重命名或删除对话入口。

## 决策

1. **延迟创建为主 + 后端默认过滤兜底**
   - UI 点击「新对话」进入纯本地草稿态（`selected = ""`），通过既有 `select` 操作传空 `conversation_id` 通知输入宿主同步清空 `selected`，直到首次发送通过本地校验才懒创建会话。
   - 会话目录新增 `activity_tracked` 与 `has_activity` 元数据；`list` 与 `conversations_list` 默认仅返回已有持久活动（含兼容存量 `latest_operation != ""`）或当前正在内存队列/活跃轮次中的会话，并保留 `conversations_list(include_empty=true)` 供自动化读取刚创建尚未发送的会话。
2. **两阶段标题与排队正文隔离**
   - `wire.Conversation` 新增可选 `title` 与 `title_source`（`fallback` | `generated`）。
   - 排队期间（未获运行时持久 `accepted` 前）仅在 UI 与内存列表响应副本上呈现首句清洗预览，**不将未获确认的用户正文写入 SQLite**，保持崩溃恢复与去重边界不变。
   - 确认 `accepted` 后写入 `fallback` 标题；首轮回复确认 `completed` 后异步生成 `generated` 标题并锁定（不再随后续追问改写，也不更新 `updated_at`）。
3. **路径 A（适配层无状态轻量总结器）**
   - 在 `internal/conversation` 定义运行时无关的可选能力接口 `TitleSummarizer`，由具体运行时适配器选择实现。
   - 首个实现位于 `internal/executor/conversation_title.go`：复用当前节点配置的模型凭据（按 provider 适配端点），在独立后台请求中以 `stream: false`、`max_tokens: 64`、`thinking: {"type": "disabled"}`、零工具、15 秒超时、最多 2 并发完成标题总结。
   - 该调用完全不经过 OpenClaw session（不在原生历史留下辅助回合或孤儿 session），不占用 `Service.active` 聊天生成槽，不触发完成通知，也不阻塞 `BeginConfiguration` 或 `BeginStop(false)`；失败或无凭据时静默保留 `fallback` 标题。
4. **存量无标题会话只读本地回填**
   - 当用户打开已有会话读取 `history` 时，若会话无标题，仅在本地历史记录中抽取 `fallback` 标题并落盘，不触发模型请求：单页历史直接同步取页内首条可见用户消息（全程无用户消息时兜底取首条可见正文）；若 `has_more` 为真（存在更早页），则立即返回最新页并启动有界后台翻页（最多向前 20 页、10 秒超时、最多 2 并发，遇 `reset` 安全中止且不阻塞设置与退出），定位已扫范围内最早的可见用户消息后一次性保存，同时保留原始 `updated_at`。若用户后续在该会话继续完成一轮回复，再按阶段 2 触发一次模型总结。

## 备选与后果

| 方案 | 收益 | 代价 / 取舍 |
|---|---|---|
| 路径 B：在 OpenClaw Gateway 内建辅助 session 总结 | 不引入 Go 侧独立 provider HTTP 请求 | 需加载插件与引导模板、受 Gateway 冷启动与会话持久化影响、产生垃圾 session 或更高 token 消耗；不采用 |
| 仅前端延迟创建，不做后端过滤 | 改动局限于 UI | 历史库中已存在的空会话及 CLI/首发送前失败的空记录仍会污染列表；与前端方案组合使用 |
| 打开列表时为存量会话批量调用模型 | 旧记录立刻都有模型标题 | 违反只读操作不触发模型计费原则，列表打开出现延迟和额度突增；改为打开单条时本地回填 |

代价：新增 `TitleSummarizer` 在 `internal/executor` 中直接适配 DeepSeek 官方 OpenAI 兼容端点，未来新增其他 LLM provider 时需在 `titleProviderEndpoint` 中同步补充对应端点映射或由新 harness 适配器实现 `TitleSummarizer`。
