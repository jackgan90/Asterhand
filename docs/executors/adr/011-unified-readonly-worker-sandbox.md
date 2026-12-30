# 011 · 统一只读协作者主进程对称与受限命令沙箱

- 状态：accepted
- 所属领域与需求：执行器与工具（[执行器需求](../requirements.md) `EXEC-HARNESS-06`—`09`）
- 替代 / 被替代记录：替代 [ADR-010](010-antigravity-worker.md) 中通过字符串命令白名单约束 Antigravity 只读终端的做法，并扩展 Claude Code 与 Codex 的 Windows 只读一致性。

## 背景

1. 静态命令白名单无法可靠推断任意 Shell、Git 选项、多仓查询与管道的最终写盘效果，极易误拦正常只读命令（如 `git -C`、组合查询）；在 Antigravity 中，拒绝一条并行命令还会连带取消同批源码读取。
2. 若将整个 `agy` 主进程直接放入 Windows 写受限令牌，会与主进程写入自身会话数据库的需求冲突，被迫为每个只读 Worker 创建私有 `--gemini-dir`、手工投影配置并迁移旧 SQLite 库，导致读写对话不对称（日常打开 Antigravity / `agy` 看不到只读会话）、第三方配置割裂、磁盘数据累积，且与 Codex / Claude Code / DeepSeek 的主进程模型不一致。
3. Claude Code 此前在只读模式下完全移除 `Bash`，导致无法执行只读 `git` 查询；Codex 在 Windows 非提权令牌下继承用户 `config.toml` 的 `[windows] sandbox = "elevated"` 时，每次命令都会调用 `codex-windows-sandbox-setup.exe` 并可能因全局 setup mutex 权限拒绝瘫痪本地读取；管理员所有权仓库在非提权只读进程下也会触发 Git `dubious ownership`。

## 决策

1. **四家主进程一律对称运行**：
   - Codex、Antigravity、Claude Code、DeepSeek 的主进程在只读与可写模式下统一使用 `OrdinaryToken` 并复用各自原生用户目录（`~/.codex`、`~/.gemini`、`~/.claude`、`~/.dsh`），不创建按 Worker 隔离的 `--gemini-dir`，零配置投影、零旧会话库迁移、零私有目录累积，对话历史在各家原生客户端中读写一致可见。
2. **只读防写入下沉至命令执行子进程边界，并通过依赖倒置解耦**：
   - `internal/workers` 定义窄接口 `ReadOnlyCommandRunner`（不依赖 `internal/platform/sandbox`），由装配根 `internal/app` 注入基于 `internal/platform/sandbox.RunReadOnlyCommand` 的 Windows 实现。
   - 每次只读命令执行使用独立的 Windows `WRITE_RESTRICTED` 主令牌、仅对本次命令受保护临时目录授予 `Modify` 权限（绝不修改项目或全局配置 ACL）、校验项目根与工作目录不存在过宽受限身份写授权、通过具名 `JobObject` 托管整棵子进程树并在退出或取消时同步回收、清理临时目录，同时保留提权动词与敏感路径防护。
3. **Antigravity 与 Claude Code 复用同一会话级只读 HTTP MCP 工具**：
   - `workers.Service` 托管一个仅监听本机 loopback（`127.0.0.1:0`）的轻量 HTTP MCP 宿主，按只读会话签发独立一次性 `Bearer` 令牌，仅暴露单一工具 `readonly_exec`（与常规 `asterhand` 协作 MCP 完全隔离，维持防递归边界），并在请求进入与真正派发前双重核对活动轮次身份，与轮次取消、撤权代际和常驻进程回收联动。
   - Antigravity 只读模式通过 `--agent asterhand-ro` 仅保留 `[read_file, ask_question, search_web]`（移除原生写工具与 `run_command`），经 ACP `session/new` / `session/resume` 的 `mcpServers` 注入 `asterhand_ro` HTTP MCP；`session/request_permission` 仅自动放行 `asterhand_ro/readonly_exec`、`read_file` 与 `search_web`，拦截其他第三方写 MCP 与硬底线路径。
   - Claude Code 只读模式保留 `--tools Read,Glob,Grep,AskUserQuestion`（不开原生 `Bash` / 写工具），经 `--mcp-config` 搭配 `--strict-mcp-config` 仅加载受管 `asterhand_ro` HTTP MCP 并在 `--allowed-tools` 放行 `mcp__asterhand_ro__readonly_exec`（与 Antigravity 只读一致屏蔽用户第三方 MCP，避免用户预批准规则绕过 `can_use_tool`；可写模式不传 `--strict-mcp-config`，继续继承用户 MCP）。
   - Windows 上缺失 `ReadOnlyCommandRunner` 时拒绝以无沙箱降级方式启动只读命令能力，且 Worker 能力声明按实际注入状态如实回退为 `harness_tool_restricted`。
4. **四家共享进程级只读 Git 信任环境**：
   - 从工作区沿父目录向上寻找最近的普通 Git 仓库根（逐级核验规范路径、非符号链接/非重解析点、未触硬底线，遇到 linked worktree 的 `.git` 文件即停止，并验证仓库根与 `.git` 元数据属主为当前用户或本机管理员组），统一为四家只读 Worker 及 `readonly_exec` 子进程注入 `GIT_OPTIONAL_LOCKS=0` 与单条精确 `safe.directory` 进程环境变量，不改写任何 Git 配置文件；宿主 `CaptureVCSSnapshot` 亦设置 `GIT_OPTIONAL_LOCKS=0` 避免刷新 `.git/index` 缓存。
5. **Codex Windows 沙箱选择加固**：
   - 仅在只读模式（`read_only`）的 Windows `codex app-server` 启动参数中，按二进制实测支持情况同时传入 `--enable prefer_mxc` 与 `-c windows.sandbox="unelevated"`（设备支持 MXC 时走 MXC，不支持时回退 `unelevated`，避开 `config.toml` 的 `elevated` 触发 `codex-windows-sandbox-setup.exe` 与全局 setup mutex），不支持 `prefer_mxc` 时仅传 `-c windows.sandbox="unelevated"`；可写模式不覆盖用户沙箱后端设置。

## 后果与边界

- **优点**：消除 Shell 语法白名单误判；四家主进程与对话历史读写完全对称；Claude Code 只读首次获得安全自由的 Git/多仓查询能力；彻底清除 `internal/workers -> internal/platform/sandbox` 越界依赖；未来 macOS/Linux 可在同一 `ReadOnlyCommandRunner` / `SandboxBackend` 边界平滑扩展。
- **已知边界**：Windows `WRITE_RESTRICTED` 令牌保护所有标准 ACL 的项目与全局目录，启动前核查工作区根、工作目录及 `.git` 不存在 `Everyone`/登录 SID 写授权，但不遍历整棵仓库子树或覆盖外部自定义宽权 ACL（若嵌套子目录被单独授予 `Everyone:Write`，属于当前令牌与非侵入式设计接受的边界）；只读 Git 自动信任覆盖当前工作区及其所属普通仓库根，不对跨仓 `git -C` 任意目标自动放宽信任；敏感路径文本预检沿用共享 `policy.go` 规则（搜索含 `'/.codex/'` 等字面量可能触发保守拦截）；令牌不隔离网络或同用户普通读取；Antigravity 连接动态 MCP 会在 `~/.gemini/antigravity-cli/mcp/asterhand_ro/` 缓存一份固定单文件 schema（不随 Worker 数量增长）。详见[统一只读协作者计划](../../development/features/unified-readonly-workers/plan.md)。
