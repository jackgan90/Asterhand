package peer

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/network"
)

func TestGroupMergeTotalOrder(t *testing.T) {
	v := model.GroupMember{NodeID: "x", Generation: 1, Status: model.Active, JoinID: "a", MetaSeq: 1}
	versions := []model.GroupMember{v}
	advance := func() { versions = append(versions, v) }
	v.Certificate = "b"
	advance()
	v.Endpoint = "c"
	advance()
	v.Name = "d"
	advance()
	v.MetaSeq++
	advance()
	v.JoinID = "z"
	v.MetaSeq = 1
	advance()
	v.Status = model.Removed
	v.JoinID = "a"
	advance()
	v.JoinID = "z"
	advance()
	v.Generation++
	v.Status = model.Active
	advance()
	combine := func(a, b model.GroupState) model.GroupState {
		a.Members = maps.Clone(a.Members)
		merge(&a, b)
		return a
	}
	states := []model.GroupState{}
	for i, v := range versions {
		g := model.GroupState{ID: "g", Name: string(rune('a' + i%3)), NameUpdatedBy: string(rune('a' + i/3)), NameSeq: 1, Members: map[string]model.GroupMember{"x": v}}
		states = append(states, g)
		for j, lower := range states {
			if got := combine(lower, g); !reflect.DeepEqual(got, g) {
				t.Fatalf("tuple %d did not supersede %d", i, j)
			}
			if !reflect.DeepEqual(combine(g, lower), g) {
				t.Fatal("not commutative")
			}
			for _, c := range states {
				if !reflect.DeepEqual(combine(combine(g, lower), c), combine(g, combine(lower, c))) {
					t.Fatal("not associative")
				}
			}
		}
	}
	g := states[0]
	g.NameSeq++
	if combine(g, states[len(states)-1]).Name != g.Name {
		t.Fatal("sequence must win")
	}
}

func TestGroupIntroductionRequiresCurrentJoinAndCertificate(t *testing.T) {
	me := model.GroupMember{NodeID: "self", JoinID: model.ID(), Certificate: "cert", Status: model.Active, Generation: 1}
	other := model.GroupMember{NodeID: "new", JoinID: model.ID(), Certificate: "other", Status: model.Active, Generation: 1}
	local := model.GroupState{ID: "g", Members: map[string]model.GroupMember{"self": me}}
	in := model.GroupState{ID: "g", Members: map[string]model.GroupMember{"new": other, "self": me}}
	check := func(allowed bool) error {
		return AuthenticateGroupSync(local, in, "self", memberPeer(other), "g", 1, allowed)
	}
	if check(true) != nil || check(false) == nil {
		t.Fatal("source validation")
	}
	for _, change := range []func(*model.GroupMember){
		func(v *model.GroupMember) { v.JoinID = model.ID() },
		func(v *model.GroupMember) { v.Certificate = "different" },
		func(v *model.GroupMember) { v.NodeID = "unknown" },
	} {
		bad := me
		change(&bad)
		in.Members["self"] = bad
		if check(true) == nil {
			t.Fatal("invalid introduction accepted")
		}
	}
	in.Members["self"] = me
	bad := other
	bad.Certificate = "different"
	in.Members["new"] = bad
	if check(true) == nil {
		t.Fatal("different sender certificate accepted")
	}
	bad = other
	bad.Status = model.Removed
	in.Members["new"] = bad
	if check(true) == nil {
		t.Fatal("unknown removed sender admitted")
	}
}

func TestGroupLegacyClientSingleHandshake(t *testing.T) {
	legacy, server := manager(t), manager(t)
	template := *legacy.TLS.Leaf
	template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, template.PublicKey, legacy.TLS.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	legacy.TLS.Certificate = [][]byte{der}
	legacy.TLS.Leaf, err = x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	var count atomic.Int32
	var wrong atomic.Bool
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		client, err := ClientIdentity(r.TLS)
		if err != nil || client.Certificate != certificateText(legacy.TLS.Leaf) || r.TLS.Version != tls.VersionTLS13 || r.Header.Get("X-Asterhand-Endpoint") == "" {
			t.Error("legacy mTLS client missing", err)
		}
		id := server.Config.Get().NodeID
		if wrong.Load() {
			id = model.ID()
		}
		_ = json.NewEncoder(w).Encode(Summary{NodeID: id})
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{server.TLS}, ClientAuth: tls.RequestClientCert,
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) { count.Add(1); return nil, nil }}
	srv.StartTLS()
	defer srv.Close()
	if _, err = legacy.candidate(t.Context(), srv.URL); err != nil || count.Load() != 1 {
		t.Fatal(err, count.Load())
	}
	wrong.Store(true)
	if _, err = legacy.candidate(t.Context(), srv.URL); err == nil {
		t.Fatal("CN mismatch accepted")
	}
	wrong.Store(false)
	legacy.TLS.PrivateKey = server.TLS.PrivateKey
	if _, err = legacy.candidate(t.Context(), srv.URL); err == nil {
		t.Fatal("accepted wrong private key")
	}
}

