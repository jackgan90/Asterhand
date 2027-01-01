# Wave 5A 前端状态切片、异步原语、DOM 复用与零构建静态类型检查重构计划

## 1. 背景与范围

延续 [Wave 4C 桌面宿主内核解耦、前端领域分包与输入宿主零业务依赖重构](../architecture-refactoring-wave4c/plan.md)，本轮重构聚焦前端架构与工程安全网，在不引入任何构建产物与运行期 npm 依赖的前提下分两步实施：
- **Step 1（前端状态建模、异步原语收敛、原位 DOM 复用与 `pagehide` 生命周期治理）**：
  - 快捷输入持续聊天抽离 [chat-state.mjs](../../../../internal/quickinput/assets/chat-state.mjs)，将分散于 `chat-ui.mjs`、`chat-viewport.mjs`、`chat-reconcile.mjs` 与 `chat-submission.mjs` 的零散状态收敛为六个职责清晰的域切片（`selection`、`submission`、`history`、`draft`、`media`、`connection`），提供统一的状态切换与复位契约（`resetForNewDraft`、`resetForConversationSwitch`、`resetForDestinationSwitch`、`resetForAccessDenied`、`resetTopicView`、`hideForReuse`、`showFromReuse`、`dispose`），并将 `chat-state.mjs` 登记至 [surface_resources.go](../../../../internal/inputassets/surface_resources.go) 白名单与测试 [surface_assets_windows_test.go](../../../../internal/inputassets/surface_assets_windows_test.go)；
  - 统一桌面浮层与快捷输入页面的 `pagehide` 销毁边界（`chat-ui.mjs`、`input.js`、`command-ui.mjs`、`command-log.mjs`、`notification.mjs`、`worker-action.mjs`、`capture-bridge.mjs`、`live-input.mjs`），严格区分**窗口隐藏复用（hide-and-reuse）**与**页面真实退出（`pagehide`）**：隐藏仅暂停轮询、计时器、观测与动画并保留草稿及 DOM 复用，仅在 `pagehide` 或显式 `dispose()` 释放事件监听、桥订阅与挂起代次；
  - Web 设置层抽离共享异步原语 [settings-async.mjs](../../../../web/settings-async.mjs)（导出 `createRequestGuard`、`isRevisionConflict`、`createSerialQueue`、`createSettingsTracker`）并纳入 [web/embed.go](../../../../web/embed.go)，将 12 个设置与观测控制器（`capture-settings.mjs`、`credential-settings.mjs`、`desktop-settings.mjs`、`desktop-toggle.mjs`、`harnesses-settings.mjs`、`node-settings.mjs`、`roles-actions.mjs`、`roles-form-state.mjs`、`roles-settings.mjs`、`settings-feedback.mjs`、`tool-settings.mjs`、`web-search-settings.mjs`、`workers-panel.mjs`）统一收敛至同一代次守卫、修订冲突判定与串行队列实现；
  - [workers-panel.mjs](../../../../web/workers-panel.mjs) 改造左侧协作者列表为按 `worker_id` 索引的原位 DOM 复用（`listEntries` + `reconcileChildren`），轮询与批量归档刷新时原位更新状态徽章、工作区名与选中态，保持键盘焦点与 `listEl.scrollTop` 不丢失；保留与基线一致的两级清理语义——普通 `#coding-workers` 弹窗关闭（`close`）清理轮询计时器、`pendingRefresh`、管理选择态与交互卡片，而 `stop()` / `pagehide` 进一步令在途 `listGuard`/`loadGuard` 请求失效并重置 `refreshing`/`lastWorkersSig` 与关窗状态；
  - 新增前端单元测试 [chat-state.test.mjs](../../../../tests/chat-state.test.mjs)、[settings-async.test.mjs](../../../../tests/settings-async.test.mjs) 与 [workers-panel-dom-reuse.test.mjs](../../../../tests/workers-panel-dom-reuse.test.mjs)，并扩充 [chat-viewport.test.mjs](../../../../tests/chat-viewport.test.mjs) 与 [web-interactions.test.mjs](../../../../tests/web-interactions.test.mjs)。
