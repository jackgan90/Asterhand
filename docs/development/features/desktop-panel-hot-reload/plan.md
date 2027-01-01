# 桌面协作面板三级热更新与开发态实时加载计划

## 基本信息

- **功能名称**：`desktop-panel-hot-reload`（桌面协作面板三级热更新机制、守护进程动态面板供给与本机开发态源码实时加载）
- **目标与用户价值**：
  - 确立面向所有桌面 Harness 协作面板（当前为 Antigravity App 与 Codex Desktop，以及后续接入的 Claude Desktop、DeepSeek Harness Desktop 等）的**三级 Best-Effort 热更新通用原则**：优先免 `install-local` 保存即热生效（Tier 1），次选 `install-local` 重部署节点后关开页签热生效（Tier 2，同时修复正式版升级时常驻 MCP 进程滞留旧前端的版本漂移），仅在改动长驻 MCP 协议壳层本身或宿主强制缓存无法失效时才退回重载 MCP 服务/重启宿主 App（Tier 3）。
  - 显著提升侧栏前端样式迭代效率与自动化验证体验：开发期在本地 Fast 安装下修改 `web/panel/desktop-panel.*` 保存后，在支持重读资源的宿主中关闭并重开侧栏页签即可在 1 秒内看到与正式包逐字节一致的新页面；多 worktree 开发可通过轻量脚本免重编、免重启节点即时切换热读目录。
- **状态及实施授权范围**：用户已确认采用「三级热更新通用原则 + 方案 A（`install-local` Fast 默认自动绑定当前仓库 `web/`、`-Mode Full` 与正式 Release 严格禁用、Fast 保留 `-NoLivePanel`）+ 轻脚本切换 worktree 热读目录」；本计划经主控与 Codex Reviewer 评审达成一致后进入编码与双人审计收敛，最终代码保留在工作区不提交。
- **关联需求 ID**：[全局需求](../../../overview/requirements.md) R10、C06；[自动化需求](../../../automation/requirements.md) `AUTO-19`、`AUTO-HARNESS-10`；[Web 需求](../../../web/requirements.md) `WEB-HARNESS-09`；[安装需求](../../../installation/requirements.md) `INST-25`、`INST-30`、`INST-33`、`INST-36`、`INST-37`、`INST-41`；[开发治理需求](../../requirements.md) `DEV-02`、`DEV-04`、`DEV-10`、`DEV-11`、`DEV-12`。
- **相关领域文档**：
  - [桌面 Harness 原生协作总计划](../desktop-harness-collaboration/plan.md)
  - [自动化设计](../../../automation/design.md) / [自动化需求](../../../automation/requirements.md)
  - [Web 设计](../../../web/design.md)
  - [安装设计](../../../installation/design.md) / [安装需求](../../../installation/requirements.md)
  - [脚本指南](../../../../scripts/README.md) / [测试指南](../../../../tests/README.md) / [文档导航](../../../README.md)
- **ADR 评估**：延续 [ADR-005](../../../automation/adr/005-harness-mcp-lifecycle-and-dynamic-toolsets.md)（守护进程升级零断连热同步）与 [ADR-007](../../../automation/adr/007-desktop-harness-panels.md)（桌面协作面板边界）。本次为同一本机自动化通道补齐 `GET /v1/panel-html` 并在本机开发 Fast 安装下增加只读源码打包模式，不改变公开业务 API、权限模型或第三方插件策略，无需新增形式化 ADR。

---

## 1. 通用原则：桌面协作面板三级热更新（Best-Effort）

将该原则写入[桌面 Harness 原生协作总计划](../desktop-harness-collaboration/plan.md)，作为当前及后续全部桌面 Harness 接入的长期工程约束：

| 层级 | 适用范围 | 刷新方式与预期效果 |
|---|---|---|
| **Tier 1 · 免重部署热重载（最优先）** | 本机 Fast 开发安装下修改面板前端展示资源（`web/panel/desktop-panel.*`、`markdown.css`、已同步的 `i18n-catalog.mjs` 等） | 在重开视图时会重新触发 `resources/read` 的宿主（如 Antigravity App）中，保存源码后关闭并重开侧栏页签约 1 秒内生效，无需运行 `install-local`、无需重启节点或宿主 App；产出的单页 HTML 与正式内嵌构建走同一打包内核、逐字节一致。（面板内刷新按钮与定时轮询仅刷新业务数据，不重读 HTML。） |
| **Tier 2 · `install-local` / 升级后热重载（次选，正式版默认路径）** | 正式发布升级、关闭热读后的本地安装（`-NoLivePanel` / `-Mode Full`），或同时修改了后端 Go 逻辑/面板视图 DTO（`internal/app/automation_panel*.go`、`internal/workers/*`） | 执行 `install-local` 或正常升级重启后台守护进程后，长驻的 `asterhand-mcp.exe` → `asterhand.exe mcp` 进程通过本机受保护通道 `GET /v1/panel-html` 按需从新守护进程拉取最新编译内嵌的面板 HTML，关闭并重开侧栏页签即生效，无需关闭宿主 App。 |
| **Tier 3 · 重载 MCP 服务或重启宿主 App（兜底）** | 首次从不含 `FetchPanelHTML` 的旧版升级、修改了长驻 MCP 协议壳层自身（如 `internal/automation/mcp.go`、`mcp_panel.go` 的握手/工具 Schema），或目标宿主平台强制缓存静态 UI 且协议层无法使其失效 | 在支持单服务刷新的宿主（如 Antigravity MCP Servers 刷新）仅重载 `asterhand` MCP 服务；否则重启宿主桌面 App。 |

