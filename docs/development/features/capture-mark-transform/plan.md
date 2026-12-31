# 截图与图片编辑已添加图元移动与大小调整

**状态**：已完成实现、工程验证及本机用户验收（推送与发布另行确认）。

## 基本信息

- **功能名称**：`capture-mark-transform`（截图与图片编辑已添加图元移动、缩放与删除）
- **目标与用户价值**：用户在截屏（全局热键、聊天剪刀）或已有图片二次编辑（查看器“编辑”）中，向画面添加矩形、椭圆、箭头或文字后，无需撤销重画，可直接选中该图元并拖拽移动位置、调整宽高/端点/字号或删除，且每次有效变换均作为增量步骤记入撤销/重做历史。
- **关联需求 ID**：[全局需求 C02、C08](../../../overview/requirements.md)、[Web 需求 WEB-CAP-03](../../../web/requirements.md)、[截图功能计划](../screen-capture/plan.md)
- **相关领域权威文档**：[截图与图片编辑交互设计](../../../web/screen-capture.md)、[Web 交互需求](../../../web/requirements.md)、[Windows 截图宿主与数据流](../../../installation/screen-capture.md)、[日常操作覆盖清单](../../../automation/coverage.md#截图与图片编辑)
- **ADR**：无新架构决策（沿用现有受限截图页面、单画布源像素编辑模型与纯前端零构建 ES module 架构）。

## 范围

### 本次实现

1. **统一无限平面变换模型**：
   - 所有已提交图元均位于未旋转的无限二维源坐标平面（仅保留有限数值防溢出护栏 `±1_000_000`），截图蓝色选区（`doc.crop`）与图片编辑画布统一作为裁剪视口；
   - 图元拖动、缩放与文字编辑态移框（`textMove`）均不受蓝色选区边界阻挡，越界部分被视口原生裁剪，扩大选区、撤销或移回时完整可见。
2. **四类可编辑图元**（`rectangle`、`ellipse`、`arrow`、`text`；`pen` 与 `mosaic` 不参与选中）：
   - **矩形、椭圆**：仅描边轮廓命中（空心内部不拦截继续绘制，极小图形回退整体命中），选中显示虚线外框与 8 向方形手柄；拖动轮廓整体平移，拖动边/角调整宽高，拖过对边时钳位在最小 `2 px` 不镜像翻转。
   - **箭头**：箭杆线段与箭翼命中，选中仅显示首尾 2 个端点手柄（无冗余矩形外框）；拖箭杆/箭翼整体平移，拖任一端点自由改变长度和方向（最小长度 `3 px` 投影保护）。
   - **文本**：包围盒命中（兼容旋转后相对转角 `(doc.turns - mark.turns + 4) % 4`），选中显示虚线框与 4 角手柄；拖主体平移（带 `3 CSS px` 拖动死区防双击抖动），拖角手柄等比缩放字号（`8–128 px` 钳位并锁定对角锚点，越过锚点不翻转）；双击仍进入原位文本编辑。
3. **无独立选择工具的流畅交互**：
   - 无激活工具或激活四类可编辑工具时均可直接悬停、选中、移动与缩放已有四类图元；激活画笔/马赛克时自动取消选中并跳过图元命中；
   - 命中优先级：当前选中图元手柄 → 选区/裁剪 8 手柄 → 选区可见区内的图元主体（绘制逆序，顶层优先） → 空白区既有逻辑；
   - 新绘完图元不自动加手柄；主动选中并拖动后保留选中态便于连续微调，拖动时暂隐手柄与工具栏，切工具、点空白、开始裁剪/录屏或调整选区清空选中。
4. **键盘、层序与撤销/重做**：
   - `Esc`（及截屏模式右键）按从内到外顺序先取消图元选中，再次触发才退出截图；
   - 选中图元时按 `Delete` / `Backspace` 删除该图元（原位移除，记入历史）；
   - 每次有效移动、缩放、端点调整与删除均经 `EditDocument.replace(mark, index)` 记录为单步增量历史，保留原绘制层序（含拖拽预览期原位替身渲染，不因马赛克或其他图元产生松手跳层），无实际变化不入栈且不破坏 redo 分支；撤销/重做后自动同步手柄选中态。
5. **全模式与宿主兼容**：
   - 同时覆盖 `screen`、`chat` 与 `edit`（任意显示缩放、平移及 0°/90°/180°/270° 旋转）；
   - DOM 选中框与手柄绝不写入导出 Canvas；支持星核/霜蓝双主题与系统高对比度；Go 端 `internal/capture/surface_windows.go` 白名单同步放行新纯逻辑模块。

### 明确非目标

- 不支持画笔（`pen`）或马赛克（`mosaic`）的选中、移动或缩放；
- 不支持多选、群组、自由角度旋转手柄、层序重排或通过样式栏批量改写已选非文本图元的颜色/线宽（文本内容及样式仍通过双击原位编辑修改）；
- 不引入自动折行可变宽文本框；
- 不新增运行时依赖、IPC 协议字段、持久化设置或 CLI/MCP 自动化操作（沿用[覆盖清单](../../../automation/coverage.md#截图与图片编辑)纯本地标注边界）。

### 依赖和待验证假设

- 依赖现有 WebView2 受限资源白名单（[surface_windows.go](../../../../internal/capture/surface_windows.go)）与依赖闭包守卫（[assets_windows_test.go](../../../../internal/capture/assets_windows_test.go)）。
- 依赖零构建 TypeScript 静态类型检查（`npm run typecheck`）与 Node/Playwright 测试链。

### 验收用例及预期可见结果

1. 截屏与图片二次编辑中依次添加矩形、椭圆、箭头、文字，不切额外工具即可悬停出现移动光标、单击显示对应手柄（8/8/2/4）、拖移位置、拖拽缩放/端点、双击改字并正常导出不含手柄的成品 PNG。
2. 将矩形/椭圆/箭头/文字拖出蓝色选区外一部分，超出部分在预览与导出中被裁剪；扩大选区或撤销后完整显现。
3. 缩放矩形/椭圆/文本拖过对边或对角时停在最小尺寸/字号，不跨边翻转；拖拽箭头端点至极短时保持有效最小长度。
4. 选中图元后按 `Delete` / `Backspace` 删除、`Esc` 取消选中；连续 `Ctrl+Z` / `Ctrl+Shift+Z` 逐步回退/重做每一步移动、缩放与删除，且不改变与马赛克/其他图元的绘制层序；单纯点击选中不产生空撤销步。
5. 查看器编辑模式旋转 90°/180°/270° 并缩放后，四类图元的命中、手柄方向、光标、平移与缩放（含文本相对转角）均与视觉方向一致。

## 实施与文档同步

- **实施步骤**：
  1. 同步本计划与领域权威文档（[交互设计](../../../web/screen-capture.md)、[Web 需求](../../../web/requirements.md)、[路线图](../../roadmap.md)、[文档导航](../../../README.md)）；
  2. 更新 [capture-document.mjs](../../../../internal/quickinput/assets/capture-document.mjs)（`MIN_SHAPE_SIZE`、`MIN_ARROW_LENGTH`、`editableTools`、`sameMark`、`undo`/`redo` 步进摘要）、新增 `internal/quickinput/assets/capture-marks.mjs`（`MarkSpace`、策略表、命中、手柄、无限平面平移/缩放与光标）、更新 [capture-render.mjs](../../../../internal/quickinput/assets/capture-render.mjs)（`textCorners` 与原位替身预览）；
  3. 更新 [capture.html](../../../../internal/quickinput/assets/capture.html)、[capture.css](../../../../internal/quickinput/assets/capture.css)、[capture-overlay.mjs](../../../../internal/quickinput/assets/capture-overlay.mjs)、[capture.mjs](../../../../internal/quickinput/assets/capture.mjs) 与 [surface_windows.go](../../../../internal/capture/surface_windows.go)；
  4. 补充 [tests/capture-editor.test.mjs](../../../../tests/capture-editor.test.mjs) 与 [tests/capture-browser.test.mjs](../../../../tests/capture-browser.test.mjs)，执行全量门禁检查。
- **自动化覆盖说明**：本功能属于本机标注与临时撤销历史，按[覆盖清单](../../../automation/coverage.md#截图与图片编辑)归入人工本地编辑与展示等价范畴，不新增公开业务操作或 CLI/MCP 入口。

## 规模与拆分评估

- 为避免 [capture.mjs](../../../../internal/quickinput/assets/capture.mjs)（原 602 行）承担过多纯几何与分类型策略计算导致逼近 800 行，将可编辑图元命中、手柄投影、无限平面平移/缩放与光标映射抽离至零 DOM 的独立纯模块 [capture-marks.mjs](../../../../internal/quickinput/assets/capture-marks.mjs)。
- 本次新增或修改后的手写文件物理行数如下，全部低于 800 行提醒值且无超过 100 行的单函数：
  - [capture-marks.mjs](../../../../internal/quickinput/assets/capture-marks.mjs)：480 行
  - [capture.mjs](../../../../internal/quickinput/assets/capture.mjs)：721 行
  - [capture-document.mjs](../../../../internal/quickinput/assets/capture-document.mjs)：174 行
  - [capture-render.mjs](../../../../internal/quickinput/assets/capture-render.mjs)：280 行
  - [capture-overlay.mjs](../../../../internal/quickinput/assets/capture-overlay.mjs)：179 行
  - [capture.html](../../../../internal/quickinput/assets/capture.html)：156 行、[capture.css](../../../../internal/quickinput/assets/capture.css)：270 行
  - [surface_windows.go](../../../../internal/capture/surface_windows.go)：478 行
  - [capture-editor.test.mjs](../../../../tests/capture-editor.test.mjs)：412 行、[capture-browser.test.mjs](../../../../tests/capture-browser.test.mjs)：623 行

## 验证与维护

- **工程验证命令**：
  - `npm run typecheck`
  - `node --test tests/capture-editor.test.mjs tests/capture-shared.test.mjs tests/capture-settings.test.mjs`
  - `go test ./internal/capture -run TestCaptureModuleClosureIsEmbeddedAndAllowed -count=1`
  - `pwsh -NoProfile -File ./scripts/check-i18n.ps1`
  - `go test ./...`、`go vet ./...`
  - Playwright 浏览器回归（具备 `ASTERHAND_PLAYWRIGHT_MODULE` 与 `ASTERHAND_BROWSER_EXECUTABLE` 时运行 `node --test tests/capture-browser.test.mjs`）
- **前置环境与未覆盖边界**：真实 Windows 桌面全局热键、混合 DPI、中文 IME 双击与剪贴板/贴图体验需在本地安装后由用户实机验收；macOS/Linux 不在当前 Windows 截图宿主覆盖范围。
- **相关文档**：[屏幕截图总计划](../screen-capture/plan.md)、[截图验收方案](../screen-capture/validation.md)、[交互设计](../../../web/screen-capture.md)、[宿主实现](../../../installation/screen-capture.md)。
