# Feature 计划：本地安装自动同步 Tailscale 防火墙规则

## 基本信息

- **功能名称**：`local-install-tailscale-firewall`
- **目标与用户价值**：
  1. 解决 Windows 上重复执行 `install-local` 升级源码版本后，因新版本 `versions/local-<sha256>/asterhand.exe` 路径变化导致旧防火墙规则失效，以及因 Windows 防火墙弹窗勾选了 Public 未勾选 Private 产生显式 `Block | Private` 规则压过 `Allow` 规则、造成跨设备 Tailscale 配对/连接静默超时的问题。
  2. 在不破坏正式 `install.ps1`“默认不自动改写防火墙”边界的前提下，让开发者通过 `install-local` 安装或升级本地构建时，在检测到本机已安装 Tailscale 的情况下自动完成规则同步（且在启动新节点前完成，避免再次弹出容易误点的 Windows 防火墙安全警报）。
- **状态及实施授权范围**：已获用户授权实现、同步文档并运行工程回归验证；不含 git commit / push / Release 发布。
- **关联 Rxx / Cxx / 领域需求 ID**：`INST-25`、`INST-37`、新增 `INST-39`。
- **相关领域 requirements / design 链接**：
  - [安装与环境需求](../../../installation/requirements.md)
  - [安装与环境设计](../../../installation/design.md)
  - [首版安装与验收指南](../../../installation/quickstart.md)
  - [构建脚本指南](../../../../scripts/README.md)
  - [发布与依赖说明](../../../../packaging/README.md)
- **ADR（仅有新决策时）**：无新增架构 ADR（沿用既有“正式 `install.ps1` 不自动改防火墙、仅本地开发入口 `install-local` 按需增强”与“防火墙规则仅限当前版本 `asterhand.exe` + TCP 17433 + Tailnet 地址范围”的既有边界）。

## 范围

