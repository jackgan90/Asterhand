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

type deepSeekDefaultsPeer struct {
	mu              sync.Mutex
	defaultModel    string
	persistedModel  string
	persistedEffort string
	spawns          int
	resumes         int
	observed        []observedTurnConfig
}

func newDeepSeekDefaultsPeer(defaultModel string) *deepSeekDefaultsPeer {
	return &deepSeekDefaultsPeer{
		defaultModel:    defaultModel,
		persistedModel:  defaultModel,
		persistedEffort: "high",
	}
}

func (d *deepSeekDefaultsPeer) makeAdapter() *DeepSeekAdapter {
	return &DeepSeekAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			d.mu.Lock()
			d.spawns++
			d.mu.Unlock()
			p := newPipeFakeProc()
			go func() {
				defer p.finish()
				sc := bufio.NewScanner(p.inR)
				for sc.Scan() {
					d.handleLine(p, sc.Bytes())
				}
			}()
			return p, nil
		},
	}
}

func (d *deepSeekDefaultsPeer) handleLine(p *pipeFakeProc, line []byte) {
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params map[string]any  `json:"params"`
	}
	if json.Unmarshal(line, &msg) != nil {
		return
	}
	switch msg.Method {
	case "initialize":
		writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
	case "session/new":
		d.mu.Lock()
		d.persistedModel = d.defaultModel
		d.persistedEffort = "high"
		opts := sampleACPConfigOptions()
		opts[0]["currentValue"] = d.persistedModel
		opts[1]["currentValue"] = d.persistedEffort
		d.mu.Unlock()
		writeJSONLine(p.outW, map[string]any{
			"jsonrpc": "2.0", "id": msg.ID,
			"result": map[string]any{"sessionId": "dsh-persist-1", "configOptions": opts},
		})
	case "session/resume":
		d.mu.Lock()
		d.resumes++
		opts := sampleACPConfigOptions()
		opts[0]["currentValue"] = d.persistedModel
		opts[1]["currentValue"] = d.persistedEffort
		d.mu.Unlock()
		writeJSONLine(p.outW, map[string]any{
			"jsonrpc": "2.0", "id": msg.ID,
			"result": map[string]any{"sessionId": "dsh-persist-1", "configOptions": opts},
		})
	case "session/set_config_option":
		cfgID, _ := msg.Params["configId"].(string)
		val, _ := msg.Params["value"].(string)
		d.mu.Lock()
		if cfgID == "model" {
			d.persistedModel = val
		} else if cfgID == "reasoning_effort" {
			d.persistedEffort = val
		}
		d.mu.Unlock()
		writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
	case "session/prompt":
		d.mu.Lock()
		d.observed = append(d.observed, observedTurnConfig{model: d.persistedModel, effort: d.persistedEffort})
		d.mu.Unlock()
		writeJSONLine(p.outW, map[string]any{
			"jsonrpc": "2.0", "method": "session/update",
			"params": map[string]any{"update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "ok"}}},
		})
		writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
	case "session/close":
		writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
	}
}

