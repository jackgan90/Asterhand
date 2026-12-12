package workers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestReadOnlyContextStartStopUnconfirmed(t *testing.T) {
	for _, tc := range []struct {
		name         string
		startErr     error
		wantSnapshot string
	}{
		{"before write", ErrPreStartFailed, SnapshotPending},
		{"write unacknowledged", errors.New("broken pipe after write"), SnapshotDeliveryUncertain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adapter := &multiHarnessAdapter{
				id: harnesses.HarnessCodex,
				fakeAdapter: fakeAdapter{
					startFn: func(context.Context, ThreadHandle, TurnStartSpec, func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
						return "", nil, tc.startErr
					},
					forceKillFn: func(ThreadHandle) error { return ErrProcessStopUnconfirmed },
				},
			}
			svc, _, ws, _ := setupContextTestEnv(t, adapter)
			src := seedSourceWorkerTurn(t, svc, ws.RootPath, "Shared topic", "Shared answer")
			w, err := svc.Create(t.Context(), CreateInput{
				HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessReadOnly,
				ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
			})
			if err != nil {
				t.Fatal(err)
			}
			turn, err := svc.Send(t.Context(), SendInput{WorkerID: w.ID, Prompt: "review"})
			if err != nil {
				t.Fatal(err)
			}
			got, _, _, err := svc.Wait(t.Context(), turn.ID, ws.ID, 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if got.State != TurnReconcile || got.ErrorCode != "process_stop_unconfirmed" || got.WriteLockRetained {
				t.Errorf("state=%s code=%s lock retained=%v", got.State, got.ErrorCode, got.WriteLockRetained)
			}
			snap, err := svc.store.GetContextSnapshot(w.ID)
			if err != nil {
				t.Fatal(err)
			}
			if snap.Status != tc.wantSnapshot {
				t.Errorf("snapshot=%s, want %s", snap.Status, tc.wantSnapshot)
			}
		})
	}
}
