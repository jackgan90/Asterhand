package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type observedTurnConfig struct {
	model      string
	effort     string
	sentModel  string
	sentEffort string
}

type collabCapture struct {
	usedCollab bool
	mode       string
	model      string
	effortNil  bool
	devInstr   *string
}

func setupHarnessForDefaultsTest(t *testing.T, harnessID string) (string, *harnesses.Service, string) {
	t.Helper()
	home := t.TempDir()
	wsDir := t.TempDir()
	hs, err := harnesses.Open(home, "")
	if err != nil {
		t.Fatal(err)
	}
	fakeExe := filepath.Join(home, harnessID+".cmd")
	if err := os.WriteFile(fakeExe, []byte("@echo off\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	enable := true
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnessID,
		CollabWorkerEnabled: &enable,
		ManualPath:          &fakeExe,
	}); err != nil {
		t.Fatal(err)
	}
	return home, hs, wsDir
}

func sendAndWaitDefaultsTurn(t *testing.T, s *Service, w Worker, opID, prompt, modelReq, effortReq string) {
	t.Helper()
	turn, err := s.Send(context.Background(), SendInput{
		OperationID:     opID,
		WorkerID:        w.ID,
		Prompt:          prompt,
		Model:           modelReq,
		ReasoningEffort: effortReq,
	})
	if err != nil {
		t.Fatalf("Send(%s): %v", opID, err)
	}
	got, _, _, err := s.Wait(context.Background(), turn.ID, w.WorkspaceID, 5*time.Second)
	if err != nil || got.State != TurnCompleted {
		t.Fatalf("Wait(%s): state=%s err=%v msg=%s", opID, got.State, err, got.ErrorMessage)
	}
}

// codexDefaultsPeer models stateful codex-cli app-server thread defaults and
// optional collaborationMode resets across turns and thread/resume.
type codexDefaultsPeer struct {
	observeRequest           func(string, map[string]any)
	mu                       sync.Mutex
	threadID                 string
	initialEffort            string
	turnPrefix               string
	trackCollab              bool
	threadModel              string
	threadEffort             string
	resumeMode               string
	resumeDevInstr           *string
	experimentalAPIRequested bool
	spawns                   int
	resumes                  int
	turnSeq                  int
	observed                 []observedTurnConfig
	collabSeen               []collabCapture
}

func newCodexDefaultsPeer(threadID, initialEffort, turnPrefix string, trackCollab bool) *codexDefaultsPeer {
	return &codexDefaultsPeer{
		threadID:      threadID,
		initialEffort: initialEffort,
		turnPrefix:    turnPrefix,
		trackCollab:   trackCollab,
		threadModel:   "gpt-5.4",
		threadEffort:  initialEffort,
		resumeMode:    "default",
	}
}

func (c *codexDefaultsPeer) makeAdapter() *CodexAdapter {
	return &CodexAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			c.mu.Lock()
			c.spawns++
			c.mu.Unlock()
			p := newPipeFakeProc()
			go func() {
				defer p.finish()
				sc := bufio.NewScanner(p.inR)
				for sc.Scan() {
					c.handleLine(p, sc.Bytes())
				}
			}()
			return p, nil
		},
	}
}

func (c *codexDefaultsPeer) handleLine(p *pipeFakeProc, line []byte) {
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params map[string]any  `json:"params"`
	}
	if json.Unmarshal(line, &msg) != nil {
		return
	}
	if c.observeRequest != nil {
		c.observeRequest(msg.Method, msg.Params)
	}
	switch msg.Method {
	case "initialize":
		if c.trackCollab {
			if caps, ok := msg.Params["capabilities"].(map[string]any); ok {
				if exp, _ := caps["experimentalApi"].(bool); exp {
					c.mu.Lock()
					c.experimentalAPIRequested = true
					c.mu.Unlock()
				}
			}
		}
		writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
	case "thread/start":
		c.handleThreadStart(p, msg.ID, msg.Params)
	case "thread/resume":
		c.handleThreadResume(p, msg.ID, msg.Params)
	case "turn/start":
		c.handleTurnStart(p, msg.ID, msg.Params)
	}
}

