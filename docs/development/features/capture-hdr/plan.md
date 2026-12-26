# Windows HDR 截图

## 目标与范围

在本机热键、快捷输入和本机或配对会话的剪刀入口保留 HDR 游戏的亮部层次。输出仍是可分享的 SDR 图片。沿用[人工取景边界](../../../automation/coverage.md#截图与图片编辑)（AUTO-CAP-01），不增加设置、CLI、MCP、聊天协议或原始 HDR 导出。已有图片不重新采集。

## 设计

- [INST-CAP-02、04、05](../../../installation/requirements.md) 由[原生取景层](../../../installation/screen-capture.md#hdr-取景)按屏匹配显示路径和参考白，使用系统 DXGI、D3D11 和着色器编译器，禁止在空闲期保留复制会话。
- 将高光检测与颜色映射分开。第一版只启用柔和高光。后续 BT.2390 可在同一浮点帧上利用亮度统计，替换映射曲线，保持采集与输出接口不变。
- [WEB-CAP-02](../../../web/requirements.md) 继续使用[同一底图取色和编辑](../../../web/screen-capture.md#框选和取色)，窗口预选、手动框选、贴图、复制、保存和两种聊天草稿共用结果。

取舍见[宿主内映射决策](../../../installation/adr/014-hdr-screen-capture.md)。[原生采集](../../../../internal/quickinput/hdr/capture_windows.go)负责单次桌面复制，[着色器](../../../../internal/quickinput/hdr/map.hlsl)计算峰值并编码像素，[桌面拼接](../../../../internal/capture/desktop_windows.go)处理负坐标、空洞及普通显示器。改动涉及的手写源文件和测试均低于 800 行。

## 验收与验证

[TEST-CAP-01](../../../testing/requirements.md) 对应[验收矩阵 V02–04、V07、V12、V15–18](../screen-capture/validation.md)。使用已知浮点纹理核对黑白、中间调、高光、饱和色、旋转、行跨度和另一帧不继承统计。混合显示器独立核对负坐标、屏间空洞与回退。实机检查 HDR 游戏与普通桌面、锁屏和热插拔，分别记录首轮与复用时延。软件渲染、真实显卡和真实多屏分别验证。

```powershell
go test ./internal/quickinput/... ./internal/capture ./internal/inputhost -run 'Capture|HDR' -count=1
node --test tests/capture-editor.test.mjs tests/capture-shared.test.mjs tests/capture-settings.test.mjs
```

[合成纹理测试](../../../../internal/quickinput/hdr/render_windows_test.go)使用 Windows WARP，覆盖 SDR 参考白切换和高光曲线。[混合屏测试](../../../../internal/capture/hdr_windows_test.go)使用内存位图。另有真实屏幕测试，仅在已获准采集的非提权 Windows 交互桌面、已开启 HDR 的显示器上运行。以下命令在子进程内启用测试，读取两轮画面，仅检查硬件路径和像素完整性，不保存桌面内容。

```powershell
pwsh -NoProfile -Command '$env:ASTERHAND_DESKTOP_TEST="1"; $env:ASTERHAND_HDR_TEST="1"; go test ./internal/capture -run TestCaptureNativeHDROutput -count=1 -v'
```
