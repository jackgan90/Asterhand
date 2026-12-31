package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workers"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func TestChatWorktreeBusyOnlyNamesDevelopmentNode(t *testing.T) {
	for _, tc := range []struct{ node, key, want string }{
		{"B", "err.devnodes.worktree_busy", "dev_node_B"},
		{"A/worker/path", "err.devnodes.worktree_busy", ""},
		{"B", "", ""},
	} {
		source := &automation.Error{
			Code: "worktree_busy", MessageKey: tc.key, Args: map[string]string{"node": tc.node},
			Message: "worker path and internal details",
		}
		err := chatPlatformFailure(chatDomainErrorCode(source), source)
		var domain *workspace.Error
		if !errors.As(err, &domain) || domain.Code != "worktree_busy" || domain.Hint != tc.want {
			t.Fatalf("unexpected conflict projection: %#v", err)
		}
	}
}

type timingOutCatalogAdapter struct{ stubCatalogAdapter }

func (*timingOutCatalogAdapter) ProbeModels(ctx context.Context, _ workers.ModelProbeSpec) (workers.HarnessModelCatalog, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Millisecond)
	defer cancel()
	<-probeCtx.Done()
	return workers.HarnessModelCatalog{}, fmt.Errorf("fixture native probe: %w", probeCtx.Err())
}

func TestHarnessModelProbeTimeoutPublicAndChat(t *testing.T) {
	n, _, _ := setupM1WorkerNode(t, &timingOutCatalogAdapter{stubCatalogAdapter{harnessID: harnesses.HarnessCodex}})
	_, token := grantTestAutomation(t, n.app, []string{"read"}, map[string][]string{"workers": {harnesses.HarnessCodex}})
	public := testAutomationCall(n.app, token, "harnesses_models", "", harnessesModelsInput{HarnessID: harnesses.HarnessCodex})
	if public.Error == nil || public.Error.Code != "probe_failed" {
		t.Fatalf("harnesses_models timeout = %+v", public)
	}
	out := platformAppCall(t, n.app, "coding_harnesses_list", "", workspace.PlatformArgs{
		"harness_id": harnesses.HarnessCodex, "include_models": true,
	})
	harness, _ := out["harness"].(map[string]any)
	if out["models_error"] != "timeout" || harness["harness_id"] != harnesses.HarnessCodex ||
		harness["worker_enabled"] != true || out["models"] != nil {
		t.Fatalf("missing harness or unexpected catalog result: %+v", out)
	}
}

func TestChatPlatformWorkerCreateDispatchAndResult(t *testing.T) {
	answer := strings.Repeat("<&😀\n\x01", 7000)
	adapter := &stubWorkerAdapter{startFn: func(_ context.Context, _ workers.ThreadHandle, _ workers.TurnStartSpec, _ func(workers.AdapterEvent)) (string, <-chan workers.TurnOutcome, error) {
		ch := make(chan workers.TurnOutcome, 1)
		ch <- workers.TurnOutcome{State: workers.TurnCompleted, Items: []workers.NativeItem{{ItemID: "answer", Type: "agentMessage", Phase: "final_answer", Text: answer}}}
		return "native-worker-turn", ch, nil
	}}
	n, ws, _ := setupM1WorkerNode(t, adapter)
	a := n.app
	create := workspace.PlatformArgs{"harness_id": "codex", "workspace_root": ws.RootPath, "access_mode": "read_only", "approval_mode": "deny_escalation", "service_tier": "fast"}
	w := platformAppCall(t, a, "coding_worker_create", "", create)
	if w["effective_approval_mode"] != "deny_escalation" || w["service_tier"] != "fast" {
		t.Fatal(w)
	}
	create["access_mode"], create["approval_mode"] = "workspace_write", "auto"
	_, err := (&chatPlatformBridge{app: a}).Call(context.Background(), workspace.PlatformRequest{Tool: "coding_worker_create", Args: create})
	if workspace.Code(err) != "authorization_revoked" {
		t.Fatal(err)
	}
	id := w["worker_id"].(string)
	list := platformAppCall(t, a, "coding_workers_list", "", workspace.PlatformArgs{"limit": float64(1)})
	if len(list["items"].([]any)) != 1 {
		t.Fatal(list)
	}
	turn := platformAppCall(t, a, "coding_worker_send", "send", workspace.PlatformArgs{"worker_id": id, "prompt": "Return fixture text", "service_tier": "standard"})
	if !strings.Contains(turn["next_step"].(string), "coding_worker_wait") || turn["service_tier"] != "standard" {
		t.Fatal(turn)
	}
	args := workspace.PlatformArgs{"turn_id": turn["turn_id"], "wait_seconds": float64(5)}
	result, err := (&chatPlatformBridge{app: a}).Call(context.Background(), workspace.PlatformRequest{Tool: "coding_worker_wait", Action: "wait", Args: args})
	if err != nil || result.Value.(workerWaitView).State != workers.TurnCompleted {
		t.Fatalf("%+v %v", result, err)
	}
	assertChatWorkerResult(t, a, turn["turn_id"].(string), answer)
	closed := platformAppCall(t, a, "coding_worker_wait", "close", workspace.PlatformArgs{"worker_id": id})
	if closed["state"] != workers.WorkerClosed {
		t.Fatal(closed)
	}
}

