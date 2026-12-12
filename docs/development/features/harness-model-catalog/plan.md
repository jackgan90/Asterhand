# 协作 Harness 原生实时模型列表查询计划（`harness-model-catalog`）

## 基本信息

- **功能名称**：`harness-model-catalog`（协作 Harness 原生实时模型列表只读探测与公共查询操作 `harnesses_models`）
- **目标与用户价值**：
  1. 让主控 Agent 在调用 `workers_create` 或 `workers_send` 之前，通过统一只读入口查询目标 Harness 当前本机账号实际可用的原生模型列表、目录默认模型与各模型支持的 `reasoning_effort` 档位，避免传入不支持的模型名导致异步轮次失败；
  2. 严守 Asterhand 零凭据侵入与原生流程尊重边界：不接管各 Harness 的登录认证方式、不读取或代理任何第三方 OAuth/API 凭据文件、不维护第三方静态模型目录、也不修改或硬拦截各 Harness 自身可用模型集合；在现有固定版本无法同时满足“零凭据读入 + 零会话/配置污染”的 Harness 上诚实声明不支持实时探测；
  3. 吸收外部同类 Harness 适配器项目（`pingdotgg/t3code`、`NanmiCoder/cc-haha` 的非接管 ACP 路径）的工程实践，落实被动健康检查纪律、严格隔离探测、挂起态前准入（`AdmitResume`）、单飞去重（singleflight）、短 TTL 内存缓存与按公共 64 KiB 上限先行的预算裁剪。
- **状态及实施授权范围**：已完成代码实现、工程测试、本机真实 CLI 隔离验证、独立代码审查收敛及用户验收。
- **关联 Rxx / Cxx / 领域需求 ID**：
  - 拟新增领域需求：`EXEC-HARNESS-13`（[执行器需求](../../../executors/requirements.md)）、`AUTO-HARNESS-08`（[自动化需求](../../../automation/requirements.md)）；
  - 关联既有需求：`EXEC-HARNESS-02`、`EXEC-HARNESS-03`、`EXEC-HARNESS-04`、`EXEC-HARNESS-06`、`EXEC-HARNESS-08`、`AUTO-HARNESS-01`、`AUTO-HARNESS-02`、`AUTO-HARNESS-03`、`AUTO-HARNESS-05`、`AUTO-02`、`AUTO-03`、`AUTO-04`、`AUTO-18`、`AUTO-19`。
- **相关领域 requirements / design 链接**：
  - [执行器需求](../../../executors/requirements.md)、[执行器设计](../../../executors/design.md)、[执行器 ADR-008](../../../executors/adr/008-multi-harness-broker-and-native-adapters.md)
  - [自动化需求](../../../automation/requirements.md)、[自动化设计](../../../automation/design.md)、[日常操作覆盖清单](../../../automation/coverage.md)、[CLI 与 MCP 使用](../../../automation/usage.md)
  - [多 Coding Harness 中介计划](../multi-harness-broker/plan.md)、[协议预检记录](../multi-harness-broker/preflight.md)、[开发路线图](../../roadmap.md)

---

## 前置调研与实测依据

### 1. 无效模型名在当前项目中的实际行为（代码核对 + 本机锁定版本实测）

当前代码链路中，`workers_create`（[internal/workers/service.go](../../../../internal/workers/service.go)）与 `workers_send` 仅对 `model` 做 `strings.TrimSpace` 透传，不做白名单校验，接纳后落库并在后台异步启动子进程（[internal/workers/service_runner.go](../../../../internal/workers/service_runner.go)）。在隔离临时工作区传入无效模型名实测三家当前锁定版本，**均不会静默回退到默认模型，全部以失败结束**：

| Harness（锁定版本） | 失败阶段 | 原生错误表现 | Asterhand 落盘结果 |
|---|---|---|---|
| **Codex**（`codex-cli 0.171.0`） | `thread/start` 与 `turn/start` 均放行；发起上游推理请求后失败 | 通知 `error` + `turn/completed(status="failed", codexErrorInfo="modelNotFound")` | `state="failed"`，`error_code="native_turn_error"` |
| **Claude Code**（`2.1.330`） | `initialize` 放行；发送首条消息后由服务端拒绝 | `result(is_error=true, api_error_status=400)`，stderr 含 `[claude-code:unrecognized_model]` | `state="failed"`，`error_code="claude_turn_failed"` |
| **DeepSeek Harness**（`0.2.2-rc.5`） | 本地 `spawnAndInit` 阶段调用 `session/set_config_option(configId="model")` 时立即拒绝 | JSON-RPC `-32602: Invalid params: unknown model option` | `state="failed"`，`error_code="adapter_start_failed"` |

