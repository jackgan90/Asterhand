# Wave 6 专业纹理解码进程隔离、共享包校验与录制引擎宏边界重构计划

## 1. 背景与范围

延续 [Wave 1 架构塑形](../architecture-refactoring-wave1/plan.md) 至 [Wave 5B 工具链化重构](../architecture-refactoring-wave5b/plan.md) 的演进路线，本轮重构作为架构塑形收官阶段（Wave 6），并行推进两条互不干扰的轨道并收紧全仓生产依赖守卫：

- **Track 6A（专业纹理/HDR 解码子进程隔离 + 共享助手包校验基础包）**：
  - 抽离平台级助手完整性校验基础包 [internal/platform/bundleverify](../../../../internal/platform/bundleverify/bundle.go)（含跨平台读锁守卫 [guard_windows.go](../../../../internal/platform/bundleverify/guard_windows.go) / [guard_other.go](../../../../internal/platform/bundleverify/guard_other.go)），统一负责 `AsterhandInputHost.exe` + `input-host.json`、`AsterhandRecorder.exe` + `recorder.json` 及新增 `AsterhandMediaDecoder.exe` + `media-decoder.json` 的 schema-1 清单验证、同目录真实路径身份比对、SHA-256 完整性核验与 Windows 进程创建前防替换读锁；[internal/quickinput/hostbundle](../../../../internal/quickinput/hostbundle/bundle.go) 瘦身为向后兼容薄门面，[internal/environment/bundle.go](../../../../internal/environment/bundle.go)、[internal/recording/process_windows.go](../../../../internal/recording/process_windows.go) 与 [internal/chatmedia/decoder_process.go](../../../../internal/chatmedia/decoder_process.go) 直接复用 `bundleverify`，解除非 UI 包对 `quickinput` 子树的耦合；
  - 新增零内部依赖专业纹理解码内核 [internal/mediadecoder](../../../../internal/mediadecoder/ops.go)（完整承接原 `internal/chatmedia` 内的 DDS、OpenEXR、Radiance RGBE 与 TGA 解码及色调映射/缩放/通道隔离/像素取样逻辑：[dds.go](../../../../internal/mediadecoder/dds.go)、[hdr.go](../../../../internal/mediadecoder/hdr.go)、[tga.go](../../../../internal/mediadecoder/tga.go)、[render.go](../../../../internal/mediadecoder/render.go)、[protocol.go](../../../../internal/mediadecoder/protocol.go)）与独立短生命周期子进程入口 [cmd/asterhand-media-decoder](../../../../cmd/asterhand-media-decoder/main.go)（构建产物 `AsterhandMediaDecoder.exe` + `media-decoder.json`）；
  - 父进程 [internal/chatmedia](../../../../internal/chatmedia/store.go) 移除对 `github.com/kaiser-chris/dds-go`、`github.com/mrjoshuak/go-openexr`、`github.com/mrjoshuak/go-jpeg2000` 及 `internal/mediadecoder` 的全部生产编译依赖，保留纯标准库/常规图片（PNG/JPEG/GIF/WebP/BMP）进程内解码，将 DDS/EXR/HDR/TGA 的 `inspect`、`preview`、`pixel`、`model_input` 四项语义操作委托至受 `bundleverify` 读锁与 Windows Job Object（1 GiB 进程内存上限 + 退出清理）约束的独立解码子进程；正式构建（非 `"development"` 且非 `go test`）严格忽略 `ASTERHAND_MEDIA_DECODER_BINARY` 环境变量旁路；未归档草稿进入解码前在 `cache/decode-<id>.part` 创建同卷临时硬链（不可硬链时回退有界拷贝、并发归档消失时切向不可变 `objects/<hash>`）并校验摘要，消除等待 `largeFloat` 期间被 `Store.Pin` 删除草稿文件的竞争；并新增纯标准库零依赖头扫描 [internal/chatmedia/texture_header.go](../../../../internal/chatmedia/texture_header.go)（对超出 64 KiB / 256 属性 / 128 行的合法长头 EXR/RGBE 保守占位 `largeFloat`）以在父进程精准保留既有 `Store.jobs(2)` 与 `Store.largeFloat(1)` 并发调度语义；
  - 扩展 [internal/platform/userprocess/spawn_windows.go](../../../../internal/platform/userprocess/spawn_windows.go) 提供 `NewMemoryBoundedJob`（同时支持 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` 与 `JOB_OBJECT_LIMIT_PROCESS_MEMORY`），新增双语错误词条 `err.chatimage.decoder_bundle_invalid`，新增纯 Go 零 MSVC 独立构建脚本 [scripts/build-media-decoder.ps1](../../../../scripts/build-media-decoder.ps1)（同时服务 `-Headless` 与桌面 `dev-nodes.ps1` 及独立 `build-input-host.ps1`），同步更新应用/宿主/开发节点构建与回归脚本（[scripts/build-application.ps1](../../../../scripts/build-application.ps1)、[scripts/build-input-host.ps1](../../../../scripts/build-input-host.ps1)、[scripts/dev-nodes.ps1](../../../../scripts/dev-nodes.ps1)、[scripts/test-dev-nodes.ps1](../../../../scripts/test-dev-nodes.ps1)）、[install.ps1](../../../../install.ps1)、[scripts/test-fast-local-install.ps1](../../../../scripts/test-fast-local-install.ps1)、[scripts/test-release-download.ps1](../../../../scripts/test-release-download.ps1)、[.github/workflows/ci.yml](../../../../.github/workflows/ci.yml) 与 [internal/environment/bundle.go](../../../../internal/environment/bundle.go) 的 `bundle-check`。
- **Track 6B（C++ 录制引擎生产代码与测试/探针宏边界隔离）**：
  - 在 [native/recording/common.h](../../../../native/recording/common.h)、[native/recording/convert.h](../../../../native/recording/convert.h) 与 [native/recording/source.h](../../../../native/recording/source.h) 中通过 `#ifdef ASTERHAND_RECORDING_TEST` 与 `#ifdef ASTERHAND_CAPTURE_PROBE` 精确隔离测试期合成着色器分支、DXGI `DuplicateOutput1` 对照采集路径、`Source::sample` 像素取样辅助、`dwmapi.h`/`psapi.h` 测试头文件、`error()` 调试打印及刷新率探针字段 `hz`，并添加 `static_assert(sizeof(Constants) == 48 && sizeof(Constants) % 16 == 0)` 锁定 HLSL `cbuffer Params` 16 字节对齐布局；
  - 更新 [tests/recording/engine-build.ps1](../../../../tests/recording/engine-build.ps1)、[tests/recording/build.ps1](../../../../tests/recording/build.ps1)、[tests/recording/common.h](../../../../tests/recording/common.h)、[tests/recording/engine-synthetic.cpp](../../../../tests/recording/engine-synthetic.cpp) 与 [tests/recording/engine-live.cpp](../../../../tests/recording/engine-live.cpp)，清空外部 `CL`/`_CL_`/`LINK`/`_LINK_` 编译环境干扰，确保生产目标 `AsterhandRecorder.exe` 以零测试宏编译，测试与探针目标显式传入 `/DASTERHAND_RECORDING_TEST`（以及 `probe` 附加 `/DASTERHAND_CAPTURE_PROBE`）；
  - 严格保持 [native/recording/audio.h](../../../../native/recording/audio.h) 与 Go 截图 HDR 代码零改动。