- **Step 2（零构建 `.mjs + 域分 .d.ts / JSDoc + tsc --noEmit` 静态类型检查与 CI 接入）**：
  - 根目录新增 [package.json](../../../../package.json)（`"private": true`、`"type": "module"`、`"scripts": { "typecheck": "tsc --noEmit" }`）与确定性 [package-lock.json](../../../../package-lock.json)（`lockfileVersion: 3`），锁定仅用于开发与 CI 静态检查的 `typescript@5.9.3`；
  - 根目录新增 [tsconfig.json](../../../../tsconfig.json)，在不输出任何 `.js` 构建产物、不修改冻结模块 [markdown-render.mjs](../../../../web/sharedassets/markdown-render.mjs) 的前提下，全量检查 `web/**/*.mjs`、`web/app.js`、`internal/quickinput/assets/**/*.mjs` 与 `internal/quickinput/assets/input.js`，**禁止使用任何 `// @ts-nocheck` 绕过检查**；
  - 在 `types/` 下按领域组织类型契约文件（拒绝单体 `global.d.ts`）：[chat.d.ts](../../../../types/chat.d.ts)、[workers.d.ts](../../../../types/workers.d.ts)、[settings.d.ts](../../../../types/settings.d.ts)、[ipc.d.ts](../../../../types/ipc.d.ts)，并通过 `types/shims/` 声明文件向调用方提供第三方 KaTeX、生成词表/编码表及冻结 `markdown-render.mjs` 的精确签名；
  - 在核心与重构 `.mjs` 模块中补充高信噪比 JSDoc 注释（`@typedef`、`@param`、`@returns`、`@type`），并消除全部静态类型与空值收缩错误；
  - 将 `npm ci` 与 `npm run typecheck` 接入 [.github/workflows/ci.yml](../../../../.github/workflows/ci.yml) 的 `windows-default` 门禁。

涉及领域与权威文档：
- **Web 与快捷输入交互（`docs/web`）**：[Web 需求](../../../web/requirements.md)、[Web 设计](../../../web/design.md)、[Web 维护入口](../../../../web/README.md)
- **开发治理（`docs/development`）**：[开发治理需求](../../requirements.md)、[开发治理设计](../../design.md)、[路线图](../../roadmap.md)、[文档导航](../../../README.md)、[代码风格](../../code-style.md)、[800 行职责评估决策](../../adr/003-file-size-review.md)

## 2. 需求与契约边界

- 关联既有需求 ID（本轮为纯结构与静态安全网重构，保持全部产品行为、同源认证、受限 IPC、资源白名单、i18n 与本机/远程聊天体验 100% 等价）：
  - [Web 需求](../../../web/requirements.md)：`WEB-CHAT-01`—`18`、`WEB-UX-03`/`07`、`WEB-HARNESS-01`—`08`、`WEB-I18N-01`—`05`；
  - [开发治理需求](../../requirements.md)：`DEV-02`（代码/测试/文档同一交付单元）、`DEV-04`（800 行提醒与 1000/100 行软约束）、`DEV-10`（长期文档版本控制链接零死链）、`DEV-11`（区分已验证与环境边界）。
- 硬约束与不变量：
  - 保持零构建原生 `.mjs` ESM 直接嵌入 Go（`web/embed.go`、`internal/quickinput/assets/embed.go`），不生成 `.js` 编译产物；
  - 不改动冻结的共享安全渲染器 [markdown-render.mjs](../../../../web/sharedassets/markdown-render.mjs)，不破坏 `scripts/sync-i18n.mjs`、`scripts/check-i18n.ps1`、`scripts/verify-frontend-assets.mjs` 与 `tests/automation-coverage.test.mjs`；
  - `node_modules/` 保持 Git 忽略（`.gitignore`）并被 [dependency-tools.ps1](../../../../scripts/dependency-tools.ps1) 的 `Get-SourceFingerprint` 自动排除，不影响可复现源码指纹。

## 3. 设计要点与核心决策

