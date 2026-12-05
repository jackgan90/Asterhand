# 解除 Tailscale 与跨节点联网强制依赖

## 基本信息

- 功能名称（目录使用语义明确的英文名称）：`optional-peer-networking`
- 目标与用户价值：当前 Asterhand 的核心日常场景已聚焦于本机能力（本地快捷命令与脚本图、多 Coding Harness 协作、本机 OpenClaw 持续聊天）。本功能将 Tailscale 与跨设备网络监听（`PeerListen`）由“安装/启动硬前置”降级为“按需可选、非阻塞能力”，确保无 Tailscale、断网、Tailnet IP 暂不可用或端口被占用时，全新安装与本机节点启动、重启及所有本机功能均可顺畅运行。
- 状态及实施授权范围：已完成本地实现、工程验证、三轮独立 Codex 审查与用户验收（未混入开机自启动功能）。
- 关联 Rxx / Cxx / 领域需求 ID：`C04`、`C11`、`NODE-09`、`NODE-10`、`NODE-11`、`INST-15`、`WEB-01`、`WEB-13`
- 相关领域 requirements / design 链接：
  - [节点需求](../../../node/requirements.md) / [节点设计](../../../node/design.md)
  - [安装与环境需求](../../../installation/requirements.md) / [安装与环境设计](../../../installation/design.md) / [安装指南](../../../installation/quickstart.md)
  - [Web 交互需求](../../../web/requirements.md) / [Web 设计](../../../web/design.md)
- ADR（仅有新决策时）：[ADR-NODE-004：Tailscale 与跨节点网络监听可选及非阻塞降级](../../../node/adr/004-optional-tailscale-and-peer-networking.md)（部分替代 [ADR-NODE-002](../../../node/adr/002-tailscale-connectivity.md)）

## 范围

- 本次实现：
  1. **新节点默认纯本地模式**：`internal/config/config.go` 在初始化全新 `config.json` 时将默认 `PeerListen` 设为空字符串 `""`（不打开外部跨节点监听端口）；已有 `config.json` 升级完全保留原配置。
  2. **可选监听地址校验**：`internal/network/listener.go` 保留 `ValidateListener` 严格语义不变，新增 `ValidateOptionalListener` 允许空字符串或合法 `ip:port`，允许用户在 Web「设置 › 设备协作」清空 `peer_listen` 关闭跨节点监听。
  3. **运行期非阻塞监听与后台退避重绑**：在 `internal/app/peer_listener.go` 实现 `peerListenState` 状态机（`disabled` / `listening` / `degraded`）。当 `PeerListen` 非空且启动绑定失败时，不阻塞 `WebListen` 与本机服务启动，进入 `degraded` 状态并在后台按指数退避（`2s..30s`）自动重试绑定；恢复后自动启用 TLS 监听并触发节点元数据同步；节点关闭时立即中止重试并关闭监听。
  4. **配对与告警状态对齐**：`/api/info` 新增只读 `peer_listen_state`（以及 `degraded` 时的 `peer_listen_error`），纯本地模式（`PeerListen == ""` 且 `Endpoint == ""`）不再显示“未设置访问地址”告警；`/api/invite` 与 `/api/pair` 在 `disabled`（`409 err.app.peer_listen_disabled`）和 `degraded`（`503 err.app.peer_listen_unavailable`）时给出明确局部提示。
  5. **安装器解除 Tailscale 强制安装**：`install.ps1`、`scripts/install-local.ps1` 与 `scripts/test-release-download.ps1` 默认跳过 Tailscale 安装；新增 `-InstallTailscale` 按需执行经过 SHA-256 与 Authenticode 校验的官方安装，保留 `-SkipTailscale` 兼容参数并与 `-InstallTailscale` 互斥。
  6. **前端与双语同步**：移除 `web/index.html` 中 `peer_listen` 输入框的 `required` 限制，更新 `web/node-settings.mjs` 空值回显，更新双语词表并生成前端词表模块。
