package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/peer"
)

func TestAutomationNodeViewsUseOnlyRemoteGrantsForCurrentPair(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	p := pairNodes(t, a, b)
	local := a.cfg.Get().NodeID
	inbound, err := b.app.Peers.Get(local)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.app.Peers.SetPermissions(local, inbound.Revision, peer.Access{Chat: true, Execute: true}); err != nil {
		t.Fatal(err)
	}
	// A only allows B to chat. B has granted A additional tool access.
	w := httptest.NewRecorder()
	a.app.peersAPI(w, httptest.NewRequest(http.MethodGet, "/api/peers", nil))
	var rows []map[string]any
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	info, ok := rows[0]["info"].(map[string]any)
	if !ok || rows[0]["allow_execute"] != false || info["allow_execute"] != true || info["allow_chat"] != true {
		t.Fatal("inbound and outbound permissions mixed", rows)
	}

	_, token := grantTestAutomation(t, a.app, []string{"read"}, map[string][]string{"node": {"*"}})
	read := func(operation string, input any) map[string]any {
		t.Helper()
		out := testAutomationCall(a.app, token, operation, "", input)
		var result map[string]any
		if out.Error != nil || json.Unmarshal(compactResult(out.Data), &result) != nil {
			t.Fatal(operation, out.Error)
		}
		return result
	}
	check := func(row map[string]any) {
		t.Helper()
		if row["node_id"] != p.ID || row["online"] != "unknown" || row["cached"] != true ||
			row["allow_chat"] != true || row["allow_execute"] != true || row["protocol"] != float64(peer.ProtocolVersion) ||
			row["checked_at"] == nil || row["age_seconds"] == nil {
			t.Fatal(row)
		}
		for _, private := range []string{"pair_id", "endpoint", "certificate", "outbound_token", "model", "version", "capabilities", "projects"} {
			if _, ok := row[private]; ok {
				t.Fatalf("unexpected field %s", private)
			}
		}
	}
	for _, operation := range []string{"nodes_get", "nodes_capabilities"} {
		check(read(operation, automation.NodeGet{ID: p.ID}))
	}
	first := read("nodes_list", automation.NodeList{Limit: 1})
	items := first["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["node_id"] != local || items[0].(map[string]any)["capabilities"] == nil {
		t.Fatal(first)
	}
	next := read("nodes_list", automation.NodeList{Limit: 1, Cursor: first["next"].(string)})
	check(next["items"].([]any)[0].(map[string]any))
	b.close()
	p.PairID = model.ID()
	if err := a.app.Store.Put("peer", p.ID, p); err != nil {
		t.Fatal(err)
	}
	unobserved := read("nodes_get", automation.NodeGet{ID: p.ID})
	if unobserved["cached"] != false || unobserved["allow_execute"] != nil || unobserved["protocol"] != nil {
		t.Fatal("previous pairing leaked its grants", unobserved)
	}
	if err := a.app.Peers.Remove(p.GroupID, p.ID, p.Revision); err != nil {
		t.Fatal(err)
	}
	if out := testAutomationCall(a.app, token, "nodes_get", "", automation.NodeGet{ID: p.ID}); out.Error == nil || out.Error.Code != "not_found" {
		t.Fatal("revoked node still visible", out)
	}
}
