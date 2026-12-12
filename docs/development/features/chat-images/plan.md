# 聊天图片与纹理

## 范围与交付

[助手需求](../../../assistant/requirements.md) AST-CHAT-IMG、[会话设计](../../../assistant/conversations.md)、[适配器决策](../../../assistant/adr/019-chat-image-contract.md)和[自动化覆盖](../../../automation/coverage.md)共同定义本机持续聊天。目标是从快捷输入粘贴截图、发送和比对贴图、预览双方历史图片。任务、远程聊天、协作者及其他 agent 接入不在本次范围。

1. 首先实现不可变附件、分块读写、图文或纯图发送、排队恢复、双向历史与预览。JPEG、PNG、WebP、BMP、GIF 首帧及 TGA。CLI 与 MCP 共用服务。默认视觉输入最长边 1600。普通消息沿用现有 Markdown。
2. 增加 DDS、通道和纹理信息、质量选择、另存及复制。
3. 增加 EXR/HDR、Cube 面、Mip、数组切片、像素分析与可选图片生成。生成能力独立于对话模型的视觉输入，默认不发起额外模型请求。

## 验收与维护

用 Windows 快捷输入验证截图粘贴、拖放、删除、仅图发送、文本模型拦截、四图顺序、失败保留、宿主重建及停止。用本地模型夹具检查模型请求、助手附件、重启历史及源文件变动。点击缩略图放大，滚轮、拖动、方向键和 Esc 正常，返回原滚动位置。CLI、MCP 按同一会话读写，覆盖拒绝、翻页和同一操作重复调用。真实视觉验收采用只在像素中出现的随机内容。发布与实际设备安装单独进行。

## 结构与验证

图片编解码、附件生命周期、适配器、桌面查看器分开维护。测试入口和规模评估随各阶段同步。

### 双向聊天

- [附件服务](../../../../internal/chatmedia/store.go)存储原件、按操作关联的媒体清单及可以删除的显示缓存。上传分块为 24 KiB，传输 Base64。未完成上传 20 分钟后可回收，草稿最多保存至节点退出或 24 小时无引用。已存档文件按内容摘要去重。历史按 ID 按需读取，缩略图最长边为 320。GIF 只处理首帧。TGA 支持 8 位灰度、24/32 位真彩、RLE、方向位和透明通道。关闭工作区工具不影响图片输入。
- [OpenClaw 适配器](../../../../internal/executor/conversation_images.go)接受有序像素读取回调。原生图片共用 4 MiB 预算，缩小至合适边长，透明贴图使用 PNG，强制上传为独立附件。锁定版 Gateway 二次缩放阈值设置为 2048。助手在最终回复使用工作区内实际图片生成托管内容。仅下载适配器已知会话的托管图片。未获得图片的历史仍保留消息及占位。
- Go 库 [x/image v0.38.0](https://go.googlesource.com/image/+/refs/tags/v0.38.0)（BSD-3-Clause）负责 BMP、WebP 和缩放。版本及校验和见 [go.mod](../../../../go.mod)、[go.sum](../../../../go.sum)，安装包自动归集依赖许可证。
- 验证运行 `go test ./internal/chatmedia ./internal/app ./internal/executor ./internal/conversation/... ./internal/quickinput/...` 和 `node --test tests/*.test.mjs`。真实 Gateway 使用[现有锁定运行时前置条件](../chat-media-tools/plan.md#验证与维护)，运行 `go test ./internal/executor -run TestNativeImageExchange -count=1`，本机模拟模型核对 PNG 字节及顺序、纯图片回复和重启。
- 新增职责独立成文件。前端生成词表不计入手写规模。原有聊天面板的发送与会话切换流程留在各自函数中以避免破坏同一操作的排队和恢复顺序。

### AST-CHAT-TEX 纹理查看

- [DDS 解码](../../../../internal/chatmedia/texture.go)使用 [dds-go v1.0.0](https://github.com/kaiser-chris/dds-go/tree/v1.0.0)（MIT，Go 模块校验和见 go.sum），支持 BC1 至 BC7 和库可解码的非压缩 DDS。通道选择不改变原件或提交内容。当前适配器将低、自动和高质量映射到最长边 1024、1600、2048，再按请求体大小压缩。
- [预览](../../../../internal/quickinput/assets/image-viewer.mjs)在用户手势内调用系统保存选择器和剪贴板。验收使用含透明区独立数据的纹理，检查通道、重建后质量选择、另存字节相同和复制后粘贴效果。`go test ./internal/chatmedia` 检查 BC1、BC3、BC5、BC7 及通道；`node --test tests/chat-images.test.mjs` 检查分块参数、用户选择文件后写入。
