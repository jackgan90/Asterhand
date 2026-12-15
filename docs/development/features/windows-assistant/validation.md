# Windows 跨节点助手验证方法

## 前提与入口

使用 [依赖清单](../../../../packaging/dependencies.json) 中的 Go、Node、OpenClaw 和模型插件版本。普通 Go/JS 测试不需要真实模型凭据；Windows 权限与进程测试需当前用户可创建私有目录和子进程。

基础命令：

~~~powershell
go test -count=1 -timeout=120s ./cmd/... ./internal/... ./packaging/... ./web/...
go vet ./cmd/... ./internal/... ./packaging/... ./web/...
node --test tests/plugin-contract.test.mjs tests/web-state.test.mjs
~~~

从仓库根运行；明确产品源码目录可避免遍历构建产物。

## 行为覆盖

| 行为 | 仓库测试入口 |
|---|---|
| 持久化、幂等与原子事务 | [存储测试](../../../../internal/store/store_test.go)、[操作回执](../../../../internal/store/operations_test.go) |
| 文件创建、回读、权限边界 | [文件工具测试](../../../../internal/workspace/service_windows_test.go) |
| 双端配对与旧任务退役 | [节点集成](../../../../internal/app/integration_test.go) |
| 配对、固定证书、撤销 | [节点信任测试](../../../../internal/peer/peer_test.go) |
| Windows 进程树清理 | [进程测试](../../../../internal/executor/process_windows_test.go) |
| 设备管理 | [Web 交互测试](../../../../tests/web-interactions.test.mjs) |

真实模型验证由 [模型检查脚本](../../../../scripts/verify-live.ps1) 执行一次无副作用 probe，会调用计费模型。安装验证由 [安装脚本测试](../../../../scripts/test-install.ps1) 执行，命令和参数见 [依赖维护](../../../../packaging/upgrade.md)。

物理双节点操作使用 [人工验收规程](../../../testing/acceptance.md)，检查配对、会话、工具授权与实际结果。FakeExecutor、交叉编译、单机多实例不能替代真实设备测试，未验证平台见 [支持范围](../../../testing/platforms.md)。
