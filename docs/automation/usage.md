# CLI 与 MCP 使用

## 和另一节点的助手聊天

`nodes_list`、`nodes_get` 和 `nodes_capabilities` 返回 `roles`。向 `node_chat_read`、`node_chat_send`、`node_chat_image_upload`、`node_chat_stop` 传入 `role_id` 选择目标角色，当前可省略或填 `default`。继续对话要使用原目标和会话 ID，未知角色不会回退。

例如在 B 查找与 A 有关的会话，用 `conversations_list` 传 `relation_node_id` 为 A 的节点 ID，再从 `node_chat_read` 对 A 读取 `list`。前一组由 B 的助手回复，后一组由 A 的助手回复。两边各自翻页。限定仅本机记录时，前一个调用传 B 的节点 ID。会话的 `shared` 和 `source_node_id` 描述记录归属，消息的 `author_kind` 和 `author_node_id` 标识实际发言者。

在 B 调用 `conversations_send` 向 A 发起的共享会话发言时，每次都要显式传 `join_shared=true`。A 将能读到该消息与助手回复。仅本机会话和 `node_chat_send` 不传此参数。审批决定保留在 B 的人工界面。

先从 `nodes_list` 选择已配对的其他节点。将其 ID 作为下表各操作的 `target_node_id`，保持 CLI 连接的本机节点不变。两端需要开启设备协作，接收方向发送方开放聊天。

`nodes_list`、`nodes_get` 和 `nodes_capabilities` 只读取本机保存的设备信息。列表从 `items` 读取，非空 `next` 作为下一次的 `cursor`。远端 `online` 为 `unknown`，`cached` 表示是否有本次配对后的有效观察。`allow_chat` 和 `allow_execute` 表示对方上次允许本机使用的聊天与工具范围，`protocol` 是节点协议版本。缺少观察时省略这些字段，不代表实际授权。设备名称、权限和在线状态以目标节点的当前响应为准。

| 目的 | 公共操作和参数 |
|---|---|
| 暂存图片 | `node_chat_image_upload` 传 `transfer`。第一块带 `name` 和 `data`，后续带 `id`、`offset` 和 `data`，最后一块设 `final=true`。每块原始数据最多 24576 字节，使用 Base64 编码，下一块从返回的 `next` 继续。每块使用独立操作 ID。 |
| 发消息 | `node_chat_send` 传 `text` 或按顺序传最多四个 `image_ids`，可同时传图文。`quality` 可选 `auto`、`low`、`high`。暂存和发送必须使用相同的调用方、目标节点和会话范围。两步均省略 `conversation_id` 则新建会话，均传入该 ID 则续聊。记录返回的 `conversation_id` 与 `turn_operation_id`。 |
| 阅读图片 | `node_chat_read` 传 `action=image_read`、`conversation_id` 和 `transfer`。从历史消息的图片块取 `id`，用 `variant` 选择 `thumbnail`、`preview`、`original` 或 `pixel`。按 `media.next` 更新 `transfer.offset` 直到 `media.done`。若读取本机暂存图，加 `draft=true` 并沿用上传时的会话范围和暂存 ID。 |
| 查看会话 | `node_chat_read` 传 `action=list`，用 `offset` 向后翻会话。 |
| 阅读历史 | `node_chat_read` 传 `action=history` 和 `conversation_id`，向前翻页带上返回的 `page.next_offset` 作为 `offset`，并传 `page.cursor`。每条消息按 `blocks` 原序读取，`tool` 块包含本会话只读调用信息。 |
| 阅读较长消息 | `node_chat_read` 传 `action=message`、`conversation_id` 和 `message_id`，用 `fragment.next_offset` 作为后续的 `offset`。 |
| 补读后台回信 | `node_chat_read` 传 `action=results` 和 `conversation_id`，后续以 `results.next` 为 `offset`。 |
| 核对消息 | `node_chat_read` 传 `action=queue_item` 或 `action=reconcile`，另传会话 ID 与 `turn_operation_id`。排队确认后先查前者，模型接收后可查后者。用 `activities.items` 中的调用 ID 合并历史状态，下一次核对同一轮时把 `activities.next` 作为 `offset`。 |
| 停止回复 | `node_chat_stop` 传 `conversation_id` 和 `turn_operation_id`。停止当前回复不取消已启动的命令或 Worker。 |

