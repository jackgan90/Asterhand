# Codex 侧栏重开时通过 MCP Apps 桥加载最新面板

**状态**　正式实现已落地。当前 Codex App 已验证兼容引导页单次重开、历史保留和 AGY 追问。初始化失败、诊断页生命周期和异常恢复由第 4 节的隔离回归覆盖。

**目标**　在 Codex Desktop 调用 AGY 后，开发者保存面板改动，关闭 Asterhand 页签并从同一对话重新打开一次，就能看到最新的布局、样式和脚本。无需重新派发任务、重启节点或开启 Codex 实验功能。

## 1. 方案与依据

Codex 重开页签时会重新读取资源，但可能先用缓存的 HTML 启动视图。本次测到的现象是服务已经返回新版，屏幕仍显示上一次的页面。把加载逻辑放进一个稳定的引导页后，即使 Codex 启动了旧副本，引导页也能通过 MCP Apps 桥主动取得当前内容。

| 评审项 | 首版建议 | 取舍 |
|---|---|---|
| 入口 | 沿用 `ui://asterhand/codex/panel-v1.html`，手动入口和首次自动打开共用 | 无需动态改工具定义或等待 `notifications/tools/list_changed` |
| 资源 | 引导页通过 `resources/read` 再读同一个 URI，只挂载本次响应里的业务内容 | 这条路径已在 Codex 实测。宿主和桥各读一次时会传输两份完整页面，开发态还可能打包两次 |
| 更新时机 | 每个新页签启动时由引导页主动读取一次 | 切换可见性和面板内的刷新仍只处理业务数据，不主动替换正在编辑的页面 |
| 宿主 | 只改变 Codex 的启动流程 | Antigravity 保持现有直接启动方式。两者共用业务模块、样式、词表和打包规则 |

**原型已经验证的部分**　同一对话中，保持 A 页打开时，桥能读到刚保存的 B。再保存未经面板预读的 C，关闭并重开一次，Codex 启动的是 A 的引导页，实际加载的 HTML、CSS 和 JS 均来自 C。响应摘要匹配，未观察到 CSP 违规，历史任务与刷新正常。

**实验边界**　原型用 `DOMParser` 提取内容，动态追加 `style` 和内联 `script[type=module]`。当前 Codex 实测放行了这种加载方式。原型通过 `window.panelBootContext` 交接上下文。只有兼容旧版页面的分支才会替换函数源码，恢复时仅验证了资源读取和适配语法。下述一次性模块登记、单桥复用和新 JSON 格式由第 4 节的正式用例覆盖。没有测试 Blob 加载，正式方案也不依赖它。

**本次不做**　不引入常驻文件监视、自动刷新正在使用的页签、额外本机 HTTP 服务或用户级 MCP 注册。将小引导页与业务内容拆成两个资源可减少传输，留作后续优化。采用前需单独验证 Codex 对第二个 URI 的访问、授权、缓存和旧版兼容。

## 2. 正式实现设计

### 2.1 谁负责启动

```text
Codex 打开固定入口，可能复用旧 HTML
  → 引导页完成一次 ui/initialize 和 ui/notifications/initialized
  → 同一连接 resources/read 取得当前版本，校验内容
  → 正常页加载样式和内联模块，模块登记挂载函数
  → 引导页调用挂载函数，视图接入已连接的传输桥
  → 回放首开信息，按当前线程读取协作者和结果
```

| 模块 | 职责与依赖 |
|---|---|
| 新增 `web/panel/desktop-panel-codex-bootstrap.mjs` | 由程序内嵌，创建桥、握手、读取固定资源、校验、启动和处理失败。依赖桥、精简词表与 `desktop-panel-codex-resource.mjs` 的载荷校验和模块交接，不导入业务视图 |
| [desktop-panel-bridge-mcp.mjs](../../../../web/panel/desktop-panel-bridge-mcp.mjs) | 唯一的 MCP Apps 消息监听和 RPC 实现。增加预连接、限于本面板的 `readResource` 与 `attach`，保持工具调用、审批、超时和销毁语义 |
| 新增 `web/panel/desktop-panel-codex-entry.mjs` | 只导入业务应用，登记挂载函数，接收 `createTransport` 工厂并调用 `mountDesktopPanel`。业务包不再导入桥或引导页 |
| [desktop-panel-mcp-entry.mjs](../../../../web/panel/desktop-panel-mcp-entry.mjs) | 保留 Antigravity 直接创建桥并挂载的流程，不增加资源回读 |
| [desktop-panel-app.mjs](../../../../web/panel/desktop-panel-app.mjs) | 仍通过工厂取得 [PanelTransport](../../../../types/workers.d.ts)。不感知 Codex、资源格式和模块加载。引导专用能力不进入通用视图接口 |

