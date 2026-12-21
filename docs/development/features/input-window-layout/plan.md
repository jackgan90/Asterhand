# 快捷输入与聊天窗口交互

落实 [AST-UX-01–04、AST-CHAT-IMG](../../../assistant/requirements.md)、[WEB-CHAT-03、WEB-CAP-05](../../../web/requirements.md) 和 [INST-28](../../../installation/requirements.md)。本机和配对话题共用窗口逻辑。日志、通知、任务执行和授权规则保持原样。

## 设计与验收

- 一个无边框窗口，首次按快捷键显示小窗。前台按快捷键隐藏，失焦、被遮挡、最小化或隐藏后直接激活原视图。非输入法组合时从任意控件按 Esc 都隐藏。重复小窗 → 会话或继续 → 快捷输入 → Esc，确认隐藏，恢复时仍在小窗。复测聊天被全屏应用覆盖再呼回，首帧到稳定显示均保持聊天。
- 四边四角可拖动，宽度共享，聊天高度和小窗基础高度独立。按节点保存逻辑尺寸与分栏比例，重新启动验证。小窗按内容增长，删除内容后回到基础高度。跨 DPI 屏幕检查工作区限制，单独调整宽度不锁定高度。
- [图片预览](../chat-images/plan.md)打开时仍能从四边四角调整当前窗口。分别从快捷输入草稿、聊天草稿和历史打开大图，在本机和配对话题验证。适应窗口时检查图片随可用区域变化，手动缩放和平移后检查视角保持。关闭预览后确认尺寸、草稿及窗口边缘拖动仍有效。
- 宽窗拖动分栏时检查列表搜索、折叠、阅读位置和跟随最新。窄窗保留切页。双击分隔线仅复位比例。两种模式下右键标题栏空白处，检查 Windows 系统菜单底部有且仅有一项“恢复默认大小”。切换语言后菜单文字同步更新，选择该项恢复全部默认尺寸和分栏，保持原模式、话题和草稿。
- 两种模式在最小宽度下都可拖动标题栏空白处移动窗口，按钮及图标可点击。两种模式均可从标题栏打开本机 Web 首页。命令错误入口仍定位命令。验证两种主题、中英文、待审批、未读、图片、命令列表、助手选择和输入法。

## 模块边界

边框和本机偏好由原生宿主管理，分栏和阅读位置由页面管理。[图片查看器](../../../../internal/quickinput/assets/image-viewer.mjs)打开时把同一组边缘拖动区域移进模态框，关闭时归还。沿用原窗口尺寸规则和[展示操作边界](../../../automation/coverage.md#人工例外与纯展示操作)。中英文 JSON 各自维护一个完整语言目录，保持现有单文件结构以便校验键集和占位符。内嵌 i18n-catalog.mjs 由同步脚本生成。

## 验证

按[浏览器测试说明](../screen-capture/validation.md#工程检查入口)运行 `node tests/chat-capture-browser.mjs`，检查八个方向的鼠标命中、图片适应与原比例显示。Windows 交互测试覆盖 `TestNativeChatImageWorkflow` 和 `TestNativeChatWindowLayout`。

运行 `go test ./internal/quickinput/... ./internal/desktop ./internal/app`、`node --test tests/*.test.mjs` 和 [前端与桌面验证](../../../../scripts/README.md)。Windows 交互桌面设置 `ASTERHAND_CHAT_GATE=1` 后运行 `go test ./internal/quickinput -run 'TestNativeChat|TestChatSurfaceDesignGate|TestNativeCompact|TestNativeCommand|TestNativeLocalCommands' -count=1`，配合上述人工用例。设计见[会话导航](../../../assistant/conversations.md)和[宿主](../../../installation/design.md)。
