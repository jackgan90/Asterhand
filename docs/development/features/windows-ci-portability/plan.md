# Windows CI 的路径兼容与测试隔离

## 范围和约束

沿用 [TEST-01、TEST-02、TEST-03、TEST-06](../../../testing/requirements.md) 和 [DEV-02、DEV-04、DEV-11](../../requirements.md)。覆盖 Windows 文件路径、私有镜像目录、安装识别、沙箱、Worker、节点发现和工作区恢复测试。保持 CLI、MCP、持久化格式、发布门禁与手工验收范围不变。

## 设计

- [工作流依赖](../../design.md)使用原生 Node 24 的官方 Actions，保持只读权限、触发事件、工具链、检查命令和超时不变。

- 同一目录的 8.3 名和长名应得到一致的安装识别、目录归属和策略判定。仅展开已有目录的名字，保留联接路径检查、工作区内部别名拒绝及逐级句柄验证。
- 新建私有镜像时明确指定当前用户为所有者。打开旧目录仍按实际所有者和重解析点检查，拒绝异主目录。
- 发现测试控制候选设备来源，写锁测试固定假适配器对应的可执行文件。保留真实监听、HTTP、数据库、跨重启互斥、快捷方式互操作和中文路径读写测试。
- 工作区故障注入前检查每个准备步骤，在失败或断言中止时也要解除锁和恢复注入状态。
- [WEB-UX-08](../../../web/requirements.md) 要求操作控件的文字不可拖选。按[控件选择测试](../control-text-selection/plan.md)同时验证录屏的设备下拉框和播放速度控件。

## 验收

按[测试设计](../../../testing/design.md)在 Windows 运行 [CI](../../../../.github/workflows/ci.yml) 的完整命令，使用同一 NTFS 临时目录的长名和真实短名复测。确认同一工作区的文件可读写，保护目录拒绝、别名拒绝、联接替换拦截、所有者和 ACL 校验仍生效。没有 Tailscale 和 Codex 时也要执行监听和写锁断言。完整保留 Linux 交叉编译、Windows 原生构建和 CLI/MCP 实进程验证。

在仓库之外选择支持 8.3 名的用户临时目录，避免不同的临时项目继承同一个 Git 工作树。使用 PowerShell 分别在两个新进程中执行以下步骤。第一次使用 `$base.FullName`，第二次将 `$path` 换成 `$alias`。确认两种拼写确实不同，且测试日志中真实短名用例已执行。

```powershell
$base = New-Item -ItemType Directory -Force -Path (Join-Path ([IO.Path]::GetTempPath()) 'AsterhandCITest')
$alias = (New-Object -ComObject Scripting.FileSystemObject).GetFolder($base.FullName).ShortPath
if ($alias -eq $base.FullName) { throw 'NTFS alias required for this check' }
$path = $base.FullName
$env:TEMP = $env:TMP = $env:GOTMPDIR = $path
$env:ASTERHAND_CHAT_NODE = (Get-Command node).Source
$env:CGO_ENABLED = '0'
go test -count=1 ./...
```

关键回归覆盖[目录别名与联接](../../../../internal/platform/winfs/winfs_windows_test.go)、[受保护目录与授权](../../../../internal/platform/sandbox/short_path_windows_test.go)、[新建父目录与短名拒绝](../../../../internal/workspace/short_path_windows_test.go)和[中文快捷方式](../../../../internal/launch/unicode_windows_test.go)。在不支持生成短名的位置，需到启用 8.3 名的 NTFS 卷另行运行别名测试。
