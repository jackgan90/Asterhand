//go:build windows

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type shutdownPlatformFixture struct {
	entered, cancelled, release chan struct{}
	storeUse                    func() error
}

func (*shutdownPlatformFixture) Capabilities() workspace.PlatformCapabilities {
	return workspace.PlatformCapabilities{Nodes: true}
}

func (b *shutdownPlatformFixture) Call(ctx context.Context, _ workspace.PlatformRequest) (workspace.PlatformResult, error) {
	close(b.entered)
	<-ctx.Done()
	close(b.cancelled)
	<-b.release
	err := b.storeUse()
	return workspace.PlatformResult{Outcome: workspace.PlatformCommitted, Value: map[string]any{"items": []any{}}}, err
}

func TestChatPlatformAppCloseKeepsStoreOpenAfterDrainTimeout(t *testing.T) {
	a := deliveryFixture(t)
	files, err := a.chatRuntime.Workspace()
	if err != nil {
		t.Fatal(err)
	}
	scope := workspace.Scope{Turn: model.ID(), Conversation: model.ID(), Policy: "platform-shutdown"}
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
	if _, err := files.Acquire(context.Background(), id, digest); err != nil {
		t.Fatal(err)
	}
	fixture := &shutdownPlatformFixture{entered: make(chan struct{}), cancelled: make(chan struct{}), release: make(chan struct{}),
		storeUse: func() error { return a.Store.Put("fixture", "late", map[string]string{"state": "committed"}) }}
	files.ConfigurePlatformBridge(fixture)
	var released sync.Once
	release := func() { released.Do(func() { close(fixture.release) }) }
	defer release()
	transport, err := workspace.Serve(files)
	if err != nil {
		t.Fatal(err)
	}
	defer transport.Close()
	called := make(chan error, 1)
	go func() { called <- sendShutdownPlatformFixture(transport, scope, id, digest) }()
	select {
	case <-fixture.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("platform call never entered")
	}
	closed := make(chan error, 1)
	func() {
		// Hold RequestStop's first lock so the platform signal must come
		// before the normal application shutdown sequence.
		a.shutdown.mu.Lock()
		defer a.shutdown.mu.Unlock()
		go func() { closed <- a.Close() }()
		select {
		case <-fixture.cancelled:
		case <-time.After(5 * time.Second):
			t.Fatal("close did not signal platform before RequestStop")
		}
	}()
	select {
	case err := <-closed:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(28 * time.Second):
		t.Fatal("App.Close did not return after its bounded drain")
	}
	if err := a.Store.Put("fixture", "during", true); err != nil {
		t.Fatalf("store closed too early: %v", err)
	}
	release()
	if err := <-called; err != nil {
		t.Fatal(err)
	}
	await(t, "deferred Store.Close", func() bool {
		var value bool
		return a.Store.Get("fixture", "during", &value) != nil
	})
	if err := a.Close(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func sendShutdownPlatformFixture(bridge *workspace.Transport, scope workspace.Scope, id, digest string) error {
	body, _ := json.Marshal(map[string]any{"action": "platform/call", "id": id, "run": scope.Turn, "conversation": scope.Conversation,
		"tool": "nodes_list", "platform_action": "", "platform_digest": digest, "platform_args": map[string]any{}})
	req, err := http.NewRequest("POST", bridge.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+bridge.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var reply struct{ Error string }
	if err := json.NewDecoder(res.Body).Decode(&reply); err != nil {
		return err
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	return nil
}
