package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/peer"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func TestChatPlatformAnswerRetriesSameIDOn500AndLostResponse(t *testing.T) {
	a, b := deliveryFixture(t), deliveryFixture(t)
	j := model.Job{ID: model.ID(), Origin: a.Config.Get().NodeID, Attempt: "fixture-attempt", State: "waiting_input",
		Interaction: &model.Interaction{ID: "fixture-question", Attempt: "fixture-attempt", Kind: "question", State: "pending", Expires: time.Now().Add(time.Hour).Format(time.RFC3339Nano)}}
	if err := b.Store.Put("job", j.ID, j); err != nil {
		t.Fatal(err)
	}
	requests := make(chan remoteAnswerInput, 3)
	count := 0
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input remoteAnswerInput
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&input) != nil {
			w.WriteHeader(400)
			return
		}
		requests <- input
		count++
		switch count {
		case 1:
			send(w, 500, peer.AnswerRejection{JobID: j.ID, Code: "conflict"})
		case 2:
			if _, err := b.Engine.Answer(j.ID, input.InteractionID, input.Attempt, input.AnswerID, input.Answer, j.Origin); err != nil {
				t.Error(err)
				w.WriteHeader(500)
				return
			}
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
		default:
			r.Body.Close()
			response, err := b.Engine.Answer(j.ID, input.InteractionID, input.Attempt, input.AnswerID, input.Answer, j.Origin)
			if err != nil {
				t.Error(err)
				w.WriteHeader(500)
				return
			}
			send(w, 200, response)
		}
	}))
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{b.Peers.TLS}}
	server.StartTLS()
	defer server.Close()
	p := model.Peer{ID: b.Config.Get().NodeID, Endpoint: server.URL, Certificate: b.Peers.Certificate, OutboundToken: "fixture-peer-token"}
	if err := a.Peers.Save(p); err != nil {
		t.Fatal(err)
	}
	o := saveOutbox(t, a, p.ID, false)
	o.Job, o.State = &j, "delivered"
	if err := a.Store.Put("outbox", o.ID, o); err != nil {
		t.Fatal(err)
	}
	out := platformAppCall(t, a, "node_task_status", "answer", workspace.PlatformArgs{"kind": "outbox", "task_id": o.ID,
		"attempt": j.Attempt, "interaction_id": j.Interaction.ID, "answer": "fixture response"})
	if out["delivery_status"] != "queued" {
		t.Fatal(out)
	}
	answerID := out["answer_id"].(string)
	for _, state := range []string{"saved", "saved", "delivered"} {
		a.deliverAnswers(context.Background())
		select {
		case request := <-requests:
			if request.AnswerID != answerID {
				t.Fatal(request)
			}
		case <-time.After(time.Second):
			t.Fatal("answer was not attempted")
		}
		pending, err := a.latestChatAnswer(o.ID)
		if err != nil || pending == nil || pending.State != state {
			t.Fatalf("%+v %v", pending, err)
		}
	}
	var committed model.Job
	if err := b.Store.Get("job", j.ID, &committed); err != nil || committed.Interaction.AnswerID != answerID || committed.Interaction.State != "saved" {
		t.Fatalf("%+v %v", committed, err)
	}
	if committed.Seq != 1 {
		t.Fatal("answer replay wrote a second event", committed.Seq)
	}
}

func TestChatPlatformLoopbackTaskAnswerPersistsLocally(t *testing.T) {
	n := newNode(t, &fakeExecutor{ask: true, filename: "fixture-platform-answer.txt"})
	a := n.app
	task := platformAppCall(t, a, "node_task_submit", "", workspace.PlatformArgs{"target_node_id": n.cfg.Get().NodeID,
		"project_id": "workspace", "goal": "Ask a fixture question"})
	id := task["task_id"].(string)
	var o model.Outbox
	await(t, "loopback question", func() bool {
		return a.Store.Get("outbox", id, &o) == nil && o.Job != nil && o.Job.State == "waiting_input"
	})
	input := workspace.PlatformArgs{"kind": "auto", "task_id": id, "attempt": o.Job.Attempt,
		"interaction_id": o.Job.Interaction.ID, "answer": "fixture text"}
	out := platformAppCall(t, a, "node_task_status", "answer", input)
	if out["delivery_status"] != "saved" || out["execution_job_id"] != o.Job.ID {
		t.Fatal(out)
	}
	var result model.Job
	if err := a.Store.Get("job", o.Job.ID, &result); err != nil || result.Interaction.AnsweredBy != chatPlatformActor {
		t.Fatalf("%+v %v", result, err)
	}
}