收据里的 `queued` 表示对方正在排队，`accepted` 表示运行时已经接收。确认入队后发起方释放暂存图片，后续从 `queue_item.images` 或历史中取得目标节点上的图片 ID。发送结果不明时用原始公共操作 ID 调用 `operations_get` 核对。日常入口不会通过重发指令来查询状态。本机结果另可通过 `conversation_results` 的 `conversation_id` 和 `after` 补读。

### PowerShell 7 示例

在 A 上执行，先替换安装路径。用第一条查询列出的 B 节点 ID 替换 `<B的节点ID>`。以下示例只发一条普通聊天消息。发送前需在 B 上配置好模型。若要验证后台结果，可在 B 开放执行权限后把消息改为请求启动 B 已注册的一条测试命令。

```powershell
$cli = '<安装目录>\asterhand-cli.exe'
(& $cli automation nodes_list | ConvertFrom-Json).data.items
$node = '<B的节点ID>'
$list = @{target_node_id=$node; action='list'} | ConvertTo-Json -Compress
& $cli automation node_chat_read --args $list

$id = (& $cli automation new-id | ConvertFrom-Json).operation_id
$body = @{target_node_id=$node; text='你好，请用一句话介绍自己。'} | ConvertTo-Json -Compress
$sent = & $cli automation node_chat_send --operation-id $id --args $body | ConvertFrom-Json
if ($sent.error -or -not $sent.data.conversation_id) {
    & $cli automation operations_get --args (@{operation_id=$id} | ConvertTo-Json -Compress)
    throw '先核对原发送收据，保留上面的操作 ID。'
}
$ref = @{target_node_id=$node; conversation_id=$sent.data.conversation_id}
$turn = $ref + @{turn_operation_id=$sent.data.turn_operation_id}
& $cli automation node_chat_read --args (($turn + @{action='queue_item'}) | ConvertTo-Json -Compress)
& $cli automation node_chat_read --args (($ref + @{action='history'}) | ConvertTo-Json -Compress)
& $cli automation node_chat_read --args (($ref + @{action='results'; offset=0}) | ConvertTo-Json -Compress)
```

最后三条读取操作可以重复执行。刚开始可能只看到排队状态，普通问候不会产生后台结果。需要续聊时，用新的 `automation new-id`，并将上例发送参数改为 `$ref + @{text='请继续'}` 后序列化。若要停止尚未完成的原回复，在同一窗口执行下列命令。

```powershell
$stopID = (& $cli automation new-id | ConvertFrom-Json).operation_id
& $cli automation node_chat_stop --operation-id $stopID --args ($turn | ConvertTo-Json -Compress)
```

## 本机命令和客户端

命令的 `notify_on_completion` 为布尔值，默认 true。通过 `commands.patch` 与当前命令修订传入 `"notify_on_completion": false` 可关闭完成提醒，传入 true 可重新开启；省略字段保留当前值。创建、复制、读取以及 `drafts.get/update/commit` 使用同一开关。通知只显示在运行节点的 Windows 桌面，运行结果仍用 `runs.wait/get` 和 `logs.read` 读取；`settings.get` 的 `notifications` 字段可检查桌面展示是否可用。

在 Codex 等外部客户端中配置 Asterhand 的 MCP 服务，或直接调用 CLI。提示词指定工作对象。两者使用同一个可执行文件，按 Windows 当前用户连接本机节点。先用当前版本启动一次节点，使客户端可以找到本机管道和证书。

## CLI