func (c *codexDefaultsPeer) handleThreadStart(p *pipeFakeProc, id json.RawMessage, params map[string]any) {
	c.mu.Lock()
	c.threadModel = "gpt-5.4"
	c.threadEffort = c.initialEffort
	if !c.trackCollab {
		if m, _ := params["model"].(string); m != "" {
			c.threadModel = m
		}
	}
	curM, curE := c.threadModel, c.threadEffort
	c.mu.Unlock()
	var effAny any
	if curE != "" {
		effAny = curE
	}
	writeJSONLine(p.outW, map[string]any{
		"jsonrpc": "2.0", "id": id,
		"result": map[string]any{
			"thread":          map[string]any{"id": c.threadID},
			"model":           curM,
			"reasoningEffort": effAny,
		},
	})
}

func (c *codexDefaultsPeer) handleThreadResume(p *pipeFakeProc, id json.RawMessage, params map[string]any) {
	c.mu.Lock()
	c.resumes++
	if !c.trackCollab {
		if m, _ := params["model"].(string); m != "" {
			c.threadModel = m
		}
	}
	curM, curE := c.threadModel, c.threadEffort
	curMode := c.resumeMode
	var devAny any
	if c.resumeDevInstr != nil {
		devAny = *c.resumeDevInstr
	}
	c.mu.Unlock()
	var effAny any
	if curE != "" {
		effAny = curE
	}
	res := map[string]any{
		"thread":          map[string]any{"id": c.threadID},
		"model":           curM,
		"reasoningEffort": effAny,
	}
	if c.trackCollab {
		res["collaborationMode"] = map[string]any{
			"mode": curMode,
			"settings": map[string]any{
				"model":                  curM,
				"reasoning_effort":       effAny,
				"developer_instructions": devAny,
			},
		}
	}
	writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": id, "result": res})
}

func (c *codexDefaultsPeer) handleTurnStart(p *pipeFakeProc, id json.RawMessage, params map[string]any) {
	c.mu.Lock()
	c.turnSeq++
	tid := fmt.Sprintf("%s_%d", c.turnPrefix, c.turnSeq)
	var capRec collabCapture
	if c.trackCollab {
		if cm, ok := params["collaborationMode"].(map[string]any); ok {
			capRec.usedCollab = true
			capRec.mode, _ = cm["mode"].(string)
			if st, ok := cm["settings"].(map[string]any); ok {
				capRec.model, _ = st["model"].(string)
				if capRec.model != "" {
					c.threadModel = capRec.model
				}
				if effVal, exists := st["reasoning_effort"]; exists && effVal == nil {
					capRec.effortNil = true
					c.threadEffort = ""
				} else if effStr, ok := effVal.(string); ok {
					c.threadEffort = effStr
				}
				if di, ok := st["developer_instructions"].(string); ok {
					v := di
					capRec.devInstr = &v
				}
			}
		} else {
			// Mimic codex-cli 0.171.0: omitted or null effort preserves prior effort!
			if m, _ := params["model"].(string); m != "" {
				c.threadModel = m
			}
			if e, _ := params["effort"].(string); e != "" {
				c.threadEffort = e
			}
		}
		c.collabSeen = append(c.collabSeen, capRec)
	} else {
		if m, _ := params["model"].(string); m != "" {
			c.threadModel = m
		}
		if e, _ := params["effort"].(string); e != "" {
			c.threadEffort = e
		}
	}
	sentM, _ := params["model"].(string)
	sentE, _ := params["effort"].(string)
	c.observed = append(c.observed, observedTurnConfig{
		model:      c.threadModel,
		effort:     c.threadEffort,
		sentModel:  sentM,
		sentEffort: sentE,
	})
	c.mu.Unlock()

	writeJSONLine(p.outW, map[string]any{
		"jsonrpc": "2.0", "id": id,
		"result": map[string]any{"turn": map[string]any{"id": tid, "status": "inProgress"}},
	})
	writeJSONLine(p.outW, map[string]any{
		"jsonrpc": "2.0", "method": "item/completed",
		"params": map[string]any{
			"item": map[string]any{
				"id": "item_" + tid, "type": "agentMessage", "phase": "final_answer", "text": "ok",
			},
		},
	})
	writeJSONLine(p.outW, map[string]any{
		"jsonrpc": "2.0", "method": "turn/completed",
		"params": map[string]any{"turn": map[string]any{"id": tid, "status": "completed"}},
	})
}

func (c *codexDefaultsPeer) snapshot() (observed []observedTurnConfig, collab []collabCapture, spawns, resumes int, expAPI bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]observedTurnConfig(nil), c.observed...),
		append([]collabCapture(nil), c.collabSeen...),
		c.spawns,
		c.resumes,
		c.experimentalAPIRequested
}

