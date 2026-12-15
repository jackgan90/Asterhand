# 任务可靠性与配置保留验证

| 行为 | 源码入口 | 预期结果 |
|---|---|---|
| 旧任务退役 | [存储升级](../../../../internal/store/store_test.go)、[节点集成](../../../../internal/app/integration_test.go) | 清理旧队列和回执，旧接口无法再启动执行。当前边界见[退役计划](../retire-job-service/plan.md) |
| 显式与自动运行时路径 | [发现测试](../../../../internal/executor/discovery_test.go) | 显式路径保留，自动路径按包迁移 |
| 就绪摘要 | [执行器契约](../../../../internal/executor/contract_test.go) | 旧或失效摘要要求重新验证 |

按 [基础检查](../windows-assistant/validation.md) 运行测试，并按 [安装升级流程](../../../../packaging/upgrade.md) 验证身份、凭据字节、配置和数据保留。故障测试使用隔离数据库/进程；不操作真实任务或复制真实凭据。
