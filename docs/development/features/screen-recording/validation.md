# 本地录屏验证

使用带 WebView2 的 Windows x64、PowerShell 7、项目指定的 Go 和 Node.js、Visual Studio 2022 或更新版本的 MSVC x64、Windows SDK 10.0.26100 或更新版本。合成文件检查使用本机已有的 FFmpeg 与 ffprobe 8.1。它们仅供测试。桌面检查分批运行，保留其他应用的工作状态。

## 不访问桌面内容的检查

在仓库根目录执行。图形测试仍需要 D3D11 和可用的系统媒体组件。

```powershell
go test -count=1 ./internal/quickinput/... ./internal/i18n ./internal/environment ./internal/devnodes
go vet ./internal/quickinput/... ./internal/environment ./internal/devnodes
pwsh -NoProfile -File ./scripts/check-i18n.ps1
node --test tests/recording-filmstrip.test.mjs
pwsh -NoProfile -File ./tests/recording/engine-build.ps1
node tests/recording/engine-test.mjs
```

- [Go 测试](../../../../internal/quickinput/record_windows_test.go)核对单屏选区、负坐标、越界窗口修正、截图热键找回与退出后重新取景、参数白名单、设备序号、控制应答、自动停止、锁屏和换屏、锁屏取消时选择框匹配回执、文件发布、缓存清理、剪贴板格式、预览字节范围和本机 COM 子流。
- [缩略图测试](../../../../tests/recording-filmstrip.test.mjs)检查真实黑帧、透明画布、定位超时、原位重试、分段补抽及退出清理。浏览器中模拟前三格首次绘制未写入像素，检查每格实际像素和播放位置。另测确认界面的拖动、Esc、直接另存、取消另存与放弃。
- [原生测试](../../../../tests/recording/engine-test.mjs)驱动带[合成输入](../../../../tests/recording/engine-synthetic.cpp)的同一录制循环，用逐声道脉冲验证四角、环绕、5.0、5.1 和 7.1 输入的左右分配，再用可解码文件验证尺寸、时长、帧率、双路混合频谱、暂停恢复与漂移，检查取消、断管、拒绝覆盖和参数错误。输出目录由脚本打印。
- [浏览器测试](../../../../tests/recording-ui.test.mjs)使用[截图浏览器环境](../screen-capture/validation.md)，设置 `ASTERHAND_PLAYWRIGHT_MODULE` 和 `ASTERHAND_BROWSER_EXECUTABLE`。将 `ASTERHAND_RECORD_MP4` 指向至少两秒的本机合成样片，例如[对照实验](plan.md#复现与验收)生成的 `pattern.mp4`。运行 `node --test --test-concurrency=1 tests/recording-ui.test.mjs tests/capture-browser.test.mjs tests/capture-editor.test.mjs tests/capture-shared.test.mjs tests/automation-coverage.test.mjs`。缺少依赖时单独记录跳过项。

## 显式交互桌面测试

[窗口测试构建](../../../../tests/recording/ui-build.ps1)要求已经完成上面的引擎构建。以下命令在独立 PowerShell 会话中运行。第一项显示真实窗口，渲染的是合成桌面。第二项短暂采集真实主屏并同时打开默认播放与录音端点，只有统计输出，音视频仅在内存中封装。若只测画面，用 `--desktop` 替换 `--desktop-audio`。

```powershell
pwsh -NoProfile -File ./tests/recording/ui-build.ps1
$env:ASTERHAND_DESKTOP_TEST = '1'
$env:ASTERHAND_RECORD_PATTERN_SHA256 = (Get-FileHash -LiteralPath ./out/recording-engine/engine-synthetic.exe).Hash.ToLowerInvariant()
& ./out/recording-ui-native/record.test.exe '-test.run' '^TestRecordNativeUI$' '-test.v' '-test.timeout' '47s'
& ./out/recording-engine/engine-live.exe --desktop-audio
```

[原生窗口测试](../../../../internal/capture/record_desktop_windows_test.go)校验合成程序摘要，走普通用户截图宿主窗口、资源策略、真实管道、浮窗排除、重录、预览解码、拖动定位、保存及回收。测试不改剪贴板，不自动确认系统文件对话框。[短时实机采集](../../../../tests/recording/engine-live.cpp)在暂停前后均需拿到指定音源，MP4 60 FPS 和 GIF 15 FPS 各两秒，输出 120 帧与 30 帧。

## 产品验收

1. 用[本地构建流程](../../../../scripts/README.md)检查录屏程序、同版本清单、应用缓存和安装有效性。全新机器额外验证没有编译器、没有 FFmpeg 时可用。安装和升级独立验收。
2. 分别从全局截图、快捷输入、本机和配对会话打开。检查剪刀和摄像机、取消倒计时、原截图工具返回、草稿和焦点恢复。取景时选窗口、区域和整屏，覆盖混合 DPI、负坐标、边缘裁剪和拒绝跨屏。
3. 打开双路声音和鼠标高亮，操作其他程序，移动控制栏，暂停期间再播放声音和移动鼠标。检查成片没有遮挡、暂停期间的声音和动作。检查切换设备、设备拔出、显示器断开、锁屏和低磁盘空间处理。
4. 在预览内拖动和调速，切换主题和语言，测试重录、关闭确认、复制后退出再粘贴、保存取消、目标文件占用和重试。将预览向左拖至仅露出关闭按钮，点击关闭后检查三个选项都可用。拖动确认界面，按截图热键找回窗口，取消关闭后确认进度保留，保存并退出后再截图。检查 GIF 循环、尺寸、无声与时长上限。未经明确发送，预览和录屏文件不进入聊天。
5. 对持续录制、不同显卡和高负载游戏使用同一素材做开关录制对照，记录显示刷新率、音画漂移、帧时间和实际磁盘写入量。以真实用户操作复核声音听感和 HDR 色彩。

## 预览发送

按上述浏览器环境运行以下测试。原生窗口用例使用合成录制程序，检查选择器取消、结果未知、重录和保存。后端使用隔离的回环配对与测试运行时，不向真实助手发送测试内容。

```powershell
go test -count=1 ./internal/quickinput/... ./internal/recording ./internal/capture ./internal/inputhost ./internal/app -run '^TestRecord'
node --test tests/chat-record-send.test.mjs tests/recording-ui.test.mjs
node tests/chat-capture-browser.mjs
```

- [窗口协议](../../../../internal/quickinput/record_picker_test.go)和[成片文件](../../../../internal/recording/record_windows_test.go)验证仅当前窗口能确认、请求不可重放、文件不可替换及取消保留预览。
- [选择器](../../../../tests/chat-record-send.test.mjs)验证独立说明、斜杠开头的说明保留并禁止上传、原草稿、新建和已有目标、冷启动、回退与进度。[投递测试](../../../../internal/app/recording_delivery_test.go)核对本机和配对端收到的字节、失效配对、取消和丢失回执。
- 人工验收时，在聊天框先放入文字和附件，从全局取景和聊天取景分别录制。选择发送，取消后检查播放位置和另存功能。对本机角色、另一台 Windows 的配对角色分别发送 MP4 和 GIF，确认原消息草稿未变化、目标会话仅一条新消息，下载后与原件摘要相同。另测超出单文件上限仍可另存。
