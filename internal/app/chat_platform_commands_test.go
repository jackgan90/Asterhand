package app

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/localcommands"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type platformCommandBackend struct {
	text    string
	writes  []string
	started chan *platformCommandProcess
}

func (b *platformCommandBackend) Available() bool                { return true }
func (b *platformCommandBackend) Reconcile(string) (bool, error) { return true, nil }
func (b *platformCommandBackend) Start(localcommands.ScriptSpec, string) (localcommands.Execution, error) {
	p := &platformCommandProcess{stopped: make(chan struct{}), text: b.text, writes: b.writes}
	b.started <- p
	return p, nil
}

type platformCommandProcess struct {
	stopped chan struct{}
	once    sync.Once
	text    string
	writes  []string
}

func (p *platformCommandProcess) ForceStop() error {
	p.once.Do(func() { close(p.stopped) })
	return nil
}
func (p *platformCommandProcess) Close() error { return nil }
func (p *platformCommandProcess) Stdout() io.ReadCloser {
	if len(p.writes) > 0 {
		reads := make([]io.Reader, 0, len(p.writes))
		for _, write := range p.writes {
			reads = append(reads, strings.NewReader(write))
		}
		return io.NopCloser(io.MultiReader(reads...))
	}
	return io.NopCloser(strings.NewReader(p.text))
}
func (p *platformCommandProcess) Stderr() io.ReadCloser { return io.NopCloser(strings.NewReader("")) }
func (p *platformCommandProcess) Wait(ctx context.Context) (localcommands.ExitEvidence, error) {
	select {
	case <-ctx.Done():
		return localcommands.ExitEvidence{}, ctx.Err()
	case <-p.stopped:
		return localcommands.ExitEvidence{Kind: "exit", Code: new(uint32)}, nil
	}
}

