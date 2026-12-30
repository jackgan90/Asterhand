package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/workers"
)

func TestReadOnlyWorkerDenialGuidance(t *testing.T) {
	turn := workers.Turn{ID: "turn_denied", State: workers.TurnBlockedApproval, ErrorCode: "read_only_permission_denied"}
	for _, tc := range []struct {
		hints *workerHintFormatter
		logs  string
	}{
		{&automationWorkerHints, "workers_logs("},
		{&chatPlatformWorkerHints, "coding_worker_wait("},
	} {
		hint := workerWaitNextStepFormatted(turn, false, "", 0, false, tc.hints)
		for _, token := range []string{"read-only policy", "error_message", tc.logs, turn.ID, "No approval is pending"} {
			if !strings.Contains(hint, token) {
				t.Fatalf("missing %q in denial guidance: %s", token, hint)
			}
		}
	}
}

func TestM2HarnessesDiscoveryOpsAndWorkspaceWritePolicy(t *testing.T) {
	n, ws, tok := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app

	// 1. harnesses_list & harnesses_get succeed under collab toolset and never leak secrets.
	listResp := testAutomationCall(a, tok, "harnesses_list", "", harnessesListInput{})
	if listResp.Error != nil {
		t.Fatalf("harnesses_list failed: %+v", listResp.Error)
	}
	listData := listResp.Data.(harnessesListView)
	if len(listData.Items) != 4 {
		t.Fatalf("expected all 4 known harnesses, got %d", len(listData.Items))
	}
	rawJSON, _ := json.Marshal(listData)
	if strings.Contains(string(rawJSON), tok) || strings.Contains(string(rawJSON), "credential_hash") {
		t.Fatal("harnesses_list leaked credential secret or hash")
	}

	getResp := testAutomationCall(a, tok, "harnesses_get", "", harnessesGetInput{HarnessID: harnesses.HarnessCodex})
	if getResp.Error != nil {
		t.Fatalf("harnesses_get codex failed: %+v", getResp.Error)
	}
	codexView := getResp.Data.(harnesses.HarnessView)
	if codexView.ID != harnesses.HarnessCodex || !codexView.Capabilities.CallerManaged || !codexView.Capabilities.WorkerManaged {
		t.Fatalf("unexpected codex view: %+v", codexView)
	}
	if badResp := testAutomationCall(a, tok, "harnesses_get", "", harnessesGetInput{HarnessID: "unknown"}); badResp.Error == nil || badResp.Error.Code != "not_found" {
		t.Fatalf("expected not_found for unknown harness, got %+v", badResp.Error)
	}

	// 2. workspace_write via workers_create is blocked until allow_workspace_write=true on Codex.
	op1 := operations.NewIDFor("workers_create", time.Now())
	denied := testAutomationCall(a, tok, "workers_create", op1, workerCreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		Alias:         "codex-writer",
		AccessMode:    harnesses.AccessWorkspaceWrite,
	})
	if denied.Error == nil || denied.Error.Code != "forbidden" {
		t.Fatalf("expected workspace_write forbidden before opt-in, got %+v", denied.Error)
	}

	tr, fl := true, false
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessCodex,
		AllowWorkspaceWrite: &tr,
	}); err != nil {
		t.Fatal(err)
	}
	op2 := operations.NewIDFor("workers_create", time.Now())
	created := testAutomationCall(a, tok, "workers_create", op2, workerCreateInput{
		HarnessID:     harnesses.HarnessCodex,
		WorkspaceRoot: ws.RootPath,
		Alias:         "codex-writer",
		AccessMode:    harnesses.AccessWorkspaceWrite,
	})
	if created.Error != nil {
		t.Fatalf("expected workspace_write workers_create to succeed after opt-in: %+v", created.Error)
	}

	// 3. Turning off collab_caller_enabled immediately blocks harnesses_list & harnesses_get!
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		CollabCallerEnabled: &fl,
	}); err != nil {
		t.Fatal(err)
	}
	if r := testAutomationCall(a, tok, "harnesses_list", "", harnessesListInput{}); r.Error == nil || r.Error.Code != "toolset_disabled" {
		t.Fatalf("expected toolset_disabled on harnesses_list, got %+v", r.Error)
	}
	if r := testAutomationCall(a, tok, "harnesses_get", "", harnessesGetInput{HarnessID: harnesses.HarnessCodex}); r.Error == nil || r.Error.Code != "toolset_disabled" {
		t.Fatalf("expected toolset_disabled on harnesses_get, got %+v", r.Error)
	}

	// 4. workers_create schema explicitly exposes read_only & workspace_write enum and description.
	var createDef *automation.Definition
	for _, d := range AutomationDefinitions() {
		if d.Name == "workers_create" {
			dd := d
			createDef = &dd
			break
		}
	}
	if createDef == nil {
		t.Fatal("workers_create definition missing")
	}
	props := createDef.Schema["properties"].(map[string]any)
	accessProp := props["access_mode"].(map[string]any)
	desc, _ := accessProp["description"].(string)
	enumVals, _ := accessProp["enum"].([]string)
	if !strings.Contains(desc, "workspace_write") || len(enumVals) != 2 || enumVals[0] != "read_only" || enumVals[1] != "workspace_write" {
		t.Fatalf("expected access_mode schema enum & description with workspace_write, got desc=%q enum=%v", desc, enumVals)
	}

	// 5. capabilities.limits exposes worker execution budgets and collab-only hides batches_get.
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID:           harnesses.HarnessAntigravity,
		GeneralToolsEnabled: &fl,
		CollabCallerEnabled: &tr,
	}); err != nil {
		t.Fatal(err)
	}
	capResp := testAutomationCall(a, tok, "capabilities", "", automation.Empty{})
	if capResp.Error != nil {
		t.Fatalf("capabilities failed: %+v", capResp.Error)
	}
	capData := capResp.Data.(map[string]any)
	limits := capData["limits"].(map[string]any)
	if limits["worker_wall_clock_seconds"] != 1800 || limits["worker_max_wall_clock_seconds"] != 3600 || limits["worker_stall_seconds"] != 600 || limits["worker_max_active_turns"] != 4 {
		t.Fatalf("unexpected worker budgets in capabilities.limits: %+v", limits)
	}
	for _, op := range capData["operations"].([]map[string]any) {
		name := op["name"].(string)
		if name == "batches_get" || name == "batches_submit" {
			t.Fatalf("collab-only capabilities must not advertise %s", name)
		}
		if strings.Contains(name, ".") {
			t.Fatalf("operation name must use underscore, got %s", name)
		}
	}

	// 6. Strict bounds validation on workers_wait.wait_seconds, workers_list.limit,
	//    workers_logs.limit, and workers_result.max_bytes (0 and negatives rejected).
	for _, badWait := range []int{0, -1, 31} {
		r := testAutomationCall(a, tok, "workers_wait", "", workerWaitInput{TurnID: "turn_missing", WaitSeconds: automation.Int(badWait)})
		if r.Error == nil || r.Error.Code != "invalid_parameters" || !strings.Contains(r.Error.Message, "between 1 and 30") {
			t.Fatalf("expected range invalid_parameters for wait_seconds=%d, got %+v", badWait, r.Error)
		}
	}
	for _, badLimit := range []int{0, -1, 201} {
		r := testAutomationCall(a, tok, "workers_list", "", workerListInput{Limit: automation.Int(badLimit)})
		if r.Error == nil || r.Error.Code != "invalid_parameters" || !strings.Contains(r.Error.Message, "between 1 and 200") {
			t.Fatalf("expected range invalid_parameters for workers_list limit=%d, got %+v", badLimit, r.Error)
		}
		rl := testAutomationCall(a, tok, "workers_logs", "", workerLogsInput{TurnID: "turn_missing", Limit: automation.Int(badLimit)})
		if rl.Error == nil || rl.Error.Code != "invalid_parameters" || !strings.Contains(rl.Error.Message, "between 1 and 200") {
			t.Fatalf("expected range invalid_parameters for workers_logs limit=%d, got %+v", badLimit, rl.Error)
		}
	}
	for _, badMax := range []int{0, -1, 32769} {
		rr := testAutomationCall(a, tok, "workers_result", "", workerResultInput{TurnID: "turn_missing", MaxBytes: automation.Int(badMax)})
		if rr.Error == nil || rr.Error.Code != "invalid_parameters" || !strings.Contains(rr.Error.Message, "between 1 and 32768") {
			t.Fatalf("expected range invalid_parameters for workers_result max_bytes=%d, got %+v", badMax, rr.Error)
		}
	}
	// tail + after_seq conflict and workers_wait_any empty turn_ids rejected cleanly
	if rTail := testAutomationCall(a, tok, "workers_logs", "", workerLogsInput{TurnID: "turn_missing", AfterSeq: 5, Tail: true}); rTail.Error == nil || rTail.Error.Code != "invalid_parameters" {
		t.Fatalf("expected invalid_parameters when tail=true and after_seq>0, got %+v", rTail.Error)
	}
	if rAny := testAutomationCall(a, tok, "workers_wait_any", "", workerWaitAnyInput{TurnIDs: nil}); rAny.Error == nil || rAny.Error.Code != "invalid_parameters" {
		t.Fatalf("expected invalid_parameters for empty workers_wait_any turn_ids, got %+v", rAny.Error)
	}
	opWC := testAutomationCall(a, tok, "operations_new_id", "", map[string]any{"operation": "workers_send"}).Data.(map[string]string)["operation_id"]
	if rBadWC := testAutomationCall(a, tok, "workers_send", opWC, workerSendInput{WorkerID: "wkr_x", Prompt: "hi", WallClockSeconds: automation.Int(15)}); rBadWC.Error == nil || rBadWC.Error.Code != "invalid_parameters" {
		t.Fatalf("expected invalid_parameters for wall_clock_seconds=15, got %+v", rBadWC.Error)
	}

	// 7. Structured next_step helper on waiting_approval instructs caller not to cancel,
	//    and waiting_input advertises defer_seconds + note escalation.
	waitStep := workerWaitNextStep(workers.Turn{ID: "turn_wait_1", State: workers.TurnWaitingApproval}, false, "", 0)
	if !strings.Contains(waitStep, "do not cancel") || !strings.Contains(waitStep, "turn_wait_1") {
		t.Fatalf("expected waiting_approval next_step to advise not cancelling and include turn_id, got %q", waitStep)
	}
	inStep := workerWaitNextStep(workers.Turn{ID: "turn_wait_2", State: workers.TurnWaitingInput}, false, "", 0)
	if !strings.Contains(inStep, "defer_seconds") || !strings.Contains(inStep, "note=") {
		t.Fatalf("expected waiting_input next_step to mention defer_seconds and note, got %q", inStep)
	}

	// 8. workers_reply defer_seconds range validation & workers_wait negative after_commentary_seq rejected.
	for _, badDef := range []int{10, 301} {
		opRep := testAutomationCall(a, tok, "operations_new_id", "", map[string]any{"operation": "workers_reply"}).Data.(map[string]string)["operation_id"]
		rr := testAutomationCall(a, tok, "workers_reply", opRep, workerReplyInput{TurnID: "turn_missing", DeferSeconds: automation.Int(badDef)})
		if rr.Error == nil || rr.Error.Code != "invalid_parameters" || !strings.Contains(rr.Error.Message, "between 30 and 300") {
			t.Fatalf("expected range invalid_parameters for defer_seconds=%d, got %+v", badDef, rr.Error)
		}
	}
	if rNeg := testAutomationCall(a, tok, "workers_wait", "", workerWaitInput{TurnID: "turn_missing", AfterCommentarySeq: automation.Int64(-1)}); rNeg.Error == nil || rNeg.Error.Code != "invalid_parameters" {
		t.Fatalf("expected invalid_parameters for negative after_commentary_seq, got %+v", rNeg.Error)
	}
	opSteer := testAutomationCall(a, tok, "operations_new_id", "", map[string]any{"operation": "workers_steer"}).Data.(map[string]string)["operation_id"]
	if rSteer := testAutomationCall(a, tok, "workers_steer", opSteer, workerSteerInput{TurnID: "turn_missing", Text: ""}); rSteer.Error == nil || rSteer.Error.Code != "invalid_parameters" {
		t.Fatalf("expected invalid_parameters for empty workers_steer text, got %+v", rSteer.Error)
	}

	// 9. harnesses_list advertises each adapter's supported mid-turn delivery.
	hl := testAutomationCall(a, tok, "harnesses_list", "", automation.Empty{})
	if hl.Error != nil {
		t.Fatalf("harnesses_list failed: %+v", hl.Error)
	}
	hlView := hl.Data.(harnessesListView)
	for _, hView := range hlView.Items {
		wantSteer := hView.ID == harnesses.HarnessCodex || hView.ID == harnesses.HarnessClaudeCode || hView.ID == harnesses.HarnessAntigravity
		if hView.Capabilities.SupportsSteer != wantSteer {
			t.Fatalf("harness %s supports_steer=%v, want %v", hView.ID, hView.Capabilities.SupportsSteer, wantSteer)
		}
	}
}
