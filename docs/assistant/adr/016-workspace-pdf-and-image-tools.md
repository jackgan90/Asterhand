# ADR-AST-016：工作区 PDF 与图片读取的隔离边界

- 状态：accepted，部分替代
- 日期：2026-12-06
- 所属领域与需求：助手 AST-TOOLS-13、AST-TOOLS-14，执行器 EXEC-TOOLS-06
- 关联决策：[本机工具能力边界](010-local-runtime-capability-boundaries.md)、[默认助手工具权限](011-default-assistant-tools.md)、[受限脚本与统一中断](012-workspace-script-execution-boundary.md)、[持续会话联网经纪](015-brokered-chat-web-tools.md)
- 部分替代：[ADR-AST-017](017-host-readonly-filesystem-access.md)更新 `read_file`、`read_pdf` 与 `read_image` 的只读路径范围。工作区写入、记忆和凭据保护继续适用，本文的媒体预算、解析与编码隔离、取消和恢复规则继续适用。

## 背景

本机持续会话需要理解工作区 PDF 和截图。文件和解析结果都来自不可信输入。既有文件桥已经裁决路径、轮次授权和读写调度，应继续负责媒体准入。PDF 解析的内存峰值和退出生命周期需要由 Go 约束。OpenClaw 图像编码共享工作池，聊天取消只结束调用方等待时，旧编码仍可能继续占用工作池。

## 决策

1. **使用独立插件工具名。** `asterhand-workspace` 拥有 `read_pdf` 和 `read_image`，`tools.deny` 屏蔽核心 `pdf` 与 `view_image`，避免同名构造或绕开 Go 工作区授权。两项工具共用助手总开关。`read_file` 保留既有文本和 SDK 单张小图行为。
2. **在 Go 桥统一媒体读入。** 两项工具以共享的精确路径声明参加轮内调度。Go 按固定句柄授权、读前字节预留和文件头检查准入。媒体并发上限 2，PDF 上限 1，路径与并发声明在调用收尾时释放。原始 PDF 直接由 Go 送入子进程。
3. **由 Go 托管 PDF Job Object。** 复用锁定运行时中的 `clawpdf` 公开入口，单次解析启动一个 Node 子进程。Windows Job Object 限制 512 MiB 进程提交内存、最多一个活动进程，并在关闭时终止。取消、超时和 I/O 错误触发终止。启动出错但已返回进程句柄时也由 Go 接管。确认 `WaitForSingleObject` 返回 `WAIT_OBJECT_0` 后才释放在途计数和调度槽。聊天取消及运行时重启走只读恢复，仍以实际退出作为释放条件。
4. **单独核算图像编码。** PNG 和 JPEG 路径均使用 OpenClaw 公开 SDK，编码后再核对尺寸和预算。模块级 `inFlightImageEncodes` 上限为 4，满额返回 `media_encoder_busy`。轮次可以因取消或截止时间停止等待，槽位直到 SDK Promise 实际结算才释放，避免连续取消和重试塞满共享工作池。
5. **本地处理 PDF 密码，由配置裁决视觉能力。** 工具 schema 不提供密码字段，遇到需密码的 PDF 返回 `pdf_password_required`，以免密码进入模型请求与原生历史。`modelHasVision` 由已选模型配置派生，未知模型按纯文本处理。需要视觉时以 `model_no_vision` 明确降级，返回可得的文本与元信息。

## 备选与后果

| 备选 | 收益 | 取舍 |
|---|---|---|
| 直接启用核心 `pdf`、`view_image` 或扩展 `read_file` | 接线较少 | 难以独立裁决媒体路径、预算和并发，且会改变既有文件读取语义 |
| 在 Gateway 内执行 PDFium WASM | 省去子进程启动与管道 | PDF 解析与 Gateway 共用进程，无法按调用强制执行提交内存上限或用内核确认该解析已退出 |
| 工具返回时立即归还编码槽 | 轮次收尾简单 | 已提交的 SDK 编码可继续执行，连续取消仍会积压工作池 |
| 把 PDF 密码加入工具参数 | 助手可直接解密 | 密码进入模型请求及原生历史 |

该方案保留 Windows 文件授权与轮次收尾规则，新增长度有界的 Worker 进程协议和 SDK 编码准入。模型上下文可接收原生媒体块，公共历史继续读取有界活动投影。PDF 执行依赖 Windows Job Object，Linux 与 macOS 保留交叉编译入口。

## 验证与关联

- [本机工具能力设计](../runtime-capabilities.md#工作区媒体工具契约)维护当前参数、预算、结果和恢复契约。
- [媒体工具验证分层](../../testing/design.md#工作区-pdf-与图片工具)涵盖 Windows 资源与退出确认、锁定 SDK、真实 Gateway 和离线 Node 测试。
- [功能计划](../../development/features/chat-media-tools/plan.md#验证与维护)提供复现入口和本机人工验收范围。

