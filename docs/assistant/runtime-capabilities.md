# 本机工具能力与运行时适配

## 远端与同节点多角色记忆与工具

同一节点上的每个角色均拥有独立 OpenClaw Agent、独立工作区（`default` 沿用原有工作区，新建角色位于 `conversations/runtime-<gen>/roles/<role_id>/{workspace,file-versions}`）与独立长期记忆，多角色间零串库。工具权限由逐角色配置（`RoleConfig.Tools`：`Enabled`、`ExecutionMode`、`TrustRules`）与跨节点配对授权按 4 行矩阵共同裁决：目标角色归档或工具关闭时零工具；工具开启且远端仅获聊天许可时开放受限长期记忆读写；工具开启且获执行许可（或本机直聊）时按该角色自身的 `standard`/`turbo` 模式与专属信任清单运行。执行开关不授予管理、审批或直接读取文件的 RPC。后台工作执行记录与跨轮消息回传独立于记忆。

仅允许聊天时，启用了工具的未归档角色可读写自身工作区内 `MEMORY.md`、`USER.md` 和 `memory/` 下的 Markdown 记忆文档。写入按主题组织的文档时，文件服务只允许为本次已声明的目标创建所需父目录。例如，声明写入 `memory/english/lessons.md` 后可以创建 `memory/english`，不能同时创建无关目录。

每一轮由 Asterhand 统一记录 `TurnOrigin{Kind, NodeID, RoleID, PairSource, Depth}` 与执行授权版本。用户直聊（本机或远端）时 `Depth = 0`，获得执行授权后可向同节点其他活跃角色或配对节点活跃角色发起单跳委派（禁止本机自委派）。经 `node_chat_send` 发出的委派消息在接收端固定 `Depth = 1` 并持久化不可变委派关系，该轮的模型工具列表和 Go 私有桥都会禁用 `nodes_list` 与 `node_chat_send`。来源随排队请求和已接纳轮次保留。使用本地 Worker 或沿原会话回报结果不增加深度，回报不触发新一轮推理。用户下一次直聊独立判断。没有活动轮次时，策略查询不开放模型工具；启动加载引导文件走预登记的 Category 1 只读入口。

配对分级撤权不等待 Gateway 重启即时生效：仅关闭 `allow_approve` 只撤销远端审批资格并保留本机待批票据与原执行授权；关闭 `allow_execute` 遍历该节点所有受影响角色与工作区撤销执行授权与对应待批票据，保留受限记忆与聊天；关闭 `allow_chat` 或解除配对遍历所有受影响角色撤销聊天准入与执行授权、取消在途生成并清理未接纳请求与暂存图片。重新开启授权不复活旧轮次与旧票据。由接收节点独立启动的本地命令和 Worker 仍由该节点按自身生命周期管理。

Windows 默认助手由 Go 受限文件服务、脚本沙箱、联网经纪、媒体桥和平台桥共同提供能力，经正式 OpenClaw 桥接入。未设置工具权限时默认开启，保留用户已保存的明确开启或关闭选择。适用 R03、R04、R23、R26、R27 与 AST-TOOLS、EXEC-TOOLS。实现取舍与验证见[助手 ADR 索引](adr/README.md)。

## 公共边界

Asterhand 负责目标节点、授权、工作区身份、资源预算、公共执行观察、结果引用与恢复；harness 负责原生模型工具循环、上下文和会话正文。Adapter 把公共约束映射到原生配置/工具/事件，必要时使用共享受限业务服务。安全边界不依赖模型遵守提示词。

不统一所有工具名称与参数，不强制原生工具绕行 MCP，不抽象通用 agent 操作系统。能力按实际需要扩展，未知能力默认关闭；模型 provider、harness 和执行环境是不同选择维度。

## 工作区与目录所有权

| 区域 | 所有者与规则 |
|---|---|
| 工作区 Workspace | 节点为本机默认助手分配稳定 ID，映射到现有持久 workspace；多会话共享文件和助手记忆；第一阶段脚本进程亦以此目录作为默认工作与写入根 |
| 普通本机文件和目录 | 节点用户及其他本机应用管理。五项只读工具按 `HostReadRoot` 和文件句柄验证规则访问，系统文件权限继续生效 |
| Runtime state | harness 的会话、索引及内部存储；模型文件工具不可读写，不同 harness 独立 |
| 管理与凭据 | agentd 的策略、配置、桥接程序、认证材料；工作区控制桥令牌通过 `${ASTERHAND_WORKSPACE_TOKEN}` 注入进程环境而不再明文写入 `openclaw.json`，脚本子进程仅继承 OS 与开发工具链显式白名单变量（拒绝未列入的宿主机变量、`ASTERHAND_*`/`OPENCLAW_*`/`DEEPSEEK_*`、带秘密后缀/关键词及含 `user:pass@` 的代理 URL）并启用工作区外规范化路径拦截（不持 `dwShareMode = 0` 文件锁以免自锁控制面与 CLI 停止链路） |
| 版本记录与活动元数据 | 节点受管目录，独立于可写 workspace；模型不能修改或清理 |
| 受管临时目录（`sandbox-temp`） | 位于 `<journal>/sandbox-temp`（独立于 `workspace` 与 `<runtime>/openclaw.json`）；为第一阶段沙箱脚本承接 `TEMP/TMP` 与包管理器缓存（`pip`/`uv`/`npm`/`go`），受独立 `256 MiB / 10,000` 项配额看门狗约束，并在打开服务、开启轮次与轮次结束收尾时安全清理（跳过 reparse point） |

沿用现有 conversations/runtime-<generation>/workspace 的物理目录，增加逻辑工作区身份；不迁移到用户 home、不将整个节点数据目录授权给模型、不把一次升级视为新工作区。凭据、安装或策略变化不改旧会话绑定。更换 harness 时创建新的运行时绑定与默认工作区，旧会话继续归原 adapter，历史迁移另定。

允许 workspace 内的原生人格、偏好、记忆和纯文本文件修改，并纳入版本记录。它们只影响模型上下文，不得改变执行策略、安装/加载代码、注册命令或读取管理目录。首批不自动发现或执行 skill。可信启动流程从固定运行时包复制缺失的七个原生模板并登记版本，不覆盖已有定制。启动读取按工作区授权执行，运行时配置及私有状态按受保护目录的规则处理。

## 能力描述与授权

公共描述包含工作区 ID、语义能力 ID 列表、supported、authorized、ready、unavailable_reason、policy_revision、execution_mode（`standard` | `turbo`）、trust_revision、trust_rule_count、allowed_items（用户可读已始终允许列表）、busy、enforcement 和带单位的限制。当前 enforcement 为 `restricted_service`（含文件受限服务与内核写沙箱；当底层 `SandboxBackend.Supported()` 为真时额外宣告 `scripts.execute` 与 `scripts.escalate`，并导出 `exec_timeout_seconds`、`exec_output_bytes`、`exec_sessions_per_turn`、`sandbox_temp_bytes` 上限）；取消与恢复遵循下文规则。ready 是本机工作区服务可以接收工具调用，不预先发模型测试；模型就绪仍查询既有会话能力，有效工具策略由每次原生模型输入核对。

当前语义能力包括文件读取、变更与发现，受限脚本与受控提权执行，记忆检索、进度、产物读取、版本恢复和支持平台上的 `web.search`、`web.fetch`、`media.pdf_read`、`media.image_read`、`attachment.materialize`、`platform.commands`、`platform.workers` 和 `platform.nodes`。复合工具必须满足全部可能副作用的授权，包括补丁涉及的移动和删除。工具缺失、原生策略不可落实或版本不匹配时拒绝相关能力。工作区工具启动所需的 PDF 运行时文件缺失时返回 `pdf_runtime_unavailable`，无工具聊天无需加载工作区插件。

策略由受信任节点设置保存。新安装、缺失工具设置的旧配置，以及此前自动保存但没有权限修订的默认关闭配置，都按默认开启处理；已有非空权限修订的明确开启/关闭保持原值。默认策略带稳定修订，人工更改产生新修订；普通设置保存和重启不得覆盖明确选择。开关修订 `Revision` 变更需停闭并随下一代 Gateway 生效；而确认模式 `ExecutionMode` 与持久化 `TrustRules` 绑定独立的 `TrustRevision`，由 Go 服务即时热更新且保留原有已存信任状态。相关决策见[默认工具权限决策](adr/011-default-assistant-tools.md)、[ADR-AST-012](adr/012-workspace-script-execution-boundary.md)与[ADR-AST-013](adr/013-controlled-escalated-script-execution.md)。CLI/MCP 只能读取能力状态及允许列表，不能更改内置助手权限或批准待确认提权。普通恢复是已有授权范围的业务操作，不是权限变更。