func runDirectCodexTurn(t *testing.T, adapter *CodexAdapter, h ThreadHandle, spec TurnStartSpec) {
	t.Helper()
	_, done, err := adapter.StartTurn(context.Background(), h, spec, nil)
	if err != nil {
		t.Fatalf("StartTurn(%+v): %v", spec, err)
	}
	out := <-done
	if out.State != TurnCompleted {
		t.Fatalf("expected completed, got %s (%s)", out.State, out.ErrorMessage)
	}
}

func TestCodexAdapterPerTurnConfigOverridesDoNotLeakAcrossTurns(t *testing.T) {
	t.Run("same_process_native_defaults_restored", func(t *testing.T) {
		peer := newCodexDefaultsPeer("thr_codex_cfg", "high", "nt", false)
		adapter := peer.makeAdapter()
		h, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
			WorkerID: "wkr_cdx_nat", Executable: "codex.exe", WorkspaceRoot: t.TempDir(), AccessMode: harnesses.AccessReadOnly,
		})
		if err != nil {
			t.Fatalf("OpenThread: %v", err)
		}
		defer func() { _ = adapter.CloseThread(h) }()

		if h.NativeDefaultModel != "gpt-5.4" || h.NativeDefaultReasoningEffort != "high" {
			t.Fatalf("expected handle native defaults gpt-5.4/high, got %q/%q", h.NativeDefaultModel, h.NativeDefaultReasoningEffort)
		}

		// Turn 1: omitted -> native gpt-5.4/high, zero redundant override fields sent.
		runDirectCodexTurn(t, adapter, h, TurnStartSpec{Prompt: "turn 1"})
		// Turn 2: override both -> gpt-5.4-mini/low.
		runDirectCodexTurn(t, adapter, h, TurnStartSpec{Prompt: "turn 2", Model: "gpt-5.4-mini", ReasoningEffort: "low"})
		// Turn 3: omitted -> MUST explicitly restore gpt-5.4/high.
		runDirectCodexTurn(t, adapter, h, TurnStartSpec{Prompt: "turn 3"})
		// Turn 4: omitted again -> already at gpt-5.4/high, omit fields.
		runDirectCodexTurn(t, adapter, h, TurnStartSpec{Prompt: "turn 4"})
		// Turn 5: effort-only override -> medium.
		runDirectCodexTurn(t, adapter, h, TurnStartSpec{Prompt: "turn 5", ReasoningEffort: "medium"})
		// Turn 6: omitted -> explicitly restores effort only to high.
		runDirectCodexTurn(t, adapter, h, TurnStartSpec{Prompt: "turn 6"})

		got, _, _, _, _ := peer.snapshot()
		want := []observedTurnConfig{
			{model: "gpt-5.4", effort: "high", sentModel: "", sentEffort: ""},
			{model: "gpt-5.4-mini", effort: "low", sentModel: "gpt-5.4-mini", sentEffort: "low"},
			{model: "gpt-5.4", effort: "high", sentModel: "gpt-5.4", sentEffort: "high"},
			{model: "gpt-5.4", effort: "high", sentModel: "", sentEffort: ""},
			{model: "gpt-5.4", effort: "medium", sentModel: "", sentEffort: "medium"},
			{model: "gpt-5.4", effort: "high", sentModel: "", sentEffort: "high"},
		}
		if !slices.Equal(got, want) {
			t.Fatalf("Codex same-process turn configs mismatch:\ngot:  %+v\nwant: %+v", got, want)
		}
	})

	t.Run("worker_explicit_defaults_restored_over_native", func(t *testing.T) {
		peer := newCodexDefaultsPeer("thr_codex_cfg", "high", "nt", false)
		adapter := peer.makeAdapter()
		h, err := adapter.OpenThread(context.Background(), ThreadOpenSpec{
			WorkerID: "wkr_cdx_def", Executable: "codex.exe", WorkspaceRoot: t.TempDir(), AccessMode: harnesses.AccessReadOnly,
			Model: "gpt-5.4-mini", ReasoningEffort: "medium",
		})
		if err != nil {
			t.Fatalf("OpenThread: %v", err)
		}
		defer func() { _ = adapter.CloseThread(h) }()

		runDirectCodexTurn(t, adapter, h, TurnStartSpec{Prompt: "turn 1"})
		runDirectCodexTurn(t, adapter, h, TurnStartSpec{Prompt: "turn 2", Model: "gpt-5.4", ReasoningEffort: "low"})
		runDirectCodexTurn(t, adapter, h, TurnStartSpec{Prompt: "turn 3"})

		got, _, _, _, _ := peer.snapshot()
		want := []observedTurnConfig{
			{model: "gpt-5.4-mini", effort: "medium", sentModel: "", sentEffort: "medium"},
			{model: "gpt-5.4", effort: "low", sentModel: "gpt-5.4", sentEffort: "low"},
			{model: "gpt-5.4-mini", effort: "medium", sentModel: "gpt-5.4-mini", sentEffort: "medium"},
		}
		if !slices.Equal(got, want) {
			t.Fatalf("Codex worker-default turn configs mismatch:\ngot:  %+v\nwant: %+v", got, want)
		}
	})

	t.Run("cross_process_idle_recycle_and_restart_restores_native_defaults", func(t *testing.T) {
		peer := newCodexDefaultsPeer("thr_codex_cfg", "high", "nt", false)
		home, hs, wsDir := setupHarnessForDefaultsTest(t, harnesses.HarnessCodex)
		svc, err := NewService(home, hs, peer.makeAdapter())
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		var clockMu sync.Mutex
		svc.now = func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}

		w, err := svc.Create(context.Background(), CreateInput{
			OperationID:   "op_cdx_create",
			HarnessID:     harnesses.HarnessCodex,
			WorkspaceRoot: wsDir,
			Alias:         "cdx-defaults",
		})
		if err != nil {
			t.Fatal(err)
		}

		// Turn 1: native gpt-5.4/high persisted onto Worker.
		sendAndWaitDefaultsTurn(t, svc, w, "op_cdx_1", "turn 1", "", "")
		gotW, _, err := svc.Get(w.ID, w.WorkspaceID)
		if err != nil {
			t.Fatal(err)
		}
		if gotW.NativeDefaultModel != "gpt-5.4" || gotW.NativeDefaultReasoningEffort != "high" {
			t.Fatalf("expected Codex native defaults persisted on worker, got %+v", gotW)
		}

		// Turn 2: temporary override -> gpt-5.4-mini/low.
		sendAndWaitDefaultsTurn(t, svc, w, "op_cdx_2", "turn 2", "gpt-5.4-mini", "low")

		// Idle recycle resident Codex process.
		clockMu.Lock()
		now = now.Add(11 * time.Minute)
		clockMu.Unlock()
		svc.reapIdleResidents()

		// Turn 3: omitted after thread/resume -> restores gpt-5.4/high!
		sendAndWaitDefaultsTurn(t, svc, w, "op_cdx_3", "turn 3", "", "")

		// Turn 4: override again -> full service restart -> Turn 5 omitted restores gpt-5.4/high!
		sendAndWaitDefaultsTurn(t, svc, w, "op_cdx_4", "turn 4", "gpt-5.4-mini", "low")
		if err := svc.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
		svc2, err := NewService(home, hs, peer.makeAdapter())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = svc2.Close(context.Background()) }()
		sendAndWaitDefaultsTurn(t, svc2, w, "op_cdx_5", "turn 5", "", "")

		got, _, gotSpawns, gotResumes, _ := peer.snapshot()
		if gotSpawns != 3 || gotResumes != 2 {
			t.Fatalf("expected 3 spawns and 2 thread/resume calls, got spawns=%d resumes=%d", gotSpawns, gotResumes)
		}
		want := []observedTurnConfig{
			{model: "gpt-5.4", effort: "high", sentModel: "", sentEffort: ""},
			{model: "gpt-5.4-mini", effort: "low", sentModel: "gpt-5.4-mini", sentEffort: "low"},
			{model: "gpt-5.4", effort: "high", sentModel: "gpt-5.4", sentEffort: "high"},
			{model: "gpt-5.4-mini", effort: "low", sentModel: "gpt-5.4-mini", sentEffort: "low"},
			{model: "gpt-5.4", effort: "high", sentModel: "gpt-5.4", sentEffort: "high"},
		}
		if !slices.Equal(got, want) {
			t.Fatalf("Codex cross-process turn configs mismatch:\ngot:  %+v\nwant: %+v", got, want)
		}
	})
}

