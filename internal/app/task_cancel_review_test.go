package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/jackgan90/Asterhand/internal/tasks"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func TestChatPlatformCancelRejectsRolledBackJobState(t *testing.T) {
	a := deliveryFixture(t)
	job := model.Job{ID: model.ID(), State: "queued", SubmittedBy: chatPlatformActor}
	if err := a.Store.Put("job", job.ID, job); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(a.Config.Home, "asterhand.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER fail_cancel BEFORE INSERT ON events BEGIN SELECT RAISE(ABORT, 'fixture cancel rollback'); END`); err != nil {
		t.Fatal(err)
	}
	tentative, err := a.Engine.CancelAs(job.ID, chatPlatformActor)
	if err == nil || tentative.State != "cancelled" {
		t.Fatalf("expected a rolled-back cancellation: %+v, %v", tentative, err)
	}
	value, err := a.chatTaskCancel(context.Background(), workspace.PlatformArgs{"kind": "job", "task_id": job.ID})
	if err == nil || value != nil {
		t.Fatalf("rolled-back cancel reported success: %v, %v", value, err)
	}
	var persisted model.Job
	if err := a.Store.Get("job", job.ID, &persisted); err != nil || persisted.State != "queued" {
		t.Fatalf("saved state changed: %+v, %v", persisted, err)
	}
}

func TestPublicTaskCancelSerializesWithFirstChatOutboxPublication(t *testing.T) {
	for _, entry := range []string{"web", "automation"} {
		for _, published := range []bool{false, true} {
			name := entry + "/cancel-first"
			if published {
				name = entry + "/publish-first"
			}
			t.Run(name, func(t *testing.T) { testPublicTaskCancelPublication(t, entry, published) })
		}
	}
}

func TestPublicTaskCancelRequiresActualOutboxScope(t *testing.T) {
	origin := newNode(t, &fakeExecutor{})
	remote := newNode(t, &fakeExecutor{})
	const redirected = "redirected"
	cfg := remote.cfg.Get()
	cfg.Projects = []config.Project{{ID: redirected, Name: redirected, Root: remote.root}}
	if err := remote.cfg.Save(cfg); err != nil {
		t.Fatal(err)
	}
	peer := pairNodes(t, origin, remote)
	a := origin.app
	a.Engine.SubmitRemote = func(j model.Job, input tasks.Submission) (model.Outbox, error) {
		input.Target, input.Project = peer.ID, redirected
		return a.submit(j, input)
	}
	cookie, csrf := loginTestSession(t, a)
	request := model.Request{
		RequestID: model.ID(), ProjectID: "workspace", Goal: "route this web task",
		StartBefore: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}
	req := httptest.NewRequest(http.MethodPost, "/api/jobs", bytes.NewReader(compactResult(request)))
	req.Host = a.Address()
	req.Header.Set("Origin", "http://"+a.Address())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Asterhand-CSRF", csrf)
	req.AddCookie(cookie)
	res := httptest.NewRecorder()
	a.local(res, req)
	var job model.Job
	if err := json.NewDecoder(res.Body).Decode(&job); res.Code != http.StatusAccepted || err != nil || job.ID == "" {
		t.Fatalf("Web route submission = %d, job %s, decode error %v", res.Code, job.ID, err)
	}
	await(t, "redirected outbox publication", func() bool {
		var outbox model.Outbox
		return a.Store.Get("outbox", job.ID, &outbox) == nil && outbox.PeerID == peer.ID && outbox.Request.ProjectID == redirected
	})
	ref := automation.TaskRef{Kind: "job", ID: job.ID, Target: origin.cfg.Get().NodeID, Project: "workspace"}
	originalScope := projectScope(ref.Target, ref.Project)
	roles := []string{"execute"}
	_, originalToken := grantTestAutomation(t, a, roles, map[string][]string{"projects": {originalScope}})
	reply := testAutomationCall(a, originalToken, "tasks_cancel", operations.NewID(time.Now()), ref)
	if reply.Error == nil || reply.Error.Code != "forbidden" {
		t.Fatalf("cancel using original project scope = %+v", reply)
	}
	if outbox := readOutbox(t, a, job.ID); outbox.Cancel || outbox.CancelledBy != "" {
		t.Fatalf("denied cancel changed redirected outbox: %+v", outbox)
	}
	_, bothToken := grantTestAutomation(t, a, roles, map[string][]string{"projects": {originalScope, projectScope(peer.ID, redirected)}})
	reply = testAutomationCall(a, bothToken, "tasks_cancel", operations.NewID(time.Now()), ref)
	if reply.Error != nil || !readOutbox(t, a, job.ID).Cancel {
		t.Fatalf("cancel with both project scopes = %+v", reply)
	}
}

func testPublicTaskCancelPublication(t *testing.T, entry string, published bool) {
	t.Helper()
	n := newNode(t, &fakeExecutor{})
	a := n.app
	atBoundary, resume := make(chan error, 1), make(chan struct{})
	defer close(resume)
	a.Engine.SubmitRemote = func(j model.Job, input tasks.Submission) (model.Outbox, error) {
		if !published {
			atBoundary <- nil
			<-resume
			return a.submit(j, input)
		}
		o, err := a.submit(j, input)
		atBoundary <- err
		<-resume
		return o, err
	}
	node := n.cfg.Get().NodeID
	task := platformAppCall(t, a, "node_task_submit", "", workspace.PlatformArgs{
		"target_node_id": node, "project_id": "workspace", "goal": "cancel route fixture",
	})
	id := task["task_id"].(string)
	select {
	case err := <-atBoundary:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("route did not reach outbox publication")
	}
	cancelThroughPublicAPI(t, a, entry, node, id)
	var route model.Job
	if err := a.Store.Get("job", id, &route); err != nil || route.State != "cancel_requested" {
		t.Fatalf("route is not cancelled: %+v, %v", route, err)
	}
	if published {
		if o := readOutbox(t, a, id); !o.Cancel {
			t.Fatalf("published outbox lost cancellation: %+v", o)
		}
	} else {
		// Simulate the late callback while the original one stays paused.
		route.State = "running"
		if _, err := a.submit(route, tasks.Submission{Goal: "cancel route fixture"}); chatDomainErrorCode(err) != "conflict" {
			t.Fatalf("late publication was not rejected: %v", err)
		}
		var o model.Outbox
		if err := a.Store.Get("outbox", id, &o); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("outbox escaped cancellation: %+v, %v", o, err)
		}
	}
}

func cancelThroughPublicAPI(t *testing.T, a *App, entry, node, id string) {
	t.Helper()
	if entry == "automation" {
		_, token := grantTestAutomation(t, a, []string{"execute"}, map[string][]string{"projects": {node + ":workspace"}})
		reply := testAutomationCall(a, token, "tasks_cancel", operations.NewID(time.Now()),
			automation.TaskRef{Kind: "job", ID: id, Target: node, Project: "workspace"})
		if reply.Error != nil {
			t.Fatal(reply.Error)
		}
		return
	}
	cookie, csrf := loginTestSession(t, a)
	req := httptest.NewRequest(http.MethodPost, "/api/jobs/"+id+"/cancel", nil)
	req.Host = a.Address()
	req.Header.Set("Origin", "http://"+a.Address())
	req.Header.Set("X-Asterhand-CSRF", csrf)
	req.AddCookie(cookie)
	res := httptest.NewRecorder()
	a.local(res, req)
	if res.Code != http.StatusAccepted {
		t.Fatalf("Web cancellation = %d %s", res.Code, res.Body)
	}
}