- **架构边界守卫与 i18n 守卫收紧**：
  - 在 [internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go) 中锁定 `internal/platform/bundleverify`、`internal/mediadecoder` 与 `cmd/asterhand-media-decoder` 的直接与传递内部依赖，将解码内核及入口纳入 `non-ui-packages-no-ui-or-web-stack`，并新增 `no-professional-texture-decoders-outside-media-decoder` 禁止规则永久阻止 `cmd/asterhand`、`internal/chatmedia` 及所有其他命令行/桌面入口直接或传递依赖 `dds-go`、`go-openexr`、`go-jpeg2000` 或 `internal/mediadecoder`；
  - 在 [internal/i18n/guard-rules.json](../../../../internal/i18n/guard-rules.json) 的 `go_checked_dirs` 登记 `internal/platform/bundleverify`、`internal/mediadecoder` 与 `cmd/asterhand-media-decoder`。

涉及领域与权威文档：
- **全局架构（`docs/overview`）**：[全局设计](../../../overview/design.md)
- **助手与聊天图片（`docs/assistant`）**：[助手需求](../../../assistant/requirements.md)、[持续会话设计](../../../assistant/conversations.md)、[聊天图片与纹理计划](../chat-images/plan.md)
- **安装与本地录屏（`docs/installation`）**：[安装与环境需求](../../../installation/requirements.md)、[安装与环境设计](../../../installation/design.md)、[Windows 本地录屏设计](../../../installation/screen-recording.md)、[构建脚本指南](../../../../scripts/README.md)
- **开发治理（`docs/development`）**：[开发治理需求](../../requirements.md)、[开发治理设计](../../design.md)、[路线图](../../roadmap.md)、[文档导航](../../../README.md)、[代码风格](../../code-style.md)、[800 行职责评估决策](../../adr/003-file-size-review.md)

