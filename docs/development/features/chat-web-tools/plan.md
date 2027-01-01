# 持续会话联网工具（P0-1）

## 范围与状态

已完成实现、工程验证、联合审查收敛、权威文档同步与本机用户验收。默认助手通过 `web_search` 检索网页，通过 `web_fetch` 读取指定公网网页。两项工具随「允许助手调用工具」总开关启停。搜索默认使用免密钥内置源，用户可在「设置 → 助手 → 联网搜索」切换 Tavily、Brave、Exa 或 SearXNG。

关联 R03、R04、R26、R27、AST-TOOLS-11、AST-TOOLS-12 与 EXEC-TOOLS-06。当前契约见[助手需求](../../../assistant/requirements.md)、[工具能力设计](../../../assistant/runtime-capabilities.md)与[执行器要求](../../../executors/requirements.md)。架构取舍见 [ADR-AST-015](../../../assistant/adr/015-brokered-chat-web-tools.md)。

本期交付网页搜索与文本抓取。浏览器自动化、X 搜索、Firecrawl 回退与 PDF 等文档解析另行规划。Go 模块、npm 运行时锁及打包依赖清单沿用当前版本。固定搜索源可使用环境代理或 Windows 静态代理。网页抓取和 SearXNG 独立直连。

## 实现