- 明确非目标：
  - 不移除跨节点配对、TLS 证书固定、远端任务投递、Tailscale 检测或 `configure-firewall.ps1`。
  - 不包含“Windows 开机自动启动开关与跨平台接口”（将作为下一独立提交实施）。
  - 不改写已有节点的 `config.json` 持久化字段，也不在 `automation` 公开写操作中新增直接修改 `peer_listen` 的自动化入口（网络监听与配对继续保留为人工设置与状态观察）。
- 依赖和待验证假设：
  - 无新增第三方 Go 或 npm 依赖；`packaging/dependencies.json` 中既有的固定 Tailscale MSI 元数据继续保留，供显式 `-InstallTailscale` 使用。
  - 既有测试中明确测试配对与跨节点通信的用例已在各自夹具中显式设置 `cfg.PeerListen = "127.0.0.1:0"` 或指定本地地址，不依赖全新默认空配置的 `0.0.0.0:17433`。
- 验收用例及预期可见结果：
  1. **纯本地全新启动**：全新节点（`PeerListen == ""`、`Endpoint == ""`）启动成功，本机 Web、快捷输入、本地命令、多 Harness 协作、本机聊天全部可用；主界面不显示 `#node-warning` 网络告警；点击配对/生成邀请码时明确提示跨设备网络监听已关闭而不影响其他功能。
  2. **监听冲突/网卡未就绪不阻断启动**：配置固定 `PeerListen` 但绑定失败时，节点仍正常完成启动，Web 立即可用，主界面显示非阻塞的降级提示；当对应网络地址恢复可用后，后台自动完成重绑并清除降级提示。
  3. **清空恢复纯本地模式**：用户在 Web「设置 › 设备协作」清空监听地址保存后，重启即切回纯本地模式。
  4. **安装默认不装 Tailscale**：运行 `install.ps1` 或 `install-local.cmd` 默认不下载或安装 Tailscale，不触发 Tailscale UAC 提权弹窗；显式传 `-InstallTailscale` 仍可按固定版本与签名校验完成安装。

## 实施与文档同步

- 实施步骤：
  1. 新建本计划与 `ADR-NODE-004`，同步更新全局、节点、安装、Web 领域权威文档与路线图。
  2. 更新 `internal/i18n/locales/zh-CN.json` 与 `en-US.json` 并运行 `scripts/sync-i18n.mjs`。
  3. 修改 `internal/config/config.go`、`internal/network/listener.go`、`internal/app/app.go`、`internal/app/api.go`、`internal/app/peer_metadata.go`，新增 `internal/app/peer_listener.go` 及 `internal/app/peer_listener_test.go`。
  4. 更新 `web/index.html`、`web/node-settings.mjs` 及 `tests/web-interactions.test.mjs`。
  5. 更新 `install.ps1`、`scripts/install-local.ps1`、`scripts/release.ps1` 及相关安装回归测试脚本。
  6. 运行全量 Go、Node、i18n 与 PowerShell 安装器测试后，交由独立 Codex reviewer（`gpt-6.2-sol` / `xhigh`）审查并收敛修复。
- 必须更新的领域文档及实质内容：
  - [节点需求](../../../node/requirements.md) / [节点设计](../../../node/design.md) / [ADR-NODE-004](../../../node/adr/004-optional-tailscale-and-peer-networking.md) / [ADR-NODE-002](../../../node/adr/002-tailscale-connectivity.md)：新增 `NODE-11`，记录可选 `PeerListen`、`disabled / listening / degraded` 状态机、后台退避重绑及非阻塞契约。
  - [安装与环境需求](../../../installation/requirements.md) / [安装与环境设计](../../../installation/design.md) / [安装指南](../../../installation/quickstart.md)：修订 `INST-15` 与安装流程，记录 Tailscale 默认跳过与显式 `-InstallTailscale` 引导。
  - [Web 交互需求](../../../web/requirements.md) / [Web 设计](../../../web/design.md)：记录纯本地默认无网络告警、`peer_listen` 允许留空关闭及 `degraded` 非阻塞提示。
  - [全局需求](../../../overview/requirements.md) / [全局设计](../../../overview/design.md) / [项目 README](../../../../README.md) / [文档导航](../../../README.md) / [开发路线图](../../roadmap.md)：更新产品当前本地优先定位与可选联网边界。
