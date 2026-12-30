# 统一只读协作者：主进程对称与受限命令沙箱

## 范围与需求

覆盖全局需求 `R10`、`C06`，执行器 `EXEC-HARNESS-06` 至 `09`，涉及[执行器设计](../../../executors/design.md#统一只读协作者与受限命令沙箱)、[自动化覆盖清单](../../../automation/coverage.md)与 Windows 沙箱原语，架构决策见 [ADR-011](../../../executors/adr/011-unified-readonly-worker-sandbox.md)。

核心目标：
1. **主进程与用户目录读写对称**：Codex、Antigravity、Claude Code、DeepSeek 四家在只读与可写模式下统一以 `OrdinaryToken` 启动并复用各自原生用户目录（`~/.codex`、`~/.gemini`、`~/.claude`、`~/.dsh`），不创建按 Worker 隔离的 `--gemini-dir`，日常打开原生客户端可直接看到全部只读与可写对话，无永久私有目录累积。
2. **宿主受限只读命令执行层（零 Shell 语法白名单）**：
   - `internal/platform/sandbox` 提供 `RunReadOnlyCommand`（Windows 使用单次命令级 `WRITE_RESTRICTED` 令牌、受保护临时目录、具名 `JobObject`、目录 ACL 预检、提权动词与敏感路径防护，绝不修改项目目录 ACL）；
   - `internal/workers` 通过窄接口 `ReadOnlyCommandRunner` 解耦（遵守 `internal/archcheck` 禁止 `internal/workers -> internal/platform/sandbox` 边界），由 `internal/app` 在装配根注入实现；
   - `workers.Service` 托管仅绑定 `127.0.0.1:0`、按会话签发一次性 `Bearer` 令牌的轻量 HTTP MCP 宿主（仅暴露单一工具 `readonly_exec`，与 `asterhand` 协作 MCP 隔离，与轮次取消、撤权代际和常驻关闭联动）。
3. **跨 Harness 统一适配**：
   - **Antigravity 只读**：`--agent asterhand-ro` 仅保留 `[read_file, ask_question, search_web]`，经 ACP `session/new` 与 `session/resume` 的 `mcpServers` 注入 `asterhand_ro` HTTP MCP；权限回调只放行 `asterhand_ro/readonly_exec`、`read_file` 与 `search_web`，拒绝写工具、原生 `run_command` 与其他第三方 MCP，被拒空答返回 `blocked_unsupported_approval`（`read_only_permission_denied`）及工具调用日志定位提示。
   - **Claude Code 只读**：保持 `--tools Read,Glob,Grep,AskUserQuestion`（不开原生 `Bash`），经 `--mcp-config` 搭配 `--strict-mcp-config` 仅加载受管 `asterhand_ro` HTTP MCP 并在 `--allowed-tools` 放行 `mcp__asterhand_ro__readonly_exec`（与 AGY 只读一致屏蔽用户第三方 MCP；可写模式保留用户 MCP）。
   - **共享只读 Git 信任环境**：从工作区沿父目录向上核验所属普通 Git 仓库根（逐级检查非链接、非硬底线与所有权，遇到 linked worktree 的 `.git` 文件即止），将进程级 `GIT_OPTIONAL_LOCKS=0` + 单条 `safe.directory` 抽象为公共 helper，供 `readonly_exec` 子进程与四家只读 Worker 共享，不修改全局或仓库 Git 配置；宿主 `CaptureVCSSnapshot` 同样启用 `GIT_OPTIONAL_LOCKS=0`。
   - **Codex Windows 沙箱加固**：仅在只读模式（`read_only`）启动 Windows `codex app-server` 时按二进制特征探测传入 `--enable prefer_mxc` + `-c windows.sandbox="unelevated"`（不支持 `prefer_mxc` 时仅传 `-c windows.sandbox="unelevated"`），避免普通用户令牌下继承 `config.toml` 的 `elevated` 导致 `codex-windows-sandbox-setup.exe` / `open sandbox setup mutex` 失败，同时不改变可写模式原有沙箱行为。

## 验收条件

1. **架构与依赖边界**：`internal/archcheck` 全通过（`internal/workers` 不直接或间接依赖 `internal/platform/sandbox`）。
2. **OS 级写保护与读自由**：在标准 ACL 的临时 Git 仓库中，`sandbox.RunReadOnlyCommand` 允许 `git log`/`git -C`/管道/组合查询与跨仓读取，并由 Windows 内核拒绝新建文件、覆写文件及写入 `.git`（显式 `Everyone`/登录 SID 可写的嵌套子目录为已记录边界），超出输出窗口时显式置位 `Truncated=true`；允许写入单次命令隔离临时目录并在结束后清理；工作区根或 `.git` 存在受限身份写授权时拒绝执行，不降级。
3. **只读 HTTP MCP 契约与安全**：仅接受匹配一次性 `Bearer` 令牌的本机 POST 请求，仅暴露 `readonly_exec`，拒绝未授权/过期令牌、未知工具、硬底线敏感路径、跨轮次过期请求与撤权后调用；轮次取消、常驻句柄回收或 `Service.Close()` 同步注销会话令牌并终止在途命令；未注入 `ReadOnlyCommandRunner` 时保护等级如实降为 `harness_tool_restricted`。
4. **AGY 与 Claude Code 端到端对称性**：两者只读与可写均复用原生用户目录，不产生私有 `--gemini-dir`；AGY 只读跨进程 `session/resume` 可保留上轮记忆并在新提交产生后重连新端口/新令牌的 `readonly_exec`；AGY 与 Claude Code 只读均可完成源码读取、`git -C`、组合命令查询，且写入尝试实际命中 OS 拒绝、第三方 MCP 被统一阻断。
5. **Codex 只读加固与共享 Git 信任**：Codex 仅在只读模式应用 `prefer_mxc` + `unelevated` 回退（可写模式不受影响），四家只读 Worker 对管理员所有权普通仓库根及其子目录自动注入进程级只读 Git 信任，不改写全局 `.gitconfig`，宿主 `CaptureVCSSnapshot` 不改写 `.git/index`。

## 验证方式

1. **离线工程检查**：
   - `go vet ./...`
   - `go test -count=1 ./internal/archcheck ./internal/platform/sandbox ./internal/workers ./internal/harnesses ./internal/automation ./internal/app`
   - 交叉编译：`GOOS=linux GOARCH=amd64 go build ./...`、`GOOS=darwin GOARCH=arm64 go build ./...`
   - 国际化与前端守卫：`pwsh -NoProfile -File scripts/check-i18n.ps1 -Go <go>`、`node --test tests/*.test.mjs`
2. **Windows 真实沙箱与本机真机验收**：
   - 真实 Windows `WRITE_RESTRICTED` 令牌单测：`go test -v -count=1 -run '^TestRunReadOnlyCommand' ./internal/platform/sandbox`
   - 已登录官方 `agy` / `claude` / `codex` 的本机真机集成验证（使用独立临时节点数据目录与临时 Git 仓库，绝不修改全局 Git 配置或真实项目文件）：
     - `ASTERHAND_LIVE_AGY_READONLY_ROOT=<repo> ASTERHAND_LIVE_AGY_READONLY_FILE=<file> go test -v -count=1 -run '^TestReadOnlyWorkersLive$' ./internal/app`

## 规模与职责拆分

- `internal/platform/sandbox/readonly_command*.go`：单次受限只读命令执行原语与跨平台桩。
- `internal/workers/readonly_exec.go`、`readonly_mcp_host.go`、`readonly_git*.go`：窄执行接口、本机 loopback HTTP MCP 会话宿主、四家共享只读 Git 信任环境。
- `internal/workers/codex_sandbox_windows.go`、`codex_sandbox_other.go`：Codex Windows 沙箱特征探测缓存与安全回退。
- `internal/app/workers_readonly.go`：薄装配适配器，将 `sandbox.RunReadOnlyCommand` 注入 `workers.ServiceHooks`。
- 所有新增与修改文件严格控制在 800 行以内、函数控制在 100 行以内，职责单一、无重复逻辑。
