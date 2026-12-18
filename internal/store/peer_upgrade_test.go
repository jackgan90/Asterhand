package store

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/operations"
)

func TestV4UpgradePreservesCurrentPairingAndMixedBatches(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Put("peer", "paired", "current"); err != nil {
		t.Fatal(err)
	}
	var ids []operations.Identity
	now := time.Now()
	for i, data := range []string{
		`{"items":[{"operation":"tasks.submit"},{"operation":"tasks_answer"}]}`,
		`{"items":[{"operation":"tasks.get"}]}`,
		`{"items":[{"operation":"tasks.submit"},{"operation":"commands_run"}]}`,
		`{"items":[{"operation":"tasks.submit"},{"operation":"commands_run"}]}`,
		`{"items":[]}`, `{"items":[{"operation":"future_op"}]}`, `{}`,
	} {
		id := operations.Identity{Actor: "caller", Node: "local", ID: operations.NewID(now), Name: "batches_submit"}
		if i == 1 || i == 2 {
			id.Name = "batches.submit"
		}
		if _, fresh, e := s.Begin(id, now); e != nil || !fresh {
			t.Fatal(e)
		}
		if e := s.Put("automation-state", id.Key(), operations.State{Identity: id, Data: json.RawMessage(data)}); e != nil {
			t.Fatal(e)
		}
		ids = append(ids, id)
	}
	if _, err = s.db.Exec("PRAGMA user_version=4"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var peer string
	if e := s.Get("peer", "paired", &peer); e != nil || peer != "current" {
		t.Fatal(peer, e)
	}
	for i, id := range ids {
		var v operations.State
		e := s.Get("automation-state", id.Key(), &v)
		_, r := s.Lookup(id.Actor, id.Node, id.ID)
		if i < 2 {
			if !errors.Is(e, ErrNotFound) || !errors.Is(r, operations.ErrMissing) {
				t.Fatal("retired batch retained", e, r)
			}
		} else if e != nil || r != nil {
			t.Fatal("valid batch lost", i, e, r)
		}
	}
}

func TestPeerResultsCommitOnceWithBookmark(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "replies.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.AddPeerReply("conversation", "operation", "before"); err != nil {
		t.Fatal(err)
	}
	items := []PeerResult{{"first", "text", "answer"}, {"first", "changed", "conflict"}}
	if _, err = s.CommitPeerReply("conversation", "default", "operation", "after", items); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	var state string
	if e := s.Get("chat-reply", "operation", &state); e != nil || state != "before" {
		t.Fatal(state, e)
	}
	if rows, e := s.ChatResults("conversation", 0, 4); e != nil || len(rows) != 0 {
		t.Fatal("partially published", e)
	}
	for i := range 2 {
		added, e := s.CommitPeerReply("conversation", "default", "operation", "after", items[:1])
		if e != nil || added != (i == 0) {
			t.Fatal(added, e)
		}
	}
	if _, err = s.CommitPeerReply("conversation", "default", "operation", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CommitPeerReply("conversation", "default", "operation", "late", nil); err == nil {
		t.Fatal("revived deleted bookmark")
	}
}