### 2.2 同一资源如何区分引导和业务内容

[打包器](../../../../web/panel/panel_bundle.go) 复用静态依赖校验，按调用方分别组装。Codex 从内嵌文件系统打包引导代码和桥，从所选业务来源打包布局、CSS、模块和业务词表。Antigravity 继续生成单脚本页面。同宿主、同源码的内嵌和目录打包产物须逐字节一致。

Codex 页面包含一个可执行引导模块和一个不可执行的 `<script type="application/json" id="asterhand-panel-payload">`。引导页**不挂载入口自带的业务内容**。只读取本次桥响应中唯一匹配的 JSON 节点。

| 字段 | 约束 |
|---|---|
| `format`、`version` | 固定为 `"asterhand-panel"` 和整数 `1`。缺失或未知版本按兼容错误处理 |
| `kind: "app"` | 必须有字符串 `body_html`、`css`、`script`。从模板提取纯布局，剥离约定的样式和模块占位块，拒绝额外脚本、内联事件属性和外部可执行引用 |
| `kind: "dev_error"` | 除公共字段外只允许诊断字段 `title`、`hint`、`detail`，以 `textContent` 显示，不执行业务代码、不调用业务工具。两种内容字段不可混用 |

- `body_html` 只来自受信任的[面板模板](../../../../web/panel/desktop-panel.html)。用 Go 标准库校验唯一的 `body` 边界和约定占位块，按模板结构精确提取，遇到重复、缺失、歧义或禁止项即报打包错误。不引入 `golang.org/x/net`，也不把该检查用于清洗不可信 HTML。
- 整个对象通过 Go `encoding/json` 的 `Marshal` 完成序列化，保留默认 HTML 转义，禁止手拼 JSON。覆盖 `</script>`、引号、反斜杠、Unicode 和双层 JSON 序列化后的大小限制，沿用节点接口 4 MiB 总上限。
- 仅接受父窗口对当前请求 ID 的 JSON-RPC 2.0 响应，核对唯一文本资源、固定 URI 和 `text/html;profile=mcp-app`。用 `DOMParser` 从响应取指定节点的 `textContent`，经 `JSON.parse` 和字段校验后再组装。禁止整页重启、执行响应中的引导脚本或从任务文本构造代码。
- [节点页面供给](../../../../internal/app/automation_panel_source.go) 只负责 `live`、`live_error`、`embedded` 来源选择和已有的诊断文案。将错误页接口调整为 `DesktopPanelDevErrorHTML(callerID, title, hint, detail string)`。Web 层为 Codex 返回带相同引导逻辑的诊断页，Antigravity 仍返回独立错误页。打包失败时引导本身不依赖损坏的工作树。

### 2.3 模块如何拿到已连接的桥

**首版只走动态内联模块。** 创建 `style` 和 `script[type=module]`，分别设置 `textContent`。宿主若给当前入口提供了 nonce，只沿用当前文档对应脚本或样式的 nonce，不从回读内容取值。不使用 Blob、data URL、动态 import、eval、函数源码替换或全局临时变量，不放宽宿主 CSP。