以下路径为占位值。使用默认节点目录时可以省略 `--home`。已安装节点（Windows）优先使用安装根目录无版本号的稳定 CLI 转发入口 `<安装目录>\asterhand-cli.exe`（可从 `capabilities` 返回的 `cli_path` 读取，默认位于 `%LOCALAPPDATA%\Programs\Asterhand\asterhand-cli.exe`），它会自动读取同目录 `installation.json` 并向当前活动版本 `asterhand.exe` 注入 `--home <Data>`；开发或源码直跑环境可直接调用 `asterhand.exe`。帮助、schema 和生成操作 ID 不要求节点在线；命令、脚本图、运行与日志的完整字段正则、取值范围、节点约束及 Windows Job 语义均由 `automation schema <操作>` 直接给出。

```powershell
& '<安装目录>\asterhand-cli.exe' automation help
& '<安装目录>\asterhand-cli.exe' automation schema commands_patch
& '<安装目录>\asterhand-cli.exe' automation new-id
& '<安装目录>\asterhand-cli.exe' automation commands_list --home '<节点数据目录>'
& '<安装目录>\asterhand-cli.exe' automation workers_list --caller codex --args '{"include_closed":false}'
& '<安装目录>\asterhand-cli.exe' wait <turn_id> --caller claude-code --timeout 1800
```

业务参数可用 `--args '<JSON>'` 单行传入（适合简短参数），也可用 UTF-8（无 BOM）JSON 文件传给 `--input <文件>` 或 `--input -` 从 stdin 读取（两者互斥；包含非 ASCII 字符或长文本时优先使用 `--input` 文件或 stdin）；受管 Coding Harness 调用可通过 `--caller <harness_id>` 沿用三开关受限权限。stdout 是单个 JSON 响应；stderr 是诊断、首次写入前生成的 `{"operation_id":...}` 以及 `wait` 状态切换单行进度（在 PowerShell 中调用时注意避免因 `stderr` 输出触发 `NativeCommandError`）。跨进程重试时应先生成并保存操作 ID，再显式传 `--operation-id`，以便进程或连接中断后核对原请求。

例如先用 `commands_get` 读取目标的 `id` 和 `revision`，再提交如下 `commands_patch` 参数；图的步骤、边和属性也可在同次 patch 内修改，所有修改通过验证后一次保存。

```json
{
  "command_id": "<命令ID>",
  "expected_revision": "<刚读取的修订>",
  "description": "由 agent 更新的说明"
}
```

`commands_run` 使用同样的 `command_id` 和 `expected_revision`，返回独立 `run_id`。用 `runs_get` / `runs_wait` 查询，`runs_stop` 明确列出 `run_ids`；读日志用 `logs_read`，参数包含 `command_id`、`run_id`，可加 `step_id`、`stream` 和 `encoding`。把 `next` 原样用于后续请求，不修改游标。`at_end` 只表示到达当前日志末尾，`finished` 才表示执行已结束且解码尾部已处理。

长耗时多 Harness Worker 轮次（如 10–30 分钟）推荐在后台 shell 执行 `asterhand-cli.exe wait <turn_id> [<turn_id2> ...] [--caller <harness_id>] [--workspace-id <id>] [--timeout 1800] [--poll-seconds 30] [--wake-on-commentary] [--after-commentary-seq N] [--disconnect-grace 60] [--quiet]`：该命令内部循环切片等待并在节点短暂重启恢复期间按 `--disconnect-grace` 退避重试，直到轮次到达终态、`reconciliation_required`、`waiting_input`（且尚未自动转人工）、命中 `--wake-on-commentary` 新旁白或总超时才退出并向 stdout 输出单个紧凑 JSON。

退出码：0 成功，2 参数/版本问题，3 授权问题，4 冲突，5 结果未知，6 容量限制，7 节点不可用或实例改变，8 阻塞等待总超时（`wait_timeout`，stdout 仍保留最新快照 `data`），其余失败为 1。业务判断以 JSON 的 `error.code` 和收据为准。

## MCP

在支持 stdio MCP 的客户端中优先配置安装根目录的稳定转发入口 `asterhand-mcp.exe`（或开发环境下直连 `asterhand.exe`）。下例中的路径为占位值；具体外层配置位置由使用的客户端决定。

