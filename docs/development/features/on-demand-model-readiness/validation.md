# 按需模型配置验证

## 前置条件

Windows，使用[依赖清单](../../../../packaging/dependencies.json)固定的 Go、Node.js 和 OpenClaw。普通回归使用临时节点、合成凭据和受控执行器，不读取生产凭据或修改安装。Windows 私有目录 ACL、链接及子进程测试需要正常用户权限。

## 自动化入口

```powershell
go test ./...
go vet ./...
go build -o ./out/on-demand-model-readiness/ ./cmd/asterhand ./cmd/asterhand-launcher ./cmd/asterhand-input-host
$uiTests = Get-ChildItem -LiteralPath tests -Filter '*.test.mjs' -File
node --test $uiTests.FullName
```

| 契约 | 测试入口与断言 |
|---|---|
| 基础节点启动 | [应用测试](../../../../internal/app/model_readiness_test.go)：无 key、无目录启动，健康、设置、诊断和节点查询可用；不创建运行目录 |
| 直接执行与源证据失效 | 同上：从未 probe 也可使用已配置的本机聊天；旧 bundle 诊断过期但本地能力有效；仅显式测试调用 probe |
| 配置判断 | [能力测试](../../../../internal/executor/availability_test.go)：缺失/空/不可读凭据、缺宿主/入口、provider 版本漂移和未知选择；聊天不依赖诊断工具；状态检查不执行进程 |
| 旧接口退役 | [节点集成](../../../../internal/app/integration_test.go)验证旧路由与远端任务地址均不可用 |
| 诊断与设置 | [诊断测试](../../../../internal/config/diagnostic_test.go)、[设置测试](../../../../internal/app/settings_readiness_test.go)：旧配置迁移、失败持久化、过期、元数据保留及有效配置失效 |
| 前端与桌面 | [交互测试](../../../../tests/web-interactions.test.mjs)、[模型设置](../../../../tests/web-node-settings.test.mjs)、[桌面状态测试](../../../../internal/desktop/status_test.go)：直接进入主页、保存不要求 probe、托盘节点状态 |

## 锁定原生运行时

已准备固定版本依赖时，以本地模型 fixture 检查聊天发送与无凭据历史：

```powershell
$env:ASTERHAND_CHAT_RUNTIME = '1'
$env:ASTERHAND_CHAT_NODE = '<固定 Node.js 目录>/node.exe'
$env:ASTERHAND_CHAT_ENTRY = '<固定运行时目录>/node_modules/openclaw/openclaw.mjs'
go test ./internal/executor -run 'TestNativeConversation(SendBeforeReply|ReadOnlyAdapter)$' -count=1 -v
```

路径指向依赖准备入口生成的固定版本文件；不要指向另一个滚动安装。只读适配器用例先以合成 key 检查真实包的 `ConfiguredCapabilities` 和 `Describe`，确认聊天可用、无诊断插件只限制 probe、不产生诊断成功或运行目录，然后删除 key 验证只读历史。这样覆盖实际 OpenClaw 较大的包描述，避免小型 fixture 掩盖读取上限问题。包元数据检查每文件最多 512 KiB，超限、截断与尾部多余 JSON 有独立测试。发送测试使用受控本地模型，包含真实 Gateway/bridge；不代表 DeepSeek 在线服务或实体双机验收。原生发送支持边界同时见[本机聊天验证](../local-node-chat/validation.md)。

## 人工验收与支持边界

本机聊天使用已通过用户验收。以下保留全新节点、设置和双机等独立场景的复验步骤，不以日常聊天验收替代专项覆盖。

1. 在隔离节点不配置 key，启动并打开主页、设置、历史；节点正常运行且不会自动弹模型设置。
2. 填写有效模型配置后直接发送聊天。确认没有先行模型工具测试；真实调用的鉴权、额度或网络失败应显示在该请求上。
3. 仅更新应用源码并安装，确认旧诊断过期，已配置功能继续可用。显式测试仍可运行并展示结果，退出时可取消。
4. 配对成功后从 A 联系 B 的助手，确认由 B 的模型配置决定能否回复。缺少模型配置时应能在 B 本机修复并重新发送。

自动化覆盖隔离实例与受控运行时；真实 API、实体双机、安装升级、物理托盘/快捷键和多屏环境仍需对应人工验收。发布验证保留 [verify-live.ps1](../../../../scripts/verify-live.ps1) 的显式 probe。
