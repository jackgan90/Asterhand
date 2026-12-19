# 决策记录

本目录只记录本领域决策；当前有效行为见 [requirements](../requirements.md) 和 [design](../design.md)。

- [001-capability-based-nodes — 按能力部署和静态配对](001-capability-based-nodes.md)

新增决策使用 [ADR 模板](../../development/templates/adr.md)。历史决定通过新 ADR 替代，不改写历史理由。

- [002-tailscale-connectivity — Tailscale 跨 NAT 与安装引导](002-tailscale-connectivity.md)（已被 ADR-NODE-004 部分替代）
- [003-verified-peer-metadata — 验证后的节点元数据同步](003-verified-peer-metadata.md)（元数据通知由 ADR-NODE-006 替代）
- [004-optional-tailscale-and-peer-networking — Tailscale 与跨节点网络监听可选及非阻塞降级](004-optional-tailscale-and-peer-networking.md)
- [005-agent-network — 双向确认、入站授权与会话协作](005-agent-network.md)（设备准入由 ADR-NODE-006 替代）
- [006 Tailnet 节点组](006-tailnet-node-groups.md)
