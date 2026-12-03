# 跨 Harness Worker 记忆控制计划（`worker-memory-control`）

## 基本信息

- **功能名称**：`worker-memory-control`（创建 Worker 时控制跨会话历史记忆开关 `memory_mode`）
- **目标与用户价值**：
  1. 在跨 Harness 协作（如代码审查、方案复核等需要独立客观视角的场景）创建 Worker 时，支持通过枚举参数 `memory_mode`（`default` / `disabled`）显式关闭被调 Harness 自身的跨会话历史记忆抽取与注入，避免历史会话笔记干扰当前审查判断；
  2. 严格区分“跨会话历史记忆”与“仓库静态项目规范 / 单 Worker 内部多轮连续性”：禁用跨会话记忆时，**保留**仓库静态指令文件（`AGENTS.md`、`CLAUDE.md`、`.claude/rules/` 等）、同一 Worker 跨轮与空闲回收后的原生会话恢复（`thread/resume` / `--resume` / `session/resume`），以及宿主原有的认证/代理/模型设置。
- **状态及实施授权范围**：已完成代码实现与工程自动化验证，待用户验收（提交、推送与 Release 单独授权）。
- **关联 Rxx / Cxx / 领域需求 ID**：
  - 领域需求：`EXEC-HARNESS-12`（[执行器需求](../../../executors/requirements.md)）、`AUTO-HARNESS-03` 与 `AUTO-HARNESS-07`（[自动化需求](../../../automation/requirements.md)）、`WEB-HARNESS-03`（[Web 需求](../../../web/requirements.md)）。
- **相关领域 requirements / design 链接**：
  - [执行器需求](../../../executors/requirements.md)、[执行器设计](../../../executors/design.md)
  - [自动化需求](../../../automation/requirements.md)、[自动化设计](../../../automation/design.md)、[日常操作覆盖清单](../../../automation/coverage.md)、[CLI 与 MCP 使用](../../../automation/usage.md)
  - [Web 需求](../../../web/requirements.md)、[Web 设计](../../../web/design.md)
  - [多 Coding Harness 中介计划](../multi-harness-broker/plan.md)、[开发路线图](../../roadmap.md)

---

## 范围

### 本次实现
1. **能力画像声明（`internal/harnesses`）**：`Capabilities` 新增 `supports_memory_control: bool`，并在 `StaticCapabilities` 中如实声明：
   - `codex`：`true`
   - `claude-code`：`true`
   - `deepseek-harness`：`false`
   - `antigravity`：`false`。在 [Antigravity Worker](../antigravity-worker/plan.md) 上显式请求 `disabled` 返回 `unsupported_memory_mode`。
2. **创建期固定策略（`internal/workers` & `internal/automation`）**：
   - `Worker`、`CreateInput`（含 `MemoryModeSet`）与 `ThreadOpenSpec` 新增 `memory_mode`（枚举 `"default"` / `"disabled"`）；
   - `workerCreateInput.MemoryMode` 使用 `automation.OptionalString`（`omitempty,omitzero` + `enum:"default,disabled"`）在 CLI 与 MCP 共享解码层（`automation.Decode` 严格精确匹配 JSON 字段名并拒绝未知字段或大小写别名覆盖）区分“省略”（默认 `"default"`）与“显式传入”，`NormalizeMemoryMode` 对显式传值执行严格字面枚举校验（拒绝 `""`、空白、非规范大小写等，返回 `invalid_parameters`）；旧 SQLite 历史记录为空时继续按继承宿主配置处理，无需数据库迁移；
   - 不放在 `workers_send` 单轮覆盖中，确保整个 Worker 生命周期与空闲回收重连保持一致（避免 Claude Code `--system-prompt-snapshot on` 在首轮固化的系统提示词与后续轮次出现策略漂移）。
