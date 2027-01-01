package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/drafts"
	"github.com/jackgan90/Asterhand/internal/editors"
	"github.com/jackgan90/Asterhand/internal/localcommands"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
)

func editorTestGraph(t *testing.T) *localcommands.ScriptGraph {
	t.Helper()
	path := filepath.Join(t.TempDir(), "task.ps1")
	g := &localcommands.ScriptGraph{Parallelism: 1}
	for i := 0; i < 64; i++ {
		step := localcommands.GraphNode{ID: model.ID()}
		switch i {
		case 0:
			step.Kind = "start"
		case 63:
			step.Kind = "end"
		default:
			step.Kind, step.Name, step.Script = "script", "test", path
			step.Arguments = []string{strings.Repeat("x", 4000), strings.Repeat("x", 4000)}
			step.FailurePolicy = localcommands.AbortGraph
		}
		if i > 0 {
			g.Edges = append(g.Edges, localcommands.GraphEdge{From: g.Nodes[i-1].ID, To: step.ID})
		}
		g.Nodes = append(g.Nodes, step)
	}
	return g
}

// Use legal escaped JSON strings to exercise the encoded body limit without
// exceeding the domain's 8 KiB of decoded arguments per step.
func commandEnvelope(t *testing.T, operation, id string, args any) json.RawMessage {
	t.Helper()
	raw := compactResult(humanCallInput{Name: operation, ID: id, Arguments: compactResult(args)})
	return fullCommandBody(t, raw)
}

func fullCommandBody(t *testing.T, raw json.RawMessage) json.RawMessage {
	t.Helper()
	if len(raw) <= ipc.MaxRequestBytes || len(raw) >= ipc.MaxCommandBytes {
		t.Fatal(len(raw))
	}
	b := bytes.Replace(raw, []byte("x"), []byte(`\u0078`), (ipc.MaxCommandBytes-len(raw))/5)
	if len(b) < ipc.MaxCommandBytes-4 {
		t.Fatal(len(b))
	}
	return append(b, bytes.Repeat([]byte(" "), ipc.MaxCommandBytes-len(b))...)
}

func TestManagementHumanEncodedBudget(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	graph := editorTestGraph(t)
	op := operations.NewID(time.Now())
	raw := commandEnvelope(t, "commands_create", op, automation.CommandInput{Name: "largeweb", Graph: graph})
	httpCall := func(body []byte) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		a.automationHumanCall(w, httptest.NewRequest(http.MethodPost, "/api/automation/human-call", bytes.NewReader(body)))
		return w
	}
	tooLarge := append(bytes.Clone(raw), ' ')
	ordinary := compactResult(humanCallInput{Name: "settings_patch", ID: op, Arguments: compactResult(map[string]string{"settings": "node"})})
	ordinary = append(ordinary, bytes.Repeat([]byte(" "), ipc.MaxRequestBytes+1-len(ordinary))...)
	for _, body := range [][]byte{tooLarge, ordinary, []byte("{}{}")} {
		if w := httpCall(body); w.Code != http.StatusBadRequest {
			t.Fatalf("%d byte HTTP request returned %d", len(body), w.Code)
		}
		if _, err := a.managementRequest(t.Context(), ipc.Message{Type: ipc.Request, ID: "test", Op: "automation.human_call", Payload: body}); err == nil {
			t.Fatalf("accepted %d bytes", len(body))
		}
	}
	if snap, err := a.Commands.Snapshot(); err != nil || len(snap.Commands) != 0 {
		t.Fatalf("rejected request wrote state: %v", err)
	}
	w := httpCall(raw)
	var response automation.Response
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Error != nil || response.Receipt == nil || response.Receipt.Actor != automation.WebActor {
		t.Fatalf("HTTP create status=%d error=%v", w.Code, response.Error)
	}
	var ref localcommands.CommandReference
	if json.Unmarshal(response.Receipt.Result, &ref) != nil || ref.ID == "" {
		t.Fatal("missing reference")
	}
	patch := commandEnvelope(t, "commands_patch", operations.NewID(time.Now()), automation.CommandPatch{ID: ref.ID, Revision: ref.Revision, Graph: graph})
	w = httpCall(patch)
	var next automation.Response
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &next) != nil || next.Error != nil || next.Receipt == nil || next.Receipt.State != "completed" {
		t.Fatalf("HTTP patch status=%d error=%v", w.Code, next.Error)
	}
	if w = httpCall([]byte(`{"operation":"roles_create","arguments":{}}`)); w.Code != http.StatusForbidden {
		t.Fatalf("facade widened: %d", w.Code)
	}
}