### 3.1 `chat-state.mjs` 六切片与 hide-and-reuse vs `pagehide` 生命周期边界
- `createChatState()` 将聊天面板内部状态按变化原因与生命周期拆为六个正交切片：
  1. `selection`：当前选中会话 ID、话题代次 `epoch`、目标节点/角色代次 `destinationEpoch`、显式选择标记、快速模式与待聚焦审批 ID；
  2. `submission`：发送在途操作 ID、停止操作 ID、延迟建会话去重锁、节点忙态、工具活动游标偏移；
  3. `history`：首屏已加载标记、在途读代次、旧页翻阅状态、刷新补偿标志、预览态与跳转最新标记；
  4. `draft`：新对话草稿态、展开/可见/就绪/已启动标志、当前轮次 `turn`、待确认发送 `pending` 与结构化状态栏模型 `lastStatus`；
  5. `media`：完成回复后的迟到图片补读操作追踪；
  6. `connection`：离线重试状态、拒绝访问隔离标记与并发连接去重 `connecting` Promise。
- **隐藏复用（`hideForReuse` / `showFromReuse`）** 对应 WebView2 宿主窗口常驻隐藏：保留会话选中、草稿、缓存与 DOM 结构，仅暂停轮询、标题刷新计时器、未读查询、连接观察与动画；**页面销毁（`pagehide` → `dispose()`）** 对应宿主文档卸载：递增全部代次使在途异步回调失效，清除所有定时器与事件监听器并解除原生桥订阅。

### 3.2 `settings-async.mjs` 异步原语与 `workers-panel.mjs` 原位 DOM 复用
- [settings-async.mjs](../../../../web/settings-async.mjs) 收敛四类高频重复逻辑：
  - `createRequestGuard(session)`：统一代次自增、失效与 `isAlive(scope, gen)` 双参/单参活性校验；
  - `isRevisionConflict(error, extraMessageKeys)`：统一识别 `revision_conflict`、领域专属冲突键与裸 `409 conflict:`；
  - `createSerialQueue()`：保证同一控制器的配置写入严格串行且前序失败不阻断后续队列；
  - `createSettingsTracker(session)`：组合读写代次守卫与 `pending` 互斥态，提供 `runGuardedLoad` / `runGuardedSave`。
- [workers-panel.mjs](../../../../web/workers-panel.mjs) 以 `listEntries: Map<string, WorkerListEntry>` 按 `worker_id` 缓存左侧行 DOM，刷新时先通过 `findFocusedListControl()` 记录焦点控件及 `listEl.scrollTop`，再通过 `patchWorkerListEntry` 原位更新文案/徽章/禁用态并用 `reconcileChildren` 最小化节点重排，最后恢复滚动位置与焦点（`preventScroll: true`），避免 2–3 秒轮询打断键盘导航或勾选操作。生命周期清理保持与基线等价的精确边界：普通关窗（`dialog` `close` 事件）仅清理轮询计时器、`pendingRefresh`、管理多选态（`selection.leave()`）与交互卡片（`interactionsCtrl.stop()`）；页面退出或会话停止（`stop()` / `pagehide`）则额外使在途 `listGuard`/`loadGuard` 代次失效、递增 `refreshSeq`、重置 `refreshing`/`pendingRefresh`/`busyAction`/`lastWorkersSig` 并关闭打开中的弹窗。
- [harnesses-settings.mjs](../../../../web/harnesses-settings.mjs) 与 [node-settings.mjs](../../../../web/node-settings.mjs)、[app.js](../../../../web/app.js) 保持单一停机收口路径：由 `settings.stop()`（同时绑定 `#settings` `close` 与 `app.js` `stopped` / `pagehide`）统一调用 `harnesses?.stop?.()`，避免重复注册关窗监听与重复停机调用。

### 3.3 零构建 TypeScript 静态检查架构与锁定依赖元数据

开发与 CI 静态类型检查依赖元数据（按 `AGENTS.md` 依赖规范完整登记）：

| 包名 | 锁定版本 | 下载来源（`resolved`） | 完整性校验（`integrity`） | 许可证 | 传递依赖 |
|---|---|---|---|---|---|
| `typescript` | `5.9.3` | `https://registry.npmjs.org/typescript/-/typescript-5.9.3.tgz` | `sha512-jl1vZzPDinLr9eUt3J/t7V6FgNEw9QjvBPdysz9KfQDD41fQrC2Y4vKQdiaUpFT4bXlb1RHhLpp8wtm6M5TgSw==` | `Apache-2.0` | `0`（纯 JS 单包，跨平台锁文件一致） |

