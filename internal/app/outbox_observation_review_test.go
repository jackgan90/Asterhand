package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func TestOutboxRetainsCancelDeliveryErrorForKnownRemoteJob(t *testing.T) {
	a := deliveryFixture(t)
	remote := deliveryFixture(t)
	server := httptest.NewServer(http.NotFoundHandler())
	endpoint := "https://" + server.Listener.Addr().String()
	server.Close()
	p := model.Peer{ID: remote.Config.Get().NodeID, Endpoint: endpoint, Certificate: remote.Peers.Certificate}
	if err := a.Peers.Save(p); err != nil {
		t.Fatal(err)
	}
	o := saveOutbox(t, a, p.ID, false)
	o.State, o.Updated = "delivered", "2020-01-01T00:00:00Z"
	o.Job = &model.Job{ID: model.ID(), State: "running", Seq: 4}
	if err := a.Store.Put("outbox", o.ID, o); err != nil {
		t.Fatal(err)
	}
	if err := a.cancelOutbox(o.ID, chatPlatformActor); err != nil {
		t.Fatal(err)
	}
	a.refreshOutbox(context.Background(), readOutbox(t, a, o.ID))
	after := readOutbox(t, a, o.ID)
	if after.State != "delivered" || after.Job == nil || after.Job.ID != o.Job.ID ||
		after.Job.Seq != o.Job.Seq || !after.Cancel || after.CancelledBy != chatPlatformActor ||
		after.Error == "" || after.ErrorKey == "" || len(after.ErrorArgs) == 0 || after.Updated == o.Updated {
		t.Fatalf("failed cancel delivery was lost: %+v", after)
	}
	out := platformAppCall(t, a, "node_task_status", "get", workspace.PlatformArgs{"task_id": o.ID, "kind": "outbox"})
	if out["delivery_error"] != after.Error || out["effective_state"] != o.Job.State {
		t.Fatalf("delivery error or effective state hidden: %v", out)
	}
}
