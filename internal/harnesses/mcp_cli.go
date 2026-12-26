package harnesses

import (
	"context"
	"fmt"
	"strings"
	"time"
)

type cliMCPReconcileOps struct {
	cliName     string
	displayName string
	executable  string
	spec        MCPEntrySpec
	observe     func(context.Context) (string, error)
	remove      func(context.Context) (string, string, error)
	add         func(context.Context) (string, string, error)
	configPath  func() string
}

func reconcileCLIMCP(ctx context.Context, ops cliMCPReconcileOps, desired, takeOver bool) (string, *ManagedMCPRecord, error) {
	if ops.executable == "" {
		return MCPObservedError, nil, fmt.Errorf("%s executable not found", ops.cliName)
	}
	obs, obsErr := ops.observe(ctx)
	if obsErr != nil {
		return MCPObservedError, nil, obsErr
	}
	if obs == MCPObservedConflict && !takeOver {
		return MCPObservedConflict, nil, fmt.Errorf("unmanaged asterhand MCP entry already exists in %s", ops.displayName)
	}
	if !desired {
		if obs == MCPObservedNotConfigured {
			return MCPObservedNotConfigured, nil, nil
		}
		rCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if stdout, stderr, err := ops.remove(rCtx); err != nil {
			return MCPObservedError, nil, fmt.Errorf("%s mcp remove failed: %w (%s)", ops.cliName, err, strings.TrimSpace(stderr+" "+stdout))
		}
		return MCPObservedNotConfigured, nil, nil
	}

	if obs == MCPObservedRegistered || obs == MCPObservedConflict {
		rCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, _, _ = ops.remove(rCtx)
		cancel()
	}

	aCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if stdout, stderr, err := ops.add(aCtx); err != nil {
		return MCPObservedError, nil, fmt.Errorf("%s mcp add failed: %w (%s)", ops.cliName, err, strings.TrimSpace(stderr+" "+stdout))
	}
	cfgPath := ""
	if ops.configPath != nil {
		cfgPath = ops.configPath()
	}
	return MCPObservedRegistered, &ManagedMCPRecord{
		ConfigPath: cfgPath,
		Command:    ops.spec.Command,
		Args:       append([]string(nil), ops.spec.Args...),
	}, nil
}