- **本次实现**：
  1. 增强 [packaging/configure-firewall.ps1](../../../../packaging/configure-firewall.ps1)（保持 PowerShell 5.1 / 7 兼容）：
     - 支持只读幂等合规检查（`-Check`）与跳过交互 `[y/N]` 询问（`-NoPrompt`，与 `-Apply` / `-Check` 正确校验组合边界）。
     - 合规判定同时检查：`Asterhand-Tailnet-TCP-17433` 规则存在且 `Enabled=True`、`Direction=Inbound`、`Action=Allow`、`Profile=Any`、`Protocol=TCP`、`LocalPort=17433`、`RemotePort=Any`、`LocalAddress=Any`、`RemoteAddress` 精确为 `100.64.0.0/10`（Windows 规范格式 `100.64.0.0/255.192.0.0`）与 `fd7a:115c:a1e0::/48`、`Program` 指向当前 `installation.json` 中的 `executable`，且不存在启用中的入站 `Block` 规则匹配当前 `executable`。
     - 已合规时直接返回 0、不触发 UAC 提权。
     - 应用规则（`-Apply` 或已处于管理员权限的进程内执行）时，除重建 `Asterhand-Tailnet-TCP-17433` 外，自动移除所有启用中且 `Program` 指向本安装 `versions\*\asterhand.exe`（仅限当前安装目录 `versions\` 下）的入站 `Block` 规则。
     - 通过 `Start-Process -Verb RunAs` 提权执行时补齐 `-ExecutionPolicy Bypass`、`-PassThru` 退出码校验，并在子进程退出后复核合规性。
  2. 新增窄辅助模块 [scripts/local-firewall.ps1](../../../../scripts/local-firewall.ps1) 并接入 [scripts/install-local.ps1](../../../../scripts/install-local.ps1)：
     - 新增 `-Firewall` 参数（`Auto` 默认 / `Apply` / `Skip`）。
     - `Auto`：当未传 `-SkipTailscale` 且本机已检测到 Tailscale（`$env:ProgramFiles\Tailscale\tailscale.exe` 或 `PATH` 中的 `tailscale.exe`，或显式传入 `-InstallTailscale`）时自动同步；未装 Tailscale 或传入 `-SkipTailscale` 时静默跳过、不弹 UAC。
     - `Apply`：显式要求同步防火墙，脚本缺失、非交互不可提权或提权失败时明确报错中止。
     - `Skip`：显式跳过。
     - 当计划执行防火墙同步时，`install-local.ps1` 将激活与启动拆分为先 `install.ps1 -StartAfterInstall:$false` 激活新版，再执行 `Configure Tailscale firewall` 阶段，最后经 `Start-LocalInstalledNode` 启动并核对 `/api/info` 源码摘要，确保新版本 `asterhand.exe` 在监听 `17433` 前已拥有放行规则，避免 Windows 防火墙再次弹出安全警报。
     - `Auto` 模式下若用户取消 UAC 或当前会话非交互且未提权，输出醒目告警与手动执行命令，并继续启动节点；执行结果写入 `timings.json`（`firewall_mode`、`firewall_status`、`firewall_reason`、`firewall_error`）。
  3. 回归测试：
     - 新增 [scripts/test-configure-firewall.ps1](../../../../scripts/test-configure-firewall.ps1)，用受控模拟防火墙 cmdlet 在不修改宿主机真实防火墙的前提下验证路径校验、合规判定、冲突 `Block` 规则识别与清理、`-Check`/`-NoPrompt`/`-Apply` 边界（支持 Windows PowerShell 5.1 与 PowerShell 7）。
     - 扩展 [scripts/test-local-install-entry.ps1](../../../../scripts/test-local-install-entry.ps1)，覆盖 `local-firewall.ps1` 决策矩阵、激活后/启动前执行顺序、`Auto` 降级告警与 `Apply` 严格失败边界。
- **明确非目标**：
  - 不修改正式发布安装器 [install.ps1](../../../../install.ps1) 的默认行为（仍保持不自动改写防火墙）。
  - 不放宽防火墙规则到全端口、任意程序或公网地址范围。
  - 不处理第三方杀毒软件自建防火墙驱动的拦截规则。
- **依赖和待验证假设**：
  - Windows 防火墙只读查询（`Get-NetFirewallRule` / `Get-NetFirewallPortFilter` / `Get-NetFirewallAddressFilter` / `Get-NetFirewallApplicationFilter`）在标准非管理员用户下可用。
  - 真实双机提权同步与配对验收需用户在两台 Windows 设备上拉取并运行 `install-local.cmd` 完成。
- **验收用例及预期可见结果**：
  1. 存在针对当前 `asterhand.exe` 的 `Block | Private` 规则时，执行 `configure-firewall.ps1 -Check` 返回非零；执行 `install-local.cmd`（或 `configure-firewall.ps1`）提权后，规则更新为当前版本 `Allow | Any` 且冲突 `Block` 规则被清除，再次运行 `install-local.cmd`（源码未变）不弹 UAC。
  2. 两台已安装 Tailscale 的 Windows 机器各自执行 `install-local.cmd` 后，TCP `17433` 双向可达，Asterhand 配对与跨节点聊天正常。
  3. 未安装 Tailscale 或显式传入 `-SkipTailscale` / `-Firewall Skip` 时，`install-local` 不触发防火墙修改或 UAC。

## 实施与文档同步

- **实施步骤**：
  1. 编写本计划并同步安装域文档（`requirements.md`、`design.md`、`quickstart.md`、`scripts/README.md`、`packaging/README.md`、`roadmap.md`、`docs/README.md`）。
  2. 升级 `packaging/configure-firewall.ps1`，新增 `scripts/local-firewall.ps1` 并接入 `scripts/install-local.ps1`。
  3. 新增 `scripts/test-configure-firewall.ps1` 并扩展 `scripts/test-local-install-entry.ps1`。
  4. 运行 PowerShell 5.1 与 PowerShell 7 回归测试及本机只读 `-Check` 验证。
- **必须更新的领域文档及实质内容**：
  - [安装与环境需求](../../../installation/requirements.md)：新增 `INST-39`。
  - [安装与环境设计](../../../installation/design.md)：更新 `configure-firewall.ps1` 幂等检查、冲突 `Block` 规则清理与 `install-local.ps1` 的 `-Firewall` 启动前同步设计。
  - [首版安装与验收指南](../../../installation/quickstart.md)：更新 `install-local.cmd` 自动防火墙同步与 `configure-firewall.ps1` 冲突清理说明。
  - [构建脚本指南](../../../../scripts/README.md)：记录 `install-local.ps1 -Firewall` 参数与 `test-configure-firewall.ps1` 测试入口。
  - [发布与依赖说明](../../../../packaging/README.md)：更新 `configure-firewall.ps1` 能力边界。
  - [开发路线图](../../roadmap.md)与[文档导航](../../../README.md)：登记本功能计划。
- **契约、配置、安装、测试和用户说明变化**：
  - `packaging/configure-firewall.ps1` 新增 `-NoPrompt`、`-Check` 可选参数，默认交互行为保持兼容。
  - `scripts/install-local.ps1` 新增 `-Firewall Auto|Apply|Skip` 参数并在 `timings.json` 记录防火墙同步状态。
  - 正式 `install.ps1` 契约不变。
- **日常操作的人类入口、公共操作、CLI/MCP 与等价测试**：不涉及运行期日常业务操作；Windows 防火墙规则修改属于管理员级系统安全配置，按[自动化覆盖清单](../../../automation/coverage.md)归属人工确认边界，不新增运行期 CLI/MCP 工具。

## 规模与拆分评估

- **新增或修改后达到 800 物理行的手写文件、职责评估及结论**：无；本次涉及脚本均低于 450 行，辅助逻辑拆分为独立 `scripts/local-firewall.ps1`，保持窄职责。
- **超限文件 / 函数及物理行数**：无。
- **内聚性、拆分理由和安全性**：将 Tailscale 检测、防火墙计划解析与调用封装在 `scripts/local-firewall.ps1`，与 `scripts/local-detached-launch.ps1` 保持相同组织模式，便于在 `test-local-install-entry.ps1` 中隔离单测与 stub 验证。
- **用户确认记录与获准范围**：未触发超限拆分。
- **例外理由或后续处理**：无。

## 验证与维护

- **仓库测试入口、复现方法和预期结果**：
  - `powershell.exe -NoProfile -ExecutionPolicy Bypass -File ./scripts/test-configure-firewall.ps1 -OutputDirectory ./out/firewall-check-ps51`（Windows PowerShell 5.1，预期全部检查 passed，不改宿主机防火墙）。
  - `pwsh.exe -NoProfile -File ./scripts/test-configure-firewall.ps1 -OutputDirectory ./out/firewall-check-ps7`（PowerShell 7，预期全部检查 passed）。
  - `pwsh.exe -NoProfile -File ./scripts/test-local-install-entry.ps1 -OutputDirectory ./out/local-entry-check`（预期包含防火墙决策、启动前顺序、`Auto` 降级与 `Apply` 严格失败在内的全部检查 passed）。
- **前置环境和未覆盖平台**：仅适用 Windows x64（PowerShell 5.1 / 7）；Linux/macOS 不适用 Windows 防火墙脚本。真实 UAC 提权写入规则与双机配对属于人工真机验收，不在自动化回归中改写宿主机防火墙。
- **相关功能与领域文档链接**：
  - [安装与环境需求](../../../installation/requirements.md)
  - [安装与环境设计](../../../installation/design.md)
  - [Harness Worktree 与脱离启动](../harness-worktree-and-detached-local-install/plan.md)
  - [可选跨节点联网与非阻塞 Tailscale](../optional-peer-networking/plan.md)
- **当前能力边界及后续工作**：若用户环境中启用了第三方安全软件接管防火墙（非 Windows Defender Firewall），仍需在对应安全软件中放行 TCP `17433`。