### 跨版本与宿主兼容矩阵

| 驻留 MCP 子进程 | 在线守护进程 | 行为与归属层级 |
|---|---|---|
| 旧版（无 `FetchPanelHTML`） | 新版（含 `/v1/panel-html`） | 仍返回旧进程内嵌 HTML，首次升级后需重载一次 MCP 或重启宿主（Tier 3） |
| 新版（含 `FetchPanelHTML`） | 旧版（无 `/v1/panel-html`，返回 `400 invalid_request`） | 校验本地调用凭据有效后兼容回退到驻留 MCP 内嵌 HTML |
| 新版 | 新版，宿主使用本次请求结果 | 支持 Tier 1 和 Tier 2。仅看到 `resources/read` 不能判断视图已使用新内容 |
| 新版 | 新版，宿主复用旧页面 | Codex 的[兼容引导页](../codex-panel-bridge-reload/plan.md)会再读一次同一 URI，仅执行回读的业务内容。无引导或引导不兼容时需再次重开，必要时使用 Tier 3 |

---

## 2. 范围与边界

### 本次实现

1. **同源打包内核与开发报错页（`web/panel/panel_bundle.go`）**：
   - 将 `buildDesktopPanelHTML` 与 `bundleESModules` 的文件系统参数类型从 `fs.ReadFileFS` 统一放宽为 `fs.FS`（内部均已使用 `fs.ReadFile(fsys, name)`，无需适配器即可直接承接 `embed.FS`、`fstest.MapFS` 与 `os.Root.FS()`）。
   - 在 `buildDesktopPanelHTML` 替换占位符前显式校验 `strings.Count(tmplStr, "<!--styles-->") == 1 && strings.Count(tmplStr, "<!--app-->") == 1`，缺省或重复时返回明确错误（防止编辑 `desktop-panel.html` 误删占位符却静默返回无脚本/无样式的假成功页面）。
   - [应用构建脚本](../../../../scripts/build-application.ps1)在编译二进制前执行 `Verify embedded desktop panel`，通过 `go test -count=1 ./web/panel -run '^TestDesktopPanelHTML$'` 检查实际内嵌页面。模板或静态模块打包失败即中止构建，避免损坏的页面导致 MCP 冷启动失败。
   - 提取 `DesktopPanelSupported(callerID string) bool` 作为受支持桌面宿主单一判断源（`codex`、`antigravity`），`DesktopPanelHTML(callerID)` 直接复用该判断，消除双份名单。
   - 新增 `BuildDesktopPanelHTMLFromDir(callerID, dir string) (string, error)`：
     - 不支持的宿主返回 `"", nil`；
     - 使用 `os.OpenRoot(dir)` + `defer root.Close()` + `buildDesktopPanelHTML(root.FS(), ...)`，由 Go 1.27 标准库在内核路径解析层限制文件树访问、防止目录内符号链接逃逸，同时保证与 `DesktopPanelHTML(callerID)` 逐字节一致。
   - 新增 `DesktopPanelDevErrorHTML(title, hint, detail string) string`：
     - 由调用方（`internal/app`）通过现有 `internal/i18n` 机制传入本地化后的 `title` 和 `hint`，避免在未纳入 `go_checked_dirs` 的 `web/*.go` 中直接引用词条导致 `scripts/check-i18n.ps1` 报未使用词条；
     - 全部文本（含 `detail`）仅通过 `html.EscapeString` 写入 HTML 文本元素（`<h1>`/`<p>`/`<pre>`），绝不拼入内联 `<script>`，零外链（满足默认 CSP `default-src 'none'`）；
     - 极简内联 `<script type="module">` 遵守现有 MCP Apps 桥契约（[web/panel/desktop-panel-bridge-mcp.mjs](../../../../web/panel/desktop-panel-bridge-mcp.mjs)）：仅接收 `event.source === window.parent && msg?.jsonrpc === "2.0"`，以一致的 `appInfo: {name: "Asterhand", version: "1.0.0"}`、`appCapabilities: {availableDisplayModes: ["inline", "fullscreen"]}`、`protocolVersion: "2026-01-26"` 发送 `ui/initialize`，等待匹配 `id` 的成功响应后再发 `ui/notifications/initialized`，正确响应 `ping` 与 `ui/resource-teardown`，不调用任何业务工具、不依赖面板模块。
     - 明确能力边界：`live_error` 覆盖文件读取、模板占位符与 `bundleESModules` 静态模块/ESM 错误；普通 JS 运行期错误仍通过宿主开发工具定位，不在读取期拉起 Node 进程做语法检查。
