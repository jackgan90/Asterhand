package store

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestChatActivityUpdatesReaderAndTurnTogether(t *testing.T) {
	path := filepath.Join(t.TempDir(), "activity.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const peer = "A.original"
	const id = "conversation"
	if err := s.Put("chat-peer-owner", id, peer); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER fail_notice BEFORE INSERT ON chat_notice BEGIN SELECT RAISE(ABORT,'failed'); END`); err != nil {
		t.Fatal(err)
	}
	save := func(operation string, event ChatEvent) error {
		return s.SaveChatTurn(operation, id, "default", "stored", []ChatEvent{event})
	}
	event := ChatEvent{Kind: "user", Local: true, Preview: "hello"}
	if err := save("from A", event); err == nil {
		t.Fatal("expected failed transaction")
	}
	var value string
	if err := s.Get("chat-turn", "from A", &value); !errors.Is(err, ErrNotFound) {
		t.Fatal("turn without its notice", err)
	}
	if _, err := s.InsertChatResult(id, "default", "ci", "digest", "body"); err == nil {
		t.Fatal("expected failed result transaction")
	}
	if rows, err := s.ChatResults(id, 0, 2); err != nil || len(rows) != 0 {
		t.Fatal("unannounced result", rows, err)
	}
	if _, err := s.db.Exec("DROP TRIGGER fail_notice"); err != nil {
		t.Fatal(err)
	}
	if err := save("from A", event); err != nil {
		t.Fatal(err)
	}
	if err := save("from B", ChatEvent{Kind: "user", Peer: true, Preview: "answer"}); err != nil {
		t.Fatal(err)
	}
	// The last directory change is not necessarily this reader's last notice.
	for source, seq := range map[string]int64{"": 1, peer: 2} {
		count, latest, err := s.ChatInbox(source, "")
		if err != nil || count != 1 || latest.Seq != seq || latest.RoleID != "default" {
			t.Fatal(source, count, latest, err)
		}
	}
	if err := s.MarkChatRead("A.replacement", "default", id, 2); !errors.Is(err, ErrNotFound) {
		t.Fatal("wrong pairing marked chat read", err)
	}
	if err := s.MarkChatRead("", "r_0000000000000001", id, 2); !errors.Is(err, ErrNotFound) {
		t.Fatal("wrong role marked chat read", err)
	}
	if err := s.MarkChatRead("", "default", id, 2); err != nil {
		t.Fatal(err)
	}
	items, err := s.ChatActivities("", []string{id})
	if err != nil || items[id].Seq != 2 || items[id].Unread || items[id].Preview != "answer" || items[id].RoleID != "default" {
		t.Fatal(items, err)
	}
}

func TestChatActivityStartsEmptyOnV5Upgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "before.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put("chat-turn", "prior", "saved"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("DROP TABLE chat_activity; DROP TABLE chat_notice; PRAGMA user_version=5"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var old string
	if err := s.Get("chat-turn", "prior", &old); err != nil || old != "saved" {
		t.Fatal(old, err)
	}
	if count, _, err := s.ChatInbox("", ""); err != nil || count != 0 {
		t.Fatal("upgrade created backlog", count, err)
	}
}
