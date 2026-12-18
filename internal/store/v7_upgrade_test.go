package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/model"
)

func TestV6ToV7LosslessUpgradeAndMediaLedger(t *testing.T) {
	home := t.TempDir()
	dbPath := filepath.Join(home, "asterhand.db")

	// Construct an exact Schema v6 SQLite database by hand.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		CREATE TABLE records(kind TEXT NOT NULL, id TEXT NOT NULL, body BLOB NOT NULL, PRIMARY KEY(kind,id));
		CREATE TABLE chat_results(conversation TEXT NOT NULL, seq INTEGER NOT NULL, id TEXT NOT NULL, digest TEXT NOT NULL, body BLOB NOT NULL, PRIMARY KEY(conversation,seq), UNIQUE(conversation,id));
		CREATE TABLE operations(identity TEXT PRIMARY KEY, body BLOB NOT NULL, updated INTEGER NOT NULL, terminal INTEGER NOT NULL, reserved INTEGER NOT NULL);
		CREATE TABLE chat_activity(conversation TEXT PRIMARY KEY, seq INTEGER NOT NULL, at INTEGER NOT NULL, kind TEXT NOT NULL, preview TEXT NOT NULL);
		CREATE TABLE chat_notice(conversation TEXT NOT NULL, reader BLOB NOT NULL, seq INTEGER NOT NULL, at INTEGER NOT NULL, kind TEXT NOT NULL, read_seq INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(conversation,reader));
		CREATE INDEX chat_unread ON chat_notice(reader,at DESC,conversation) WHERE seq>read_seq;
		PRAGMA user_version=6;
	`); err != nil {
		t.Fatal(err)
	}
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(`INSERT INTO records VALUES('chat-conversation','conv1',?)`, `{"version":1,"conversation":{"id":"conv1","target":{"node_id":"N1"}},"binding":{"runtime":"openclaw","key":"conv1"}}`)
	mustExec(`INSERT INTO records VALUES('chat-turn','op1',?)`, `{"version":1,"target":{"node_id":"N1"},"runtime_request":"run1","turn":{"id":"run1","operation_id":"op1","conversation_id":"conv1"},"binding":{"runtime":"openclaw","key":"conv1"}}`)
	mustExec(`INSERT INTO records VALUES('chat-intent','op2',?)`, `{"digest":"d1","turn":{"operation_id":"op2","conversation_id":"conv1"}}`)
	mustExec(`INSERT INTO records VALUES('chat-watch','w1',?)`, `{"ID":"w1","Conversation":"conv1","Turn":"t1","Kind":"command","Target":"cmd_deploy_01"}`)
	mustExec(`INSERT INTO records VALUES('chat-reply','rep1',?)`, `{"ID":"rep1","Node":"N2","Pair":"P1","Name":"OfficePC","Conversation":"conv1","Turn":"t1","Query":{"conversation_id":"rc1","operation_id":"rop1","answered":true,"after":3}}`)
	mustExec(`INSERT INTO records VALUES('peer','N2',?)`, `{"id":"N2","name":"OfficePC","pair_id":"P1"}`)
	mustExec(`INSERT INTO records VALUES('peer-info','N2',?)`, `{"node_id":"N2","name":"OfficePC"}`)
	mustExec(`INSERT INTO chat_activity VALUES('conv1',2,1000,'assistant','hello')`)
	mustExec(`INSERT INTO chat_notice VALUES('conv1',?,2,1000,'assistant',1)`, chatReader(""))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Prepare real chatmedia layout on disk (one attributed via turn manifest + ref, one unattributed legacy object)
	imgRoot := filepath.Join(home, "conversations", "images")
	for _, sub := range []string{"refs", "turns", "objects"} {
		if err := os.MkdirAll(filepath.Join(imgRoot, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	attrHash := model.Digest([]byte("img1"))
	orphanHash := model.Digest([]byte("old"))
	if err := os.WriteFile(filepath.Join(imgRoot, "turns", model.Hash([2]string{"conv1", "run1"})), []byte(`[{"id":"img1","name":"a.png"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(imgRoot, "refs", model.Hash([2]string{"conv1", "img1"})), []byte(`{"Image":{"id":"img1","name":"a.png"},"Hash":"`+attrHash+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(imgRoot, "objects", attrHash), []byte("img1"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(imgRoot, "objects", orphanHash), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}

	// Open upgrades v6 -> v7 losslessly.
	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open v6->v7 failed: %v", err)
	}
	defer s.Close()

	// Verify chat_activity & chat_notice backfilled to 'default' and unread count preserved
	count, latest, err := s.ChatInbox("", "default")
	if err != nil || count != 1 || latest.ID != "conv1" || latest.RoleID != "default" {
		t.Fatalf("upgraded inbox unexpected: count=%d latest=%+v err=%v", count, latest, err)
	}

	// Verify chat-conversation, chat-turn, chat-intent normalized to default
	var convDoc map[string]any
	if err := s.Get("chat-conversation", "conv1", &convDoc); err != nil {
		t.Fatal(err)
	}
	convTarget := convDoc["conversation"].(map[string]any)["target"].(map[string]any)
	if convTarget["role_id"] != "default" || convDoc["binding"].(map[string]any)["role_id"] != "default" {
		t.Fatalf("chat-conversation not normalized: %+v", convDoc)
	}
	var turnDoc map[string]any
	if err := s.Get("chat-turn", "op1", &turnDoc); err != nil {
		t.Fatal(err)
	}
	if turnDoc["target"].(map[string]any)["role_id"] != "default" || turnDoc["binding"].(map[string]any)["role_id"] != "default" {
		t.Fatalf("chat-turn not normalized: %+v", turnDoc)
	}
	var intentDoc map[string]any
	if err := s.Get("chat-intent", "op2", &intentDoc); err != nil {
		t.Fatal(err)
	}
	if intentDoc["role_id"] != "default" {
		t.Fatalf("chat-intent not normalized: %+v", intentDoc)
	}

	// Verify chat-watch preserved Target ("cmd_deploy_01") and added role_id="default"
	var watchDoc map[string]any
	if err := s.Get("chat-watch", "w1", &watchDoc); err != nil {
		t.Fatal(err)
	}
	if watchDoc["Target"] != "cmd_deploy_01" || watchDoc["role_id"] != "default" {
		t.Fatalf("chat-watch migration corrupted Target or role_id: %+v", watchDoc)
	}

	// Verify chat-reply migrated to two-endpoint format preserving DestinationNodeName
	var replyDoc map[string]any
	if err := s.Get("chat-reply", "rep1", &replyDoc); err != nil {
		t.Fatal(err)
	}
	if replyDoc["transport_kind"] != "peer" || replyDoc["destination_node_id"] != "N2" ||
		replyDoc["destination_role_id"] != "default" || replyDoc["destination_node_name"] != "OfficePC" ||
		replyDoc["pair_binding"] != "P1" || replyDoc["source_role_id"] != "default" {
		t.Fatalf("chat-reply migration incomplete: %+v", replyDoc)
	}

	// Verify peer preserved and old v2 peer-info removed
	var peerDoc map[string]any
	if err := s.Get("peer", "N2", &peerDoc); err != nil || peerDoc["pair_id"] != "P1" {
		t.Fatalf("peer pairing lost on v7 upgrade: %+v (%v)", peerDoc, err)
	}
	var pi map[string]any
	if err := s.Get("peer-info", "N2", &pi); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale v2 peer-info should have been cleared, got %+v (%v)", pi, err)
	}

	// Verify media ledger reconstructed default ref and conservatively retained unattributed object
	rc1, ret1, err := s.MediaRefCount(attrHash)
	if err != nil || rc1 != 1 || ret1 {
		t.Fatalf("attributed hash ledger unexpected: count=%d retained=%v err=%v", rc1, ret1, err)
	}
	rc2, ret2, err := s.MediaRefCount(orphanHash)
	if err != nil || rc2 != 0 || !ret2 {
		t.Fatalf("unattributed legacy object not conservatively retained: count=%d retained=%v err=%v", rc2, ret2, err)
	}
}

func TestV7RoleInboxIsolationAndPurgeMediaSafety(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "multi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Empty role_id must be rejected on writes and MarkChatRead
	if err := s.SaveChatTurn("op0", "c0", "", "v", []ChatEvent{{Kind: "user", Local: true}}); !errors.Is(err, ErrInvalidRoleID) {
		t.Fatalf("expected ErrInvalidRoleID on empty role, got %v", err)
	}
	if _, err := s.InsertChatResult("c0", "", "r0", "d", "v"); !errors.Is(err, ErrInvalidRoleID) {
		t.Fatalf("expected ErrInvalidRoleID on result empty role, got %v", err)
	}
	if err := s.MarkChatRead("", "", "c0", 1); !errors.Is(err, ErrInvalidRoleID) {
		t.Fatalf("expected ErrInvalidRoleID on MarkChatRead empty role, got %v", err)
	}

	roleB := "r_0123456789abcdef"
	if err := s.Put("chat-conversation", "conv_def", json.RawMessage(`{"version":1,"conversation":{"id":"conv_def","target":{"node_id":"N1","role_id":"default"}}}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.Put("chat-conversation", "conv_b", json.RawMessage(`{"version":1,"conversation":{"id":"conv_b","target":{"node_id":"N1","role_id":"`+roleB+`"}}}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveChatTurn("op_def", "conv_def", "default", json.RawMessage(`{"version":1,"target":{"node_id":"N1","role_id":"default"},"turn":{"conversation_id":"conv_def"}}`), []ChatEvent{{Kind: "assistant", Local: true}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveChatTurn("op_b", "conv_b", roleB, json.RawMessage(`{"version":1,"target":{"node_id":"N1","role_id":"`+roleB+`"},"turn":{"conversation_id":"conv_b"}}`), []ChatEvent{{Kind: "assistant", Local: true}}); err != nil {
		t.Fatal(err)
	}

	// Node-wide aggregate sees 2 unread; role-scoped queries each see 1
	if n, _, err := s.ChatInbox("", ""); err != nil || n != 2 {
		t.Fatalf("node-wide inbox = %d (%v), want 2", n, err)
	}
	if n, lat, err := s.ChatInbox("", roleB); err != nil || n != 1 || lat.ID != "conv_b" || lat.RoleID != roleB {
		t.Fatalf("roleB inbox = %d %+v (%v)", n, lat, err)
	}

	// Shared media hash between default and roleB + unique hash only in roleB
	if err := s.RecordMediaRef("default", "conv_def", "img_shared", "hash_shared"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMediaRef(roleB, "conv_b", "img_shared_b", "hash_shared"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMediaRef(roleB, "conv_b", "img_only_b", "hash_only_b"); err != nil {
		t.Fatal(err)
	}

	// Purge roleB atomically
	if err := s.PurgeRoleDataTx(roleB, map[string]string{"state": "host_data_removed"}); err != nil {
		t.Fatalf("PurgeRoleDataTx failed: %v", err)
	}

	// Default role data & shared object must be untouched; roleB unique object must be queued in chat_media_gc
	if n, lat, err := s.ChatInbox("", ""); err != nil || n != 1 || lat.ID != "conv_def" {
		t.Fatalf("post-purge inbox unexpected: %d %+v (%v)", n, lat, err)
	}
	if cnt, _, err := s.MediaRefCount("hash_shared"); err != nil || cnt != 1 {
		t.Fatalf("shared hash refcount = %d (%v), want 1", cnt, err)
	}
	gcItems, err := s.ListMediaGC(32)
	if err != nil {
		t.Fatal(err)
	}
	foundOnlyBObject := false
	for _, it := range gcItems {
		if it.Kind == "object" && it.ObjectHash == "hash_shared" {
			t.Fatalf("PurgeRoleDataTx wrongly enqueued shared object for GC: %+v", it)
		}
		if it.Kind == "object" && it.ObjectHash == "hash_only_b" {
			foundOnlyBObject = true
		}
	}
	if !foundOnlyBObject {
		t.Fatalf("expected hash_only_b in chat_media_gc, got %+v", gcItems)
	}
}