2. **本地 Fast 安装权威识别（`internal/launch/installation.go`）**：
   - 扩展 `launch.Installation` 结构体读取既有安装记录中的可选字段 `LocalBuildSHA256 string`（`json:"local_build_sha256,omitempty"`）与 `PackageSHA256 string`（`json:"package_sha256,omitempty"`），新增 `IsLocalFastBuild() bool`（仅当 `LocalBuildSHA256 != "" && PackageSHA256 == ""` 为真）。
   - 正式 Release 安装与 `install-local -Mode Full` 均只写 `package_sha256`、不写 `local_build_sha256`，由此从安装记录层彻底隔离正式发布态，**零改动超限单文件 `install.ps1`**。
3. **守护进程侧面板 HTML 供给与热读解析（`internal/app/automation_panel_source.go`、`internal/app/automation.go`）**：
   - 在 `prepareAutomation()` 中基于已定位的 `profile.Installation` 一次性计算 `localFastInstall`（经 `launch.ReadInstallation` 验证 `IsLocalFastBuild()`），由注入闭包捕获（不向 `App` 结构体新增字段），挂接到 `automation.Server.PanelHTML`（`internal/automation` 保持零 `web` 依赖，严格满足 `internal/archcheck` 边界）。
   - 新增 `internal/app/automation_panel_source.go`，读取 `<DataDir>/dev-panel-source.json`（格式 `{"schema": 1, "web_dir": "<绝对路径>"}`）。节点和脚本均精确匹配区分大小写的键名 `schema`、`web_dir`，拒绝缺失、空值和类型错误。
     - 非本地 Fast 安装（正式 Release、`-Mode Full`、未安装进程）：**无条件忽略** `dev-panel-source.json`，直接返回内嵌 `panel.DesktopPanelHTML`（`source: "embedded"`）。
     - 本地 Fast 安装：每次响应 `GET /v1/panel-html` 时按需读取 `<DataDir>/dev-panel-source.json`（上限 `4 KiB + 1`，使用 `textcodec.TrimUTF8BOM` 兼容 UTF-8 BOM 并拒绝尾随多余 JSON token）：
       - 文件不存在 → 返回内嵌（`source: "embedded"`）；
       - 文件损坏、JSON 非法、`schema != 1`、`web_dir` 为空或 `!filepath.IsAbs(web_dir)`、或 `os.Lstat(webDir)` 发现目录不存在/不是目录/是符号链接或重解析点（例如临时 worktree 已删除）→ 去重记录一条简洁诊断日志并自动安全回退到内嵌（`source: "embedded"`）；
       - 合法普通目录 → 调用 `panel.BuildDesktopPanelHTMLFromDir(callerID, webDir)`：
         - 成功 → 返回最新 HTML 与 `source: "live"`；
         - 打包失败 → 记录截断后（≤ 256 字节）的简洁日志，并使用 `internal/i18n` 本地化标题与提示（遵循节点当前有效语言）调用 `panel.DesktopPanelDevErrorHTML` 返回 `source: "live_error"`（绝不静默回退旧页面）。
     - 视觉保持 100% 与正式版一致（不在正常面板 DOM 注入额外角标），来源由 JSON `source`（`"embedded"` / `"live"` / `"live_error"`）与守护进程日志表达。
   - **信任边界声明**：用户已明确选择方案 A（本地 Fast 安装默认开启当前仓库 `web/` 实时热读）。该目录下后续保存的前端文件会直接由桌面面板加载执行（享有既有面板工具调用能力，服务端仍强制执行线程归属、权限和人工审批规则）；因此 `install-local` 完成后必须显式打印实际绑定的 `web_dir` 与禁用命令（`-NoLivePanel` / `panel-live-source.ps1 -Action Disable`），并在文档中写明该边界。