## 2. 需求与契约边界

- 关联既有需求 ID（本轮重构保持全部产品语义、接口协议与用户体验 100% 等价）：
  - [助手需求](../../../assistant/requirements.md)：`AST-CHAT-IMG`（双向聊天图片与暂存/归档边界）、`AST-CHAT-TEX`（DDS 纹理与通道查看）、`AST-CHAT-HDR`（EXR/Radiance HDR/浮点 DDS 视图、曝光、子资源与像素取样）、`AST-PEER-05`（配对节点图文传输与归属）；
  - [安装与环境需求](../../../installation/requirements.md)：`INST-REC-01` / `INST-REC-02`（独立原生录制进程构建与生产运行边界）、`INST-25` / `INST-27` / `INST-30`（同版本助手校验、快速本地安装应用清单与源码指纹校验）；
  - [开发治理需求](../../requirements.md)：`DEV-02`（代码/测试/文档同一交付单元）、`DEV-04`（800 行提醒与 1000/100 行软约束）、`DEV-10`（全仓长期文档零死链、零未入库目标）、`DEV-11`（可复现命令与诚实验证边界）、`DEV-12`（Go 包纳入 i18n 静态守卫）。
- 硬约束与不变量：
  - `cmd/asterhand`、`internal/chatmedia`、`cmd/asterhand-cli`、`cmd/asterhand-mcp`、`cmd/asterhand-launcher`、`cmd/asterhand-input-host` 与 `cmd/asterhand-dev` 的生产依赖图对 `github.com/kaiser-chris/dds-go`、`github.com/mrjoshuak/go-openexr`、`github.com/mrjoshuak/go-jpeg2000` 及 `internal/mediadecoder` 必须**零匹配**；
  - `AsterhandMediaDecoder.exe` 与 `media-decoder.json` 保持 `CGO_ENABLED=0`，随应用构建与开发宿主构建产出、经 `bundle-check` 与 `install.ps1` 校验；
  - `native/recording/main.cpp` 在零测试宏下独立编译通过；`native/recording/audio.h` 与 Go HDR 截图链路零修改。

## 3. 设计要点与核心决策

