package workers

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestCodexClaudeDeepSeekInteractionPayloads(t *testing.T) {
	// Codex policies matrix.
	sb, _, pol, rev := codexTurnPolicies(harnesses.AccessWorkspaceWrite, ApprovalModeAuto, false, `F:\proj`)
	if sb != "workspace-write" || pol != "on-request" || rev != "auto_review" {
		t.Fatalf("codex auto: %s %s %s", sb, pol, rev)
	}
	sb, _, pol, rev = codexTurnPolicies(harnesses.AccessWorkspaceWrite, ApprovalModeAskHuman, false, `F:\proj`)
	if sb != "workspace-write" || pol != "on-request" || rev != "user" {
		t.Fatalf("codex ask_human: %s %s %s", sb, pol, rev)
	}
	sb, _, pol, rev = codexTurnPolicies(harnesses.AccessWorkspaceWrite, ApprovalModeAskHuman, true, `F:\proj`)
	if sb != "danger-full-access" || pol != "untrusted" || rev != "user" {
		t.Fatalf("codex session_auto_approve: %s %s %s", sb, pol, rev)
	}

	// Claude AskUserQuestion answer payload.
	rawQ := json.RawMessage(`{"questions":[{"id":"q1","question":"Pick color","options":[{"label":"Blue"}]}]}`)
	ireq := parseClaudeInteractionRequest("AskUserQuestion", rawQ)
	resp, interrupt := buildClaudeInteractionReply("AskUserQuestion", rawQ, ireq, InteractionDecision{
		Decision: DecisionAnswer, Answers: map[string][]string{"q1": {"Blue"}},
	})
	if interrupt || resp["behavior"] != "allow" {
		t.Fatalf("unexpected claude question reply: %+v interrupt=%v", resp, interrupt)
	}

	// DeepSeek permission reply: request_permission with ONLY toolCallId falls back to cached tool_call rawInput.
	wsDir := t.TempDir()
	extDir := t.TempDir()
	cachedRaw := json.RawMessage(`{"command":"Remove-Item -Recurse -Force '` + filepath.ToSlash(extDir) + `'","justification":"delete outside dir"}`)
	rawDSOnlyID := json.RawMessage(`{"toolCall":{"toolCallId":"tc1"},"options":[{"optionId":"allow-once","kind":"allow_once"},{"optionId":"reject-once","kind":"reject_once"}]}`)
	dsReq, permOpts := parseACPPermissionRequest(rawDSOnlyID, cachedRaw, "pwsh", "command")
	if !strings.Contains(dsReq.Command, "Remove-Item -Recurse -Force") || dsReq.Reason != "delete outside dir" || len(permOpts) != 2 {
		t.Fatalf("unexpected deepseek fallback parse: req=%+v opts=%+v", dsReq, permOpts)
	}
	risk := EvaluateInteractionRisk(t.TempDir(), wsDir, harnesses.AccessWorkspaceWrite, dsReq)
	if !risk.HardRedline || !risk.OutsideWorkspace || risk.RiskLevel != "critical" {
		t.Fatalf("expected deepseek cached recursive delete outside workspace to hit hard redline, got %+v", risk)
	}
	dsResp, cancel := buildACPPermissionReply(permOpts, InteractionDecision{Decision: DecisionDeny})
	if cancel {
		t.Fatalf("deny must not cancel deepseek turn")
	}
	if outcome, _ := dsResp["outcome"].(map[string]any); outcome["optionId"] != "reject-once" {
		t.Fatalf("expected reject-once, got %+v", dsResp)
	}
}

