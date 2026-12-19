package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/contexts"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// TestP15ClaudeStrictProcessAndPayloadAcceptanceAndDeepSeekCancelled verifies
// positive session_id/is_error/proc checks on Claude turn_accepted and DSH
// stopReason="cancelled" acceptance evidence.
func TestP15ClaudeStrictProcessAndPayloadAcceptanceAndDeepSeekCancelled(t *testing.T) {
	// 1. Claude: missing session_id or missing is_error on result must NOT emit turn_accepted.
	claudeA := &ClaudeAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			p := newPipeFakeProc()
			go func() {
				defer p.finish()
				sc := bufio.NewScanner(p.inR)
				for sc.Scan() {
					var msg map[string]any
					if json.Unmarshal(sc.Bytes(), &msg) != nil {
						continue
					}
					switch msg["type"] {
					case "control_request":
						reqID, _ := msg["request_id"].(string)
						writeJSONLine(p.outW, map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": reqID, "response": map[string]any{}}})
					case "user":
						// Deliberately omit session_id on assistant and omit is_error on result!
						writeJSONLine(p.outW, map[string]any{"type": "assistant", "message": map[string]any{"id": "m1", "content": []map[string]any{{"type": "text", "text": "no sid"}}}})
						writeJSONLine(p.outW, map[string]any{"type": "result", "subtype": "success", "result": "done"})
					}
				}
			}()
			return p, nil
		},
	}
	ch, err := claudeA.OpenThread(context.Background(), ThreadOpenSpec{WorkerID: "w1", Executable: "claude", WorkspaceRoot: t.TempDir(), AccessMode: harnesses.AccessReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = claudeA.CloseThread(ch) }()
	var acceptedCount atomic.Int32
	_, doneCh, err := claudeA.StartTurn(context.Background(), ch, TurnStartSpec{AttemptTurnID: "t1", Prompt: "hi"}, func(ev AdapterEvent) {
		if ev.Kind == "turn_accepted" {
			acceptedCount.Add(1)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	<-doneCh
	if acceptedCount.Load() != 0 {
		t.Fatalf("Claude must NOT emit turn_accepted without positive session_id and explicit is_error=false, got %d", acceptedCount.Load())
	}

	// 2. DeepSeek: matching session/prompt response with stopReason="cancelled" MUST emit turn_accepted!
	dshA := &DeepSeekAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			p := newPipeFakeProc()
			go func() {
				defer p.finish()
				sc := bufio.NewScanner(p.inR)
				for sc.Scan() {
					var req struct {
						ID     int64  `json:"id"`
						Method string `json:"method"`
					}
					if json.Unmarshal(sc.Bytes(), &req) != nil {
						continue
					}
					switch req.Method {
					case "initialize":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
					case "session/new":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"sessionId": "dsh_sid_1"}})
					case "session/prompt":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"stopReason": "cancelled"}})
					case "session/close":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
					}
				}
			}()
			return p, nil
		},
	}
	dh, err := dshA.OpenThread(context.Background(), ThreadOpenSpec{WorkerID: "w2", Executable: "dsh", WorkspaceRoot: t.TempDir(), AccessMode: harnesses.AccessReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dshA.CloseThread(dh) }()
	var dshAccepted atomic.Int32
	_, dshDone, err := dshA.StartTurn(context.Background(), dh, TurnStartSpec{AttemptTurnID: "td1", Prompt: "hi"}, func(ev AdapterEvent) {
		if ev.Kind == "turn_accepted" {
			dshAccepted.Add(1)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	out := <-dshDone
	if out.State != TurnInterrupted || dshAccepted.Load() != 1 {
		t.Fatalf("DeepSeek cancelled stopReason expected state=interrupted & turn_accepted=1, got state=%s accepted=%d", out.State, dshAccepted.Load())
	}
}

// TestP18WorkerReaderNewestAnchorSecretExclusionAndChunkRedaction tests P1-8 & P1-7:
// >64 turns preserves Turn anchor + newest turns, excludes HasSecretInput turns,
// and redacts chunked answers BEFORE per-turn truncation.
func TestP18WorkerReaderNewestAnchorSecretExclusionAndChunkRedaction(t *testing.T) {
	svc, _, ws, _ := setupContextTestEnv(t, &fakeAdapter{})
	now := time.Now().UTC()
	srcW := Worker{ID: "wkr_src_70", WorkspaceID: ws.ID, WorkspaceRoot: ws.RootPath, HarnessID: harnesses.HarnessCodex, AccessMode: harnesses.AccessReadOnly, State: WorkerIdle, SessionEpoch: 1, CreatedAt: now, UpdatedAt: now}
	if err := svc.store.SaveWorker(srcW); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 75; i++ {
		tid := fmt.Sprintf("turn_seq_%03d", i)
		ts := now.Add(time.Duration(i) * time.Second)
		turn := Turn{
			ID: tid, WorkerID: srcW.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
			TurnSeq: i, State: TurnCompleted, AnswerAvailable: true, AnswerSource: AnswerSourceFinal,
			PromptBytes: 20, ResultBytes: 20, HasSecretInput: i == 73,
			StartedAt: ts, UpdatedAt: ts, FinishedAt: &ts,
		}
		prompt := fmt.Sprintf("PROMPT_%03d", i)
		answer := fmt.Sprintf("ANSWER_%03d", i)
		if i <= 5 {
			// Simulate expired old prompts/answers on turns 1..5!
			prompt = ""
			answer = ""
		}
		if i == 75 {
			// 300 KiB chunked answer with a PEM key spanning right across the 256 KiB cap!
			answer = strings.Repeat("Z", (256<<10)-30) + "-----BEGIN RSA PRIVATE KEY-----\nSECRET_CHUNK_PEM_DATA\n-----END RSA PRIVATE KEY-----"
		}
		if _, _, err := svc.store.SaveNewTurnWithSnapshotCheck(turn, nil, prompt, ts); err != nil {
			t.Fatal(err)
		}
		if answer != "" {
			if _, _, err := svc.store.SaveResultText(tid, answer, ts); err != nil {
				t.Fatal(err)
			}
		}
	}

	res, err := svc.store.ReadCompletedTurnsForContext(context.Background(), srcW.ID, 64)
	if err != nil {
		t.Fatal(err)
	}
	if !res.HasExpired || !res.HasSecretSkipped || res.OmittedTurns != 5 {
		t.Fatalf("expected HasExpired, HasSecretSkipped, and OmittedTurns==5, got hasExp=%v hasSec=%v omitted=%d", res.HasExpired, res.HasSecretSkipped, res.OmittedTurns)
	}
	if len(res.Rows) != 64 {
		t.Fatalf("expected 64 selected rows (anchor + 63 newest), got %d", len(res.Rows))
	}
	if res.Rows[0].Turn.TurnSeq != 6 || res.Rows[len(res.Rows)-1].Turn.TurnSeq != 75 {
		t.Fatalf("expected anchor TurnSeq=6 and newest TurnSeq=75, got first=%d last=%d", res.Rows[0].Turn.TurnSeq, res.Rows[len(res.Rows)-1].Turn.TurnSeq)
	}
	for _, r := range res.Rows {
		if r.Turn.TurnSeq == 73 {
			t.Fatal("secret-input turn 73 MUST be excluded")
		}
	}
	lastAns := res.Rows[len(res.Rows)-1].AnswerText
	if strings.Contains(lastAns, "SECRET_CHUNK_PEM_DATA") || strings.Contains(lastAns, "BEGIN RSA PRIVATE KEY") {
		t.Fatalf("PEM key spanning 256 KiB chunk boundary leaked into WorkerReader output!")
	}
}

// TestP24CompleteBreakpoint3MatrixAndRealAdapterWireFrames covers the remaining two
// Breakpoint 3 cells ((ZeroWrite=T, kill=nil) and (ZeroWrite=F, kill=err)) AND
// verifies actual encoded wire frames from all 3 real adapters fit within
// measureEncodedTurnPayloadBytes + WireEnvelopeReserveBytes (4 KiB).
func TestP24CompleteBreakpoint3MatrixAndRealAdapterWireFrames(t *testing.T) {
	// Part 1: Remaining 2 Breakpoint 3 cells.
	var (
		mu        sync.Mutex
		mode      string
		killFails bool
	)
	codexFake := &multiHarnessAdapter{
		id: harnesses.HarnessCodex,
		fakeAdapter: fakeAdapter{
			startFn: func(ctx context.Context, handle ThreadHandle, spec TurnStartSpec, onEvent func(AdapterEvent)) (string, <-chan TurnOutcome, error) {
				mu.Lock()
				m := mode
				mu.Unlock()
				if m == "zero_write" {
					return "", nil, fmt.Errorf("%w: pre-start fail", ErrPreStartFailed)
				}
				return "", nil, errors.New("post-write EOF")
			},
			forceKillFn: func(handle ThreadHandle) error {
				mu.Lock()
				defer mu.Unlock()
				if killFails {
					return ErrProcessStopUnconfirmed
				}
				return nil
			},
		},
	}
	svc, _, ws, _ := setupContextTestEnv(t, codexFake)
	src := seedSourceWorkerTurn(t, svc, ws.RootPath, "Matrix prompt", "Matrix answer")

	// Cell (ZeroWrite=true, killErr==nil): snapshot -> pending, TurnFailed, WorkerIdle, write lock RELEASED.
	mu.Lock()
	mode, killFails = "zero_write", false
	mu.Unlock()
	wk1, _ := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessWorkspaceWrite,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	t1, _ := svc.Send(context.Background(), SendInput{WorkerID: wk1.ID, Prompt: "cell1"})
	r1, _, _, _ := svc.Wait(context.Background(), t1.ID, ws.ID, 5*time.Second)
	s1, _ := svc.store.GetContextSnapshot(wk1.ID)
	w1Now, _ := svc.GetWorker(wk1.ID, ws.ID)
	if r1.State != TurnFailed || r1.WriteLockRetained || w1Now.State != WorkerIdle || s1.Status != SnapshotPending {
		t.Fatalf("cell (T, nil) mismatch: turn=%s retained=%v worker=%s snap=%s", r1.State, r1.WriteLockRetained, w1Now.State, s1.Status)
	}

	// Cell (ZeroWrite=false, killErr!=nil): snapshot -> delivery_uncertain, TurnReconcile, write lock RETAINED!
	mu.Lock()
	mode, killFails = "post_write", true
	mu.Unlock()
	wk2, _ := svc.Create(context.Background(), CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessWorkspaceWrite,
		ContextSource: &ContextSourceSpec{Mode: contexts.ModeWorker, SourceWorkerID: src.ID, MaxBytes: 8 << 10},
	})
	t2, _ := svc.Send(context.Background(), SendInput{WorkerID: wk2.ID, Prompt: "cell4"})
	r2, _, _, _ := svc.Wait(context.Background(), t2.ID, ws.ID, 5*time.Second)
	s2, _ := svc.store.GetContextSnapshot(wk2.ID)
	if r2.State != TurnReconcile || r2.ErrorCode != "process_stop_unconfirmed" || !r2.WriteLockRetained || s2.Status != SnapshotDeliveryUncertain {
		t.Fatalf("cell (F, err) mismatch: turn=%s code=%s retained=%v snap=%s", r2.State, r2.ErrorCode, r2.WriteLockRetained, s2.Status)
	}

	// Part 2: Capture ACTUAL encoded wire frames from all 3 real adapters vs estimator + 4 KiB reserve.
	worstSID := strings.Repeat("s", 128)
	worstCorr := strings.Repeat("c", 64)
	testPrompt := "<shared_context_snapshot>hello & world <tag></shared_context_snapshot>\n\nTask & prompt"
	roleHint := "Be concise & strict"

	// Codex actual frame
	var codexFrameLen int
	codexFrameCh := make(chan int, 1)
	cAdapter := &CodexAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			p := newPipeFakeProc()
			go func() {
				defer p.finish()
				sc := bufio.NewScanner(p.inR)
				for sc.Scan() {
					line := sc.Bytes()
					var req struct {
						ID     int64  `json:"id"`
						Method string `json:"method"`
					}
					if json.Unmarshal(line, &req) != nil {
						continue
					}
					switch req.Method {
					case "initialize":
						writeJSONLine(p.outW, map[string]any{"id": req.ID, "result": map[string]any{}})
					case "thread/start":
						writeJSONLine(p.outW, map[string]any{"id": req.ID, "result": map[string]any{"thread": map[string]any{"id": worstSID}}})
					case "turn/start":
						codexFrameCh <- len(line) + 1
						writeJSONLine(p.outW, map[string]any{"id": req.ID, "result": map[string]any{"turn": map[string]any{"id": "t_1"}}})
						writeJSONLine(p.outW, map[string]any{"method": "turn/completed", "params": map[string]any{"turn": map[string]any{"id": "t_1", "status": "completed"}}})
					}
				}
			}()
			return p, nil
		},
	}
	ch1, err := cAdapter.OpenThread(context.Background(), ThreadOpenSpec{WorkerID: "wc", Executable: "codex", WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman})
	if err != nil {
		t.Fatal(err)
	}
	_, d1, err := cAdapter.StartTurn(context.Background(), ch1, TurnStartSpec{ThreadID: ch1.NativeSessionID, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman, Prompt: testPrompt, ClientCorrelationID: worstCorr, Model: "gpt-6.2-sol", ReasoningEffort: "xhigh"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	codexFrameLen = <-codexFrameCh
	<-d1
	_ = cAdapter.CloseThread(ch1)
	estCodex, _ := measureEncodedTurnPayloadBytes(TurnWireEstimateInput{HarnessID: harnesses.HarnessCodex, AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman, WorkspaceRoot: ws.RootPath, FirstTurn: true, Model: "gpt-6.2-sol", ReasoningEffort: "xhigh", Prompt: testPrompt})
	if codexFrameLen > estCodex+WireEnvelopeReserveBytes {
		t.Fatalf("Codex actual wire frame (%d) exceeded estimate (%d) + 4KiB reserve", codexFrameLen, estCodex)
	}

	// Claude actual frame
	claudeFrameCh := make(chan int, 1)
	clAdapter := &ClaudeAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			p := newPipeFakeProc()
			go func() {
				defer p.finish()
				sc := bufio.NewScanner(p.inR)
				for sc.Scan() {
					line := sc.Bytes()
					var msg map[string]any
					if json.Unmarshal(line, &msg) != nil {
						continue
					}
					if msg["type"] == "control_request" {
						reqID, _ := msg["request_id"].(string)
						writeJSONLine(p.outW, map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": reqID, "response": map[string]any{}}})
					} else if msg["type"] == "user" {
						claudeFrameCh <- len(line) + 1
						writeJSONLine(p.outW, map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "ok"})
					}
				}
			}()
			return p, nil
		},
	}
	ch2, err := clAdapter.OpenThread(context.Background(), ThreadOpenSpec{WorkerID: "wcl", Executable: "claude", WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessWorkspaceWrite})
	if err != nil {
		t.Fatal(err)
	}
	_, d2, err := clAdapter.StartTurn(context.Background(), ch2, TurnStartSpec{Prompt: testPrompt, ClientCorrelationID: worstCorr}, nil)
	if err != nil {
		t.Fatal(err)
	}
	claudeFrameLen := <-claudeFrameCh
	<-d2
	_ = clAdapter.CloseThread(ch2)
	estClaude, _ := measureEncodedTurnPayloadBytes(TurnWireEstimateInput{HarnessID: harnesses.HarnessClaudeCode, FirstTurn: true, Prompt: testPrompt})
	if claudeFrameLen > estClaude+WireEnvelopeReserveBytes {
		t.Fatalf("Claude actual wire frame (%d) exceeded estimate (%d) + 4KiB reserve", claudeFrameLen, estClaude)
	}

	// DeepSeek actual frame
	dshFrameCh := make(chan int, 1)
	dsAdapter := &DeepSeekAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			p := newPipeFakeProc()
			go func() {
				defer p.finish()
				sc := bufio.NewScanner(p.inR)
				for sc.Scan() {
					line := sc.Bytes()
					var req struct {
						ID     int64  `json:"id"`
						Method string `json:"method"`
					}
					if json.Unmarshal(line, &req) != nil {
						continue
					}
					switch req.Method {
					case "initialize":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
					case "session/new":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"sessionId": worstSID}})
					case "session/prompt":
						dshFrameCh <- len(line) + 1
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"stopReason": "end_turn"}})
					case "session/close":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
					}
				}
			}()
			return p, nil
		},
	}
	ch3, err := dsAdapter.OpenThread(context.Background(), ThreadOpenSpec{WorkerID: "wds", Executable: "dsh", WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessWorkspaceWrite, RoleHint: roleHint})
	if err != nil {
		t.Fatal(err)
	}
	_, d3, err := dsAdapter.StartTurn(context.Background(), ch3, TurnStartSpec{Prompt: testPrompt, ClientCorrelationID: worstCorr}, nil)
	if err != nil {
		t.Fatal(err)
	}
	dshFrameLen := <-dshFrameCh
	<-d3
	_ = dsAdapter.CloseThread(ch3)
	estDSH, _ := measureEncodedTurnPayloadBytes(TurnWireEstimateInput{HarnessID: harnesses.HarnessDeepSeek, RoleHint: roleHint, FirstTurn: true, Prompt: testPrompt})
	if dshFrameLen > estDSH+WireEnvelopeReserveBytes {
		t.Fatalf("DeepSeek actual wire frame (%d) exceeded estimate (%d) + 4KiB reserve", dshFrameLen, estDSH)
	}
}