4. **自动化内部通道 `GET /v1/panel-html` 与长驻 MCP 动态拉取（`internal/automation/{transport,client,registry,mcp_panel}.go`）**：
   - 抽取共享鉴权辅助 `authorizeDesktopPanel(p Principal) error`（复用于 `RegisterPanel` 与 `GET /v1/panel-html`），统一核验：`p.CallerID != ""`、`p.DesktopPanelEnabled`、`p.CollabCallerEpoch != 0`、`p.Role("read")`、`p.AllowsToolset(ToolsetCollab)`、`p.Require("workers", "*")`。
   - `automation.Server` 新增 `PanelHTML func(callerID string) (PanelHTMLDocument, bool)`（`PanelHTMLDocument{HTML, Source string}`）与私有端点 `GET /v1/panel-html`（复用 Named Pipe + TLS 1.3、`RawQuery == ""`、`Origin == ""`、`Cache-Control: no-store`）：
     - 经 `s.Access.Authenticate(token)` 与 `authorizeDesktopPanel(p)` 鉴权，失败返回 `403` 与标准 `Response{Version, Error}`；
     - 未配置回调或调用方不支持面板返回 `404`；
     - 成功返回 `200 OK` 与 JSON `{api_version, instance_id, source, html}`（统一按序列化后 JSON 总字节数 ≤ `4 MiB` 限制，超出返回 `500` / 错误信封）。
   - `automation.Client` 实现窄接口 `PanelHTMLProvider`（`FetchPanelHTML(ctx) (PanelHTMLDocument, error)`，超时 `5s`，响应读取上限 `4 MiB + 1`），明确所有分支契约：
     | 情况 | `FetchPanelHTML` 返回 | `MCPHost.resolvePanelHTML` 行为 |
     |---|---|---|
     | 受管调用方刷新磁盘 token 后为空（凭据已删） | 请求前直接 `Fail("forbidden", ...)` | **fail-closed 拒绝**，不发请求、不回退 |
     | `ctx` 取消或超时（调用方取消） | 透传 `ctx.Err()` | **透传取消**，不回退 |
     | `403 Forbidden`（含错误体损坏） | 保留原错误码或 `Fail("forbidden", ...)` | **fail-closed 拒绝**，不回退 |
     | 旧版守护进程 `400` 且错误码为 `invalid_request`，或 `404 Not Found` | `Fail("unsupported", ...)` | 先复用 `fetchLivePrincipal`（`capabilities`）复核当前调用方权限：若 `ctx.Err() != nil` 透传取消；若复核成功（`principalOnline`）且 `DesktopPanelEnabled && AllowsToolset(ToolsetCollab)` 为真才允许回退本地内嵌 HTML；明确鉴权拒绝或开关关闭则 **fail-closed 拒绝**；其余复核失败（如 `capacity` / `invalid_response`）直接返回错误不回退 |
     | 守护进程确实不可达（非调用方取消） | `Fail("node_unavailable", ...)` | 允许回退到驻留 MCP 本地内嵌 HTML |
     | 响应超 `4 MiB`、非法 JSON、版本不符、空 HTML、非法 `source` 或其他非 200 状态 | `Fail("invalid_response", ...)` | **返回错误**，不静默回退 |
   - `internal/automation/mcp_panel.go` 的 `ReadResource` 回调改为调用 `h.resolvePanelHTML(ctx)`：
     1. 持 `h.mu` 校验 `h.panel` 处于 active 状态并快照 `fallbackHTML`，**释放锁后再执行网络请求**（不持锁阻塞 I/O）；
     2. 每次 `resources/read` 都重新请求，禁止缓存上一次 `live`、`live_error` 或 `unsupported` 结果；
     3. 复用 `internal/automation/mcp.go` 既有的 `isAuthDeniedCode` 判断鉴权拒绝；
     4. 无论来自守护进程还是回退本地内嵌，**返回前在无锁状态下再次调用 `h.panelActive()` 复核面板仍为 active**（`panelActive()` 内部已加 `h.mu`，外层不得重复加锁，防止 5 秒网络读取期间用户关闭面板开关的并发撤权竞态）；
     5. 未实现 `PanelHTMLProvider` 的内存测试替身继续走本地注入的 `fallbackHTML()`，保持全部既有单测零回归；
     6. 保持各宿主原有 URI、MIME（`text/html;profile=mcp-app`）与 `resourceMeta` 完全不变。