选型说明：
- 选择 `typescript@5.9.3`（零传递依赖纯 JS 包），避免 7.x 的 21 个平台原生可选二进制包给跨 OS `package-lock.json` 带来额外复杂度，同时在 Node 24 与 `allowJs` + `checkJs` + JSDoc 模式下稳定高效。
- `tsconfig.json` 核心编译选项：
  - 启用 `allowJs: true`、`checkJs: true`、`noEmit: true`、`alwaysStrict: true`、`strictNullChecks: true`、`strictFunctionTypes: true`、`strictBindCallApply: true`、`noImplicitThis: true`、`skipLibCheck: true`；
  - 显式设置 `noImplicitAny: false` 与 `useUnknownInCatchVariables: false`：在不对近百个未重构的存量原生 `.mjs` 模块机械堆砌 `@param {any}` 样板的前提下，对全仓一等 `.mjs`/`.js` 强制执行空值与 DOM 收缩、属性访问、函数签名、参数 arity 与 `this` 绑定检查，同时在核心与重构模块中通过 `types/*.d.ts` 与 JSDoc 落实完整领域类型契约；
  - 采用 `moduleResolution: "node"` 配合 `rootDirs: [".", "./types/shims"]`：TypeScript 在解析相对 `.mjs` 导入时优先在 `rootDirs` 中命中 `types/shims/` 下的声明文件（`.d.mts`），从而为第三方打包文件 `vendor/katex/katex.mjs`、确定性生成文件 `i18n-catalog.mjs`/`legacy-log-tables.mjs` 以及冻结的 `web/sharedassets/markdown-render.mjs` 向全部调用方提供精确类型签名，且完全不触碰第三方目录（保持 `scripts/verify-frontend-assets.mjs` 校验通过）与冻结源文件。
- 领域类型划分（均位于 `types/`）：
  - [types/chat.d.ts](../../../../types/chat.d.ts)：聊天会话、轮次、消息块、活动与审批、历史页、`ChatState` 六切片、草稿与编辑器适配接口；
  - [types/workers.d.ts](../../../../types/workers.d.ts)：与 Go 权威 JSON 结构（[internal/workers/types.go](../../../../internal/workers/types.go)、[internal/workers/service_turns.go](../../../../internal/workers/service_turns.go)、[internal/app/workers_query_api.go](../../../../internal/app/workers_query_api.go)）严格对齐的 `WorkerInfo`、`WorkerSummary`、`WorkerVCSSnapshot`、`WorkerTurnListItem`、`WorkerTurn`、`WorkerLogEntry`（去除宽泛 `[key: string]: any` 兜底索引，确保拼写错误在 `tsc --noEmit` 暴露），以及交互提问/选项与面板列表项缓存类型；
  - [types/settings.d.ts](../../../../types/settings.d.ts)：`SessionScope`、`ApiError`、`RequestGuard`、`SerialQueue`、`SettingsTracker` 及桌面/截图/工具/联网搜索/角色/Harness/凭据/节点 DTO；
  - [types/ipc.d.ts](../../../../types/ipc.d.ts)：WebView2 `window.chrome.webview`、受限桥 `WebView2Bridge`、各浮层宿主消息契约与 `window.showSaveFilePicker` 浏览器 API 扩展。

## 4. 文件与函数规模评估

按[代码风格规范](../../code-style.md)与[800 行职责评估决策](../../adr/003-file-size-review.md)对 Wave 5A 涉及的全部新建与修改非文档文件执行物理行数（含注释和空行）与 TypeScript AST 函数规模扫描：

