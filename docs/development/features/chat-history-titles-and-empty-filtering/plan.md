# 聊天历史延迟创建、空对话过滤与两阶段标题生成

## 基本信息

- 状态：已完成实现、工程验证、独立 Codex 审查修复与本机用户验收。
- 目标：
  1. 点击「新对话」进入纯本地草稿态（`selected = ""`），不写入会话目录、不向 OpenClaw 创建孤儿 session；仅在首次发送时懒创建，同时由后端 `list` / `conversations_list` 默认过滤无实际消息或仅失败前拒绝的空对话。
  2. 以人类可读标题替代历史列表与顶部会话栏中的十六进制会话 ID：发送首条消息时即时生成本地清洗摘要（未获运行时持久接收前仅存 RAM 预览），首轮回复完成后通过路径 A（适配层复用节点模型凭据发出的无状态、零工具轻量 HTTP 请求）在后台异步总结精炼标题并落盘。
  3. 存量无标题历史会话在只读打开历史时自动从首条可见用户消息本地回填标题（零模型调用）；后续在该会话完成新回复时补做一次后台模型总结。
  4. 本期不增加手动重命名或删除对话入口。
- 关联需求：`AST-CHAT-02`、`AST-CHAT-11`、`WEB-CHAT-04`、`WEB-CHAT-17`、`AST-AUTO-01`。
- 架构决策：[ADR-AST-014](../../../assistant/adr/014-chat-history-lazy-creation-and-titles.md)。

| 领域 | 权威需求 | 权威设计 | 本次实质内容 |
|---|---|---|---|
| 助手 | [AST-CHAT-02、AST-CHAT-11](../../../assistant/requirements.md) | [持续会话设计](../../../assistant/conversations.md) | 空 `conversation_id` 的 `select`、目录活动标记与过滤、`TitleSummarizer` 契约、路径 A 总结器与旧会话本地回填 |
| Web / 桌面 UI | [WEB-CHAT-04、WEB-CHAT-17](../../../web/requirements.md) | [Web 设计](../../../web/design.md) | 延迟新建草稿态、历史列表单行标题与时间布局、当前会话高亮、按钮二次收起与后台标题轮询刷新 |
| 自动化、CLI 与 MCP | [自动化需求](../../../automation/requirements.md) | [覆盖清单](../../../automation/coverage.md) | `Conversation.title` / `title_source` 透出、`conversations_list` 默认过滤空会话并新增可选 `include_empty` |

## 设计摘要

1. **空对话治理（前端延迟创建 + 后端过滤兜底）**
   - 前端点击「新对话」立即固定显式目标意图并进入本地草稿态（`selected = ""`、`inNewDraft = true`），通知主进程 `chatController` 清空 `selected` 并以 `selection_cleared` 区分“显式清空”与“初始未恢复”，在初始连接未完成或宿主重建时均不跳回旧会话，也不调用 `create` / `prepare`。
   - 目录记录 `conversationRecord` 新增 `activity_tracked` 与 `has_activity`；新创建会话初始为 `has_activity = false`，在原生运行时持久接受或进入 `unknown` 待核对后置为 `true`；启动恢复根据既有 `chat-turn` 与已结算 `chat-intent` 过滤存量仅被拒绝的空会话。`list` 与 `conversations_list`（`include_empty = false` 默认）只返回有活动或在队列/活跃轮次中的会话，`conversations_list` 同时按 44 KiB 响应字节预算在最后已处理 `rowid` 连续分页以避免 200 条带标题列表超出 64 KiB 上限。
