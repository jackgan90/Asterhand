package automation

import (
	"context"
	"io"

	"github.com/jackgan90/Asterhand/internal/automation/workerblock"
)

// ServeManagedWorkerMCP answers discovery without opening a node client. Both
// the versioned executable and the stable forwarder check before normal startup.
func ServeManagedWorkerMCP(ctx context.Context) (handled bool, err error) {
	return workerblock.ServeManagedWorkerMCP(ctx)
}

// CheckWorkerCLI also covers shell fallback through either CLI entry point.
func CheckWorkerCLI(stdout io.Writer) error {
	return workerblock.CheckWorkerCLI(stdout)
}