// Codex never receives acceptForSession or scope:"session", and DeepSeek
// selects options strictly by ACP kind without escalating to allow_always.
func TestCodexAndDeepSeekApprovalScopeNeverExceedsSingleGrant(t *testing.T) {
	// Codex commandExecution / fileChange allow_session -> "accept" (not acceptForSession).
	for _, method := range []string{
		"item/commandExecution/requestApproval",
		"item/fileChange/requestApproval",
		"execCommandApproval",
		"applyPatchApproval",
	} {
		res, rpcErr, interrupt := buildCodexInteractionReply(method, nil, InteractionRequest{Kind: InteractionApproval}, InteractionDecision{Decision: DecisionAllowSession})
		if rpcErr != nil || interrupt {
			t.Fatalf("%s unexpected err=%v interrupt=%v", method, rpcErr, interrupt)
		}
		m, _ := res.(map[string]any)
		if m["decision"] != "accept" {
			t.Fatalf("%s expected single-request decision=accept for allow_session, got %+v", method, m)
		}
	}

	// Codex item/permissions/requestApproval allow_session -> scope:"turn" (not "session").
	permParams := json.RawMessage(`{"permissions":{"network":{"enabled":true}}}`)
	res, rpcErr, interrupt := buildCodexInteractionReply("item/permissions/requestApproval", permParams, InteractionRequest{Kind: InteractionApproval}, InteractionDecision{Decision: DecisionAllowSession})
	if rpcErr != nil || interrupt {
		t.Fatalf("permissions unexpected err=%v interrupt=%v", rpcErr, interrupt)
	}
	pm, _ := res.(map[string]any)
	if pm["scope"] != "turn" {
		t.Fatalf("permissions expected scope=turn for allow_session, got %+v", pm)
	}

	// DeepSeek with opaque optionIds where allow_always comes FIRST: must pick kind=="allow_once".
	rawOpaque := json.RawMessage(`{
		"toolCall":{"toolCallId":"tc_opaque","title":"pwsh: echo hi"},
		"options":[
			{"optionId":"opt_a","kind":"allow_always","name":"Always"},
			{"optionId":"opt_b","kind":"allow_once","name":"Once"},
			{"optionId":"opt_c","kind":"reject_always","name":"Never"},
			{"optionId":"opt_d","kind":"reject_once","name":"Reject once"}
		]
	}`)
	_, opts := parseACPPermissionRequest(rawOpaque, nil, "", "")
	for _, dec := range []string{DecisionAllowOnce, DecisionAllowSession} {
		resp, shouldCancel := buildACPPermissionReply(opts, InteractionDecision{Decision: dec})
		if shouldCancel {
			t.Fatalf("decision %s must not cancel turn", dec)
		}
		outcome, _ := resp["outcome"].(map[string]any)
		if outcome["outcome"] != "selected" || outcome["optionId"] != "opt_b" {
			t.Fatalf("decision %s expected opt_b (allow_once), got %+v", dec, resp)
		}
	}
	denyResp, shouldCancel := buildACPPermissionReply(opts, InteractionDecision{Decision: DecisionDeny})
	if shouldCancel {
		t.Fatalf("deny must not cancel turn")
	}
	if outcome, _ := denyResp["outcome"].(map[string]any); outcome["optionId"] != "opt_d" {
		t.Fatalf("deny expected opt_d (reject_once), got %+v", denyResp)
	}

	// DeepSeek offering ONLY allow_always: allow_once must NEVER silently upgrade to allow_always.
	rawOnlyAlways := json.RawMessage(`{
		"toolCall":{"toolCallId":"tc_always"},
		"options":[{"optionId":"opt_always","kind":"allow_always"}]
	}`)
	_, alwaysOnlyOpts := parseACPPermissionRequest(rawOnlyAlways, nil, "", "")
	noUpgradeResp, _ := buildACPPermissionReply(alwaysOnlyOpts, InteractionDecision{Decision: DecisionAllowOnce})
	if outcome, _ := noUpgradeResp["outcome"].(map[string]any); outcome["outcome"] != "cancelled" {
		t.Fatalf("expected cancelled instead of upgrading allow_once to allow_always, got %+v", noUpgradeResp)
	}

	// Revoking session_auto_approve on an idle worker evicts & closes its resident process.
	var closedCount atomic.Int32
	fa := &fakeAdapter{
		closeFn: func(h ThreadHandle) error {
			closedCount.Add(1)
			return nil
		},
	}
	svc, hs, ws := setupTestService(t, fa)
	enableWrite := true
	if _, err := hs.UpdatePolicy(harnesses.UpdatePolicyInput{HarnessID: harnesses.HarnessCodex, AllowWorkspaceWrite: &enableWrite}); err != nil {
		t.Fatal(err)
	}
	w, err := svc.Create(context.Background(), CreateInput{
		OperationID: "op_rev_res_1", HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath,
		AccessMode: harnesses.AccessWorkspaceWrite, ApprovalMode: ApprovalModeAskHuman,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetSessionAutoApproveHuman(w.ID, true); err != nil {
		t.Fatal(err)
	}
	turn, err := svc.Send(context.Background(), SendInput{OperationID: "op_rev_res_s1", WorkerID: w.ID, Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := svc.Wait(context.Background(), turn.ID, ws.ID, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetSessionAutoApproveHuman(w.ID, false); err != nil {
		t.Fatal(err)
	}
	if closedCount.Load() != 1 {
		t.Fatalf("expected idle resident closed on session_auto_approve revoke, got closeCount=%d", closedCount.Load())
	}
}
