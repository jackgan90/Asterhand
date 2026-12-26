package store

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/model"
)

func seedRolePurgeFixture(t *testing.T, s *Store, roleDel, roleKeep, peerSource string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.Put(BucketChatConversation, "conv_del_peer", json.RawMessage(`{"version":1,"conversation":{"id":"conv_del_peer","target":{"node_id":"N1","role_id":"`+roleDel+`"}}}`)))
	must(s.Put(BucketChatConversation, "conv_keep", json.RawMessage(`{"version":1,"conversation":{"id":"conv_keep","target":{"node_id":"N1","role_id":"`+roleKeep+`"}}}`)))
	must(s.Put(BucketChatPeerOwner, "conv_del_peer", peerSource))
	must(s.Put(BucketChatDelegation, "conv_del_peer", map[string]string{"id": "d1"}))
	must(s.Put(BucketChatIntent, "intent_del", json.RawMessage(`{"role_id":"`+roleDel+`","turn":{"conversation_id":"conv_del_peer"}}`)))
	must(s.Put(BucketChatIntent, "intent_keep", json.RawMessage(`{"role_id":"`+roleKeep+`","turn":{"conversation_id":"conv_keep"}}`)))
	must(s.Put(BucketRoleSync, roleDel, map[string]string{"state": "synced"}))
	must(s.Put(BucketRoleSync, roleKeep, map[string]string{"state": "synced"}))
	must(s.SaveChatTurn("op_del", "conv_del_peer", roleDel, json.RawMessage(`{"runtime_request":"run_del_1","target":{"role_id":"`+roleDel+`"},"turn":{"id":"t1","operation_id":"op_del","conversation_id":"conv_del_peer"}}`), []ChatEvent{{Kind: "assistant", Local: true, Peer: true}}))
	must(s.SaveChatTurn("op_keep", "conv_keep", roleKeep, json.RawMessage(`{"runtime_request":"run_keep_1","target":{"role_id":"`+roleKeep+`"},"turn":{"id":"t2","operation_id":"op_keep","conversation_id":"conv_keep"}}`), []ChatEvent{{Kind: "assistant", Local: true}}))
	_, err := s.InsertChatResult("conv_del_peer", roleDel, "res1", "dig1", "payload")
	must(err)

	// Media refs: one unique, one shared with sibling role, one conservatively retained.
	must(s.RecordMediaRef(roleDel, "conv_del_peer", "img_unique", "hash_unique"))
	must(s.RecordMediaRef(roleDel, "conv_del_peer", "img_shared", "hash_shared"))
	must(s.RecordMediaRef(roleKeep, "conv_keep", "img_shared_keep", "hash_shared"))
	must(s.RecordMediaRef(roleDel, "conv_del_peer", "img_retained", "hash_retained"))
	if _, err := s.db.Exec(`INSERT INTO chat_media_retained(object_hash) VALUES('hash_retained')`); err != nil {
		t.Fatal(err)
	}
}

