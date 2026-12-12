# Web 设置界面即时生效语义与无闪烁重构计划

## 范围

重新梳理 Web 设置弹窗的交互与生效语义：移除跨四页的统一 `<form id="settings-form">` 与全局“保存设置”页脚，绝大多数配置项改为改动后立即生效；仅保留认证凭据、存在无效中间态或副作用的手工热键编辑以及旧版跨设备任务配置的局部显式确认；同时消除设置弹窗内控件在保存中或重新打开时的无效禁用与状态文本闪烁。

- **需求 ID**：修订 `WEB-UX-03`、`WEB-11`、`WEB-13`，新增 `WEB-UX-07`。
- **涉及领域**：`web`、`automation`、`node`。

## 判定标准

设置项默认采用**即时生效**，仅满足以下任一条件时保留显式确认：

1. **认证与秘密录入**：需要输入或替换 API 密钥，采用就地编辑态（保存/取消）与独立的破坏性清除确认对话框。
2. **中间态无效或有副作用**：逐步修改会产生无效组合（快捷输入高级手动选键）、或会创建目录/需要重启服务（旧版跨设备任务配置）。
3. **旧版（Legacy）字段隔离**：多节点间匹配与旧版文件任务派发相关设置集中放入独立分页，使用局部表单提交，便于后续整体移除。

## 逐项生效语义

| 分页 | 设置项 | 生效语义 | 交互与反馈 |
|---|---|---|---|
| 通用 | 设备名称 | 即时生效 | 失焦或 Enter 触发 `settings_patch`；空值恢复基线并报错；Esc 恢复基线；成功后标签旁短暂显示 `✓ 已保存` |
| 通用 | 界面语言、外观主题、显示桌面图标、开机自动启动 | 即时生效 | 各自独立接口即时写入；失败回滚并原地提示 |
| 助手 | 模型服务 | 只读显示 | 显示当前提供商名称，不展示单选项下拉框 |
| 助手 | API 密钥 | 显式确认（认证） | 已保存态展示状态与“更换 / 清除”；点击“更换”或未配置时就地展开密码输入与“保存 / 取消”，Enter 保存、Esc 取消；“清除”先确认再立即删除；保存后不自动发模型测试请求 |
| 助手 | 模型选择 | 即时生效 | 纵向单选列表；无密钥时禁用；切换时调用 `settings_patch`，聊天忙等失败自动回滚选区并原地说明 |
| 助手 | 允许助手调用工具、执行模式、已始终允许项目 | 即时生效 | 开关、标准/极速模式切换及移除规则立即生效，无额外二次确认 |
| 快捷输入 | 启用快捷输入 | 即时生效 | 开关切换立即写入 `/api/desktop/settings` |
| 快捷输入 | 快捷键录制 | 录完即应用 | 录制到合法组合后先调用 `/api/desktop/check` 检查占用，通过后立即应用；冲突时保留原组合并就地报错 |
| 快捷输入 | 手动选择按键（高级） | 显式“应用” | 修饰键/按键与已保存配置不一致时才显示“应用”按钮，点击后执行检查并应用 |
| 快捷输入 | 恢复默认 / 重试生效 | 即时动作 | 直接提交默认重置或恢复动作 |
| 编程智能体 | 权限开关、手工路径、冲突修复与轮次控制 | 保持既有语义 | 开关即时生效；手工路径局部保存/清除 |
| 跨设备任务（旧版） | 访问地址、监听地址、文件任务目录、使用 Tailscale 地址 | 局部显式保存 | 独立 `<form id="legacy-network-form">`，有未保存修改时才启用“保存”并提示“有未保存的修改”；关闭弹窗若有未保存修改弹窗确认；请求中始终携带基线名称、模型与运行环境 |
| 关于 | 版本、运行环境、设备 ID、数据目录、停止本机服务 | 只读与危险动作 | “运行环境”从助手页迁入此处只读展示；停止服务保留现有确认弹窗 |

## 无闪烁规则

1. **禁止保存中或加载中禁用无关控件**：仅在平台不支持、未安装或依赖条件未满足（如未配置密钥时禁用模型单选、未启用工具时禁用执行模式）时设置 `disabled`；异步写入与重开刷新期间使用 JS 并发标志拦截重复操作并在对应容器上标记 `aria-busy`。
2. **状态说明稳态化**：说明文本与状态行仅在出错或持久状态真正变化时更新；成功的保存过程不切换为“正在保存…”，所有状态与色调更新通过 `setText` / `setTone` 去重写入。
3. **重开保留上次视图**：已有快照数据时重新打开设置不清空或置灰界面，后台拉取完成后静默对齐。
4. **仅对主动点击的操作按钮本身设置忙碌态**：如密钥“保存”按钮或编程智能体行内操作按钮，不波及同页其他控件。

## 后端改动

