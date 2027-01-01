# Web 维护入口

[浏览器页](index.html)与[管理窗入口](management.html)由 [embed.go](embed.go) 内嵌，使用零构建原生 ES module。浏览器服务仅监听 loopback，管理宿主按[独立白名单](../internal/managementhost/resources.go)提供资源。开发与 CI 通过根部 [package.json](../package.json)（锁定 dev 依赖 `typescript@5.9.3`）、[tsconfig.json](../tsconfig.json) 与按领域组织的 [types/](../types/settings.d.ts) 执行 `npm run typecheck`（`tsc --noEmit`）静态类型检查。同源、认证、接口和状态契约见 [Web 设计](../docs/web/design.md)。

跨宿主模块集中在 [sharedassets](sharedassets/embed.go)，管理端与外部侧栏共用模块集中在 [sharedweb](sharedweb/embed.go)。[侧栏打包器](panel/panel_bundle.go)从 `panel/` 与这两个共享目录组装单页，内嵌和 Fast 热加载都以 `web/` 为逻辑根。快捷输入、日志、通知与截图按[输入宿主白名单](../internal/inputassets/surface_resources.go)或[截图白名单](../internal/inputassets/capture.go)读取私有资源及所需共享模块。

| 模块 | 唯一所有者与职责 |
|---|---|
| [management.html](management.html) 与 [management-entry.mjs](management-entry.mjs) | 桌面入口和工作区结构，文档 URL 固定 |
| [shell/workbench.mjs](shell/workbench.mjs) 与 [shell/layout.mjs](shell/layout.mjs) | 视图装配、导航、徽标、全局文件拖放防护和分栏偏好 |
| [platform/view-client.mjs](platform/view-client.mjs) 与 [platform/admin-transport.mjs](platform/admin-transport.mjs) | 共享业务模块到管理操作的映射，桌面 IPC 与浏览器 HTTP/SSE 分发 |
| [app.js](app.js) | 装配依赖、页面事件与启动，dispose 解除挂载监听 |
| [api-client.mjs](api-client.mjs) | 实例 CSRF、登录/会话、JSON/HTTP 错误与事件流创建；写入不重试 |
| [app-lifecycle.mjs](app-lifecycle.mjs) | 连接会话、失效代次、EventSource 与 20 秒节点刷新；pagehide 停止，缓存恢复重建一次 |
| [node-controller.mjs](node-controller.mjs) | 设备列表、连接状态和配对事务 |
| [node-settings.mjs](node-settings.mjs) | 节点表单读取/保存与模型检查轮询；关闭/离开使迟到读取失效 |
| [settings-async.mjs](settings-async.mjs)、[settings-feedback.mjs](settings-feedback.mjs) | 设置控制器共用的请求代次守卫、修订冲突判定、串行写入队列、受保护读写状态与内联反馈/提示清理 |
| [desktop-settings.mjs](desktop-settings.mjs) | 独立桌面设置操作 ID、修订号、录制租约和轮询 |
| [ui.mjs](sharedweb/ui.mjs)、[browser-actions.mjs](browser-actions.mjs) | DOM 文本与通知计时器、页面主题应用、设置分页切换、现有 confirm/prompt/clipboard 窄依赖 |
| [workers-panel.mjs](workers-panel.mjs) | 协作者弹窗主控、按 `worker_id` 复用列表节点并保持焦点/滚动位置、`pagehide` 与关窗轮询清理 |
| [workers-timeline.mjs](workers-timeline.mjs)、[workers-turn-view.mjs](workers-turn-view.mjs) | 前者维护轮次筛选、分页与展开状态，后者复用列表行和详情节点 |
| [workers-turn-detail.mjs](workers-turn-detail.mjs)、[workers-turn-logs.mjs](workers-turn-logs.mjs) | 单轮详情缓存、正文续读、日志增量追加和滚动位置维护 |
| [workers-summary.mjs](workers-summary.mjs)、[workers-timeline-format.mjs](sharedweb/workers-timeline-format.mjs) | 协作者概要更新及时间线共用的状态和时间格式化 |
| [style.css](style.css) | 星核和霜蓝主题变量、页面布局与通用控件 |
| [dialogs.css](dialogs.css)、[settings.css](settings.css) | 通用弹窗、设置与配对 |
| [local-commands.css](local-commands.css)、[responsive.css](responsive.css) | 本地命令界面、窄屏布局和无障碍样式 |

样式表按 [index.html](index.html) 中的顺序加载。调整顺序时检查同优先级规则的覆盖关系，尤其是窄屏下的设备和设置界面。

视图通过回调发出业务操作，不创建 fetch/EventSource。快捷输入的[独立桥](../internal/quickinput/assets/webview2-bridge.mjs)只依赖 WebView2，不导入主页面客户端。

新增模块须显式加入 embed；浮层模块另需更新原生资源白名单。Node 操作测试、Go 静态 import 闭包检查、独立构建及真实浏览器/WebView2 步骤见[维护性验证](../docs/development/features/web-ui-maintainability/validation.md)。
