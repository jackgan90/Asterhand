package app

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/network"
	"github.com/jackgan90/Asterhand/internal/peer"
)

func groupState(t *testing.T, a *App) model.GroupState {
	t.Helper()
	var state model.GroupState
	if err := a.Store.Get("group", "current", &state); err != nil {
		t.Fatal(err)
	}
	return state
}

func offline(t *testing.T, a *App) func() {
	t.Helper()
	restore := network.Status{Listen: a.PeerAddress(), Endpoint: a.Config.Get().Endpoint}
	if err := a.applyNetwork(network.Status{}); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := a.applyNetwork(restore); err != nil {
			t.Fatal(err)
		}
		a.Peers.Sync(t.Context())
	}
}

func removeMember(t *testing.T, a, b *App) {
	t.Helper()
	p, err := a.Peers.Get(b.Config.Get().NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Peers.Remove(p.GroupID, p.ID, p.Revision); err != nil {
		t.Fatal(err)
	}
}

func leaveGroup(t *testing.T, a *App) {
	t.Helper()
	if err := a.Peers.Remove(groupState(t, a).ID, "", ""); err != nil {
		t.Fatal(err)
	}
}

func waitUngrouped(t *testing.T, a *App) {
	t.Helper()
	await(t, "ungrouped", func() bool { v, err := a.Peers.View(); return err == nil && v.State == "ungrouped" })
}

func waitRelation(t *testing.T, a, b *App, active bool) model.Peer {
	t.Helper()
	var p model.Peer
	await(t, "membership convergence", func() bool {
		var err error
		p, err = a.Peers.Get(b.Config.Get().NodeID)
		return err == nil && p.Revoked != active
	})
	return p
}

func TestGroupCancelAndReject(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	id := requestJoin(t, a, b)
	if err := b.app.Peers.Create("Other"); err == nil {
		t.Fatal("created while joining")
	}
	if err := a.app.Peers.Decide(t.Context(), id, true); err != nil {
		t.Fatal(err)
	}
	waitUngrouped(t, b.app)
	if v, _ := b.app.Peers.View(); !v.Rejected {
		t.Fatal("missing rejection")
	}
	id = requestJoin(t, a, b)
	b.app.Peers.CancelJoin(false)
	if err := b.app.Peers.Create("Other"); err != nil {
		t.Fatal(err)
	}
	if err := a.app.Peers.Decide(t.Context(), id, false); err == nil {
		t.Fatal("accepted cancelled request")
	}
	if got := groupState(t, b.app); got.Name != "Other" || len(got.Members) != 1 {
		t.Fatal("replaced independent group")
	}
	if len(groupState(t, a.app).Members) != 1 {
		t.Fatal("stale approval admitted member")
	}
}

func TestGroupRejoinThroughStaleMember(t *testing.T) {
	a, b, c := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	pairNodes(t, a, c)
	connectC := offline(t, c.app)
	old := pairNodes(t, a, b)
	removeMember(t, a.app, b.app)
	waitUngrouped(t, b.app)
	connectA := offline(t, a.app)
	connectC()
	pairNodes(t, c, b)
	connectA()
	p := waitRelation(t, a.app, b.app, true)
	v := groupState(t, a.app).Members[p.ID]
	if v.Generation != 2 || p.PairID == old.PairID {
		t.Fatal("stale tombstone or generation reused")
	}
}

func TestGroupUnknownMemberAfterApproverLeaves(t *testing.T) {
	a, b, c := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	pairNodes(t, a, b)
	connectB := offline(t, b.app)
	pairNodes(t, a, c)
	leaveGroup(t, a.app)
	waitRelation(t, c.app, a.app, false)
	connectB()
	waitRelation(t, b.app, a.app, false)
	c.app.Peers.Sync(t.Context())
	p := waitRelation(t, b.app, c.app, true)
	if _, err := b.app.Peers.Refresh(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
}

func TestGroupOfflineRemovalAndLeave(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	pairNodes(t, a, b)
	connectB := offline(t, b.app)
	removeMember(t, a.app, b.app)
	connectB()
	waitUngrouped(t, b.app)
	pairNodes(t, a, b)
	connectA := offline(t, a.app)
	leaveGroup(t, b.app)
	connectA()
	waitRelation(t, a.app, b.app, false)
}

func TestGroupDisabledLocalManagement(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	pairNodes(t, a, b)
	offline(t, a.app)
	before := groupState(t, a.app)
	w := httptest.NewRecorder()
	a.app.groupAPI(w, httptest.NewRequest(http.MethodGet, "/api/group", nil))
	if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(before.ID)) {
		t.Fatal(w.Code)
	}
	removeMember(t, a.app, b.app)
	if groupState(t, a.app).Members[a.cfg.Get().NodeID].Endpoint == "" {
		t.Fatal("published empty address")
	}
	leaveGroup(t, a.app)
	waitUngrouped(t, a.app)
}

func TestGroupReplacementDiscardsStagedImage(t *testing.T) {
	a, b, _ := peerImageFixture(t)
	c := newNode(t, &fakeExecutor{})
	pairNodes(t, &testNode{app: a, cfg: a.Config}, c)
	waitRelation(t, b, c.app, true)
	old := waitRelation(t, b, a, true)
	if err := b.Peers.SetPermissions(old.ID, old.Revision, peer.Access{Chat: true, Execute: true, Approve: true}); err != nil {
		t.Fatal(err)
	}
	dest := b.Chat.Target()
	conv := callChatForImage(t, a, dest, conversation.Request{Action: "prepare", Operation: model.ID()}).Conversation.ID
	id, data := stageChatImage(t, a, dest, 3)
	owner := incomingImageOwner(old.ID+"."+old.PairID, conv)
	digest := model.Digest(data)
	if _, err := b.Chat.ReceivePeerImage(t.Context(), owner, conv, id, "test.png", digest, len(data), bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	staged := func() bool { return b.Chat.StagedPeerImage(owner, id, "test.png", digest, len(data)).ID != "" }
	if !staged() {
		t.Fatal("image not staged")
	}
	connectB := offline(t, b)
	removeMember(t, c.app, a)
	waitUngrouped(t, a)
	pairNodes(t, c, &testNode{app: a, cfg: a.Config})
	offline(t, c.app)
	connectB()
	next := waitRelation(t, b, a, true)
	if next.PairID == old.PairID || !next.Chat || next.Execute || next.Approve || staged() {
		t.Fatal("reused access or media")
	}
	if _, err := b.peerConversation(t.Context(), next, conversation.Request{Action: "history", Target: dest, Conversation: conv}); err == nil {
		t.Fatal("old conversation available")
	}
	if _, err := a.Peers.Refresh(t.Context(), dest.Node); err != nil {
		t.Fatal("non-approvers failed to reconnect", err)
	}
}

func TestGroupBusinessRequiresCertificateGroupAndRelation(t *testing.T) {
	a, b, c := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	p := pairNodes(t, a, b)
	for _, bad := range []string{"group", "relation", "certificate", "missing"} {
		r := httptest.NewRequest("GET", "https://localhost/v1/info", nil)
		r.TLS.PeerCertificates = []*x509.Certificate{a.app.Peers.TLS.Leaf}
		r.Header.Set("X-Asterhand-Group", p.GroupID)
		r.Header.Set("X-Asterhand-Relation", p.PairID)
		switch bad {
		case "group":
			r.Header.Set("X-Asterhand-Group", "wrong")
		case "relation":
			r.Header.Set("X-Asterhand-Relation", "stale")
		case "certificate":
			r.TLS.PeerCertificates[0] = c.app.Peers.TLS.Leaf
		case "missing":
			r.TLS.PeerCertificates = nil
		}
		w := httptest.NewRecorder()
		b.app.remote(w, r)
		if w.Code != 401 {
			t.Fatal(bad, w.Code)
		}
	}
}

func TestGroupDegradedManagement(t *testing.T) {
	a, b := newNode(t, &fakeExecutor{}), newNode(t, &fakeExecutor{})
	p := pairNodes(t, a, b)
	a.app.stopPeerNetwork()
	a.app.peerListenMu.Lock()
	a.app.peerListenState = peerListenStateDegraded
	a.app.peerListenMu.Unlock()
	request := func(path string, body any) int {
		buf, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		a.app.groupAPI(w, httptest.NewRequest("POST", "/api/group/"+path, bytes.NewReader(buf)))
		return w.Code
	}
	for _, path := range []string{"discover", "join", "join/decision"} {
		if code := request(path, nil); code != 503 {
			t.Fatal(path, code)
		}
	}
	if code := request("remove", map[string]string{"group_id": p.GroupID, "id": p.ID, "revision": p.Revision}); code != 200 {
		t.Fatal("remove", code)
	}
	if code := request("leave", map[string]string{"group_id": p.GroupID}); code != 200 {
		t.Fatal("leave", code)
	}
	waitUngrouped(t, a.app)
}
