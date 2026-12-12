package workers

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestStallTimeoutAndResultPagination(t *testing.T) {
	fa := &fakeAdapter{
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			if strings.Contains(spec.Prompt, "stall") {
				// Alive process that never emits events or completes!
				return "nt_stall", make(chan TurnOutcome, 1), nil
			}
			ch := make(chan TurnOutcome, 1)
			longText := strings.Repeat("Review finding line.\n", 2000) // ~42 KiB
			ch <- TurnOutcome{
				State:        TurnCompleted,
				NativeTurnID: "nt_long",
				Items:        []NativeItem{{ItemID: "a", Type: "agentMessage", Phase: "final_answer", Text: longText}},
			}
			return "nt_long", ch, nil
		},
	}
	svc, _, ws := setupTestService(t, fa)
	svc.SetBudgets(Budgets{StallTimeout: 180 * time.Millisecond, InterruptGrace: 100 * time.Millisecond})

	w, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "stall-test"})
	if err != nil {
		t.Fatal(err)
	}

	// Stall turn times out, interrupts & force-kills, releases lock!
	ts, err := svc.Send(context.Background(), SendInput{OperationID: "op_stall", WorkerID: w.ID, Prompt: "stall forever"})
	if err != nil {
		t.Fatal(err)
	}
	doneStall, _, _, err := svc.Wait(context.Background(), ts.ID, ws.ID, 5*time.Second)
	if err != nil || doneStall.State != TurnInterrupted || doneStall.ErrorCode != "stall_timeout" {
		t.Fatalf("expected stall_timeout interrupted, got %+v err=%v", doneStall, err)
	}

	// Worker is unlocked and immediately accepts a long review turn with cursor pagination!
	tl, err := svc.Send(context.Background(), SendInput{OperationID: "op_long", WorkerID: w.ID, Prompt: "long review"})
	if err != nil {
		t.Fatalf("worker should be unlocked after stall timeout: %v", err)
	}
	doneLong, preview, trunc, err := svc.Wait(context.Background(), tl.ID, ws.ID, 5*time.Second)
	if err != nil || doneLong.State != TurnCompleted || !trunc || len(preview) == 0 {
		t.Fatalf("expected truncated preview on long review: state=%s trunc=%v len=%d err=%v", doneLong.State, trunc, len(preview), err)
	}
	p1, err := svc.ReadResult(tl.ID, ws.ID, 0, 10000)
	if err != nil || p1.Complete || p1.NextCursor == "" {
		t.Fatalf("expected paginated first slice: %+v err=%v", p1, err)
	}
	var assembled strings.Builder
	assembled.WriteString(p1.Text)
	cur := p1.NextCursor
	for cur != "" {
		var off int
		_, _ = fmt.Sscanf(cur, "%d", &off)
		p, err := svc.ReadResult(tl.ID, ws.ID, off, 10000)
		if err != nil {
			t.Fatal(err)
		}
		assembled.WriteString(p.Text)
		cur = p.NextCursor
	}
	if assembled.Len() != doneLong.ResultBytes {
		t.Fatalf("assembled length mismatch: got %d want %d", assembled.Len(), doneLong.ResultBytes)
	}

	// Verify UTF-8 boundary enforcement on manual misaligned cursor offsets.
	utf8Text := "中文分页测试ABC中文结束"
	if _, _, err := svc.store.SaveResultText(tl.ID, utf8Text, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	// Byte 1 falls inside the first 3-byte UTF-8 rune '中' -> must fail with invalid_cursor.
	if _, err := svc.ReadResult(tl.ID, ws.ID, 1, 100); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Fatalf("expected invalid_cursor on mid-rune UTF-8 offset, got %v", err)
	}
	// Aligned offset 3 ('文') succeeds cleanly without replacement characters.
	aligned, err := svc.ReadResult(tl.ID, ws.ID, 3, 100)
	if err != nil || aligned.Text != "文分页测试ABC中文结束" {
		t.Fatalf("expected clean aligned UTF-8 slice, got %+v err=%v", aligned, err)
	}
}