func TestPurgeRoleDataTxRollsBackAtomicallyAndRejectsInvalidRole(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "purge_rollback.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	for _, bad := range []string{"", "default"} {
		if err := s.PurgeRoleDataTx(bad, nil); !errors.Is(err, ErrInvalidRoleID) {
			t.Fatalf("PurgeRoleDataTx(%q) = %v, want ErrInvalidRoleID", bad, err)
		}
	}

	roleDel, roleKeep := "r_delete_target_01", "r_keep_sibling_01"
	seedRolePurgeFixture(t, s, roleDel, roleKeep, "nodeA.pair123")

	if _, err := s.db.Exec(`CREATE TRIGGER fail_role_delete BEFORE INSERT ON records WHEN NEW.kind='role-delete'
		BEGIN SELECT RAISE(ABORT,'injected_fail'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.PurgeRoleDataTx(roleDel, map[string]string{"state": "host_data_removed"}); err == nil {
		t.Fatal("expected rollback error from injected trigger")
	}
	var stillThere json.RawMessage
	if err := s.Get(BucketChatConversation, "conv_del_peer", &stillThere); err != nil {
		t.Fatalf("failed tx did not roll back conversation: %v", err)
	}
	if gcItems, err := s.ListMediaGC(32); err != nil || len(gcItems) != 0 {
		t.Fatalf("failed tx leaked chat_media_gc rows: %+v %v", gcItems, err)
	}
}

func TestPurgeRoleDataTxTombstonesAndMediaGC(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "purge_commit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	roleDel, roleKeep, peerSource := "r_delete_target_01", "r_keep_sibling_01", "nodeA.pair123"
	seedRolePurgeFixture(t, s, roleDel, roleKeep, peerSource)
	if err := s.PurgeRoleDataTx(roleDel, map[string]string{"state": "host_data_removed"}); err != nil {
		t.Fatal(err)
	}

	for _, check := range [][2]string{
		{BucketChatConversation, "conv_del_peer"},
		{BucketChatPeerOwner, "conv_del_peer"},
		{BucketChatDelegation, "conv_del_peer"},
		{BucketChatTurn, "op_del"},
		{BucketChatIntent, "intent_del"},
		{BucketRoleSync, roleDel},
	} {
		var raw json.RawMessage
		if err := s.Get(check[0], check[1], &raw); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected %s/%s deleted, got %v", check[0], check[1], err)
		}
	}
	if rows, err := s.ChatResults("conv_del_peer", 0, 10); err != nil || len(rows) != 0 {
		t.Fatalf("chat_results not purged: %+v %v", rows, err)
	}

	var tomb struct {
		Source string `json:"source"`
		RoleID string `json:"role_id"`
	}
	if err := s.Get(BucketChatPeerDeleted, "conv_del_peer", &tomb); err != nil || tomb.Source != peerSource || tomb.RoleID != roleDel {
		t.Fatalf("unexpected tombstone: %+v %v", tomb, err)
	}
	var delState map[string]string
	if err := s.Get(BucketRoleDelete, roleDel, &delState); err != nil || delState["state"] != "host_data_removed" {
		t.Fatalf("unexpected role-delete state: %+v %v", delState, err)
	}
	for _, keep := range [][2]string{
		{BucketChatConversation, "conv_keep"},
		{BucketChatTurn, "op_keep"},
		{BucketChatIntent, "intent_keep"},
		{BucketRoleSync, roleKeep},
	} {
		var raw json.RawMessage
		if err := s.Get(keep[0], keep[1], &raw); err != nil {
			t.Fatalf("sibling record %s/%s missing: %v", keep[0], keep[1], err)
		}
	}

	assertPurgeMediaGC(t, s)
}

func assertPurgeMediaGC(t *testing.T, s *Store) {
	t.Helper()
	gcItems, err := s.ListMediaGC(32)
	if err != nil {
		t.Fatal(err)
	}
	wantTurnKey := model.ConversationMediaRefKey("conv_del_peer", "run_del_1")
	wantRefKeys := map[string]bool{
		model.ConversationMediaRefKey("conv_del_peer", "img_unique"):   false,
		model.ConversationMediaRefKey("conv_del_peer", "img_shared"):   false,
		model.ConversationMediaRefKey("conv_del_peer", "img_retained"): false,
	}
	foundTurn, foundUniqueObj := false, false
	for _, it := range gcItems {
		switch it.Kind {
		case "turn":
			foundTurn = foundTurn || it.PathKey == wantTurnKey
		case "ref":
			if _, ok := wantRefKeys[it.PathKey]; ok {
				wantRefKeys[it.PathKey] = true
			}
		case "object":
			if it.ObjectHash == "hash_shared" || it.ObjectHash == "hash_retained" {
				t.Fatalf("protected object wrongly queued for GC: %+v", it)
			}
			foundUniqueObj = foundUniqueObj || it.ObjectHash == "hash_unique"
		}
	}
	if !foundTurn || !foundUniqueObj {
		t.Fatalf("missing expected GC items (turn=%v uniqueObj=%v): %+v", foundTurn, foundUniqueObj, gcItems)
	}
	for k, ok := range wantRefKeys {
		if !ok {
			t.Fatalf("missing expected ref GC key %s in %+v", k, gcItems)
		}
	}
}
