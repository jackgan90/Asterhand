package store

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/model"
)

func TestV8RetiresOnlyOldTrustAndRemoteBookmarks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v7.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	retired := []string{"peer", "peer-info", "pair-finalizing", "group", "chat-reply"}
	preserved := []string{"chat-conversation", "chat-peer-owner", "role", "command", "worker", "credential", "group-seq"}
	for _, kind := range append(retired, preserved...) {
		if err = s.Put(kind, "old", "value"); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []string{"peer", "local"} {
		if err = s.Put("chat-reply", kind, map[string]string{"transport_kind": kind}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.db.Exec("PRAGMA user_version=7"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var version int
	if err = s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 8 {
		t.Fatal(version, err)
	}
	for _, kind := range retired {
		var raw any
		if err = s.Get(kind, "old", &raw); !errors.Is(err, ErrNotFound) {
			t.Fatal(kind, err)
		}
	}
	for _, kind := range preserved {
		var value string
		if err = s.Get(kind, "old", &value); err != nil || value != "value" {
			t.Fatal(kind, err)
		}
	}
	var reply map[string]string
	if err = s.Get("chat-reply", "local", &reply); err != nil || reply["transport_kind"] != "local" {
		t.Fatal(err)
	}
	if err = s.Get("chat-reply", "peer", &reply); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestGroupProjectionRollsBackAsOneTransaction(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.db.Exec(`CREATE TRIGGER fail_peer BEFORE INSERT ON records WHEN NEW.kind='peer'
 BEGIN SELECT RAISE(ABORT,'injected'); END`); err != nil {
		t.Fatal(err)
	}
	g := model.GroupState{ID: "g", Members: map[string]model.GroupMember{
		"me": {Status: model.Active, Generation: 1}, "other": {Status: model.Active},
	}}
	if _, err = s.SaveGroupAndPeers(g, "me", func(model.Peer, model.GroupMember) model.Peer { return model.Peer{ID: "other"} }); err == nil {
		t.Fatal("missing failure")
	}
	for kind, id := range map[string]string{"group": "current", "group-seq": "self", "peer": "other"} {
		var raw any
		if err = s.Get(kind, id, &raw); !errors.Is(err, ErrNotFound) {
			t.Fatal("partial commit", kind, err)
		}
	}
}