- **新增 `POST /api/settings/credential`**（[settings_credential.go](../../../../internal/app/settings_credential.go)、[api.go](../../../../internal/app/api.go)）：人工专用的密钥保存与删除接口；空密钥返回 `400`（`err.app.credential_empty`）；经过 `settingsAdmissionLocked` 检查任务锁、probe 与聊天配置锁；更新后使模型诊断失效并触发 `requestPeerSync` 与 `notifyRefresh`，返回最新 `has_key`、`revision`、`ready` 与 `capabilities`；在 [automation-coverage.json](../../../../contracts/automation-coverage.json) 登记为 `human`。
- **收窄旧版任务锁**（[settings_service.go](../../../../internal/app/settings_service.go)）：新增 `nameOnlyChange`，仅修改设备名称与 `name_default` 时跳过旧版未结束 `job` 与 `probeRunning` 阻断；`stopping` 与模型/运行环境/凭据的 `Chat.BeginConfiguration()` 保持不变。
- [节点设置处理器](../../../../internal/app/settings_api.go)在 `POST /api/settings` 中先由 `prepareNodeSettings` 校验 `endpoint` 格式并通过 `applySettingsNames` 计算候选 `Config`，再调用 `settingsAdmissionLocked`，确保 `nameOnlyChange` 能准确识别 `root` 与 `endpoint` 的变更。校验和准入完成前不创建目录或写入凭据。
- **节点设置修订语义与非阻塞刷新**（[automation_settings.go](../../../../internal/app/automation_settings.go)、[node-settings.mjs](../../../../web/node-settings.mjs)）：节点设置修订号（`nodeSettingsRevision`）由名称、默认名标记、LLM、运行环境、访问地址、监听地址与项目目录的内容哈希决定，工具权限、诊断状态与凭据写入不再使设置页修订失效而误报冲突；即时保存成功后，名称、设备状态（`refreshPeers({waitPeers: false})`）与诊断刷新均为非阻塞触发，避免离线配对设备的探测（每台最长 10 秒）锁住后续设置操作。

## 模块拆分与自动化边界

- 前端将 `web/node-settings.mjs` 按职责拆分为 [node-settings.mjs](../../../../web/node-settings.mjs)、[credential-settings.mjs](../../../../web/credential-settings.mjs)、[legacy-network-settings.mjs](../../../../web/legacy-network-settings.mjs) 与 [settings-feedback.mjs](../../../../web/settings-feedback.mjs)，并在 [embed.go](../../../../web/embed.go) 中注册，便于后续整体删除旧版跨设备分页。
- 节点设置（名称、模型）与桌面热键不再向 [live-editors.mjs](../../../../web/live-editors.mjs) 注册未保存草稿编辑器，Web 端名称与模型直接通过 `settings_patch` 原子提交，冲突时自动重拉基线并提示刷新（详见 [draft-handoff.md](../../../automation/draft-handoff.md) 与 [coverage.md](../../../automation/coverage.md)）。
- **模块隔离与并发保护**：
  - 设备名称输入引入编辑序列号与 IME 组字保护（`isComposing || keyCode === 229`），保存途中继续输入不会被旧回包覆盖，确认后串行补发最新值；
  - 密钥编辑状态按弹窗打开代次隔离，关闭重开后旧响应不清空新输入；若密钥保存返回修订号与本地基线不一致，触发非阻塞基线刷新；
  - 旧版分页按字段跟踪本地脏状态，基线刷新只更新未编辑字段而不覆盖其他窗口修改；确认放弃关闭时取消尚未发出的排队提交；
  - 快捷输入启用开关采用即时刷新且保留高级手动选键草稿，409 冲突刷新后下一次开关点击使用最新修订号；
  - 桌面图标与开机自启开关在请求进行中排队保留最新勾选目标，结束后若与确认态不同自动补发一次更新。
  - 助手工具权限（[tool-settings.mjs](../../../../web/tool-settings.mjs)）在请求进行中排队保留后续“始终允许”规则移除、授权开关与执行模式操作，并在弹窗关闭后继续完成已点击的规则移除与授权变更，再消费后续操作时按最新 `policy_revision` 串行提交。

## 文件规模说明

- `web/i18n-catalog.mjs` 与 `internal/quickinput/assets/i18n-catalog.mjs` 均由 `scripts/sync-i18n.mjs` 确定性生成，不计入人工源文件 1000 行软约束。
- 全部生产源码与静态资源文件（HTML、CSS、MJS、Go）均控制在 1000 物理行以内。
- [节点名称与模型](../../../../tests/web-node-settings.test.mjs)、[凭据](../../../../tests/web-credentials.test.mjs)、[旧版跨设备设置](../../../../tests/web-legacy-network.test.mjs)和[弹窗并发](../../../../tests/web-settings-concurrency.test.mjs)分别使用[共享页面夹具](../../../../tests/web-page-fixture.mjs)创建独立页面。另见[设置并发专项](../../../../tests/settings-concurrency.test.mjs)。

## 验收与验证

- 词表与资源守卫：`node scripts/sync-i18n.mjs --check`
- 前端单测：`$uiTests = Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File; node --test $uiTests.FullName`
- 后端构建与测试：`go build ./...`、`go vet ./internal/app/...`、`go test -count=1 ./internal/app/... ./internal/automation/... ./internal/i18n/... ./web/...`
- 视觉无闪烁需人工在浏览器中实测确认：助手页切换执行模式、通用页切换桌面图标与开机自启、快捷输入录制与开关切换，以及重复打开设置面板时控件不闪烁。