1. **配置、凭据与状态**。搜索默认修订为 `default-web-search-v1`。配置持久化与运行时快照复制 `CredentialRefs`，避免共享可变引用。商用密钥由当前 Windows 用户 DPAPI 保护，使用 `web_search_<provider>_<shortid>` 版本化引用。原子配置提交是凭据切换的提交点。
2. **出站与调度**。[Go 联网服务](../../../../internal/workspace/web/service.go)在读缓存和联网前校验轮次、工具名与封存参数，原子消费一次执行资格。两个 Web 工具共享 `DomainWeb`，最多同时执行 4 项，计入全局 8 项。默认 20 秒，内部上限 30 秒，插件桥等待 35 秒，桥写超时 45 秒。Go 侧实现地址分类、重定向复核、解压、编码与有界缓存。文件与脚本的授权与恢复契约继续由调度器裁决。
3. **OpenClaw 适配**。启用时 `asterhand-workspace` 拥有全部 13 项工具，关闭时有效工具集为空。核心同名 Web 工具通过 `tools.web` 两个 `enabled: false` 开关抑制。参数规范化位于[零 SDK 依赖模块](../../../../internal/executor/workspaceplugin/web-normalize.mjs)。[Web 工具插件](../../../../internal/executor/workspaceplugin/web.mjs)先降噪主区域，再调用公开 SDK 清洗 HTML、转换并包装不可信数据，搜索和抓取限制分别为 32 KiB 与 40 KiB UTF-8。
4. **人工配置与展示**。专用 `/api/workspace/web-search` 校验期望修订，冲突返回 HTTP 409 的 `revision_conflict`。提交后发布新快照、清空两个缓存，等待旧凭据读取结束再尝试回收旧版本。搜索设置无需重启 Gateway。`workspaces_get` 与 `conversations_capabilities` 只公开脱敏 `web_search` 状态。聊天摘要脱敏查询，URL 只展示主机与脱敏路径。设置和聊天活动支持中英切换。见[自动化覆盖](../../../automation/coverage.md#持续会话联网工具)。
5. **验证与文档**。工具能力、会话、执行器、自动化覆盖与测试文档已与实现同步。路由、限额、清洗与凭据协议以[当前工具契约](../../../assistant/runtime-capabilities.md#联网工具契约)为准。

### 边界与可观察结果

- `web_fetch` 拒绝非公网地址，包括链路本地、云元数据、CGNAT 和 `198.18.0.0/15`。显式 IPv4-mapped IPv6 字面量直接拒绝，DNS 返回的映射地址先 `Unmap()` 再分类。每跳验证全部 DNS 结果，按校验通过的精确 IP 拨号并保留 Host/SNI。SearXNG 每次拨号复核公网 HTTPS 或本地回环、RFC1918、ULA 类别。保存普通 HTTP 主机名时，须在 2 秒内确认全部 DNS 结果属于本地类别。显式本地名称、有效 IP 字面量及 HTTPS 地址可离线保存。
- 搜索源映射见[出站、代理与预算](../../../assistant/runtime-capabilities.md#出站代理与预算)。Tavily 对两字母语言及可选两字母地区启用原生过滤，并请求发布日期。Brave 的 75 词与 400 字符上限在拼接 `site:` 后检查。Exa 请求 `contents.highlights.maxCharacters: 1200`。日期解析后归一为日期或 RFC 3339，无法解析则省略。SearXNG 返回 HTTP 403 或无效 JSON 时使用 `invalid_response`，附启用 JSON 格式的提示。
- 无效参数返回 `invalid_request`，无密钥或端点分别返回 `missing_api_key`、`endpoint_not_configured`。地址拦截返回 `ssrf_blocked`，二进制 MIME 返回 `unsupported_content_type`。上游或解析错误按 `auth_failed`、`rate_limited`、`upstream_error`、`invalid_response`、`timeout` 或 `cancelled` 返回。
- 两项工具都执行 1 MiB 解压后读体限制。超限抓取可以返回截断结果但不缓存，超限搜索响应失败。每类缓存最多 64 条，TTL 15 分钟。Go 完成读体后，只有调用和轮次仍开放、上下文未取消且搜索修订一致时才回填。
- 停止先关闭轮次准入，取消在途 HTTP 并等待连接建立流程结束、响应体关闭。`ReleaseTurn(turn, true)` 将遗留只读调用收尾为 `cancelled`、`turn_released`。`RuntimeStopped` 和 `Open` 使用 `cancelled`、`runtime_stopped`。只读终态写盘失败不会锁住工作区。副作用未知的文件或脚本操作继续对账。

搜索结果链接与抓取 URL 以规范化的 HTTP(S) `URL.href` 输出，并在序列化后执行 2048 字符上限。

## 文件规模与生成产物

[简体中文](../../../../internal/i18n/locales/zh-CN.json)与[英文](../../../../internal/i18n/locales/en-US.json)源词典各 1271 行，每种语言保留一份完整目录。Go 嵌入、语言键一致性检查和前端生成均以整份目录为输入。维持现有单源结构可保持加载契约与完整的语言键校验。

[Web 词典](../../../../web/sharedweb/i18n-catalog.mjs)与[快捷输入词典](../../../../internal/quickinput/assets/i18n-catalog.mjs)由 `node scripts/sync-i18n.mjs` 生成，按[工程规范](../../../../AGENTS.md)归为生成产物。

## 工程验证

在仓库根目录执行：

```powershell
go test ./internal/config ./internal/workspace ./internal/executor ./internal/app ./internal/conversation ./internal/prompt ./internal/i18n -count=1
go vet ./...
node --test tests/*.test.mjs
pwsh -NoProfile -File ./scripts/check-i18n.ps1
```

按[依赖准备指南](../../../../packaging/upgrade.md)准备当前仓库锁定的 Node 与 OpenClaw。下列占位符分别替换为已准备的 Node 分发目录和包含 `node_modules` 的运行时目录：

```powershell
$env:ASTERHAND_CHAT_NODE = "<prepared-node-distribution>/node.exe"
$env:ASTERHAND_CHAT_ENTRY = "<prepared-runtime>/node_modules/openclaw/openclaw.mjs"
go test ./internal/executor -run '^TestWorkspacePluginSDKPreflight$' -count=1
$env:ASTERHAND_CHAT_RUNTIME = "1"
go test ./internal/executor -run '^TestNativeWorkspaceWebTools$' -count=1
```

[离线 SDK 预检](../../../../internal/executor/workspace_sdk_preflight_test.go)检查生产配置开启时的 13 项归属、关闭时的空工具集与两种信封的 UTF-8 预算。[锁定 Gateway 集成](../../../../internal/executor/conversation_workspace_web_integration_test.go)使用本机模型和搜索夹具，验证模型实际收到恰好 13 项，两个联网工具各出现一次，搜索到达 Go 上游客户端，抓取到达 Go SSRF 检查。[测试设计](../../../testing/design.md#本机工具测试层)说明单元、协议、前端和平台验证范围。

Windows x64 为本机验收平台。Linux 与 macOS 的工作区构建只验证编译。锁定 Gateway 夹具验证实际协议与桥接，真实 DeepSeek、公网搜索质量和物理界面仍需用户验收。

## 本机验收

1. 在内置搜索源下询问时效信息，确认聊天显示「正在搜索网页…」「已搜索网页」，回复可引用结果来源。
2. 提交公网文章 URL，确认「正在读取网页…」「已读取网页」，摘要只有主机和路径，正文按 Markdown 清洗。
3. 在测试会话请求抓取回环、云元数据与解析为非公网地址的 URL，确认返回 `ssrf_blocked`。
4. 经设置页切换搜索源、替换或清除密钥、保存 SearXNG 地址。确认 Gateway 保持连接，刷新只显示已保存状态，下一次查询使用新配置。
5. 在慢速读取期间点击「停止回复」。确认联网请求取消，下一轮可以继续。Gateway 异常退出后重新打开，确认遗留只读活动显示取消。
6. 关闭「允许助手调用工具」，确认下一轮仅接受纯文本聊天。