func receiveManagementEvent(t *testing.T, events <-chan ipc.Message, kind string) ipc.Message {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case m := <-events:
			if m.Type == kind {
				return m
			}
			if m.Type != ipc.Changed {
				t.Fatalf("unexpected message %s, wanted %s", m.Type, kind)
			}
		case <-timer.C:
			t.Fatalf("waiting for %s", kind)
		}
	}
}

func TestManagementCommitLostReplyUsesManagementReceipt(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	p, token := grantTestAutomation(t, a, []string{"read", "edit"}, map[string][]string{"commands": {"*"}})
	page, node := model.ID(), a.Config.Get().NodeID
	events := make(chan ipc.Message, 32)
	window, err := a.connectManagement(page, func(m ipc.Message) error { events <- m; return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(window.Close)
	graph := editorTestGraph(t)
	content := compactResult(map[string]any{"name": "largeipc", "aliases": "", "description": "", "allow_concurrent": false, "timeout": "", "timeout_unit": "seconds", "graph": graph})
	snap := liveSnapshot{ID: "editor", Revision: "r1", Kind: "command", Target: drafts.Target{Kind: "command", Node: node}, Content: content}
	id := operations.NewID(time.Now())
	result := make(chan automation.Response, 1)
	go func() {
		result <- testAutomationCall(a, token, "drafts_commit", id, liveWrite{ID: page + ":editor", Revision: "r1"})
	}()
	next := func(action string) editors.Command {
		t.Helper()
		m := receiveManagementEvent(t, events, ipc.EditorRequest)
		var v struct {
			Node    string          `json:"node_id"`
			Request editors.Command `json:"request"`
		}
		if json.Unmarshal(m.Payload, &v) != nil || v.Node != node || v.Request.ID != m.ID || v.Request.Action != action || !strings.HasPrefix(m.ID, page+":") {
			t.Fatalf("invalid %s editor request", action)
		}
		return v.Request
	}
	get := next("get")
	window.Handle(ipc.Message{Type: ipc.EditorReply, ID: get.ID, Payload: compactResult(editors.Reply{ID: get.ID, Data: compactResult(snap)})})
	commit := next("commit")
	raw := commandEnvelope(t, "commands_create", commit.Operation, automation.CommandInput{Name: "largeipc", Graph: graph})
	window.Handle(ipc.Message{Type: ipc.Request, ID: "save", Op: "automation.human_call", Payload: raw})
	m := receiveManagementEvent(t, events, ipc.Response)
	var resp automation.Response
	if m.ID != "save" || json.Unmarshal(m.Payload, &resp) != nil || resp.Error != nil || resp.Receipt == nil || resp.Receipt.State != "completed" {
		t.Fatalf("domain save failed: %v", resp.Error)
	}
	window.Close() // the original page disappears before its editor_reply
	if slices.Contains(a.Editors.Pages(), page) {
		t.Fatal("closed page still registered")
	}
	outer := <-result
	if outer.Receipt == nil || outer.Receipt.State != "unknown" {
		t.Fatal("lost reply treated as definite outcome", outer.Error)
	}
	child, err := a.Store.Lookup(automation.ManagementActor, node, commit.Operation)
	if err != nil || child.State != "completed" {
		t.Fatalf("child receipt: %v", err)
	}
	original, err := a.Store.Lookup(p.ID, node, id)
	if err != nil {
		t.Fatal(err)
	}
	reconciled, err := a.reconcileAutomationOperation(original)
	if err != nil || reconciled.State != "completed" || bytes.Contains(reconciled.Result, []byte("largeipc")) {
		t.Fatalf("reconciliation: %s, %v", reconciled.State, err)
	}
	if snap, err := a.Commands.Snapshot(); err != nil || len(snap.Commands) != 1 || len(snap.Commands[0].Graph.Nodes) != 64 {
		t.Fatal("commit did not persist one full graph", err)
	}
}
