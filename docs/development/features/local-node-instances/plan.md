# Windows 单机多节点开发环境

## 目标和范围

在一台开发机运行两个或三个独立 Asterhand 进程，验证真实配对、聊天及断线恢复。对应 R05、R06、C09、NODE-CHAT-01、INST-38、TEST-01。详见[安装需求](../../../installation/requirements.md)、[安装设计](../../../installation/design.md)、[节点设计](../../../node/design.md)、[测试设计](../../../testing/design.md)。

这是开发和验证入口。沿用[分层验证决策](../../../testing/adr/001-layered-validation.md)。普通用户安装、自动启动、全局快捷键和生产网络发现保持独立。单机共享 Windows 用户权限，需要验证设备身份和网络策略时依然使用两台独立设备。

## 设计与交付

- [开发脚本](../../../../scripts/dev-nodes.ps1)按组管理 A/B，可选 C。支持单独启动、停止、查看状态、打开 Web、重启。停止保留身份、会话、配置和配对，首次启动不导入任何个人凭据。每个实例可从自己的托盘菜单呼出聊天。无界面测试关闭托盘和快捷输入。
- 每组清单仅包含整数 `schema`（值为 1）、`count`（2 或 3）和 `base_port`。启动器和节点都拒绝未知或重复字段，起始端口范围为 1024 到 `65536 - 2 × count`。实例名、数据目录、Web 和 peer 地址按清单计算。各实例只绑定回环，在组内用清单替代 Tailscale 候选发现，执行同一套身份核验、授权和撤销流程。
- 启动器检查运行记录时间、进程路径和本机健康状态。PID 已复用时忽略旧记录，身份不确定时跳过该实例，处理完其他节点后汇总失败。启动前如发现损坏的运行记录，先确认节点服务锁空闲。启动轮询期间等新进程写入可验证的记录，启动超时只清理本次创建的未就绪进程，已运行的节点通过正常退出流程停止。
- 开发构建固定 Windows x64 和 Go 构建参数，结束或失败后恢复调用环境。复用当前源码的桌面构建前校验输入宿主版本、源码标识和二进制 SHA-256，校验失败重建。重新编译宿主后若源码变化或校验失败，撤销这次宿主构建记录。无界面构建可单独缓存主程序，显式复用运行中版本时若缺少有效输入宿主，只能使用无界面模式。
- 开发者可显式清理已停止组的旧构建。保留当前源码对应的构建和最近两份可验证构建，跳过含链接、额外文件、摘要不符或无法确认可独占的目录。保留节点数据和日志。
- 节点进程管理独立配置、证书、SQLite、工作区、OpenClaw 运行时状态和本机自动化管道。浏览器 Cookie 按实例区分。开发节点不管理用户级桌面图标、开机启动、MCP 注册或热键。不依赖已有安装即可验证配对，真实聊天需准备运行时并在目标节点本地配置模型。
- 该脚本仅负责本机测试进程生命周期，不新增产品日常业务操作。配对和权限设置按[自动化覆盖清单](../../../automation/coverage.md)保留人工操作。

## 编程协作者

按 EXEC-HARNESS-06、EXEC-DEV-01 和 WEB-DEV-01，A/B/C 各自在本机设置 Worker、写入许可和程序路径。保留全局快捷键和用户级 MCP 注册隔离。启用前检查同组其他节点已保存的开关，发现重复时告知节点名及可能共享登录和额度，允许取消或确认。确认不授予其他权限。

写入准入沿用[执行器设计](../../../executors/design.md)的工作树和路径判断，扩展到同组进程。并发启用、取消和确认、保存后重启、跨进程竞争、拒绝后重试、异常中断与核对、只读和独立工作树并行均需验证。测试组不控制组外程序。

## 验证

