package conversation

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

func TestBackgroundResultsSurviveReopenAndStayScoped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.db")
	node := model.ID()
	open := func() (*Service, *store.Store) {
		db, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return New(node, db, &fixtureRuntime{}), db
	}
	s, db := open()
	first, other := createFixture(t, s), createFixture(t, s)
	slow := ResultMessage{ID: model.ID(), Conversation: first, Turn: model.ID(), Kind: "command", Text: "slow"}
	fast := ResultMessage{ID: model.ID(), Conversation: first, Turn: model.ID(), Kind: "worker", Text: "fast"}
	for _, m := range []ResultMessage{fast, slow, fast} {
		if err := s.AppendResult(m); err != nil {
			t.Fatal(err)
		}
	}
	pg, err := s.Results(first, 0, 1)
	if err != nil || len(pg.Items) != 1 || !pg.HasMore || pg.Next != 1 || pg.Items[0].Turn != fast.Turn {
		t.Fatalf("first = %+v %v", pg, err)
	}
	s.Close()
	db.Close()
	next, db := open()
	defer db.Close()
	defer next.Close()
	reply, err := next.Call(context.Background(), Request{Action: "results", Target: next.Target(), Conversation: first, Offset: int(pg.Next)})
	if err != nil || reply.Results == nil || len(reply.Results.Items) != 1 || reply.Results.HasMore || reply.Results.Items[0].Turn != slow.Turn || reply.Results.Next != 2 || reply.Queue != nil {
		t.Fatalf("next = %+v %v", reply, err)
	}
	empty, err := next.Results(other, 0, 0)
	if err != nil || len(empty.Items) != 0 {
		t.Fatalf("wrong history = %+v %v", empty, err)
	}
	changed := slow
	changed.Text = "changed"
	if err = next.AppendResult(changed); err == nil || PublicError(err).Code != "conflict" {
		t.Fatalf("content conflict = %v", err)
	}
	changed.ID = model.ID()
	changed.Text = strings.Repeat("a", MaxResultBytes+1)
	if err = next.AppendResult(changed); err == nil {
		t.Fatal("accepted oversized result")
	}
}

func TestBackgroundResultsConcurrentAndNonBlocking(t *testing.T) {
	rt := &fixtureRuntime{entered: make(chan struct{}), release: make(chan struct{})}
	s, _ := newFixtureService(t, rt)
	id := createFixture(t, s)
	done := make(chan error, 1)
	go func() {
		_, err := s.Call(context.Background(), Request{Action: "submit", Target: s.Target(), Conversation: id, Operation: model.ID(), Text: "continue"})
		done <- err
	}()
	<-rt.entered
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		m := ResultMessage{ID: model.ID(), Conversation: id, Turn: model.ID(), Kind: "peer", Text: strings.Repeat("<", MaxResultBytes)}
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := s.AppendResult(m); err != nil {
					t.Error(err)
				}
			}()
		}
	}
	wg.Wait()
	close(rt.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var after int64
	for {
		page, err := s.Results(id, after, 0)
		if err != nil || len(page.Items) != 1 || page.Next != after+1 {
			t.Fatalf("sequence = %d items %d: %v", page.Next, len(page.Items), err)
		}
		after = page.Next
		if !page.HasMore {
			break
		}
	}
	if after != 20 || rt.sends != 1 {
		t.Fatalf("got %d events and %d sends", after, rt.sends)
	}
}
