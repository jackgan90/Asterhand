# 日常操作覆盖清单

## 桌面管理中心

[桌面管理中心](../development/features/desktop-management-center/plan.md)将原浏览器管理页迁移至独立非提权桌面窗口（`AsterhandManagementHost.exe`），并同步统一独立日志窗主题标题栏：

- **纯展示等价**：管理主窗与日志窗的自定义标题栏拖动、最小化/最大化/还原、窗口几何持久化、一级 Navigation Rail 折叠、分栏拖动、脚本图专注模式、切页草稿留存、关闭窗口脏检查、原生拖放浮层高亮、白名单打开数据/日志目录与 `files.pick` 属本机展示操作，不新增公共 CLI/MCP 操作，业务状态继续由本表既有公共操作等价读写。
- **独立日志窗口**　显示、拖动、最小化、还原、最大化与隐藏只改变本机窗口。日志页通过独立桥查询运行和输出，沿用原有单实例停止和按当时实例集合停止的业务操作。关闭窗口不会发出停止请求。见[日志桥校验](../../internal/logwindow/bridge_test.go)与[真实脚本回归](../../internal/quickinput/log_windows_test.go)。
- **桌面工作区**　标题栏的「打开聊天」通过 `window_action` 的 `open_chat` 动作调用节点原有的 `Input.Open()`。分栏、导航、专注模式和队列折叠属于显示偏好，沿用各领域的等价查询。异步确认后复核操作对象和修订，继续通过原有服务执行。工作区迁移未增加公共 CLI 或 MCP 操作。
- **业务与草稿等价**：桌面管理窗经类型化 `managementipc` 操作注册表复用与浏览器兼容页、CLI/MCP 同一套后端领域服务（含 1 MiB 单条命令与编辑器提交预算及命令分页摘要）；`editors.Broker` 新增 `"management"` 传输使 `drafts_list/get/update/commit` 在管理窗打开或最小化时等价工作（无焦点唤醒、关窗注销并兼容 `human:web` 领域收据）；`desktop_open` 保持既有 `{view: "settings"|"logs", command_id}` 契约并分别指向单实例桌面管理窗与独立日志窗；[覆盖测试](../../tests/automation-coverage.test.mjs)递归核查浏览器资源，将 HTTP 方法和路径、管理操作名与[机器清单](../../contracts/automation-coverage.json)双向比对并检查人工例外，[管理传输测试](../../tests/management-transport.test.mjs)逐项核对两端的操作名、方法与路径。分页读取、按 ID 分批读取状态和独立待审列表沿用原有命令、运行与人工审批分类。
- **人工例外红线不变（`AUTO-19` / `AUTO-20`）**：API 密钥、搜索凭据、旧版 `POST /api/settings`、创建角色时启用 `tools_enabled`、节点组 9 项操作、对端入站执行与远程审批授权、单角色工具权限/硬删除/名称漂移裁决、Harness 权限配置与 Worker 人工审批/免审继续仅限人工操作，严禁向普通 CLI/MCP、模型或快捷输入/聊天/日志进程暴露管理协议与通用授权接口；`AsterhandInputHost.exe --notification-host` 保留既有按 `request_id` 限定且经服务端资格校验与幂等去重的待处理交互浮窗答复通道（`WEB-HARNESS-04/09`）。

## 本地录屏

[AUTO-REC-01](requirements.md) 沿用人工取景边界。用户在截图编辑器的选区内授权单次屏幕、光标、系统声与麦克风采集，亲自控制暂停、结束、放弃、预览及系统文件对话框。预览直发仍由本人选择成片和目标。发送原件的等价业务操作见 AUTO-CHAT-FILE，CLI 与 MCP 使用既有上传、同步和发送接口，不开放预览暂存目录。无后台录制、远程授权或新增持久业务设置。CLI 和 MCP 不获取屏幕或音频，也不触发本机文件选择。

## 截图与图片编辑