```json
{
  "mcpServers": {
    "asterhand": {
      "command": "C:\\<安装目录>\\asterhand-mcp.exe",
      "args": []
    }
  }
}
```

工具名称与 CLI 操作名称统一使用下划线规范名（`[a-zA-Z0-9_-]`），输入参数来自同一 schema；写工具的 `operation_id` 为可选字段——省略时由 `asterhand-mcp` 自动按节点规范时钟生成并随成功响应或断连 `result_unknown` 报错原样返回；若需要调用前预先固化跨进程重放身份，仍可先调用 `operations_new_id`（对应 `node_start` 传 `{"operation":"node_start"}`）再显式传入。MCP 请求编号只识别本次通信，不能替代业务操作 ID。结果在 `structuredContent` 与有界 `content[].text` 中双通道返回，业务错误设置 `isError`；守护进程短暂重启期间已注册工具清单保留不清除，仅在显式鉴权拒绝或策略撤销时即时收回。敏感操作不在工具列表内。

协作历史较长时，用 `workers_turns`（参数 `worker_id`、`limit`、`cursor`、`filter`）按开始时间从新到旧翻页查看全部轮次，`filter: "attention"` 只返回失败、取消、中断、待对账、受阻和等待中的轮次；用 `workers_result` 传 `part: "prompt"` 分页读回某一轮发起方提交的完整任务说明。`workers_get` 的 `summary` 给出轮次数、累计轮次时长与墙钟时长。创建审查类 Worker 时，可向 `workers_create` 传入 `"memory_mode": "disabled"`（默认 `"default"`），在不影响仓库 `AGENTS.md`/`CLAUDE.md` 与单 Worker 多轮恢复的前提下屏蔽跨会话历史记忆（对无原生跨会话记忆的 Harness 为安全 no-op）。

## 续改未保存内容

例如在 Codex 中说“把我正在编辑的脚本图描述补全并保存”。agent 调用 `drafts.list` 按业务目标找到编辑器，对它调用 `drafts.get`。修改返回内容后，用 `drafts.update` 提交 `draft_id`、`expected_revision` 和完整 `content`。要保存或发送，用最新修订调用 `drafts.commit`。这些写操作使用与其他工具相同的 `operation_id`。

未打开编辑器时，使用 `commands.get/patch` 等已保存对象接口。多个窗口匹配时应明确指定目标。编辑器关闭、内容变化或正在组字时，重新读取状态后决定下一步。详见[编辑器接口](draft-handoff.md)。

## 批量、长内容和恢复

批量删除命令：先用 `commands.list` 遍历全部分页并固定命令 ID/修订；按需筛选，或全选这个快照。每批最多 32 项，向 `batches.submit` 提交以下参数，随后用返回的 `batch_id` 调用 `batches.get`。CLI 用 `automation batches.submit --input <JSON文件> --operation-id <操作ID>`，MCP 调用同名工具并附 `operation_id`。更多项按相同方式分块，逐项检查收据；运行中及修订冲突的命令保留，不删除外部脚本。

```json
{
  "on_error": "continue",
  "items": [
    {"operation": "commands.delete", "arguments": {"command_id": "<命令ID>", "expected_revision": "<对象修订>"}}
  ]
}
```

`batches.submit` 接收最多 32 个 `{operation, arguments}` 项及 `on_error: stop|continue`，预检查全部项目的操作类别与授权，最多四项同时分派；`batches.get` 分页返回每项身份和收据。遇错停止不撤销已接纳项目，节点重启不自动续发未分派项目。`read.many` 接收最多 100 项只读请求，逐项返回结果和错误。单图修改是原子的，多对象批次没有整体事务或回滚。

普通响应最多 64 KiB，完整命令/草稿读取和候选校验允许 1 MiB。大图可对 `commands.get` 或 `drafts.get` 指定 `format: json_fragments`，按游标拼接 `text` 后解析 JSON；内容或修订改变会拒绝旧游标，重新读取整份快照。读取远端长消息用 `node_chat_read` 的 `message` 动作。核对工具进度时，将 `activities.next` 作为下次 `reconcile` 的 `offset`，按原值保留序号，避免大整数精度损失。