5. **方案 A 本地安装联动、首启保护与轻脚本 worktree 切换（`scripts/panel-live-source.ps1`、`scripts/install-local.ps1`）**：
   - 新增独立轻脚本 `scripts/panel-live-source.ps1`（不入正式发布包，兼容 `Set-StrictMode -Version Latest`，使用 `PSObject.Properties` 安全读取可选字段，UTF-8 无 BOM 原子写入）：
     - 参数：`-Action Set|Disable|Status`（默认 `Set`）、`-WebDir`、`-Worktree`（与 `-WebDir` 互斥；均省略时默认取当前脚本所在仓库 `<repo>\web`）、`-InstallDir`（默认 `%LOCALAPPDATA%\Programs\Asterhand`）；**不提供独立的 `-DataDir` 覆写入口**，始终以 `<InstallDir>\installation.json` 中的 `data` 为唯一权威数据目录，杜绝写错节点。
     - **`-Action Set`**：
       1. 校验 `<InstallDir>\installation.json` 存在且为本地 Fast 构建（存在非空 `local_build_sha256` 且无 `package_sha256`），否则明确报错拒绝；
       2. 校验 `<DataDir>\config.json` 已存在（拒绝向尚未首次初始化的数据目录提前写文件，保护 `internal/launch/installation.go:prepareHome` 与 `internal/config/config.go:validateHome` 的空目录白名单不被触发 `data_dir_not_empty`）；
       3. 只接受 PowerShell `FileSystem` 提供程序的路径，校验目标 `web_dir` 存在、非重解析点且包含 `panel/desktop-panel.html`、`panel/desktop-panel-mcp-entry.mjs` 与 `panel/desktop-panel-codex-entry.mjs`；
       4. 原子写入 `<DataDir>\dev-panel-source.json`，打印生效路径与禁用提示（无需重启节点）。
     - **`-Action Disable`**：幂等删除 `<DataDir>\dev-panel-source.json`（即使旧 worktree 已删除或 `config.json` 尚未创建也成功）。
     - **`-Action Status`**：只读输出安装类型（`local-fast` / `package` / `missing`）、`data` 目录、配置文件路径、配置有效性（校验 `schema == 1`、非空绝对路径及目标目录/入口文件存在性，非法配置显式报告无效）及实际生效模式（`live` / `embedded`）。
   - 更新 `scripts/install-local.ps1`（方案 A，兼顾显式 `-DataDir`、覆盖切换时序与首次初始化保护，且不改 `install.ps1`）：
     - 新增 `[switch]$NoLivePanel`。
     - 获取 `.local-install.lock` 之后、调用 `install.ps1` 之前，按安装器既有优先级确定本次实际目标数据目录（`显式 -DataDir` → 既有 `<InstallDir>\installation.json.data` → 默认 `%APPDATA%\Asterhand`），并据此计算唯一的前置同步判定：
       - `$needsPreStartPanelSync = ($Mode -eq 'Fast') -and (Test-Path (Join-Path $effectiveDataDir 'config.json')) -and (Test-Path (Join-Path $effectiveDataDir 'dev-panel-source.json'))`；
       - 同步更新外部启动判定与传给 `install.ps1` 的参数：`$useExternalStart = $useExternalStart -or $needsPreStartPanelSync` 且 `$parameters.StartAfterInstall = -not $useExternalStart`（`-Mode Full` 与无旧来源的 Direct 路径保持既有 `StartAfterInstall` 行为不变，完全遵守 `INST-37` 与现有测试契约）。
       - 既有记录损坏或 `data` 不是非空字符串时，前置判定使用默认目录，安装记录的正式校验和报错由 `install.ps1` 负责。
     - 激活前失败保留原绑定。仅在需要启动前同步时，激活后首次源码核验或同步失败会尝试按新安装记录执行 `Disable`，随后重新抛出原异常。
     - `$VerifyLocalInstall` 对每条正常安装路径恰好同步一次来源。以新生成的 `<InstallDir>\installation.json` 为准，仅当安装记录和 `panel-live-source.ps1` 均存在时调用脚本，保留缺失安装记录的模拟夹具。
       | 条件 | 同步时机 | 动作 |
       |---|---|---|
       | `$needsPreStartPanelSync == $true`（Fast、目标已初始化且有旧 `dev-panel-source.json`） | 防火墙同步与 `Start-LocalInstalledNode` **之前** | `-NoLivePanel` → `Disable`，否则 → `Set` |
       | 其他全部安装路径（含全新节点首次初始化、已有节点首次在 Direct/Detached 下启用热读、`-Mode Full`） | 节点启动与源码校验 **完成之后** | `Fast && !NoLivePanel` → `Set`，其余 → `Disable` |
     - 在 `timings.json` 记录 `live_panel`（`'live'` / `'embedded'`），并在安装结束日志明确打印当前生效的 `web_dir` 与禁用命令（或内嵌模式说明）。

### 明确非目标

