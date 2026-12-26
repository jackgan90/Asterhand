package workspace

import (
	"context"
	"testing"

	"github.com/jackgan90/Asterhand/internal/workspace/transport"
)

type chatResultsFixture struct {
	reads  int
	revoke func()
}

func (*chatResultsFixture) Capabilities() PlatformCapabilities { return PlatformCapabilities{} }
func (*chatResultsFixture) Call(context.Context, PlatformRequest) (PlatformResult, error) {
	panic("unexpected tool call")
}
func (f *chatResultsFixture) RecentChatResults(id string) ([]string, error) {
	f.reads++
	if f.revoke != nil {
		f.revoke()
	}
	return []string{id}, nil
}

func TestBackgroundResultsBoundToActiveChat(t *testing.T) {
	scope := Scope{Source: "paired-node", Grant: "current-grant", Conversation: "chat-example-0001", Turn: "turn-example-0001"}
	reader := &chatResultsFixture{}
	allowed := true
	s := &Service{scope: scope, turn: scope.Turn, enabled: true, platformBridge: reader}
	s.SetTurnPolicy(func(source, grant string) (bool, bool) {
		return allowed && source == scope.Source && grant == scope.Grant, false
	})
	tr := transport.NewDirectTransport(bridgeServiceAdapter{s: s})
	request := bridgeRequest{Action: "chat/results", Conversation: scope.Conversation, Run: scope.Turn}
	read := func(req bridgeRequest) error {
		got, err := tr.Call(t.Context(), req)
		if err == nil && got.([]string)[0] != scope.Conversation {
			t.Fatalf("wrong result %+v", got)
		}
		return err
	}
	if err := read(request); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"conversation", "turn"} {
		bad := request
		if field == "turn" {
			bad.Run = "different-turn"
		} else {
			bad.Conversation = "different-chat"
		}
		if err := read(bad); err == nil {
			t.Fatal("access outside active scope", field)
		}
	}
	if reader.reads != 1 {
		t.Fatal("read before authorization")
	}
	reader.revoke = func() { allowed = false }
	if err := read(request); err == nil {
		t.Fatal("revoked during read")
	}
	if err := read(request); err == nil || reader.reads != 2 {
		t.Fatal("read after revocation")
	}
	allowed = true
	s.turnCancelled = true
	if err := read(request); err == nil || reader.reads != 2 {
		t.Fatal("read after cancellation")
	}
}
