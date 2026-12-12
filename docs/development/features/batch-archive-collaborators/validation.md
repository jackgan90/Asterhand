# 编程协作者批量归档验证

## 前提与自动回归

在仓库根目录执行，使用锁定测试依赖；所有自动化测试均运行在隔离临时目录与 stub/内存适配器上，不连接正式节点，不调用真实外部模型，也不操作用户已有会话或进程。

```powershell
node scripts/sync-i18n.mjs --check
pwsh -NoProfile -File scripts/check-i18n.ps1
node --test tests/workers-selection.test.mjs tests/workers-batch-archive.test.mjs tests/workers-panel.test.mjs tests/workers-timeline.test.mjs tests/workers-turn-detail.test.mjs tests/automation-coverage.test.mjs tests/i18n-guard.test.mjs
go test ./internal/app -run 'TestWorkerBatchClose|TestAutomationCoverage|TestWebModulesUseExecutableMIMEWithNoSniff' -count=1
go test ./internal/workers -count=1
go vet ./...
go build -o ./out/batch-archive-validation/asterhand.exe ./cmd/asterhand
```

- [选择模块测试](../../../../tests/workers-selection.test.mjs)：默认隐藏、仅 `idle` 项可选与全选/半选、取消确认、70 项 32+32+6 分块、部分失败（`worker_busy`）本地化与 DOM 节点稳定、传输中断停块与「核对原请求」按钮原 `operation_id` 重试、`operation_expired`/`result_unknown` 本地化、语言切换保态及 `stop()` 清理。
- [面板联动测试](../../../../tests/workers-batch-archive.test.mjs)：真实 `workersPanel` 下勾选不切换右侧详情、点击卡片切换详情、批量归档后同步更新列表与右侧选中项、服务端已归档但响应丢失后通过「核对原请求」按原 `operation_id` 对账、旧列表请求逆序返回不恢复已归档项、轮询状态变化从 `idle` 转为 `running` 自动取消勾选并保持管理模式、提交期间拦截关闭按钮与弹窗 `cancel`、关闭窗口退出管理并清空勾选。
- [轮次详情与滚动容器测试](../../../../tests/workers-turn-detail.test.mjs)：验证 `.workers-list`、`.workers-archive-results` 等外层滚动容器保留 `overscroll-behavior: contain` 隔离。
- [Go HTTP 与等价测试](../../../../internal/app/workers_batch_close_test.go)：真实 `workers.Service` + `stubWorkerAdapter`，验证混合空闲与运行中协作者的部分成功收据、重复请求原身份幂等重放、`notifyWorkers()` 通知、Auth/CSRF/Origin/405 守卫、1–32/去重/空白/非法 `operation_id`/未知字段/尾随正文原子预检零副作用，以及 `batches_submit`（`workers_close`）+ `batches_get` 作用域隔离与等价结果。

## 人工验收指南

在真实启动的节点浏览器页面完成：

1. 打开「编程协作者」，确认顶部右侧「管理」为普通描边按钮，左侧默认不显示复选框、全选条与结果区，列表与右侧详情顶部对齐。
2. 点击「管理」，确认按钮高亮为「完成」，左侧出现「全选空闲协作者 / 已选 0 项 / 归档所选」；存在运行中或待核对协作者时确认其复选框置灰不可选且不计入全选；勾选空闲协作者时确认右侧详情不随之跳转。
3. 点击「归档所选」先点取消，确认不发起归档且勾选保留；再次确认归档，确认成功项移出活跃列表、不留成功提示，勾选「显示已归档」后已归档项显示为「已归档」且复选框不可选。
4. 切换中英文确认管理按钮、全选、计数、错误与提示均即时切换且勾选保留；点击「完成」或关闭重开弹窗后确认退出管理且勾选清空。