### 2. 不侵入登录态的三家协议探测实测与首版边界裁定

利用各家现有官方受管双向协议（不读取第三方凭据文件、不发送任何推理提示词），本机实测与上游源码核对结论如下：

| Harness | 隔离方式与协议实测结论 | 首版纳管决定 |
|---|---|---|
| **Codex**（`codex-cli 0.171.0`） | 在独立空临时 `cwd` 启动 `codex app-server --disable hooks --disable plugins --disable apps -c mcp_servers.asterhand={command='disabled',enabled=false} -c features.memories=false` → `initialize` → `initialized` → `account/read({"refreshToken":false})` → 翻页 `model/list({includeHidden, cursor})`；实测返回 `userAgent`（`0.171.0`）、`requiresOpenaiAuth=true` 与 10 可见 + 2 隐藏模型；不调 `config/read`、不调 `thread/start`/`turn/start`、不创建会话文件 | **纳入首版**（`supports_model_catalog: true`） |
| **Claude Code**（`2.1.330`） | 在独立空临时 `cwd` 启动 `claude -p --verbose --input-format stream-json --output-format stream-json --no-chrome --strict-mcp-config --mcp-config '{"mcpServers":{}}' --setting-sources user --disable-slash-commands --tools "" --settings '{"disableAllHooks":true}'` → `control_request(subtype:"initialize")`；实测关闭项目/本地配置、斜杠命令、工具与用户 Hook 后仍完整返回 5 项 `models`（`commands=0`）与 `claude_code_version`；`resolvedModel`（如 `anthropic/claude-haiku-5.5`）亦可直接传 `--model` 执行；诚实声明 CLI 标志无法覆写管理员企业级 `managed-settings.json` / `managed-mcp.json` / `allowManagedHooksOnly` | **纳入首版**（`supports_model_catalog: true`） |
| **DeepSeek Harness**（`0.2.2-rc.5`） | 虽可经 `dsh --profile acp` 的 `session/new` 获取 `configOptions`，但上游源码与实测确认：① `session/new` 在回包前显式 `flush` 持久化空会话至 `$DSH_HOME/sessions` 与 `$DSH_HOME/storages`；② `prepareProfile` 每次启动重写 `$DSH_HOME/profiles/acp/cordis.yml`；③ 用 `--dump-config` 前置校验 `--patch` 生效会把含潜在明文 `apiKey` 的完整配置树输出给 Asterhand，直接违反零凭据进入进程边界 | **首版诚实声明不支持**（`supports_model_catalog: false`），不启动 `dsh`；待上游提供独立只读零落盘模型查询 RPC 后再接入 |

### 3. 同类开源项目调研与取舍（`pingdotgg/t3code` 与 `NanmiCoder/cc-haha`）

1. **`pingdotgg/t3code`**：
   - **吸收点**：被动健康检查纪律（`harnesses_list` 绝不隐式拉起探测进程）；Codex 先查 `account/read` 判未登录并按 `nextCursor` 翻页 `model/list`；Claude 标注 `"default"` 哨兵语义与 `may_be_incomplete`；
   - **明确不采用**：不维护自带静态 `model-manifest.json`，不接管 OAuth Token 直连 HTTP `/v1/models`。
2. **`NanmiCoder/cc-haha`**：
   - **明确不采用**：其接管 OAuth/API Key 直连 HTTP `/models` 的主路线违背 Asterhand 零凭据侵入原则；
   - **吸收点（仅其非接管 ACP 路径工程实践）**：并发单飞合并（singleflight）、隔离临时目录执行、Windows 进程树强杀（Asterhand 复用具名 `JobObject`）与临时目录有限次重试清理。

---

## 范围

### 本次实现

1. **能力画像声明（`internal/harnesses/types.go`、`internal/harnesses/service.go`）**：
   - 在 `harnesses.Capabilities` 新增只读字段 `SupportsModelCatalog bool`（`json:"supports_model_catalog"`），在 `StaticCapabilities` 中如实声明：
     - `codex`：`true`
     - `claude-code`：`true`
     - `deepseek-harness`：`false`
     - `antigravity`：`true`，通过[官方 CLI Worker](../antigravity-worker/plan.md)执行 `agy models`。
   - 在 `harnesses.Service` 维护受 `harnesses.Service.mu` 保护的 `workerEpochs map[string]uint64` 与回调式策略闸门：
     - `UpdatePolicy` 在持有 `harnesses.Service.mu` 写锁提交 `wasWorker && !p.CollabWorkerEnabled`（关闭 Worker 授权）的**同一临界区内**递增 `workerEpochs[harnessID]`；解锁后再调用 `OnRevokeWorker` 回调（`OnRevokeWorker` 仅按已失效旧代际精确取消并强杀旧探测，绝不误杀解锁后快速重开的新一代探测）；
     - 新增 `WithWorkerPolicyAdmit(harnessID string, fn func(enabled bool, epoch uint64) error) error`（零磁盘与子进程 I/O）：获取 `harnesses.Service.mu.RLock()`，将当前 `(p.CollabWorkerEnabled, workerEpochs[harnessID])` 传入 `fn` 并**在持读锁期间同步执行完 `fn` 再 `RUnlock()`**。严格维持 `workers.Service.mu` → `harnesses.Service.mu.RLock()` 单向无环锁序（`UpdatePolicy` 绝不在持 `harnesses.Service.mu` 锁时获取 `workers.Service.mu`）。

