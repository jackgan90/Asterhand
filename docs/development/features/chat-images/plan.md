# 聊天图片与纹理

已配对节点与本机共用草稿、确认和预览流程。跨节点传输、附件归属和恢复约定见[持续会话设计](../../../assistant/conversations.md)。

## 范围与交付

[助手需求](../../../assistant/requirements.md) AST-CHAT-IMG、AST-PEER-05、[会话设计](../../../assistant/conversations.md)、[适配器决策](../../../assistant/adr/019-chat-image-contract.md)和[自动化覆盖](../../../automation/coverage.md)共同定义聊天图片。目标是从快捷输入粘贴截图、发送和比对贴图、预览双方历史图片。[远程聊天](../agent-node-network/plan.md)复用同一套控件、队列、图片解码、归档和预览，跨节点只增加目标归属和传输处理。图片生成保留为本机操作。

1. 首先实现不可变附件、分块读写、图文或纯图发送、排队恢复、双向历史与预览。JPEG、PNG、WebP、BMP、GIF 首帧及 TGA。CLI 与 MCP 共用服务。默认视觉输入最长边 1600。普通消息沿用现有 Markdown。
2. 增加 DDS、通道和纹理信息、质量选择、另存及复制。
3. 增加 EXR/HDR、Cube 面、Mip、数组切片、像素分析与可选图片生成。生成能力独立于对话模型的视觉输入，默认不发起额外模型请求。

## 验收与维护

在同机配对环境验证 AST-PEER-05。第二张图片传输中断后重试，第一张命中接收端暂存，整条消息只排队一次。明确拒绝时清理已上传的部分。撤销权限后核对等待项及既有失败项释放暂存配额，保留归档和其他配对的图片。运行 `go test ./internal/app -run PeerImage` 和 `go test ./internal/conversation ./internal/chatmedia`。AST-CHAT-HDR 的并发用例使用尺寸声明和可取消的等待模拟大图争用，验证解码预算及取消后归还名额。

用 Windows 快捷输入验证截图粘贴、拖放、删除、仅图发送、文本模型拦截、四图顺序、失败保留、宿主重建及停止。连续粘贴同一张图时，检查已有缩略图节点、图源及位置不变，删除第一张后检查剩余图片编号及预览。验证新图前 200 毫秒没有加载提示，延迟缩略图响应时只显示圆形指示器，解码完成后原位显示图片。用本地模型夹具检查模型请求、助手附件、重启历史及源文件变动。点击缩略图放大，单图隐藏翻页按钮，多图在预览区左右两侧居中显示按钮。验证点击和方向键翻页、滚轮缩放、拖动平移及 Esc 关闭后返回原滚动位置。CLI、MCP 按同一会话读写，覆盖拒绝、翻页和同一操作重复调用。真实视觉验收采用只在像素中出现的随机内容。发布与实际设备安装单独进行。

回归用例覆盖仅图首轮的本地标题与回执丢失后对账、连续换图超过暂存数量上限、批量添加失败、排队期间删图、重复原件归档、缺图回复、迟到附件与展开正文共存。运行 `go test ./internal/chatmedia ./internal/conversation/...` 验证附件生命周期、带偏移的 GIF、16 位 PNG、DDS 低位取样和分块 EXR 四角像素。运行 `node --test tests/chat-images.test.mjs tests/chat-ui.test.mjs tests/live-editors.test.mjs` 验证历史投影、阅读位置及自动化草稿修订。

## 结构与验证

图片编解码、附件生命周期、适配器、桌面查看器分开维护。测试入口和规模评估随各阶段同步。

### 双向聊天

