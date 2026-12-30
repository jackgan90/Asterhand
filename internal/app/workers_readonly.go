package app

import (
	"context"

	"github.com/jackgan90/Asterhand/internal/platform/sandbox"
	"github.com/jackgan90/Asterhand/internal/workers"
)

type appReadOnlyCommandRunner struct{}

func (appReadOnlyCommandRunner) RunReadOnlyCommand(ctx context.Context, req workers.ReadOnlyExecRequest) (workers.ReadOnlyExecResult, error) {
	res, err := sandbox.RunReadOnlyCommand(ctx, sandbox.ReadOnlyCommandSpec{
		Command:        req.Command,
		WorkspaceRoot:  req.WorkspaceRoot,
		Workdir:        req.Workdir,
		HomeRoot:       req.NodeHome,
		ExtraEnv:       req.ExtraEnv,
		Timeout:        req.Timeout,
		MaxOutputBytes: req.MaxOutputBytes,
	})
	if err != nil {
		return workers.ReadOnlyExecResult{}, err
	}
	return workers.ReadOnlyExecResult{
		Output:     res.Output,
		ExitCode:   res.ExitCode,
		TimedOut:   res.TimedOut,
		Truncated:  res.Truncated,
		DurationMs: res.DurationMs,
	}, nil
}