func TestCodexImplicitReasoningEffortResetAndPersistence(t *testing.T) {
	peer := newCodexDefaultsPeer("thr_implicit", "", "nt_imp", true)
	home, hs, wsDir := setupHarnessForDefaultsTest(t, harnesses.HarnessCodex)
	svc, err := NewService(home, hs, peer.makeAdapter())
	if err != nil {
		t.Fatal(err)
	}
	w, err := svc.Create(context.Background(), CreateInput{
		OperationID:   "op_imp_create",
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: wsDir,
		Alias:         "codex-implicit",
		RoleHint:      "Act as a strict reviewer.",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Turn 1: implicit auto effort ("") captured and persisted with NativeDefaultsCaptured=true.
	sendAndWaitDefaultsTurn(t, svc, w, "op_imp_1", "t1", "", "")
	gotW, _, err := svc.Get(w.ID, w.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if !gotW.NativeDefaultsCaptured || gotW.NativeDefaultModel != "gpt-5.4" || gotW.NativeDefaultReasoningEffort != "" {
		t.Fatalf("expected captured implicit defaults (true, gpt-5.4, \"\"), got %+v", gotW)
	}

	// Turn 2: override effort="low".
	sendAndWaitDefaultsTurn(t, svc, w, "op_imp_2", "t2", "", "low")
	// Turn 3: omit -> MUST reset effort back to "" via collaborationMode and sync local cache.
	sendAndWaitDefaultsTurn(t, svc, w, "op_imp_3", "t3", "", "")
	// Turn 4: override model="gpt-5.4-mini" AND effort="low" -> proves local cache was synced on Turn 3!
	sendAndWaitDefaultsTurn(t, svc, w, "op_imp_4", "t4", "gpt-5.4-mini", "low")

	// Restart service; peer returns resumed mode="plan" + custom developer_instructions + effort="low".
	if err := svc.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	customInstr := "custom mode instructions"
	peer.mu.Lock()
	peer.resumeMode = "plan"
	peer.resumeDevInstr = &customInstr
	peer.mu.Unlock()

	svc2, err := NewService(home, hs, peer.makeAdapter())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc2.Close(context.Background()) }()

	// Turn 5: omit after restart -> MUST reset to gpt-5.4/"" preserving plan mode + custom instructions,
	// and MUST NOT overwrite stored NativeDefaultReasoningEffort with "low".
	sendAndWaitDefaultsTurn(t, svc2, w, "op_imp_5", "t5", "", "")

	gotW2, _, err := svc2.Get(w.ID, w.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if !gotW2.NativeDefaultsCaptured || gotW2.NativeDefaultModel != "gpt-5.4" || gotW2.NativeDefaultReasoningEffort != "" {
		t.Fatalf("restart must not backfill low into stored implicit defaults, got %+v", gotW2)
	}

	gotObs, gotCollab, _, _, expOK := peer.snapshot()
	if !expOK {
		t.Fatal("expected initialize to request capabilities.experimentalApi=true")
	}
	wantObs := []observedTurnConfig{
		{model: "gpt-5.4", effort: "", sentModel: "", sentEffort: ""},
		{model: "gpt-5.4", effort: "low", sentModel: "", sentEffort: "low"},
		{model: "gpt-5.4", effort: "", sentModel: "", sentEffort: ""},
		{model: "gpt-5.4-mini", effort: "low", sentModel: "gpt-5.4-mini", sentEffort: "low"},
		{model: "gpt-5.4", effort: "", sentModel: "", sentEffort: ""},
	}
	if !slices.Equal(gotObs, wantObs) {
		t.Fatalf("Codex implicit effort turns mismatch:\ngot:  %+v\nwant: %+v", gotObs, wantObs)
	}
	if !gotCollab[2].usedCollab || gotCollab[2].mode != "default" || gotCollab[2].model != "gpt-5.4" || !gotCollab[2].effortNil || gotCollab[2].devInstr != nil {
		t.Fatalf("unexpected Turn 3 collaborationMode reset: %+v", gotCollab[2])
	}
	if !gotCollab[4].usedCollab || gotCollab[4].mode != "plan" || gotCollab[4].model != "gpt-5.4" || !gotCollab[4].effortNil || gotCollab[4].devInstr == nil || *gotCollab[4].devInstr != customInstr {
		t.Fatalf("unexpected Turn 5 collaborationMode reset (must preserve mode & instructions): %+v", gotCollab[4])
	}
}
