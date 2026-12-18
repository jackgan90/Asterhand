package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/workers"
)

func TestM1EndToEndWorkerFlowHotSwitchMidFlightReceiptRevocationAndStopChain(t *testing.T) {
	gate := make(chan struct{})
	started := make(chan struct{}, 2)
	adapter := &stubWorkerAdapter{
		startFn: func(ctx context.Context, handle workers.ThreadHandle, spec workers.TurnStartSpec, onEvent func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
			if strings.Contains(spec.Prompt, "hold") {
				started <- struct{}{}
				ch := make(chan workers.TurnOutcome, 1)
				go func() {
					<-gate
					ch <- workers.TurnOutcome{
						State:        workers.TurnCompleted,
						NativeTurnID: "nt_hold",
						Items:        []workers.NativeItem{{ItemID: "f", Type: "agentMessage", Phase: "final_answer", Text: "Hold complete"}},
					}
				}()
				return "nt_hold", ch, nil
			}
			ch := make(chan workers.TurnOutcome, 1)
			ch <- workers.TurnOutcome{
				State:        workers.TurnCompleted,
				NativeTurnID: "nt_fast",
				Items:        []workers.NativeItem{{ItemID: "f", Type: "agentMessage", Phase: "final_answer", Text: "Finding: nil check missing"}},
			}
			return "nt_fast", ch, nil
		},
	}
	n, ws, tok := setupM1WorkerNode(t, adapter)
	a := n.app

	// 1. Verify restricted Principal recognized on capabilities.
	capResp := testAutomationCall(a, tok, "capabilities", "", automation.Empty{})
	if capResp.Error != nil {
		t.Fatalf("capabilities failed: %+v", capResp.Error)
	}
	capMap := capResp.Data.(map[string]any)
	if capMap["caller_id"] != harnesses.HarnessAntigravity {
		t.Fatalf("expected caller_id=antigravity, got %+v", capMap["caller_id"])
	}

	// 2. Create worker + send turn + wait + result + logs.
	createID := operations.NewID(time.Now())
	createResp := testAutomationCall(a, tok, "workers_create", createID, workerCreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		Alias:         "codex-reviewer",
		AccessMode:    harnesses.AccessReadOnly,
	})
	if createResp.Error != nil {
		t.Fatalf("workers_create failed: %+v", createResp.Error)
	}
	w := createResp.Data.(workers.Worker)

	sendID := operations.NewID(time.Now())
	sendResp := testAutomationCall(a, tok, "workers_send", sendID, workerSendInput{
		WorkerID:    w.ID,
		WorkspaceID: ws.ID,
		Prompt:      "review plan",
	})
	if sendResp.Error != nil {
		t.Fatalf("workers_send failed: %+v", sendResp.Error)
	}
	turn := sendResp.Data.(workers.Turn)

	waitResp := testAutomationCall(a, tok, "workers_wait", "", workerWaitInput{TurnID: turn.ID, WorkspaceID: ws.ID, WaitSeconds: automation.Int(5)})
	if waitResp.Error != nil {
		t.Fatalf("workers_wait failed: %+v", waitResp.Error)
	}
	wv := waitResp.Data.(workerWaitView)
	if wv.State != workers.TurnCompleted || !strings.Contains(wv.Answer, "Finding: nil check missing") {
		t.Fatalf("unexpected wait view: %+v", wv)
	}

	// 3. Also create a general receipt (e.g. commands_create) to test general vs collab receipt filtering.
	genID := operations.NewID(time.Now())
	genResp := testAutomationCall(a, tok, "commands_create", genID, automation.CommandInput{
		Name:  "demo_cmd",
		Graph: apiTestGraph(filepath.Join(t.TempDir(), "s.ps1")),
	})
	if genResp.Error != nil {
		t.Fatalf("commands_create failed: %+v", genResp.Error)
	}

	// 4. Hot-switch Antigravity from general+collab -> general-only:
	//    - commands_list still works
	//    - workers_send rejected with toolset_disabled
	//    - operations_get rejects old collab receipt (sendID), still allows general receipt (genID)!
	fl := false
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		CollabCallerEnabled: &fl,
	}); err != nil {
		t.Fatal(err)
	}
	if r := testAutomationCall(a, tok, "commands_list", "", automation.CommandList{}); r.Error != nil {
		t.Fatalf("general op should still succeed: %+v", r.Error)
	}
	if r := testAutomationCall(a, tok, "workers_send", operations.NewID(time.Now()), workerSendInput{WorkerID: w.ID, Prompt: "blocked"}); r.Error == nil || r.Error.Code != "toolset_disabled" {
		t.Fatalf("expected toolset_disabled on workers_send, got %+v", r.Error)
	}
	if r := testAutomationCall(a, tok, "operations_get", "", map[string]string{"operation_id": sendID}); r.Error == nil || r.Error.Code != "toolset_disabled" {
		t.Fatalf("expected toolset_disabled reading old collab receipt, got %+v", r.Error)
	}
	if r := testAutomationCall(a, tok, "operations_get", "", map[string]string{"operation_id": genID}); r.Error != nil {
		t.Fatalf("general receipt should still be readable: %+v", r.Error)
	}

	// 5. Mid-flight revocation during operations_get: re-enable collab, then wrap Authorize so
	//    the second Authorize() call (right before returning!) sees collab turned off -> rejected!
	tr := true
	_, _ = a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		CollabCallerEnabled: &tr,
	})
	origAuth := a.Automation.Registry.Authorize
	calls := 0
	a.Automation.Registry.Authorize = func(tkn string) (automation.Principal, error) {
		p, err := origAuth(tkn)
		if err != nil {
			return p, err
		}
		calls++
		// On the 3rd authorize inside operations_get (the pre-return check), simulate collab turned off mid-flight!
		if calls >= 3 && p.Toolsets != nil {
			clone := map[string]bool{}
			for k, v := range p.Toolsets {
				if k != automation.ToolsetCollab {
					clone[k] = v
				}
			}
			p.Toolsets = clone
		}
		return p, nil
	}
	midResp := testAutomationCall(a, tok, "operations_get", "", map[string]string{"operation_id": sendID})
	a.Automation.Registry.Authorize = origAuth
	if midResp.Error == nil || midResp.Error.Code != "toolset_disabled" {
		t.Fatalf("expected mid-flight revocation to reject collab receipt before returning, got %+v", midResp)
	}

	// 6. Crash window recovery: worker turn persisted with NativeID, public receipt still prepared -> operations_get repairs receipt!
	crashOpID := operations.NewID(time.Now())
	pCur, _, _ := a.Harnesses.AuthenticateCaller(tok)
	ident := operations.Identity{Actor: pCur.ID, Node: a.Config.Get().NodeID, ID: crashOpID, Name: "workers_send", Target: w.ID, Digest: "d"}
	crashTurn, err := a.Workers.Send(context.Background(), workers.SendInput{
		OperationID:  crashOpID,
		OperationKey: ident.NativeID(),
		ActorID:      pCur.ID,
		CallerID:     pCur.CallerID,
		WorkerID:     w.ID,
		Prompt:       "hold for stop test",
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if _, _, err := a.Store.Begin(ident, time.Now()); err != nil {
		t.Fatal(err)
	}
	recResp := testAutomationCall(a, tok, "operations_get", "", map[string]string{"operation_id": crashOpID})
	if recResp.Error != nil {
		t.Fatalf("expected receipt repaired from workers domain, got %+v", recResp.Error)
	}
	repaired := recResp.Data.(operations.Receipt)
	if repaired.State != "completed" || !strings.Contains(string(repaired.Result), crashTurn.ID) {
		t.Fatalf("expected repaired receipt containing %s, got %+v (%s)", crashTurn.ID, repaired, string(repaired.Result))
	}

	// 7. Stop chain: while active worker turn exists, RequestStop(false) MUST return false!
	if a.RequestStop(false) {
		t.Fatal("expected RequestStop(false) to report busy while active worker turn is running")
	}

	// Finish held turn, revoke entire caller credential -> old token immediately fails!
	close(gate)
	_, _, _, _ = a.Workers.Wait(context.Background(), crashTurn.ID, ws.ID, 5*time.Second)

	if _, err := a.Harnesses.RevokeCallerCredential(harnesses.HarnessAntigravity); err != nil {
		t.Fatal(err)
	}
	if r := testAutomationCall(a, tok, "capabilities", "", automation.Empty{}); r.Error == nil || r.Error.Code != "forbidden" {
		t.Fatalf("expected revoked credential forbidden, got %+v", r.Error)
	}
}

func TestM1BatchRevocationAndRestrictedStartBlock(t *testing.T) {
	n, ws, tok := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app

	// 1. read_many with a general read + collab read:
	//    both succeed when general+collab enabled; disabling collab rejects collab item with toolset_disabled!
	rmBoth := testAutomationCall(a, tok, "read_many", "", automation.MultiRead{
		Items: []automation.BatchItem{
			{Operation: "commands_list", Arguments: json.RawMessage(`{}`)},
			{Operation: "workers_list", Arguments: json.RawMessage(`{"workspace_id":"` + ws.ID + `"}`)},
		},
	})
	if rmBoth.Error != nil {
		t.Fatalf("read_many failed: %+v", rmBoth.Error)
	}
	fl := false
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		CollabCallerEnabled: &fl,
	}); err != nil {
		t.Fatal(err)
	}
	rmGenOnly := testAutomationCall(a, tok, "read_many", "", automation.MultiRead{
		Items: []automation.BatchItem{
			{Operation: "commands_list", Arguments: json.RawMessage(`{}`)},
			{Operation: "workers_list", Arguments: json.RawMessage(`{"workspace_id":"` + ws.ID + `"}`)},
		},
	})
	if rmGenOnly.Error != nil {
		t.Fatalf("read_many top-level error: %+v", rmGenOnly.Error)
	}
	rmItems := rmGenOnly.Data.(map[string]any)["items"].([]any)
	item0 := rmItems[0].(map[string]any)["response"].(automation.Response)
	item1 := rmItems[1].(map[string]any)["response"].(automation.Response)
	if item0.Error != nil || item1.Error == nil || item1.Error.Code != "toolset_disabled" {
		t.Fatalf("expected item0 ok and item1 toolset_disabled, got item0=%+v item1=%+v", item0.Error, item1.Error)
	}

	// 2. batches_submit (general write) + batches_get:
	//    when general_tools_enabled is turned off while collab_caller_enabled is turned on,
	//    batches_get masks the general item as state="forbidden" (and mid-flight revocation also masks it).
	tr := true
	_, _ = a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		GeneralToolsEnabled: &tr,
		CollabCallerEnabled: &tr,
	})
	cmdArgs, _ := json.Marshal(automation.CommandInput{
		Name:  "batch_demo_cmd",
		Graph: apiTestGraph(filepath.Join(t.TempDir(), "b.ps1")),
	})
	batchID := operations.NewID(time.Now())
	subResp := testAutomationCall(a, tok, "batches_submit", batchID, automation.BatchSubmit{
		Items: []automation.BatchItem{
			{Operation: "commands_create", Arguments: cmdArgs},
		},
	})
	if subResp.Error != nil {
		t.Fatalf("batches_submit failed: %+v", subResp.Error)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		getResp := testAutomationCall(a, tok, "batches_get", "", automation.BatchGet{ID: batchID})
		if getResp.Error != nil {
			t.Fatalf("batches_get failed: %+v", getResp.Error)
		}
		if getResp.Data.(map[string]any)["complete"] == true {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Turn off general_tools_enabled while keeping collab_caller_enabled=true -> batches_get is paired with batches_submit in general toolset and immediately rejected!
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		GeneralToolsEnabled: &fl,
	}); err != nil {
		t.Fatal(err)
	}
	maskedResp := testAutomationCall(a, tok, "batches_get", "", automation.BatchGet{ID: batchID})
	if maskedResp.Error == nil || maskedResp.Error.Code != "toolset_disabled" {
		t.Fatalf("expected batches_get rejected with toolset_disabled when general is off, got %+v", maskedResp.Error)
	}

	// Mid-flight revocation during batches_get (right before returning).
	_, _ = a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		GeneralToolsEnabled: &tr,
	})
	origAuth := a.Automation.Registry.Authorize
	calls := 0
	a.Automation.Registry.Authorize = func(tkn string) (automation.Principal, error) {
		p, err := origAuth(tkn)
		if err != nil {
			return p, err
		}
		calls++
		if calls >= 3 && p.Toolsets != nil {
			clone := map[string]bool{}
			for k, v := range p.Toolsets {
				if k != automation.ToolsetGeneral {
					clone[k] = v
				}
			}
			p.Toolsets = clone
		}
		return p, nil
	}
	midBatch := testAutomationCall(a, tok, "batches_get", "", automation.BatchGet{ID: batchID})
	a.Automation.Registry.Authorize = origAuth
	if midBatch.Error == nil {
		midItems := midBatch.Data.(map[string]any)["items"].([]any)
		mid0 := midItems[0].(map[string]string)
		if mid0["state"] != "forbidden" {
			t.Fatalf("expected mid-flight revocation to mask or deny batch item before returning, got %+v", mid0)
		}
	} else if midBatch.Error.Code != "toolset_disabled" {
		t.Fatalf("mid-flight batches_get unexpected top error: %+v", midBatch.Error)
	}
}