1. 引导页先创建唯一的业务脚本节点并给它专用标识，在**该节点**上注册一次性 `asterhand:panel-ready` 监听。先装好下述失败监听，再插入脚本。布局禁止占用该标识。用节点对象和当前加载序号关联本次交接，不依赖模块中为空的 `document.currentScript`。
2. 业务模块顶层只在该节点同步派发不冒泡的 `CustomEvent`，事件提供格式版本和 `mount` 函数。引导页核对节点、加载序号、版本和函数类型，先解除监听再调用 `mount({createTransport})`。事件里不携带传输实例，不向父窗口发送函数。交接只解决同一页面内的生命周期，授权仍由服务端判断。
3. **登记失败检测。** 插入脚本前临时监听节点 `error`、文档 `securitypolicyviolation` 和窗口 `error`。只处理本次内联脚本的强制拦截和能归因于本次加载的语法或执行错误。检查 `disposition=enforce` 和 `effectiveDirective`（缺失时用 `violatedDirective`），覆盖 `script-src-elem`、`script-src`、`default-src`。忽略仅报告的策略和无关错误。
4. **只完成一次交接。** 从插入业务模块起设 3 秒登记超时，不计入握手和资源读取。可识别的失败立刻处理，无明确信号才等超时。登记成功、报错、超时或销毁时统一撤掉登记与失败监听、清除计时器，拒绝迟到事件。单独捕获插入及 `mount` 抛出的异常。只有 `mount` 成功返回后才移除引导样式。失败时清理残留视图、释放桥并提示重开，同一文档不重复执行业务模块。

### 2.4 传输桥如何保存首开状态

- **连接。** 并发 `connect()` 共用同一次握手。只复用进行中或已成功的握手。失败后清除该次请求的缓存，Antigravity 下次刷新用新请求 ID 重试，忽略旧响应。Codex 引导握手失败仍提示重开，已销毁的桥不得重连。桥从建立起处理 ping、上下文变更、工具结果和 teardown，维护同一组请求号与超时。引导页的 `readResource(uri)` 只允许读取固定入口，不向视图开放任意 URI。
- **接入。** `attach(callbacks)` 仅登记业务回调并返回通用传输接口。不在 `createTransport` 返回前同步回放，因为视图此时还没创建 `directory`、`timeline` 等对象。等视图首次调用 `connect()`，在第一次目录读取前交付缓冲信息一次。若连接已关闭，拒绝挂载，避免调用尚未初始化的视图回调。
- **缓冲。** 初始化结果作为基础，按到达顺序合并后续语言、主题和样式更新，更新未提到的字段保持原值，显式清空仍生效。分别保留最新有效的宿主信息和**第一条有效的** `worker_id + turn_id`，空结果、错误与后续派发都不覆盖首开目标。只传递必要信息，后续状态由首次目录查询补齐。沿用 [recordUpdate 与 applyRows](../../../../web/panel/desktop-panel-state.mjs) 的轮次匹配和已选项保护，接入后的新消息正常分发。
- **首次刷新。** `directory.onUpdate` 只更新宿主信息和 `state.recordUpdate`，由视图的 `onUpdate` 在 `connected` 为真时请求刷新。连接前的回放不置 `queued`，首轮可见的 `directory.load()` 直接消费记录。若暂不可见，保留至首次可见。连接后的新消息仍按原规则合并补刷，不清空其他来源已排队的刷新。
- **销毁。** 读取、显示诊断、等待模块及已挂载期间，teardown 只应答一次。诊断页保持桥连接，响应 ping 和主题切换，保留诊断原文，直到 teardown 或非缓存的页面离开。清除请求、计时器、消息监听、缓冲和业务轮询，挂载后按原约定通知 `onClose`。迟到的响应与模块事件无效。重开与重试都不重放业务写入或审批。
- **页面离开。** 引导页在握手前监听 `pagehide`，`persisted=false` 时即使未收到 teardown 也幂等释放。视图接管后撤掉引导监听，由视图继续同一规则。两阶段都显式解绑，`persisted=true` 时保留实例和监听，避免 `{once:true}` 在首次缓存事件后移除监听。

### 2.5 业务加载前的文案

[传输桥](../../../../web/panel/desktop-panel-bridge-mcp.mjs) 当前静态导入 `i18n.mjs`，会连带引入完整业务词表。改由引导阶段提供断线文案，业务接入后通过视图工厂回调取得 `lostMessage` 和当前 `getLocale()`，确保 `panel_review` 仍传递最新语言。Antigravity 直启也使用相同回调。

沿用[项目国际化流程](../../i18n-guide.md)，按宿主 locale、浏览器语言、清单默认语言依次匹配，支持加载期间切换。精简词表随引导页内嵌，以序列化文案 1 KiB 为初始优化目标。