### 3.1 共享助手包校验（`internal/platform/bundleverify`）
- 将原仅服务于桌面输入与录屏的 `hostbundle` 验证逻辑沉淀至平台层 [internal/platform/bundleverify](../../../../internal/platform/bundleverify/bundle.go)，提供通用 `VerifyHelper(directory, version, source, record, executable, keys)` 及三个具名入口 `VerifyInputHost`、`VerifyRecorder`、`VerifyMediaDecoder`。
- 校验规则：解析目录与目标可执行文件的真实路径并经 `os.SameFile` 核对同目录归属，读取不超过 4 KiB 的严格 schema-1 JSON 清单（`DisallowUnknownFields`，比对 `version`、`source_sha256` 及 32 字节合法 SHA-256），随后在 Windows 以只读共享（拒绝写/删除/重命名）打开目标可执行文件流式校验摘要，并将文件句柄作为读锁返回给调用方直至 `CreateProcess` 完成，消除校验与启动之间的 TOCTOU 替换窗口。
- `internal/platform/bundleverify` 仅依赖 `internal/i18n`（及 Windows `golang.org/x/sys/windows`），不触碰任何 UI/Web 或业务域包；[internal/quickinput/hostbundle/bundle.go](../../../../internal/quickinput/hostbundle/bundle.go) 保留薄门面确保已有调用方兼容。

### 3.2 独立媒体解码子进程（`cmd/asterhand-media-decoder` + `internal/mediadecoder`）与四项语义 IPC
- 解码子进程采用短生命周期单请求模型：父进程通过匿名管道向 `stdin` 写入单条不超过 64 KiB 的严格 JSON 请求（`DisallowUnknownFields`），子进程从已校验的本地文件流式读取不超过 80 MiB 的原件，在独立进程内存中完成解码与渲染后，将 PNG 直接落盘至父进程指定的私有临时输出路径或将采样 RGBA 写回不超过 64 KiB 的 `stdout` JSON 响应，进程退出即由 OS 完整回收全部解码堆内存，避免大尺寸浮点贴图（如 2048×2048 RGBA32F EXR）触发主节点 Go 堆峰值与长期驻留。
- 四项语义 IPC 操作（[internal/mediadecoder/protocol.go](../../../../internal/mediadecoder/protocol.go)、[internal/mediadecoder/ops.go](../../../../internal/mediadecoder/ops.go)）：
  - `inspect`：核验合法格式与尺寸（≤ 8192 边长、≤ 25 MP），返回 `format`、`width`、`height`、`hdr`、`texture`、`mips`、`layers`、`faces`、`depth`、`size`；
  - `preview`：按 `variant`（`preview` / `thumbnail`）、`exposure`（-16..16）、`channel`（`rgba`/`rgb`/`r`/`g`/`b`/`a`）与 DDS 子资源参数（`mip`/`layer`/`face`/`slice`）渲染并写出 PNG；
  - `pixel`：对目标表面坐标 `(x, y)` 返回原始线性/8 位 RGBA 采样值与 `sample_format`；
  - `model_input`：以默认零曝光渲染模型视觉输入用标准 PNG。
- 子进程顶层 `recover()` 将第三方解码库可能触发的意外 panic 收口为 `invalid_image` JSON 错误并非零退出，防止恶意或畸形纹理拖垮节点主进程。

### 3.3 父进程并发预算、草稿硬链稳定与零依赖头部扫描（`texture_header.go`）
- 父进程 `Store` 继续持有 `jobs`（容量 2）与 `largeFloat`（容量 1，对应预计 RGBA32F 缓冲区 `w * h * 16 >= 128 MiB`）两级信号量，并经 [internal/chatmedia/decoder_process.go](../../../../internal/chatmedia/decoder_process.go) 的 `readFileDigestAndHeader` 以 32 KiB 固定缓冲流式计算原件 SHA-256 与前 64 KiB 文件头，父进程不再将大体积原件整块读入 Go 堆。
- `resolveVerifiedSource` 对可变未归档草稿路径（非 `objects/<hash>`）在调用解码器前先于 `cache/decode-<id>.part` 创建同卷临时硬链（若 `os.Link` 因并发 `Store.Pin` 触发 `os.IsNotExist` 则无缝切换至不可变 `objects/<hash>`，不支持硬链时回退有界拷贝），再对稳定化后的临时文件执行 SHA-256 与头部校验，解码结束经 `defer cleanup()` 清理，彻底消除等待 `largeFloat` 期间草稿被 `Store.Pin` 删除导致的竞争失败。
- [internal/chatmedia/texture_header.go](../../../../internal/chatmedia/texture_header.go) 仅依赖 Go 标准库解析 DDS（含 legacy FourCC 111–116、DX10 扩展头及浮点 DXGI 格式列表、宽通道掩码与 Mip 折半尺寸）、Radiance RGBE（`FORMAT=32-bit_rle_rgbe` + 分辨率行）与单部件平面 OpenEXR（`dataWindow` `box2i` 属性，拒绝深度/多部件标志位）头部信息；当合法 EXR 或 RGBE 元数据超出 64 KiB / 256 属性 / 128 行扫描上限而无法确认尺寸时，经 `floatDecodePlan` 返回 `conservativeLarge = true` 保守占用 `largeFloat(1)`，避免超大元数据头绕过并发限流，同时对 64 KiB 内解析出的小尺寸 HDR 保持不占用 `largeFloat`。

