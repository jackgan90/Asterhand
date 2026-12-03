package automation

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestManagedAntigravityMCP(t *testing.T) {
	if home := os.Getenv("GO_WANT_AGY_MCP_HELPER"); home != "" {
		err := RunMCP(context.Background(), []string{"--home", home, "--caller", "antigravity"}, io.Discard,
			[]Definition{{Name: "workers_create"}})
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestManagedAntigravityMCP$")
	command.Env = append(os.Environ(), "ASTERHAND_MANAGED_WORKER=1", "ASTERHAND_MANAGED_HARNESS=antigravity",
		"GO_WANT_AGY_MCP_HELPER="+filepath.Join(t.TempDir(), "missing-home"))
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	init := session.InitializeResult()
	if init.Capabilities.Tools == nil || init.Capabilities.Tools.ListChanged || init.Capabilities.Prompts != nil ||
		init.Capabilities.Resources != nil || init.Instructions != "" {
		t.Fatalf("unexpected managed-worker server: %+v", init)
	}
	list, err := session.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 0 {
		t.Fatalf("tools/list = %+v, %v", list, err)
	}
	if result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "workers_create"}); err == nil && !result.IsError {
		t.Fatalf("managed-worker server executed workers_create: %+v", result)
	}
}

func TestManagedAntigravityCLIGuard(t *testing.T) {
	t.Setenv("ASTERHAND_MANAGED_WORKER", "1")
	t.Setenv("ASTERHAND_MANAGED_HARNESS", "antigravity")
	for _, run := range []func(io.Writer) error{
		func(out io.Writer) error { return RunCLI(t.Context(), []string{"new-id"}, nil, out, io.Discard, nil) },
		func(out io.Writer) error { return RunWaitCLI(t.Context(), nil, out, io.Discard) },
	} {
		var out bytes.Buffer
		var exit *ExitError
		if err := run(&out); !errors.As(err, &exit) || exit.Code != 3 || !strings.Contains(out.String(), `"code":"forbidden"`) {
			t.Fatalf("managed CLI returned %v, %s", err, out.String())
		}
	}
	for _, env := range [][2]string{{"", "antigravity"}, {"1", ""}, {"1", "codex"}} {
		t.Setenv("ASTERHAND_MANAGED_WORKER", env[0])
		t.Setenv("ASTERHAND_MANAGED_HARNESS", env[1])
		if handled, err := ServeManagedWorkerMCP(t.Context()); handled || err != nil {
			t.Fatalf("ordinary caller was intercepted: %v, %v", handled, err)
		}
		if err := RunCLI(t.Context(), []string{"new-id"}, nil, io.Discard, io.Discard, nil); err != nil {
			t.Fatal(err)
		}
	}
}
