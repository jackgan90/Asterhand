package harnesses

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

// DefaultClaudeConfigPath returns Claude Code's user-scope config file (~/.claude.json).
func DefaultClaudeConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("cannot resolve user home directory")
	}
	return filepath.Join(home, ".claude.json"), nil
}

// ObserveClaudeMCP inspects only mcpServers.asterhand inside ~/.claude.json
// without copying or exposing any other MCP server credentials or user settings.
func ObserveClaudeMCP(configPath string, spec MCPEntrySpec) (string, error) {
	return observeJSONMCPEntry(configPath, spec)
}

// ReconcileClaudeMCP registers or removes the user-scope "asterhand" MCP server
// via the official `claude mcp add --scope user` / `claude mcp remove --scope user`
// CLI commands, guarded by unmanaged conflict protection.
func ReconcileClaudeMCP(ctx context.Context, runner CommandRunner, claudeExe, configPath string, spec MCPEntrySpec, desired, takeOver bool) (string, *ManagedMCPRecord, error) {
	return reconcileCLIMCP(ctx, cliMCPReconcileOps{
		cliName:     "claude",
		displayName: "Claude Code",
		executable:  claudeExe,
		spec:        spec,
		observe: func(context.Context) (string, error) {
			return ObserveClaudeMCP(configPath, spec)
		},
		remove: func(rCtx context.Context) (string, string, error) {
			return runner(rCtx, claudeExe, "mcp", "remove", "--scope", "user", "asterhand")
		},
		add: func(aCtx context.Context) (string, string, error) {
			addArgs := make([]string, 0, len(spec.Args)+7)
			addArgs = append(addArgs, "mcp", "add", "--scope", "user", "asterhand", "--", spec.Command)
			addArgs = append(addArgs, spec.Args...)
			return runner(aCtx, claudeExe, addArgs...)
		},
		configPath: func() string { return configPath },
	}, desired, takeOver)
}
