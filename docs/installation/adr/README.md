# 决策记录

本目录只记录本领域决策；当前有效行为见 [requirements](../requirements.md) 和 [design](../design.md)。

- [001-bootstrap-and-setup — 薄引导与能力化环境准备](001-bootstrap-and-setup.md)
- [002-release-and-install-boundary — 版本化发布与安装配置分离](002-release-and-install-boundary.md)
- [003-stable-installer-entry — 固定安装入口与版本解析](003-stable-installer-entry.md)
- [004-desktop-launcher-and-tray — 固定桌面入口与节点内置托盘](004-desktop-launcher-and-tray.md)
- [005-explicit-install-lifecycle — 显式停止与安装后启动](005-explicit-install-lifecycle.md)
- [006-global-hotkey-input-surface — 全局快捷键与独立输入宿主](006-global-hotkey-input-surface.md)
- [007-quick-input-process-isolation — 独立非提权宿主与主进程草稿](007-quick-input-process-isolation.md)（替代 006 的进程内宿主及权限处理）
- [008-chat-window-desktop-presence — 聊天窗口的桌面入口与原生移动](008-chat-window-desktop-presence.md)（失焦保持显示，系统入口和显式隐藏）
- [009-fast-local-install — 本地目录候选与固定运行时复用](009-fast-local-install.md)（替代 005 的本地完整 ZIP 要求，保留安全激活）
- [010-command-completion-notifications — 本地命令使用独立桌面通知展示器](010-command-completion-notifications.md)
- [011-runtime-login-autostart — 运行期登录后自动启动与跨平台拓展边界](011-runtime-login-autostart.md)
- [012-interactive-screen-capture — 截图、编辑和贴图的非提权宿主模式](012-interactive-screen-capture.md)
- [013-capture-editor-reuse — 复用截图窗口和 WebView2，每次重新取景](013-capture-editor-reuse.md)（替代 012 的空闲退出约定）
- [014-hdr-screen-capture — 在截图宿主中完成 HDR 到 SDR 的映射](014-hdr-screen-capture.md)
- [015-local-screen-recorder — 截图宿主控制独立的本地录制进程](015-local-screen-recorder.md)
- [016-installed-version-retention — 安装成功后保留最近三个版本及在用版本](016-installed-version-retention.md)
- [017-management-host-process-and-activation — 独立非提权管理宿主、类型化管道协议与单实例激活](017-management-host-process-and-activation.md)

新增决策使用 [ADR 模板](../../development/templates/adr.md)。历史决定通过新 ADR 替代，不改写历史理由。
