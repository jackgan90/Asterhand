# 快捷输入前台激活诊断

## 范围

为 Windows 快捷输入的首次呼出和后续激活记录诊断，覆盖 [INST-28](../../../installation/requirements.md) 和 [WEB-CHAT-03](../../../web/requirements.md)。[快捷输入宿主设计](../../../installation/design.md#快捷输入宿主)定义日志归属和 IPC 边界。窗口沿用现有显隐、任务栏和失焦策略。

## 设计

- 主进程按宿主 `session` 和 `request` 记录前台授权、转发结果与当时的前台窗口和输入时钟。UI 宿主用同一请求编号回传收包时间、首次显示标记和各阶段窗口状态。
- UI 线程记录定位、显示、前台调用返回值及窗口激活事件。呼出后约一秒追加一次采样，检查前台窗口和聊天窗口中心命中的根窗口及其置顶属性。采样受请求生命周期约束，后续请求或窗口关闭会结束旧采样。
- 诊断通过已有日志出口读取。采集仅针对窗口元数据，日志权限与既有节点日志一致。无新增日常业务操作或自动化入口。

## 验收与验证

- 同一次呼出的授权、宿主收包与窗口采样可按 `session` 和 `request` 查询。授权拒绝、宿主激活返回失败、短暂激活后失焦、中心被置顶窗口覆盖均有不同的记录。
- IPC 只接受来自宿主的有界诊断，输入宿主中的普通窗口继续使用原有前台激活和失焦策略。
- 运行 `go test ./internal/quickinput/... ./internal/desktop` 和 `go vet ./internal/quickinput/... ./internal/desktop`。实机可参照[故障排查](../../../installation/quickstart.md#快捷输入窗口出现在其他应用后面)核对日志，现有[快捷键焦点验证](../quick-input-shortcut-focus/plan.md#验收与验证)覆盖窗口交互行为。
