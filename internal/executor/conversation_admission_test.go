package executor

import (
	"context"
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/testutil/runtimefixture"
)

func TestPartialStartupPreparesRoleBeforeQueueAndCreate(t *testing.T) {
	r, binding := startupFixture(t)
	process := startupProcess(func() {})
	process.partial = true
	process.pending = map[string]chan chatResult{}
	var actions []string
	process.input = connectionWriter(func(data []byte) (int, error) {
		var cmd chatCommand
		if err := json.Unmarshal(data, &cmd); err != nil {
			return 0, err
		}
		actions = append(actions, cmd.Action)
		reply := chatResult{ID: cmd.ID, Result: json.RawMessage(`{}`)}
		if cmd.Action == "prepare" && len(actions) == 2 {
			reply.Error = conversation.PublicError(conversation.FailKey("unavailable", "err.conv.runtime.recovery_failed"))
		}
		process.takeWaiter(cmd.ID) <- reply
		return len(data), nil
	})
	r.start = func(context.Context, config.Config, openClawOptions, providerBridge, string, string) (*chatProcess, error) {
		return process, nil
	}
	if err := r.Prepare(t.Context(), binding); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Create(t.Context(), binding); err == nil {
		t.Fatal("create dispatched after failed role preparation")
	}
	if _, err := r.Create(t.Context(), binding); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(actions, []string{"prepare", "prepare", "prepare", "create"}) {
		t.Fatal("unexpected bridge calls", actions)
	}
}

func TestChatAdmissionRecoverySharesBudgetAndWaiters(t *testing.T) {
	r, binding := startupFixture(t)
	runtimefixture.Configure(t, r.config)
	entered, release := make(chan struct{}), make(chan struct{})
	var starts, calls atomic.Int32
	var deadline time.Time
	var epoch uint64
	state := "connected"
	r.start = func(ctx context.Context, _ config.Config, _ openClawOptions, _ providerBridge, _, _ string) (*chatProcess, error) {
		current, _ := ctx.Deadline()
		if starts.Add(1) == 1 {
			deadline, epoch = current, ctx.Value(gatewayEpochKey{}).(uint64)
			return nil, errAdmissionConflict
		}
		if !current.Equal(deadline) || ctx.Value(admissionRetryKey{}) != true || ctx.Value(gatewayEpochKey{}).(uint64) <= epoch {
			t.Error("recovery must share the original deadline and use a new gateway epoch")
		}
		close(entered)
		<-release
		return connectionProcess(&calls, &state), nil
	}
	ctx := t.Context()
	_, startup, err := r.beginStartup(ctx, binding)
	if err != nil || startup == nil {
		t.Fatal("missing startup", err)
	}
	<-entered
	for range 3 {
		if ready, err := r.PrepareRead(ctx, binding); ready || err != nil || r.Connection(ctx, true) != "connecting" {
			t.Error("recovery published before admission", ready, err)
		}
	}
	close(release)
	<-startup.done
	if startup.err != nil || starts.Load() != 2 || calls.Load() != 0 || r.Connection(ctx, false) != "connected" {
		t.Fatal("recovery did not publish exactly once", startup.err, starts.Load(), calls.Load())
	}
}

func TestChatAdmissionFailureStopsHistoryPollingUntilExplicitRefresh(t *testing.T) {
	for _, configured := range []bool{false, true} {
		r, binding := startupFixture(t)
		if configured {
			runtimefixture.Configure(t, r.config)
		}
		var starts atomic.Int32
		r.start = func(ctx context.Context, _ config.Config, _ openClawOptions, _ providerBridge, _, _ string) (*chatProcess, error) {
			switch starts.Add(1) {
			case 1:
				return nil, errAdmissionConflict
			case 2:
				return nil, conversation.FailKey("unavailable", "err.conv.runtime.recovery_failed")
			default:
				return startupProcess(func() {}), nil
			}
		}
		ctx := t.Context()
		started := time.Now().Add(-time.Hour)
		if _, err := r.Observe(ctx, binding, "existing-turn", started); err == nil || starts.Load() != 2 {
			t.Fatal("reconciliation should start a cold runtime and stop on the second conflict")
		}
		for range 3 {
			if err := r.Cancel(ctx, binding, "existing-turn"); err == nil {
				t.Fatal("timeout cancellation ignored failed startup")
			}
			if _, err := r.Observe(ctx, binding, "existing-turn", started); err == nil {
				t.Fatal("reconciliation ignored failed startup")
			}
			if _, err := r.History(ctx, binding, 0, ""); err == nil {
				t.Fatal("history ignored failed startup")
			}
			if ready, err := r.PrepareRead(ctx, binding); ready || err == nil || conversation.PublicError(err).MessageKey != "err.conv.runtime.recovery_failed" {
				t.Fatal("history lost the terminal recovery error", err)
			}
			if r.Connection(ctx, false) != "unavailable" || starts.Load() != 2 {
				t.Fatal("poll restarted a failed runtime")
			}
		}
		r.Connection(ctx, true)
		if _, err := r.PrepareRead(ctx, binding); err != nil {
			t.Fatal("explicit refresh did not clear the failure", err)
		}
		if _, err := r.ensure(ctx, binding); err != nil || starts.Load() != 3 {
			t.Fatal("manual recovery failed", err)
		}
	}
}
