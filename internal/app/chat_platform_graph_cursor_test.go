package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/localcommands"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type cursorGraphBackend struct{}

func (cursorGraphBackend) Available() bool                { return true }
func (cursorGraphBackend) Reconcile(string) (bool, error) { return true, nil }
func (cursorGraphBackend) Start(localcommands.ScriptSpec, string) (localcommands.Execution, error) {
	return cursorGraphProcess{}, nil
}

type cursorGraphProcess struct{}

// Leave room for all decoder checkpoints on the last data page while making
// the 124 separate EOF flush chunks spill past its JSON budget.
const cursorGraphStreamText = 100

func (cursorGraphProcess) ForceStop() error { return nil }
func (cursorGraphProcess) Close() error     { return nil }
func (cursorGraphProcess) Stdout() io.ReadCloser {
	return io.NopCloser(strings.NewReader(strings.Repeat("A", cursorGraphStreamText) + "\xf0\x9f\x98"))
}
func (cursorGraphProcess) Stderr() io.ReadCloser {
	return io.NopCloser(strings.NewReader(strings.Repeat("B", cursorGraphStreamText) + "\xf0\x9f\x98"))
}
func (cursorGraphProcess) Wait(context.Context) (localcommands.ExitEvidence, error) {
	return localcommands.ExitEvidence{Kind: "exited", Code: new(uint32)}, nil
}

func TestChatPlatformCommandFullGraphLogCursorContinues(t *testing.T) {
	a := deliveryFixture(t)
	if err := a.Commands.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	a.Commands = localcommands.Open(home)
	t.Cleanup(func() { _ = a.Close() })
	if err := a.Commands.ConfigureRuns(localcommands.NewRunManager(home, cursorGraphBackend{}, nil)); err != nil {
		t.Fatal(err)
	}
	graph := fullLogCursorGraph(t, home)
	catalog, err := a.Commands.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	result, err := a.Commands.Save(localcommands.Mutation{
		Revision: catalog.Revision, Command: localcommands.Command{Name: "full_log_cursor", Graph: graph},
	})
	if err != nil {
		t.Fatal(err)
	}
	run := platformAppCall(t, a, "local_command_run", "", workspace.PlatformArgs{"command_id": result.ID})
	runID := run["run_id"].(string)
	await(t, "maximum-size graph finishes", func() bool {
		r, err := a.Commands.RunDetails(result.ID, runID)
		return err == nil && r.Phase == "finished" && r.Result == "succeeded"
	})
	assertFullGraphLogContinuation(t, a, graph, result.ID, runID)
}

func fullLogCursorGraph(t *testing.T, home string) *localcommands.ScriptGraph {
	t.Helper()
	script := filepath.Join(home, "fixture.ps1")
	if err := os.WriteFile(script, []byte("Write-Output fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	graph := &localcommands.ScriptGraph{Parallelism: 1}
	for i := range localcommands.MaxGraphNodes {
		node := localcommands.GraphNode{ID: fmt.Sprintf("step-%059d", i), Name: fmt.Sprintf("Step %d", i)}
		switch i {
		case 0:
			node.Kind = "start"
		case localcommands.MaxGraphNodes - 1:
			node.Kind = "end"
		default:
			node.Kind, node.Script, node.FailurePolicy = "script", script, localcommands.AbortGraph
		}
		if i > 0 {
			graph.Edges = append(graph.Edges, localcommands.GraphEdge{From: graph.Nodes[i-1].ID, To: node.ID})
		}
		graph.Nodes = append(graph.Nodes, node)
	}
	return graph
}

func assertFullGraphLogContinuation(t *testing.T, a *App, graph *localcommands.ScriptGraph, id, runID string) {
	t.Helper()
	binding := []string{"chat-command-log", id, runID, "", "", "utf-8"}
	args := workspace.PlatformArgs{
		"command_id": id, "run_id": runID, "encoding": "utf-8",
		"cursor": a.logCursor(binding, logPosition{Offset: "0"}),
	}
	streams := map[string]string{}
	longest, finished := 0, false
	for range 2*localcommands.MaxGraphNodes + 2 {
		page := platformAppCall(t, a, "local_command_run_status", "logs", args)
		for _, chunk := range page["chunks"].([]publicLogChunk) {
			streams[chunk.Step+":"+chunk.Stream] += chunk.Text
		}
		if page["finished"] == true {
			finished = true
			break
		}
		next := page["next_cursor"].(string)
		if next == args["cursor"] || len(next) > workspace.PlatformCommandLogCursorLimit() {
			t.Fatalf("unusable continuation cursor (%d bytes)", len(next))
		}
		longest = max(longest, len(next))
		args["cursor"] = next
	}
	if !finished || len(streams) != 124 || longest <= 16384 {
		t.Fatalf("finished = %v, streams = %d, longest cursor = %d bytes", finished, len(streams), longest)
	}
	for _, step := range graph.Nodes[1 : len(graph.Nodes)-1] {
		if got := streams[step.ID+":stdout"]; got != strings.Repeat("A", cursorGraphStreamText)+"�" {
			t.Fatalf("stdout for %s = %q", step.ID, got)
		}
		if got := streams[step.ID+":stderr"]; got != strings.Repeat("B", cursorGraphStreamText)+"�" {
			t.Fatalf("stderr for %s = %q", step.ID, got)
		}
	}
}
