# ADR 015　截图宿主控制独立的本地录制进程

状态为 accepted。适用于 [INST-REC-02](../requirements.md)、[WEB-REC-01](../../web/requirements.md) 和 [AUTO-REC-01](../../automation/requirements.md)。沿用[交互宿主隔离](012-interactive-screen-capture.md)和[编辑器复用](013-capture-editor-reuse.md)。

## 背景

录屏和截图可以共用一次取景。持续帧处理涉及图形设备、音频时钟和硬件编码器，不能在窗口消息循环内进行。用户需要在操作其他应用时继续录制，暂停时停止采集，并能在没有聊天和模型的情况下保存视频。

## 决定

- 由普通用户权限的截图宿主接收单次选区和采集授权，复用现有窗口显示控制栏与预览。控制栏设置捕获排除并读回核对，无法排除时返回选区。录制状态通过已有管道通知节点，不传屏幕、音频或文件位置。
- 在桌面宿主的进程作业内按需启动同版本的 `AsterhandRecorder.exe`。按版本、源码摘要和程序摘要验证，持有文件守卫直到启动。只允许宿主生成暂存路径。控制使用继承管道，录制进程不创建网络监听，不具备聊天和工具入口。
- 使用 WGC 采集光标可控的指定显示器。视频留在原生侧，D3D11 完成裁剪和色彩转换，Media Foundation 输出 H.264/AAC MP4，独立 GIF 编码器流式输出动画。两种格式都不要求安装 FFmpeg。DXGI 仅用于对照实验，独立指针合成和跨显卡回退仍有额外复杂度。
- 录制时只写节点专用暂存区。播放请求限本轮文档、当前随机 URL 和单段字节范围，文件流使用 Windows 的 [IWICStream 子流](https://learn.microsoft.com/en-us/windows/win32/api/wincodec/nf-wincodec-iwicstream-initializefromistreamregion)。另存先在目标目录写临时文件，完成后替换目标。复制使用独立的文件副本，避免关闭预览后剪贴板失效。

## 影响

保留 Go 程序关闭 CGO 的构建方式，Windows 构建机增加 MSVC x64 和带 C++/WinRT 的 Windows SDK。每次录制创建独立进程，有启动成本，避免将音视频依赖引入常驻节点。锁屏或退出可能丢弃未确认的片段。临时数据清理与显式复制保留策略见[本地录屏设计](../screen-recording.md)。
