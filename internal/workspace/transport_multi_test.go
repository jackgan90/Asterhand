package workspace

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func postBridge(t *testing.T, tr *Transport, payload map[string]any) (map[string]any, string) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, tr.URL+"/", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tr.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	errCode, _ := body["error"].(string)
	return body, errCode
}

func TestMultiRoleFiveClassBridgeIsolation(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("workspace service is Windows-only")
	}
	rootA, verA := filepath.Join(t.TempDir(), "wsA"), filepath.Join(t.TempDir(), "verA")
	rootB, verB := filepath.Join(t.TempDir(), "wsB"), filepath.Join(t.TempDir(), "verB")
	wsA, err := Open(rootA, verA, "wsid_role_a_00000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	wsB, err := Open(rootB, verB, "wsid_role_b_00000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	if err := wsA.Configure(true, "pol-a"); err != nil {
		t.Fatal(err)
	}
	if err := wsB.Configure(true, "pol-b"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootA, "IDENTITY.md"), []byte("Role A identity"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootB, "IDENTITY.md"), []byte("Role B identity"), 0600); err != nil {
		t.Fatal(err)
	}

	const epoch uint64 = 7
	tr, err := ServeMulti(epoch, map[string]RoleEndpoint{
		"default":            {RoleID: "default", AgentID: "main", WorkspaceID: wsA.ID(), Service: wsA},
		"r_0123456789abcdef": {RoleID: "r_0123456789abcdef", AgentID: "role_r_0123456789abcdef", WorkspaceID: wsB.ID(), Service: wsB},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()

	// Pre-check: stale or missing GatewayEpoch is always rejected (zero fallback).
	if _, code := postBridge(t, tr, map[string]any{
		"action": "read", "bootstrap": true, "path": "IDENTITY.md",
		"gateway_epoch": epoch - 1, "workspace_id": wsA.ID(),
	}); code != "stale_epoch" {
		t.Fatalf("expected stale_epoch, got %q", code)
	}

	// Class 1: Bootstrap read routes strictly by WorkspaceID and rejects unknown workspace.
	if _, code := postBridge(t, tr, map[string]any{
		"action": "read", "bootstrap": true, "path": "IDENTITY.md",
		"gateway_epoch": epoch, "workspace_id": "unknown_ws_id",
	}); code != "not_authorized" {
		t.Fatalf("expected not_authorized for unknown workspace, got %q", code)
	}
	if body, code := postBridge(t, tr, map[string]any{
		"action": "read", "bootstrap": true, "path": "IDENTITY.md",
		"gateway_epoch": epoch, "workspace_id": wsB.ID(), "role_id": "r_0123456789abcdef",
	}); code != "" || body["value"] == "" {
		t.Fatalf("expected valid bootstrap read on role B, got body=%+v code=%q", body, code)
	}

	// Class 2: chat/policy rejects unbound turn or cross-role turn spoofing.
	convA, runA := "conv_a_0123456789abcdef", "run_a_0123456789abcdef"
	convB, runB := "conv_b_0123456789abcdef", "run_b_0123456789abcdef"
	if err := wsA.AcquireTurnScope(Scope{Conversation: convA, Turn: runA, Policy: "pol-a"}); err != nil {
		t.Fatal(err)
	}
	if err := wsB.AcquireTurnScope(Scope{Conversation: convB, Turn: runB, Policy: "pol-b"}); err != nil {
		t.Fatal(err)
	}
	if err := tr.BindTurn(RuntimeTurnBinding{
		GatewayEpoch: epoch, RoleID: "default", AgentID: "main", WorkspaceID: wsA.ID(),
		ConversationID: convA, RunID: runA, PolicyRevision: "pol-a",
	}); err != nil {
		t.Fatal(err)
	}
	if err := tr.BindTurn(RuntimeTurnBinding{
		GatewayEpoch: epoch, RoleID: "r_0123456789abcdef", AgentID: "role_r_0123456789abcdef", WorkspaceID: wsB.ID(),
		ConversationID: convB, RunID: runB, PolicyRevision: "pol-b",
	}); err != nil {
		t.Fatal(err)
	}
	if _, code := postBridge(t, tr, map[string]any{
		"action": "chat/policy", "gateway_epoch": epoch,
		"role_id": "r_0123456789abcdef", "conversation": convA, "run": runA,
	}); code != "invalid_turn" {
		t.Fatalf("cross-role chat/policy must fail invalid_turn, got %q", code)
	}
	if _, code := postBridge(t, tr, map[string]any{
		"action": "chat/policy", "gateway_epoch": epoch,
		"role_id": "default", "conversation": convA, "run": runA,
	}); code != "" {
		t.Fatalf("valid chat/policy failed: %q", code)
	}

	// Class 3 + Class 4 + Class 5: register, seal, acquire, read, end on role B;
	// verify role A cannot spoof or end role B's callID!
	callB := "call_b_0123456789abcdef"
	batchB := "batch_b_0123456789abcdef"
	fp := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if _, code := postBridge(t, tr, map[string]any{
		"action": "register", "gateway_epoch": epoch,
		"role_id": "r_0123456789abcdef", "agent_id": "role_r_0123456789abcdef", "workspace_id": wsB.ID(),
		"conversation": convB, "run": runB,
		"id": callB, "batch": batchB, "order": 0, "tool": "read_file", "input_fingerprint": fp,
	}); code != "" {
		t.Fatalf("register on role B failed: %q", code)
	}
	// Attempting to register the same callID under role A must fail identity_conflict!
	if _, code := postBridge(t, tr, map[string]any{
		"action": "register", "gateway_epoch": epoch,
		"role_id": "default", "agent_id": "main", "workspace_id": wsA.ID(),
		"conversation": convA, "run": runA,
		"id": callB, "batch": "batch_a_0123456789abcdef", "order": 0, "tool": "read_file", "input_fingerprint": fp,
	}); code != "identity_conflict" {
		t.Fatalf("expected identity_conflict on cross-role callID collision, got %q", code)
	}
	// Role A trying to seal role B's batch must fail invalid_batch!
	if _, code := postBridge(t, tr, map[string]any{
		"action": "seal", "gateway_epoch": epoch,
		"role_id": "default", "conversation": convA, "run": runA, "batch": batchB,
		"items": []map[string]any{{"id": callB, "tool": "read_file", "fingerprint": fp, "path": "IDENTITY.md"}},
	}); code != "invalid_batch" {
		t.Fatalf("expected invalid_batch on cross-role seal, got %q", code)
	}
	// Legitimate seal -> acquire -> read -> end on role B.
	if _, code := postBridge(t, tr, map[string]any{
		"action": "seal", "gateway_epoch": epoch,
		"role_id": "r_0123456789abcdef", "agent_id": "role_r_0123456789abcdef", "workspace_id": wsB.ID(),
		"conversation": convB, "run": runB, "batch": batchB,
		"items": []map[string]any{{"id": callB, "tool": "read_file", "fingerprint": fp, "path": "IDENTITY.md"}},
	}); code != "" {
		t.Fatalf("seal on role B failed: %q", code)
	}
	if body, code := postBridge(t, tr, map[string]any{
		"action": "acquire", "gateway_epoch": epoch,
		"role_id": "r_0123456789abcdef", "workspace_id": wsB.ID(),
		"conversation": convB, "run": runB, "id": callB, "fingerprint": fp,
	}); code != "" || body["value"].(map[string]any)["granted"] != true {
		t.Fatalf("acquire on role B failed: body=%+v code=%q", body, code)
	}
	// Cross-role read using role B's callID while claiming role A must be rejected!
	if _, code := postBridge(t, tr, map[string]any{
		"action": "read", "gateway_epoch": epoch,
		"role_id": "default", "workspace_id": wsA.ID(),
		"id": callB, "path": "IDENTITY.md",
	}); code != "not_authorized" {
		t.Fatalf("cross-role read using role B callID must fail not_authorized, got %q", code)
	}
	// Cross-role end using role A envelope must fail not_authorized!
	if _, code := postBridge(t, tr, map[string]any{
		"action": "end", "gateway_epoch": epoch,
		"role_id": "default", "id": callB, "state": "completed",
	}); code != "not_authorized" {
		t.Fatalf("cross-role end must fail not_authorized, got %q", code)
	}
	// Legitimate read & end on role B succeeds.
	if _, code := postBridge(t, tr, map[string]any{
		"action": "read", "gateway_epoch": epoch,
		"role_id": "r_0123456789abcdef", "workspace_id": wsB.ID(),
		"id": callB, "path": "IDENTITY.md",
	}); code != "" {
		t.Fatalf("read on role B failed: %q", code)
	}
	if _, code := postBridge(t, tr, map[string]any{
		"action": "end", "gateway_epoch": epoch,
		"role_id": "r_0123456789abcdef", "workspace_id": wsB.ID(),
		"id": callB, "state": "completed",
	}); code != "" {
		t.Fatalf("end on role B failed: %q", code)
	}
	tr.UnbindTurn("r_0123456789abcdef", runB)
	tr.UnbindTurn("default", runA)
	_ = wsB.ReleaseTurn(runB, true)
	_ = wsA.ReleaseTurn(runA, true)
}
