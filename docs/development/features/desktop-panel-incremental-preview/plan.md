# 桌面协作面板增量实时预览同步

## 基本信息

- **功能名称**：`desktop-panel-incremental-preview`
- **目标与用户价值**：解除桌面协作侧栏（Codex Desktop 与 Antigravity App）运行中实时预览的 `16 KiB` 硬截断上限，将实时预览由“每次轮询全量重传”升级为“三方能力协商 + 段代次与 UTF-8 字节偏移游标的增量同步 + 本地缓冲”，使长篇中文/代码审查在生成期间即可完整流式展示，同时显著降低 450ms 活跃轮询及折叠轮次的跨进程 JSON 传输开销。
- **状态及实施授权范围**：已完成计划共识、实现、领域文档同步、工程验证（含真实 Edge + Playwright 浏览器回归）与只读 Reviewer 代码审查收敛，待宿主实机用户验收；本地提交、推送与发布不在本次授权范围内。
- **关联 Rxx / Cxx / 领域需求 ID**：[全局需求](../../../overview/requirements.md) R10、C06；[Web 需求](../../../web/requirements.md) WEB-HARNESS-09；[自动化需求](../../../automation/requirements.md) AUTO-HARNESS-10。
- **相关领域 requirements / design 链接**：
  - [Web 需求（WEB-HARNESS-09）](../../../web/requirements.md)
  - [Web 设计（桌面协作面板）](../../../web/design.md#桌面协作面板codex-desktop-与-antigravity-app)
  - [自动化设计（桌面面板局部视图与预算）](../../../automation/design.md)
  - [自动化覆盖清单](../../../automation/coverage.md)
- **ADR**：延续 [ADR-007 桌面协作面板与主控共用 Worker 服务](../../../automation/adr/007-desktop-harness-panels.md)，不新增或替代既有架构决策。

## 范围

### 本次实现

1. **三方跨版本能力协商（页面 / 驻留 MCP / 节点）**
   - 节点侧 `panelWorkers`（`panel_open` 与 `panel_read(action="workers")`）在返回对象顶层增加布尔能力标志 `preview_incremental: true`。
   - MCP 侧 `PanelHostInfo`（附加于 `panel_open` 与 `panel_read(action="workers")` 的 `host` 对象）增加布尔能力标志 `preview_incremental: true`。
   - 前端仅在同时观测到节点与 MCP 均声明 `preview_incremental === true`（`supportsIncrementalPreview()`）时才启用增量协议并在 `detail` 请求中携带新字段；任意一方为旧版（或单测 mock 未声明）时，前端严格**省略** `preview_mode` 与 `preview_cursor`（不传空字符串占位），避开旧 MCP 或旧节点 `Decode[T]`（`DisallowUnknownFields`）的未知字段拒绝。
   - 节点侧在 `preview_mode` 省略时保持**旧版全量快照语义**：从偏移 0 返回并在超出单次响应切片或预算裁剪时显式置 `preview_truncated = true`，确保旧页面不会静默截断。
   - 8 种 `(页面, MCP, 节点)` 版本组合行为表：

     | 页面 | MCP | 节点 | 前端发送 `preview_mode`/`preview_cursor` | 运行行为 |
     |---|---|---|---|---|
     | 新 | 新 | 新 | 是（`"incremental"` 或折叠态 `"skip"`） | 启用完整增量同步与折叠态跳过预览 |
     | 新 | 旧 | 新 | 否（省略） | 旧 MCP 正常放行；新节点按旧快照语义返回并如实标记 `preview_truncated` |
     | 新 | 新 | 旧 | 否（省略） | 旧节点正常放行，无 `invalid_parameters` |
     | 新 | 旧 | 旧 | 否（省略） | 纯旧协议行为 |
     | 旧 | 任意 | 新 | 否（省略） | 新节点按旧快照语义返回，超过单次分片时显式置 `preview_truncated: true` |
     | 旧 | 任意 | 旧 | 否（省略） | 纯旧协议行为 |

2. **服务端实时预览缓冲、段代次游标与状态表（`internal/workers/service_panel_activity.go`、`internal/workers/service_commentary.go`）**
   - 将 `maxPanelPreviewBytes` 由 `16 << 10`（16 KiB）调整为对齐终答落盘上限的 `MaxResultBytes`（`2 << 20`，2 MiB）；受 `MaxActiveTurns`（默认 4）约束，活跃预览有效正文总上界有界。
   - 新增单次响应切片上限 `maxPanelPreviewChunkBytes = 32 << 10`（32 KiB），从 `panelPreview` 仅按需切出当前片段并通过 `strings.Clone` 返回，避免小响应滞留整块大缓冲区。
   - `panelPreview` 增加 `active bool` 与单调递增的 `segmentSeq uint64`，封装 `clear()` 方法统一替换 `service_panel_activity.go` 与 `service_commentary.go` 中的 `*rt.preview = panelPreview{}`。`clear()` 保留 `segmentSeq` 并清空 `active`/`id`/`text`/`revision`/`truncated`；每次新段启动（包括空 `ItemID` 或清空后复用相同 `ItemID`，如 ACP 工具调用前仅输出空白导致 `commentarySeq` 未递增的场景）均分配新 `segmentSeq++`。
   - `PanelActivity` 新增增量协议字段（保留全部既有字段），并严格隔离**增量模式**与**旧快照模式**的对外字段：
     - `PreviewDelta bool`（`json:"preview_delta,omitempty"`）：增量模式下 `true` 表示 `Preview` 为当前活动段的增量后缀、`false`/省略表示替换快照；旧快照模式下恒省略（`false`）。
     - `PreviewCursor string`（`json:"preview_cursor,omitempty"`）：增量模式下为不透明游标 `"<segmentSeq>:<byteOffset>"`（无活动段或跳过预览时为空）；旧快照模式下恒省略（`""`）。
     - `PreviewHasMore bool`（`json:"preview_has_more,omitempty"`）：增量模式下服务端缓冲在 `PreviewCursor` 之后仍有未交付字节时为 `true`；旧快照模式下恒省略（`false`），避免新页面经旧 MCP 访问新节点时被误导隐藏截断提示或陷入快速轮询。
     - `PreviewTruncated bool`（已有字段）：
       - 增量模式（`preview_mode == "incremental"`）：仅当源缓冲真实触及 `MaxResultBytes`（2 MiB）丢弃尾部且本次交付已抵达缓冲末尾（`!PreviewHasMore`）时为 `true`。
       - 旧快照模式（`preview_mode == ""`）：服务端仅在内部保留 `hasMore` 判定，对外输出 `PreviewTruncated = p.truncated || hasMore`，同时保持 `PreviewDelta=false`、`PreviewCursor=""`、`PreviewHasMore=false`。
   - 领域层提供显式选项结构 `PanelActivityOptions`（`AfterCommentarySeq int64`、`PreviewMode string`、`PreviewCursor string`）供 `Service.PanelActivity(turnID string, opts PanelActivityOptions)` 调用，完整覆盖游标状态表：

     | 服务端状态与请求输入 | 服务端返回 | 客户端行为 |
     |---|---|---|
     | `preview_mode == "skip"` | 跳过预览读取：`preview: ""`, `preview_id: ""`, `preview_delta: false`, `preview_cursor: ""`, `preview_has_more: false`, `preview_truncated: false`, `preview_revision: 0`（正常返回旁白） | 仅用于折叠轮次摘要刷新，不推进未展示的预览游标 |
     | 无活动段（未开始 / 已清空 / 已终态） | 空快照：`preview: ""`, `preview_id: ""`, `preview_delta: false`, `preview_cursor: ""`, `preview_has_more: false`, `preview_truncated: false` | 重置本地预览缓冲与游标 |
     | 增量模式且空游标或旧代次（`reqSeg != p.segmentSeq`） | 从 offset 0 切片，`preview_delta: false`，返回新 `preview_cursor: "<seg>:<end>"`（旧代次/节点重启自动自愈） | 替换本地缓冲与游标 |
     | 增量模式且同代次、`offset < total`（对齐 UTF-8 起点） | 切出 `[offset:end]`，`preview_delta: true`，推进 `preview_cursor: "<seg>:<end>"` | 追加增量并更新游标 |
     | 增量模式且同代次、`offset == total`（已追平） | 合法空增量：`preview: ""`, `preview_delta: true`, `preview_cursor: "<seg>:<total>"`, `preview_has_more: false`, `preview_truncated: p.truncated`（不越界调用 `utf8.RuneStart`） | 保留已有本地缓冲与游标 |
     | 增量模式且游标格式非法、`seg <= 0`、`offset < 0`、同代次 `offset > total` 或 `0 < offset < total` 但非 UTF-8 字符起点 | 返回 `invalid_parameters` | 走统一错误上报 |
     | 预算裁至 0 字节（`startOffset < total` 且本响应无预览余量） | `preview: ""`、保留有效 `preview_cursor: "<seg>:<startOffset>"`、`preview_has_more: true`、`preview_truncated: false`（增量模式；旧模式为 `true`），保留本次 `preview_delta` 标志 | 保留有效游标与 `hasMore`；`preview_delta: false` 时先清空旧段文本但保留新段 `id`/`cursor`/`hasMore`，`preview_delta: true` 时保留已累积正文 |

   - `PanelActivity` 持有非导出游标元数据（`previewSegment`、`previewStartOffset`、`previewTotalBytes`、`previewSourceTruncated`、`previewLegacyMode`）并提供 `TrimPreview(maxUTF8Bytes int)`（按原始分片生成裁剪视图时由调用方从原始 `PanelActivity` 拷贝构造候选，避免在已缩短文本上反复裁剪），由领域层独占游标编解码与 UTF-8 边界截断后的状态重算：增量模式下更新 `PreviewCursor`、`PreviewHasMore`、`PreviewTruncated`；旧快照模式（`previewLegacyMode == true`）或无游标合成结构体下保持 `PreviewCursor=""`、`PreviewHasMore=false`、`PreviewDelta=false` 并置 `PreviewTruncated=true`。

3. **面板详情协议校验与旁白优先响应预算（`internal/automation/mcp_panel.go`、`internal/app/automation_panel.go`、`internal/app/automation_panel_view.go`）**
   - `PanelRequest` 新增两个可选字符串字段（`PreviewMode`、`PreviewCursor`）；`panelReadArgs` 使用既有 `OptionalString`（`json:"...,omitempty,omitzero"`）以区分“未提供”与“显式空字符串”：
     - `PreviewMode OptionalString`（`json:"preview_mode,omitempty,omitzero" enum:"incremental,skip"`）
     - `PreviewCursor OptionalString`（`json:"preview_cursor,omitempty,omitzero"`）
   - `decodePanelToolInput` 严格校验（校验后转为 `PanelRequest` 内部普通字符串）：
     - 非 `detail` 动作只要出现 `PreviewMode.Set || PreviewCursor.Set`（含显式 `""`），一律返回 `invalid_parameters`；
     - `PreviewMode.Set` 时值必须为 `"incremental"` 或 `"skip"`（显式 `""` 或非法值返回 `invalid_parameters`）；
     - `PreviewCursor.Set` 时必须同时满足 `PreviewMode.Set && PreviewMode.Value == "incremental"` 且游标值非空（`skip` 模式、省略模式或显式空游标返回 `invalid_parameters`）。
   - `panelDetailView.fitActivity()` 保持整包 `automation.MaxResponse`（64 KiB，留 2 KiB 外层包络即 `budget = 62 KiB`）硬约束，**调整为旁白优先于预览**：
     - 原因：旁白按 `after_commentary_seq` 逐条交付，一旦被截短至 512 字节无法在下一页补回（且 2,048 字节的 `&` 经 Go JSON 转义可达 12,288 字节，旧 4 KiB 预留不足以保住首条完整旁白）；而增量预览可在后续轮询无损续传。
     - 预算顺序：
       1. 先以空 `Preview` 计算基础开销并按序装入完整 `commentaries`（至少保住首条完整旁白；仅当空预览 + 首条旁白仍超 `budget` 时才回退至 512 字节并标记 `c.Truncated = true`）。
       2. 再将剩余预算分配给 `Preview`：始终以原始 `origActivity` 副本为基线，对 UTF-8 字符边界做二分查找并通过 `TrimPreview(bound)` 构造候选整包 DTO，重新序列化完整 `panelDetailView`（包含游标长度与可选字段变化）校验 `serializedJSONBytes(cand) <= budget`，不注入 `"..."`。
       3. 若本响应已被大量旁白/交互占满，则预览安全裁至 0 字节（增量模式下保留起始游标与 `PreviewHasMore = true`、`PreviewTruncated = false`；旧快照或无游标合成结构体标记 `PreviewTruncated = true`），待旁白序号推进后的下一轮自动续传。

4. **前端能力协商、折叠跳过、增量状态机、有界批量追赶与分页滚动交接（`types/workers.d.ts`、`web/panel/desktop-panel-app.mjs`、`web/panel/desktop-panel-state.mjs`、`web/panel/desktop-panel-markdown.mjs`、`web/panel/desktop-panel-turn.mjs`）**
   - `types/workers.d.ts` 同步 `PanelHostInfo.preview_incremental` 与 `PanelActivity` 新增可选字段。
   - `web/panel/desktop-panel-app.mjs`：
     - `panelDirectory.load()` 同步记录节点侧 `preview_incremental`（来自 `workers` 响应顶层），结合 `hostInfo.preview_incremental` 计算 `supportsIncrementalPreview()`；
     - 折叠态最新轮次调用 `read({action: "detail", turn_id: latest.turn_id, ...(supportsIncrementalPreview() ? {preview_mode: "skip"} : {})})`，避免折叠期间重复拉取 32 KiB 首页预览，且不改动该轮次本地已保存的预览游标；展开后从既有游标或 0 无缝续读。
   - `web/panel/desktop-panel-state.mjs` 新增零 DOM 纯状态归约器 `createPreviewSyncState()`：
     - 维护 `id`、`text`、`cursor`、`hasMore`、`truncated`；提供 `nextRequest(incremental)`、`apply(activity, confirmed, incremental)`、`reset()`、`snapshot()`。
     - `nextRequest(false)` 返回 `{}`（不发送任何新字段）；`nextRequest(true)` 返回 `{preview_mode: "incremental", ...(cursor ? {preview_cursor: cursor} : {})}`。
     - `incremental === false`（协商未启用）时强制按旧快照语义归约，清除 `cursor` 与 `hasMore`、直接透传 `preview_truncated`，确保永不因意外增量字段隐藏截断提示或进入追赶轮询；`incremental === true` 时严格按上述状态表处理 `preview_delta: true/false`、空增量、0 字节预算裁剪、换段重置、`confirmed` 重置与旧端无游标兼容。
   - `web/panel/desktop-panel-markdown.mjs` 与 `desktop-panel-turn.mjs` 修复长预览向分页正式答案的横向滚动交接及分页重绘位置保持：
     - `createPanelMarkdown` 提供有界横向滚动捕获/恢复辅助（针对 `.md-table-wrap` 与 `.md-code pre`，单次快照上限 64 项 `{selector, index, scrollLeft, snippet}`）：
       - 在 `liveView.finish()` 清空实时视图前，仅当存在 `scrollLeft > 0` 的块时捕获预览滚动快照及当前 `raw`；无横滚项时不保留快照。
       - 正式答案首屏加载（通常 24 KiB）时立即移除实时预览（保持既有约束，不等待日志或后续分页），按**双向前缀匹配**（终页要求 `text.startsWith(raw)`，未完分页允许 `text.startsWith(raw) || raw.startsWith(text)`）校验答案与预览同源；不同源则立即丢弃快照，不误套用滚动位置。
       - **分页续读重绘保活**：每次 `panelText.load()` 对 `answer` 执行 `body.replaceChildren(...)` 重建 DOM 前，先捕获当前已渲染 `body` 中各块的实时 `scrollLeft`（既保留首屏已从预览移交的位置，也保留用户在首屏加载后自行调整的新横滚位置）；重绘后先按 `(selector, index, textContent)` 恢复已显示块的当前位置，再对尚未匹配的预览交接待恢复项（如位于第 2 页或跨 24 KiB 边界半截的表格/代码块）应用恢复并从待恢复队列移除，直至全部恢复、答案完成或过期后释放预览交接快照。
   - `web/panel/desktop-panel-turn.mjs` 增量同步、有界追赶与生命周期守卫：
     - `panelLiveView` 独立保存 `hasMore` 状态（不由 `streamer.onRender` 的 `done` 回调清零），`streaming` getter 返回 `streaming || streamer.isAnimating() || hasMore`，保证未追平时维持 450ms 快速轮询；`lastTruncated = Boolean(text && !hasMore && previewState.truncated)`。
     - `createPanelTurn` 追踪本轮 `isVisible` 状态（随 `setVisible(next)` 同步更新），抽取统一的单次详情归约辅助函数与独立的**有界前向追赶**辅助函数：
       - 每轮 `refresh()` 在首请求外最多追加 `MAX_PREVIEW_CATCHUP_STEPS = 8` 次 `detail` 追赶请求（即单批次最多 9 个分片，约 288 KiB）。
       - 每次发起追赶前与异步返回后均检查 `!hooks.disposed() && root.open && isVisible`；面板隐藏、转 `inline` 或折起后立即停止追赶，恢复可见后从已提交游标继续。
       - 追赶循环仅在 `!terminal && previewState.hasMore && Boolean(chunk) && cursor && cursor !== prevCursor` 时继续；0 字节交付或无进展立即跳出交由常规轮询。
       - **批次内合并渲染**：追赶批次内顺序归约轮次状态、审批、答案 ID、旁白及预览缓冲，批次结束（或遇终态/中断提前退出）时统一执行一次 `liveView.render(...)`，避免单批次内重复全量解析 Markdown。
       - 若追赶途中合并了新旁白，批次结束后补刷一次 `logs.load(false, follow)` 并**重新执行 `logs.confirmed(...)` 判定与 `liveView.render(...)`**，防止已确认旁白与预览短暂重复展示。
       - 若追赶途中轮次进入终态，立即退出追赶并走统一终态收尾（补齐前向日志、加载正式答案、完成态旁白与清理预览），确保 `finish()` 后不再应用任何旧预览。

### 明确非目标

- 不改动 `maxCommentaryBytes = 2048`（阶段说明同时服务于 `workers_wait` 主控上下文预算）与 `MaxResultBytes = 2 MiB`（终答持久化上限）。
- 不改动 `workers_result`、`workers_logs`、`workers_wait` 等公共 CLI/MCP 操作及其 Schema。
- 不改动 `web/sharedassets/markdown-render.mjs` 的富文本降级阈值（`MAX_WORKER_RICH_TEXT_LENGTH = 65536` UTF-16 码元 / `2048` 标记，超限无损回退 `<pre class="md-plain-text">` 并以 `appendData` 续写）。
- 不新增独立于 `panel_read(action="detail")` 的 MCP 工具名，不新增公开 CLI 命令或批处理项。

### 依赖和待验证假设

- 依赖现有 `automation.MaxResponse`（64 KiB）、`workers.MaxResultBytes`（2 MiB）与 `textcodec.ClampUTF8String` 常量/原语。
- 不新增任何第三方依赖。

### 验收用例及预期可见结果

1. **多档位长预览增量同步与性能观测**：
   - `80 KiB` 中文 + 代码（约 3 分片）：单次刷新批次内追平，单批次合并渲染，无 `Content truncated`，追平后静态轮询仅返回空 `preview` 与相同游标；
   - `512 KiB`（约 16 分片）：约 2 个刷新批次追平，逐字一致；
   - `2 MiB`（约 64 分片）：约 8 个刷新批次追平（避免长循环阻塞目录与其他 Worker 刷新），记录请求数、传输字节与渲染次数；
   - 高转义输入（大量 `<`、`>`、`&`）：整包序列化严格 `< 64 KiB`，不注入 `"..."`，续传逐字一致。
2. **旁白优先与 0 字节预算边界**：多条高转义 2 KiB 旁白与大预览共存时，首条完整旁白不被误裁为 512 字节；预览无余量时返回 0 字节并保留起始游标与 `preview_has_more: true`、`preview_truncated: false`，旁白序号推进后无缝续传。
3. **三方跨版本兼容（4 类代表组合 + 节点升级旧游标自愈）**：验证全旧、新页+旧 MCP+新节点（长预览显式显示 `Content truncated` 且不发起追赶请求）、新页+新 MCP+旧节点、旧页+新节点（不静默截断）以及节点重启后旧游标自动重置从 0 续传。
4. **折叠跳过与展开续读**：运行中折叠最新轮次发送 `preview_mode: "skip"` 返回 0 字节预览且不推进未展示游标；重新展开后正文连续无重复/漏字。
5. **追赶生命周期边界**：追赶途中旁白确认（补刷日志后立即清除重复预览）、追赶途中轮次转终态（正确收尾且不重显旧预览）、追赶途中面板隐藏/转 inline（立即停发请求，恢复后从已提交游标继续）。
6. **长预览向分页正式答案移交横向滚动及续读保活**：> 24 KiB 预览含两个已横滚的宽表（分别位于第 1 页与第 2 页），终态首屏 24 KiB 加载后立即移除预览并恢复第 1 个表格的 `scrollLeft`；点击 `Load the rest` 加载第 2 页并重建答案 DOM 后，同时验证第 1 个表格保留原有（或用户后续微调后的）`scrollLeft` 且第 2 个表格恢复其预览 `scrollLeft`；若正式答案与预览内容不一致则不误套用。
7. **换段、同 `ItemID` 重启与真实 2 MiB 触顶**：工具调用/`partial_answer` 清空后同 `ItemID` 重启触发 `preview_delta: false` 干净替换；超 2 MiB 时中间分片不提前显示 `Content truncated`，仅抵达截断末尾时显示。

## 实施与文档同步

- **实施步骤**：
  1. 本计划经只读 Reviewer（`gpt-6.3-astra` / `high`）复审达成共识。
  2. 同步更新相关领域权威文档（`docs/web/requirements.md`、`docs/web/design.md`、`docs/automation/design.md`、`docs/automation/coverage.md`、`docs/development/roadmap.md`、`tests/README.md`）。
  3. 实现 Go 服务端缓冲、游标解析、`TrimPreview`、三方能力声明、`panel_read` 严格校验与旁白优先 `fitActivity()`，并补全 Go 单元测试（MCP 新增用例置于独立文件 `internal/automation/mcp_panel_preview_test.go`）。
  4. 实现前端 `types/workers.d.ts`、`desktop-panel-app.mjs`、`desktop-panel-state.mjs`、`desktop-panel-markdown.mjs` 与 `desktop-panel-turn.mjs`，并补全 Node 单元测试（独立文件 `tests/desktop-panel-preview-sync.test.mjs` 与 `tests/desktop-panel-state.test.mjs`）及真实浏览器回归（`tests/desktop-panel-ux-browser.mjs` 经 `TestDesktopPanelBrowser` 执行）。
  5. 运行全部 Go/Node 单测、`npm run typecheck`、前端资源校验、`check-i18n.ps1` 与真实浏览器测试。
  6. 交付同一 Reviewer 做代码质量审计，按退出条件完成修复与复审闭环，最终核对文档链接与状态。
- **必须更新的领域文档及实质内容**：
  - [docs/web/requirements.md](../../../web/requirements.md)：更新 `WEB-HARNESS-09` 关于长实时预览增量同步、分页期间截断提示边界及超 65,536 码元纯文本降级行为。
  - [docs/web/design.md](../../../web/design.md)：更新“桌面协作面板 → 流式 Markdown / 面板组件与宿主”关于 2 MiB 预览缓冲、三方能力协商、折叠跳过预览、有界批量追赶与分页答案横向滚动交接的设计描述。
  - [docs/automation/design.md](../../../automation/design.md)：更新 `panel_read(action="detail")` 入参（`preview_mode`、`preview_cursor`）、三方 `preview_incremental` 能力声明、`PanelActivity` 增量字段与旁白优先 `fitActivity()` 预算规则。
  - [docs/automation/coverage.md](../../../automation/coverage.md)：补充桌面面板实时预览增量同步与正式日志/结果的读取边界说明。
  - [docs/development/roadmap.md](../../../development/roadmap.md)：新增本功能条目。
  - [tests/README.md](../../../../tests/README.md)：登记新增增量预览协议测试及 `TestDesktopPanelBrowser` 验证入口。
- **契约、配置、安装、测试和用户说明变化**：
  - 仅扩展受管面板内部 `panel_read(action="detail")` 可选入参、`panelWorkers`/`PanelHostInfo` 能力标志与 `PanelActivity` 可选响应字段，经三方协商前后向完全兼容；无配置、安装、CLI 或公开操作变更。
- **日常操作与自动化覆盖（[覆盖清单](../../../automation/coverage.md)）**：
  - `panel_read` 属于覆盖清单已登记的受管桌面 UI 内部只读通道（展示等价于 `workers_logs`/`workers_result`），不引入新的公开业务操作或人工敏感例外，无需新增 CLI/MCP 公共操作与批处理项。

## 规模与拆分评估

- **拟修改核心实现与新增测试文件当前物理行数与预计规模**（所有核心实现及新增测试文件均低于 800 行软提醒线）：
  - `internal/workers/service_panel_activity.go`（88 行 → 预计 ~200 行）
  - `internal/workers/service_commentary.go`（112 行 → 预计 ~112 行）
  - `internal/automation/mcp_panel.go`（594 行 → 预计 ~625 行）
  - `internal/app/automation_panel.go`（173 行 → 预计 ~175 行）
  - `internal/app/automation_panel_view.go`（330 行 → 预计 ~390 行）
  - `types/workers.d.ts`（428 行 → 预计 ~434 行）
  - `web/panel/desktop-panel-app.mjs`（734 行 → 预计 ~755 行）
  - `web/panel/desktop-panel-state.mjs`（491 行 → 预计 ~565 行）
  - `web/panel/desktop-panel-markdown.mjs`（157 行 → 预计 ~220 行）
  - `web/panel/desktop-panel-turn.mjs`（476 行 → 预计 ~545 行）
  - `internal/workers/service_panel_test.go`（622 行 → 预计 ~765 行）
  - `internal/app/automation_panel_view_test.go`（170 行 → 预计 ~310 行）
  - `tests/desktop-panel-state.test.mjs`（473 行 → 预计 ~580 行）
  - `tests/desktop-panel-ux-browser.mjs`（478 行 → 预计 ~580 行）
- **避免超限策略**：
  - `internal/automation/mcp_panel_test.go` 已有 799 行，本次新增 MCP 预览协议/Schema/跨版本测试放在独立新文件 `internal/automation/mcp_panel_preview_test.go`，不触碰 800 行线。
  - `tests/desktop-panel-turn-ui.test.mjs` 已有 780 行，本次新增轮次级增量预览、有界追赶、折叠跳过与分页滚动交接单测放在独立新文件 `tests/desktop-panel-preview-sync.test.mjs`。
  - `tests/workers-desktop-panel-browser.mjs` 已有 951 行，仅承担既有浏览器测试入口调度职责，若需登记新导出浏览器用例仅增加 1–2 行调用（953 行，远低于 1000 行软上限），新增浏览器测试实现全部放在 `tests/desktop-panel-ux-browser.mjs` 中。
  - `createPanelTurn`（已有 119 行，延用既有生命周期职责例外）不继续膨胀：将单次详情归约与有界追赶拆分为独立辅助函数，每个新增函数控制在 60 行内。
- **用户确认记录与获准范围**：本次改动不触发 1000 行超限文件拆分。

## 验证与维护

- **仓库测试入口与复现命令**：
  ```powershell
  go test -count=1 ./internal/workers -run "TestPanel|TestNonPanel"
  go test -count=1 ./internal/app -run "TestDesktopPanel|TestPanel"
  go test -count=1 ./internal/automation -run "TestPanel|TestMCPPanel"
  go test -count=1 ./web/panel
  node --test tests/desktop-panel*.test.mjs tests/workers-markdown.test.mjs
  npm run typecheck
  node scripts/verify-frontend-assets.mjs
  pwsh -NoProfile -File ./scripts/check-i18n.ps1
  go test -count=1 -v -run '^TestDesktopPanelBrowser$' ./web/panel
  ```
- **前置环境和未覆盖平台**：
  - Go 单元测试、Node 单元测试、TypeScript 类型检查与 i18n 守卫在 Windows 本机直接运行。
  - 真实浏览器回归通过 `go test -count=1 -v -run '^TestDesktopPanelBrowser$' ./web/panel` 执行，需配置 `ASTERHAND_PLAYWRIGHT_MODULE` 与 `ASTERHAND_BROWSER_EXECUTABLE`，并检查输出确认无 `SKIP`；若环境缺少 Playwright/浏览器则如实记为 `skipped/blocked`。
  - macOS/Linux 及真机 Antigravity App / Codex Desktop 宿主实机手测需在宿主验收阶段单独验证，不在自动化单测内冒充通过。
- **相关功能与领域文档链接**：
  - [桌面协作侧栏流式 Markdown](../desktop-panel-streaming-markdown/plan.md)
  - [桌面协作面板架构重构](../desktop-panel-architecture-refactor/plan.md)
  - [Antigravity App 接入计划](../antigravity-desktop-codex/plan.md)
  - [ADR-007 桌面协作面板与主控共用 Worker 服务](../../../automation/adr/007-desktop-harness-panels.md)
- **当前能力边界及后续工作**：
  - 预览缓冲仍为纯内存状态（进程重启不恢复运行中预览），且单段以 `2 MiB`（`MaxResultBytes`）为硬上限，与终答落盘容量保持一致。
  - 超过 `65,536` UTF-16 码元（中文约 192 KiB）的极长单段实时预览按既有渲染契约自动降级为可选中纯文本 `<pre>`，保持完整可读且不丢字。
