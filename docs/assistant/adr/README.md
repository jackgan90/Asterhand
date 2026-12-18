# 决策记录

本目录只记录本领域决策；当前有效行为见 [requirements](../requirements.md) 和 [design](../design.md)。

- [001-openclaw-deepseek — OpenClaw 与默认 DeepSeek](001-openclaw-deepseek.md)

新增决策使用 [ADR 模板](../../development/templates/adr.md)。历史决定通过新 ADR 替代，不改写历史理由。

- [002-agent-exec-runtime — agent exec 与受限回调插件](002-agent-exec-runtime.md)
- [003-provider-runtime-bundle-boundaries — 模型、agent 与安装 bundle 分层](003-provider-runtime-bundle-boundaries.md)
- [004-provider-neutral-public-flows — 公共配置、目录保护和包描述收口](004-provider-neutral-public-flows.md)
- [005-conversation-runtime-and-transport-boundaries — 持续会话的运行时、存储与通信边界](005-conversation-runtime-and-transport-boundaries.md)

- [ADR-AST-006：可选的会话提示词策略](006-optional-conversation-prompt-policy.md)。
- [ADR-AST-007：保留原生 Harness 设定，仅适配产品冲突](007-preserve-native-harness-prompts.md)。
- [ADR-AST-008：提示词诊断与聊天展示分离](008-keep-prompt-diagnostics-out-of-chat.md)。
- [ADR-AST-009：模型按需配置，诊断与功能准入分离](009-on-demand-model-readiness.md)。

- [ADR-AST-010：跨 harness 工具能力与本机优先](010-local-runtime-capability-boundaries.md)。
- [ADR-AST-011：默认开启受限助手工具](011-default-assistant-tools.md)。
- [ADR-AST-012：本机工作区受限脚本执行、敏感目录保护与统一中断边界](012-workspace-script-execution-boundary.md)。
- [ADR-AST-013：受控提权脚本执行（`OrdinaryToken`）、多层信任策略与无审批极速模式](013-controlled-escalated-script-execution.md)。
- [ADR-AST-014：持续会话延迟创建、空会话过滤与路径 A 后台标题总结](014-chat-history-lazy-creation-and-titles.md)。
- [ADR-AST-015：持续会话的 Go 联网经纪与搜索凭据热更新](015-brokered-chat-web-tools.md)。
- [ADR-AST-016：工作区 PDF 与图片读取的隔离边界](016-workspace-pdf-and-image-tools.md)。
- [ADR-AST-017：个人助手的本机只读访问边界](017-host-readonly-filesystem-access.md)。

- [ADR-AST-018 持续会话平台窄工具桥](018-chat-platform-narrow-tool-bridge.md)
- [ADR-AST-020 角色、发言者与会话归属](020-role-and-conversation-identity.md)
- [ADR-AST-021 快捷输入、会话和跨节点人工确认](021-conversation-workspace.md)
- [ADR-AST-022 单节点多角色架构、权限隔离与设置分层](022-single-node-multi-role-architecture.md)
- [ADR-AST-023 宿主权威与运行时适配器角色元数据防漂移同步契约](023-host-runtime-role-metadata-sync.md)
