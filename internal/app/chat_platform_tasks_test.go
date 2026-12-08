package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/peer"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/jackgan90/Asterhand/internal/tasks"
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

func TestChatPlatformPairedProjectDirectionAndRevocation(t *testing.T) {
	a := newNode(t, &fakeExecutor{})
	f := &fakeExecutor{started: make(chan struct{}), gate: make(chan struct{}), filename: "platform.txt"}
	b := newNode(t, f)
	for _, setup := range []struct {
		n  *testNode
		id string
	}{{a, "a-only"}, {b, "b-only"}} {
		c := setup.n.cfg.Get()
		c.Projects = []config.Project{{ID: setup.id, Name: setup.id, Root: setup.n.root}}
		if err := setup.n.cfg.Save(c); err != nil {
			t.Fatal(err)
		}
	}
	paired := pairNodes(t, a, b)
	reverse, err := b.app.Peers.Get(a.cfg.Get().NodeID)
	if err != nil {
		t.Fatal(err)
	}
	assertChatRemoteProjects(t, a.app, paired.ID, "b-only")
	assertChatRemoteProjects(t, b.app, reverse.ID, "a-only")

	out := platformAppCall(t, a.app, "node_task_submit", "", workspace.PlatformArgs{
		"target_node_id": paired.ID, "project_id": "b-only", "goal": "fixture task",
	})
	id := out["task_id"].(string)
	await(t, "route complete and remote still running", func() bool {
		var route model.Job
		var delivery model.Outbox
		return a.app.Store.Get("job", id, &route) == nil && route.State == "succeeded" &&
			a.app.Store.Get("outbox", id, &delivery) == nil && delivery.Job != nil && delivery.Job.State == "running"
	})
	observed := platformAppCall(t, a.app, "node_task_status", "get", workspace.PlatformArgs{"task_id": id, "kind": "auto", "part": "summary"})
	if observed["route_state"] != "succeeded" || observed["effective_state"] != "running" {
		t.Fatal(observed)
	}
	close(f.gate)

	p, err := b.app.Peers.Get(a.cfg.Get().NodeID)
	if err != nil {
		t.Fatal(err)
	}
	p.Projects = nil
	if err := b.app.Peers.Save(p); err != nil {
		t.Fatal(err)
	}
	var remote struct {
		Projects []config.Project `json:"projects"`
	}
	if err := peer.Call(context.Background(), paired, "GET", "/v1/info", nil, &remote); err != nil {
		t.Fatal(err)
	}
	if remote.Projects == nil || len(remote.Projects) != 0 {
		t.Fatalf("unauthorized projects: %+v", remote)
	}
	assertChatRemoteProjects(t, a.app, paired.ID, "")
	paired.Revoked = true
	if err := a.app.Peers.Save(paired); err != nil {
		t.Fatal(err)
	}
	list := platformAppCall(t, a.app, "nodes_list", "", workspace.PlatformArgs{"limit": float64(25), "refresh": true})
	if len(list["items"].([]map[string]any)) != 1 {
		t.Fatalf("revoked peer visible: %v", list)
	}
	_, err = (&chatPlatformBridge{app: a.app}).Call(context.Background(), workspace.PlatformRequest{
		Tool: "node_task_submit", Args: workspace.PlatformArgs{"target_node_id": paired.ID, "project_id": "b-only", "goal": "revoked"},
	})
	if workspace.Code(err) != "authorization_revoked" {
		t.Fatal(err)
	}
}

func assertChatRemoteProjects(t *testing.T, a *App, node, want string) {
	t.Helper()
	list := platformAppCall(t, a, "nodes_list", "", workspace.PlatformArgs{"limit": float64(25), "refresh": true})
	for _, item := range list["items"].([]map[string]any) {
		if item["node_id"] != node {
			continue
		}
		projects := item["projects"].([]config.Project)
		if item["projects_known"] != true || item["online"] != true ||
			want == "" && len(projects) != 0 || want != "" && (len(projects) != 1 || projects[0].ID != want) {
			t.Fatalf("remote authorization: %v", item)
		}
		return
	}
	t.Fatalf("paired node absent: %v", list)
}

func TestChatPlatformCancelAndOutboxPublicationShareBoundary(t *testing.T) {
	a := deliveryFixture(t)
	local := a.Config.Get().NodeID
	for _, first := range []bool{false, true} {
		j := model.Job{ID: model.ID(), Attempt: model.ID(), State: "running", SubmittedBy: chatPlatformActor,
			Request: model.Request{Mode: "route", Target: local, ProjectID: "workspace", TargetExplicit: true, StartBefore: time.Now().Add(time.Hour).Format(time.RFC3339Nano)}}
		if err := a.Store.Put("job", j.ID, j); err != nil {
			t.Fatal(err)
		}
		input := tasks.Submission{Goal: "fixture"}
		if first {
			if _, err := a.submit(j, input); err != nil {
				t.Fatal(err)
			}
		}
		r := platformAppCall(t, a, "node_task_status", "cancel", workspace.PlatformArgs{"kind": "auto", "task_id": j.ID})
		if r["cancel_requested"] != true {
			t.Fatal(r)
		}
		// j is the route callback's captured running attempt, from before its
		// last context check. Cancel must win against its late publication.
		o, err := a.submit(j, input)
		if first {
			if err != nil || !o.Cancel || o.CancelledBy != chatPlatformActor {
				t.Fatalf("existing outbox: %+v %v", o, err)
			}
		} else {
			if chatDomainErrorCode(err) != "conflict" {
				t.Fatal(err)
			}
			if err := a.Store.Get("outbox", j.ID, &o); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("late publication: %+v %v", o, err)
			}
		}
	}
}

