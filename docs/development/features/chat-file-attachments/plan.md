# 通用聊天文件附件

第三阶段覆盖 [AST-CHAT-FILE](../../../assistant/requirements.md)、[会话服务](../../../assistant/conversations.md#通用文件附件)和 [AUTO-CHAT-FILE](../../../automation/requirements.md)。MP4、压缩包、日志和空文件均可按原件发送。录屏预览直发见[录屏计划](../screen-recording/plan.md)。视频播放、转发及模型视频输入另行设计。

1. 在图片快照、队列和历史清单上增加文件种类，按上传所有者暂存，限制数量和字节，流式校验和归档。普通文件不走图片解码。
2. 快捷输入支持选择、拖放、粘贴、删除、进度、中断重试、纯文件及混合发送。验证等待接收的文件只显示名称与大小，目标确认接收后及历史卡片能保存原件。发往配对设备前先核对目标，再分块传送并核验摘要，全数成功后才允许消息入队。
3. UI 和 CLI/MCP 共用按会话鉴权的上传、传输、取消、下载和发送能力。沿用原操作核对不确定的结果。
4. 消息只携带受限元数据。目标节点的助手可在具备工作区写权限的会话中调用 `materialize_attachment`，按 ID 将已归档的文件独立复制到角色工作区。验证 ZIP 可解压、二进制逐字节一致、原件独立、重试与同名冲突、越权和取消。解压和脚本继续走既有执行工具。
5. [AST-TOOLS-01](../../../assistant/requirements.md) 的角色工作区总容量为 10 GiB，供工作副本、解压结果和其他文件共享。单个聊天附件仍限 1 GiB，受管脚本临时目录仍独立限 256 MiB。按[工作区规则](../../../assistant/runtime-capabilities.md#提取聊天附件到工作区)验证大文件提取、恰好用满、超限拒绝、脚本停止和清理后恢复。

## 交互与验证

[WEB-CHAT-FILE](../../../web/requirements.md) 和 [TEST-CHAT-FILE](../../../testing/requirements.md) 分别约束界面与验证。阅读[自动化操作说明](../../../automation/usage.md#发送与下载普通文件)了解分块、权限和错误恢复。

- 在 Windows 上运行 `go test -count=1 ./internal/chatmedia ./internal/conversation/... ./internal/app ./internal/automation/... ./internal/peer ./internal/quickinput/... ./internal/executor ./internal/workspace/...`。重点用例为 `TestFileLargePeerRoundTrip`、`TestPeerFileLargerThanImageLimit`、`TestPeerFileUnknownEnqueueKeepsNewDraftAndReconcilesOnce` 和 `TestChatFilesCLIAndMCPStdio`。使用独立测试目录和配对实例，检查合成原件超过图片上限、空文件、断线后的偏移、撤权、错误摘要、发送去重和逐块回读。
- 安装[锁定的 Node 与 OpenClaw](../chat-media-tools/plan.md#验证与维护)后设置 `ASTERHAND_CHAT_RUNTIME=1`，以 `ASTERHAND_CHAT_NODE` 和 `ASTERHAND_CHAT_ENTRY` 指向测试用 Node 与 OpenClaw 入口。运行 `go test -count=1 ./internal/executor -run '^TestNative(MixedFileExchange|FileExchange|ImageExchange|WorkspaceAttachment)$'`，检查本机模拟模型实际收到的内容和重启后的历史。`TestNativeWorkspaceAttachment` 需要 Windows 自带的 `tar.exe`，使用实际工作区桥和脚本沙箱解压合成 ZIP。
- 设置 `ASTERHAND_PLAYWRIGHT_MODULE` 和 `ASTERHAND_BROWSER_EXECUTABLE` 后运行 `node --test tests/chat-*.test.mjs tests/live-editors.test.mjs tests/workspace*.test.mjs`。无头浏览器使用合成文件和隔离页面。覆盖窄窗、展开、选择、粘贴、拖放、另存、取消和迟到的回执。未设置这两个变量时须单独核对跳过项。
- 人工验收使用实际 Windows 快捷输入和两台已配对设备。在本地选取保存好的 MP4 和空文件，在配对目标混发图片与文字。传输中取消、重试，确认只有一条消息。更换话题后回到历史，重启节点后下载并比较摘要。核对图片按钮沿用原有视觉处理，文件按钮可发送原样 GIF。
- 向启用工具的角色发送自制 ZIP，要求解压并列出文件。确认历史仍可保存原件。再让助手修改工作副本并重新提取，检查已有改动未被覆盖。将配对权限设为仅聊天，确认可以传送文件但无法提取。

界面、协议、暂存、跨节点分块和自动化分别按职责维护。两个前端国际化词表由 `scripts/sync-i18n.mjs` 从语言源文件生成，不作为手写代码拆分。
