package automation

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestOperationTimeoutsAlignWithMediaChatBudget(t *testing.T) {
	if got := operationWriteTimeout("nodes_list", json.RawMessage(`{}`)); got != defaultWriteTimeout {
		t.Fatalf("nodes_list write timeout = %s, want %s", got, defaultWriteTimeout)
	}
	if got := operationClientTimeout("nodes_list", json.RawMessage(`{}`)); got != defaultClientTimeout {
		t.Fatalf("nodes_list client timeout = %s, want %s", got, defaultClientTimeout)
	}
	if got := operationWriteTimeout("node_chat_send", json.RawMessage(`{"text":"hello"}`)); got != defaultWriteTimeout {
		t.Fatalf("text-only node_chat_send write timeout = %s, want %s", got, defaultWriteTimeout)
	}

	for _, op := range []string{"node_chat_send", "conversations_send"} {
		args := json.RawMessage(`{"image_ids":["a","b","c","d"]}`)
		wantWrite := wire.ChatTimeout("enqueue", 4) + 15*time.Second
		if got := operationWriteTimeout(op, args); got != wantWrite {
			t.Fatalf("%s(4 images) write timeout = %s, want %s", op, got, wantWrite)
		}
		if got := operationClientTimeout(op, args); got != wantWrite+5*time.Second {
			t.Fatalf("%s(4 images) client timeout = %s, want %s", op, got, wantWrite+5*time.Second)
		}
	}

	readArgs := json.RawMessage(`{"action":"image_read"}`)
	wantRead := wire.ChatTimeout("image_read", 0)
	if got := operationWriteTimeout("node_chat_read", readArgs); got != wantRead {
		t.Fatalf("image_read write timeout = %s, want %s", got, wantRead)
	}
	if got := operationClientTimeout("node_chat_read", readArgs); got != wantRead+5*time.Second {
		t.Fatalf("image_read client timeout = %s, want %s", got, wantRead+5*time.Second)
	}
}

func TestDeclarativeDefinitionMetadataDispatch(t *testing.T) {
	r := NewRegistry("node", "inst", nil)
	reconciled := false
	dataSchema := map[string]any{"type": "object", "properties": map[string]any{"ok": map[string]any{"type": "boolean"}}}
	Register(r, Definition{
		Name:          "custom_dynamic_op",
		Description:   "Test op",
		Role:          "execute",
		Write:         true,
		ScopeFamily:   ScopeWorkers,
		DataSchema:    dataSchema,
		TimeoutPolicy: MediaSendTimeoutPolicy,
		Reconciler: func(_ context.Context, rec operations.Receipt) (operations.Receipt, error) {
			reconciled = true
			rec.State = "completed"
			rec.Accepted = true
			return rec, nil
		},
		TextProjector: func(op string, _ Response) string { return "custom:" + op },
	}, nil, nil, func(_ context.Context, _ Call, _ Empty) (Outcome, error) {
		return Outcome{Data: map[string]bool{"ok": true}, Accepted: true}, nil
	})

	def, ok := r.Definition("custom_dynamic_op")
	if !ok {
		t.Fatal("missing registered definition")
	}
	if def.EffectiveScopeFamily() != ScopeWorkers {
		t.Fatalf("ScopeFamily = %q, want %q", def.EffectiveScopeFamily(), ScopeWorkers)
	}
	if props, _ := def.OutputSchema["properties"].(map[string]any); props["data"] == nil {
		t.Fatalf("expected DataSchema injected into OutputSchema: %+v", def.OutputSchema)
	}
	args := json.RawMessage(`{"attachment_ids":["a","b"]}`)
	wantTimeout := wire.ChatTimeout("enqueue", 2) + 15*time.Second
	if got := r.WriteTimeout("custom_dynamic_op", args); got != wantTimeout {
		t.Fatalf("WriteTimeout = %s, want %s", got, wantTimeout)
	}
	if got := r.WriteTimeout("custom_dynamic_op", json.RawMessage(`{}`)); got != defaultWriteTimeout {
		t.Fatalf("default WriteTimeout = %s, want %s", got, defaultWriteTimeout)
	}
	outRec, err := r.ReconcileReceipt(context.Background(), operations.Receipt{Identity: operations.Identity{Name: "custom_dynamic_op"}, State: "unknown"})
	if err != nil || !reconciled || outRec.State != "completed" {
		t.Fatalf("ReconcileReceipt = (%+v, %v), reconciled=%v", outRec, err, reconciled)
	}
	if res := mcpResultWithProjector("custom_dynamic_op", Response{}, def.TextProjector); len(res.Content) != 1 || res.Content[0].(*mcp.TextContent).Text != "custom:custom_dynamic_op" {
		t.Fatalf("unexpected custom text projector output: %+v", res.Content)
	}
}