func TestChatPlatformReconcilePreservesSequenceAndCancel(t *testing.T) {
	a := deliveryFixture(t)
	o := saveOutbox(t, a, a.Config.Get().NodeID, false)
	before, err := a.reconcileOutboxState(context.Background(), o.ID)
	if err != nil || before.Job != nil || before.State != "pending" {
		t.Fatalf("%+v %v", before, err)
	}
	j := model.Job{ID: model.ID(), State: "running", Seq: 30}
	if err := a.Store.Put("job", j.ID, j); err != nil {
		t.Fatal(err)
	}
	o.Job, o.State = &j, "delivered"
	if err := a.Store.Put("outbox", o.ID, o); err != nil {
		t.Fatal(err)
	}
	if err := a.cancelOutbox(o.ID, chatPlatformActor); err != nil {
		t.Fatal(err)
	}
	old := j
	old.Seq = 20
	o.Job = &old
	current, err := a.mergeOutboxState(o)
	if err != nil || current.Job.Seq != 30 || !current.Cancel || current.CancelledBy != chatPlatformActor {
		t.Fatalf("%+v %v", current, err)
	}
	o.Job, o.State = nil, "delivery_unknown"
	current, err = a.mergeOutboxState(o)
	if err != nil || current.Job.Seq != 30 || current.State != "delivered" {
		t.Fatalf("%+v %v", current, err)
	}
	current, err = a.reconcileOutboxState(context.Background(), o.ID)
	if err != nil || current.Job.Seq != 30 || !current.Cancel || current.CancelledBy != chatPlatformActor {
		t.Fatalf("%+v %v", current, err)
	}
}

func TestChatPlatformTaskTextUsesDeliveredUTF8Cursor(t *testing.T) {
	original := strings.Repeat("<&\n\x00😀", 12000)
	ref := chatTaskReference{route: &model.Job{ID: "task", Seq: 4, State: "succeeded", Result: original}}
	args := workspace.PlatformArgs{"task_id": "task", "kind": "auto", "part": "result"}
	var got strings.Builder
	for pages := 0; ; pages++ {
		if pages > 100 {
			t.Fatal("cursor did not advance")
		}
		result, err := chatTaskPart(ref, args, chatTaskSummary(ref))
		if err != nil || !workspace.PlatformJSONFits(result) {
			t.Fatalf("page %d: %v", pages, err)
		}
		page := result.(map[string]any)
		if int64(got.Len()) != page["offset"] {
			t.Fatalf("unexpected offset %v", page["offset"])
		}
		got.WriteString(page["text"].(string))
		if page["complete"] == true {
			break
		}
		args["cursor"] = page["next_cursor"]
	}
	if got.String() != original {
		t.Fatal("task text was lost or duplicated")
	}
}

func TestChatPlatformPeerAnswerStatusIsStructured(t *testing.T) {
	a := newNode(t, &fakeExecutor{})
	b := newNode(t, &fakeExecutor{})
	p := pairNodes(t, a, b)
	j := model.Job{ID: model.ID(), Origin: a.cfg.Get().NodeID, Attempt: "attempt", State: "waiting_input",
		Interaction: &model.Interaction{ID: "confirm", Attempt: "attempt", Kind: "confirmation", State: "pending"}}
	if err := b.app.Store.Put("job", j.ID, j); err != nil {
		t.Fatal(err)
	}
	err := peer.Call(context.Background(), p, http.MethodPost, "/v1/jobs/"+url.PathEscape(j.ID)+"/answer",
		remoteAnswerInput{InteractionID: "confirm", Attempt: "attempt", AnswerID: "chat_1_fixture", Answer: "approve"}, nil)
	var rejection *peer.AnswerRejection
	if !errors.As(err, &rejection) || rejection.Code != "human_required" {
		t.Fatal(err)
	}
	o := saveOutbox(t, a.app, p.ID, false)
	o.Job, o.State = &j, "delivered"
	if err := a.app.Store.Put("outbox", o.ID, o); err != nil {
		t.Fatal(err)
	}
	pending, err := a.app.queueRemoteAnswer(o, remoteAnswerInput{InteractionID: "confirm", Attempt: "attempt", AnswerID: "chat_2_fixture", Answer: "approve"}, chatPlatformActor)
	if err != nil {
		t.Fatal(err)
	}
	await(t, "answer rejection", func() bool {
		return a.app.Store.Get("answer-outbox", pending.ID, &pending) == nil && pending.State == "rejected"
	})
	if pending.Error != "human_required" {
		t.Fatal(pending)
	}
	var input remoteAnswerInput
	if err := json.Unmarshal(pending.Body, &input); err != nil || input.AnswerID != "chat_2_fixture" {
		t.Fatal(input, err)
	}
}