- 在 [manifest.json](../../../../internal/i18n/locales/manifest.json) 新增 `desktop_panel_bootstrap_keys`，同步 [Go Manifest](../../../../internal/i18n/catalog.go)。这是两端共用的唯一键清单，按完整键名选取 `web.desktop_panel.*` 下的加载、停用、失败、兼容提示和重试文案。拒绝缺键、重复键和越界键，不沿用前缀匹配来选择子集。
- [Node 生成与校验](../../../../scripts/sync-i18n.mjs) 和 [Go 的 TestG1CatalogSymmetryAndGeneratedModules](../../../../internal/i18n/guard_catalog_test.go) 对同一清单独立生成期望内容，按相同顺序逐字节核对 `web/panel/desktop-panel-bootstrap-catalog.mjs`。在 [guard-rules.json](../../../../internal/i18n/guard-rules.json) 的 `excluded_paths` 仅新增该生成文件。手写引导代码仍须显式引用键并通过静态检查，生成文件自身不算作业务引用。

### 2.6 失败和重试

保持 [资源回调](../../../../internal/automation/mcp_panel.go) 和 [首次派发入口](../../../../internal/automation/mcp.go) 的权限与线程归属。第二次读取仍走相同的鉴权、超时和返回前撤权复核。节点保留原有的有限回退规则，前端不得自行执行入口中的旧内容。

`resources/read` 单独处理 JSON-RPC 错误，不能只检查 `tools/call` 的 `structuredContent.error`。优先识别明确的错误原因，再处理包装后的消息和兜底情况。错误信息只用于分类，界面显示本地化文案。

| 结果 | 判定与动作 |
|---|---|
| 权限失效或服务已卸载 | 识别 `forbidden`、`permission_denied`、`unauthorized`、`toolset_disabled` 结构化原因或独立标记，兼容宿主的 `has no enabled MCP App` 和 `unknown MCP server` 提示。立即清屏、`dispose()`，不提供重试 |
| 固定资源不存在 | [锁定的 Go SDK](../../../../go.mod) v1.7.0 默认 `-32602`，兼容旧值 `-32002`。结合 `Resource not found` 及可用的 URI 判定。优先精确匹配结构化 URI，从消息提取时忽略包裹标点，不做前缀匹配。卸载后同样停用，不把所有参数错误都当成撤权 |
| 本地读取计时器到期，或明确返回 `node_unavailable` | 无业务内容时显示“重试读取”。每次只允许一个请求，使用新 ID，复用已完成的握手。连接已关闭或尚未握手成功时提示重开 |
| 旧节点返回普通 HTML、未知版本或格式无效 | 不执行。提示重试读取，仍不兼容时指导重载 MCP 或重启 Codex。页面不替用户操作宿主 |
| 其他无法归类的错误 | 单独的 `-32603` 只说明内部错误。若宿主丢失详细原因，保守清屏并停止连接，提示重开，不猜测已撤权，不自动重试 |

### 2.7 热更新与升级边界

- **Tier 1**　本地 Fast 修改 Codex 业务布局、样式、业务模块或已同步的业务词表，保存后重开一次生效。切换工作树、关闭热读或删除工作树时沿用节点来源选择，Full 和 Release 继续忽略开发目录。
- **Tier 2**　Codex 引导代码、桥、精简词表或 Go 打包逻辑随程序内嵌，需要重新构建和部署。若宿主仍在使用旧引导，按下项处置。Antigravity 的开发态桥仍按原路径打包。
- **首次迁移与 Tier 3**　没有引导逻辑的旧页不能主动读资源。单独测试旧入口升级、格式不兼容和回退。旧缓存未替换时，按[三级热更新规则](../desktop-panel-hot-reload/plan.md)记录实际需要的额外重开、重载 MCP 或重启宿主步骤。若要求首次升级也只开一次，再评审一次性更换入口 URI。

**一次重开的承诺从兼容的引导页生效后开始。** 常规业务内容变化不改变入口 URI 和格式版本。

## 3. 实施顺序和文档范围