[AUTO-CAP-01](requirements.md) 的公共操作和人工交互边界。授权、设置字段和验证方式见[操作设计](design.md#截图设置与图片授权)与[验收方案](../development/features/screen-capture/validation.md)。

| 人类入口 | CLI 与 MCP 等价方式 | 边界 |
|---|---|---|
| 截图热键、启停、恢复默认、自动隐藏、检查占用 | 扩展 `settings_get`、`settings_patch`、`settings_check_hotkey`。未保存的普通截图设置纳入现有设置草稿操作 | 同一修订、冲突、权限和失效规则。修改设置不触发截图 |
| 截图取景（含自动 HDR 转 SDR 和全屏应用最小化时的焦点恢复）、窗口预选与手动框选、剪贴板、系统文件选择 | 用户在本机选择允许交出的内容。客户端提供自己已获授权的图片，或读取有权限的会话图片 | 屏幕内容授权和系统交互保留人工。复用的空闲编辑器不采屏，自动化无法读取窗口列表、共享底图、贴图或剪贴板，也不能远程抓屏或写任意本机路径 |
| 标注、裁剪、旋转、取色、撤销、贴图管理 | 用户在本地准备图片和调整显示。客户端通过 `conversations_image_read` 或 `node_chat_read` 取得获准视图，在自己持有的副本上编辑与取样 | 无独立持久化编辑对象。贴图、窗口位置和编辑历史仅属本机展示 |
| 添加到聊天、转发、重新发送编辑副本 | 由客户端将结果分块交给 `conversations_image_upload` 或 `node_chat_image_upload`，再按显式目标调用 `conversations_send` 或 `node_chat_send` | 添加与发送分开，同样限制张数、质量、目标权限和恢复。客户端不接管人工附件草稿，已有附件或写入中沿用 `busy` |

## 通用覆盖原则

快捷窗口显隐、缩放、分栏、恢复尺寸和浏览器导航属于本机展示偏好。业务内容仍通过原有会话、命令和设置读取接口访问，见[窗口交互](../development/features/input-window-layout/plan.md)。

[聊天历史缓存](../development/features/chat-history-cache/plan.md)仅优化桌面展示。会话、历史及结果读取继续使用下述本机和远端 CLI/MCP 操作，直接查询所属节点，不读取或影响窗口缓存。

会话列表和历史可经本机及节点聊天读取。桌面已读位置和待审批提示属于个人呈现，托盘和聊天仅在有待处理项时显示审批入口，自动化读取不移动读者位置。成员关系授权、审批详情与决定仅面向用户，无 CLI、MCP 或模型代批入口。

快捷聊天的后台结果按会话读取。CLI 和 MCP 的 `conversation_results` 共用 `read` 权限与 `conversations` 范围，传入 `conversation_id` 与可选 `after` 序号，返回按序排列的 `items`、`next`、`has_more`。读取不触发生成、重跑或改变桌面选择。节点只为已关联的执行追加消息，客户端没有伪造结果的写入口。见[后台结果计划](../development/features/chat-background-results/plan.md)。

## 节点聊天

快捷输入和聊天中的 `@` 选择器属于桌面导航。CLI、MCP 直接指定目标和话题，按下述接口读取或发送。以 `@` 开头的原文走普通文本发送，自动化无需模拟按键或转义 `@`。

按关系查看历史由 `conversations_list(relation_node_id)` 与 `node_chat_read(action=list)` 组合完成，角色目录随节点读取返回。加入共享聊天属于当前视图的发送确认，自动化在本机 `conversations_send` 明确传 `join_shared`。`pending_approvals`、桌面提醒及 `approve_tool` 属本机人工授权流程，无远程和自动化决定入口。

CLI 和 MCP 的 `conversations_list` 接受可选 `membership`，`former` 只列出本机保存的退组前会话，`current` 隐藏这些会话，省略时保留全部。可与 `relation_node_id`、`role_id` 组合。结果中的 `past_membership` 标识旧关系。切换条件后从首页重新查询，按 `next` 继续读取，空页也可能有后续记录。远端只提供当前授权范围内的话题。

`node_chat_send` 和本机发送共用 `mode=quoted_command`。发送、上传和停止的收据在准备及失败阶段仍按节点与会话双重授权读取。MCP 文本过长时保留消息引用和分页位置，结果仅推进到已返回的序号。

AUTO-PEER-01 设备列表、远端对话创建、发送、补读和停止由本地业务层提供 CLI/MCP 等价操作。`node_chat_image_upload` 暂存图片，`node_chat_send` 支持图文或纯图，`node_chat_read` 支持附件读取、历史和只读工具展示。节点组管理、网络开关和授权管理保留人工。开发实例启动属于测试基础设施。旧一次性派单操作移除。

快捷聊天选择目标节点后，远端助手的列表、历史、结果与轮次核对对应 `node_chat_read`，发送和停止对应 `node_chat_send`、`node_chat_stop`。发送与停止可加入批次，逐项校验目标和会话，按每项操作身份保存回执。详见[使用说明](usage.md)。

下列操作通过同一注册定义提供 CLI 与 MCP。机器可检查的对应关系在[覆盖登记](../../contracts/automation-coverage.json)，输入输出以 `asterhand automation schema` 为准；人工例外和纯展示等价仍需逐项审查。实现与实测状态见[验证说明](../development/features/agent-automation/validation.md)。

## 覆盖判定

- 业务操作：产生相同合法业务结果并能读取同等信息。
- 操作组合：agent 可以一次提交人类分多次完成的操作；保留明确的失败和原子性范围。
- 展示等价：窗口、滚动、菜单等动作由结构化读取、参数或 agent 自有草稿提供等价能力，不要求接管人类窗口。
- 人工例外：涉及认证、秘密或权限管理；必须给出具体原因和人工入口，不能用“设置”整类排除普通操作。

## 命令、图与日志

| 人类操作 / 已有入口 | 公共操作或等价行为 | 必须保留的规则 |
|---|---|---|
| Web 命令列表、快捷输入 `/` 搜索主名/别名 | `commands.list/search/get`，分页摘要及单条完整定义 | 名称/别名搜索排序一致；完整命令不塞进列表；缺失脚本不隐藏 |
| 新建、改名、别名、描述、删除 | `commands.create/patch/delete`；新增 `clone` | 唯一性、对象修订、运行锁；删除不删除外部脚本 |
| Web“管理”内多选、全选全部命令、批量删除（管理切换仅控制显示） | `commands.list` 遍历分页固定 ID/修订；`batches.submit` 组合 `commands.delete`，`batches.get` 查逐项结果（CLI/MCP 同 schema） | 每批最多 32 项，可顺序分块；对象修订、运行锁与逐项收据；部分成功，不回滚；未知结果先核对原身份 |
| 添加/删除/重命名步骤、选择脚本、参数、工作目录、步骤超时 | 整图替换或一次 `commands.patch` 中的步骤操作 | 稳定步骤 ID、参数空项、平台路径规则；允许缺失文件配置 |
| 连接/断开依赖、调整步骤顺序、并行数 | 同一图修改中的边/顺序/属性操作 | 最终图校验一次，中间不完整图不写入正式配置 |
| 拖动布局、命令并发开关、整图超时、执行结束后通知 | 显式坐标、自动布局及命令属性修改，通知字段为 `notify_on_completion` | 布局不改变依赖；保留已有坐标和执行限制；通知字段缺省与显式 false 区分 |
| 图撤销/重做、保存、放弃修改 | 自有候选快照/修改序列、`validate`、显式保存 | 可回到任一未保存草稿；恢复已保存内容需新写入及修订检查；不操作他人的撤销栈 |
| 续改未保存的图、普通表单和本机快捷聊天 | `drafts.list/get/update/commit` | 按业务目标和窗口 ID 操作，检查原修订，复用已有保存/发送，见[编辑器接口](draft-handoff.md) |
| 脚本文件选择窗口 | 直接设置本机脚本绝对路径，运行时复核可用性 | 无需弹窗；不扩大为任意目录浏览、脚本正文写入或上传 |
| 快捷列表点击/Enter 启动 | `commands.run` | 同一配置修订、普通用户执行、返回 run ID、稳定请求去重 |
| 当前轮实例、最近结果、步骤状态 | `runs.list/get/wait` | 实例身份、接纳顺序、真实退出/收尾；新增保留历史明确容量 |
| 停止单次、停止当前全部 | `runs.stop` / 显式 run ID 集合 | 不误停新实例；停止某步骤所属实例仍是停止整图 |
| 日志全部/运行中/自选、多分屏 | 多实例/步骤过滤及批量状态读取 | 不只过滤当前页；每个游标独立，完整性可见 |
| 更早/后续/回到最新、跟随、编码、复制日志 | `logs.read/tail/wait`，文本/原始字节、编码及游标 | 跨帧/页解码一致，空页可推进，旧记录过期可区分 |
| 打开日志或命令配置窗口 | 可选 `desktop_open` 固定对象入口；业务访问用上述接口 | 不返回登录 URL/token，不因读取抢焦点；无桌面仅此展示操作不可用 |

## 聊天与节点

| 人类操作 / 已有入口 | 公共操作或等价行为 | 必须保留的规则 |
|---|---|---|
| 新对话、历史会话列表、切换会话 | `conversations.create/list/get` 与显式 conversation ID | 目标/角色/runtime 绑定不变，不改变人类当前选择；返回 `title`/`title_source`；`conversations.list` 默认过滤无已接受/在途/排队内容的空会话，支持可选 `include_empty` |
| 普通文本发送、命令样式“作为文本发送” | `conversations.send`，显式纯文本模式 | 后者复用 UI 的文本转义语义，不把 `/` 当 runtime 管理命令 |
| 查看等待/未送达/待确认/失败、停止回复 | `turns.get/wait/stop`，按原 operation 查询 | queued/accepted 分开。按原轮次核对处理前取消和运行中停止，重启后自动恢复终态并释放队列。本机及配对目标共用此规则 |
| 历史分页、完整正文、复制 Markdown/代码/公式 | `messages.list/get`，有界正文片段 | 按发生顺序返回文本/工具块（含工具定义声明的有界目标摘要 `summary`）；混合消息的文本段 ID 支持完整分片读取；注明截断/未保存，不泄露完整原始入参、输出或隐藏推理 |
| 打开面板观察连接、主动连接/重试 | `conversations.connection/connect` | 启动时只读验证历史，普通查询不触发冷启动。恢复不请求模型或重发消息 |
| 当前节点/目标节点选择、能力和在线状态 | `nodes.list/get/capabilities`，正式调用显式目标 | 返回更新时间，离线不替换目标，不把名称当身份 |
| 向同组节点发消息、追加问题或停止回复 | `node_chat_send`、`node_chat_stop` | 显式目标和原发送操作，按接收方授权处理，停止回复不撤销独立执行 |
| 查看目标助手的会话、历史、轮次和后台消息 | `node_chat_read` | 返回本次成员关系有权读取的会话，重连只读原目标，不重发 |
| 本机查看后台工作回信 | `conversation_results` | 按原会话的单调序号补读，独立于桌面通知 |
| 节点名称、语言、主题、快捷键启用/修改/恢复默认 | `settings.get/patch`，热键检查 | 普通字段白名单、修订保护、语言不触发模型或重建会话 |
| 录制快捷键 / 检查热键占用 | 直接提供规范化按键组合并检查冲突（`settings_check_hotkey` / `settings_patch`） | UI 录制与高级应用均在提交前自动检查占用，无需独立“检查占用”按钮；产生相同持久设置 |
| 快捷输入设置中的“重试”（宿主/热键恢复） | `desktop.retry`，复用控制器的显式恢复 | 按原配置恢复，不重置设置或自动启用；无交互桌面明确不可用；与设置、自动恢复和退出串行处理，失败返回实际状态 |
| Web 设置“通用”页“显示桌面图标”即时开关 | `settings_get`（含 `desktop_shortcut`）+ `settings_desktop_shortcut` | 与 Web 共用 `ShortcutManager`，以当前用户桌面 `Asterhand.lnk` 实际归属为唯一事实源；受启动锁保护，未安装态与外部冲突保留原文件并明确报错 |
| Web 设置“通用”页“开机自动启动”即时开关 | `settings_get`（含 `auto_start`）+ `settings_auto_start` | 与 Web 共用 `AutoStartManager`（`AutoStartBackend` 平台抽象），以用户启动目录 `Asterhand.lnk` 归属与 `StartupApproved` 系统禁用状态为唯一事实源；受启动锁保护，开启可清除系统禁用覆盖，未安装态与外部冲突保留原文件与系统配置 |
| 在已配置模型间选择、查看诊断、显式模型工具测试 | `models.list/select`、`diagnostics.inspect/run` | 已有授权凭据、busy 保护；显式模型测试说明额度影响 |
| 启动器启动、托盘/Web 退出、状态/关于 | `node.start/stop/status/version` | 复用安装定位与统一收尾；忙时停止须显式表达停止活跃工作/丢弃待发内容的意图 |

## 人工例外与纯展示操作

| 操作 | 分类与原因 | Agent 可以取得的信息 |
|---|---|---|
| 初次登录、凭据和节点信任管理 | 人工例外 | 原设置入口处理，不通过普通自动化工具导出秘密 |
| 模型 key 新建/替换/删除、凭据导入导出、证书/加密设置 | 人工例外：秘密与信任管理（Web 专用端点 `/api/settings/credential`） | 配置是否齐全及脱敏诊断 |
| 建组、改名、发现、申请、审批、退组或移出成员、聊天与执行许可、监听和信任配置 | 人工例外，涉及身份或权限变更 | 同组节点与可达性 |
| 人工批准新增权限、声明用户已验收 | 人工例外：需真实人工身份 | 待处理原因及状态；普通业务问答不因此排除 |
| 窗口隐藏/展开/拖动/最小化、图片预览时调整窗口大小或按 Esc 返回原视图、画布缩放/全屏、菜单与任务栏切换 | 展示等价：不改变业务对象 | 独立读取目标对象和完整内容。桌面显隐时的查询合并、草稿预览专用名额不改变 CLI/MCP 读取范围。持久图坐标仍在业务覆盖内 |
| 文本输入、光标、IME、选择/复制 | 展示等价：结构化文本和快照 | 按钮文字不可拖选，正文与输入内容仍可选择。正在组字时等待组合结束再操作。 |

安装、升级、Tailscale 登录及系统依赖管理不属于日常自动化首期。[本地安装的桌面作业识别](../development/features/local-install-desktop-job/plan.md)只用于开发安装后的启动核验，不新增运行期操作。普通启动/停止已经纳入。新增人类能力必须先分类，不能把已有业务操作重新命名为纯展示来规避覆盖。

## 验证与扩展

### 命令完成通知

[本地命令完成通知](../development/features/local-command-completion-notifications/plan.md)通过 `notify_on_completion` 接入命令创建、读取、校验、局部修改、复制以及命令草稿的 CLI/MCP schema；新建与现有缺失字段默认 true，局部更新省略字段保持原值，显式 false 保留，null 拒绝。通知卡片、动画、关闭和排队为展示操作，运行结果与日志通过 `runs.list/get/wait`、`logs.read` 等价读取；`settings.get.notifications` 读取展示可用性及队列数量。专项测试与平台边界见[验证说明](../development/features/local-command-completion-notifications/validation.md)。

覆盖依据来自[Web 需求](../web/requirements.md)、[会话设计](../assistant/conversations.md)、[命令设计](../executors/local-commands.md)、[脚本图设计](../executors/script-graphs.md)、[节点设计](../node/design.md)和[安装设计](../installation/design.md)。[注册入口](../../internal/app/automation.go)按领域组织公共操作，[CLI](../../internal/automation/cli.go)与[MCP](../../internal/automation/mcp.go)消费同一组定义；行为测试按[覆盖登记](../../contracts/automation-coverage.json)关联。[Go 守卫](../../internal/app/automation_coverage_test.go)对比实际注册与登记、检查输出 schema，[UI 守卫](../../tests/automation-coverage.test.mjs)检查 Web 端点和原生闭合动作的新入口。这些静态检查不能证明动态 UI 的业务语义，reviewer 仍须逐行核对本表。

覆盖范围包括本机日常操作和同组节点聊天。远端助手可以按目标节点授权执行工作。调用方没有远程编辑脚本图或直接管理对方命令和 Worker 的接口。

## 本机持续会话工具能力

以下操作已注册并同步机器 schema、contracts/automation-coverage.json 与行为测试。它们使用 workspaces scope；活动与产物还检查 conversations scope。外部客户端权限与内置助手权限分开，启用/撤销只能使用“设置 → 助手”的人工开关。日常 Web 不展示文件、搜索、版本和恢复面板，相关公共 CLI/MCP 操作完整保留。实现和验证边界见[本机工具计划](../development/features/local-runtime-tools/plan.md)。

| 人类操作 | 公共操作 / CLI 与 MCP 等价 | 规则 |
|---|---|---|
| 查看工作区与有效能力 | `workspaces_get`、`conversations_capabilities` | 只读，区分支持、授权、就绪和约束，附脱敏 `web_search` 配置状态及支持平台的媒体能力与限额 |
| 浏览目录、搜索文件/内容、读取文件 | workspace_files.list/search/read | 同一工作区根、分页/预算、真实身份与权限检查 |
| 聊天中创建/修改/移动/删除文件 | conversations.send + 工具结果读取；直接批操作通过 workspace_files.mutate | 复用修改租约、前像、逐项结果、操作身份/修订；不接受任意宿主路径或命令字符串 |
| 查看工具活动与进度 | 聊天顺序用 messages.list；完整活动用 turn_activities.list/get（及 workspace_operations.get），加 turns.get/wait/stop | 聊天与活动记录包含由工具定义生成的有界目标摘要 `summary`、工具名、状态和声明进度；完整活动仍检查工作区与会话授权；单调游标、真实终态、未知结果核对，不暴露完整正文入参或隐藏推理 |
| 查看/预览/下载产物 | artifacts.list/get/read | 同一授权 ID 和版本校验，有界分片，不允许任意路径下载 |
| 查看历史版本并恢复 | workspace_versions.list/get/restore | 修订冲突、操作去重、恢复前快照；无隐式回滚 |
| 处置确认停止的未知工具轮次 | workspace_operations.get/resolve | 记录核对依据；不能借处置伪造成功或重放修改 |
| 开启/撤销工具权限 | 人工例外；专用设置入口 | 改变执行范围；CLI/MCP 只读状态，模型不能批准自身权限 |

内置助手使用绑定会话、轮次、工具和目标的调用授权；外部当前用户 CLI/MCP 原有能力保持，不将 commands.run、node 管理或全量自动化凭据注入内置模型。活动展示的展开/折叠为纯展示，等价读取是 turn_activities；文件恢复是业务操作，必须三入口一致。

### 工具轮内并发与活动阶段读取

[工作区工具细粒度并发](../development/features/workspace-tool-concurrency/plan.md)不增加独立调度设置页。`workspace_files.list/search/read`、`artifacts.read` 与内置助手工具共用同一资源调度器，与不冲突的模型工具并发执行并在目标冲突时公平等待；`workspace_files.mutate`、`workspace_versions.restore` 保留现有轮次门禁，进入后同样按目标登记资源与调用身份。`workspace.Operation` 同步暴露可选 `phase` 与 `wait_reason` 并接入 CLI/MCP 机器 schema，`turn_activities.list/get`、`workspace_operations.get` 提供等价等待与排空收尾信息，聊天消息时间线保持原生工具顺序。

### 本机工作区受限脚本与命令执行（第一阶段）

[工作区脚本与命令执行计划（第一阶段）](../development/features/workspace-script-execution/plan.md)由内置助手在既有“允许助手调用工具”权限控制下调用 `exec_command` 与 `process_control`，不引入新的人类独立对话框或设置开关，也不开放通过 CLI/MCP 绕过会话权限任意执行外部模型沙箱脚本的入口（人类本机预注册脚本继续由 `commands.*` 管理）。第一阶段新增的 `scripts.execute` 能力声明、`exec_timeout_seconds`/`exec_output_bytes`/`exec_sessions_per_turn`/`sandbox_temp_bytes` 限制以及 `exec_command`/`process_control` 工具活动摘要和收据均直接通过既有公共操作（`workspaces_get`、`conversations_capabilities`、`turn_activities.list/get`、`workspace_operations.get`、`messages.list`）保持 UI/CLI/MCP 一致读取；开启/撤销权限继续按人工例外规则保留在“设置 → 助手”。

### 受控提权确认、极速免审与信任清单管理（第二阶段）

[受控提权脚本与外部目录执行计划（第二阶段）](../development/features/workspace-script-escalation/plan.md)扩展人工例外边界如下：
- **只读与状态一致性（UI/CLI/MCP 等价读取）**：`workspaces_get` / `conversations_capabilities` 返回只读 `execution_mode`（`standard` | `turbo`）、`trust_revision`、`trust_rule_count` 及用户可读的 `allowed_items`（`{id, kind, label}`），`turn_activities.list/get`、`workspace_operations.get` 与 `messages.list` 暴露 `awaiting_approval` 状态、`approval` 脱敏元视图与 `approval_mode` 审计结果；
- **人工例外（不开放模型或普通 CLI/MCP 写入，按 `AUTO-19`/`AUTO-20` 保留）**：原生对话动作 `approve_tool`（在聊天内联卡片批准或拒绝待确认票据）与 `/api/workspace/permission` 的 `execution_mode` / `remove_rule_id` 修改均登记为 `"human"` 人工例外，防止模型或未受人类直接确认的脚本扩大执行边界或自行切入无审批模式。

### 持续会话联网工具

| 人类入口 | 公共读取 | 人工管理 |
|---|---|---|
| 「设置 → 助手 → 联网搜索」 | `workspaces_get` 与 `conversations_capabilities` 返回只读 `web_search`，字段为 `provider`、`revision`、`configured`、`has_key`、`endpoint_configured`。关闭工具总开关时仍可读取已保存的摘要 | `/api/workspace/web-search` 在[机器覆盖清单](../../contracts/automation-coverage.json)中登记为 `human`。仅本机登录会话可管理搜索源、SearXNG 地址和密钥，写入校验 Origin、CSRF 和搜索配置修订 |

设置端点的读取同样只返回脱敏状态。CLI/MCP 只读视图省略密钥、凭据引用和端点地址，聊天活动仅投影脱敏目标摘要。联网执行归属当前助手轮次，公共注册表不提供代替该轮次的搜索、抓取或设置写入操作。验证见[人工 API 与 CLI/MCP 测试](../../internal/app/workspace_web_search_windows_test.go)及[联网工具计划](../development/features/chat-web-tools/plan.md)。

### 本机路径只读访问

工具开启时，聊天的 `read_file`、`list_dir`、`search_files`、`read_pdf` 与 `read_image` 在按需询问和极速免审下可直接读取非敏感宿主机路径。公共 CLI/MCP 的 `workspace_files.*` 与 `artifacts.read` 仍检查原有工作区根和作用域，受控 `workspace.bootstrap` 也保持工作区范围。`workspaces_get`、`conversations_capabilities` 继续提供只读能力和限额，沿用活动入口查看调用结果。本功能不新增公共宿主文件读取端点。见[本机只读访问和路径验证](../assistant/runtime-capabilities.md#本机只读访问和路径验证)。

### 工作区 PDF 与图片读取

`workspaces_get` 和 `conversations_capabilities` 共用工作区状态，在支持的平台上声明只读能力 `media.pdf_read`、`media.image_read`。`limits` 包含 `pdf_bytes`（20 MiB）、`image_bytes`（10 MiB）、`images_per_call`（4）、`media_batch_bytes`（20 MiB）、`media_calls`（2）、`pdf_calls`（1）和 `pdf_memory_bytes`（512 MiB）。支持、授权与就绪字段仍由工作区服务分别裁决，视觉能力取决于当前会话模型。

`read_pdf`、`read_image` 归属已授权的助手轮次，沿用 `turn_activities_list`、`turn_activities_get`、`workspace_operations_get` 与 `messages_list` 读取调用状态和有界目标摘要。公共 CLI/MCP 复用既有只读操作和权限，媒体功能无新写端点，也无独立的公共媒体执行入口。见[媒体工具与结果投影](../assistant/runtime-capabilities.md#工作区媒体工具契约)。

## 桌面 Harness 协作面板

[总体设计](../development/features/desktop-harness-collaboration/plan.md)已落地 [Codex Desktop 调用 AGY](../development/features/codex-desktop-antigravity/plan.md)、[Antigravity App 调用 Codex CLI](../development/features/antigravity-desktop-codex/plan.md)、[能力交集解耦](../development/features/desktop-panel-capability-matrix/plan.md)与 [Claude Code CLI 协作者接入](../development/features/desktop-panel-claude-code/plan.md)。`panel_open`、`panel_read`、`panel_action` 与 `panel_review` 仅供受管 UI 连接中的宿主界面使用，复用现有业务操作，不增加公开 CLI 命令、公开 Schema 或批处理项。

| 人类入口 | CLI 和 MCP 等价操作 | 边界 |
|---|---|---|
| 桌面面板中查看任务、可见输出、工具、历史和结果 | `workers_list/get/turns/logs/result`，主控通过 `workers_wait` 取阶段说明 | Codex 仅声明 `fullscreen`，关闭与手动重开只影响视图，不新增派发。面板标题中的协作者图标与名称取自任务的 `harness_id`，可从 `workers_list` 或 `workers_get` 读取。自动跟随和“回到最新”仅在本地移动视图，不请求新数据。面板刷新不得调用会认领提问的等待操作。运行中实时预览经 `panel_read(action="detail")` 内部游标增量同步（纯内存有界预览，不新增公共接口、不持久化第二份转录，折叠态可跳过预览），流式 Markdown 排版与表格、代码复制只使用已展示的可见预览，确认后从日志或正式 `workers_result` 读取原文。Antigravity 的 `panel_open({})` 为只读展示入口，仅触发侧栏打开并记录已打开标记，返回精简打开确认，不改变任务状态。若引入新的公共数据读取，须同步两种入口、schema、机器覆盖与行为测试 |
| 派发、继续、插话、普通提问与精确停止 | `workers_create/send/steer/reply/cancel`，结果未知用 `operations_get` | 同主体、权限、操作身份、状态检查和结果。主控与用户的显式操作共用同一服务。首次展示由 Codex 的 MCP 结果 `_meta.ui.resourceUri` 或 Antigravity 的一次性 `next_step` 引导调用 `panel_open({})` 触发，手动重开只读原历史，不新增业务操作。管理和归档沿用下表的原入口 |
| 安装或撤销桌面集成、接管外部注册，人工审批、免审管理与秘密输入 | 保留人工入口 | AUTO-19、20。Codex 与 Antigravity 的显示开关复用已有注册，不能代替发起权限。限定到人类的决定不能通过新增 MCP 工具代办。Codex 面板可唤起[宿主原生表单](adr/008-codex-desktop-approval.md)收集 AGY、Codex CLI 与 Claude Code CLI 的单次决定，仍属人工操作；Antigravity 不挂载 `panel_review`，上述目标的权限审批由 Asterhand 右下角浮窗与 Web（含完整工作目录/读写路径/网络授权/审批原因）直接处理，不新增公共命令 |

## 多 Coding Harness 发现、托管接入与协作

[协作者速度档位](../development/features/codex-worker-service-tiers/plan.md)由 CLI 和 MCP 的 `harnesses_list`、`harnesses_get`、`harnesses_models`、`workers_create`、`workers_send` 提供。聊天工具通过 `coding_harnesses_list`、`coding_worker_create` 和 `coding_worker_send` 的 send 动作复用同一能力。Worker 与轮次的显式设置可经 `workers_get`、`workers_turns` 读取。

[统一只读协作者](../development/features/unified-readonly-workers/plan.md)共用 Web、CLI 和 MCP 的 `workers_create`、`workers_send`、`workers_wait`、`workers_get` 和 `workers_logs`。四家主进程在只读与可写下均以普通令牌运行并复用各自原生用户目录；AGY 与 Claude Code 只读通过会话级本机 HTTP MCP 复用 Windows 写受限令牌命令执行器，支持组合查询、管道与跨仓读取并由内核拦截写入。宿主拒绝敏感请求或第三方写工具时记录调用 ID，空答返回受阻状态和原因，无提权待办。

AGY 多选题在 Web、桌面浮窗和 Codex 协作面板共用同一组选项。CLI 和 MCP 通过 `workers_reply` 的 `answers` 按题目 ID 提交字符串数组，每个选中的标签和自定义答案各占一项。由 AGY 适配器转换原生选项编号，调用方无需拼接文本。

对应[多 Coding Harness 中介计划](../development/features/multi-harness-broker/plan.md)与[验证说明](../development/features/multi-harness-broker/validation.md)：全仓公共自动化操作名已统一采用 `[a-zA-Z0-9_-]` 下划线规范名（取消点号与边界映射）；Milestone 1—2 的全部 `harnesses_list/get`、`workers_*` 公共操作以及 `/api/harnesses*`、`/api/workers/*` 端点分类已落地并同步登记至 [contracts/automation-coverage.json](../../contracts/automation-coverage.json)；`batches_get` 与 `batches_submit` 成对归属 `general` 工具集；Milestone 4 的人工审批入口随对应里程碑交付：

| 人类操作 / 入口 | 公共操作（CLI 与 MCP 等价） | 分类与规则 |
|---|---|---|
| 创建、查询、纯写派发、有界等待（含 `commentaries`/`wake_on_commentary` 与多轮次 `workers_wait_any`）、运行中插话（`workers_steer`）、回答/续期核实/带附注升级业务提问（`workers_reply`）、分页与尾部读正文/日志、精确取消、关闭与人工核对协作 Worker | `workers_create/list/get/turns/send/wait/wait_any/steer/reply/result/logs/cancel/close/resolve` | 归属 `collab` 工具集；写操作统一使用 `operation_id` 幂等收据、单 Worker 活跃锁与规范化工作树写互斥；`workers_create` 不支持 `batches_submit`，支持可选枚举 `memory_mode`（`default` / `disabled`）与可选 `context_source`（`mode: "none" \| "caller_session" \| "worker"`，在创建时点时冻结允许共享的上下文并在首轮 `workers_send` 单请求一次性投递，`mode="worker"` 复用 `workers_get` 按源 `WorkerID` 读授权）；`workers_steer` 仅允许对声明 `supports_steer: true` 且处于 `running` 的轮次注入补充指令；`cancel` 必填 `turn_id`；`workers_reply` 仅允许回答、续期核实（`defer_seconds`）或带附注显式升级 `waiting_input` 业务提问，不可用于审批 `waiting_approval` |
| Web「编程协作者」面板查看各项目 Worker、轮次时间线（序号、任务说明、协作汇总）、点时上下文共享五态徽标与元数据摘要、工作树快照与实时日志、停止/核对/单个及「管理」批量归档（`/api/workers/*`，含 `close-batch`） | `workers_list/get/turns/wait/result/logs/cancel/close/resolve`；批量归档由 `workers_list` + `batches_submit`（指定 `on_error: "continue"` 组合 `workers_close`，受管 Harness 需同时开启 `general` 与 `collab` 工具集）+ `batches_get` 等价提供（`workers_turns` 与 `workers_result.part` 随[编程协作者轮次时间线](../development/features/worker-turn-timeline/plan.md)交付；`Worker.ContextSnapshot` 随[跨 Harness 点时上下文共享](../development/features/worker-context-sharing/plan.md)交付） | 业务状态、上下文共享元数据、日志分页、工作树快照、取消、单个/批量归档（每批最多 32 项、部分成功不回滚、逐项收据与原身份核对）与核对关闭完全等价；管理切换、界面滚动/筛选/展开以及任务说明与结果正文的 Markdown/GFM 表格安全渲染和表格/代码复制按钮属展示等价（结构化原文由 `workers_result` 按 `part=answer|prompt` 提供） |
| 修改 Harness 权限、手工路径、管理外部 MCP 注册。开发组仅支持本节点 Worker 开关、写入许可、路径和重复启用确认 | 无（Web「设置 → 编程智能体」`/api/harnesses*` 人工专用入口） | **人工例外**（`AUTO-19`）由本机用户管理授权。日常协作沿用 `workers_send`，同组写入冲突返回 `worktree_busy` 和占用节点名，详见[执行器设计](../executors/design.md) |
| 查看全部已发现的 Coding Harness、版本、能力矩阵（含 `supports_auto_approval`、`supports_steer`、`supports_memory_control`、`supports_model_catalog`、`supports_context_source`、`supports_context_receive`）、三开关、期望/观察 MCP 托管状态及实时原生可用模型目录 | `harnesses_list`、`harnesses_get`、`harnesses_models`（`harnesses_models` 随[原生模型列表查询计划](../development/features/harness-model-catalog/plan.md)交付） | 归属 `collab` 工具集，公共只读查询，不含凭据或内部 token |
| 批准或拒绝被控 Harness B 的权限审批、开启/撤销 Worker「本会话免审」或作为人类接管回答待处理队列（含提前抢答主控核实中的提问） | 无（右下角单一交互浮窗与 Web「编程协作者」`/api/workers/interactions*`、`/api/workers/session-auto-approve` 人工专用入口） | **人工例外**（`AUTO-20`）：绝不开放给发起方 A 的模型代批或自行开启会话免审 |

`antigravity` 是 `workers_create.harness_id` 的可选值。CLI 和 MCP 通过既有 `workers_*` 操作完成派发、等待、原生 `workers_steer` 插话（`delivery_mode="native_rpc"`）、回答业务问题（`elicitation/create`）、取消、结果和核对。`harnesses_models` 通过官方 `agy models` 读取目录。授权与人工审批沿用上表的 Web 入口。[Antigravity 能力与验收](../development/features/antigravity-worker/plan.md)

持续会话的私有平台桥复用本表中既有命令、协作者和跨节点聊天服务。聊天侧的封存活动与子系统能力通过既有活动和能力查询投影，人工审批保留在桌面和 Web。助手工具 `node_chat_send` 和公共同名操作使用同一会话服务。助手委托的回应自动回到原对话，外部客户端按会话与轮次补读。详见 [持续会话平台工具](../assistant/runtime-capabilities.md#持续会话平台工具)。

## 聊天文件

[AUTO-CHAT-FILE](requirements.md) 对应[文件操作](usage.md#发送与下载普通文件)。CLI 和 MCP 共享原件分块和目标权限，文件选择器、拖放、剪贴板和另存位置由用户或客户端自行控制。

| 操作 | 本机 | 配对节点 |
|---|---|---|
| 准备会话 | `conversations_create` | `node_chat_prepare` |
| 分块暂存和查询进度 | `conversations_file_upload` | `node_chat_file_upload` |
| 发送前传输、继续或取消 | 无需跨节点传输 | `node_chat_file_sync`、`node_chat_file_cancel` |
| 移除暂存 | `conversations_file_discard` | `node_chat_file_discard` |
| 纯文件、图文和文件混发 | `conversations_send` | `node_chat_send` |
| 历史、原件下载 | `messages_list`、`conversations_file_read` | `node_chat_read` 的 `history` 和 `file_read` |
| 请求助手提取并处理附件 | `conversations_send` 附文字要求，`messages_list` 查看结果 | `node_chat_send` 附文字要求，`node_chat_read` 查看结果 |

`materialize_attachment` 是助手在已授权模型轮次内调用的[工作区工具](../assistant/runtime-capabilities.md#提取聊天附件到工作区)。CLI 和 MCP 发送文件不会强制执行该工具，也不会赋予调用者目标角色的工作区写权限。

## 聊天图片

选择、粘贴与拖放对应 conversations_image_upload，发送共用 conversations_send 的 image_ids，缩略图、预览和保存对应 conversations_image_read，按会话授权。CLI、MCP 均使用有序分块，失败只影响该操作。预览开关和缩放属于本地展示。人类聊天框的文字草稿接口在添加图片或已有附件时返回 `busy`，附件变更使旧修订失效。桌面内部的 `image_discard` 只回收失败批次中的临时上传。自动化客户端通过自己的分块上传和发送操作管理图片，桌面回收不涉及这些附件。

## 节点多角色管理

对应[单节点多角色系统计划](../development/features/multi-role-system/plan.md)与 [ADR-AST-022](../assistant/adr/022-single-node-multi-role-architecture.md)、[ADR-AST-023](../assistant/adr/023-host-runtime-role-metadata-sync.md)，节点级角色生命周期与多角色寻址登记如下（机器映射位于 [contracts/automation-coverage.json](../../contracts/automation-coverage.json)，UI 守卫 [tests/automation-coverage.test.mjs](../../tests/automation-coverage.test.mjs) 按 **HTTP 方法 + 归一化路径模板** 校验 `/api/roles*` 端点）：

| 人类操作 / Web 入口 | 公共操作（CLI 与 MCP 等价） | 分类与规则 |
|---|---|---|
| 查看本节点角色列表与单角色详情（`GET /api/roles`、`GET /api/roles/{id}`） | `roles_list`、`roles_get` | 只读查询：`roles_list` 返回按字节预算分页的轻量摘要（`limit`/`cursor`，省略完整 `persona` 与原始 `TrustRules` 路径），`roles_get` 返回完整 `persona`、`workspace_id` 与脱敏 `metadata_sync` 状态（均仅暴露 `trust_rule_count`，绝不泄露宿主机路径） |
| 新建与编辑角色基础属性（`POST /api/roles`、`PATCH /api/roles/{id}`） | `roles_create`、`roles_patch` | **防提权边界**：自动化 `roles_create` 强制 `tools.enabled = false`（忽略调用方开启请求）；`roles_patch` 校验 `expected_revision`，仅允许修改名称、简介、人设与节点 Provider 范围内的 `model_override`，修改名称前在角色同步锁内实时提取 `IDENTITY.md` 防绕过漂移确认，禁止授予工具权限 |
| 归档角色与恢复工具关闭角色（`POST /api/roles/{id}/archive`、`POST /api/roles/{id}/unarchive` 针对 `tools.enabled = false` 角色） | `roles_archive`（`archived: true \| false`） | 校验 `expected_revision`；禁止归档 `default` 角色；归档后保留只读历史、记忆与本机授权只读工作区查验（`workspace_files_list/search/read`、`workspace_versions_list/get`），并立即拒绝新轮次、写入、版本恢复与模型工具调用；`archived=false` 仅允许自动化恢复 `tools.enabled = false` 的角色，工具开启角色返回 `human_required` |
| 恢复工具开启的已归档角色、彻底删除角色、修改单角色工具权限/执行模式/信任规则、确认宿主↔运行时名称漂移（`POST /api/roles/{id}/unarchive` 针对 `tools.enabled = true`、`DELETE /api/roles/{id}`、`POST /api/roles/{id}/workspace/permission`、`POST /api/roles/{id}/metadata-sync/resolve`） | 无（Web「设置 → 角色」人工专用入口） | **人工例外**（`human`）：涉及工具执行提权、不可逆物理清除角色数据及宿主/运行时元数据冲突确认，绝不开放给 CLI/MCP 或模型代办 |
| 选定本机/跨节点指定角色发起会话、读写工作区、委派与查历史 | 既有 `conversations_*`、`conversation_results`、`node_chat_*`、`workspaces_get`、`conversations_capabilities` 支持可选 `role_id`（缺省 `"default"` 或按 `conversation_id` 反查）；`workspace_files_*`、`workspace_versions_*`、`workspace_operations_*` 通过 `roles_list`/`roles_get`/`workspaces_get` 返回的精确 `workspace_id` 寻址对应角色工作区 | 同一角色槽、工作区隔离与单跳委派（`delegation_depth = 1`）规则在 UI、CLI、MCP 与平台桥间保持一致；`nodes_list` / `nodes_get` 返回活跃角色目录（含单响应预算分页与确定性截断） |


聊天图片的子资源、通道、曝光及像素读取沿用 `conversations_image_read`。附加视图等价于读出 preview 并重新上传。显式生成由 `conversations_image_generate` 提供，使用会话目标的 execute 权限。

节点组的查看、发现、创建、改名、申请、取消、决定、退出和移出九个 /api/group 系列入口均属本机人工信任管理。/api/peers 的读操作由 nodes_list、nodes_get 覆盖，写权限仅人工管理。
