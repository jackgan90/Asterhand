# ADR-003：桌面管理中心前端架构、窗口壳与统一主题体系

- 状态：accepted（Windows 首期已实现、验证并通过本机用户验收）
- 日期：2027-01-01
- 所属领域与需求：Web 交互（`WEB-MGMT-01`—`WEB-MGMT-08`、`WEB-08`、`WEB-CMD-11`、`WEB-HARNESS-08`、`WEB-UX-03`、`WEB-UX-08`、`WEB-I18N-01`—`WEB-I18N-05`）
- 替代 / 被替代记录：演进 [ADR-001](001-unified-node-ui.md) 的浏览器页面形态为独立桌面管理窗口，并保留显式 `--browser` 兼容入口

## 背景

原 Asterhand Web 管理页默认在系统浏览器打开，以「设备互联」为首页、将设置/本地命令/编程协作者嵌套于巨型 `<dialog>` 弹窗中。实际使用存在三类结构性问题：

1. 启动器、托盘、快捷输入与通知重复通过系统浏览器打开页面，频繁产生多个重复标签页且缺乏单实例激活。
2. 随着脚本图编辑、多角色管理、编程协作者观测以及即将到来的「节点间文件传输」等桌面原生能力增长，浏览器沙箱无法自然提供本地文件原生拖放与模态选择，且窗中巨型弹窗严重挤压画布与表单空间。
3. 独立日志窗口仍使用系统原生标题栏，在星核深色主题下呈亮色割裂，与快捷输入及新管理窗口的视觉体系不一致。

## 决策

1. **桌面容器与前端零构建栈保持全仓统一**：继续基于既有纯 Go + `internal/webviewhost`（WebView2）承载管理中心，**不引入** Wails/Tauri/Electron/WinUI3 等新桌面框架，亦**不引入** React/Vue/Svelte/Vite/Lit 等第三方前端框架或构建链；保持零构建原生 ES Module + JSDoc TypeScript（`typescript@5.9.3`），与 `internal/quickinput/assets/` 保持单一前端技术栈。
2. **补齐轻量前端微内核与单源样式体系**：沉淀纯内存路由（保持文档 URL 不可变以满足 WebView2 来源校验）、统一视图生命周期、按 key 原位 DOM 复用、主题化异步确认框（替代全部同步 `window.confirm`）、关窗脏检查守卫、双模服务传输层与单源 `web/sharedassets` 下的 `tokens.css` + `desktop-chrome.css`（同步修复 `capture.css` 霜蓝底色漂移与 `data:image/svg+xml` CSP 冲突）。
3. **重塑为五视图桌面工作台并统一日志窗口**：采用无边框自定义 40px 标题栏（保留最大化与 Win11 Snap）+ 左侧可折叠 Navigation Rail，将设备、本地命令与脚本图、编程协作者、6 页设置中心提升为平级全高工作区并预留文件传输一级槽位（桌面工作区适度放宽协作者正文/提示词上限与角色编辑区）；同步将独立日志窗口（`internal/logwindow`）重构为共享同一主题 Token 与 36px 自定义标题栏的无边框可最大化窗口（原生加载/失败骨架态保留可拖动与可关闭标题栏，并保持独立 `logBridgeMsg` 协议，不耦合管理协议）。
4. **保留显式浏览器兼容入口**：默认入口全面切换桌面管理窗；保留显式 `--browser` 与本机 Loopback HTTP 支撑 Playwright 回归、安装升级核验与故障兜底，管理页与兼容页共用同一套业务视图与共享领域服务。
5. **前置锁定 macOS 跨平台前端契约**：
   - 前端全用相对路径、不硬编码 `https://` 虚拟域名，并通过 `web/sharedassets/crypto-fallback.mjs` 同时覆盖 `crypto.subtle.digest` 与全部 8 处 `crypto.randomUUID()` 在非安全自定义协议源下的缺失（配静态源码守卫）；
   - 前端不直接耦合 WebView2 对象 API，区分脚本选择（校验受保护目录后返回规范绝对路径）与通用拖放/选文件（校验受保护目录后返回不透明 `ref_id`）；
   - 管理宿主与日志宿主各自通过 `chrome` 描述符适配右侧自绘三键与 macOS 左侧原生交通灯，快捷键统一经 `isPrimaryMod(e)` 抽象；
   - 管理前端仅由 `web/platform/desktop-bridge.mjs` 隔离平台桥，既有输入/日志/通知宿主保持各自独立受限桥。

## 备选与后果

- **备选 1（引入 Wails/Tauri/Electron 或原生 WinUI3 重写）**：会在仓库内分裂出第二套桌面宿主/工具链，增加运行时体量或迫使重写上万行已验证的脚本图、协作者与设置前端；不采纳。
- **备选 2（引入 React/Vue + Vite 重写管理页）**：无法消除异步修订、IME、草稿接手与窗口协议复杂度，却会破坏零构建 `go:embed`、静态模块闭包、i18n 词法守卫及 48+ 前端单测；不采纳。
- **备选 3（直接用 WebView2 加载 Loopback HTTP 页套壳）**：保留了浏览器登录/Cookie/CSRF/12h 过期与 `connect-src` 放宽隐患，且难以与 `live-editors` 及原生拖放协同，属过渡方案；不采纳。
- **后果与维护责任**：团队继续维护自有轻量前端微内核与双模传输适配层，同时获得零新增运行时依赖、高资产复用率与全家族 6 类窗口一致的桌面体验。

## 验证与关联

- [实施计划](../../development/features/desktop-management-center/plan.md) · [验证说明](../../development/features/desktop-management-center/validation.md)
- [Web 需求](../requirements.md) · [Web 设计](../design.md) · [安装 ADR-017](../../installation/adr/017-management-host-process-and-activation.md)
- 验证边界：Windows 首期五组验证与本机人工验收已完成；macOS / Linux 桌面宿主按[验证说明](../../development/features/desktop-management-center/validation.md)与[平台矩阵](../../testing/platforms.md)保持未覆盖边界。