- [附件服务](../../../../internal/chatmedia/store.go)存储原件、按操作关联的媒体清单及可以删除的显示缓存。上传分块为 24 KiB，传输 Base64。未完成上传 20 分钟后可回收，桌面删图和批次失败时释放无引用附件，未归档文件合计最多 64 张和 1 GiB。仍由草稿、队列或派发请求引用的图片不参与超时回收。其余完成上传的临时引用在 24 小时未使用后可回收，节点重启清空暂存。已存档文件按内容摘要去重。历史按 ID 按需读取，缩略图最长边为 320。GIF 只处理首帧。TGA 支持 8 位灰度、24/32 位真彩、RLE、方向位和透明通道。关闭工作区工具不影响图片输入。
- [OpenClaw 适配器](../../../../internal/executor/conversation_images.go)接受有序像素读取回调。原生图片共用 4 MiB 预算，缩小至合适边长，透明贴图使用 PNG，强制上传为独立附件。锁定版 Gateway 二次缩放阈值设置为 2048。助手在最终回复使用工作区内实际图片生成托管内容。仅下载适配器已知会话的托管图片。未获得图片的历史仍保留消息及占位。
- Go 库 [x/image v0.38.0](https://go.googlesource.com/image/+/refs/tags/v0.38.0)（BSD-3-Clause）负责 BMP、WebP 和缩放。版本及校验和见 [go.mod](../../../../go.mod)、[go.sum](../../../../go.sum)，安装包自动归集依赖许可证。
- 验证运行 `go test ./internal/chatmedia ./internal/app ./internal/executor ./internal/conversation/... ./internal/quickinput/...` 和 `node --test tests/*.test.mjs`。真实 Gateway 使用[现有锁定运行时前置条件](../chat-media-tools/plan.md#验证与维护)，运行 `go test ./internal/executor -run TestNativeImageExchange -count=1`，本机模拟模型核对 PNG 字节及顺序、纯图片回复和重启。
- 新增职责独立成文件。前端生成词表不计入手写规模。原有聊天面板的发送与会话切换流程留在各自函数中以避免破坏同一操作的排队和恢复顺序。

### AST-CHAT-TEX 纹理查看

- [DDS 解码](../../../../internal/mediadecoder/dds.go)运行在独立的短生命周期媒体解码子进程 [AsterhandMediaDecoder.exe](../../../../cmd/asterhand-media-decoder/main.go)（内核 [internal/mediadecoder](../../../../internal/mediadecoder/ops.go)，使用 [dds-go v1.0.0](https://github.com/kaiser-chris/dds-go/tree/v1.0.0)，MIT，Go 模块校验和见 go.sum），支持 BC1 至 BC7 和库可解码的非压缩 DDS，使节点主程序与 `internal/chatmedia` 保持对专业纹理库零生产依赖。通道选择不改变原件或提交内容。当前适配器将低、自动和高质量映射到最长边 1024、1600、2048，再按请求体大小压缩。
- [预览](../../../../internal/quickinput/assets/image-viewer.mjs)在用户手势内调用系统保存选择器和剪贴板。验收使用含透明区独立数据的纹理，检查通道、重建后质量选择、另存字节相同和复制后粘贴效果。放大后连续切换通道，检查加载时只在图片区域显示圆形指示器，底部按钮位置和亮度保持不变，切换后保持原缩放及平移。`go test ./internal/mediadecoder ./internal/chatmedia` 检查 BC1、BC3、BC5、BC7 及通道；`node --test tests/chat-images.test.mjs` 检查分块参数、用户选择文件后写入。

### AST-CHAT-HDR 浮点贴图和可选生图

- [浮点解码](../../../../internal/mediadecoder/hdr.go)同样隔离在 `AsterhandMediaDecoder.exe`（Windows 下受 1 GiB 进程内存上限 Job Object、60 秒超时及 `bundleverify` 读锁保护；父进程经零第三方依赖的 [texture_header.go](../../../../internal/chatmedia/texture_header.go) 维持并发与大浮点槽调度），支持单部件平面 EXR 的常规 R/G/B 或 Y 通道，可带 A。扫描线或分块读最高分辨率，最多十六通道，按像素和通道总量限制内存。深度样本、多部件、任意命名图层和带子采样的颜色通道不在支持范围。Radiance HDR 支持以 Y 为首轴的 RGBE 原始、传统及分通道游程编码。DDS 可选 Mip、数组元素、Cube 的现有面和深度切片，取样采用所选表面的源像素。8 位数据显示为 0–255，浮点显示线性值，曝光范围为上下 16 档。原始文件的浮点精度和其他表面通过另存原件保留。
- 直接依赖 [go-openexr v1.4.38](https://github.com/mrjoshuak/go-openexr/tree/v1.4.38)，传递依赖 [go-jpeg2000 v1.5.6](https://github.com/mrjoshuak/go-jpeg2000/tree/v1.5.6)（均 Apache-2.0）和 [compress v1.18.2](https://github.com/klauspost/compress/tree/v1.18.2)（BSD-3-Clause），均由 `internal/archcheck` 严格限定仅由 `internal/mediadecoder` 与 `cmd/asterhand-media-decoder` 引用。使用 Go 模块校验和锁定版本，同安装包归集许可证。
- 节点启动时读取 `ASTERHAND_IMAGE_GENERATOR`。默认关闭。使用 `sd-webui` 时需用户事先在本机启动带 `--api` 的 [Stable Diffusion WebUI](https://github.com/AUTOMATIC1111/stable-diffusion-webui/wiki/API)。[适配器](../../../../internal/executor/sd_webui.go)固定向 `http://127.0.0.1:7860/sdapi/v1/txt2img` 发送提示词，使用该服务已加载的模型，20 步、单图，不转发历史或附件，不使用代理或重定向。最多等待 80 秒，接受不超过 24 MiB 的 JSON 和最长边 4096 的单张 PNG 或 JPEG。结果重新编码为 PNG 暂存。移除该环境变量并重启节点即可关闭。节点不下载模型、不启动第三方服务。助手返回既有图片无需开启此选项。
- 验证运行 `go test ./...`、`go vet ./...`、`node --test tests/*.test.mjs`。EXR、RGBE 和 DDS 用已知像素的样例核对视图与取样。生图使用临时 HTTP 服务验证返回格式和拒绝重定向，自动化调用检查授权、默认关闭和操作去重。交互式 Windows 环境下设置 `ASTERHAND_CHAT_GATE=1` 并运行 `go test ./internal/inputhost -run TestNativeChatImageWorkflow -count=1`，验证 WebView2 粘贴事件、多块传输、查看、添加视图、仅图发送及拒绝保留。Gateway 验证使用四张不同图片检查模型请求顺序、助手输出和重启。实际系统剪贴板、另存文件选择、真实视觉和可选生图模型由本机验收覆盖。

### 规模和职责

生成的语言目录由脚本更新。查看器和输入附件模块的外层函数超过 100 行，以闭包维护单个窗口的 DOM、当前视图、草稿和取消状态，内部事件与传输函数分开验证。RGBE 解码的两种游程格式共用行缓冲区和方向处理，连续读写依赖上个像素，保留在同一个解码函数。原生窗口测试共用一次完整的宿主通信初始化，图片操作另设独立用例，常规聊天用例继续检查窗口激活和文字编辑。
