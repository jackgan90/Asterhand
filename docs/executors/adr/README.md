# 决策记录

本目录只记录本领域决策；当前有效行为见 [requirements](../requirements.md) 和 [design](../design.md)。

- [001-harness-neutral — 执行器契约保持独立](001-harness-neutral.md)
- [002-local-command-launch-boundary — 本地快捷命令独立启动](002-local-command-launch-boundary.md)
- [003-managed-local-command-lifecycle — 托管本地命令的生命周期和日志权威（Windows 实现）](003-managed-local-command-lifecycle.md)
- [004-log-window-reuse-and-initialization — 日志窗口复用、异步初始化与同屏定位](004-log-window-reuse-and-initialization.md)
- [005-local-script-graphs — 本地命令的静态脚本图](005-local-script-graphs.md)

- [006-unified-command-runs — 统一脚本图命令、多实例及延迟日志清理](006-unified-command-runs.md)

- [007-workspace-resource-scheduling — 按资源声明与公开插件委托实现工作区工具细粒度并发](007-workspace-resource-scheduling.md)
- [008-multi-harness-broker-and-native-adapters — 多 Coding Harness 本地中介层与官方原生协议适配（proposed）](008-multi-harness-broker-and-native-adapters.md)

- [009-cross-harness-context-sharing — 跨 Harness 点时上下文共享](009-cross-harness-context-sharing.md)
- [010-antigravity-worker — 使用官方 Antigravity CLI 运行本机协作者](010-antigravity-worker.md)
- [011-unified-readonly-worker-sandbox — 统一只读协作者主进程对称与受限命令沙箱](011-unified-readonly-worker-sandbox.md)

新增决策使用 [ADR 模板](../../development/templates/adr.md)。历史决定通过新 ADR 替代，不改写历史理由。