- **不修改 `install.ps1`**（维持 1266 行不变，不扩大 `prepareHome` / `validateHome` 首启白名单）。
- **Codex 固定入口**　宿主可能在刷新资源的同时用缓存快照创建视图。引导页和桥随程序内嵌，属于 Tier 2，业务布局、样式、模块与同步后的业务词表仍支持 Tier 1。
- **不开放任何 CLI / MCP / Web API 写入口去修改 `dev-panel-source.json`**。
- **不引入文件监听服务、独立开发服务器、客户端 HTML 缓存/singleflight、或读取期 Node 语法检查子进程**。
- **不为极端低概率环境设计过度防御**：不对硬件故障、操作系统异常或未知外部进程并发抢占核心文件做重型防御框架。

### 验收用例及预期可见结果

| 编号 | 场景 | 预期可观察结果 |
|---|---|---|
| HR-01 | 逐字节一致性 | 同一份 `web/` 源码下，`panel.BuildDesktopPanelHTMLFromDir(caller, "web")` 与 `panel.DesktopPanelHTML(caller)` 产出完全一致（SHA-256 相等）；目录内符号链接逃逸被 `os.OpenRoot` 拒绝。 |
| HR-02 | Tier 1 免 `install-local` 热生效 | 本地 Fast 安装完成后，直接修改 `web/panel/desktop-panel.css` 并保存；在 Antigravity 关闭并重开 Asterhand 侧栏页签，约 1 秒内看到新样式（`source: "live"`，无额外页面角标）。 |
| HR-03 | Tier 1 打包错误显式暴露与恢复 | 热读开启时在 `web/panel/desktop-panel-app.mjs` 写入不支持的 ESM 语法或删除 `desktop-panel.html` 占位符保存，重开侧栏可见本地化错误诊断页（完成 `ui/initialize` 握手、不白屏、安全转义、`source: "live_error"`）；修复保存后重开立即恢复正常。 |
| HR-04 | 轻脚本跨 worktree 切换与禁用 | 不重启节点，运行 `scripts/panel-live-source.ps1 -Worktree <另一工作树>`，重开侧栏立即加载目标 worktree；`-Action Status` 准确汇报；`-Action Disable` 幂等切回内嵌（即使旧 worktree 已删除）。 |
| HR-05 | Tier 2 `install-local` 热生效与切换顺序 | A → B 覆盖安装、Fast → `-NoLivePanel`、Fast → Full 均正确切换或清除来源且不遗留旧 worktree；首次全新安装不触发 `data_dir_not_empty`；保持长驻新版 `asterhand.exe mcp` 连接不断开，关闭重开侧栏即可拿到新编译内嵌 HTML。 |
| HR-06 | 正式 Release / `-Mode Full` 严格隔离 | `installation.json` 含 `package_sha256` 或无 `local_build_sha256` 时，即使数据目录残留 `dev-panel-source.json`，守护进程仍无条件忽略并只返回内嵌 HTML；`panel-live-source.ps1 -Action Set` 明确拒绝非本地 Fast 安装与未初始化目录。 |
| HR-07 | 鉴权 fail-closed、并发撤权与旧版兼容 | 删除调用凭据、关闭面板开关（含 5 秒读取途中并发关闭）均立即 fail-closed 拒绝，绝不回退旧内嵌；仅在凭据有效且守护进程为旧版（`400 invalid_request` / `404`）或瞬态不可达时兼容回退本地内嵌；`ctx` 取消与 `invalid_response` 均不回退。 |
| HR-08 | 已删除 worktree 安全回退 | `dev-panel-source.json` 指向已删除目录时，守护进程去重记录一条简洁告警并自动回退内嵌 HTML，不影响正常面板使用。 |

---

## 3. 实施与文档同步

### 实施步骤

1. **权威领域文档同步**（与代码同一交付单元）：
   - [桌面 Harness 原生协作总计划](../desktop-harness-collaboration/plan.md)：写入三级 Best-Effort 热更新通用原则与跨版本兼容矩阵；
   - [自动化设计](../../../automation/design.md)：补充 `GET /v1/panel-html`、共享面板鉴权规则、长驻 MCP 动态拉取、并发撤权复核、fail-closed 与旧版降级边界；
   - [Web 设计](../../../web/design.md)：补充 `panel_bundle.go` `fs.FS` / `os.OpenRoot` 同源目录打包、模板占位符校验、开发态热读逐字节一致性与本地化错误诊断页边界；
   - [安装设计](../../../installation/design.md)（同步更新第 29 行“面板资源仅内嵌”描述，补充本地 Fast 开发热读、正式/Full 隔离与首启后写入规则）与 [脚本指南](../../../../scripts/README.md)（补充 `-NoLivePanel`、信任边界说明及 `scripts/panel-live-source.ps1` 用法）；
   - [文档导航](../../../README.md) 与 [测试指南](../../../../tests/README.md)：补齐本计划与测试入口链接。
   - **覆盖清单与 i18n 词表**：无新增公开 CLI/MCP/Web 业务操作，`contracts/automation-coverage.json` 与 `docs/automation/coverage.md` 零变更；在 `internal/i18n/locales/{zh-CN,en-US}.json` 新增 2 个开发诊断页文案键（标题与修复提示，由 `internal/app/automation_panel_source.go` 引用）并运行 `node ./scripts/sync-i18n.mjs` 同步。
