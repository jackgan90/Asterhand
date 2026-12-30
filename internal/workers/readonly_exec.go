package workers

import (
	"context"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

const (
	// ReadOnlyMCPServerName identifies the ephemeral loopback HTTP MCP server
	// injected exclusively into read-only workers whose harness lacks a native
	// per-command OS read-only sandbox (Antigravity and Claude Code).
	ReadOnlyMCPServerName     = "asterhand_ro"
	ReadOnlyMCPToolName       = "readonly_exec"
	ClaudeReadOnlyMCPToolName = "mcp__" + ReadOnlyMCPServerName + "__" + ReadOnlyMCPToolName
)

// ReadOnlyExecRequest carries one command execution request from a read-only
// worker to the host's OS-sandboxed read-only command runner.
type ReadOnlyExecRequest struct {
	Command        string
	WorkspaceRoot  string
	Workdir        string
	NodeHome       string
	ExtraEnv       map[string]string
	Timeout        time.Duration
	MaxOutputBytes int
}

// ReadOnlyExecResult reports bounded output and terminal state from a single
// OS-sandboxed read-only command execution.
type ReadOnlyExecResult struct {
	Output     string
	ExitCode   int
	TimedOut   bool
	Truncated  bool
	DurationMs int64
}

// ReadOnlyCommandRunner abstracts OS-enforced read-only command execution so
// internal/workers stays decoupled from internal/platform/sandbox.
type ReadOnlyCommandRunner interface {
	RunReadOnlyCommand(ctx context.Context, req ReadOnlyExecRequest) (ReadOnlyExecResult, error)
}

// ReadOnlyMCPEndpoint represents a single worker session's ephemeral bearer
// binding to the local read-only HTTP MCP host.
type ReadOnlyMCPEndpoint struct {
	URL         string
	BearerToken string
	ServerName  string
	ToolName    string
	Release     func()
}

func (e *ReadOnlyMCPEndpoint) release() {
	if e != nil && e.Release != nil {
		e.Release()
	}
}

func harnessNeedsReadOnlyMCP(harnessID, accessMode string) bool {
	if accessMode != harnesses.AccessReadOnly {
		return false
	}
	return harnessID == harnesses.HarnessAntigravity || harnessID == harnesses.HarnessClaudeCode
}
