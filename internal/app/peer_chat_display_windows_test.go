//go:build windows

package app

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func TestAutomationNodeChatReconcileIncludesOnlyCurrentTurnToolUpdates(t *testing.T) {
	left, right := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	a, b := left.app, right.app
	root := t.TempDir()
	files, err := workspace.Open(filepath.Join(root, "files"), filepath.Join(root, "versions"), "private-workspace")
	if err != nil {
		t.Fatal(err)
	}
	if err = files.Configure(true, "policy"); err != nil {
		t.Fatal(err)
	}
	_ = b.Chat.Close()
	rt := &alternateWorkspaceRuntime{files: files}
	b.Chat = conversation.New(b.Config.Get().NodeID, b.Store, rt)
	b.Chat.Start()
	target := pairNodes(t, left, right).ID
	changeIncoming(t, b, a, true, true)
	_, token := grantTestAutomation(t, a, []string{"read"}, map[string][]string{"conversations": {"*"}, "node": {target}})
	op := model.ID()
	reply, err := a.sendNodeChat(t.Context(), target, "", op, "check the site")
	if err != nil {
		t.Fatal(err)
	}
	await(t, "remote submission", func() bool { return rt.sends.Load() == 1 })
	scope := workspace.Scope{Conversation: reply.Conversation.ID, Turn: reply.Turn.ID, Policy: "policy"}
	if err = files.AcquireTurnScope(scope); err != nil {
		t.Fatal(err)
	}
	defer files.ReleaseTurn(scope.Turn, true)
	call, err := files.Register(workspace.Register{ID: model.ID(), Batch: model.ID(), Scope: scope,
		Tool: "web_fetch", Summary: "news.example/private-path", InputFingerprint: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	query := nodeChatReadInput{Target: target, Action: "reconcile", Conversation: scope.Conversation, Operation: op}
	for i := range 2 {
		result := testAutomationCall(a, token, "node_chat_read", "", query)
		if result.Error != nil {
			t.Fatal(result.Error)
		}
		raw := compactResult(result.Data)
		var body struct{ Activities *wire.ToolActivityPage }
		if err := json.Unmarshal(raw, &body); err != nil || body.Activities == nil || strings.Contains(string(raw), "private-") {
			t.Fatalf("expected a safe activity page: %s (%v)", raw, err)
		}
		page := body.Activities
		if len(page.Items) != 1-i || page.Next != call.Sequence {
			t.Fatalf("wrong incremental page: %+v", page)
		}
		if i == 0 {
			item := page.Items[0]
			if item.ID != call.ID || item.Tool != call.Tool || item.Turn != scope.Turn || item.Summary != "" {
				t.Fatalf("wrong activity: %+v", item)
			}
		}
		query.Offset = int(page.Next)
	}
	for _, action := range []string{"activities", "approve_tool", "pending_approvals"} {
		if peerAction(conversation.Request{Action: action}) {
			t.Errorf("standalone %s should stay local", action)
		}
	}
}