2. **架构分层、受管 Launcher 与平台边界（`internal/workers`）**：
   - 模型探测、单飞合并（singleflight）、撤权代际校验与短 TTL 内存缓存均归属 `internal/workers`（`internal/workers` 单向依赖 `internal/harnesses`，反向引入会成环）；
   - 在 `internal/workers/process_windows.go` 新增 `spawnManagedProcessWithAdmit(..., admit func(*managedProc, func() error) error)`，接入 `userprocess.SpawnConfig.AfterSuspended` 与 `AdmitResume`（原 `spawnManagedProcess` 作为薄封装保持兼容）：
     - 在 `AfterSuspended(procHandle)` 先将 `procHandle` 绑定至 `managedProc`（确保底层拒绝恢复或出错时不会丢失句柄归属）；
     - 在 `AdmitResume(resumeFn)` 内持 `workers.Service.mu` 并嵌套调用 `s.harnesses.WithWorkerPolicyAdmit(harnessID, func(enabled bool, epoch uint64) error { ... })`：在**同时持有 `workers.Service.mu` 与 `harnesses.Service.mu.RLock()` 的原子临界区内**核对 `!s.stopping && !s.closed && probeCtx.Err() == nil && enabled && epoch == startEpoch`，登记该次探测的 `managedProc`（绑定其 `startEpoch`）并在持锁期间执行 `resumeFn()`（若 `resumeFn()` 失败立即摘除登记）；
     - `userprocess.SpawnAttachedJob` 返回任意错误时，确保显式关闭 `res.Process`（若非 0）、`job` 与全部管道句柄（`inW`、`outR`、`errR`），杜绝成功或失败路径上的句柄泄漏；
   - 在 [模型目录类型](../../../../internal/workers/model_catalog_types.go)中定义可选扩展接口 `ModelCatalogAdapter`：
     ```go
     type ModelCatalogAdapter interface {
         ProbeModels(ctx context.Context, spec ModelProbeSpec) (HarnessModelCatalog, error)
     }
     ```
     首版由 `CodexAdapter`、`ClaudeAdapter` 各自实现，通过 `workers.Service.ListHarnessModels(ctx, HarnessModelsQuery)` 提供共享业务能力；
   - **平台支持边界**：受管探测依赖 Windows `OrdinaryToken` + 具名 `JobObject` + `AdmitResume`；非 Windows 平台当前受管 launcher（`internal/workers/process_other.go`）明确不支持，调用如实返回 `probe_failed` / 不可用。

