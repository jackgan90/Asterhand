# 平台与支持范围

本地命令完成通知首版仅实现 Windows Win32/WebView2 展示，公共队列与展示接口独立。macOS/Linux 返回 `unsupported`，不启动窗口，也不影响命令结果读取；公共测试和交叉编译不构成这两个平台的桌面验收。Windows 无交互桌面时展示不可用，执行和日志服务继续工作。

以下为当前助手的目标平台与验证方法。精确依赖由 [依赖清单](../../packaging/dependencies.json) 和 [运行时锁文件](../../packaging/runtime-lock.json) 管理，验证操作见 [测试指南](../../tests/README.md)。

| 平台或能力 | 支持与验证边界 |
|---|---|
| Windows x64 | 完整助手目标。普通工程测试与真实模型、PowerShell 5.1 安装升级分开验证 |
| 单机多实例 | Windows 上使用[开发脚本](../../scripts/dev-nodes.ps1)和回环网络验证配对与聊天 |
| 两台 Windows / Tailscale | 真实发现、访问控制与跨机故障按[人工验收](acceptance.md)独立记录 |
| Windows PowerShell 5.1 | 安装器最低版本；PowerShell 7 用于构建与依赖维护 |
| Windows 全局快捷输入 | 独立非提权宿主已实现，默认 Ctrl+Alt+J、两种主题；主进程保留已接受草稿，2026-10-26 本机用户验收通过。隐藏 CPU 预算保留 failed，其余权限配置、多屏/会话和干净 Runtime 新装边界见[隔离验证](../development/features/quick-input-process-isolation/validation.md) |
| Linux amd64 | 保留实验源码；当前发布注册表禁用，未提供正式安装附件，原生安装与权限未验证 |
| macOS | 基础 CLI 已交叉构建；快捷输入明确 unsupported，未原生构建/实测，发布注册表禁用 |
| 手机浏览器 | 已有响应式布局；远程认证访问及物理设备未验证 |
| 文件工具 | 本机工具、工作区与策略边界见[助手能力](../assistant/runtime-capabilities.md)。旧文件派单已退役 |
| 运行时恢复与审批 | 未提供原生 resume 或远端审批；未知执行状态进入人工对账 |

## 依赖职责

Go 只用于开发构建；SQLite 驱动编入程序。Windows 安装包包含 Node.js、OpenClaw、DeepSeek provider 与相应许可证。Microsoft VC++ x64 运行库缺失或版本不足时按固定清单补齐，并实际加载原生 Node 模块检查 DLL 依赖；Tailscale 为可选跨设备组件（默认安装跳过，显式 `-InstallTailscale` 且缺失时按固定清单引导安装，已有安装复用）。模型凭据在各节点设置页配置。

发布安装的自动化验证见 [公开下载工作流](../../.github/workflows/release-install-smoke.yml)。Windows 托管运行器从无 Asterhand/Tailscale 状态验证默认应用与运行库安装路径（确认未隐式安装 Tailscale），并隔离开发工具 PATH；其系统版本与检查结果写入工作流摘要。Windows 10/11 桌面全新安装、UAC、可选 Tailscale 安装和重启按人工规程验收。

其他模型选项、新 provider、其他 OS 或网络拓扑需要独立验证。交叉编译、单机多实例和用户接受分别记录；用户接受不会自动扩展支持矩阵。
