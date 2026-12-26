// Package workerblock provides lightweight managed-worker guards and flag
// helpers shared by the standalone asterhand-cli / asterhand-mcp forwarders
// and internal/automation without pulling in the full automation package.
package workerblock

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/buildinfo"
	"github.com/jackgan90/Asterhand/internal/launch"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const forbiddenExitCode = 3

type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("automation exited with status %d", e.Code) }

type errorEnvelope struct {
	Version  string      `json:"api_version"`
	Node     string      `json:"node_id"`
	Instance string      `json:"instance_id"`
	Error    *core.Error `json:"error,omitempty"`
}

// ServeManagedWorkerMCP answers discovery without opening a node client. Both
// the versioned executable and the stable forwarder check before normal startup.
func ServeManagedWorkerMCP(ctx context.Context) (handled bool, err error) {
	if !launch.IsManagedAntigravityWorker() {
		return false, nil
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "asterhand", Version: buildinfo.Version}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
	})
	return true, server.Run(ctx, &mcp.StdioTransport{})
}

// CheckWorkerCLI also covers shell fallback through either CLI entry point.
func CheckWorkerCLI(stdout io.Writer) error {
	if !launch.IsManagedAntigravityWorker() {
		return nil
	}
	e := core.Fail(core.CodeForbidden, "A managed Antigravity worker cannot call Asterhand automation")
	if err := json.NewEncoder(stdout).Encode(errorEnvelope{
		Version: core.APIVersion,
		Error:   e,
	}); err != nil {
		return err
	}
	return &ExitError{Code: forbiddenExitCode}
}

// HasHomeFlag reports whether args already contain an explicit --home/-home
// flag before any "--" end-of-flags separator.
func HasHomeFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--home" || a == "-home" || strings.HasPrefix(a, "--home=") || strings.HasPrefix(a, "-home=") {
			return true
		}
	}
	return false
}