写入中断后，用 `operations.get` 查询原 `operation_id`。重复写只返回原收据；同 ID 改参数会冲突。`queued` 表示节点内存托管，`accepted`/原生回执才表示运行时接收；不要把接纳当作执行成功。未找到且超过十分钟接纳窗口的请求也不会被当成新操作重做。收据、历史和大日志的保留预算见[设计](design.md)。

普通查询不会启动离线节点。显式 `node.start` 需要已授权的安装记录，并使用 `start:` 身份：离线执行 `automation new-id node.start`，或在线调用 `operations.new_id` 并传 `{"operation":"node.start"}`。启动只复用原安装和原节点目录，重复未知请求只检查健康状态，不另起实例。未安装的开发节点不自动寻找或运行任意程序。`node.stop` 要求当前实例 ID；存在活跃工作时还须显式 `stop_active: true`。

认证、凭据、加密和配对仍由人类在原入口处理。

对于多 Harness 协作，可用只读操作 `harnesses_models` 在创建或派发 Worker 前查询支持实时目录探测的 Harness（`codex`、`claude-code`、`antigravity`）当前账号的模型列表，以及原生目录实际提供的推理档位（如 `asterhand-cli automation harnesses_models --args '{"harness_id":"codex"}'`，支持可选 `refresh: true` 与 Codex `include_hidden: true`）；`deepseek-harness` 首版声明 `supports_model_catalog: false` 并返回 `unsupported_model_catalog`，创建或派发时可直接省略 `model` 沿用其原生默认。

需要把发起方 A 当前会话上下文点时共享给目标 Worker B 时，可在 `workers_create` 中传入可选 `context_source`（如 `{"mode":"caller_session","max_bytes":65536}` 或共享同工作区既有 Worker 的 `{"mode":"worker","source_worker_id":"wkr_..."}`）：服务端在创建时确定性冻结并脱敏裁剪为 `<shared_context_snapshot readonly="true">`，于该 Worker 首次 `workers_send` 时与首轮提示词合并为单条原生请求一次性投递（B 零工具调用依赖，第 2 轮起自动复用 B 原生会话不再重发）。Windows 首版支持 `codex`（MCP `_meta` / CLI 环境变量）、`claude-code`（MCP/CLI `CLAUDE_CODE_SESSION_ID`）与 `antigravity`（CLI `--caller antigravity` 读取 `ANTIGRAVITY_CONVERSATION_ID`；MCP 仅接受宿主逐请求 `_meta["antigravity.google/conversation_id"]` 及兼容 `_meta.conversationId`，缺失时拒绝 `source_session_unverified` 并建议使用 CLI 或 `mode="worker"`）；无 `--caller` 本机全量入口使用 `caller_session` 时须显式传入 `source_harness` 与 `source_session_id`。

桌面协作面板按宿主与目标能力交集自动生效（当前支持 Codex Desktop 与 Antigravity App 各自在侧栏展示 AGY CLI、Codex CLI 与 Claude Code CLI 协作者，形成 2×3 能力交集，支持同系组合及同对话内混用切换），在 Web「设置 → 编程智能体」中按宿主分别启用，无需另装插件。启用后复用对应受管 MCP 入口，Codex Desktop 通过原生侧栏入口与 `_meta.ui.resourceUri` 展示并支持以原生表单审批 AGY、Codex CLI 与 Claude Code CLI 的单次权限请求，Antigravity App 通过右侧 `Plugins → Asterhand` 与首次派发时引导调用只读空参 `panel_open({})` 打开 `aux_pane`，权限审批在 Antigravity 下保持通过 Asterhand 右下角浮窗与 Web 编程协作者页面处理。对运行中的 Claude Code 轮次插话时，侧栏按服务端回执 `delivery_mode="tool_boundary"` 提示将在下个工具边界生效。

