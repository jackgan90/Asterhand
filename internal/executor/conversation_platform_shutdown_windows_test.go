//go:build windows

package executor

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func TestConversationCloseDrainsPlatformAfterGatewayCleanupTimeout(t *testing.T) {
	r, _ := startupFixture(t)
	files, err := r.Workspace()
	if err != nil {
		t.Fatal(err)
	}
	scope := workspace.Scope{Turn: model.ID(), Conversation: model.ID(), Policy: "platform-fixture"}
	if err := files.Configure(true, scope.Policy); err != nil {
		t.Fatal(err)
	}
	if err := files.AcquireTurnScope(scope); err != nil {
		t.Fatal(err)
	}
	id, batch := model.ID(), model.ID()
	digest := model.Digest([]byte(`["nodes_list",{"limit":25,"refresh":false}]`))
	if _, err := files.Register(workspace.Register{ID: id, Batch: batch, Scope: scope, Tool: "nodes_list", InputFingerprint: digest}); err != nil {
		t.Fatal(err)
	}
	if err := files.SealBatch(workspace.SealBatch{Batch: batch, Scope: scope, Items: []workspace.SealItem{{ID: id, Tool: "nodes_list", Fingerprint: digest, PlatformDigest: digest}}}); err != nil {
		t.Fatal(err)
	}
	enter, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	files.SetEndHook(func(call, stage string) {
		if call == id && stage == "platform_before_publish" {
			close(enter)
			<-release
		}
	})
	prepared := make(chan error, 1)
	go func() { _, err := files.Acquire(context.Background(), id, digest); prepared <- err }()
	select {
	case <-enter:
	case <-time.After(time.Second):
		t.Fatal("platform preparation did not enter")
	}
	settled := make(chan struct{})
	defer close(settled)
	r.process = startupProcess(func() {})
	r.process.settled = settled
	done := make(chan error, 1)
	go func() { done <- r.Close() }()
	<-r.process.done
	select {
	case err := <-done:
		t.Fatalf("runtime returned ahead of platform drain: %v", err)
	case <-time.After(5300 * time.Millisecond):
	}
	unblock()
	if err := <-prepared; workspace.Code(err) != "runtime_stopped" {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		var public *conversation.Error
		if !errors.As(err, &public) || public.Code != "cleanup_pending" {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("platform preparation did not release runtime shutdown")
	}
	op, err := files.Operation(id)
	if err != nil || op.State != "cancelled" {
		t.Fatalf("%+v %v", op, err)
	}
}