2. **后端与打包核心实现**：
   - `web/panel/panel_bundle.go`：`fs.FS` 入参、模板双占位符校验、`DesktopPanelSupported`、`BuildDesktopPanelHTMLFromDir`（`os.OpenRoot`）、`DesktopPanelDevErrorHTML`；
   - `internal/launch/installation.go`：`LocalBuildSHA256`、`PackageSHA256`、`IsLocalFastBuild()`；
   - `internal/app/automation_panel_source.go` & `internal/app/automation.go`：本地 Fast 识别闭包、`dev-panel-source.json` 严格解析（4 KiB + BOM + 单对象）、`live`/`live_error`/`embedded` 分派、截断去重日志与 `Server.PanelHTML` 注入；
   - `internal/automation/{registry,transport,client,mcp_panel}.go`：`authorizeDesktopPanel`、`PanelHTMLDocument`、`GET /v1/panel-html`（4 MiB 上限）、`PanelHTMLProvider`、`Client.FetchPanelHTML`（完整分支矩阵）、`MCPHost.resolvePanelHTML`（锁外 I/O + 返回前复核 + 复用 `isAuthDeniedCode`）。
3. **本地脚本实现**：
   - 新增 `scripts/panel-live-source.ps1`（`Set` / `Disable` / `Status`）；
   - 更新 `scripts/install-local.ps1`（`-NoLivePanel`、覆盖安装启动前同步与首次初始化启动后同步、明确输出与 `timings.json` `live_panel`）。
4. **分层自动化测试**：
   - `web/panel/panel_bundle_test.go`：逐字节一致、目录修改即时生效、目录内符号链接逃逸拒绝、缺/重占位符报错、`DesktopPanelDevErrorHTML` 转义/零外链/Node 语法及完整 MCP Apps 握手（`ui/initialize` → `ui/notifications/initialized`、`ping`、`ui/resource-teardown`）检查；
   - `internal/launch/installation_test.go`：`IsLocalFastBuild()` 矩阵；
   - `internal/app/automation_panel_source_test.go`（新文件）：本地 Fast `live` / `live_error` / 删除目录回退 / 非法与尾随 JSON / BOM 兼容 / 非本地 Fast（Release & Full）强制忽略残留文件 / 端到端 `GET /v1/panel-html` 鉴权与 `source` 断言；
   - `internal/automation/mcp_panel_html_test.go`（新文件，独立覆盖资源读取、授权与跨版本恢复契约）：同连接连续读取不同 HTML、报错后修复恢复、token 删除前置 403、服务端 403（含畸形体）不回退、5 秒阻塞读取中途并发关闭面板权限 fail-closed、旧节点 `400 invalid_request` 与 `404` 回退、`node_unavailable` 回退、`ctx` 取消与 `invalid_response`（含超 4 MiB）不回退、无 Provider 沿用本地注入 HTML；
   - `scripts/test-panel-live-source.ps1`（新文件）：`Set`（默认仓 / `-Worktree` / `-WebDir`）、`Disable`（含已删 worktree 与幂等）、`Status`、参数互斥、非法目录、未初始化目录拒绝与非本地 Fast 安装拒绝；
   - `scripts/test-local-install-entry.ps1` 增量夹具：在测试作用域内将 `$env:APPDATA` 临时隔离至 `$OutputDirectory` 下独立子目录并在 `finally` 中恢复（防止开发机真实 `%APPDATA%\Asterhand\dev-panel-source.json` 干扰既有无 `DataDir` 夹具）；保留原有缺失 `installation.json` 等全部夹具不变，新增带真实格式 `installation.json`、`config.json` 与最小 `web/` 目录的夹具，验证首次 Fast、重复 Fast/缓存命中、A → B → A、Fast → Full、Fast → `-NoLivePanel`、自定义 `-DataDir` 与缺省沿用、激活后失败不残留旧 worktree 及 `timings.json` `live_panel` 一致性。

---

## 4. 规模与拆分评估

