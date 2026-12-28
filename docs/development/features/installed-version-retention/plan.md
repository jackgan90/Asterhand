# Windows 安装版本保留

## 目标与设计

落实 [INST-25、INST-26、INST-40](../../../installation/requirements.md)，按[安装设计](../../../installation/design.md)和 [ADR-016](../../../installation/adr/016-installed-version-retention.md)限制历史应用目录增长。只处理成功安装后的程序文件，不操作用户数据、缓存、防火墙规则和共享运行时。安装维护不新增业务 API。

清理预检以独占共享的 `DELETE | FILE_READ_ATTRIBUTES`（`0x00010080`，搭配 `FILE_FLAG_OPEN_REPARSE_POINT`）打开待删文件并核对 `FileStandardInfo.numberOfLinks == 1`，避免申请 `GENERIC_READ` 触发 Windows Defender 等实时杀毒驱动逐文件扫描内容，同时保持与原方案一致的共享占用拦截、只读属性保护和删除权限前置校验。清理过程在 5 秒内完成时保持静默（仅输出最终汇总），超过 5 秒后首次、之后每 10 秒输出一行包含当前版本序号、阶段（`checking`/`removing`）、已处理文件数和已用时间的低频进度提示，时钟跳跃不补发刷屏。

## 验收与验证

正式安装、本地 Fast 及 Full 安装均在激活和所需验证成功后执行清理。验证安装锁竞争、无效记录、进程核对失败、最近三版之外的活动版本、已连接的进程、独占读锁及最大共享权限（`ReadWrite, Delete`）下的读/写占用、只读许可文件、外部硬链接、未知目录、运行时联接，以及可控时钟下的短耗时静默、节流间隔、时钟跳跃无突增和默认 `Write-Host` 进度输出。旧进程退出或占用释放后下次清理可回收对应版本。验证失败的安装不得触发清理。

本地入口在调用正式安装器前保存本次选定的开发工具路径，启动回调显式传给启动函数。回调由另一个 PowerShell 脚本执行，不能依赖其 `$script:` 作用域保存调用方的状态。验证时清除 `ASTERHAND_DEV_TOOL`，让真实的启动命令使用缓存中的工具，并验证启动失败时不会触发清理。

在 Windows 使用 PowerShell 7 和 Windows PowerShell 5.1 分别运行 [test-install-retention.ps1](../../../../scripts/test-install-retention.ps1)，以 `-OutputDirectory` 指定不同的新目录。另用 PowerShell 7 运行 [test-local-install-entry.ps1](../../../../scripts/test-local-install-entry.ps1) 和 [test-fast-local-install.ps1](../../../../scripts/test-fast-local-install.ps1)，同样传入各自的新输出目录。测试隔离构造安装根和进程，不更改用户桌面或真实安装。

在已具备 VC++ 和 WebView2 运行库的 Windows 上，使用 [test-install-lifecycle.ps1](../../../../scripts/test-install-lifecycle.ps1) 的 `-PackageDirectory` 指向含完整 ZIP 与清单的发布包目录，`-OutputDirectory` 指向新目录。验证失败安装不清理、成功升级保留最近三版和既有用户数据。

## 文件规模

[install.ps1](../../../../install.ps1) 当前 1266 行（超过 1000 行软上限）。固定安装入口须支持 Windows PowerShell 5.1 在内存中执行单个下载脚本，不能假设仓库、相邻模块或新版本包内的清理助手可用；另下载脚本会引入独立的验证与版本绑定要求，因此无法安全拆分为多文件。保留单文件，在独立函数内隔离归属校验、占用识别与文件清理（`Remove-RetiredInstallVersion` 31 行、`Invoke-InstallVersionRetention` 68 行），用单独测试脚本覆盖。若将来发布经验证的安装器模块包，再评估按职责拆出。

`Initialize-InstallNative` 当前 184 行，包含一段内嵌 C# 类型定义，按脚本物理行统计超过 100 行。保留一次 `Add-Type` 编译以共享同一套 Windows 句柄声明与进度节流类 `VisitProgress`，目录固定、文件独占检查、树遍历和进度计步各自由独立的短方法实现，PowerShell 只负责加载类型。