func TestGroupStaleGoneAndLockedApproval(t *testing.T) {
	m := manager(t)
	if err := m.Create("Test"); err != nil {
		t.Fatal(err)
	}
	v := model.GroupMember{NodeID: "other", Status: model.Active, Generation: 1, JoinID: model.ID()}
	sent, err := m.update(false, func(g *model.GroupState) error { g.Members[v.NodeID] = v; return nil })
	if err != nil {
		t.Fatal(err)
	}
	old, _ := m.Get(v.NodeID)
	if err = m.SetPermissions(old.ID, old.Revision, Access{true, true, true}); err != nil {
		t.Fatal(err)
	}
	old, _ = m.Get(v.NodeID)
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 2)
	go func() {
		done <- m.WithApprovalAccess(old, func(p model.Peer) error {
			close(entered)
			<-release
			_, e := m.Get(p.ID)
			return e
		})
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("approval blocked")
	}
	go func() {
		_, err := m.update(false, func(g *model.GroupState) error {
			next := v
			next.Generation++
			next.JoinID = model.ID()
			g.Members[v.NodeID] = next
			return nil
		})
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("write escaped approval lock")
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	for range 2 {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("deadlock")
		}
	}
	for _, gone := range []*Gone{{Code: "left_group", NodeID: v.NodeID, GroupID: sent.ID}, {Code: "member_removed", NodeID: m.Config.Get().NodeID, GroupID: sent.ID, Generation: 1}} {
		if m.applyReply(sent, v, model.GroupState{}, gone) == nil {
			t.Fatal("accepted stale 410")
		}
	}
	p, err := m.Get(old.ID)
	if err != nil || p.Revoked || p.Execute || p.Approve || p.PairID == old.PairID {
		t.Fatal("old access retained", err)
	}
}

func TestGroupRequestExpiryAndRestart(t *testing.T) {
	m := manager(t)
	if err := m.Create("Test"); err != nil {
		t.Fatal(err)
	}
	v, _ := m.View()
	for i := range 17 {
		p := model.Peer{ID: model.ID(), Certificate: model.ID()}
		msg := JoinMessage{NodeID: p.ID, GroupID: v.GroupID, RequestID: model.ID(), Name: "member"}
		if err := m.ReceiveJoin(p, "request", msg, true); (err == nil) != (i < 16) {
			t.Fatal(i, err)
		}
	}
	for _, p := range m.joins.pending {
		p.ExpiresAt = time.Now().Add(-time.Second)
	}
	v, _ = m.View()
	if len(v.Pending) != 0 {
		t.Fatal("expired requests retained")
	}
	if err := m.Remove(v.GroupID, "", ""); err != nil {
		t.Fatal(err)
	}
	m.joins.out = &outgoing{expires: time.Now().Add(time.Minute)}
	reopened, err := Open(m.Config, m.Store)
	if err != nil {
		t.Fatal(err)
	}
	v, _ = reopened.View()
	if v.State != "ungrouped" {
		t.Fatal("recovered transient state")
	}
}

func TestGroupCommitAcknowledgedAfterPendingExpiry(t *testing.T) {
	m, applicant := manager(t), manager(t)
	if err := m.Create("Test"); err != nil {
		t.Fatal(err)
	}
	v, _ := m.View()
	id := model.ID()
	var assigned model.GroupMember
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg JoinMessage
		if json.NewDecoder(r.Body).Decode(&msg) != nil || msg.RequestID != id || msg.Snapshot == nil {
			t.Error("missing commit")
			w.WriteHeader(400)
			return
		}
		m.groupMu.Lock()
		assigned = msg.Snapshot.Members[applicant.Config.Get().NodeID]
		m.joins.pending[id].ExpiresAt = time.Now().Add(-time.Second)
		m.groupMu.Unlock()
		w.WriteHeader(200)
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{applicant.TLS}, ClientAuth: tls.RequestClientCert}
	srv.StartTLS()
	defer srv.Close()
	client := model.Peer{ID: applicant.Config.Get().NodeID, Certificate: applicant.Certificate, Endpoint: srv.URL}
	req := JoinMessage{NodeID: client.ID, Name: "Applicant", RequestID: id, GroupID: v.GroupID}
	if err := m.ReceiveJoin(client, "request", req, true); err != nil {
		t.Fatal(err)
	}
	if err := m.Decide(t.Context(), id, false); err != nil {
		t.Fatal(err)
	}
	g, err := m.group()
	if err != nil || assigned.JoinID == "" || g.Members[client.ID] != assigned {
		t.Fatal("acknowledged member lost on pending expiry", err)
	}
	if v, err := m.View(); err != nil || len(v.Pending) != 0 {
		t.Fatal("approval remained pending", err)
	}
}

func TestGroupDiscoveryStableOrder(t *testing.T) {
	m := manager(t)
	var devices []network.Device
	var representative Summary
	for i, group := range []string{"z", "b", "a", "b"} {
		member := manager(t)
		d := Summary{NodeID: member.Config.Get().NodeID, NodeName: string(rune('A' + i)), InGroup: true, GroupID: group, Name: "Studio"}
		if group == "z" {
			d.Name = "Home"
		}
		if group == "b" && (representative.NodeID == "" || d.NodeID < representative.NodeID) {
			representative = d
		}
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(d)
		}))
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{member.TLS}, ClientAuth: tls.RequestClientCert}
		srv.StartTLS()
		t.Cleanup(srv.Close)
		devices = append(devices, network.Device{Endpoint: srv.URL, Online: true})
	}
	m.Candidates = func(context.Context, string) ([]network.Device, error) { return devices, nil }
	rows, err := m.Discover(t.Context())
	if err != nil || len(rows) != 3 || rows[0].GroupID != "z" || rows[1].GroupID != "a" || rows[2].GroupID != "b" {
		t.Fatal("expected order by name and group ID", rows, err)
	}
	if rows[2].Online != 2 || rows[2].NodeID != representative.NodeID || rows[2].NodeName != representative.NodeName {
		t.Fatal("wrong representative", rows[2])
	}
}