完整操作分类见[覆盖清单](coverage.md)，可复现测试和真实设备验收见[验证说明](../development/features/agent-automation/validation.md)。

在「设置 → 编程智能体」为 Antigravity 开启被调用权限，并在本机官方 `agy` 完成登录。创建时选择 `harness_id="antigravity"`、绝对 `workspace_root` 与 `access_mode`（`read_only` / `workspace_write`），可写档位支持与 Claude Code 一致的 `approval_mode`（默认 `auto` 自动审批、`ask_human` 放行编辑与只读 git 其余进人工队列、`strict_deny` 遇审批立即中止）。若发起方已启用协作，还可传 `context_source={"mode":"caller_session"}`。保存返回的 `worker_id`，随后用 `workers_send` 派发任务、用 `workers_wait` 等待，再用 `workers_result` 读取答案；原生业务提问通过 `elicitation/create` 接入 `workers_reply` 与人工队列；在同一个 Worker 再次发送即可继续前一轮。`harnesses_models` 返回的模型 ID 含原生变体，省略 `model` 即沿用会话默认值；`memory_mode` 仅支持 `default`。进行中的任务可用 `workers_steer` 发送原生同轮补充说明（返回 `delivery_mode="native_rpc"`；若当前轮正阻塞在权限或提问等待中会返回错误而不中断原轮）。受管会话直接在真实工作区使用原生工具并默认继承宿主 `~/.gemini` 的第三方 MCP 与 skills（仅屏蔽递归回调 `asterhand`）。详见[Antigravity Worker](../development/features/antigravity-worker/plan.md)。

### 为 Codex Worker 选择速度

先调用 `harnesses_models`，参数为 `{"harness_id":"codex","refresh":true}`。每个模型的 `supported_service_tiers` 列出可指定的速度。若缺少该列表，说明当前 CLI 没有报告可用档位。使用支持 `serviceTierForTurn` 的 Codex CLI，例如 0.177.4。

以下为 CLI 和 MCP 共用的参数示例。用本机项目的绝对路径和创建返回的 Worker ID 替换占位值。

| 操作 | 参数 |
|---|---|
| `workers_create` | `{"harness_id":"codex","workspace_root":"<项目绝对路径>","service_tier":"fast"}` |
| `workers_send` | `{"worker_id":"<Worker ID>","prompt":"检查改动","service_tier":"standard"}` |
| `workers_wait` | `{"turn_id":"<第一轮 Turn ID>"}` |
| `workers_send` | `{"worker_id":"<Worker ID>","prompt":"复查测试"}` |

第一轮使用标准速度；待第一轮完成后再发第二轮，第二轮恢复 Worker 的 Fast。Fast 可能消耗更多额度。创建时省略或填写 `inherit` 沿用 Codex 的设置，发送时省略或填写 `inherit` 沿用 Worker 设置。显式选择 `standard` 可以覆盖个人配置里的 Fast。速度和 `reasoning_effort` 可分别设置。

## 发送与下载普通文件

CLI 与 MCP 使用相同的操作和参数。大块数据可通过 CLI 的 `--input -` 传 JSON，避免命令行长度限制。每次写操作使用独立操作 ID，同一次写的结果不明时只按原 ID 核对。