type chatHarnessStubAdapter struct {
	*stubWorkerAdapter
	harnessID string
}

func (a *chatHarnessStubAdapter) HarnessID() string { return a.harnessID }

func TestChatPlatformWorkerServiceTierOmittedOnInherit(t *testing.T) {
	n, ws, _ := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app
	_ = a.Workers.Close(context.Background())
	svc, err := workers.NewServiceWithHooks(a.Config.Home, a.Harnesses, a.workerServiceHooks(),
		&stubWorkerAdapter{},
		&chatHarnessStubAdapter{stubWorkerAdapter: &stubWorkerAdapter{}, harnessID: harnesses.HarnessClaudeCode},
	)
	if err != nil {
		t.Fatal(err)
	}
	a.Workers = svc
	fakeClaude := filepath.Join(t.TempDir(), "claude-fake.exe")
	if err := os.WriteFile(fakeClaude, []byte("stub"), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := true
	if _, err := a.Harnesses.UpdatePolicy(harnesses.UpdatePolicyInput{
		HarnessID: harnesses.HarnessClaudeCode, CollabWorkerEnabled: &tr, ManualPath: &fakeClaude,
	}); err != nil {
		t.Fatal(err)
	}

	assertNoServiceTier := func(label string, m map[string]any) {
		t.Helper()
		if val, exists := m["service_tier"]; exists {
			t.Fatalf("%s unexpectedly included service_tier=%#v", label, val)
		}
	}

	createdIDs := map[string]bool{}
	for _, tc := range []struct {
		name string
		args workspace.PlatformArgs
	}{
		{"codex omitted", workspace.PlatformArgs{"harness_id": harnesses.HarnessCodex, "workspace_root": ws.RootPath, "access_mode": "read_only"}},
		{"codex inherit", workspace.PlatformArgs{"harness_id": harnesses.HarnessCodex, "workspace_root": ws.RootPath, "access_mode": "read_only", "service_tier": "inherit"}},
		{"claude inherit", workspace.PlatformArgs{"harness_id": harnesses.HarnessClaudeCode, "workspace_root": ws.RootPath, "access_mode": "read_only", "service_tier": "inherit"}},
	} {
		w := platformAppCall(t, a, "coding_worker_create", "", tc.args)
		assertNoServiceTier(tc.name+" create", w)
		id := w["worker_id"].(string)
		createdIDs[id] = true

		detail := platformAppCall(t, a, "coding_workers_list", "", workspace.PlatformArgs{"worker_id": id})
		assertNoServiceTier(tc.name+" get", detail)

		sendArgs := workspace.PlatformArgs{"worker_id": id, "prompt": "check inherit"}
		if tier, ok := tc.args["service_tier"]; ok {
			sendArgs["service_tier"] = tier
		}
		turn := platformAppCall(t, a, "coding_worker_send", "send", sendArgs)
		assertNoServiceTier(tc.name+" send", turn)
		turnID := turn["turn_id"].(string)
		done, _, _, err := a.Workers.Wait(context.Background(), turnID, ws.ID, 5*time.Second)
		if err != nil || done.State != workers.TurnCompleted {
			t.Fatalf("%s wait state=%q err=%v", tc.name, done.State, err)
		}
		waitTurnInactive(t, a.Workers, turnID)

		after := platformAppCall(t, a, "coding_workers_list", "", workspace.PlatformArgs{"worker_id": id})
		recent := after["recent_turns"].([]map[string]any)
		if len(recent) != 1 {
			t.Fatalf("%s recent_turns=%v", tc.name, recent)
		}
		assertNoServiceTier(tc.name+" recent turn", recent[0])
	}
	listed := platformAppCall(t, a, "coding_workers_list", "", workspace.PlatformArgs{"limit": float64(10)})
	items := listed["items"].([]any)
	if len(items) != len(createdIDs) {
		t.Fatalf("listed %d workers, want %d: %v", len(items), len(createdIDs), items)
	}
	seenIDs := map[string]bool{}
	for i, item := range items {
		row := item.(map[string]any)
		assertNoServiceTier(fmt.Sprintf("list item %d", i), row)
		seenIDs[row["worker_id"].(string)] = true
	}
	for id := range createdIDs {
		if !seenIDs[id] {
			t.Fatalf("missing worker %s in coding_workers_list: %v", id, seenIDs)
		}
	}

	if _, err := (&chatPlatformBridge{app: a}).Call(context.Background(), workspace.PlatformRequest{
		Tool: "coding_worker_create",
		Args: workspace.PlatformArgs{
			"harness_id": harnesses.HarnessClaudeCode, "workspace_root": ws.RootPath,
			"access_mode": "read_only", "service_tier": "fast",
		},
	}); workspace.Code(err) != "invalid_request" {
		t.Fatalf("expected invalid_request for claude fast tier, got %v", err)
	}
}

func TestChatPlatformWorkerSendRejectsPersistedUNCWorkspace(t *testing.T) {
	n, ws, _ := setupM1WorkerNode(t, &stubWorkerAdapter{})
	a := n.app
	ctx := context.Background()
	worker, err := a.Workers.Create(ctx, workers.CreateInput{
		HarnessID: harnesses.HarnessCodex, WorkspaceRoot: ws.RootPath, AccessMode: harnesses.AccessReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Seed a legacy record directly so the fixture does not resolve the UNC path.
	worker.WorkspaceRoot = `\\localhost\asterhand-round3-fixture\worker`
	body, err := json.Marshal(worker)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(a.Config.Home, "workers", "workers.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("UPDATE workers SET body=? WHERE worker_id=?", body, worker.ID); err != nil {
		t.Fatal(err)
	}

	// Check the chat error before the bridge maps domain validation failures.
	value, err := a.chatWorkerSend(ctx, workspace.PlatformRequest{
		Tool: "coding_worker_send", Action: "send", OperationID: "legacy-unc-send",
		Args: workspace.PlatformArgs{"worker_id": worker.ID, "prompt": "Run the fixture"},
	})
	if value != nil || workspace.Code(err) != "invalid_request" {
		t.Fatalf("send to persisted UNC workspace = %+v, %v", value, err)
	}
}

func assertChatWorkerResult(t *testing.T, a *App, id, want string) {
	t.Helper()
	args := workspace.PlatformArgs{"turn_id": id, "part": "answer", "max_bytes": float64(24576), "cursor": float64(0)}
	var got strings.Builder
	for i := 0; ; i++ {
		if i > 100 {
			t.Fatal("worker cursor did not advance")
		}
		result, err := a.chatWorkerResult(args)
		if err != nil || !workspace.PlatformJSONFits(result) {
			t.Fatalf("%d %v", i, err)
		}
		b, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Text     string
			Complete bool
			Offset   int
			Next     int `json:"next_cursor"`
		}
		if err := json.Unmarshal(b, &page); err != nil {
			t.Fatal(err)
		}
		if page.Offset != got.Len() {
			t.Fatalf("offset %d want %d", page.Offset, got.Len())
		}
		got.WriteString(page.Text)
		if page.Complete {
			break
		}
		if page.Next != got.Len() {
			t.Fatalf("next cursor %d != delivered %d", page.Next, got.Len())
		}
		args["cursor"] = float64(page.Next)
	}
	if got.String() != want {
		t.Fatalf("got %d bytes, want %d", got.Len(), len(want))
	}
}

func TestChatPlatformModelPagesBindSnapshotAndEncodedBudget(t *testing.T) {
	catalog := workers.HarnessModelCatalog{HarnessID: "codex", Status: "ok", Truncated: true, CheckedAt: time.Now()}
	for i := range 50 {
		catalog.Models = append(catalog.Models, workers.HarnessModelInfo{ID: fmt.Sprintf("model-%d", i), Description: strings.Repeat("<&😀", 70)})
	}
	v := workspace.PlatformArgs{"models_limit": float64(50)}
	var delivered []string
	for i := 0; ; i++ {
		if i > 50 {
			t.Fatal("model cursor did not advance")
		}
		page, err := chatModelPage(map[string]any{}, catalog, v)
		if err != nil || !workspace.PlatformJSONFits(page) {
			t.Fatalf("%v", err)
		}
		out := page.(map[string]any)
		if out["catalog_truncated"] != true {
			t.Fatal(out)
		}
		for _, row := range out["models"].([]any) {
			delivered = append(delivered, row.(workers.HarnessModelInfo).ID)
		}
		next, more := out["models_next_cursor"]
		if !more {
			break
		}
		if out["models_truncated"] != true {
			t.Fatal(out)
		}
		v["models_cursor"] = next
		changed := catalog
		changed.DefaultModel = model.ID()
		if _, err := chatModelPage(map[string]any{}, changed, v); workspace.Code(err) != "conflict" {
			t.Fatal(err)
		}
	}
	for i, name := range delivered {
		if name != fmt.Sprintf("model-%d", i) {
			t.Fatal(delivered)
		}
	}
	if len(delivered) != len(catalog.Models) {
		t.Fatal(len(delivered))
	}
}
