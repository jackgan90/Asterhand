# 本地安装的桌面作业识别

## 目标与边界

修复 Windows 桌面双击 `install-local.cmd` 时，节点已就绪但启动检查将桌面共享作业判作安装失败的问题。对应 C04、[INST-25、INST-30、INST-37](../../../installation/requirements.md)。涉及[本地安装设计](../../../installation/design.md)与[脚本入口](../../../../scripts/README.md#本地一键安装)。属于开发安装工具的验证修正，按[自动化覆盖范围](../../../automation/coverage.md)不增加日常 CLI/MCP 操作。

保留现有启动方式、安装锁、激活和清理顺序。正式安装器、桌面启动器、节点进程、数据目录和防火墙规则不变。沿用现有 Windows API 和锁定的 Go 依赖。

本次修改的手写文件均低于 800 行。Windows 进程识别留在平台实现，通用启动逻辑处理验收结果，PowerShell 负责传递选择来源与展示结果。

## 设计与验收

- 处于 Job 的调用方仍在桌面可用时通过 Explorer 启动。仅当默认 Auto 选择脱离启动且发现节点仍在当前 Job 时，补查本机桌面入口。显式 Detached 保持严格。
- 需要同时确认当前桌面 Shell → 系统 cmd.exe → 调用方 pwsh.exe → 校验工具的直接父子关系、创建时间顺序、安装窗口与调用方同属校验工具可见的 Job，以及该 Job 的限制可读且未设置关闭时终止。桌面 Shell 自身可以处于其他 Job。证据缺失或来自 Codex 等其他进程链时保持同 Job 失败。不得仅按最内层标志、可执行文件名或环境变量放行。
- 命中桌面情形时报告 `desktop_job`，仍须通过进程身份、健康、认证与源码摘要校验。脱离核对不可用时沿用摘要通过后告警的规则。真正的启动错误或版本不符仍阻止安装成功和版本清理。

## 验证

Windows x64、PowerShell 7 和仓库支持的 Go 工具链下，在仓库根目录运行以下命令。PowerShell 用未占用的输出目录。

~~~powershell
go test -count=1 ./internal/devtool ./cmd/asterhand-dev
go vet ./internal/devtool ./cmd/asterhand-dev
pwsh -NoProfile -File ./scripts/test-local-install-entry.ps1 -OutputDirectory ./out/test-desktop-entry
pwsh -NoProfile -File ./scripts/test-fast-local-install.ps1 -OutputDirectory ./out/test-desktop-fast
~~~

[Go 启动测试](../../../../internal/devtool/launch_test.go)覆盖共享作业与强制脱离、源码不符和实际 HTTP 核验。[Windows 作业测试](../../../../internal/devtool/launch_windows_test.go)覆盖父进程来源、受管作业和静默脱离。[入口测试](../../../../scripts/test-local-install-entry.ps1)检查参数转发、锁和失败时的清理边界。

交互桌面验收使用独立测试安装和数据目录，分别从 Explorer 双击与 Codex 受管环境启动。在共享桌面 Job 上应完成源码核对，关闭安装窗口后节点继续响应。Codex 下确认仍经 Explorer 启动，退出宿主后节点存活。自动化夹具不代替真实节点验收。
