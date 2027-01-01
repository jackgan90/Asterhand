# Codex 协作面板只使用侧栏

## 需求与范围

落实[全局需求](../../../overview/requirements.md) R10、[自动化需求](../../../automation/requirements.md) AUTO-HARNESS-10 与 [Web 需求](../../../web/requirements.md) WEB-HARNESS-09。协作面板为完整的侧栏布局。把同一页面缩进对话后，标题和输入区会挤压正文，用户再展开旧页面还可能看到同一任务的两个标签。

Codex 首次派发与手动入口共用资源，资源声明和页面初始化均只提供 `fullscreen`。沿用[面板授权边界](../../../automation/adr/007-desktop-harness-panels.md)和[引导页回读](../codex-panel-bridge-reload/plan.md)，保持 Antigravity 的入口和显示模式。无需新增公共操作，读取能力见[覆盖清单](../../../automation/coverage.md)。

## 规模与职责

[内嵌浏览器测试](../../../../tests/workers-desktop-panel-browser.mjs)约 940 行，跨轮滚动用例约 110 行。该用例在同一滚动容器中验证迟到的结果与分页失败重试，保留连续操作，在读取协作者列表时同步切换轮次，检查错误时暂停轮询。关闭再重开场景独立放在[引导页测试](../../../../tests/desktop-panel-reload-browser.mjs)。

## 验证

- 运行 `go test -count=1 ./web/panel ./internal/automation` 和 `go test -count=1 -run '^TestCodexPanel(FirstDispatch|Stdio)$' ./internal/app`。核对每次读取的元数据、两种宿主实际发出的握手、首次派发与手动入口。按[测试说明](../../../../tests/README.md)配置浏览器，覆盖开发诊断页和重开。
- 按[三级热更新](../desktop-panel-hot-reload/plan.md)更新节点和常驻 MCP 连接，记录旧对话原有的标签和内嵌页。关闭侧栏，从原对话的 Asterhand 入口重开一次，检查是否只出现一个标签、主对话是否多出内嵌页、原协作者及轮次是否保留。区分已有派发卡片与本次新建的页面。
- 关闭原消息打开的标签，从侧栏「+ → Asterhand」重开，核对只有一个可见标签，原消息没有内嵌面板。随后保留这个标签，再点击原消息的打开按钮，单独记录宿主是否复用标签。若同时显示两个视图，核对各自的入口和所选任务，用 `workers_turns` 确认没有新增轮次。
- 用内嵌页面模拟宿主初始化为 `inline`，再依次切换到 `fullscreen`、`inline` 并恢复。检查内嵌时不显示操作区、不新增业务请求、弹性高度报告为零，恢复时原任务、草稿及刷新可用，单独更新主题不会误唤醒。宿主工具卡片外框由桌面应用管理。
- 在新对话首次派发后关闭自动打开的侧栏，再手动重开，检查相同条件。宿主决定如何保留旧页面，不能用手动入口的结果替代首次派发验收。
