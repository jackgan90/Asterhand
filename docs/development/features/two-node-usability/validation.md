# 双节点交互与连接同步验证

## 自动化覆盖

| 行为 | 仓库测试入口 | 预期结果 |
|---|---|---|
| 名称/网络设置与就绪 | [就绪测试](../../../../internal/app/settings_readiness_test.go) | 名称变化保持 probe，模型配置变化失效 |
| 身份绑定的元数据更新 | [元数据测试](../../../../internal/app/peer_metadata_test.go) | 地址更新保持原信任，伪造、撤销与不可达地址拒绝 |
| 有界慢连接 | [延迟测试](../../../../internal/app/peer_latency_test.go) | 2.2 秒信息响应与 6 秒元数据回查成功，超出预算失败 |
| 浏览器模块 MIME | [静态资源测试](../../../../internal/app/web_assets_test.go) | 即使系统将 .mjs 关联为 text/plain，GET/HEAD 仍返回 JavaScript 类型及 nosniff |
| 设备管理主页 | [Web 交互测试](../../../../tests/web-interactions.test.mjs) | 不再查询旧文件任务或发件箱 |

运行命令见 [测试指南](../../../../tests/README.md)。

## 真实浏览器与双设备

按 [安装与升级指南](../../../installation/quickstart.md#已有节点升级) 配置两个独立 Windows 节点。核对双方的六位数字后配对。分别联系对方助手，检查权限和会话隔离。

仅修改名称应保持模型就绪，另一端在后续同步周期显示新名称；模型、凭据或运行时变化使旧检查失效，可按需运行诊断。检查浏览器模块响应类型和控制台错误。

完整离线、问答和重启规程见 [人工验收](../../../testing/acceptance.md)。自动化 fixture 和真机验收分别判断，平台支持见 [支持矩阵](../../../testing/platforms.md)。