- 契约、配置、安装、测试和用户说明变化：
  - 新节点 `config.json` 默认 `peer_listen` 由 `"0.0.0.0:17433"` 改为 `""`；兼容读取旧配置与已有显式监听地址。
  - `/api/info` 新增非破坏性只读字段 `peer_listen_state`（及降级时的 `peer_listen_error`）。
  - `install.ps1` 与 `scripts/install-local.ps1` 新增 `-InstallTailscale`，默认不再安装 Tailscale。
- 日常操作的人类入口、公共操作、CLI/MCP 与等价测试；敏感人工例外、展示等价或迁移待办（见[覆盖清单](../../../automation/coverage.md)）：
  - 不新增 HTTP 端点与 CLI/MCP 写操作；`/api/settings` 中的 `peer_listen`、`endpoint` 及 `/api/invite`、`/api/pair` 继续按 `AUTO-19` 属于网络与信任人工配置边界；`/api/info` 的 `network_warning_key` 与 `restart_required` 仅作展示状态输出。

## 规模与拆分评估

- 超限文件 / 函数及物理行数：
  - `internal/i18n/locales/zh-CN.json` 与 `en-US.json` 此前已超过 1000 行（约 1153 行，本次少量增改后约 1160 行）。
  - 其余本次新增与修改的所有 Go、JS、HTML、PowerShell 文件均控制在 1000 物理行以内，新增与修改函数均控制在 100 物理行以内；其中监听生命周期与重绑状态机独立拆分到 `internal/app/peer_listener.go`，避免继续扩大 `internal/app/app.go` 与 `internal/app/api.go`。
- 内聚性、拆分理由和安全性：
  - `zh-CN.json` / `en-US.json` 为[国际化开发指南](../../i18n-guide.md)规定的单一权威扁平词表，受 `manifest.json` 单文件嵌入和对称性守卫约束，拆分单语词典反而破坏索引一致性。
- 用户确认记录与获准范围（触发文件拆分时）：沿用仓库既有的扁平词表软约束例外，不拆分既有超限 JSON 文件。
- 例外理由或后续处理：若未来词条规模继续增长，再统一评估按命名空间分包嵌入方案。

## 验证与维护

- 仓库测试入口、复现方法和预期结果：
  - `node ./scripts/sync-i18n.mjs`、`pwsh -NoProfile -File ./scripts/check-i18n.ps1`
  - `node ./scripts/verify-frontend-assets.mjs`、`node --test tests/*.test.mjs`
  - `go test ./...`、`go vet ./...`
  - `pwsh -NoProfile -File ./scripts/test-installer-system-dependencies.ps1 -OutputDirectory <tmp>`
  - `pwsh -NoProfile -File ./scripts/test-local-install-entry.ps1 -OutputDirectory <tmp>`
  - `pwsh -NoProfile -File ./scripts/test-installer-bootstrap.ps1 -OutputDirectory <tmp>`
  - `powershell.exe -NoProfile -File ./scripts/test-installer-desktop.ps1 -OutputDirectory <tmp>`
- 前置环境和未覆盖平台：
  - 本轮工程验证运行于 Windows x64；真实全新无 Tailscale 环境的 `install.ps1 -InstallTailscale` UAC 安装、真实双机 Tailnet 重连及非 Windows 原生环境留待各自专项验证环境确认。
- 相关功能与领域文档链接（明确名称，目标受版本控制）：
  - [ADR-NODE-004](../../../node/adr/004-optional-tailscale-and-peer-networking.md)
  - [节点需求](../../../node/requirements.md) / [节点设计](../../../node/design.md)
  - [安装与环境需求](../../../installation/requirements.md) / [安装指南](../../../installation/quickstart.md)
- 当前能力边界及后续工作：
  - 本功能交付后，跨节点联网成为完全可选、非阻塞能力；下一步将在此基础上独立实现 Windows 开机自动启动开关与跨平台接口。
