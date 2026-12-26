package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestAgyExactBaseModelTakesPrecedenceOverVariantSuffix(t *testing.T) {
	const want = "gemini-pro-orchestrator-neon"
	s := &acpSession{
		closed:       true,
		currentModel: want,
		modelOptions: map[string]string{want: want, "gemini-pro-orchestrator": "gemini-pro-orchestrator"},
		dialectState: &antigravitySessionState{models: map[string]string{want: want}},
	}
	if err := s.applyAgyOverrides(context.Background(), want, ""); err != nil {
		t.Fatal("a standalone model was misinterpreted as a reasoning variant", err)
	}
}

func TestAgyModeResolutionMatchesClaudeCode(t *testing.T) {
	fullModes := map[string]bool{"default": true, "accept-edits": true, "auto": true, "plan": true}
	noAutoModes := map[string]bool{"default": true, "accept-edits": true, "plan": true}
	for _, tc := range []struct {
		access, approval string
		modes            map[string]bool
		wantACP, wantEff string
	}{
		{harnesses.AccessReadOnly, ApprovalModeDenyEscalation, fullModes, "default", ApprovalModeDenyEscalation},
		{harnesses.AccessWorkspaceWrite, "", fullModes, "auto", ApprovalModeAuto},
		{harnesses.AccessWorkspaceWrite, ApprovalModeAuto, fullModes, "auto", ApprovalModeAuto},
		{harnesses.AccessWorkspaceWrite, ApprovalModeAuto, noAutoModes, "accept-edits", ApprovalModeAskHuman},
		{harnesses.AccessWorkspaceWrite, ApprovalModeAskHuman, fullModes, "accept-edits", ApprovalModeAskHuman},
		{harnesses.AccessWorkspaceWrite, ApprovalModeStrictDeny, fullModes, "default", ApprovalModeStrictDeny},
	} {
		gotACP, gotEff := resolveAgyTargetMode(tc.access, tc.approval, tc.modes)
		if gotACP != tc.wantACP || gotEff != tc.wantEff {
			t.Errorf("%s/%s: got (%q,%q), want (%q,%q)", tc.access, tc.approval, gotACP, gotEff, tc.wantACP, tc.wantEff)
		}
	}
}

func TestAgyStaleDefaultModelAllowsTurnOverrideAndRestoresModelDefaultEffort(t *testing.T) {
	// P2-6 & P2-7:
	// - Native default model ("orchestrator") has NO thought_level.
	// - Worker default model is stale ("removed-model"), yet Turn 1 overrides with "gemini-4-neon" (which defaults to high).
	// - Turn 2 overrides effort to "low".
	// - Turn 3 omits effort on "gemini-4-neon" -> must restore "high" (not stick on "low").
	a := NewAntigravityAdapter()
	ws := t.TempDir()
	var (
		mu             sync.Mutex
		observedEffort []string
	)
	a.spawn = func(_ string, _ []string, _ string, _ []string) (workerProcess, error) {
		p := newPipeFakeProc()
		go func() {
			defer p.finish()
			enc := json.NewEncoder(p.outW)
			sc := bufio.NewScanner(p.inR)
			model := "orchestrator"
			effort := ""
			opts := func() any {
				res := []map[string]any{
					{"id": "mode", "currentValue": "auto", "options": []map[string]string{{"value": "default"}, {"value": "auto"}}},
					{"id": "model", "currentValue": model, "options": []map[string]string{{"value": "orchestrator"}, {"value": "gemini-4-neon"}}},
				}
				if model == "gemini-4-neon" {
					res = append(res, map[string]any{
						"id": "thought_level", "currentValue": effort,
						"options": []map[string]string{{"value": "low"}, {"value": "high"}},
					})
				}
				return res
			}
			for sc.Scan() {
				var msg struct {
					ID     int             `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					return
				}
				switch msg.Method {
				case "initialize":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
				case "session/new":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"sessionId": "sid-m", "configOptions": opts()}})
				case "session/set_config_option":
					var cp struct {
						ConfigID string `json:"configId"`
						Value    string `json:"value"`
					}
					_ = json.Unmarshal(msg.Params, &cp)
					if cp.ConfigID == "model" {
						model = cp.Value
						if model == "gemini-4-neon" && effort == "" {
							effort = "high"
						}
					} else if cp.ConfigID == "thought_level" {
						effort = cp.Value
					}
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{"configOptions": opts()}})
				case "session/prompt":
					mu.Lock()
					observedEffort = append(observedEffort, effort)
					mu.Unlock()
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]string{"stopReason": "end_turn"}})
				case "session/close":
					_ = enc.Encode(map[string]any{"id": msg.ID, "result": map[string]any{}})
				}
			}
		}()
		return p, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// Worker has stale default model "removed-model" — OpenThread MUST succeed so per-turn overrides work!
	h, err := a.OpenThread(ctx, ThreadOpenSpec{
		WorkerID:      "w-stale",
		Executable:    "agy",
		WorkspaceRoot: ws,
		AccessMode:    harnesses.AccessWorkspaceWrite,
		Model:         "removed-model",
	})
	if err != nil {
		t.Fatalf("OpenThread should not fail on stale worker default model: %v", err)
	}
	defer a.CloseThread(h)

	runTurn := func(model, effort string) {
		_, done, err := a.StartTurn(ctx, h, TurnStartSpec{Prompt: "hi", Model: model, ReasoningEffort: effort}, nil)
		if err != nil {
			t.Fatalf("StartTurn(%q,%q): %v", model, effort, err)
		}
		if out := <-done; out.State != TurnCompleted {
			t.Fatalf("StartTurn(%q,%q) state=%s err=%s", model, effort, out.State, out.ErrorMessage)
		}
	}
	runTurn("gemini-4-neon", "")
	runTurn("gemini-4-neon", "low")
	runTurn("gemini-4-neon", "")

	mu.Lock()
	got := append([]string(nil), observedEffort...)
	mu.Unlock()
	if !slices.Equal(got, []string{"high", "low", "high"}) {
		t.Fatalf("expected effort sequence [high low high], got %v", got)
	}
}
