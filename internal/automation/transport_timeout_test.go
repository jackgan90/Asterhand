package automation

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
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
