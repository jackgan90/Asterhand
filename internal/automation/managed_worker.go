package automation

import (
	"context"
	"io"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/launch"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ServeManagedWorkerMCP answers discovery without opening a node client. Both
// the versioned executable and the stable forwarder check before normal startup.
func ServeManagedWorkerMCP(ctx context.Context) (handled bool, err error) {
	if !launch.IsManagedAntigravityWorker() {
		return false, nil
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "asterhand", Version: config.Version}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
	})
	return true, server.Run(ctx, &mcp.StdioTransport{})
}

// CheckWorkerCLI also covers shell fallback through either CLI entry point.
func CheckWorkerCLI(stdout io.Writer) error {
	if launch.IsManagedAntigravityWorker() {
		return cliError(stdout, Fail("forbidden", "A managed Antigravity worker cannot call Asterhand automation"))
	}
	return nil
}
