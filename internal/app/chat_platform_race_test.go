package app

import (
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/jackgan90/Asterhand/internal/tasks"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func TestChatPlatformLateRouteCallbackCannotPublishAfterCancel(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	a := n.app
	started, release := make(chan model.Job, 1), make(chan struct{})
	finished := make(chan error, 1)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	a.Engine.SubmitRemote = func(j model.Job, input tasks.Submission) (model.Outbox, error) {
		started <- j
		<-release
		o, err := a.submit(j, input)
		finished <- err
		return o, err
	}
	task := platformAppCall(t, a, "node_task_submit", "", workspace.PlatformArgs{"target_node_id": n.cfg.Get().NodeID, "project_id": "workspace", "goal": "fixture callback"})
	id := task["task_id"].(string)
	select {
	case running := <-started:
		if running.ID != id || running.State != "running" || running.Attempt == "" {
			t.Fatal(running)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("route callback did not start")
	}
	cancelled := platformAppCall(t, a, "node_task_status", "cancel", workspace.PlatformArgs{"task_id": id, "kind": "auto"})
	if cancelled["route_state"] != "cancel_requested" {
		t.Fatal(cancelled)
	}
	close(release)
	select {
	case err := <-finished:
		if chatDomainErrorCode(err) != "conflict" {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("callback did not exit")
	}
	var o model.Outbox
	if err := a.Store.Get("outbox", id, &o); err != store.ErrNotFound {
		t.Fatalf("unexpected outbox: %+v %v", o, err)
	}
}
