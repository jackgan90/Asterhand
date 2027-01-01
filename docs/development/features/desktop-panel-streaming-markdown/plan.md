# 桌面协作侧栏流式 Markdown

## 范围与约束

对应[全局需求](../../../overview/requirements.md) R10、C06 和 [Web 需求](../../../web/requirements.md) WEB-HARNESS-09。Codex Desktop 与 Antigravity App 共用同一个实时预览，生成期间就按最终结果的轻量 Markdown 样式阅读。保留[自适应吐字](../desktop-panel-ux-polish/plan.md)、隐藏恢复、减少动态效果、底部跟随及手动上滚行为。

沿用 [ADR-007](../../../automation/adr/007-desktop-harness-panels.md)。预览只消费宿主已提供的当前段可见文本，阶段说明或结果确认后仍以节点内容为准。工具日志、工作树快照、主 Web、快捷聊天的展示规则及各端业务接口维持原状。按[自动化覆盖清单](../../../automation/coverage.md)复用现有原文读取，无新增依赖或公共操作。

## 实现与验收

- 按[Web 设计](../../../web/design.md#桌面协作面板codex-desktop-与-antigravity-app)分离 Markdown 结构识别与逐帧显示，沿用共享解析、受控 DOM、复制和资源上限。标题、列表、引用、强调、行内代码按结构逐字显现。围栏代码保留缩进、换行、语言和字面竖线。
- 暂存尾部疑似表头与分隔行，能够确认时直接生成网格，继续在对应单元格里追加。排除表格或预览被截断时释放未决文本。已显示的行和列宽保持稳定，宽表只在自身横滚，表后段落独立显示。
- 追加期间保留已有节点、选区和滚动位置。复制只取已展示的表格原文或代码内容。终答延续相同预览原文时保留宽表和代码框的横滚位置。换段、修订、隐藏、恢复、收起、终态切换与销毁均不得重复显示旧内容。
- 在禁止异步剪贴板的内嵌页面中，分别从实时预览和最终结果复制，粘贴后核对表格的 Markdown 原文和代码的缩进、换行。验证复制失败时无成功反馈、重试成功后提示消失，普通手动复制不受影响。

## 规模与职责

[流式 Markdown 视图](../../../../web/panel/desktop-panel-markdown.mjs)独立负责结构复用和逐帧更新。[吐字控制器](../../../../web/panel/desktop-panel-stream.mjs)的 `createAdaptiveTextStreamer`（106 行）和[轮次视图](../../../../web/panel/desktop-panel-turn.mjs)的 `createPanelTurn`（119 行）分别管理动画帧与轮次请求的生命周期，保留各自的取消、状态和收尾逻辑，避免调用方同时维护两份状态。

[内嵌面板浏览器测试](../../../../tests/workers-desktop-panel-browser.mjs)约 940 行。原有跨轮滚动用例约 105 行，集中控制模拟主机回包、时钟和同一滚动容器，需要在一次连续操作中验证日志失败前后的状态。新的分段显示检查放在[交互测试](../../../../tests/desktop-panel-ux-browser.mjs)独立函数中，复用原有宿主和协作者切换场景（159 行）。[轮次视图测试](../../../../tests/desktop-panel-turn-ui.test.mjs)保留共用的模拟 DOM 工厂（188 行，节点创建函数 142 行），让文本节点和父子关系在同一棵树上同步维护。各文件均低于 1000 行。

## 验证

用 Node 的受控动画帧逐段输入，覆盖半行、代码与转义、跨轮询续写、非表格、超限和状态清理。用[内嵌面板浏览器夹具](../../../../tests/workers-desktop-panel-browser.mjs)检查真实布局、选区、滚动与终答。按[测试说明](../../../../tests/README.md)配置 Playwright 和 Edge 后运行以下命令。

~~~powershell
node --test tests/desktop-panel*.test.mjs tests/workers-markdown.test.mjs tests/chat-table.test.mjs
npm run typecheck
node scripts/verify-frontend-assets.mjs
pwsh -NoProfile -File ./scripts/check-i18n.ps1
go test -count=1 ./web/panel
~~~

桌面验收时用两个宿主分别观察窄侧栏长命令表、代码与连续段落，比较实时和历史展示，检查切换协作者后无残留。