### 3.4 子进程安全资源限制与性能/堆隔离实测对比
- Windows 侧 [internal/chatmedia/decoder_process_windows.go](../../../../internal/chatmedia/decoder_process_windows.go) 经 `userprocess.NewMemoryBoundedJob("", 1<<30, 0)` 为每次调用创建独立 Job Object（1 GiB `JOB_OBJECT_LIMIT_PROCESS_MEMORY` + `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`，单测通过 `QueryInformationJobObject` 验证真实内核限额），以最小白名单环境（`SystemRoot`/`WINDIR`/`TEMP`/`TMP` + `GOMEMLIMIT=768MiB` + `GOGC=50`）启动受 `bundleverify` 读锁保护的 `AsterhandMediaDecoder.exe`，设置 60 秒上下文超时上限并在取消或超时时调用 `TerminateAndWaitJob` 彻底清理进程树；非 Windows 侧由 [decoder_process_other.go](../../../../internal/chatmedia/decoder_process_other.go) 提供对应超时上下文与有界 I/O 封装。
- 环境变量覆盖 `ASTERHAND_MEDIA_DECODER_BINARY` 由 `allowEnvDecoderOverride(buildinfo.SourceDigest, testing.Testing())` 严格门控：仅在 `"development"` 源摘要或 `go test` 测试进程内允许生效，任何带真实 SHA-256 源摘要的发布/候选构建完全忽略该环境变量，强制经 `bundleverify.VerifyMediaDecoder` 校验同目录 `AsterhandMediaDecoder.exe`。
- 测试套件提供 [internal/chatmedia/chatmediatest/decoder.go](../../../../internal/chatmedia/chatmediatest/decoder.go) 在 `TestMain` 中编译一次临时解码器二进制并注入 `ASTERHAND_MEDIA_DECODER_BINARY`，保持全仓单测零外部环境前置；无头开发节点（`scripts/dev-nodes.ps1 -Headless`）通过纯 Go [scripts/build-media-decoder.ps1](../../../../scripts/build-media-decoder.ps1)（零 MSVC）产出同目录解码器并在 [scripts/test-dev-nodes.ps1](../../../../scripts/test-dev-nodes.ps1) 完成真实 HDR 上传与像素取样端到端回归。
- 在 Windows x64（`go test -run=^$ -bench=^BenchmarkMediaDecoder -benchtime=3x ./internal/chatmedia`）下的隔离进程 vs 进程内直调实测对比如下：

