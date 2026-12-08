package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/workers"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type chatPlatformSteeringAdapter struct {
	stubWorkerAdapter
	steered       chan string
	interrupted   chan struct{}
	interruptOnce sync.Once
}

func (a *chatPlatformSteeringAdapter) SteerTurn(ctx context.Context, _ workers.ThreadHandle, _ string, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a.steered <- text
	return nil
}

func (a *chatPlatformSteeringAdapter) InterruptTurn(_ context.Context, _ workers.ThreadHandle, _ string) error {
	a.interruptOnce.Do(func() { close(a.interrupted) })
	return nil
}

func TestChatPlatformWorkerSteerAndCancelRunningTurn(t *testing.T) {
	adapter := &chatPlatformSteeringAdapter{steered: make(chan string, 1), interrupted: make(chan struct{})}
	adapter.startFn = func(_ context.Context, _ workers.ThreadHandle, _ workers.TurnStartSpec, _ func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
		out := make(chan workers.TurnOutcome, 1)
		go func() { <-adapter.interrupted; out <- workers.TurnOutcome{State: workers.TurnCancelled} }()
		return "native-platform-steer", out, nil
	}
	n, ws, _ := setupM1WorkerNode(t, adapter)
	a := n.app
	worker := platformAppCall(t, a, "coding_worker_create", "", workspace.PlatformArgs{"harness_id": "codex", "workspace_root": ws.RootPath, "access_mode": "read_only"})
	start := platformAppCall(t, a, "coding_worker_send", "send", workspace.PlatformArgs{"worker_id": worker["worker_id"], "prompt": "Wait for the fixture"})
	id := start["turn_id"].(string)
	await(t, "worker ready to steer", func() bool {
		turn, err := a.Workers.GetTurn(id, "")
		return err == nil && turn.State == workers.TurnRunning && turn.NativeTurnID != ""
	})
	platformAppCall(t, a, "coding_worker_send", "steer", workspace.PlatformArgs{"turn_id": id, "text": "Review the fixture only"})
	select {
	case s := <-adapter.steered:
		if s != "Review the fixture only" {
			t.Fatal(s)
		}
	case <-time.After(time.Second):
		t.Fatal("no native steer")
	}
	platformAppCall(t, a, "coding_worker_wait", "cancel", workspace.PlatformArgs{"turn_id": id})
	await(t, "worker cancelled by chat", func() bool {
		turn, err := a.Workers.GetTurn(id, "")
		return err == nil && turn.State == workers.TurnCancelled
	})
}
