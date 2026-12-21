# 按钮文字选择

[WEB-UX-08](../../../web/requirements.md) 要求在图片预览工具栏和其他按钮上拖动时，不选中按钮文字。范围包括快捷输入、聊天、截图编辑器、命令日志、桌面通知、协作者操作窗口和 Web 管理页。按[视觉与文案设计](../../../web/design.md#视觉与文案)在各入口的基础样式处理，本机与配对话题共用。属于[展示操作](../../../automation/coverage.md#人工例外与纯展示操作)，沿用现有文本读写接口。

## 验证

按[浏览器测试说明](../screen-capture/validation.md#工程检查入口)配置 Playwright 和 Edge，运行 `node --test tests/button-selection-browser.test.mjs` 和 `node tests/chat-capture-browser.mjs`。

- 从按钮内或相邻空隙开始拖动，跨过多个按钮，检查没有选中按钮文字。复测动态按钮、下拉框和折叠开关，鼠标和键盘仍能操作。
- 在快捷输入和聊天中打开草稿或历史图片，检查图片工具栏、文件名和像素读数。文字输入、消息、代码块与命令日志仍可选择和复制，显式复制操作保持原功能。