| 基准场景 | Subprocess（隔离进程） | Direct（进程内直调） | 隔离开销 / 收益说明 |
|---|---:|---:|---|
| `FirstPreviewDDS`（512×512 BC7 DDS） | 31.41 ms/op | 6.82 ms/op | +24.59 ms（短命进程启动与管道开销） |
| `FirstPreviewEXR`（512×512 RGBA32F EXR） | 55.53 ms/op | 29.48 ms/op | +26.05 ms |
| `ExposureChangeEXR`（512×512 EXR EV+2） | 53.91 ms/op | 28.65 ms/op | +25.26 ms |
| `MipSwitchDDS`（512×512 DDS Mip 1） | 28.82 ms/op | 3.19 ms/op | +25.63 ms |
| `PixelPickEXR`（512×512 EXR 像素取样） | 26.32 ms/op | 4.99 ms/op | +21.33 ms |
| `ParentHeapIsolation`（2048×2048 EXR） | **413.60 ms/op · 0.28 MB/op** | **385.40 ms/op · 88.52 MB/op** | **父进程堆分配降低 99.7%（-88.24 MB/op）**，端到端耗时仅 +28.20 ms（+7.3%） |

> 交互式纹理解码均由用户显式查看/切换触发并带缓存命中，`21–28 ms` 子进程隔离成本在单次交互中无感知，换取主节点永久免受 80+ MiB 浮点堆峰值与第三方解码库崩溃风险。

### 3.5 C++ 录制引擎生产/测试宏分离（Track 6B）
- **生产零测试代码**：`scripts/build-recorder.ps1` 与 `tests/recording/engine-build.ps1` 编译 `native/recording/main.cpp` 时不定义 `ASTERHAND_RECORDING_TEST` 或 `ASTERHAND_CAPTURE_PROBE`；生产产物仅包含 WGC 采集与正式着色器转换路径，剔除合成图案分支、DXGI 对比路径、`Source::sample` 回读、`dwmapi.h`/`psapi.h` 及 `Device::hz` 探测，并通过 `static_assert(sizeof(Constants) == 48 && sizeof(Constants) % 16 == 0)` 在编译期锁定常量缓冲区布局。
- **测试显式宏声明与防误编译守卫**：`tests/recording/engine-synthetic.cpp` 与 `tests/recording/engine-live.cpp` 顶部增加 `#ifndef ASTERHAND_RECORDING_TEST` 编译错误守卫；`tests/recording/engine-build.ps1` 按目标显式传参（`AsterhandRecorder` 空宏、`engine-synthetic`/`engine-live` 传 `/DASTERHAND_RECORDING_TEST`、`probe` 传 `/DASTERHAND_RECORDING_TEST` + `/DASTERHAND_CAPTURE_PROBE`），且在调用 `cl.exe` 前清空 `CL`/`_CL_`/`LINK`/`_LINK_` 防止宿主环境变量污染编译宏。
- **明确不改动边界**：[native/recording/audio.h](../../../../native/recording/audio.h) 的 WASAPI 混音/重采样实现及 Go 截图 HDR 逻辑保持零变更。

### 3.6 `internal/archcheck` 与 `internal/i18n` 永久守卫
- [internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go)：
  - `allowedInternalImports` 与 `allowedInternalDeps` 同步锁定：
    - `internal/platform/bundleverify` → 仅 `{"internal/i18n"}`；
    - `internal/mediadecoder` → `nil`（纯叶子，零内部依赖）；
    - `cmd/asterhand-media-decoder` → 仅 `{"internal/mediadecoder"}`；
  - `non-ui-packages-no-ui-or-web-stack` 新增 `internal/mediadecoder` 与 `cmd/asterhand-media-decoder`；
  - 新增 `no-professional-texture-decoders-outside-media-decoder` 禁止规则，阻止 `cmd/asterhand`、`internal/chatmedia`、`cmd/asterhand-cli`、`cmd/asterhand-mcp`、`cmd/asterhand-launcher`、`cmd/asterhand-input-host`、`cmd/asterhand-dev` 直接或传递依赖 `github.com/kaiser-chris/dds-go`、`github.com/mrjoshuak/go-openexr`、`github.com/mrjoshuak/go-jpeg2000` 与 `internal/mediadecoder`。
- [internal/i18n/guard-rules.json](../../../../internal/i18n/guard-rules.json)：将 `internal/platform/bundleverify`、`internal/mediadecoder` 与 `cmd/asterhand-media-decoder` 纳入 `go_checked_dirs`。