3. **公共自动化操作 `harnesses_models`（`internal/app/automation_harnesses.go`、`internal/automation/`）**：
   - 归属 `ToolsetCollab`，`Role: "read"`，`Write: false`，鉴权复用 `automation_harnesses.go` 的 `scopeHarnesses(p, strings.TrimSpace(v.HarnessID))`；CLI 与 MCP 共用同一定义与输出 Schema（在 `describeHarnessAutomationResults` 登记）；
   - **入参 `harnessesModelsInput`**：
     - `harness_id`（必填，Schema 为 `string`，描述列明已知 ID：`codex`、`claude-code`、`deepseek-harness`、`antigravity`；不设强拒绝未知值的 Schema `enum`，由服务端统一返回明确错误码）；
     - `refresh`（可选 `bool`，默认 `false`，绕过已完成内存缓存强制实探）；
     - `include_hidden`（可选 `bool`，默认 `false`；仅对 Codex 生效，控制 `model/list` 的 `includeHidden`；Claude Code 原生无隐藏模型分层，请求携带 `include_hidden=true` 按规范化普通视图返回且不报错）。
   - **确定性前置校验与错误优先级**（命中前六项时**绝不启动任何子进程**）：
     1. 空 `harness_id` → `invalid_parameters`；
     2. 未知 `harness_id`（不在 `KnownHarnessIDs()`）→ `not_found`；
     3. 不支持 Worker 的 Harness（`!caps.SupportsWorker` 或未注册适配器）→ `unsupported_worker`；
     4. 不支持实时模型目录探测的 Harness（如 `deepseek-harness`，`!caps.SupportsModelCatalog`）→ `unsupported_model_catalog`（提示直接省略 `model` 沿用原生默认）；
     5. 目标 Harness `collab_worker_enabled == false`（通过 `s.harnesses.IsWorkerEnabled(harnessID)` 校验并取得授权可执行路径，**不调用 `harnesses.Get` 以免触发 MCP 观察与未受管 `probeVersion`**）→ `forbidden`；
     6. 未检测到可执行文件（`exe == ""`）或节点正处于停机状态（`s.stopping || s.closed`）→ `unavailable`；
     7. 调用方自身取消/超时或探测异常 → `cancelled` / `probe_failed`（`probe_failed` 在 CLI 下返回退出码 `1`，参见 `internal/automation/cli.go`）。
   - **版本来源与缓存键策略**：
     - 探测过程**不调用 `harnesses.Service.probeVersion`**（不脱离受管生命周期另起 `--version` 子进程）；
     - 缓存键使用零子进程开销的文件指纹：`(harness_id, canonical_exe_path, file_size, file_mod_unix_nano, normalized_include_hidden)`；对直接二进制路径（如 `claude.exe`）可在替换升级时自动失效；**诚实边界**：对于 `.cmd` 包装器（如 `codex.cmd`），底层实际运行时升级时包装器文件大小与修改时间可能保持不变，此类情形依赖 5 分钟 TTL 或显式 `refresh=true` 失效；
     - 响应展示的 `version` 字段直接从本次受管探测自身的握手响应中提取（Codex `initialize.userAgent`、Claude `control_response.response.claude_code_version`，缺失则省略）。
   - **响应结构 `HarnessModelCatalog` 与领域预算**：
     - 状态语义：`status` 为 `"ready"`（表示原生目录已成功获取；不代表后续上游推理必然有配额）或 `"login_required"`（成功信封返回结构化提示、空 `models`、固定脱敏 `message` 与 `next_step`，不伪造静态表）；启动失败、协议异常、不可确认停止或超时返回 `automation.Fail("probe_failed", <固定脱敏提示>)`。
     - 字段定义：
       - `harness_id` (`string`)、`version` (`string`, omitempty)
       - `status` (`"ready"` | `"login_required"`)、`message` (`string`, omitempty)
       - `source` (`"live_probe"` | `"cache"`)、`cached` (`bool`)、`checked_at` (RFC3339)、`age_seconds` (`int`)
       - `default_model` (`string`, omitempty)、`default_model_source` (`"catalog_default"` | `"native_alias"`, omitempty)、`default_reasoning_effort` (`string`, omitempty)
       - `may_be_incomplete` (`bool`)、`upstream_truncated` (`bool`, omitempty)、`truncated` (`bool`, omitempty)、`total_models` (`int`, omitempty)
       - `models` (`[]HarnessModelInfo`)：`id`、`aliases`（`[]string`, omitempty）、`resolved_model`（`string`, omitempty）、`display_name`（`string`, omitempty）、`description`（`string`, omitempty）、`is_default`（`bool`, omitempty）、`is_default_alias`（`bool`, omitempty）、`hidden`（`bool`, omitempty）、`reasoning_efforts_known`（`bool`, omitempty）、`default_reasoning_effort`（`string`, omitempty）、`supported_reasoning_efforts`（`[]string`, omitempty）
       - `warnings` (`[]string`, omitempty)、`next_step` (`string`)
     - **区分上游枚举截断与本地 44 KiB 响应裁剪（先于 64 KiB `automation.MaxResponse`）**：
       - 只要上游枚举因达到上限（10 页或 256 条）**丢弃了任意一条上游模型**，即置 `upstream_truncated=true` 与 `may_be_incomplete=true` 并附显式 `warnings`——**包括最后一页 `nextCursor == ""` 但累计条数超过 256（例如 250+10=260 丢弃 4 条）的情况**；此时若 `nextCursor == ""` 则已知准确总数（填充 `total_models = 260`），若 `nextCursor != ""` 则因上游总数未知而省略 `total_models`；
       - 原生单行/单帧读取上限 8 MiB，单模型 `description` 截断上限 UTF-8 安全 240 字节；
       - 返回前按实际 `json.Marshal` 字节数控制 `HarnessModelCatalog` 体积 `<= 44 KiB`（绝不触发 `registry.go` 64 KiB 硬上限清空 `Data`）：
         - **硬不变量：本地裁剪绝不修改或截断已输出条目的 `id` 字符串**；
         - 裁剪顺序：① 清空或缩短长 `description` → ② 移除可选 `aliases` → ③ 按“默认条目优先 → 非隐藏条目优先 → 原顺序”保留头部条目并丢弃尾部条目，置 `truncated=true`；若包含默认条目在内的某单个超长条目即使剥离描述和别名后仍单独超预算，**须连同顶层 `default_model`、`default_model_source` 与 `default_reasoning_effort` 一并清空省略**，置 `truncated=true` + warning，确保整包始终 `<= 44 KiB` 且不引用已丢弃的超大字符串；
       - [MCP 文本入口](../../../../internal/automation/mcp_text.go)沿用 `harnesses_*` 富文本分支，[文本大小控制](../../../../internal/automation/mcp_text_budget.go)将单条文本限制在 48 KiB 以内。[模型目录格式化](../../../../internal/automation/mcp_text_models.go)在请求 `include_hidden=true` 且条目 `hidden=true` 时标注 `[hidden]`，超预算时优先保留 `harness_id`、`status`、`default_model` 与可用头部模型 ID。
     - `internal/automation/mcp.go`：`ToolsetCollab` 系统引导补充在指定非默认模型前调用 `harnesses_models`。

