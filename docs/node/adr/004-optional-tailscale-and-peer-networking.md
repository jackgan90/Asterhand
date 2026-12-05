# ADR-NODE-004：Tailscale 与跨节点网络监听可选及非阻塞降级

- 状态：accepted
- 日期：2026-12-05
- 所属领域与需求：节点与权限（`NODE-09`、`NODE-10`、`NODE-11`）、安装与环境（`INST-15`）
- 替代 / 被替代记录：部分替代 [ADR-NODE-002：首版跨 NAT 连接采用 Tailscale](002-tailscale-connectivity.md)（保留 Tailscale 作为推荐可选跨 NAT 方案，取消安装器默认强制安装与启动期 `PeerListen` 硬阻塞）

## 背景

项目初期以“两台 Windows 跨 NAT 文件协作”作为首要闭环，因此在 [ADR-NODE-002](002-tailscale-connectivity.md) 中要求安装器默认下载安装 Tailscale，同时 `App.Start` 将 `PeerListen`（默认 `0.0.0.0:17433`）绑定成功作为整个节点进程启动的硬前提。

随着后续本机核心能力演进（本地快捷命令与脚本图、多 Coding Harness 本地中介与协作、本机 OpenClaw 持续聊天），大量日常使用集中在单机纯本地场景。现有强制策略带来两类现实阻碍：
1. 新节点安装即使只使用本机功能，也会默认触发 Tailscale 下载与管理员 UAC 提权安装，失败或重启提示会中断安装流程；
2. 若节点曾配置固定 Tailnet IP 监听（或 `17433` 端口短暂不可用），在断网、Tailscale 尚未就绪、IP 变更或卸载 Tailscale 时，`App.Start` 直接退出并连带关闭 `WebListen`，导致本机聊天、本地命令、多 Harness 协作与 CLI/MCP 全部不可用。

## 决策

1. **新节点默认纯本地运行（`PeerListen == ""`）**：
   - 全新初始化节点在 `config.json` 中将 `peer_listen` 默认置为空字符串，不自动开启外部 TLS 端口，也不触发网络/防火墙配置要求。
   - 已有节点的既有 `config.json` 与已配对状态在升级后完整保留，不静默清空用户已有的监听配置。
2. **跨节点监听采用非阻塞降级与后台自动恢复**：
   - `App.Start` 先保证本地 `WebListen`、持久化存储、聊天、本地命令、自动化及 Harness 服务无条件就绪。
   - 当 `PeerListen` 非空时尝试一次同步监听（保持正常配置下启动完即可配对与测试）；若绑定失败，不终止节点，将运行期状态记为 `degraded`，记录本机日志并在主界面展示非阻塞状态提示，同时在后台按指数退避（`2s` 起步、上限 `30s`）重试监听；网卡或端口恢复可用后自动拉起 TLS 服务并通知已配对节点刷新元数据。
   - 用户可在 Web「设置 › 设备协作」清空 `peer_listen` 保存并重启以切回 `disabled`（纯本地）模式。
   - `disabled` 与 `degraded` 状态下发起 `/api/invite` 或 `/api/pair` 显式返回局部错误，而不拖死本地运行。
3. **安装器默认跳过 Tailscale，改为按需显式安装**：
   - `install.ps1` 与 `scripts/install-local.ps1` 默认不下载、不安装 Tailscale；仅在用户明确需要跨 NAT 协作并传入 `-InstallTailscale` 时执行原固定版本（`packaging/dependencies.json`）摘要/签名校验及安装。
   - 保留 `-SkipTailscale` 作为向后兼容开关，并与 `-InstallTailscale` 互斥。

## 备选与后果

- **备选方案 A**：启动期阻塞等待固定 IP 就绪（例如阻塞 10 秒重试）。缺点是仍会在断网/卸载 Tailscale 时启动失败，且拉长开机启动器健康检查等待时间，故不采用。
- **备选方案 B**：完全删除 Tailscale 引导与 `PeerListen`。缺点是破坏已交付的两机协作与现网配置兼容性，不符合“保留可选联网能力”的目标。
- **后果与收益**：
  - 本机所有核心功能与开机启动完全脱离网络与 Tailscale 状态；
  - 保留原有 `0.0.0.0:17433` 或固定 Tailnet IP 配置的节点继续零改动工作，并在瞬时网卡未就绪场景下具备自动恢复能力；
  - 新节点首次需要跨设备协作时，需手动选择“使用 Tailscale 地址”或填写监听地址并重启节点，或在安装时传入 `-InstallTailscale`。

## 验证与关联

- 功能计划：[optional-peer-networking/plan.md](../../development/features/optional-peer-networking/plan.md)
- 领域文档：[节点需求](../requirements.md) · [节点设计](../design.md) · [安装需求](../../installation/requirements.md) · [安装设计](../../installation/design.md)
- 工程验证：`internal/app/peer_listener_test.go`、`internal/network/listener_test.go`、`scripts/test-installer-system-dependencies.ps1`、`scripts/test-local-install-entry.ps1`。