2. **两阶段渐进标题**
- 阶段 1（即时占位）：首条用户消息点击发送时，前端按操作身份生成本地预览，明确拒绝即清除且重试时更新预览；后端按 `operation_id` 缓存待确认用户正文并在明确拒绝时立即清除，仅当对应操作为会话首条候选消息且确认 `accepted`（或读取已落盘历史）后写入 `FallbackTitle`（`title_source = "fallback"`），存量无标题会话续聊不抢占开场标题，严格遵守排队正文未获原生接收前不落盘 SQLite 的约束。
- 阶段 2（模型异步总结）：`reconcile` 首次观测到轮次变为 `accepted + completed` 且 `title_source != "generated"` 时，在独立后台 goroutine 中调用可选 `conversation.TitleSummarizer`（`internal/executor` 路径 A 实现：复用节点模型凭据、禁用 DeepSeek V4 thinking、`stream: false`、`max_tokens: 64`、15s 超时、零工具、最多 2 并发加按会话去重有界等待队列；按同轮次配对提取问答并在多页老会话续聊时按最早消息 ID 锚点复用开场用户主题，遇游标 `reset` 放弃总结不覆盖已有标题），清洗后原子更新 `title` 与 `title_source = "generated"`，不修改 `updated_at`，也不阻塞 `BeginConfiguration` / `BeginStop(false)`。前端统一从提交、队列快进、对账与历史终态触发，并依据响应中的瞬态 `title_pending` 字段继续刷新至任务结束（同时支持隐藏后恢复）。
3. **存量会话只读回填**
   - 打开旧会话读取 `history` 时，若会话尚无标题则零模型调用地在本地回填 `FallbackTitle`：单页会话直接同步取页内首条可见用户消息（无用户消息时兜底取首条可见正文）；存在更早页（`has_more`）的多页长对话先立即返回最新页不阻塞打开，同时在后台异步有界向前翻页（最多 20 页、10 秒超时、最多 2 并发加按会话去重有界待处理队列，遇 `reset` 丢弃失效结果并安全停止且不改变 `updated_at`）定位最早可见用户消息并一次性保存，前端通过有限次只读 `select` 刷新无缝更新顶部栏和列表缓存。若用户后续在该会话继续完成一轮对话，再触发后台模型总结升级为 `generated`。

## 文件与函数规模评估

- 会话服务按[标题清洗与采样](../../../../internal/conversation/title_text.go)、[会话活动与列表](../../../../internal/conversation/conversation_activity.go)、[旧会话回填](../../../../internal/conversation/title_backfill.go)和[后台总结调度](../../../../internal/conversation/title.go)组织。运行时提供[路径 A 总结器](../../../../internal/executor/conversation_title.go)，界面使用[历史列表与标题栏视图](../../../../internal/quickinput/assets/chat-history-view.mjs)。
- `chatPanel` 保留选择和发送状态，[历史列表](../../../../internal/quickinput/assets/chat-history-list.mjs)管理打开、关闭和分页，[标题刷新](../../../../internal/quickinput/assets/chat-title-refresh.mjs)管理本地预览与后台重试。[标题与列表测试](../../../../tests/chat-title.test.mjs)覆盖迟到响应、切换与恢复。

## 验收条件与验证入口

1. **延迟新建与空对话过滤**：连续点击「新对话」不触发 `create`/`prepare`，重启或刷新历史列表不出现空会话；仅排队未接收时可见且 SQLite 不含未接收正文；首条发送被拒绝后空会话不留在默认历史列表；`conversations_list(include_empty=true)` 可见显式创建的空会话。
2. **两阶段标题与路径 A 隔离**：首条发送后顶部栏与列表立即显示清洗后的用户首句摘要；首轮回复完成后异步更新为模型总结标题且不改变列表排序时间；总结失败或无凭据时静默保留占位标题，不阻塞设置修改与节点退出；DeepSeek V4 请求显式设置 `thinking: {"type": "disabled"}` 且无工具列表，不写入 OpenClaw transcript。
3. **旧会话回填与切换续聊**：无标题旧会话（含多页及首屏被工具调用或后续轮次占满的长对话）在只读打开 `history` 后自动展示最早用户消息回填的本地标题（前端自动刷新无需手动翻页到开头），且全程零模型调用、不改变 `updated_at`；切回旧会话继续发送保持对应 OpenClaw `sessionKey` 续聊；含未发送草稿切回「新对话」或从重建宿主恢复时保持草稿与目标。
4. **自动化与静态守卫**：
   - `node ./scripts/sync-i18n.mjs`
   - `pwsh -NoProfile -File ./scripts/check-i18n.ps1`
   - `go test ./...`
   - `go vet ./...`
   - `$uiTests = Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File; node --test $uiTests.FullName`
   - 专项集成与真机桌面测试（`TestNativeConversation*`、`TestNativeChatPanelWorkflow`、真机模型与中文 IME 验收）按既有环境条件独立记录。