运行 `go test ./internal/devnodes` 检查两组端口上限、清单字段、永久锁错误和实例隔离。Windows 下的 [PowerShell 启动器测试](../../../../internal/devnodes/launcher_windows_test.go)使用独立临时目录和模拟构建，覆盖陈旧 PID、损坏记录恢复、额外字段、固定构建目标、中断后环境恢复、编译期间源码变化、输入宿主记录校验和旧构建清理，不会启动真实节点。运行 `go test ./internal/workers -run TestDevGroupWorkerCloseSync` 核对宽限期排空后仍能补写，以及最终同步失败时能收到错误。

按 INST-38 检查托盘首次呼出。交互模式启动后每个节点异步预热一个隐藏输入宿主。首次选择“打开聊天”就显示该节点的聊天窗口，启动本身不显示窗口，正式节点的全局热键仍可用。用 `go test ./internal/quickinput -run TestTrayOnly` 检查预热、首次点击、失败重试和退出。用 `-Headless` 启动时不创建输入宿主。

Windows 桌面验证先运行 `pwsh -NoProfile -File ./scripts/build-input-host.ps1 -OutputDirectory out/tray-host`。在单独的 PowerShell 会话中将 `ASTERHAND_INPUT_HOST_TEST_DIRECTORY` 设为 `out/tray-host` 的绝对路径，设置 `ASTERHAND_DESKTOP_TEST=1` 和 `ASTERHAND_CHAT_GATE=1`，再运行 `go test ./internal/quickinput -run '^TestTrayOnlyNative' -count=1 -v`。测试检查预热后的窗口处于隐藏状态，并在第一次打开时显示同一窗口且获得焦点。

Windows x64、PowerShell 7、仓库固定 Go 和 Node.js。执行 `go test ./internal/devnodes ./cmd/asterhand` 以及 `pwsh -NoProfile -File ./scripts/test-dev-nodes.ps1`。确认两个 PID、node_id 和端口不同，同一浏览器同时登录互不覆盖，脚本通过 CLI 的 `node_chat_read` 双向读取空会话列表，检查按方向禁用、恢复和撤销访问。单独重启后身份保持且另一节点可用。手工从两枚测试托盘图标打开各自的聊天，配对后发送请求、关闭发起方并重新连接，核实目标节点返回结果。启动与停止方法见[脚本指南](../../../../scripts/README.md)。

运行 `go test ./internal/harnesses ./internal/workers -run 'TestDevelopmentWorkerPolicy|TestDevGroupWorkerWriteLocks|TestDevWriteLocks'`。用[策略测试](../../../../internal/harnesses/development_test.go)检查确认期间同组开关变化、重载和 MCP 隔离。[双进程写锁测试](../../../../internal/workers/worktree_dev_test.go)使用独立数据库和可控适配器，验证竞争、进程中断、重启与人工核对。用 `pwsh -NoProfile -File ./scripts/test-dev-nodes.ps1 -Browser` 在 Windows 浏览器内确认同时启用仅有一方直接成功，另一方可取消或确认，写权限独立。真实编程客户端执行另按[人工验收](../../../testing/acceptance.md)验证。

## 规模与职责

Worker 的 `Close` 与 `adjudicateBreakpoint3` 分别约 130 行与 101 行。前者集中处理停机排空、最后一次占用状态同步和资源回收，保留单一的关闭错误汇总顺序，便于确认排空后的清理不会被超时分支跳过。后者按既定顺序核对上下文投递与停机结果。两者调用共用的锁同步或释放方法。

手写的 `internal/harnesses/service.go` 约 920 行。`UpdatePolicy` 约 130 行，保留策略校验、持久化、撤权和回调的事务顺序。开发组启用确认和隔离策略独立在 [development.go](../../../../internal/harnesses/development.go)，组内写锁由 [worktree_lock.go](../../../../internal/workers/worktree_lock.go) 维护。Web 设置控制器共享请求队列、局部表单状态和事件生命周期，确认框单独管理。词表按原有中英文单一索引维护，由脚本生成前端副本。多实例的编排、清单与托盘入口分别在开发脚本、开发实例包、快捷输入控制器中维护。