## 4. 文件与函数规模评估

按[代码风格规范](../../code-style.md)与[800 行职责评估决策](../../adr/003-file-size-review.md)对 Wave 6 全量新增与修改的非文档文件执行物理行数与 Go AST 函数规模审计：

| 分类 | 代表文件 | 物理行数 | 评估结果 |
|---|---|---:|---|
| 生产 Go 核心文件（Top 5） | [internal/chatmedia/store.go](../../../../internal/chatmedia/store.go) | 770 | `< 800` 行，合规 |
| 生产 Go 核心文件 | [internal/chatmedia/decoder_process.go](../../../../internal/chatmedia/decoder_process.go) | 308 | `< 800` 行，合规 |
| 生产 Go 核心文件 | [internal/recording/process_windows.go](../../../../internal/recording/process_windows.go) | 274 | `< 800` 行，合规 |
| 生产 Go 核心文件 | [internal/chatmedia/texture_header.go](../../../../internal/chatmedia/texture_header.go) | 265 | `< 800` 行，合规 |
| 生产 Go 核心文件 | [internal/mediadecoder/hdr.go](../../../../internal/mediadecoder/hdr.go) / [ops.go](../../../../internal/mediadecoder/ops.go) / [decoder_process_windows.go](../../../../internal/chatmedia/decoder_process_windows.go) / [bundleverify/bundle.go](../../../../internal/platform/bundleverify/bundle.go) / [cmd/asterhand-media-decoder/main.go](../../../../cmd/asterhand-media-decoder/main.go) | 256 / 231 / 174 / 161 / 46 | 均 `< 800` 行，合规 |
| 测试与架构守卫 Go 文件（Top 3） | [internal/archcheck/boundaries_test.go](../../../../internal/archcheck/boundaries_test.go) / [internal/chatmedia/decoder_process_test.go](../../../../internal/chatmedia/decoder_process_test.go) / [internal/devnodes/launcher_windows_test.go](../../../../internal/devnodes/launcher_windows_test.go) | 706 / 366 / 285 | 均 `< 800` 行，合规 |
| C++ 录制头文件与测试 | [native/recording/source.h](../../../../native/recording/source.h) / [convert.h](../../../../native/recording/convert.h) / [common.h](../../../../native/recording/common.h) / [tests/recording/engine-synthetic.cpp](../../../../tests/recording/engine-synthetic.cpp) | 196 / 176 / 163 / 126 | 均 `< 800` 行，合规 |
| PowerShell 脚本 | [scripts/test-fast-local-install.ps1](../../../../scripts/test-fast-local-install.ps1) / [scripts/dev-nodes.ps1](../../../../scripts/dev-nodes.ps1) / [scripts/test-dev-nodes.ps1](../../../../scripts/test-dev-nodes.ps1) / [scripts/build-application.ps1](../../../../scripts/build-application.ps1) / [scripts/build-input-host.ps1](../../../../scripts/build-input-host.ps1) / [scripts/build-media-decoder.ps1](../../../../scripts/build-media-decoder.ps1) | 533 / 451 / 276 / 93 / 33 / 26 | 均 `< 800` 行，合规 |
| 单文件远程引导例外（既有） | [install.ps1](../../../../install.ps1) | 999 | 沿用既有单文件远程引导契约，净增 0 行，保持 `<= 1000` 行 |
| 生成词表与语言源（排除统计） | `web/i18n-catalog.mjs`、`internal/quickinput/assets/i18n-catalog.mjs`、`internal/i18n/locales/*.json` | 2178 / 2146 / 1579 | 生成产物与词表数据，按规范排除手写规模阈值 |

- **Go AST 函数长度审计**：Wave 6 涉及的全部 44 个新增/修改 Go 文件中，**0 个函数超过 100 行**（生产函数与测试函数均 `<= 100` 行；最长生产函数为 [internal/recording/process_windows.go](../../../../internal/recording/process_windows.go) 中的 `ControlRecorder` 95 行，最长测试函数为 [internal/mediadecoder/decoder_test.go](../../../../internal/mediadecoder/decoder_test.go) 中的 `TestDDSFormatsSubresourcesAndHighPrecisionSampling` 99 行）。