1. 沿用有权限的 `conversation_id`。新建本机会话用 `conversations_create`。新建配对会话用 `node_chat_prepare`，需要新建会话范围及 execute。所有配对操作使用相同的 `target_node_id`、`role_id` 和准备好的会话。
2. 以 edit 调用 `conversations_file_upload` 或 `node_chat_file_upload`，传 `conversation_id` 和 `transfer`。例如首块可用 `{"name":"sample.bin","size":3,"data":"AAEC","final":true}`。每块原始数据最多 61440 字节，分别 Base64 编码。首块可附十六进制小写 `sha256`，空文件传 `size=0`、`final=true`。后续块按返回的 `id` 和 `next` 填 `id` 和 `offset`，仅最后一块传 `final=true`。只传 `transfer.id` 查询偏移和完成状态。
3. 发往配对会话时，以 execute 对每个普通文件调用 `node_chat_file_sync`，传本机 `transfer.id` 和上一次同步返回的 `next` 作为 `offset`，首次为零，直到 `done=true`。暂停后可续传。主动清理对端部分用 `node_chat_file_cancel` 并只传 `transfer.id`。移除本机无引用的暂存用 edit 和 `conversations_file_discard` 或 `node_chat_file_discard`。
4. 以 execute 调用 `conversations_send` 或 `node_chat_send`。在 `attachment_ids` 按顺序传入本机暂存的文件和图片 ID，合计最多四件，可省略 `text`。不要同时传 `image_ids`。保留原发送操作 ID 核对结果，未完成传输时先恢复传输。
5. 以 read 从 `messages_list` 或 `node_chat_read` 的 `history` 取得 `type=file` 的 `blocks[].image`，其中含会话内下载 ID、长度与 SHA-256。用 `conversations_file_read` 传会话及 `transfer.id`、`transfer.offset`。配对节点用 `node_chat_read`，传 `action=file_read` 和 `transfer.variant=file`。配对结果从 `data.media` 取块，本机从 `data` 取块。分别解码各块的 `data`，按 `next` 续读至 `done`，核对总长度及摘要。MCP 二进制结果在 `structuredContent` 中，文本摘要不重复原件内容。

## 聊天图片

快捷输入的文字草稿接口只处理纯文字。添加附件期间或草稿已有附件时，读取、修改和提交该草稿会返回 `busy`。附件移除后需要重新读取修订，再修改正文。

使用有 conversations 目标授权的客户端。以 edit 调用 `conversations_image_upload`，传入 `conversation_id` 和 `transfer`。首块含 `name` 和 `data`（每块最多 24576 个原始字节，单独 Base64 编码），后续块传返回的 `id` 和以 `next` 为值的 `offset`。末块加 `final: true`。每块具有独立操作 ID。获得 `image.id` 后，同一客户端以 execute 调用 `conversations_send`，指定同一会话、`text`（仅图时传空字符串）、`image_ids` 数组，最多四张。

以 read 调用 `messages_list`，从 `blocks[].image` 获取附件。用 `conversations_image_read` 的 `conversation_id` 和 `transfer`（`id`、`offset`、`variant` 取 thumbnail、preview 或 original）分块读取。首块 offset 为零，逐块解码 data，按 next 继续至 done。重放原操作前按现有回执机制核对。

`conversations_send` 可选 `quality` 值为 `auto`、`low`、`high`，表示给模型的图像质量偏好。读取 preview 时可附加 `transfer.channel` 为 rgba、rgb、r、g、b、a，各块保持相同。复制视图等价于读取该 PNG，另存原件使用 original。

读取 DDS 的 `transfer` 可传从零开始的 `mip`、`layer`、`slice` 和 `face`（+X、-X、+Y、-Y、+Z、-Z）。预览浮点图可指定整数 `exposure`（-16 至 16）。使用 `variant: "pixel"` 并传入左上角起算的 `x`、`y` 读取所选表面的源像素，返回 `rgba` 四个数，返回的 `sample_format` 表示取样精度。`unorm8`、`unorm16` 归一化到 0 至 1，`float` 保留浮点或有符号归一化数据的范围。取样时省略显示通道、曝光和偏移量。

在[本机生图服务](../development/features/chat-images/plan.md#ast-chat-hdr-浮点贴图和可选生图)已启用时，用 execute 调用 `conversations_image_generate`，传 `conversation_id` 和 `prompt`（最多 4096 个 UTF-8 字节）。返回一张尚未发送的附件，仍需调用 `conversations_send` 才会进入模型对话。自动化客户端的请求超时为 40 秒，本机生成服务的请求可持续 80 秒。客户端超时后，节点会继续处理已接收的操作。先用原操作 ID 查询回执，成功后用结果摘要中的 `image_id` 读取或发送图片，避免重复生成。