// TestR3P18WorkerReaderSingleSnapshotExcludesFallbackAndHonorsCommitCtx verifies:
// (1) WorkerReader excludes fallback_last_candidate_assistant_message answers (exports only final_answer);
// (2) WorkerReader reads via readDB without blocking on Store.mu;
// (3) CreateWorkerWithSnapshot honors ctx timeout while waiting for Store.mu.
func TestR3P18WorkerReaderSingleSnapshotExcludesFallbackAndHonorsCommitCtx(t *testing.T) {
	svc, _, ws, _ := setupContextTestEnv(t, &fakeAdapter{})
	now := time.Now().UTC()
	src, err := svc.Create(context.Background(), CreateInput{HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessReadOnly})
	if err != nil {
		t.Fatal(err)
	}

	// Turn 1: completed with fallback_last_candidate_assistant_message -> prompt kept, fallback answer MUST NOT export!
	t1 := Turn{
		ID: "turn_fb_only", WorkerID: src.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
		TurnSeq: 1, State: TurnCompleted, AnswerAvailable: true, AnswerSource: AnswerSourceFallback,
		PromptBytes: 16, StartedAt: now, UpdatedAt: now,
	}
	if _, _, err := svc.store.SaveNewTurnWithSnapshotCheck(t1, nil, "KEEP_PROMPT_1", now); err != nil {
		t.Fatal(err)
	}
	if n, _, err := svc.store.SaveResultText(t1.ID, "FALLBACK_ANSWER_MUST_NOT_EXPORT", now); err == nil {
		t1.ResultBytes = n
		_ = svc.store.SaveTurn(t1)
	}

	// Turn 2: completed with final_answer -> both prompt and final_answer export!
	t2 := Turn{
		ID: "turn_final_ok", WorkerID: src.ID, WorkspaceID: ws.ID, HarnessID: harnesses.HarnessCodex,
		TurnSeq: 2, State: TurnCompleted, AnswerAvailable: true, AnswerSource: AnswerSourceFinal,
		PromptBytes: 16, StartedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second),
	}
	if _, _, err := svc.store.SaveNewTurnWithSnapshotCheck(t2, nil, "KEEP_PROMPT_2", now); err != nil {
		t.Fatal(err)
	}
	if n, _, err := svc.store.SaveResultText(t2.ID, "FINAL_ANSWER_OK", now); err == nil {
		t2.ResultBytes = n
		_ = svc.store.SaveTurn(t2)
	}

	// Hold Store.mu exclusively while testing BOTH:
	// (a) ReadCompletedTurnsForContext still succeeds immediately via dedicated readDB!
	// (b) CreateWorkerWithSnapshot honors short ctx timeout on LockContext!
	svc.store.mu.Lock()
	defer svc.store.mu.Unlock()

	readRes, err := svc.store.ReadCompletedTurnsForContext(context.Background(), src.ID, 10)
	if err != nil {
		t.Fatalf("ReadCompletedTurnsForContext blocked or failed while Store.mu held: %v", err)
	}
	if len(readRes.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(readRes.Rows))
	}
	if readRes.Rows[0].PromptText != "KEEP_PROMPT_1" || readRes.Rows[0].AnswerText != "" {
		t.Fatalf("fallback answer MUST NOT be exported by WorkerReader: got prompt=%q answer=%q", readRes.Rows[0].PromptText, readRes.Rows[0].AnswerText)
	}
	if readRes.Rows[1].AnswerText != "FINAL_ANSWER_OK" {
		t.Fatalf("expected final_answer exported, got %q", readRes.Rows[1].AnswerText)
	}

	shortCtx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	_, _, _, _, cErr := svc.store.CreateWorkerWithSnapshot(shortCtx, Worker{ID: "wkr_ctx_to", WorkspaceID: ws.ID}, nil, now, nil)
	if !errors.Is(cErr, context.DeadlineExceeded) {
		t.Fatalf("expected CreateWorkerWithSnapshot to fail context.DeadlineExceeded when Store.mu held past deadline, got %v", cErr)
	}
}