4. **两家（Codex & Claude Code）隔离只读探测与字段契约**：
   - **安全、隔离与脱敏统一纪律**：
     - 全部探测进程仅在 Asterhand 新建的**非项目空临时目录**中运行；
     - 严格限制单次探测允许发送的协议方法清单（严禁发送推理 prompt、创建真实任务或调用工具）；
     - **严禁读取第三方凭据文件或宿主配置文件明文**；公开错误消息使用固定脱敏文案（禁止把子进程原始 `stderr` 或未知 RPC 错误正文透传给 `automation.Fail`）。
   - **Codex（`internal/workers/codex_model_probe.go`）**：
     - **零配置泄密边界**：首版**不调用 `config/read`**；`default_model` 来自 `model/list` 的 `isDefault=true` 条目并标 `default_model_source="catalog_default"`；
     - 启动参数：`app-server --disable hooks --disable plugins --disable apps -c mcp_servers.asterhand={command='disabled',enabled=false} -c features.memories=false`；
     - 协议序列：`initialize(experimentalApi:true)` → `initialized` → `account/read({"refreshToken":false})`（严格按 `ID != nil && Method == ""` 匹配响应）；
     - 未登录判定：仅当 `account/read` 返回合法结构且 `requiresOpenaiAuth == true && account == nil` 时返回 `status="login_required"`（缺关键字段按 `probe_failed`）；
     - 翻页与字段映射：循环 `model/list({includeHidden, cursor})`（最多 10 页 / 256 条）；以 `model` 为主派发 `id`；**仅当原生 `id != model` 且确认该原生 `id` 可合法派发时才列入 `aliases`，否则省略**；映射 `displayName`、`description`、`isDefault`、`hidden`、`defaultReasoningEffort`、`supportedReasoningEfforts`（`reasoning_efforts_known=true`）；若 `!includeHidden` 或 `upstream_truncated` 则 `may_be_incomplete=true`；
     - 总探测上限 20s。
   - **Claude Code（`internal/workers/claude_model_probe.go`）**：
     - 启动参数：`claude -p --verbose --input-format stream-json --output-format stream-json --no-chrome --strict-mcp-config --mcp-config '{"mcpServers":{}}' --setting-sources user --disable-slash-commands --tools "" --settings '{"disableAllHooks":true}'`（不使用 `--restricted`，保留用户认证与自定义端点），环境复用 `sanitizedWorkerEnv()`；
     - **受管企业策略诚实边界**：CLI 标志可禁用用户/项目/本地 Hook 与非托管 MCP，但不能覆写宿主管理员部署的企业 `managed-settings.json` / `managed-mcp.json` / `allowManagedHooksOnly`；文档如实声明此前提；
     - 仅发送 `control_request(subtype:"initialize")`（总探测上限 20s），收到后立即关闭 stdin 并回收进程；仅白名单解码 `response.response.models` 与 `claude_code_version`（绝不读取或输出 `account.email`、订阅信息或 token）；
     - 未登录判定：仅在命中明确原生未登录信号（`not logged in`、`please run /login`、`authentication_error`、`unauthorized`）时映射 `status="login_required"`，其余初始化错误返回 `probe_failed`；
     - **哨兵与派发语义**：`value == "default"` 标 `is_default: true`、`is_default_alias: true`、`resolved_model` 为实际模型，`default_model_source="native_alias"`，`next_step` 说明新建 Worker 建议省略 `model`，向已有明确 `model` 的 Worker 派发临时覆盖请传具体模型（或 `resolved_model`）；其余条目 `id = value`（首推稳定别名）、`resolved_model = resolvedModel`、`aliases` 收录非空且不同于 `id` 的 `resolvedModel`（已实测可直接 `--model` 派发）；标 `reasoning_efforts_known: true` 与 `may_be_incomplete: true`。