func TestCompletedTurnUpdatesProgressToAnswerPreview(t *testing.T) {
	fa := &fakeAdapter{
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			ch := make(chan TurnOutcome, 1)
			go func() {
				if onEvent != nil {
					onEvent(AdapterEvent{Kind: "progress", Summary: "Thinking..."})
					onEvent(AdapterEvent{Kind: "delta"})
				}
				ch <- TurnOutcome{
					State:        TurnCompleted,
					NativeTurnID: "nturn_prog",
					Items: []NativeItem{
						{ItemID: "a1", Type: "agentMessage", Phase: "final_answer", Text: "Final concise answer for progress preview"},
					},
				}
			}()
			return "nturn_prog", ch, nil
		},
	}
	svc, _, ws := setupTestService(t, fa)
	defer func() { _ = svc.Close(context.Background()) }()

	w, err := svc.Create(context.Background(), CreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		Alias:         "prog-worker",
		AccessMode:    harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{OperationID: "op_prog", WorkerID: w.ID, Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	done, _, _, err := svc.Wait(context.Background(), turn.ID, "", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != TurnCompleted {
		t.Fatalf("expected completed, got %s", done.State)
	}
	if done.Progress != "Final concise answer for progress preview" {
		t.Fatalf("expected turn.Progress updated to answer preview, got %q", done.Progress)
	}
}

func TestWaitAnyLogsTailWallClockAndACLCheck(t *testing.T) {
	slowGate := make(chan struct{})
	defer close(slowGate)
	fa := &fakeAdapter{
		startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
			ch := make(chan TurnOutcome, 1)
			if strings.Contains(spec.Prompt, "slow") {
				go func() {
					<-slowGate
					ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: "nt_slow", Items: []NativeItem{{ItemID: "s", Type: "agentMessage", Phase: "final_answer", Text: "SLOW_OK"}}}
				}()
				return "nt_slow", ch, nil
			}
			go func() {
				time.Sleep(60 * time.Millisecond)
				ch <- TurnOutcome{State: TurnCompleted, NativeTurnID: "nt_fast", Items: []NativeItem{{ItemID: "f", Type: "agentMessage", Phase: "final_answer", Text: "FAST_OK"}}}
			}()
			return "nt_fast", ch, nil
		},
	}
	svc, _, ws := setupTestService(t, fa)
	defer func() { _ = svc.Close(context.Background()) }()

	w1, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "w1", AccessMode: harnesses.AccessReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	w2, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, Alias: "w2", AccessMode: harnesses.AccessReadOnly})
	if err != nil {
		t.Fatal(err)
	}

	// WallClockSeconds validation bounds
	if _, err := svc.Send(context.Background(), SendInput{OperationID: "op_wc_lo", WorkerID: w1.ID, Prompt: "hi", WallClockSeconds: 10}); err == nil || !strings.Contains(err.Error(), "invalid_parameters") {
		t.Fatalf("expected invalid_parameters for wall_clock_seconds=10, got %v", err)
	}
	if _, err := svc.Send(context.Background(), SendInput{OperationID: "op_wc_hi", WorkerID: w1.ID, Prompt: "hi", WallClockSeconds: 4000}); err == nil || !strings.Contains(err.Error(), "invalid_parameters") {
		t.Fatalf("expected invalid_parameters for wall_clock_seconds=4000, got %v", err)
	}

	t1, err := svc.Send(context.Background(), SendInput{OperationID: "op_s1", WorkerID: w1.ID, Prompt: "slow work", WallClockSeconds: 120})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := svc.Send(context.Background(), SendInput{OperationID: "op_s2", WorkerID: w2.ID, Prompt: "fast work"})
	if err != nil {
		t.Fatal(err)
	}

	// WaitAny returns early as soon as fast turn finishes!
	start := time.Now()
	items, triggered, err := svc.WaitAny(context.Background(), []string{t1.ID, t2.ID}, "", 5*time.Second)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("WaitAny: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("WaitAny should return promptly when fast turn finishes, elapsed=%v", elapsed)
	}
	if triggered != t2.ID || len(items) != 2 {
		t.Fatalf("expected triggered=%s with 2 items, got triggered=%q len=%d", t2.ID, triggered, len(items))
	}
	if items[0].State != TurnRunning && items[0].State != TurnPrepared {
		t.Fatalf("expected slow turn active, got %s", items[0].State)
	}
	if items[1].State != TurnCompleted || items[1].AnswerPreview != "FAST_OK" {
		t.Fatalf("expected fast turn completed with FAST_OK, got %+v", items[1])
	}

	// ReadLogsTail returns latest N entries in ascending seq order.
	for i := 1; i <= 8; i++ {
		if _, err := svc.store.AppendLog(t2.ID, LogEntry{Kind: "tool", Summary: fmt.Sprintf("step-%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	_, tail, hasMore, err := svc.ReadLogsTail(t2.ID, "", 3)
	if err != nil {
		t.Fatalf("ReadLogsTail: %v", err)
	}
	if !hasMore || len(tail) != 3 || tail[0].Summary != "step-6" || tail[1].Summary != "step-7" || tail[2].Summary != "step-8" {
		t.Fatalf("unexpected tail logs: hasMore=%v tail=%+v", hasMore, tail)
	}

	// Read-only DeepSeek ACL preflight on user temp dir must not false-positive.
	if warns := checkDeepSeekWorkspaceACL(t.TempDir()); len(warns) != 0 {
		t.Fatalf("expected no ACL warning on user temp dir, got %v", warns)
	}
}
