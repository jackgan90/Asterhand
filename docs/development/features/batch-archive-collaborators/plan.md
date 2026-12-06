# 编程协作者批量归档

## 范围与需求

Web「编程协作者」面板顶部工具栏右侧在「显示已归档」旁提供「管理」按钮，默认隐藏复选框、全选与批量归档结果区；点击「管理」进入多选模式并切换为高亮的「完成」，点击「完成」或关闭面板退出管理并清空勾选。管理模式下仅允许选中处于 `idle`（空闲）状态的协作者，全选覆盖当前列表中全部空闲协作者；确认后按最多 32 项顺序分块调用同源批量归档接口，支持任意数量多选与逐项失败反馈。关联 `WEB-HARNESS-07`、`AUTO-02/03/12/13/15/24`；涉及执行器（Worker 服务）、Web 和自动化领域。

## 设计

- **工具栏与默认布局**：`#workers-manage` 位于 `#coding-workers` 顶部工具栏右侧（与「显示已归档」、刷新图标同行），非管理态为普通描边（`secondary`），进入管理态高亮为主按钮并改为「完成」。左侧栏非管理态不显示多选栏、复选框或结果区，保持左右栏顶对齐和原卡片宽度。
- **可选规则与模式隔离**：仅 `state === "idle"` 的协作者复选框可用并计入全选及已选计数；`running`、`reconciliation_required`、`closed` 状态复选框置灰禁用且不可勾选，无空闲协作者时全选禁用。勾选复选框不切换右侧当前查看的协作者；后台轮询或切换「显示已归档」保持管理模式并同步清理已不再空闲或已移除项的勾选。语言切换保留管理态、勾选与结果；提交期间锁定「完成」、刷新、「显示已归档」、左侧点击及关闭弹窗。
- **同源批量接口与 CLI/MCP 等价**：
  - Web 专用同源适配接口 `POST /api/workers/close-batch`（位于 [workers_batch_close.go](../../../../internal/app/workers_batch_close.go)，经 `/api/workers/*` 复用原 Host、登录 Cookie、Origin 与 CSRF 校验）：严格校验 1–32 个去重 `worker_id` 与合法 `operation_id`（拒绝未知字段与尾随正文），逐项经 `DispatchHuman` 调用公共 `workers_close`，返回逐项 `automation.Response` 收据。
  - 公共 `workers_close` 启用 `Batch: true` 并于成功关闭后触发 `notifyWorkers()`，CLI/MCP 可通过 `workers_list` + `batches_submit`（指定 `on_error: "continue"` 组合 `workers_close`；若仅需遇错即停可省略 `on_error`）+ `batches_get` 实现完全等价的批量归档（受管 Harness 需同时启用 `general` 与 `collab` 工具集以组合 `batches_*` 与 `workers_*`；`workers_create` 保持不支持批处理不变）。
- **分块、失败与待确认恢复**：前端以独立 [workers-selection.mjs](../../../../web/workers-selection.mjs) 管理选择与提交状态，按最多 32 项顺序分块发送；成功项立即移出勾选（未勾选「显示已归档」时同步移出列表，否则转为已归档且不可再选），全部成功不留提示；被服务端拒绝项（如并发转为运行中返回 `worker_busy`、`reconciliation_required` 或过期返回 `operation_expired`）清除操作身份并在底部 `#workers-archive-results` 原位展示本地化错误，不回滚成功项；传输中断立即停止后续块，在途块标为结果待确认并在结果区提供「核对原请求」按钮（保留原 `operation_id` 与名称，即使协作者已归档移出活跃列表仍可直接核对），后续未发送块标为尚未提交并保持勾选。列表刷新维护请求代次 `listSeq`，归档或新刷新立即作废在途旧快照。

## 验收与验证

前端行为与面板联动测试覆盖默认隐藏、仅空闲项可选、全选/半选、取消确认、超过 32 项分块、部分失败与本地化错误、网络中断停止后续块与原 `operation_id` 重试、轮询状态同步、语言切换与提交锁关闭拦截。Go HTTP 与自动化等价测试覆盖登录/Origin/CSRF 校验、方法校验、1–32 条目/去重/未知字段/尾随正文原子预检、部分失败与同身份幂等重放、`notifyWorkers()` 通知，以及 `batches_submit` + `workers_close` + `batches_get` 权限与业务等价。同步运行国际化、模块闭包、覆盖契约、`go vet` 与构建检查；源码入口、复现命令与边界见[验证说明](validation.md)。

人工验收：打开「编程协作者」确认默认无复选框与批量栏；点击「管理」检查按钮高亮及仅空闲项可选；测试多选/全选/取消确认/批量归档、切换「显示已归档」与中英文语言、提交中关闭拦截以及「完成」/重开清零。

## 规模评估

新增与改动的手写生产文件均低于 1000 行；新增前端逻辑拆入独立模块 `web/workers-selection.mjs`，新增后端批量适配放入独立文件 `internal/app/workers_batch_close.go`，前端测试拆入 `tests/workers-selection.test.mjs` 与 `tests/workers-batch-archive.test.mjs`，避免向已超千行的 `tests/workers-panel.test.mjs` 继续追加。`workers-selection.mjs` 中 `workerSelection` 工厂与本地命令 `commandSelection` 一致，通过共享选择集合、未决操作身份映射与结果渲染状态保持在单模块内。

## 状态

已完成实现、工程验证（44 项前端回归/守卫、国际化守卫、Go 专项与自动化等价测试、`go vet` 及构建）、两轮独立 Codex 审查（含全部 P2 与遗留 P3 收尾修复）及本机安装部署后的用户验收。