5. **缓存、并发槽位、撤权代际与停机中断阻塞 I/O（`internal/workers/model_catalog.go`、`service_lifecycle.go`）**：
   - **纯受控探测（无生产会话被动学习）**：所有结果严格来自受控隔离探测（`source`: `"live_probe"` | `"cache"`）；
   - **内存缓存（v1 不落盘）**：TTL 5 分钟，LRU 上限 16 键；仅 `status == "ready"`、**进程停止已确认**（未触发 `ErrProcessStopUnconfirmed`）且发布前代际复核通过时才写入缓存；实探确认 `login_required`（且停机确认、代际一致）时驱逐同 Harness 旧 `ready` 缓存；外部同版本切换账号允许最多 5 分钟陈旧窗口，传 `refresh=true` 立即强制实探；
   - **单飞与跨视图并发契约**：
     - 同一缓存键的并发请求（含同键的 `refresh=true` 与另一在途 `refresh=true` 探测）经 singleflight 合并为 1 次探测并广播同一结果；`refresh=true` 绕过已完成缓存（若同键已有未结束的旧 `!refresh` 在途探测，不复用旧在途而排队/启动新的实时探测）；
     - 同一 Harness 的不同缓存键（如 Codex `include_hidden=false` 与 `include_hidden=true` 并发）经**每 Harness 1 槽 FIFO 互斥等待**排队执行（等待至多到调用方 `ctx.Done()`，**不立刻报错 `capacity`**）；全节点同时探测槽位上限 4 个（同样排队等待至多到调用方 `ctx.Done()`）；
   - **撤权代际、`AdmitResume` 与停机打断阻塞 I/O**：
     - 维护服务级 `probeCtx` / `probeCancel`（由 `BeginStop` 与 `Close` 立即停止接纳并同步触发）与按 `harnessID` 登记的 `activeProbes` 句柄表（每条记录保存启动前经 `WithWorkerPolicyAdmit` 取得的 `startEpoch`）；
     - `UpdatePolicy` 提交关闭时在 `harnesses.Service.mu` 写锁内递增 `workerEpochs[harnessID]`，解锁后调用的 `RevokeWorkerHarness(harnessID)` 仅按 `< 当前最新代际`（`epoch < latestEpoch`）精准取消并异步 `Kill()` 旧 `activeProbes` 同时清空缓存（绝不误杀解锁后快速重开的新一代探测）；
     - `AdmitResume` 与写入缓存/发布结果前均持 `workers.Service.mu` 嵌套 `WithWorkerPolicyAdmit` 在双锁原子临界区内校验 `!s.stopping && !s.closed && enabled && epoch == startEpoch` 后再分别执行 `resumeFn()` 或写入缓存并裁决可发布（彻底消除 `UpdatePolicy` 释放写锁与调用撤权回调之间的窗口，以及撤权回调被挂起/延迟期间快速重开导致旧探测恢复进程或写回缓存的竞态）；
     - 每个在途探测挂接独立取消监听协程——一旦 `probeCtx` 取消、`RevokeWorkerHarness` 触发或探测超时到期，**立即异步调用 `proc.Kill()`**（关闭 stdin 管道并调用 `TerminateJobObject`），立刻打断可能阻塞在内核 `WriteFile` / `ReadFile` 上的同步 `stdin.Write` 或 `stdout.Read`，确保 `s.wg` 在 `App.Close` 15s 预算内确定排空；
     - **Windows 清理顺序与不可确认停止**：协议 close 超时后 `Kill()` → 等待根进程退出与 JobObject 活跃进程清零（若返回 `ErrProcessStopUnconfirmed`，使错误可观测且**严禁将该次结果写入缓存**）→ 关闭管道 → 有界退避重试清理临时目录（处理 `EBUSY`）。

### 明确非目标

- 首版不对 `deepseek-harness` 执行冷启或实时探测（`supports_model_catalog: false`）；
- 不在 `harnesses_list`、`harnesses_get` 或 `/api/harnesses/status` 中隐式触发模型探测；
- 不读写第三方凭据文件，不调用 Codex `config/read`，不读取 `$CODEX_HOME/models_cache.json`；
- 不维护静态/远端第三方模型目录（不引入 `model-manifest.json`）；
- 不对 `workers_create` / `workers_send` 的 `model` 做白名单强拦截；
- 本期不新增 Web 前端下拉表单或新的 `/api/...` HTTP 路由；
- 既有 `DeepSeekAdapter.OpenThread` 坏 `w.Model` 阻塞后续覆盖与 `CodexAdapter` 首次失败写 `NativeDefaultModel` 保持独立排期，不耦合进本 feature。

