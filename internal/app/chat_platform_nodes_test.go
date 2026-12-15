package app

import (
	"context"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func platformAppCall(t *testing.T, a *App, tool, action string, args workspace.PlatformArgs) map[string]any {
	t.Helper()
	result, err := (&chatPlatformBridge{app: a}).Call(context.Background(), workspace.PlatformRequest{
		Tool: tool, Action: action, OperationID: "chat_" + model.ID(), Started: time.Now(), Args: args,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != workspace.PlatformCommitted || !workspace.PlatformJSONFits(result.Value) {
		t.Fatalf("%+v", result)
	}
	return result.Value.(map[string]any)
}

func TestChatNodesListAfterJobRetirement(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	remote := pairNodes(t, a, b)
	first := platformAppCall(t, a.app, "nodes_list", "", workspace.PlatformArgs{"limit": float64(1)})
	items := first["items"].([]map[string]any)
	if len(items) != 1 || items[0]["node_id"] != a.cfg.Get().NodeID || first["next_cursor"] == nil {
		t.Fatal(first)
	}
	args := workspace.PlatformArgs{"limit": float64(1), "cursor": first["next_cursor"], "refresh": true}
	second := platformAppCall(t, a.app, "nodes_list", "", args)
	items = second["items"].([]map[string]any)
	if len(items) != 1 || items[0]["node_id"] != remote.ID || items[0]["online"] != true || items[0]["cached"] != false || items[0]["allow_chat"] != true || items[0]["allow_execute"] != false {
		t.Fatal(second)
	}
	args["refresh"] = false
	cached := platformAppCall(t, a.app, "nodes_list", "", args)["items"].([]map[string]any)
	if len(cached) != 1 || cached[0]["online"] != "unknown" || cached[0]["cached"] != true || cached[0]["allow_chat"] != true || cached[0]["allow_execute"] != false {
		t.Fatal(cached)
	}
	if err := a.app.Peers.Permissions(remote.ID, remote.Revision, false, false, true); err != nil {
		t.Fatal(err)
	}
	if revoked := platformAppCall(t, a.app, "nodes_list", "", args); len(revoked["items"].([]map[string]any)) != 0 {
		t.Fatal(revoked)
	}
}

func TestRetiredChatTaskToolsRejected(t *testing.T) {
	bridge := &chatPlatformBridge{app: deliveryFixture(t)}
	for _, tool := range []string{"node_task_submit", "node_task_status"} {
		result, err := bridge.Call(context.Background(), workspace.PlatformRequest{Tool: tool})
		if err == nil || result.Outcome != workspace.PlatformFailed {
			t.Fatalf("retired tool %s: %+v, %v", tool, result, err)
		}
	}
}