func TestDeepSeekCrossProcessIdleRecycleRestoresNativeDefaults(t *testing.T) {
	const (
		flashTuple = `["deepseek-official","deepseek-v4-flash"]`
		proTuple   = `["deepseek-official","deepseek-v4-pro"]`
	)

	// Persistent ACP server session state simulating real dsh 0.2.2-rc.5:
	// session/resume restores the last selected config rather than the original default.
	peer := newDeepSeekDefaultsPeer(flashTuple)

	home, hs, wsDir := setupHarnessForDefaultsTest(t, harnesses.HarnessDeepSeek)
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
		OperationID:   "op_dsh_create",
		HarnessID:     harnesses.HarnessDeepSeek,
		WorkspaceRoot: wsDir,
		Alias:         "dsh-defaults",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Turn 1: omit both -> native Flash/high; initial native defaults persisted onto Worker.
	sendAndWaitDefaultsTurn(t, svc, w, "op_dsh_1", "turn 1", "", "")
	gotW, _, err := svc.Get(w.ID, w.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if gotW.NativeSessionID != "dsh-persist-1" || gotW.NativeDefaultModel != flashTuple || gotW.NativeDefaultReasoningEffort != "high" {
		t.Fatalf("expected initial native defaults persisted on worker, got %+v", gotW)
	}

	// Turn 2: temporary override -> Pro/low (now persisted in fake ACP session).
	sendAndWaitDefaultsTurn(t, svc, w, "op_dsh_2", "turn 2", "deepseek-v4-pro", "low")

	// Simulate 10-minute idle recycle closing the resident DeepSeek process.
	clockMu.Lock()
	now = now.Add(11 * time.Minute)
	clockMu.Unlock()
	svc.reapIdleResidents()

	// Turn 3: omit both -> respawns via session/resume (which restores Pro/low),
	// MUST switch back to persisted original native defaults Flash/high!
	sendAndWaitDefaultsTurn(t, svc, w, "op_dsh_3", "turn 3", "", "")

	// Turn 4: override to Pro/low again, then simulate full node restart (Close + reopen SQLite).
	sendAndWaitDefaultsTurn(t, svc, w, "op_dsh_4", "turn 4", "deepseek-v4-pro", "low")
	if err := svc.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	svc2, err := NewService(home, hs, peer.makeAdapter())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc2.Close(context.Background()) }()

	// Turn 5: omit both after full service restart -> MUST still restore Flash/high!
	sendAndWaitDefaultsTurn(t, svc2, w, "op_dsh_5", "turn 5", "", "")

	peer.mu.Lock()
	gotObs := append([]observedTurnConfig(nil), peer.observed...)
	gotSpawns := peer.spawns
	gotResumes := peer.resumes
	peer.mu.Unlock()

	if gotSpawns != 3 || gotResumes != 2 {
		t.Fatalf("expected 3 spawns and 2 session/resume calls across idle recycle + restart, got spawns=%d resumes=%d", gotSpawns, gotResumes)
	}
	want := []observedTurnConfig{
		{model: flashTuple, effort: "high"},
		{model: proTuple, effort: "low"},
		{model: flashTuple, effort: "high"},
		{model: proTuple, effort: "low"},
		{model: flashTuple, effort: "high"},
	}
	if !slices.Equal(gotObs, want) {
		t.Fatalf("DeepSeek cross-process turn configs mismatch:\ngot:  %+v\nwant: %+v", gotObs, want)
	}
}

func TestLegacyUncapturedWorkerResumeDoesNotPoisonStoredDefaults(t *testing.T) {
	const proTuple = `["deepseek-official","deepseek-v4-pro"]`

	adapter := &DeepSeekAdapter{
		spawn: func(exe string, args []string, workdir string, env []string) (workerProcess, error) {
			p := newPipeFakeProc()
			go func() {
				defer p.finish()
				sc := bufio.NewScanner(p.inR)
				for sc.Scan() {
					var msg struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
					}
					if json.Unmarshal(sc.Bytes(), &msg) != nil {
						continue
					}
					switch msg.Method {
					case "initialize":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
					case "session/resume":
						opts := sampleACPConfigOptions()
						opts[0]["currentValue"] = proTuple
						opts[1]["currentValue"] = "low"
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "id": msg.ID,
							"result": map[string]any{"sessionId": "dsh-legacy-sess", "configOptions": opts},
						})
					case "session/prompt":
						writeJSONLine(p.outW, map[string]any{
							"jsonrpc": "2.0", "method": "session/update",
							"params": map[string]any{"update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "ok"}}},
						})
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
					case "session/close":
						writeJSONLine(p.outW, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
					}
				}
			}()
			return p, nil
		},
	}

	home, hs, wsDir := setupHarnessForDefaultsTest(t, harnesses.HarnessDeepSeek)
	svc, err := NewService(home, hs, adapter)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close(context.Background()) }()

	w, err := svc.Create(context.Background(), CreateInput{
		OperationID:   "op_leg_create",
		HarnessID:     harnesses.HarnessDeepSeek,
		WorkspaceRoot: wsDir,
		Alias:         "legacy-dsh",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate pre-upgrade Worker record: has NativeSessionID, no NativeDefaultsCaptured.
	w.NativeSessionID = "dsh-legacy-sess"
	if err := svc.store.SaveWorker(w); err != nil {
		t.Fatal(err)
	}

	turn, err := svc.Send(context.Background(), SendInput{
		OperationID: "op_leg_1",
		WorkerID:    w.ID,
		Prompt:      "continue legacy",
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _, _, err := svc.Wait(context.Background(), turn.ID, w.WorkspaceID, 5*time.Second)
	if err != nil || got.State != TurnCompleted {
		t.Fatalf("legacy resume wait failed: state=%s err=%v msg=%s", got.State, err, got.ErrorMessage)
	}

	afterW, _, err := svc.Get(w.ID, w.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if afterW.NativeDefaultsCaptured || afterW.NativeDefaultModel != "" || afterW.NativeDefaultReasoningEffort != "" {
		t.Fatalf("resuming uncaptured legacy worker must not persist resumed override as native defaults, got %+v", afterW)
	}
}