### 4.1 文件规模审计
- 全部 98 个受改动/新建非文档文件（`.mjs`/`.js`/`.d.ts`/`.d.mts`/`.go`/`.yml`/`.json`）均**严格低于 800 物理行提醒值**，最大文件为 [chat-ui.mjs](../../../../internal/quickinput/assets/chat-ui.mjs)（699 行）、[chat-state.test.mjs](../../../../tests/chat-state.test.mjs)（667 行）与 [workers-panel.mjs](../../../../web/workers-panel.mjs)（666 行），零文件接近或超过 1000 行软上限；
- 全部新增与核心重构模块（[chat-state.mjs](../../../../internal/quickinput/assets/chat-state.mjs) 389 行、[settings-async.mjs](../../../../web/settings-async.mjs) 167 行、[types/chat.d.ts](../../../../types/chat.d.ts) 283 行、[types/workers.d.ts](../../../../types/workers.d.ts) 237 行、[types/settings.d.ts](../../../../types/settings.d.ts) 168 行、[types/ipc.d.ts](../../../../types/ipc.d.ts) 111 行）均按单一领域职责内聚；其中全新模块 `chat-state.mjs` 与 `settings-async.mjs` 内全部函数均 `<= 100` 行；
- [web/sharedassets/markdown-render.mjs](../../../../web/sharedassets/markdown-render.mjs) 保持零改动；生成词表 `i18n-catalog.mjs`、编码表 `legacy-log-tables.mjs` 与第三方 `vendor/katex/` 属于明确排除的生成/第三方代码。

### 4.2 函数规模审计（基线 `fe0a7d4` → Wave 5A）

经 TypeScript AST 对比基线 `fe0a7d4` 与当前全部受改动的生产前端文件（`web/**`、`internal/quickinput/assets/**`），共有 **26 个** 生产函数超过 100 物理行软阈值且较基线有所增长（含 **2 个** 新跨过 100 行的工厂函数，以及 **24 个** 原已超过 100 行的既有模块/面板控制器闭包）：