### 验收用例及预期可见结果

1. **三家能力声明与两家实时只读探测**：
   - `harnesses_list` / `harnesses_get` 返回 `supports_model_catalog`（`codex=true`、`claude-code=true`、`antigravity=true`、`deepseek-harness=false`）；
   - Codex 与 Claude Code 探测返回 `status="ready"` 与完整元数据、零对话落盘；Claude 夹具实测探测期间 user hook 不被触发。
2. **DeepSeek 诚实拒绝与完整错误优先级**：
   - 空 ID→`invalid_parameters`、未知 ID→`not_found`、未支持 Worker 的 Harness→`unsupported_worker`、`deepseek-harness`→`unsupported_model_catalog`（不启动 `dsh`、不触碰 `$DSH_HOME`）、`collab_worker_enabled=false`→`forbidden`（零子进程启动）、缺可执行文件/停机→`unavailable`、非 Windows launcher 明确报错。
3. **基于真实 `UpdatePolicy` 的撤权、阻塞 I/O 停机与迟到窗口测试**：
   - **挂起撤权测试**：子进程停在 `AdmitResume` 挂起态时调用 `harnesses.Service.UpdatePolicy` 关闭 `collab_worker_enabled`，验证子进程从未恢复执行且句柄无泄漏；
   - **阻塞 stdin 停机测试**：模拟子进程停止读取 stdin 导致写端阻塞，触发 `BeginStop`/`Close` 后在停机预算内强杀进程树并排空返回；
   - **撤权后快速重开及刻意挂起撤权回调测试**：在旧探测处于 `AdmitResume` 挂起或即将返回结果时，刻意挂起/延迟 `OnRevokeWorker` 回调并通过 `UpdatePolicy` 依次执行关闭与快速重开 `collab_worker_enabled`，验证旧代际探测既无法在 `AdmitResume` 恢复执行，也无法发布迟到结果或写回缓存；同时验证迟到撤权回调不会误杀重开后启动的新一代探测；
   - **不可确认停止**：模拟 `ErrProcessStopUnconfirmed` 时可观测失败且不写缓存；同键并发 singleflight 与 Codex 跨视图 FIFO 排队均正常工作。
4. **上游截断、44 KiB 预算裁剪与 CLI/MCP 一致性**：
   - 模拟最后一页 250+10=260（`nextCursor == ""`）与满页仍有 `nextCursor != ""` 两种超 256 上限场景，均正确置 `upstream_truncated=true`、`may_be_incomplete=true`，仅前者填充 `total_models=260`；
   - 模拟默认模型自身 `id` 超大导致需被丢弃时，同步清空顶层 `default_model`/`default_model_source`/`default_reasoning_effort`，确保序列化始终 `<= 44 KiB` 且已保留条目 `id` 不被截断；
   - `probe_failed` 在 CLI 下退出码为 `1`，验证 CLI JSON 与 MCP `structuredContent` 等价性、MCP 48 KiB 文本投影（含 `[hidden]` 标记）、旧 MCP host 热同步与不硬拦截透传。

---

## 实施与文档同步

- **实施步骤**：
  1. 先同步更新相关领域 `requirements.md` 与 `design.md`（按 [开发流程](../../workflow.md) 先规范后实现）；
  2. 在 `internal/harnesses/` 新增 `Capabilities.SupportsModelCatalog`、`workerEpochs`、`WorkerPolicySnapshot` 与 `WithWorkerPolicySnapshot`（兼保留 `WithWorkerPolicyAdmit`；`UpdatePolicy` 持久化成功后再提交内存状态与 `workerEpochs` 递增）；
  3. 在 `internal/workers/` 扩展 `process_windows.go`（`spawnManagedProcessWithAdmit` + `AfterSuspended`/`AdmitResume` + 失败及停止确认清理）与 `process_other.go`，新增 `model_catalog.go`、`model_catalog_budget.go`、`codex_model_probe.go`、`claude_model_probe.go`，并接入 `types.go`、`service.go`、`service_lifecycle.go`；
  4. 在 `internal/app/automation_harnesses.go`、`internal/automation/mcp.go`、`internal/automation/mcp_text.go`、`contracts/automation-coverage.json` 注册与登记 `harnesses_models`；
  5. 编写确定性单测、回归及自动化测试（`internal/harnesses/service_test.go`、`internal/workers/model_catalog_test.go`、`internal/workers/model_catalog_regression_test.go`、`internal/workers/model_catalog_live_test.go`、`internal/automation/mcp_text_test.go`、`internal/app/automation_harnesses_models_test.go`）并执行本机真实 CLI 隔离验收。