| 文件 | 变更类型 | 实际物理行数 | 职责与规模评估 |
|---|---|---:|---|
| `web/panel/panel_bundle.go` | 修改 | 447 | 内嵌与目录同源打包、诊断页 |
| `web/panel/panel_bundle_test.go` | 修改 | 303 | 打包一致性、目录边界、模板与握手 |
| `internal/launch/installation.go` | 修改 | 152 | 识别本地 Fast 安装 |
| `internal/launch/installation_test.go` | 修改 | 115 | 安装摘要组合测试 |
| `internal/automation/registry.go` | 修改 | 441 | 共用面板鉴权，保留原分发流程 |
| `internal/automation/transport.go` | 修改 | 235 | 私有页面读取端点与响应大小限制 |
| `internal/automation/client.go` | 修改 | 324 | 页面拉取与错误分类 |
| `internal/automation/mcp_panel.go` | 修改 | 591 | 锁外读取、兼容回退与撤权复核 |
| `internal/automation/mcp_panel_html_test.go` | 新增 | 293 | 单独覆盖页面读取与回退，不扩大已有面板测试文件 |
| `internal/app/automation.go` | 修改 | 353 | 启动时判定安装类型并注入闭包 |
| `internal/app/automation_panel_source.go` | 新增 | 103 | 来源配置读取、打包与诊断 |
| `internal/app/automation_panel_source_test.go` | 新增 | 192 | 配置边界、安装隔离与端点测试 |
| `internal/i18n/locales/zh-CN.json` | 修改 | 1670 | 中文翻译数据字典 |
| `internal/i18n/locales/en-US.json` | 修改 | 1670 | 英文翻译数据字典 |
| `scripts/build-application.ps1` | 修改 | 109 | 编译前验证内嵌面板 |
| `scripts/install-local.ps1` | 修改 | 390 | 来源同步时机及激活后失败清理 |
| `scripts/panel-live-source.ps1` | 新增 | 110 | 设置、禁用、检查工作树来源 |
| `scripts/test-panel-live-source.ps1` | 新增 | 112 | 来源脚本与路径校验 |
| `scripts/test-local-install-entry.ps1` | 修改 | 708 | 在原隔离安装夹具中验证激活前后行为 |
| `install.ps1` | 不修改 | 1266 | 复用安装记录与验证回调 |

两份 locale JSON 是结构化翻译数据字典。每份只新增 `desktop.panel.dev_error_title` 和 `desktop.panel.dev_error_hint` 两个键，保留现有顺序和每行一个键的格式，不通过压缩格式规避行数统计。词表按语种整体加载和校验，拆分会改变词表加载与同步契约，本功能沿用单一语种文件。

手写代码、脚本和测试均低于 800 行，本功能新增或修改的函数均低于 100 行。`registry.go` 原有的 `dispatchAuthorized` 为 150 行，本功能未改动该函数。面板鉴权由独立函数共享，`internal/automation` 保持对顶层 `web` 包零依赖。

同步文档的物理行数为 `docs/README.md` 173 行、`docs/automation/design.md` 196 行、`docs/web/design.md` 312 行、`docs/installation/design.md` 252 行、`docs/development/features/desktop-harness-collaboration/plan.md` 100 行、`scripts/README.md` 152 行、`tests/README.md` 122 行，本计划共 226 行。

---

## 5. 验证与维护

### 工程自动化复现命令

```powershell
go test -count=1 ./web/panel ./internal/launch ./internal/config
go test -count=1 ./internal/automation/... ./internal/app
go test -count=1 ./internal/harnesses ./internal/archcheck
go test -count=1 ./cmd/asterhand ./cmd/asterhand-mcp
go vet ./...

pwsh -NoProfile -File ./scripts/check-i18n.ps1
pwsh -NoProfile -File ./scripts/test-panel-live-source.ps1 -OutputDirectory ./out/panel-live-source-check
pwsh -NoProfile -File ./scripts/test-local-install-entry.ps1 -OutputDirectory ./out/local-entry-check
```

### 真实桌面验收边界

- **工程验证**覆盖上述全部 Go 跨平台/Windows 管道测试、依赖边界、i18n 守卫与 PowerShell 隔离测试。
- **真实宿主验收**（需在本机已安装并登录 Antigravity App 与 Codex Desktop 的 Windows 环境独立执行）：
  1. 首次执行一次 `install-local` 并刷新/重启一次各宿主 MCP 连接（使驻留 `asterhand.exe mcp` 升级至含 `FetchPanelHTML` 的版本）；
  2. 分别实测记录 Antigravity App 与 Codex Desktop 在 HR-02（不跑 `install-local` 改 CSS 保存 → 关开页签）、HR-03（打包错误诊断页与恢复）、HR-04（`panel-live-source.ps1` 切换与禁用）与 HR-05（`install-local -NoLivePanel` 升级守护进程后驻留 MCP 获取新内嵌 HTML）的实际表现，确认两家宿主重开页签是否重新发出 `resources/read`。