1. **先定契约。** 关联[全局需求](../../../overview/requirements.md) R10、C06、[自动化需求](../../../automation/requirements.md) AUTO-HARNESS-10、[Web 需求](../../../web/requirements.md) WEB-HARNESS-09 和[安装需求](../../../installation/requirements.md) INST-41。同步[Web 设计](../../../web/design.md)、[自动化设计](../../../automation/design.md)和[安装设计](../../../installation/design.md)，明确一次重开的适用条件、资源格式、权限和升级边界。延续 [ADR-007](../../../automation/adr/007-desktop-harness-panels.md) 的展示与执行分离原则。
2. **先写可复现旧问题的测试，再实现。** 固定启动旧入口，桥可控地返回新内容。先验证打包格式、桥的预连接与回放、动态模块交接，再接入真实面板。同步修改两种宿主的打包测试和错误页调用点。
3. **补齐跨宿主说明。** 在[面板热更新计划](../desktop-panel-hot-reload/plan.md)和[桌面协作总计划](../desktop-harness-collaboration/plan.md)补充兼容矩阵，区分“未发起读取”和“读取了新资源但先启动旧快照”。注明 Codex 引导生效条件、业务和桥的更新层级、首次迁移及 Antigravity 直启行为。
4. **完成回归与说明。** 更新[测试指南](../../../../tests/README.md)、[热读脚本说明](../../../../scripts/README.md)、[文档导航](../../../README.md)和[路线图](../../roadmap.md)。本次仅改变展示资源加载，业务结果仍可用 `workers_get`、`workers_turns` 和 `workers_result` 对账。按[覆盖清单](../../../automation/coverage.md)复核，不新增公共 CLI、MCP 操作、配置项或安装依赖。

**规模评估**　`tests/workers-desktop-panel-browser.mjs` 超过 800 行，仅增加资源回读响应和测试入口，复用原有完整交互场景。新增缓存及 CSP 用例独立放在 `tests/desktop-panel-reload-browser.mjs`。双语 JSON 为按语言组织的权威数据，`web/sharedweb/i18n-catalog.mjs` 为生成文件。引导生命周期与载荷解析、错误判定及脚本登记分开维护。

## 4. 验收标准

| 用例 | 验证方法 | 通过条件 |
|---|---|---|
| 旧入口与最新内容 | 固定入口为 A，桥返回 C。给布局、样式、模块分别设置独立标记 | 仅握手一次、桥自动读取一次、只挂载 C 一次。A 的业务模块未运行，无递归读取或 CSP 违规 |
| 跨模块交接 | 浏览器夹具用 CSP 响应头分别测试 nonce 放行、只允许引导脚本哈希的强制策略、同一策略的仅报告模式。另测无关报错、模块语法错、顶层异常、无登记和迟到登记 | 放行或仅报告时只挂载一次，无关报错不中断登记。可识别的拦截或脚本错误走即时失败分支，无信号时用可控时钟验证 3 秒兜底。各分支释放临时监听和计时器 |
| 早到的派发与上下文 | 阻塞资源响应，依次发送两次有效派发、中间夹入空或错误结果，再更新主题与语言。首个目标置于第二页 | 首次目录读取前状态已就绪，目标轮次匹配时选中第一位。上下文取最新，审批语言随切换更新，无提前访问未初始化对象 |
| 回放与真实更新 | 用相同数据对照无回放、连接中回放、先隐藏后显示。再于连接完成、目录请求未返回时发送真实更新 | 回放不增加目录刷新轮次或 0 毫秒定时器，分页不算重复刷新。隐藏时保留首开目标，真实更新仍能触发合并补刷 |
| 资源错误分类 | 用锁定 SDK 的实际错误和宿主包装形态覆盖拒绝、卸载、无详情内部错误、超时、重试与迟到成功 | 只有可重试情形出现对应入口。权限失败始终清屏，旧请求不覆盖新结果，保留原工具错误语义 |
| 载荷与文案 | 注入模板歧义、容器结束符、额外脚本、混合字段和超限内容。测试缺键、重复键、未引用键、相同前缀的其他键及手改生成物 | 非法模板进入诊断，错误内容不执行。Go 和 Node 均能检出生成物偏差，手写代码死键检查有效。无关词条不改变引导词表，业务包无第二份桥 |
| 真实 Codex 重开 | 复用当前线程的 AGY，保存新版后不预读。点页签 ×，确认旧会话消失，从 New tab 打开一次 | 新会话的首次可用画面即为新版。桥响应摘要和节点一致，实际样式与脚本均更新，协作者与轮次不变 |
| 首次自动打开与再次派发 | 验证首次 `workers_send`、已开页签时的新任务、关闭后的再次派发 | 自动打开次数和原有规则一致，早到的任务结果可见，手动重开不新建任务 |
| 错误与恢复 | 破坏模板占位符，重开后修复，再重开。另测超时、非法资源、错误版本及挂载异常 | 诊断页切换主题仍保留原文，ping 与销毁均有应答，修复后一次重开恢复。挂载异常保留引导样式。异常响应不执行，不白屏，不残留旧内容 |
| 生命周期与撤权 | 在响应返回前关闭页签或禁用面板，再放行响应。另测无关窗口消息、错误 ID 和重复响应 | 迟到或伪造响应无效，无重复挂载、残留轮询或权限绕过 |
| 页面离开 | 在握手、回读、等待模块和接管后分别模拟没有 teardown 的离开，另测 `persisted=true` 后再正常离开及重复销毁 | 缓存恢复后仍能接收事件，最终离开只清理一次。无残留监听、待处理 RPC 或计时器 |
| 来源和兼容性 | 覆盖 Fast 跨工作树、禁用热读、目录消失、内嵌发布、旧缓存迁移及 Antigravity 原流程 | 来源符合安装策略。旧版迁移记录独立结果。Antigravity 不额外发起桥读取，保留原审批与显示行为 |