func preparePlatformCommands(t *testing.T, text string) (*App, *platformCommandBackend, *sql.DB, []string) {
	t.Helper()
	a := deliveryFixture(t)
	if err := a.Commands.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	r := localcommands.Open(home)
	a.Commands = r
	backend := &platformCommandBackend{text: text, started: make(chan *platformCommandProcess, 2)}
	if err := r.ConfigureRuns(localcommands.NewRunManager(home, backend, nil)); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "fixture.ps1")
	if err := os.WriteFile(script, []byte("Write-Output fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, name := range []string{"platform_command_a", "platform_command_b"} {
		catalog, err := r.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		result, err := r.Save(localcommands.Mutation{Revision: catalog.Revision, Command: localcommands.Command{Name: name, Graph: apiTestGraph(script)}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, result.ID)
	}
	db, err := sql.Open("sqlite", filepath.Join(home, "command-runs", "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close(); db.Close() })
	return a, backend, db, ids
}

func startChatCommandFixture(t *testing.T, a *App, b *platformCommandBackend, id string) (map[string]any, *platformCommandProcess) {
	t.Helper()
	result := platformAppCall(t, a, "local_command_run", "", workspace.PlatformArgs{"command_id": id})
	select {
	case p := <-b.started:
		return result, p
	case <-time.After(4 * time.Second):
		t.Fatal("command backend did not start")
	}
	return nil, nil
}

func TestChatPlatformCommandWaitBatchesShortLogWrites(t *testing.T) {
	a, backend, _, ids := preparePlatformCommands(t, "")
	for _, line := range []string{"Starting", "Reading configuration", "Collecting metrics", "Metrics: CPU 10%", "Writing report", "Report saved", "Done"} {
		backend.writes = append(backend.writes, line, "\r\n")
	}
	run, process := startChatCommandFixture(t, a, backend, ids[0])
	if err := process.ForceStop(); err != nil {
		t.Fatal(err)
	}
	result := platformAppCall(t, a, "local_command_run_status", "wait", workspace.PlatformArgs{
		"command_id": ids[0], "run_id": run["run_id"], "include_logs": true, "wait_seconds": float64(5),
	})
	chunks := result["chunks"].([]publicLogChunk)
	if result["at_end"] != true || result["finished"] != true || result["truncated"] != false ||
		len(chunks) != 1 || chunks[0].Text != strings.Join(backend.writes, "") {
		t.Fatalf("wait did not return the complete coalesced log: %+v", result)
	}
}

func TestChatPlatformCommandObservationAndLogContinuation(t *testing.T) {
	want := strings.Repeat("\x00", 16382) + "😀" + strings.Repeat("<&\x01", 6500)
	a, backend, db, ids := preparePlatformCommands(t, want)
	req := workspace.PlatformArgs{"limit": float64(1), "query": "platform"}
	first := platformAppCall(t, a, "local_commands_list", "", req)
	req["cursor"] = first["next_cursor"]
	second := platformAppCall(t, a, "local_commands_list", "", req)
	if len(first["items"].([]any)) != 1 || len(second["items"].([]any)) != 1 || second["next_cursor"] != nil {
		t.Fatalf("%+v %+v", first, second)
	}
	started, process := startChatCommandFixture(t, a, backend, ids[0])
	v := workspace.PlatformArgs{"command_id": ids[0], "run_id": started["run_id"], "include_logs": false, "wait_seconds": float64(15)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := a.chatCommandStatus(ctx, "wait", v)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-process.stopped:
		t.Fatal("cancelling wait stopped a durable run")
	default:
	}
	stop := platformAppCall(t, a, "local_command_run_status", "stop", v)
	if stop["stop_requested"] != true {
		t.Fatal(stop)
	}
	runID := v.String("run_id")
	await(t, "command finished", func() bool {
		record, err := a.Commands.RunDetails(ids[0], runID)
		return err == nil && record.Phase == "finished"
	})
	if again := platformAppCall(t, a, "local_command_run_status", "stop", v); again["already_finished"] != true {
		t.Fatal(again)
	}
	history := platformAppCall(t, a, "local_command_run_status", "list", workspace.PlatformArgs{"command_id": ids[0], "limit": float64(10)})
	if len(history["items"].([]any)) != 1 {
		t.Fatal(history)
	}
	// The first page starts from the tail. Use a sealed cursor at zero to
	// reconstruct the entire stream and exercise a split UTF-8 frame.
	binding := []string{"chat-command-log", ids[0], runID, "", "stdout", "utf-8"}
	v["stream"], v["encoding"], v["cursor"] = "stdout", "utf-8", a.logCursor(binding, logPosition{Offset: "0"})
	var got strings.Builder
	for i := 0; i < 30; i++ {
		page := platformAppCall(t, a, "local_command_run_status", "logs", v)
		for _, chunk := range page["chunks"].([]publicLogChunk) {
			got.WriteString(chunk.Text)
		}
		if page["finished"] == true {
			break
		}
		v["cursor"] = page["next_cursor"]
	}
	if got.String() != want {
		t.Fatalf("log bytes: got %d, want %d", got.Len(), len(want))
	}
	if _, err := db.Exec("UPDATE runs SET details='expired' WHERE id=?", runID); err != nil {
		t.Fatal(err)
	}
	status := platformAppCall(t, a, "local_command_run_status", "status", v)
	if status["logs_expired"] != true {
		t.Fatal(status)
	}
}

func TestChatPlatformCommandPublishedDespiteHistoryFailure(t *testing.T) {
	a, backend, db, ids := preparePlatformCommands(t, "history fixture")
	if _, err := db.Exec("CREATE TRIGGER fail_history BEFORE UPDATE OF admitted ON runs WHEN NEW.admitted=1 BEGIN SELECT RAISE(FAIL, 'history failure'); END"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TRIGGER fail_history")
	run, _ := startChatCommandFixture(t, a, backend, ids[0])
	if run["warning"] != "history_save_failed" || run["run_id"] == "" {
		t.Fatal(run)
	}
	v := workspace.PlatformArgs{"command_id": ids[0], "run_id": run["run_id"], "include_logs": false}
	status := platformAppCall(t, a, "local_command_run_status", "status", v)
	if status["run_id"] != run["run_id"] {
		t.Fatal(status)
	}
	if stop := platformAppCall(t, a, "local_command_run_status", "stop", v); stop["stop_requested"] != true {
		t.Fatal(stop)
	}
	_, err := (&chatPlatformBridge{app: a}).Call(context.Background(), workspace.PlatformRequest{Tool: "local_command_run_status", Action: "list", Args: v})
	if workspace.Code(err) != "commands_unavailable" {
		t.Fatal(err)
	}
}

func TestChatPlatformCommandUnavailableWithoutRunConfiguration(t *testing.T) {
	a := &App{Commands: localcommands.Open(t.TempDir())}
	for _, tool := range []string{"local_commands_list", "local_command_run", "local_command_run_status"} {
		_, err := (&chatPlatformBridge{app: a}).Call(context.Background(), workspace.PlatformRequest{Tool: tool, Action: "list"})
		if workspace.Code(err) != "commands_unavailable" {
			t.Fatal(err)
		}
	}
}
