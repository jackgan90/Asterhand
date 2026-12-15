Go 服务由 `app` 组装。`peer` 和 `network` 负责节点间通信，`conversation` 管理会话与回信，`executor` 对接助手运行时，`localcommands` 和 `workers` 管理独立的后台工作。权限和文件操作在 Go 服务中校验，模型通过受认证的回调提出工具请求。测试与对应包相邻。

`launch` 负责安装记录验证、只读状态探测、串行启动与启动失败诊断。`desktop` 负责原生系统托盘、打开本机入口、消息循环和图标资源。退出时，`app` 停止接收新请求，关闭监听，等待各服务收尾后关闭数据库。相关设计见[桌面生命周期计划](../docs/development/features/windows-desktop-lifecycle/plan.md)。