### 构建与工程验证

[构建脚本](../../../../scripts/build-application.ps1) 用 `^TestDesktopPanelHTML$` 做编译前检查。保留这个入口，用子测试分别覆盖两种宿主，不依赖未被该正则选中的独立测试。

- **Antigravity**　验证原有单脚本、依赖闭包、JS 语法和启动握手。用可控时钟触发首次握手超时，验证并发重试只发一次请求，成功后复用连接。
- **Codex**　按类型区分唯一引导模块和唯一 JSON 数据块，分别校验引导及业务脚本语法、JSON 契约、资源依赖和诊断页。用 Node 模拟宿主与最小 DOM，串起初始化、同 URI 回读、模块登记和挂载，断言收到首次业务读取且初始化仅一次。Node 不承担 CSP 验证。
- **共同约束**　原跨宿主整页相等断言改为共享业务模块与资源一致、每个宿主独立启动成功、同宿主两种来源逐字节一致。保留无外部请求、模板占位和静态 ESM 守卫。
- **前端资产**　沿用[构建前资产检查](../../../../scripts/verify-frontend-assets.mjs)校验 KaTeX 文件。面板加载与词表同步分别由上述面板测试和国际化检查负责。

在 Windows 使用项目锁定的 Go、Node 和 PowerShell 7。按[测试指南](../../../../tests/README.md)准备浏览器依赖并确认 `TestDesktopPanelBrowser` 实际执行。真实浏览器测试以消息和可见结果作为同步条件。

```powershell
go test -count=1 ./web/panel ./internal/automation/... ./internal/app ./internal/archcheck
go test -count=1 -v -run '^TestDesktopPanelBrowser$' ./web/panel
node ./scripts/verify-frontend-assets.mjs
npm run typecheck
$tests = Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File
node --test $tests.FullName
pwsh -NoProfile -File ./scripts/check-i18n.ps1
pwsh -NoProfile -File ./scripts/test-panel-live-source.ps1 -OutputDirectory ./out/panel-live-source-check
```

**真实验收**　聚焦 Windows 当前 Codex App → AGY。自动核对新旧会话、宿主和桥的读取次数、内容摘要、计算样式、脚本执行、CSP 事件与任务历史。只在宿主外层操作无法自动完成时提前说明用例，每次请用户完成一个动作。记录传输字节、打包次数和从点击到新版可用的耗时，单独记录引导阶段耗时。浏览器夹具与其他宿主的工程回归单独报告。