| 类别 | 模块文件 | 函数名 | 基线 → 当前（增量） | 增长原因与保留内聚理由 |
|---|---|---|---:|---|
| 新超 100 行 | [log-graph.mjs](../../../../internal/quickinput/assets/log-graph.mjs) | `logGraphView` | 99 → 113 (+14) | 补充 `dispose()` 清理与类型收缩；与 DOM 元素绑定、选中态及重绘逻辑紧耦合，单文件仅 181 行，强拆会割裂视图闭包状态 |
| 新超 100 行 | [node-group.mjs](../../../../web/node-group.mjs) | `nodeGroup` | 96 → 103 (+7) | 新增变量 JSDoc 类型标注（`view`/`busy`/`requests`）与强类型 DOM 查询；核心逻辑零膨胀，保留单一群组状态机更利于追踪入组/取消竞态 |
| 既有闭包增长 | [chat-ui.mjs](../../../../internal/quickinput/assets/chat-ui.mjs) | `chatPanel` | 655 → 667 (+12) | 接入 `chat-state.mjs` 六切片、补齐 `pagehide` 销毁监听与 `strictNullChecks` 窄化；状态本体已拆至 `chat-state.mjs`/`chat-viewport.mjs`/`chat-reconcile.mjs`/`chat-submission.mjs`，主工厂仅承担装配与桥消息路由 |
| 既有闭包增长 | [worker-action.mjs](../../../../internal/quickinput/assets/worker-action.mjs) | `workerActionView` | 573 → 616 (+43) | 补齐 `pagehide` 销毁与跨项防误触/计时器统一清理、DOM 强类型窄化；浮窗交互、IME 与秘密输入生命周期高内聚，后续独立拆解视图渲染器时再做结构拆分 |
| 既有闭包增长 | [workers-panel.mjs](../../../../web/workers-panel.mjs) | `workersPanel` | 531 → 598 (+67) | 新增按 `worker_id` 索引的原位列表 DOM 复用（`listEntries`/`createWorkerListEntry`/`patchWorkerListEntry`/`findFocusedListControl`）及 JSDoc 契约；所有列表/详情缓存共享 `busyAction`/`selectedWorkerID`/`loadGuard` 闭包不变量，保持单所有者更安全 |
| 既有闭包增长 | [desktop-settings.mjs](../../../../web/desktop-settings.mjs) | `desktopSettings` | 425 → 466 (+41) | 切换至 `settings-async.mjs` 守卫并补充 JSDoc/DOM 强类型标注；热键、主题、语言三类修订基线强耦合，保留完整事务闭包避免破坏冲突对账 |
| 既有闭包增长 | [roles-actions.mjs](../../../../web/roles-actions.mjs) | `createRolesActions` | 474 → 478 (+4) | 复用 `createSerialQueue` 与补充 JSDoc；角色并发写序列化闭环内聚 |
| 既有闭包增长 | [chat-history-list.mjs](../../../../internal/quickinput/assets/chat-history-list.mjs) | `createHistoryList` | 406 → 411 (+5) | 补充 DOM 窄化与空值守卫，运行时语义未变 |
| 既有闭包增长 | [chat-images.mjs](../../../../internal/quickinput/assets/chat-images.mjs) | `chatImages` | 401 → 409 (+8) | 补充空值窄化与 `dispose()` 清理，保持上传/解码队列单所有权 |
| 既有闭包增长 | [local-commands.mjs](../../../../web/local-commands.mjs) | `localCommands` | 275 → 289 (+14) | 补充表单/运行状态强类型 JSDoc 与 `strictNullChecks` 收缩，无新业务逻辑 |
| 既有闭包增长 | [image-viewer.mjs](../../../../internal/quickinput/assets/image-viewer.mjs) | `imageViewer` | 273 → 280 (+7) | 补充 DOM 类型标注与 `showSaveFilePicker` 守卫，无新业务逻辑 |
| 既有闭包增长 | [graph-canvas.mjs](../../../../web/graph-canvas.mjs) | `graphCanvas` | 275 → 276 (+1) | 仅增加 `MouseEvent` 窄化 1 行 |
| 既有闭包增长 | [node-controller.mjs](../../../../web/node-controller.mjs) | `nodeController` | 247 → 261 (+14) | 补充强类型 DOM 辅助函数与 JSDoc 标注，保持节点探测与权限更新单闭包 |
| 既有闭包增长 | [capture-settings.mjs](../../../../web/capture-settings.mjs) | `captureSettings` | 234 → 244 (+10) | 迁移至 `createRequestGuard` 并补充强类型表单/选项 JSDoc |
| 既有闭包增长 | [command-ui.mjs](../../../../internal/quickinput/assets/command-ui.mjs) | `commandPanel` | 225 → 237 (+12) | 补充 `pagehide` 销毁、非空 `root` 窄化与移除死属性赋值 |
| 既有闭包增长 | [tool-settings.mjs](../../../../web/tool-settings.mjs) | `toolSettings` | 223 → 228 (+5) | 迁移至 `createRequestGuard`/`isRevisionConflict` 与强类型 DOM 标注 |
| 既有闭包增长 | [chat-submission.mjs](../../../../internal/quickinput/assets/chat-submission.mjs) | `createChatSubmission` | 214 → 223 (+9) | 接入 `chat-state.mjs` 切片与补充 JSDoc 契约 |
| 既有闭包增长 | [input.js](../../../../internal/quickinput/assets/input.js) | `inputEditor` | 208 → 215 (+7) | 补充 `pagehide` 销毁与 `ChatEditorAdapter` 类型标注 |
| 既有闭包增长 | [i18n-runtime.mjs](../../../../web/sharedassets/i18n-runtime.mjs) | `createI18nRuntime` | 157 → 173 (+16) | 为 `t`/`localizeMessage`/`localizeError` 添加 JSDoc 签名（纯注释增长） |
| 既有闭包增长 | [app.js](../../../../web/app.js) | `mountApp` | 162 → 165 (+3) | 补充登录表单与连接徽章 DOM 窄化，并消除 `harnesses.stop()` 重复调用 |
| 既有闭包增长 | [roles-settings.mjs](../../../../web/roles-settings.mjs) | `rolesSettings` | 156 → 164 (+8) | 迁移至 `createRequestGuard` 并补充空值守卫 |
| 既有闭包增长 | [log-pane.mjs](../../../../internal/quickinput/assets/log-pane.mjs) | `logPane` | 140 → 147 (+7) | 补充 `dispose()` 清理与 DOM 窄化 |
| 既有闭包增长 | [chat-viewport.mjs](../../../../internal/quickinput/assets/chat-viewport.mjs) | `createChatViewport` | 122 → 124 (+2) | 接入 `chat-state.mjs` 与审批卡/消息节点 `HTMLElement` 窄化 |
| 既有闭包增长 | [command-selection.mjs](../../../../web/command-selection.mjs) | `commandSelection` | 117 → 120 (+3) | 补充强类型 DOM 查询变量声明 |
| 既有闭包增长 | [hotkey-recorder.mjs](../../../../web/hotkey-recorder.mjs) | `hotkeyRecorder` | 115 → 117 (+2) | 补充 `recordMode` 联合类型与 DOM 标注 |
| 既有闭包增长 | [chat-connection.mjs](../../../../internal/quickinput/assets/chat-connection.mjs) | `connectionView` | 101 → 104 (+3) | 补充 `Promise.withResolvers` 类型窄化 |