## 5. 验收条件与可复现验证命令

验收条件：
1. 生产零依赖证明：`go list -deps ./cmd/asterhand ./internal/chatmedia` 不含任何 `dds-go`、`go-openexr`、`go-jpeg2000` 或 `internal/mediadecoder` 包。
2. 全仓 Go 静态检查、全量单测（含 `internal/archcheck`、`internal/mediadecoder`、`cmd/asterhand-media-decoder`、`internal/platform/bundleverify`、`internal/chatmedia`）与 Linux `amd64` 交叉编译全部通过。
3. 生产原生录制程序独立构建（`scripts/build-recorder.ps1`）与测试引擎合成回归（`tests/recording/engine-build.ps1` + `node tests/recording/engine-test.mjs`）全部通过。
4. 应用清单与本地安装回归（`scripts/test-fast-local-install.ps1 -ApplicationOnly`、`scripts/test-local-install-entry.ps1`）覆盖 `AsterhandMediaDecoder.exe` 与 `media-decoder.json` 并全部通过。
5. 前端静态类型检查（`npm run typecheck`）、动态全量 `tests/*.test.mjs`、i18n 四层守卫（`scripts/check-i18n.ps1`）与前端资源完整性校验（`node scripts/verify-frontend-assets.mjs`）全部通过。
6. 全仓 Markdown 相对链接检查 0 死链、0 未入库目标；`gofmt -l`、PowerShell AST 语法解析与 `git diff --cached --check` 均 0 问题。

可复现验证命令（均在仓库根目录执行，`<temp-dir>` 由执行者指定并在验证后清理）：
```powershell
# 1. 零专业纹理库生产依赖证明
go list -deps ./cmd/asterhand ./internal/chatmedia | Select-String 'dds-go|go-openexr|go-jpeg2000|mediadecoder'

# 2. 全仓 Go 静态检查、单元测试、隔离基准与 Linux 交叉编译
go vet ./...
go test -count=1 -p=4 ./...
go test -run=^$ -bench=^BenchmarkMediaDecoder -benchtime=3x ./internal/chatmedia
& { $env:GOOS='linux'; $env:GOARCH='amd64'; $env:CGO_ENABLED='0'; go build ./... }

# 3. C++ 录制引擎生产构建与测试宏回归（测后清理 out/recording-engine 与临时目录）
pwsh -NoProfile -File ./scripts/build-recorder.ps1 -OutputDirectory <temp-dir>/rec
pwsh -NoProfile -File ./tests/recording/engine-build.ps1
node ./tests/recording/engine-test.mjs

# 4. 本地应用清单、安装入口与无头多节点 HDR 回归
pwsh -NoProfile -File ./scripts/test-fast-local-install.ps1 -OutputDirectory <temp-dir>/fast -ApplicationOnly
pwsh -NoProfile -File ./scripts/test-local-install-entry.ps1 -OutputDirectory <temp-dir>/entry
pwsh -NoProfile -File ./scripts/test-dev-nodes.ps1

# 5. 前端类型检查、全量 Node 契约单测、i18n 与资源守卫
npm run typecheck
$tests = @(Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File | Sort-Object Name | ForEach-Object { $_.FullName })
node --test @tests
pwsh -NoProfile -File ./scripts/check-i18n.ps1
node ./scripts/verify-frontend-assets.mjs
```

验证边界：
- 工程验证覆盖 Windows 完整 Go/Node/C++/PowerShell 自动化套件、跨平台 Linux 编译构建、2048×2048 EXR 隔离进程堆基准及架构/i18n/文档链接守卫；
- 真实桌面交互下高动态范围贴图预览、真实显示器 WGC 录屏及发布包干净安装验收，按[人工验收规程](../../../testing/acceptance.md)与对应功能验证说明独立确认。
