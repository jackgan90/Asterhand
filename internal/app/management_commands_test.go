package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/localcommands"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/operations"
)

func managementDomainCall(t *testing.T, a *App, op string, input any) (any, error) {
	t.Helper()
	raw, ok := input.(json.RawMessage)
	if !ok {
		raw = compactResult(input)
	}
	return a.managementRequest(t.Context(), ipc.Message{Type: ipc.Request, ID: "domain", Op: op, Payload: raw})
}

func domainResult(t *testing.T, a *App, op string, input any) any {
	t.Helper()
	value, err := managementDomainCall(t, a, op, input)
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	raw, err := json.Marshal(ipc.Message{Type: ipc.Response, ID: "domain", Op: op, Payload: compactResult(value)})
	if err != nil || len(raw) >= ipc.MaxMessageBytes {
		t.Fatalf("%s response size %d: %v", op, len(raw), err)
	}
	return value
}

func TestManagementCommandSaveCompleteBodyLimit(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	graph := editorTestGraph(t)
	for _, web := range []bool{false, true} {
		name, actor := "managementGraph", automation.ManagementActor
		if web {
			name, actor = "browserGraph", automation.WebActor
		}
		operation := operations.NewID(time.Now())
		raw := compactResult(commandSaveInput{Command: localcommands.Command{Name: name, Graph: graph}, Operation: operation})
		raw = fullCommandBody(t, raw)
		call := func(data json.RawMessage, accept bool) commandAcknowledgment {
			t.Helper()
			if !web {
				out, err := managementDomainCall(t, a, "commands.save", data)
				if (err == nil) != accept {
					t.Fatalf("desktop bytes=%d accepted=%v err=%v", len(data), accept, err)
				}
				if accept {
					return out.(commandAcknowledgment)
				}
				return commandAcknowledgment{}
			}
			rec := httptest.NewRecorder()
			a.commandsAPI(rec, httptest.NewRequest("POST", "/api/local-commands", bytes.NewReader(data)))
			if (rec.Code == 200) != accept {
				t.Fatalf("HTTP bytes=%d status=%d: %.300s", len(data), rec.Code, rec.Body.String())
			}
			var result commandAcknowledgment
			if accept && json.Unmarshal(rec.Body.Bytes(), &result) != nil {
				t.Fatal("invalid acknowledgment")
			}
			return result
		}
		call(append(raw, ' '), false)
		if _, err := a.Automation.Registry.Journal.Lookup(actor, a.Config.Get().NodeID, operation); !errors.Is(err, operations.ErrMissing) {
			t.Fatalf("over-budget request reserved a receipt: %v", err)
		}
		ack := call(raw, true)
		if ack.Receipt == nil || ack.Receipt.Actor != actor || ack.Receipt.State != "completed" || ack.Revision == "" || serializedJSONBytes(ack) > 4096 {
			t.Fatalf("unexpected acknowledgment %+v", ack)
		}
		again := call(raw, true)
		if again.CommandReference != ack.CommandReference {
			t.Fatal("replay changed acknowledgment")
		}
		stored := domainResult(t, a, "commands.get", map[string]string{"id": ack.ID}).(localcommands.Command)
		if stored.Revision != ack.Revision || len(stored.Graph.Nodes) != 64 || len(stored.Graph.Nodes[62].Arguments[0]) != 4000 {
			t.Fatal("incomplete graph")
		}
	}
}

func TestManagementCommandObjectRevisionAndReceipt(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	first, _ := batchDeleteCommand(t, a, "first")
	second, _ := batchDeleteCommand(t, a, "second")
	page := domainResult(t, a, "commands.list_page", map[string]int{"limit": 1}).(localcommands.DirectoryPage)
	if page.Total != 2 || page.NextOffset != 1 || page.Items[0].Graph != nil {
		t.Fatal("unexpected directory page", page)
	}
	get := func(id string) localcommands.Command {
		return domainResult(t, a, "commands.get", map[string]string{"id": id}).(localcommands.Command)
	}
	edit := func(c localcommands.Command) commandSaveInput {
		c.Description = "edit"
		return commandSaveInput{Command: c, Revision: c.Revision, Operation: operations.NewID(time.Now())}
	}
	patch := edit(get(first.ID))
	domainResult(t, a, "commands.save", edit(get(second.ID)))
	if _, err := managementDomainCall(t, a, "commands.list_page", map[string]any{"offset": 1, "revision": page.Revision}); err == nil {
		t.Fatal("accepted a stale directory page")
	}
	ack := domainResult(t, a, "commands.save", patch).(commandAcknowledgment)
	if ack.ID != first.ID || ack.Revision == first.Revision || get(ack.ID).Description != "edit" {
		t.Fatal("edit did not advance A", ack)
	}
	if _, err := managementDomainCall(t, a, "commands.save", edit(patch.Command)); err == nil {
		t.Fatal("accepted stale object revision")
	}
	invalid := patch
	invalid.Command.Description = "reused operation"
	if _, err := managementDomainCall(t, a, "commands.save", invalid); err == nil {
		t.Fatal("reused operation for a different edit")
	}
	domainResult(t, a, "commands.state", map[string]any{"ids": []string{ack.ID}})
	del := commandDeleteInput{ID: first.ID, Revision: ack.Revision, Operation: first.Operation}
	deleted := domainResult(t, a, "commands.delete", del).(commandAcknowledgment)
	current := domainResult(t, a, "commands.list_page", struct{}{}).(localcommands.DirectoryPage)
	if !deleted.Deleted || deleted.Revision != current.Revision || current.Total != 1 {
		t.Fatal("invalid deletion", deleted)
	}
	for _, item := range []struct {
		op    string
		input any
		want  commandAcknowledgment
	}{
		{"commands.save", patch, ack}, {"commands.delete", del, deleted},
	} {
		replay := domainResult(t, a, item.op, item.input).(commandAcknowledgment)
		if replay.CommandReference != item.want.CommandReference {
			t.Fatal("replay consulted newer command state", replay)
		}
		receipt, err := a.Automation.Registry.Journal.Lookup(automation.ManagementActor, a.Config.Get().NodeID, replay.Receipt.ID)
		if err != nil || receipt.State != "completed" || !bytes.Equal(receipt.Result, replay.Receipt.Result) {
			t.Fatal("durable receipt mismatch", err)
		}
	}
	if _, err := a.Commands.Get(first.ID); err == nil {
		t.Fatal("save replay recreated deleted command")
	}
}

func TestManagementCommandsBrowserPagingAndInvalidActions(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	item, _ := batchDeleteCommand(t, a, "example")
	for _, query := range []struct{ path, field string }{
		{"?page=1&limit=1", "items"}, {"?id=" + item.ID, "graph"}, {"/state?ids=" + item.ID, "runs"},
	} {
		rec := httptest.NewRecorder()
		a.commandsAPI(rec, httptest.NewRequest("GET", "/api/local-commands"+query.path, nil))
		var result map[string]any
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result[query.field] == nil {
			t.Fatal(query.path, rec.Code, rec.Body.String())
		}
	}
	for _, op := range []string{"commands.stop", "commands.stop_all", "commands.pick_script", "commands.delete"} {
		if _, err := managementDomainCall(t, a, op, map[string]string{"id": item.ID}); err == nil {
			t.Fatal("missing required identity", op)
		}
	}
}