评估结论：上述 26 处增长均来自零运行时成本的 JSDoc 类型注释、静态 `strictNullChecks` 窄化、`pagehide` 清理钩子或列表原位 DOM 复用，均为模块级工厂闭包（通过闭包自然封装私有状态与事件监听释放）；机械拆出无状态子函数反而会暴露内部可变状态并增加传参噪音，因此按[代码风格规范](../../code-style.md)记录评估并保持当前高内聚边界，待后续涉及功能重构时再按独立子职责拆解。

## 5. 验收条件与可复现验证命令

验收条件：
1. `npm run typecheck`（`tsc --noEmit`）全量检查输出 **0 错误**，且无任何一等 `.mjs`/`.js` 文件使用 `// @ts-nocheck`。
2. `web/sharedassets/markdown-render.mjs` 保持零改动，`node_modules/` 保持未追踪且不污染 `git status`，`Get-SourceFingerprint` 正常通过。
3. 动态全量 Node 单元测试（`tests/*.test.mjs`，含 `automation-coverage.test.mjs`、`chat-state.test.mjs`、`settings-async.test.mjs`、`workers-panel-dom-reuse.test.mjs`、`web-interactions.test.mjs`）零失败。
4. 四层 i18n 守卫（`scripts/check-i18n.ps1`）与前端第三方资源完整性校验（`scripts/verify-frontend-assets.mjs`）全部通过。
5. `go vet ./...`、受影响 Go 包测试（`./web/...`、`./internal/webviewhost/...`、`./internal/inputhost/...`、`./internal/quickinput/...`、`./internal/i18n/...`、`./internal/archcheck/...`）与 Linux 交叉编译（`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...`）全部通过。
6. 全仓 Markdown 相对链接扫描零死链且所有链接目标均受版本控制；`git diff --cached --check` 无空白或冲突标记错误。

可复现验证命令（均在仓库根目录执行）：
- 安装锁定 dev 依赖并执行零构建前端静态类型检查：
  ```powershell
  npm ci
  npm run typecheck
  ```
- 动态全量 Node 前端与自动化覆盖单测、i18n 守卫与前端资源完整性：
  ```powershell
  $tests = @(Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File | Sort-Object Name | ForEach-Object { $_.FullName })
  node --test @tests
  pwsh -NoProfile -File ./scripts/check-i18n.ps1
  node ./scripts/verify-frontend-assets.mjs
  ```
- 源码指纹烟测（验证 `node_modules/` 排除与新配置文件兼容）：
  ```powershell
  pwsh -NoProfile -Command ". ./scripts/dependency-tools.ps1; Get-SourceFingerprint '.'"
  ```
- Go 静态检查、相关包回归测试与 Linux 交叉编译：
  ```powershell
  go vet ./...
  go test -count=1 ./web/... ./internal/webviewhost/... ./internal/inputhost/... ./internal/quickinput/... ./internal/i18n/... ./internal/archcheck/...
  $env:GOOS='linux'; $env:GOARCH='amd64'; $env:CGO_ENABLED='0'; go build ./...
  ```

验证边界：
- 工程验证覆盖静态类型检查（`tsc --noEmit`）、Node 契约与 DOM 复用测试、i18n 四层守卫、第三方资源校验、源码指纹、Go 静态检查与单元测试、资源白名单闭包与跨平台交叉编译；
- 真实 Windows 交互桌面下的 WebView2 渲染器加载、本机与配对节点真机聊天验收需在交互桌面环境独立执行，不以 Node 替身 DOM 测试替代实机用户验收。
