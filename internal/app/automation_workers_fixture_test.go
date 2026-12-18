package app

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/workers"
)

type stubWorkerAdapter struct {
	mu      sync.Mutex
	startFn func(ctx context.Context, handle workers.ThreadHandle, spec workers.TurnStartSpec, onEvent func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error)
}

func (s *stubWorkerAdapter) HarnessID() string { return harnesses.HarnessCodex }
func (s *stubWorkerAdapter) OpenThread(ctx context.Context, spec workers.ThreadOpenSpec) (workers.ThreadHandle, error) {
	sid := spec.NativeSessionID
	if sid == "" {
		sid = "thr_" + spec.WorkerID
	}
	return workers.ThreadHandle{Key: spec.WorkerID + ":" + sid, NativeSessionID: sid}, nil
}
func (s *stubWorkerAdapter) StartTurn(ctx context.Context, handle workers.ThreadHandle, spec workers.TurnStartSpec, onEvent func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
	if s.startFn != nil {
		return s.startFn(ctx, handle, spec, onEvent)
	}
	ch := make(chan workers.TurnOutcome, 1)
	ch <- workers.TurnOutcome{
		State:        workers.TurnCompleted,
		NativeTurnID: "nt_1",
		Items: []workers.NativeItem{
			{ItemID: "c1", Type: "agentMessage", Phase: "commentary", Text: "Reading code"},
			{ItemID: "f1", Type: "agentMessage", Phase: "final_answer", Text: "Finding: add context cancellation check"},
		},
	}
	return "nt_1", ch, nil
}
func (s *stubWorkerAdapter) InterruptTurn(ctx context.Context, handle workers.ThreadHandle, nativeTurnID string) error {
	return nil
}
func (s *stubWorkerAdapter) ForceKill(handle workers.ThreadHandle) error { return nil }
func (s *stubWorkerAdapter) InspectThreadTurns(ctx context.Context, handle workers.ThreadHandle) ([]workers.NativeTurnRecord, error) {
	return nil, nil
}
func (s *stubWorkerAdapter) CloseThread(handle workers.ThreadHandle) error { return nil }

func setupM1WorkerNode(t *testing.T, adapter workers.Adapter) (*testNode, harnesses.DelegatedWorkspace, string) {
	t.Helper()
	n := newNode(t, &fakeExecutor{})
	a := n.app
	a.Harnesses.AntigravityConfigPath = filepath.Join(a.Config.Home, "ag_mcp.json")
	a.Harnesses.ClaudeConfigPath = filepath.Join(a.Config.Home, "claude.json")
	a.Harnesses.DisableVersionProbe = true
	a.Harnesses.CmdRunner = func(ctx context.Context, exe string, args ...string) (string, string, error) {
		return "", "No MCP server named 'asterhand' found.", os.ErrNotExist
	}
	// Replace workers service with stub adapter for deterministic app-level integration tests.
	if a.Workers != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = a.Workers.Close(ctx)
		cancel()
	}
	wsSvc, err := workers.NewServiceWithHooks(a.Config.Home, a.Harnesses, a.workerServiceHooks(), adapter)
	if err != nil {
		t.Fatal(err)
	}
	a.Workers = wsSvc

	wsDir := t.TempDir()
	ws, _, err := a.Harnesses.ResolveWorkspace(wsDir, harnesses.AccessReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	fakeCodex := filepath.Join(a.Config.Home, "codex.exe")
	if err := os.WriteFile(fakeCodex, []byte("stub"), 0600); err != nil {
		t.Fatal(err)
	}
	tr := true
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessCodex,
		CollabWorkerEnabled: &tr,
		ManualPath:          &fakeCodex,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		GeneralToolsEnabled: &tr,
		CollabCallerEnabled: &tr,
	}); err != nil {
		t.Fatal(err)
	}
	tok, err := a.Harnesses.CallerTokenForTest(harnesses.HarnessAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	return n, ws, tok
}