- **必须更新的领域文档及实质内容**：
  - [执行器需求](../../../executors/requirements.md)：新增 `EXEC-HARNESS-13`（`supports_model_catalog` 声明、Codex/Claude 只读实时探测契约、DeepSeek 首版诚实声明不支持的原因、`AdmitResume` 与阻塞 I/O 停机打断、不硬拦截透传）；
  - [执行器设计](../../../executors/design.md)：补充 `ModelCatalogAdapter`、Codex/Claude 探测协议与隔离边界、领域裁剪与上游截断区分、内存缓存/FIFO 槽/singleflight/`authEpoch` 与 Windows 清理顺序；
  - [自动化需求](../../../automation/requirements.md)：新增 `AUTO-HARNESS-08`（`harnesses_models` 归属 `collab`、错误优先级、预算与文本投影、`supports_model_catalog`）；
  - [自动化设计](../../../automation/design.md) 与 [CLI 与 MCP 使用](../../../automation/usage.md)：补充 `harnesses_models` 参数、返回字段语义与调用示例；
  - [日常操作覆盖清单](../../../automation/coverage.md) 与 [contracts/automation-coverage.json](../../../../contracts/automation-coverage.json)：登记 `harnesses_models` 及测试文件；
  - [文档导航](../../../README.md) 与 [开发路线图](../../roadmap.md)：新增本 feature 索引。
- **契约、配置、安装、测试和用户说明变化**：无数据库 Schema 变更、无配置文件格式变更、无安装包依赖变更；仅新增 `harnesses_list`/`harnesses_get` 的只读能力字段 `supports_model_catalog` 与只读公共操作 `harnesses_models`（MCP 动态工具集热同步自动推送 `notifications/tools/list_changed`）。
- **日常操作覆盖定位**：`harnesses_models` 属纯只读自动化辅助能力（CLI 与 MCP 完全等价，按 [覆盖清单](../../../automation/coverage.md) 登记，不新增 Web 表单）。

---

## 规模与拆分评估

- **触及与新增文件规模控制**：所有改造及新增源文件均控制在 1000 物理行以内（`internal/workers/model_catalog.go`、拆分后的 `internal/workers/model_catalog_budget.go`、`codex_model_probe.go`、`claude_model_probe.go`、`process_windows.go`、`harnesses/service.go`、`automation/mcp_text.go` 等均保持单文件职责内聚、未触及 1000 行上限）；核心模型目录探测、并发准入与预算裁剪按职责独立拆文件并辅以小粒度函数，本期不触发既有超限文件拆分。

---

## 验证与维护

- **仓库测试入口与复现方法**：
  - `go test -count=1 ./internal/harnesses ./internal/workers ./internal/app ./internal/automation`
  - `go vet ./...`
  - `GOOS=linux go build ./...`（非 Windows 编译检查）
  - `node --test tests/automation-coverage.test.mjs`
  - 本机真实 CLI 隔离验收：`ASTERHAND_LIVE_MODEL_CATALOG=1 go test -v -count=1 -run TestModelCatalogLive ./internal/workers`（覆验 `codex-cli 0.171.0`、`claude 2.1.330` 实时目录与受控项目/用户 Hook 阳性与抑制对照、`deepseek-harness` 返回 `unsupported_model_catalog` 且零启动、停用策略返回 `forbidden` 及零临时目录残留）
  - 其余自动化验收（`TestHarnessesModelsRealCLIAndMCPEndToEnd` 等）：覆盖 `harnesses_list/get` 的 `supports_model_catalog`、真实 `RunCLI` 与 MCP `structuredContent` 等价性（含 >44 KiB 超预算夹具）、MCP 48 KiB 文本投影（含 `[hidden]` 标记）、旧 MCP host 热同步、`probe_failed` CLI 退出码 `1` 与 `workers_create`/`workers_send` 不硬拦截透传。
- **前置环境和未覆盖平台**：本机实测覆盖 Windows x64 + 上述锁定版本；非 Windows 受管进程启动当前明确不支持；`antigravity` 已通过[官方 CLI Worker](../antigravity-worker/plan.md)接入并声明 `supports_model_catalog: true`，`deepseek-harness` 首版声明 `supports_model_catalog: false`。
- **当前能力边界及后续工作**：
  - 待后续 DeepSeek Harness 上游提供“独立只读、无配置凭据输出、零会话文件落盘”的原生模型列表 RPC 后，再将其纳入 `ModelCatalogAdapter`；
  - `DeepSeekAdapter.OpenThread` 坏 `w.Model` 阻塞后续覆盖与 `CodexAdapter` 首次失败写 `NativeDefaultModel` 的既有缺陷留待独立评估修复。