每轮固定策略修订。人工更改权限先取得会话配置门禁；有活动、排队、创建中的会话操作或公共文件修改时返回 busy。用户先停止或等待收尾，再重试权限更改；成功前不声称已撤权。保存新修订前关闭旧 Gateway，后续轮次才应用新策略。未知文件操作仍需核对，重新启用权限不会解除该阻塞。

## 首个 OpenClaw 映射

- 单受管持久 Gateway 采用锁定版 `2026.10.7` 现行 `agents.ownership: "explicit"`、`agents.defaults.systemAgent` 与 `agents.entries` 托管节点全部角色，每个启用工具的角色在 `agents.entries.<agentId>` 下配置独立 `workspace`、`sandbox`（`backend: "asterhand-files"`, `scope: "agent"`, `docker.workdir: <roleWorkspace>`）与 `tools` 白名单；工具关闭或已归档的角色配置 `sandbox: {mode: "off"}` 与 `tools: {deny: ["*"]}`，顶层不设 `tools.allow`（见 [M0 预检说明](../development/features/multi-role-system/preflight.md)）。
- 只要节点存在至少一个启用工具的活跃角色，即加载 `asterhand-workspace` 插件，通过 `api.registerTool((ctx) => tools, {names: [...]})` 工厂按 `(agentId, sessionKey, workspaceDir)` 词法绑定每个角色的 26 项工具与独立 `fileClient`/`memoryFiles`/`coordinator`，并按角色注册 `registerAgentWorkspaceAccess(roleWorkspace, ...)` 与支持 `resolveWorkdir(ctx)`/`factory(ctx)` 的 `registerSandboxBackend('asterhand-files', ...)`。Go 私有桥按 5 类请求分类校验 `RuntimeTurnBinding{GatewayEpoch, RoleID, AgentID, WorkspaceID, ConversationID, RunID, PolicyRevision}`（含 `seal` 逐项复核归属与最新权限），未知角色、过期代次或绑定失配一律拒绝，绝不回退 `default`。
- 核心 `web_search` 和 `web_fetch` 由 `tools.web.search.enabled=false` 和 `tools.web.fetch.enabled=false` 抑制构造；顶层同时关闭 `tools.agentToAgent.enabled=false`、`tools.sessions.visibility="self"`、`tools.updatePlan=false`、`tools.codeMode.enabled=false`、`tools.toolSearch=false`，并以顶层 `tools.deny` 屏蔽原生 `exec`、`process`、`code_execution`、`skills_read`、`memory-core`、`pdf` 与 `view_image`。文件访问按 Go 封存的根和路径执行。工具关闭或归档的角色在 Provider 层实收工具列表为空。
- 宿主元数据防漂移同步在 `internal/workspace` 内提供仅限受信宿主调用的极窄方法 `ReadIdentityDocument` 与 `ReplaceIdentityName`（复用路径/句柄校验、独占写锁、版本前像与修订 CAS），使工具关闭的角色仍可合法同步 `IDENTITY.md`，且绝不向通用 `Mutate` 开放绕过权限开关。详见 [ADR-AST-023](adr/023-host-runtime-role-metadata-sync.md)。
- 工具参数规范化规则统一收敛至 [normalize-rules.json](../../internal/executor/workspaceplugin/normalize-rules.json)，由 OpenClaw 同步零 SDK 归一化模块（`web-normalize.mjs`、`media-normalize.mjs`、`platform-normalize.mjs`）直接导入，并经 Go 嵌入供 `internal/workspace/{web,media,platformbridge}` 共同校验；`internal/workspace` 划分为共享契约包 `contract` 及五个彼此零横向依赖的功能子包（`exec`、`web`、`media`、`platformbridge`、`transport`），批次封存计划在锁外准备后复核提交，对端权限校验不在持有工作区或执行器锁期间访问 Peer 数据库。
- 两个联网工具为只读调用，声明 `DomainWeb`、`outbound`、`exact`、`S`。其子限额 `MaxWebCalls=4` 计入全局 `MaxActiveCalls=8`，不占用修改或记忆索引名额。桥动作 `web/search` 与 `web/fetch` 使用 `waitSlots`，取消和 `end` 使用独立控制槽。
- 文件和媒体工具共用路径参数。五项只读工具按 `DefaultRoot` 或 `HostReadRoot` 声明资源，普通相对路径从受管工作区起算。写入与记忆只使用 `DefaultRoot`，当前支持范围见[本机只读访问和路径验证](#本机只读访问和路径验证)。
- 不直接启用 coding/full 全集或 group:plugins，不自动接入用户 MCP/个人配置。原生工具最终 schema 与插件归属由离线预检测试与每次 `llm_input` 钩子双重核对。
- 原生文件实现通过每调用词法绑定的独立 `SandboxFsBridge` 配合服务端资源调度器处理并发、版本记录、原子预算和禁止的路径形式（每调用 `AbortSignal` 仅绑定只读/等待调用，不附加至 `'register'`/`'seal'`/`'cancel'`/`'end'`）；`files_windows.go` 在 `.new` 同卷发布后恢复父目录继承 ACL（失败时标记该操作待核对）；`search_files` 与 `memory_search` 传播每次调用 `AbortSignal`，配合服务端基于 `context.Context` 与 `schedEntry` 取消标志的协作中止检查。
- 前台 `exec_command` 在等待切片窗（`<= min(timeoutMs, yieldMs)`）内在 `DefaultRoot` 和 `HostReadRoot` 各声明一次 `DomainFS("", subtree, X)`，并声明 `DomainMemorySources("sources", exact, X)`（`Modifying: true`），同轮的工作区文件、记忆来源与外部只读调用按资源冲突等待；一旦超出 `yieldMs` 转入后台先持久落盘 `<journal>/es_*.json`（`"started"`）并交由独立 `execManager` 托管，当前前台调用正常 `End()` 释放两个根的 `DomainFS` 锁，使同轮后续 `read_file`、`list_dir`、`search_files`、`read_pdf`、`read_image`、`process_control` 及多达 8 个并发脚本会话正常放行，同时 `scheduler` 通过 `exec_active` 屏障有序延迟后台脚本运行期内的受管文件修改（`write_file`/`edit_file`/`apply_file_patch`/`materialize_attachment`）直至脚本退出唤醒；`process_control` 仅声明 `DomainExec("control", exact, S)`（`Modifying: false`）。
- 提示词插件注入当前有效工具的补充规则，并在 `llm_input` 核对集合和策略修订。人格补充失败时保留聊天，权限配置失败时关闭工具。
- 只启用已审核的 `memory-core` 作为记忆槽位与提示词段落来源，关键词检索；文件枚举严格限制在 `MEMORY.md`、`USER.md` 与 `memory/`，不扫描整个工作区、会话或 home。显式关闭 dreaming、cron、heartbeat、后台学习和 compaction memory flush。
- 显式 `memory_search` 持有 `memory_sources S` 与 `memory_index X`，等待前序记忆写入收尾后在受监督调用身份与排空计数保护下同步刷新本地索引（`manager.sync({force: true})`）再执行查询，禁用脱离工具上下文的后台监听唤醒；普通非记忆工作区文件读写可与其并行。
- `progress_card` 持有当前轮次进度资源 `X`，只表达模型声明的进度，与文件及记忆工具并行，不替代工具结果或成功证据。
- 配置键与 SDK 导出以锁定版本为准。升级时用生产配置离线预检查验工具名、别名与插件归属。

Hermes 的 read_file/write_file/patch/search_files 可映射相同语义，并须分别验证工作区写入和记忆限制，以及本机只读的敏感路径、最终身份与调度检查。DeepSeek Harness 的 fs、sandbox、session、interaction 等接口可分别适配；自定义 harness 同样必须证明执行约束。第一批只用异名 fixture 验证边界，不宣称支持其他产品。

## 联网工具契约

### 参数与结果

| 工具 | 参数 |
|---|---|
| `web_search` | `query` 去首尾空白后为 1–500 个字符，`count` 为 1–10 的整数，默认 5。`freshness` 接受 `day`、`week`、`month`、`year`。`language` 接受 2–3 个 ASCII 字母及可选的 2–4 个字母数字子标签，归一为小写。`country` 接受两个 ASCII 字母，归一为大写。`domains` 最多 10 个点分域名，不含协议、端口、路径或 IP，归一为小写并移除尾随点。兼容 `max_results` 和 `domain_filter` |
| `web_fetch` | `url` 去首尾空白后最长 2048 个字符，仅接受 HTTP(S)。拒绝空主机、userinfo、控制字符、反斜杠和非法端口。`extractMode` 默认 `markdown`，也可为 `text`。`maxChars` 为 100–20000 的整数，默认 16000。兼容 `extract_mode` 和 `max_chars` |

规范字段优先于兼容别名。插件移除别名后计算按 UTF-8 字节长度分隔字段的 SHA-256 摘要，批次封存以 `web_digest` 绑定工具和参数。Go 在读取缓存或联网前重新验证参数，并在单个临界区内校验会话、轮次、策略修订、运行阶段、准入状态、工具身份及摘要。封存时更换工具名返回 `identity_conflict`，摘要不匹配返回 `fingerprint_mismatch`，已消费的运行中调用再次执行返回 `duplicate_execution`。

`web_search` 返回 `provider`、`query`、`count`、`took_ms`、`externalContent`、`results`，可附 `cached`、`warning` 与 `truncated`。合法空结果为 `count: 0`、`results: []`。结果链接去除控制字符、验证 HTTP(S) 语法，再以规范化 `URL.href` 输出。序列化后超过 2048 个字符的链接会连同该条结果省略。`site_name` 取自结果 URL 的归一主机名。若请求指定域名，按归一后的主机名及其子域复核结果。日期先去除控制字符并解析，最多接受 64 字节的上游日期值，输出 `YYYY-MM-DD` 或 RFC 3339，无法解析则省略。每条 `title`、`snippet`、`site_name` 在包装前分别限 300、1200、128 个字符。序列化上限为 32 KiB，优先移除尾部结果并更新 `count`，单条仍超限时缩短其摘要并重新包装。

`web_fetch` 返回 `url`、`final_url`、`status`、`content_type`、`extract_mode`、`extractor`、`length`、`raw_length`、`truncated`、`took_ms`、`externalContent` 和 `text`，可附 `title`、`cached` 或 `warning`。`url` 与 `final_url` 同样使用规范化 `URL.href`，无效或序列化后超长时返回空字符串。插件优先提取非空 `article` 或 `main`，去除其中的 `nav`、`header`、`footer`、`aside`，找不到主区域时清洗整页。公开 SDK `web-content-extractor` 提供异步 `sanitizeHtml`、`htmlToMarkdown` 和 `stripInvisibleUnicode`。文本模式通过 `provider-web-fetch` 的 `markdownToText` 转换 Markdown。纯文本归一化空白，合法 JSON 在输入不超过 65,536 个 UTF-16 码元且深度不超过 32 时缩进，解析失败按文本返回并附 `invalid_json`。

插件使用 `provider-web-fetch` 的 `wrapWebContent` 包装抓取正文、标题及搜索结果的自由文本。`externalContent` 标注 `untrusted: true`、工具来源与 `wrapped: true`，工具 `content` 和 `details` 从同一对象生成。抓取同时满足 `maxChars` 与 40 KiB UTF-8 序列化上限。标题包装前限 512 个字符，MIME 限 128 字符。预算不足时缩短信封内正文并重新包装，必要时裁剪或省略标题。`raw_length` 记录截断前的清洗正文字符数，`length` 记录最终信封内的正文字符数。联网结果不写入宿主机溢出文件。

### 出站、代理与预算

| 场景 | 出站规则 |
|---|---|
| `web_fetch` | Go 直连，`Proxy: nil`。拒绝 localhost 及其子域、`.local`、`.internal`、非公网字面 IP 和显式 IPv4-mapped IPv6 字面量。每次拨号先验证全部 DNS 结果，DNS 返回的映射地址先 `Unmap()` 再分类。拒绝回环、私网、链路本地与云元数据、CGNAT、`198.18.0.0/15`、未指定、多播、广播和保留地址。任一地址不合规就拒绝整次拨号，只连接已校验的精确 IP，并保留原主机名用于 HTTP Host、TLS SNI 与证书校验。最多 5 跳，每跳复核 URL 和地址，跨源时清除非基础请求头 |
| 固定搜索源 | Go 固定 Tavily、Brave、Exa 与 Bing 端点，模型仅提交查询与过滤条件。进程 `HTTPS_PROXY` / `HTTP_PROXY` 优先，命中 `NO_PROXY` 直连。未设置环境代理时，Windows 按请求读取当前用户 WinINET 静态代理，仅使用 `ProxyEnable=1` 下的 `ProxyServer`，支持单一代理、分协议配置和 `ProxyOverride` 的通配符与 `<local>`。PAC、WPAD 与集成代理认证不在支持范围。商业端点拒绝重定向，内置搜索仅允许在 `https://www.bing.com` 与 `https://cn.bing.com` 间或同源内跳转，最多 3 跳 |
| `searxng` | 用户保存基地址，禁止 userinfo、查询与片段，模型不能覆盖。独立直连客户端拒绝重定向。公网实例使用 HTTPS。HTTP 端点或显式本地名称、私有字面 IP 走本地类别，仅允许回环、RFC1918 和 ULA。每次拨号验证全部解析结果属于配置对应类别，禁止混合公网与本地地址，并拒绝链路本地及云元数据地址 |

这些出站规则适用于两个联网工具。脚本网络权限仍由脚本沙箱契约管理。

| 搜索源 | 请求与结果映射 |
|---|---|
| `builtin` | 默认免密钥。中文语言标签或包含汉字、假名、韩文的查询选 `cn.bing.com`，其余选 `www.bing.com`。先扫 HTML 的 `b_algo`，只解包两个固定 HTTPS origin 下的 `/ck/a` 链接。未取得条目时尝试 RSS，合法空 feed 可返回空命中，布局变化和风控保留错误。时间和国家条件用 `time_or_country_not_applied` 提示 |
| `tavily` | `POST https://api.tavily.com/search`，Bearer 密钥。`count`、`freshness`、`domains` 分别映射到 `max_results`、`time_range`、`include_domains`，从 `results[].content` 取得摘要，并请求 `include_published_date: true`。两字母语言及可选两字母地区子标签走 `language` 和 `filter_by_language: true`。其他语言形态或国家条件用 `language_or_country_not_applied` 提示 |
| `brave` | `GET https://api.search.brave.com/res/v1/web/search`，`X-Subscription-Token` 密钥。映射 `q`、`count`、`search_lang`、`country`，时间依次为 `pd/pw/pm/py`。追加 `site:` 条件后，查询最多 75 个空白分隔词、400 个 Unicode 字符，超限返回 `invalid_request` |
| `exa` | `POST https://api.exa.ai/search`，`x-api-key` 密钥。映射 `numResults`、`includeDomains`，按 UTC 计算 `startPublishedDate`，请求 `contents.highlights.maxCharacters: 1200`，将返回的 `highlights` 合并为摘要。语言与国家条件用 `language_or_country_not_applied` 提示 |
| `searxng` | `GET <base_url>/search?format=json`，无需密钥。映射 `q`、`language` 与 `day/month/year` 的 `time_range`。周过滤或国家条件用 `time_or_country_not_applied` 提示。HTTP 403 或无效 JSON 搜索结果返回 `invalid_response`，附提示实例需启用 `search.formats: [json]` |

内置、Brave 与 SearXNG 将域过滤拼为 `site:` 条件，拼接后超过 500 字符返回 `invalid_request`。Go 侧对两个工具使用单次超时上下文，默认 20 秒、内部最大 30 秒，覆盖 DNS、连接、重定向、RSS 降级和读体。每次 DNS 与拨号合计最多 10 秒，TLS 握手最多 10 秒，两者均受单次调用取消和超时约束。插件等待 35 秒，私有桥写超时为 45 秒。

Go 在 gzip 或 deflate 解压后限制响应体为 1 MiB。超限搜索响应以 `invalid_response` 失败，超限抓取保留有界正文并标记截断。抓取只接受 HTML、Markdown、JSON 和文本 MIME，媒体及二进制返回 `unsupported_content_type`。编码转换以 BOM、HTTP charset 和 HTML meta 提示确定编码，使用既有 `golang.org/x/text` 解码 UTF-8、UTF-16、GBK、GB18030 和 Big5 等编码。搜索与抓取分别缓存至多 64 条，TTL 15 分钟，键含配置修订、搜索源及规范化参数摘要。仅在 Go 完成 HTTP 响应、上下文未取消、调用与轮次仍开放且修订一致时写缓存。抓取在上游字节上限处截断时不缓存。SDK 包装期间后来发生的取消不撤销已完成的上游缓存项。

缺密钥、未配置端点分别返回 `missing_api_key`、`endpoint_not_configured`。出站与上游错误使用 `ssrf_blocked`、`auth_failed`、`rate_limited`、`upstream_error`、`invalid_response`、`timeout` 或 `cancelled`。响应不透传上游错误正文和凭据。

### 人工配置与只读状态

「设置 → 助手 → 联网搜索」通过本机会话认证保护的 `/api/workspace/web-search` 管理搜索配置。GET 返回脱敏状态。POST 校验 Origin、CSRF 和 `expected_revision`，冲突返回 HTTP 409、`revision_conflict`。可提交 `provider`、SearXNG 的 `base_url`、商业源的 `api_key` 或 `clear_api_key`。配置独立于轮次门禁。保存 HTTP SearXNG 地址时，回环或私有字面 IP 和显式本地名称可离线通过校验。其他 HTTP 主机名须在 2 秒内解析，且全部地址属于回环、RFC1918 或 ULA，否则返回 `invalid_request` 和消息键 `err.web_search.invalid_endpoint`。保存 HTTPS 地址无需 DNS。出站拨号始终按对应地址类别复核。

商用密钥用当前 Windows 用户 DPAPI 保存到新版本引用。配置原子提交后发布新快照并清空搜索与抓取缓存，等旧快照的解密读取结束后尽力回收旧文件。清除密钥先提交移除引用。提交失败时回收未提交的新密钥，活动引用保持原值。解密锁仅覆盖读取快照和密钥，出站 I/O 不持锁。搜索配置修订不参与 Gateway 指纹。

支持的平台声明 `web.search`、`web.fetch` 和 `limits.web_calls=4`。`workspaces_get`、`conversations_capabilities` 与专用人工端点均返回脱敏配置状态 `provider`、`revision`、`configured`、`has_key`、`endpoint_configured`。前两项将状态作为 `web_search` 子对象投影，工具总开关关闭后仍可读。内置搜索始终为已配置，商业源依赖活动密钥引用，SearXNG 依赖已保存地址。状态只表示已保存配置，在线可用性由真实请求确定。公开输出省略密钥、凭据引用及实例地址。

## 本机只读访问和路径验证

本机只读工具、脚本命令和编程协作者共用[私有目录清单](../../internal/platform/privatedirs/roots.go)。保护范围包括当前节点、同组开发节点和默认 Asterhand 数据目录、系统凭据与密钥存储、Tailscale 数据和用户级编程客户端配置。自定义节点数据目录时仍会保护默认目录。仓库根可用作工作区，即便仓库中包含开发节点。命令策略从实际工作目录解析可识别的相对路径，按具体目标检查受保护的子目录。合法的工作区、运行时临时目录和受支持的 Git 工作树按各入口的用途单独判定。此检查覆盖 Asterhand 经手的路径和命令参数，第三方客户端自身的进程隔离由其运行环境决定。

Asterhand 本机持续聊天服务单机个人用户。新增只读或信息获取工具的外部路径范围有疑问时，参考 Claude Code、Codex CLI、OpenClaw、Hermes Agent 的使用场景，优先允许直接访问非敏感本机数据，并针对明确风险约束目标。该原则同时用于实现和审校。见[个人助手本机只读访问决策](adr/017-host-readonly-filesystem-access.md)。

Windows 上，工具总开关开启时，`read_file`、`list_dir`、`search_files`、`read_pdf` 和 `read_image` 在按需询问（`standard`）与极速免审（`turbo`）下均可直接读取盘符绝对路径、`~/` 与相对工作区的 `../`。Go 从本机用户主目录展开 `~/`。用户可在原位置查看普通文件和目录，无需复制文件或审批。两种模式裁决的是 `exec_command` 对工作区外目录和系统能力的访问。`write_file`、`edit_file`、`apply_file_patch`、`memory_get`、`memory_search` 只访问工作区。公共 CLI/MCP 的 `workspace_files.*`、`artifacts.read` 及受控启动读取 `workspace.bootstrap` 使用原有工作区范围。

### 目标封存与 Windows 句柄复核

1. Go 拒绝无效 UTF-8、超过 1024 字节的路径、控制字符、字面 UNC（`\\server\share` 或 `//server/share`）、Windows 设备路径、URL、盘符相对路径、保留设备名和 NTFS ADS。词法落在工作区内部的目标，包括指向该目录树的绝对路径，使用 `DefaultRoot` 和相对路径键。它们继续用工作区的父目录与文件句柄规则，并与工作区写入按路径互斥。
2. 词法在工作区外的路径使用 `HostReadRoot`。Go 检查输入路径和解析后的路径，外部链接若指回工作区，返回 `unsafe_link`。`DefaultProtectedDirs` 覆盖 Asterhand 节点主目录（其中独立授权的工作区按 `DefaultRoot` 处理）、`~/.ssh`、`~/.aws`、`~/.gnupg`、`~/.kube`、`~/.docker`、`~/.npmrc`、`~/.pypirc`、`~/.netrc`、`~/.git-credentials`、`~/.vault-token`、`~/.config/gh`、`~/.config/gcloud`、系统 Keychains/keyrings，以及适用的 GitHub CLI 和 gcloud 应用数据目录。读取受保护目标返回 `sensitive_path_denied`。具体清单与路径保护策略由 [Go 路径保护](../../internal/platform/sandbox/pathguard.go)维护，规范路径与工作目录解析见 [path_resolve.go](../../internal/platform/sandbox/path_resolve.go)，显式提权动词检测见 [elevation.go](../../internal/platform/sandbox/elevation.go)。
3. Windows 以只读访问打开外部目标并允许读、写、删除共享，打开后调用 `GetFinalPathNameByHandle` 取得最终路径。禁止 UNC、非本地盘符形式及受保护目录，返回 `sensitive_path_denied`。最终路径落回工作区、偏离封存路径键或超出搜索子树时返回 `unsafe_link`。通过复核后从同一文件或目录句柄读取。外部普通 NTFS 硬链接（`NumberOfLinks > 1`）和 OneDrive 云目录可用。
4. 外部路径用规范化的绝对路径键参与调度，并按 Windows 大小写规则折叠。Go 按 `(Root, Key)` 封存已声明目标；单文件与媒体使用精确共享声明，列表使用直接子项共享声明，搜索使用子树共享声明。外部只读可与工作区写入并行。前台 `exec_command` 在两个根均持有子树独占声明，转后台后的释放与工作区写屏障沿用脚本调度规则。

### 外部目录列表与搜索

`list_dir` 对目录项稳定排序，在目录超过 10,000 项时返回 `directory_limit`。列表和搜索用只读属性权限核验子项句柄，跳过受保护、无法打开元数据和名称替代型链接/junction 子项。独占打开的文件仍可列出可读的元数据，内容搜索只读取能以文件读取权限打开的目标。外部结果返回斜杠规范化的绝对路径。`search_files` 采用 5 秒、10,000 项、64 MiB 内容读取及每页 100 项和 64 KiB 的限制。仅批量内容搜索按 `FILE_ATTRIBUTE_OFFLINE` 或 `FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS` 跳过未落盘云占位文件，显式读取可由系统按需下载。结果截断时，游标推进到处理过或明确跳过的最后一项；本页没有进展时返回 `timeout`。

## 提取聊天附件到工作区

`materialize_attachment` 对应 `attachment.materialize`。Windows 节点在工作区接入[会话归档](conversations.md#通用文件附件)时声明该能力。目标角色须启用工具，来自配对节点的轮次还须有执行授权。仅聊天的远端可以发送文件，无法让助手提取工作副本。会话 ID、角色和授权版本均来自当前轮次。模型只给出接收方的 `attachment_id`，不指定源路径或输出目录。

工作区服务为调用封存附件 ID，声明工作区根的独占子树访问权，只允许提取这一项操作。复制等待后台脚本退出和待审批写入解除阻塞。读取原件前和发布前都检查当前授权。私有暂存文件按块校验长度和 SHA-256，再以固定名称原子发布并继承工作区权限。单次复制限时 40 秒，遵守角色工作区总计 10 GiB 和 10,000 项的配额，独立于文本工具的 2 MiB 限制。超限返回 `workspace_limit`，用户仍可从聊天历史下载原件。

成功返回 `path`、`size` 和 `sha256`。副本是角色工作区内的持久普通文件，同一角色其他有权访问工作区的会话也能使用。文件名和内容均视为不可信输入，执行命令和脚本继续走 `exec_command`。找不到当前会话的原件时返回 `attachment_unavailable`，目标内容有改动时返回 `revision_conflict`。取消时清理未发布的临时文件，已经发布成功的副本保留。节点重启会回收遗留暂存文件并终止中断的调用，同一附件再次提取时只复用摘要相同的副本。

## 工作区媒体工具契约

### 路径、并发与读入限额

`read_pdf` 和 `read_image` 使用[本机只读路径规则](#本机只读访问和路径验证)，支持工作区与符合规则的外部文件。文件类型以头部签名识别。`read_file` 委托 OpenClaw SDK `read`，使用 2 MiB 文件桥，保留文本读取及 SDK 单张小图兼容行为。较大的媒体文件、PDF 解析或多图读取使用专用工具。

`read_pdf` 声明一个路径，`read_image` 按去重后的每个路径分别声明 `DomainFS / exact / S` 资源。目标的根和路径键记录在 `ReadTargets`，共用调度器处理资源冲突，无需写目标的前像捕获或 UTF-8 校验。两个媒体调用计入全局 `MaxActiveCalls = 8`。媒体子限额满时，新调用以 `media_limit` 等待。PDF 另受单槽限制，满时以 `pdf_limit` 等待。两个桥动作都使用 `ioSlots`，批次封存、取消和 `end` 保留控制槽。

| `Status().Limits` 字段 | 上限 |
|---|---|
| `pdf_bytes` | 20 MiB，每个 PDF |
| `image_bytes` | 10 MiB，每张图片 |
| `images_per_call` | 4 张去重后的图片 |
| `media_batch_bytes` | 20 MiB，每次媒体调用累计读取 |
| `media_calls` | 2 个并发媒体调用（`MaxMediaCalls`） |
| `pdf_calls` | 1 个并发 PDF 调用（`MaxPDFCalls`），同时占用一个媒体槽 |
| `pdf_memory_bytes` | 512 MiB，每个 Windows PDF 进程的提交内存 |

`media/read` 仅服务 `read_image`，`media/read_pdf` 仅服务 `read_pdf`。Go 在 `PhaseRunning` 验证会话、轮次、策略、取消状态、调用身份及封存路径。缺失文件返回 `not_found`，非普通文件返回 `not_file`。`Stat` 确认单文件大小后，Go 在调用锁内按文件大小原子预留批量预算并登记路径，重复读取返回 `duplicate_read`，累计超限返回 `batch_limit`。读取分配受预留大小约束，探测到增长超出预留返回 `file_too_large`。读取、取消检查或魔数准入失败会回收本次预留和路径记录。

PDF 须在前 1024 字节内包含 `%PDF-`。图片只接受 PNG、JPEG、GIF、WebP、BMP 五种头部签名。SVG、HTML、ICO 和 TIFF 等其他类型返回 `unsupported_media_type`。PDF 原始字节由 Go 直接送入 Worker，避免原件经过 Gateway 的 JSON 桥往返。

### PDF 参数与隔离解析

`read_pdf` 支持 `path`（别名 `file_path`）、`pages`（例如 `1,3,7-10`）、`maxPages`（别名 `max_pages`，1–20，默认 10）、`mode`（`auto`、`text`、`images`，默认 `auto`）及 `maxChars`（别名 `max_chars`，500–40000，默认 24000）。页码从 1 起算，最多 50 个逗号分隔段，页号上限 100000，惰性展开到去重页数上限。省略 `pages` 时从第一页开始按 `maxPages` 选择。文本按页标记，超预算或所选页超出文档范围时标记 `truncated`。元信息字段去除控制字符并限长。

- `text` 只提取文本。`auto` 逐页提取文本，去空白后少于 60 字符的页列为疑似扫描页或图示页。视觉模型最多收到其中前四页的渲染，未渲染的页号保留在结果中。`images` 在视觉模型下最多渲染选定的前四页。
- 纯文本模型的 `auto` 在遇到疑似扫描页时保留已提取文本、未渲染页号和 `model_no_vision`。纯文本模型的 `images` 跳过文本提取与渲染，返回页数、元信息和 `model_no_vision`。
- PDF 密码由用户在本地解密时处理。工具参数无密码字段，解析器需要密码时返回 `pdf_password_required`。

Go 每次调用只准入一次 PDF 解析，从准入起使用 25 秒上下文。Worker 复用锁定运行时中的 `clawpdf` 公开入口，通过 Windows `SpawnAttachedJob` 挂起启动并绑定独立 Job Object 后再恢复。Job 启用关闭时终止、512 MiB 进程内存上限和 1 个活动进程上限。Node 参数 `--max-old-space-size=256` 另限制 V8 堆。Worker 使用系统临时目录作为工作目录，只继承三条标准管道及 `SystemRoot`、`TEMP`、`TMP`、`ASTERHAND_CLAWPDF_URL` 这组显式环境变量。Job Object 约束资源与进程生命周期，文件授权在 Go 桥中核对。

stdin 帧为四字节大端 JSON 选项长度、UTF-8 选项和原始 PDF。Worker 输出单个 UTF-8 JSON，整包小于 12 MiB。Go 对 stdout 的硬上限为 16 MiB，对 stderr 保留至多 16 KiB 诊断并排空余量。取消、超时和启动或 I/O 错误触发 `TerminateJobObject`。只要创建过程返回非零进程句柄，Go 就执行 `WaitForSingleObject(process, INFINITE)`，确认 `WAIT_OBJECT_0` 后才关闭进程句柄和释放在途计数。退出确认失败时保留占用并重试确认。运行时缺失、可识别的内存超限与其他解析错误分别返回 `pdf_runtime_unavailable`、`pdf_memory_limit` 与 `pdf_parse_failed`。PDFium 的 `malloc failed` 诊断也映射为 `pdf_memory_limit`。

Worker 按向上取整后的宽高限制渲染，首档最长边 1600 像素、160 万像素，放不下时降到最长边 1024 像素、70 万像素。单页 PNG 最多 2.5 MiB，累计 PNG 最多 8.5 MiB，输出同时校验实际 base64 长度并为文本及封装预留 64 KiB。预算不足的页可省略并标记 `truncated`。插件对超过 750 KiB 或剩余输出预算的 PNG 尝试 JPEG 压缩。插件从 `read_pdf` 入口起使用同一 25 秒截止时间覆盖私有桥请求与后续 JPEG 压缩。请求按剩余时间设置等待上限，传输层超时返回 `timeout`。返回的结构化结果含规范化的 `mode`。

### 图片参数、视觉降级与编码配额

`read_image` 可组合 `path`（别名 `file_path`）和 `paths`，接收 1–4 张图片，允许混合工作区与外部路径。插件按归一化路径去重并保留输入顺序，Go 封存按 `(Root, Key)` 检查规范身份，仍重复时返回 `duplicate_target`。`detail` 为 `low`、`auto` 或 `high`，默认 `auto`，对应目标最长边 1024、1600 或 2048 像素以及单图预算 300 KiB、750 KiB 或约 1.2 MiB。`maxSide`（别名 `max_side`）可将目标最长边显式设为 256–2048 像素。

一次调用共用 20 秒截止时间，覆盖 Go 读取、头部探测和图像压缩。`getImageMetadata` 校验正宽高及 2500 万像素上限，失败返回 `invalid_image` 或 `image_too_large`。`modelHasVision` 由节点已选模型派生，当前只有 `deepseek/deepseek-flash` 开启。纯文本模型获得图片路径、MIME 类型、宽高、字节数以及 `model_no_vision`，跳过编码。

视觉模型收到重编码后的原生图像块。PNG、BMP、GIF 优先走 `optimizeImageToPng`，其 resize 网格上限为 `maxSide`。JPEG、WebP 与 PNG 回退走 `optimizeImageToJpeg`，由 `imageCompression.models[].maxSidePx` 传入同一上限。插件重新探测输出宽高并核对单图与剩余字节预算。所有附图的原始字节合计最多 3 MiB，无法纳入尺寸或字节预算的图像省略并标记 `truncated`。有效文件头后面的像素数据仍可能损坏，若所有适用编码路径均因解码失败而无法生成图像，调用返回 `invalid_image`。编码服务不可用时直接返回 `service_unavailable`。媒体工具的首块结构化 UTF-8 JSON 最多 48 KiB，`details` 只保存结构化结果，base64 只存于 `content` 的图像块。

图像编码模块以 `inFlightImageEncodes` 独立限制最多 4 个在途 SDK 编码，满额直接返回 `media_encoder_busy`。工具取消或达到截止时间可以立即停止等待，SDK Promise 实际结算前仍占编码槽。Go 请求纳入轮次排空，SDK 编码由该模块单独计数。此约束同时适用 `read_image` 和 PDF 页的 JPEG 回退。

## 文件边界、预算与版本

工作区路径校验覆盖祖先与最终文件、junction/symlink、硬链接、UNC、设备命名空间、NTFS ADS、大小写和尾随点或空格。工作区内使用固定根和祖先句柄验证真实身份，并覆盖检查后替换链接的竞态。外部只读采用[本机只读访问和路径验证](#本机只读访问和路径验证)定义的独立根及句柄复核。

首批初始预算（实现时集中定义带单位的领域限制；变更须同步验证）：

| 项目 | 上限或策略 |
|---|---|
| 单个可变更文本文件 | 2 MiB UTF-8；超过拒绝修改，读取可有界分页 |
| 一次补丁/批操作 | 最多 32 个目标、总新旧内容 16 MiB；前像不完整即不修改 |
| 文件发现/内容搜索 | 每页 100 条、64 KiB 响应；每次最多扫描 10,000 项/64 MiB 内容、5 秒；达到上限返回截断与继续依据 |
| 工作区托管数据 | 每个角色 10 GiB、10,000 文件及目录；新增父目录也计数；禁止增加已超限的用量，允许读取、删除与缩小文件 |
| 版本存储 | 1 GiB；最近 30 天且每文件最近 20 个版本，先达到者触发清理；活动/未知记录固定保留 |
| 轮次 | 沿用现有 10 分钟预算，新增最多 500 次工具调用；达到上限停止新调用并收尾 |
| 活动元数据 | 每调用摘要最多 8 KiB，总额 64 MiB；记录按 30 天清理，未收尾固定保留；不足时拒绝新工具轮次 |

搜索对大目录使用可推进的游标/扫描预算，regex 必须有线性时间实现或显式超时，忽略内部索引、版本和秘密区域。文件结果和预览保持当前公共 IPC 响应上限；大文件通过有界片段读取，不扩大桥的单帧上限。

每次修改在同一 workspace 修改租约内：校验范围/修订 → 预留容量 → 持久化调用身份及前像/不存在标记 → 原生工具执行 → 核对实际文件状态 → 记录逐文件后像摘要和结果。成功证据来自工具执行与受管文件核对，不从模型文字提取。快照由服务直接复制字节，不运行 Git、PowerShell 或用户脚本。

准入只固定已有祖先并记录缺失的父目录，不创建目录；全部目标校验和初始日志持久化后，实际写入才创建、验证并固定新父目录。日志中的 new_parent_directories 列出准入时缺失且可能在部分完成后保留的目录；文件恢复不递归删除它们。已知的新内容按增量预留，原生 edit/apply_patch 的保守长度用于单批上限；实际字节增长在每次发布前复核，覆盖中途的临时增长。删除和不增加用量的覆盖不因工作区已满而被拒绝，仍须满足前像与版本存储限制。

workspace 租约只协调节点内入口；外部程序仍可同时改动普通文件。前像、预期修订与实际覆盖/删除必须由同一文件身份上的原子条件修改，或与原生工具配合的已验证排他访问保证一致：条件修改在提交副作用时比较已持久前像对应的修订；排他访问从读取前像持续到修改完成，期间阻止外部原地写入、删除或替换。不存在目标使用不可覆盖的条件创建，移动同时校验源与目标。仅等待 before hook、再次计算摘要或无条件原子替换文件都不足以通过。该规则同样覆盖公共 mutate、restore 和记忆写入；多目标可逐项提交，但每项都须在真实修改时满足条件。

G3 必须在真实 Windows 上证明所选原生实现能在该保护下正常写入，外部竞争得到明确冲突/拒绝；用共享模式把原生工具自身一并挡住不算通过。锁获取受操作预算限制，取消/失败按实际收尾释放资源。无法配合的写入能力保持不可用，按计划重新评估范围，不自行重写原生工具。

Windows 工作区服务对修改调用从读取前像到发布结果持续持有目标及父目录排他句柄（`share = 0`），阻止原地写入、替换和父目录改名；对工作区内的纯读调用采用独立句柄、`FILE_SHARE_READ`（仍拒绝外部写入与删除）及 `ReadAt` 定位读取，允许同文件内部纯读并发且禁止跨调用借用句柄。修改写入私有新文件，将旧文件移入受管暂存目录，再以不可覆盖的句柄重命名发布；提交前检查目标是否仍为空。Windows 允许外部进程为已打开文件新建硬链接，新文件发布保证该别名仍指向未修改的旧内容。原目标已存在硬链接或 reparse point 时拒绝读取和修改。服务支持受管目录中的长路径及 Unicode，拒绝调用方传入 device namespace。该实现只约束文件 I/O，不提供脚本执行隔离。

已有父目录即使被外部程序原地设为 junction，也不能让后续 I/O 跟随新目标：每级子项通过 NtCreateFile 相对已固定父句柄打开，发布通过 NtSetInformationFile 相对目标父句柄重命名，不重新解析整条目标绝对路径。遇到无法解析的目录变化时拒绝操作，无法确认的结果保留 unknown；私有暂存目录由节点拥有。

### 工作区脚本沙箱、敏感目录保护与跨平台一致契约

Windows 使用 NTFS 短名的临时目录也可作为工作区的上级目录。[工作区服务](../../internal/workspace/service.go)初始化时先统一工作区和版本目录的长名，后续配额、父目录创建和文件句柄检查共用相同的根目录。工具传入的相对路径仍需逐级核对实际文件名，拒绝工作区内的短名别名和目录联接。

[脚本路径检查](../../internal/platform/sandbox/pathguard.go)识别短名和长名两种拼写，按原命令中的字符位置拆分带空格的路径。目录规则加载时同步展开现有短名，允许、询问和拒绝都按相同规则比较。显式授权的子工作区可用，保护目录及其他子目录仍受限。命令授权继续绑定审批时确认的可执行文件完整路径。

受限脚本执行通过跨平台 `internal/platform/sandbox` 接口封装平台差异，保持上层工具语义、调度、取消与对账体验一致：

| 平台 | 隔离机制 | 写限制与管道 | 敏感目录读写边界（平台分层事实） | 进程树终止 |
|---|---|---|---|---|
| Windows（已实现） | Tier 1：`CreateRestrictedToken(DISABLE_MAX_PRIVILEGE \| LUA_TOKEN \| WRITE_RESTRICTED)` + Medium IL + `S-1-9-*` + `S-1-5-33` + `LogonSID` + `S-1-1-0 (Everyone)`<br>Tier 2：`OrdinaryToken()`（Medium IL `S-1-16-8192`，剥离管理员组与高危特权，零 UAC） | Tier 1 仅放开 `workspace` 与 `<journal>/sandbox-temp` `Modify`；Tier 2 运行期受当前普通用户 OS ACL 管辖，启动前执行外部目录/声明 `workdir` 白名单校验、原生 `TEMP`/`TMP` 与完整系统 Schannel HTTPS（拒绝对全盘/系统顶级目录授宽规则） | 环境变量剥离 + 桥令牌不落盘 + 启动前（含工作区引用脚本）`<HomeRoot>`/常见用户凭据目录硬拦截（`sensitive_path_denied`）+ 显式 UAC 提权动词拦截（`elevation_verb_denied`）；Tier 2 统一在启动前以 `FILE_SHARE_READ` 锁定并完成 `TOCTOU` 原始请求重解析与 `<= 16 MiB` 脚本/`<= 64 MiB` 可执行入口 SHA-256 校验（排除纯数据大文件）、经串行取消门禁启动后再发布规则与返回只读 `escalated`/`approval_mode`/`user_approved`/`approval_decision`/`approval_wait_ms` 元数据（持久规则保存失败独立返回 `rule_persist_error` 告警且保留执行结果；仍不宣称从内核阻断同用户普通代码读/DPAPI） | `PROC_THREAD_ATTRIBUTE_JOB_LIST` + Kill-on-close 具名 Job Object（Tier 2 为 `Local\Asterhand.Exec.<id>`） |
| macOS（契约已对齐，未实现/未验证） | 预期 `sandbox-exec` 动态 Seatbelt SBPL | 预期 `(deny file-write*)` + 仅允许工作区/`sandbox-temp`/`/dev/null` 等 | 预期内核级 `(deny file-read* file-write* ...)`；SIP 与运行时签名兼容性待二期实机验证 | 预期 `-pgid` `SIGKILL` |
| Linux（契约已对齐，未实现/未验证） | 预期 Bubblewrap (`bwrap`) user/mount namespace | 预期工作区与 `sandbox-temp` `--bind` 读写，其余 `--ro-bind` | 预期 `--tmpfs` 覆盖遮蔽自管凭据与用户敏感凭据目录；Ubuntu 24.04+ AppArmor userns 限制待二期实机验证 | 预期 `--die-with-parent` + `-pgid` `SIGKILL` |

第一阶段默认允许出站网络，单次脚本最长执行 `600` 秒（默认 `120` 秒）、同步转后台阈值最多 `30` 秒（默认 `10` 秒，单次 HTTP 轮询等待切片上限 `2.5` 秒）、每流（stdout/stderr）保留上限 `256 KiB`（支持 UTF-8 / UTF-16LE / 中文 Windows GB18030 流式解码），单轮次最多同时运行 `8` 个并发脚本会话（进程退出或被杀即立即归还名额，受单轮 `500` 次总工具调用预算约束），`<journal>/sandbox-temp` 共享 `256 MiB / 10,000` 项上限并由 `2s` 看门狗监护，全部与对话 `turn` 生命周期绑定。Windows 清理环境中默认注入 `GIT_SSL_BACKEND=openssl` 以保障 Git HTTPS 正常执行；系统 Schannel/SSPI 工具（原生 `curl.exe` 报 `SEC_E_NO_CREDENTIALS` / `0x8009030E`，或 PowerShell `Invoke-WebRequest` 报 `"The underlying connection was closed"`）由服务端识别并返回 `tls_hint: "windows_schannel_restricted"`，引导改用 Python/Node HTTPS。

[前台等待](../../internal/workspace/exec/foreground.go)结束时，已退出的脚本直接返回结果。仍在运行的脚本转入[后台会话](../../internal/workspace/exec/background.go)时，先保存独立的活动记录，再增加后台计数并通知等待退出的协程。此后启动请求结束不影响脚本。[轮询](../../internal/workspace/exec/control.go)默认按会话游标增量读取，显式指定偏移量时可重读输出，保留原游标。

进程退出可以释放本轮的并发名额。轮次释放前，`process_control` 仍能查询已退出的会话。同轮其他脚本后来触发配额限制时，已退出会话保留自己的终态和退出原因。后台协程还要完成[工作区对账](../../internal/workspace/exec/quota.go)和终态记录处理，才会减少后台计数并唤醒调度器。[轮次清理](../../internal/workspace/exec/shutdown.go)同时检查审批、进程树和后台收尾状态，避免下一轮过早接管工作区。

脚本结束后由服务端统一执行 `reconcileAfterExec`：推进 `publishGen` 并重算工作区磁盘占用与文件计数（忽略且记录非预期 reparse point 为 `unsafe_links_detected`）；若工作区超出 `10 GiB` 或 `10,000` 项上限则锁存 `overQuota` 状态阻塞后续工具写入增长直至精简，且 `workspace_versions.restore` 在携带脚本前旧文件修订时必触发 `revision_conflict` 而不会静默覆盖脚本成果。

多文件补丁可能部分完成；版本记录覆盖所有预计目标，记录每项实际状态，不承诺整批事务。异常中断不自动回滚；标记待核对，在确认原进程停止和文件状态前锁住修改入口。恢复也是新的显式操作：携带稳定操作身份、版本 ID 和当前文件修订，校验后备份当前版本，再写回前像或恢复“不存在”。外部改动造成摘要冲突即拒绝；恢复重复请求返回原收据，身份异内容冲突。恢复失败也保留逐项结果。

## 会话、执行事件与恢复

首批同一 workspace 所有获工具授权的轮次串行（包括可能写记忆的轮次），搜索/产物读取和纯历史查询不占修改槽。默认工具会话在整轮与收尾期间持有租约，不根据模型尚未调用 write 就提前允许另一个工具轮次。现有入队与容量规则保持，停止和核对留独立通道。

公共事件包含 workspace/conversation/turn/call 身份、策略修订、单调顺序、状态、简短目标摘要（`summary`，由工具定义显式声明可展示的参数白名单并归一化为有界单行文本）、只读 `approval_mode`/`detail` 与结果/产物引用。不公开原生 token、内部提示词、隐藏推理、完整工具入参（如写入正文、编辑前/后文本、补丁差异块）或秘密。工具状态为 started/queued/awaiting_approval/completed/failed/denied/cancelled/unknown（工作区操作记录保持 `State = "started"` 并通过 `Phase` 细分排队、运行与等待确认，实时与历史视图共用 `ProjectToolActivity` 将 `PhaseQueued`、`PhaseAwaitingApproval` 及 `denied_by_user`/`policy_denied` 分别映射为 `queued`、`awaiting_approval` 与 `denied`，将 `approval_timeout` 映射为 `failed`）；轮次终态依据原生明确终态及工具收尾，不能凭出现 assistant 消息判完成。

会话正文和原生工具正文仍归 harness。若原生历史不能稳定回读活动，节点只存有界活动元数据、结果引用及操作日志，和文件版本日志同域管理；不复制完整 transcript。UI 实时事件丢失后用游标/快照补读；历史中保留部分完成与未知标记。无法还原完整输出时给摘要/可读取产物和明确限制，不伪造连续事件。

聊天中的文字和工具调用按原生可见历史及消息内的内容顺序显示。工具项属于原消息；只有工具的消息直接显示工具项，隐藏推理和没有可见内容的记录不生成空助手气泡。各工具按自身定义声明的 `display` 规则仅从目标参数生成有界单行 `summary`（历史旧名按对应新工具映射，工作区路径显示相对路径，外部绝对路径与 `~/` 路径仅显示文件名，缺省或无合适目标时可为空）。调用 ID 由原生 run 与 call ID 固定生成，工具结果按同一轮次匹配；节点操作记录只有在会话、轮次和工具名都一致时才补充状态、缺失时的缺省摘要与声明进度，不追加或移动工具项。原生明确失败不被操作记录中的完成覆盖；没有对应结果或记录时显示未知。状态刷新只更新原节点，正文和公式缓存保持。

历史中的工具元数据也计入 64 KiB 页预算及界面 2 MiB 窗口预算；补充操作记录时为外层响应预留 4 KiB，预算不足先省略进度细节（分页仍超限时再裁剪可选 `summary`），保留调用身份和状态。历史内容不包含完整工具入参、未声明字段、原始工具输出、文件前像、操作诊断或隐藏推理。`messages.list` 读取会话内可见的有序文本/工具块，混合消息的文本段 ID 可交给 `messages.get`；完整活动、文件和恢复信息仍通过原有受工作区授权控制的接口读取。顺序与分页场景见[聊天历史顺序与分页](../development/features/chat-history-timeline/plan.md)，工具目标摘要规格见[聊天工具调用目标摘要](../development/features/chat-tool-call-summaries/plan.md)。

停止针对明确 turn；已经修改的文件保持，停止不等于撤销。所有工具统一遵循四级中断契约：
1. **排队与等待项**：`CancelTurn` / `CancelCall` 立即关闭准入并以 `cancelled` 退出等待队列；
2. **原子单文件修改（`write_file`/`edit_file`/`apply_file_patch`）**：保持当前文件临时写与重命名原子边界，关闭同批剩余目标继续进入；
3. **长目录搜索、记忆检索、联网 HTTP 和媒体读取**。会话停止先调用 `CloseTurnAdmission` 关闭本轮 Go 准入并发出在途取消信号，再向 Gateway 发送 `chat.abort`，最后调用 `CancelTurn` 排空 Go 请求。Web 排空等待网络连接与响应体收尾，PDF 排空等待内核确认进程退出，图片排空等待 Go 读入结束。Gateway 传给插件的取消信号可结束插件对图像编码的等待，未结算的 SDK 编码继续占用独立槽位。控制动作继续完成收尾。
4. **脚本进程与 Turn 内后台会话（`exec_command`/`process_control`）**：所有脚本会话均归属 `execManager` 与当前 `turn`，并在转后台时以 `<journal>/es_*.json` 持久跟踪直至异步终态落盘；单独工具取消（`CancelCall`）、用户停止（`CancelTurn`）、模型结束轮次（`ReleaseTurn(turn, true)`，`stopped=false` 时直接返回 `cleanup_pending` 且不误杀在途脚本）或节点退出（`RuntimeStopped`）时，严格在 `s.mu` 锁外并行终止全部活跃进程树（`TerminateJobObject` / `-pgid`）、执行有界管道排空（`<= 1500ms`）、清除只读属性后清理 `sandbox-temp` 并完成工作区对账；全部进程确已退出且排空后即使对账/落盘出错亦置 `s.blocked = true` 并释放 `s.turn` 返回 `nil`，避免状态观察永久阻塞在 `"running"`。

超时、Gateway 重启或节点崩溃后按原 call/run 身份核对，有副作用且无法确认结果的操作保留 `unknown` 和工作区对账要求。用户确认原执行停止后可显式处置，不自动重放调用或轮次。

`web_search`、`web_fetch`、`read_pdf`、`read_image` 统一走只读收尾。`ReleaseTurn(turn, true)` 在确认原生轮次停止后关闭准入并排空在途请求，将遗留调用记为 `cancelled`、`turn_released`。Gateway 已退出时，`RuntimeStopped` 同样关闭 `read_file`、`list_dir`、`search_files` 的准入，等待 Go 读盘、枚举或搜索返回后再释放声明。这七项只读工具以 `cancelled` / `runtime_stopped` 收尾，`Open` 将其崩溃遗留的 `started` 或 `unknown` 记录恢复为该终态。只读 `End` 日志写入失败会返回错误，这些记录不触发工作区 `blocked`。PDF 在内核确认退出前保持在途计数和调度槽，避免重启或释放轮次提前放行下一个 PDF。

有副作用的操作在确认原进程树停止后释放运行租约。终态落盘失败时保留 `unknown` 及人工对账要求，避免以残留 busy 阻止恢复。

## 产物与 UI/CLI/MCP

产物引用绑定节点、workspace、会话/轮次和创建时文件修订；路径只是内部定位信息。每次读取重新验证授权、真实文件身份和修订；已删除/改动返回明确 stale/not_found，可另取当前版本。模型输出的 Markdown 路径不能自动取得宿主文件下载权限。

首批日常界面在设置“助手”页提供总开关、开启后可见的两项确认方式单选（“按需询问（推荐）/ 自动允许（极速）”）以及“空态隐藏、单行一键移除”的已始终允许项目；快捷聊天在需要时内联展开简洁确认卡片并支持 `极速免审` 轻量提示，拒绝或取消时立即折叠恢复。文件目录/搜索、读取/下载、版本列表、显式恢复和未知操作核对仍保留在公共 CLI/MCP，不额外增加复杂规则编辑器或独立文件管理器。

统一 Web 的“设置 → 助手”通过专用人工 API (`/api/workspace/permission`) 承载以上三类管理：总开关保存修订并在停止忙状态后从下一代 Gateway 生效；确认模式开关与规则移除通过 `TrustRevision` 毫秒级热生效且清理被覆盖的会话缓存，不中断或重启正在连接的 Gateway。活动状态（含 `awaiting_approval` 与审批元视图）变化推进单调序号，客户端按调用 ID 原位更新。文件公共读取与目录搜索上限维持 32 KiB 响应与 2 MiB 单文件读写上限。

CLI/MCP 与 UI 复用同一工作区服务。公共 CLI/MCP 文件和产物读取保持在授权工作区。`workspaces_get` 和 `conversations_capabilities` 只读返回能力与脱敏搜索配置，`turn_activities_list` 等入口读取活动。`web_search` 摘要脱敏查询中的 token 与 key 模式，`web_fetch` 摘要只保留主机与脱敏路径，剔除查询、片段和 userinfo。快捷聊天将两者分别归类为搜索和查看。`read_pdf` 的摘要可附页码范围，`read_image` 的摘要最多列出三个去重后的目标（工作区相对路径或外部文件名）并在有余项时标出数量，两项均归类为查看。公共历史保留工具状态与摘要，原生图像块供模型理解。修改搜索设置、切换确认模式、批准提权票据和移除信任项目均由人工入口处理。

## 验证与演进

验证按能力分层，分别见[文件工具](../development/features/local-runtime-tools/validation.md)、[受限脚本](../development/features/workspace-script-execution/validation.md)、[受控提权](../development/features/workspace-script-escalation/validation.md)、[联网工具](../development/features/chat-web-tools/plan.md)、[本机路径只读访问](../development/features/host-readonly-access/plan.md#验证与维护)、[工作区媒体读取](../development/features/chat-media-tools/plan.md#验证与维护)和[持续会话平台工具](../development/features/chat-platform-bridge/plan.md#8-验证与验收计划)。macOS/Linux 沙箱实机适配、聊天图片展示与发送、外部 MCP 客户端与受控浏览器按独立计划演进。

[工作区工具细粒度并发计划](../development/features/workspace-tool-concurrency/plan.md)已在保留同工作区工具轮次串行的前提下实现轮内不冲突资源并发；在此底座上，[第一阶段计划](../development/features/workspace-script-execution/plan.md)与[第二阶段计划](../development/features/workspace-script-escalation/plan.md)分别交付受限工作区沙箱及受控 Tier 2 提权调度（含票据等待期间阻塞同轮受管文件写入的 `approval_pending` 屏障与 `reconcileAfterExec` 修订保护）。详细并发设计与验证见[资源调度设计](../development/features/workspace-tool-concurrency/design.md)与[并发验证方案](../development/features/workspace-tool-concurrency/validation.md)。

## 持续会话平台工具

`coding_harnesses_list` 通过 `capabilities.service_tiers` 声明各 Harness 支持的速度档位，带 `harness_id` 和 `include_models=true` 时可读模型级速度档位。`coding_worker_create` 与 `coding_worker_send` 的新任务动作支持[速度选择](../automation/usage.md#为-codex-worker-选择速度)。本机和远端聊天均由接收节点使用自己的目标 Harness 配置和授权，插话不改变当前速度。

启动时生成的通用提示不列举静态的节点工具。每轮构建提示时，工作区插件从同一份轮次策略计算工具白名单和节点委派说明。仅在本轮确实可用时说明如何选择节点、发消息与续聊。受委派轮次、仅聊天的远端请求和无活动轮次都不声明可再次委派。工作区设置页的能力清单仍描述整个节点的配置。

持续会话通过私有认证桥访问预注册命令、编程协作者和配对节点聊天。能力随工具总开关和对应领域服务状态投影。命令、协作轮次和远端对话的状态由各领域服务保存，聊天轮次结束后可通过返回的 ID 回查。模型提供的参数必须经过动作和摘要封存，同一调用只能认领一次。

平台桥沿用现有命令、Harness 工作区和目标节点聊天与执行权限。涉及人工审批的动作继续由用户完成。平台输出属于外部数据。遇到提交状态不明时先按领域记录对账。多动作工具从共享 Schema 自动生成分动作必填/可选参数及默认分支说明，参数校验失败返回可定位的 `invalid_request` 提示。工具结果使用 32 KiB UTF-8 JSON 预算，命令日志在单次响应内批量打包并合并相邻同步骤同流文本，游标按实际交付位置继续（向前翻页 `prev_cursor` 以原页起点为上界，抵达上界返回 `truncated: false` 避免重复尾页）。并发、排空与故障恢复约束见 [平台工具桥接 ADR](adr/018-chat-platform-narrow-tool-bridge.md)。

| 子系统 | 聊天工具 | 权威状态 |
|---|---|---|
| 本机命令 | `local_commands_list`、`local_command_run`、`local_command_run_status` | 注册表、实时运行、保留的运行历史与日志。已启动但历史保存失败时返回运行 ID 和 `history_save_failed`。 |
| 编程协作者 | `coding_harnesses_list`、`coding_workers_list`、`coding_worker_create`、`coding_worker_send`、`coding_worker_wait` | Harness 启用和工作区写权限、协作者及轮次状态、人工审批。只读协作者有效审批模式为 `deny_escalation`。 |
| 节点与角色 | `nodes_list`、`node_chat_send` | 用户要求联系同节点其他角色或配对节点角色时，先用 `nodes_list`（支持角色级分页与简介裁剪）确定目标，再发送 `target_node_id`、可选 `target_role_id`、文本 `text`，续聊传 `conversation_id`（必须匹配持久化委派关系，禁止本机角色自委派）。返回节点、角色、会话与操作 ID，回复和后续执行结果自动回信至原会话（同节点本地委派独立于 `PeerListen`）。接收端按目标角色权限与配对授权执行，助手委托的轮次不得继续转发。 |

动作上限为每轮最多 4 个并行平台调用，共享全局 8 槽限额。等待与模型目录探测的桥接请求最长 30 秒，其余调用最长 15 秒。停止回复会关闭本轮调用准入并取消在途观察。运行、协作者轮次与远端回复由相应的领域操作管理。

节点关闭时先关闭平台准入并发出取消信号。`ConversationRuntime.Close` 在 Gateway 停止步骤后给 `DrainPlatform` 最多 15 秒。排空超时返回截止时间错误。命令和 Worker 服务关闭后，`App.Close` 再给排空最多 5 秒。第二次仍超时时，`App.Close` 返回包含排空错误的结果并保留任务状态库，由一个后台收尾协程在平台准备和领域调用实际退出后执行 `Store.Close`。

平台活动按服务端提交证据落终态。已确认提交时，助手保留领域结果和运行 ID，即使活动结束回执失败。仍不明的活动按 30 天常规保留策略回收。使用领域记录识别先前工作，再决定是否发起新操作。远端助手消息的发送凭据由宿主管理。接收方的聊天权限、执行权限和会话归属由接收方验证。回信属于当前会话的外部数据。