3. **三家适配器映射**：
   - **Codex（`codex-cli 0.171.0`）**：`memory_mode == "disabled"` 时在 `codex app-server` 启动参数追加 `-c features.memories=false -c memories.use_memories=false -c memories.generate_memories=false`（覆盖用户 `config.toml` 开启状态且通过 `--strict-config`）；不传 `thread/start.ephemeral=true`（保留 `thread/resume`），不改动 `project_doc_max_bytes`（保留 `AGENTS.md`）。
   - **Claude Code（`claude 2.1.330`）**：`memory_mode == "disabled"` 时同时注入进程环境变量 `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1`（经 `sanitizedWorkerEnvWith` 覆盖宿主可能存在的 `=0`）并在 Worker 的内联 `--settings` 对象中加入 `autoMemoryEnabled: false`；保留用户认证配置、`CLAUDE.md` 与 `--resume` 会话持久化，不使用 `--bare`、`--safe-mode`、`--restricted` 或 `--no-session-persistence`。
   - **DeepSeek Harness（`dsh 0.2.2-rc.5` ACP v1）**：本机无跨会话自动记忆插件（`@deepseek-ai/dsh-agent-instructions` 仅读取静态 `AGENTS.md`/`CLAUDE.md`）；收到 `memory_mode: "disabled"` 时直接合法接纳并按原协议无副作用执行（no-op），便于调用方使用统一审查模板。
4. **自动化契约、视图预算与 Web 观测**：
   - `workers_create` 公开入参新增可选 `memory_mode`（`enum:"default,disabled"`），写入 `Outcome.Summary` 与 `OperationLookup` 恢复摘要；`minimalWorkerSummary` 超限兜底保留 `memory_mode`；
   - Web「编程协作者」头部徽标在 `memory_mode == "disabled"` 时同时适用于 `read_only` 与 `workspace_write` Worker，经统一 i18n 词表（`web.workers.memory_disabled`）显示「无记忆 / Memory off」。

### 明确非目标
- 不支持运行时热修改已有 Worker 的 `memory_mode`（需切换请新建 Worker）；
- 不屏蔽仓库内静态规范文件（`AGENTS.md`、`CLAUDE.md` 等）；
- 不在各 Harness 桌面全局配置中写入或修改用户的跨会话记忆开关。

### 验收用例及预期可见结果
1. `harnesses_list` / `harnesses_get` 返回 `supports_memory_control`（`codex=true`、`claude-code=true`、`deepseek-harness=false`、`antigravity=false`）。
2. `workers_create` 省略 `memory_mode` 时默认 `"default"`，传入 `"disabled"` 时在返回体、收据摘要、`workers_get`、`workers_list` 与 MCP 文本输出均保留 `"disabled"`；传入非法值返回 `invalid_parameters`；`deepseek-harness` 传入 `"disabled"` 正常创建并执行。
3. Codex / Claude Code 在 `disabled` 模式下分别携带对应隔离参数/环境变量，空闲回收后 `resume` 重拉进程仍保持隔离；Web「编程协作者」详情头部正确显示本地化「无记忆 / Memory off」徽标。

---

## 规模与拆分评估

- **触及文件与函数规模**：全部修改与新增的 Go/JS 源码及测试文件均低于 1000 物理行上限；新增测试按职责拆分为多个低于 100 行的独立测试及辅助函数（[memory_mode_test.go](../../../../internal/workers/memory_mode_test.go)、[automation_workers_memory_test.go](../../../../internal/app/automation_workers_memory_test.go)）。
- **生成物与平铺词表例外**：`web/i18n-catalog.mjs` 与 `internal/quickinput/assets/i18n-catalog.mjs` 为 `scripts/sync-i18n.mjs` 确定性生成代码；`internal/i18n/locales/*.json` 为单一平铺翻译词表，不适用函数/模块拆分。

---

## 验证与维护

- **工程验证命令**：
  - `pwsh -File scripts/check-i18n.ps1 -Go <go-executable>`
  - `go test -count=1 ./internal/harnesses ./internal/workers ./internal/app ./internal/automation ./internal/i18n`
  - `go vet ./...`
  - `go test ./...`
  - `node --test tests/workers-panel.test.mjs tests/automation-coverage.test.mjs tests/i18n-guard.test.mjs tests/i18n-runtime.test.mjs`
  - `node scripts/verify-frontend-assets.mjs`
- **环境边界**：工程单测覆盖协议参数/环境变量构造、持久传递、Schema 枚举、视图预算与前端局部渲染；隔离 CLI 参数有效性已对本机 `codex-cli 0.171.0`、`claude 2.1.330`、`dsh 0.2.2-rc.5` 做零模型调用探活验证；真实模型生成下的记忆读写对比需结合真机用户验收完成。
