package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/network"
	"github.com/jackgan90/Asterhand/internal/testutil/runtimefixture"
)

type fakeExecutor struct {
	probes atomic.Int32
}

func (f *fakeExecutor) Execute(ctx context.Context, r executor.Run) (executor.Result, error) {
	if r.Mode != "probe" {
		return executor.Result{}, fmt.Errorf("unexpected execution mode %s", r.Mode)
	}
	f.probes.Add(1)
	b, _ := json.Marshal(map[string]any{"operation_id": "fake-operation", "tool": "asterhand_probe", "arguments": map[string]string{}})
	req, _ := http.NewRequestWithContext(ctx, "POST", r.Callback, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+r.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return executor.Result{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		var v any
		json.NewDecoder(res.Body).Decode(&v)
		return executor.Result{}, fmt.Errorf("callback %d: %v", res.StatusCode, v)
	}
	return executor.Result{OK: true, Status: "ok", Final: "fake executor completed"}, nil
}

func deliveryFixture(t *testing.T) *App {
	t.Helper()
	c, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runtimefixture.Configure(t, c)
	a, err := New(c, &fakeExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

type testNode struct {
	app    *App
	cfg    *config.Manager
	stop   context.CancelFunc
	closed bool
}

func newNode(t *testing.T, f *fakeExecutor) *testNode {
	t.Helper()
	base := t.TempDir()
	c, err := config.Open(filepath.Join(base, "home"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := c.Get()
	cfg.WebListen = "127.0.0.1:0"
	cfg.PeerListen = "127.0.0.1:0"
	cfg.Configured = true
	cfg.ModelVerified = true
	if err = c.Save(cfg); err != nil {
		t.Fatal(err)
	}
	runtimefixture.Configure(t, c)
	n := &testNode{cfg: c}
	n.start(t, f)
	t.Cleanup(func() { n.close() })
	return n
}
func (n *testNode) start(t *testing.T, f *fakeExecutor) {
	t.Helper()
	a, err := New(n.cfg, f)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	n.app = a
	n.stop = cancel
	n.closed = false
	if _, err = a.Start(ctx); err != nil {
		cancel()
		t.Fatal(err)
	}
	cfg := n.cfg.Get()
	cfg.Endpoint = "https://" + a.PeerAddress()
	if err = n.cfg.Save(cfg); err != nil {
		t.Fatal(err)
	}
}
func (n *testNode) close() {
	if !n.closed {
		n.closed = true
		n.stop()
		n.app.Close()
	}
}
func await(t *testing.T, description string, fn func() bool) {
	t.Helper()
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if fn() {
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("timeout: " + description)
		case <-tick.C:
		}
	}
}
func requestJoin(t *testing.T, a, b *testNode) string {
	t.Helper()
	v, err := a.app.Peers.View()
	if err != nil {
		t.Fatal(err)
	}
	if v.State == "ungrouped" {
		if err = a.app.Peers.Create("Test group"); err != nil {
			t.Fatal(err)
		}
	}
	b.app.Peers.Candidates = func(context.Context, string) ([]network.Device, error) {
		return []network.Device{{Endpoint: a.cfg.Get().Endpoint, Online: true}}, nil
	}
	rows, err := b.app.Peers.Discover(t.Context())
	if err != nil || len(rows) != 1 {
		t.Fatal("discovery", rows, err)
	}
	if err = b.app.Peers.Join(t.Context(), rows[0].GroupID); err != nil {
		t.Fatal(err)
	}
	view, err := b.app.Peers.View()
	if err != nil || view.State != "joining" {
		t.Fatal(view, err)
	}
	return view.RequestID
}
func pairNodes(t *testing.T, a, b *testNode) model.Peer {
	t.Helper()
	v, err := b.app.Peers.View()
	if err != nil {
		t.Fatal(err)
	}
	if v.State == "grouped" {
		owner := b
		request := requestJoin(t, owner, a)
		if err = owner.app.Peers.Decide(t.Context(), request, false); err != nil {
			t.Fatal(err)
		}
	} else {
		request := requestJoin(t, a, b)
		if err := a.app.Peers.Decide(t.Context(), request, false); err != nil {
			t.Fatal(err)
		}
	}
	p, err := a.app.Peers.Get(b.cfg.Get().NodeID)
	if err != nil || !p.Chat || p.Execute {
		t.Fatal("default grant", err)
	}
	return p
}
func TestTLSIdentityRevocationAndRetiredJobProtocol(t *testing.T) {
	a := newNode(t, &fakeExecutor{})
	b := newNode(t, &fakeExecutor{})
	p := pairNodes(t, a, b)
	bad := p
	bad.Certificate = a.app.Peers.Certificate
	var info any
	if err := a.app.Peers.Call(context.Background(), p, "GET", "/v1/info", nil, &info); err != nil {
		t.Fatal(err)
	}
	if err := a.app.Peers.Call(context.Background(), bad, "GET", "/v1/info", nil, &info); err == nil {
		t.Fatal("accepted substituted TLS certificate")
	}
	for _, path := range []string{"/v1/jobs", "/v1/jobs/old/answer", "/v1/cancel-request"} {
		if err := a.app.Peers.Call(context.Background(), p, "POST", path, map[string]string{"mode": "execute"}, nil); err == nil {
			t.Fatalf("retired endpoint still accepted %s", path)
		}
	}
	var inbound model.Peer
	b.app.Store.Get("peer", a.cfg.Get().NodeID, &inbound)
	inbound.Revoked = true
	b.app.Store.Put("peer", inbound.ID, inbound)
	if err := a.app.Peers.Call(context.Background(), p, "GET", "/v1/info", nil, &info); err == nil {
		t.Fatal("revoked peer remains authorized")
	}
}
func TestWebAuthenticationAndOriginGuard(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	base := "http://" + n.app.Address()
	res, err := http.Get(base + "/api/settings")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatal("anonymous settings accessible")
	}
	body, _ := json.Marshal(map[string]string{"token": n.app.loginToken})
	req, _ := http.NewRequest("POST", base+"/api/login", bytes.NewReader(body))
	req.Header.Set("Origin", base)
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var login map[string]string
	json.NewDecoder(res.Body).Decode(&login)
	res.Body.Close()
	if res.StatusCode != 200 || len(res.Cookies()) == 0 {
		t.Fatal("login failed")
	}
	req, _ = http.NewRequest("POST", base+"/api/group/create", bytes.NewReader([]byte(`{}`)))
	req.AddCookie(res.Cookies()[0])
	req.Header.Set("Origin", "https://attacker.invalid")
	req.Header.Set("X-Asterhand-CSRF", login["csrf"])
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatal("cross-origin mutation accepted")
	}
	req, _ = http.NewRequest("GET", base+"/api/info", nil)
	req.Host = "attacker.invalid"
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatal("DNS rebinding Host accepted")
	}
}

func TestRetiredLocalJobAPI(t *testing.T) {
	a := deliveryFixture(t)
	for _, path := range []string{"/api/jobs", "/api/jobs/old", "/api/outbox", "/api/remote/node/jobs/old"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			w := httptest.NewRecorder()
			a.api(w, httptest.NewRequest(method, path, nil))
			if w.Code != http.StatusNotFound {
				t.Errorf("%s %s returned %d", method, path, w.Code)
			}
		}
	}
}

func TestModelProbeCallbackRejectsRetiredTools(t *testing.T) {
	a := deliveryFixture(t)
	const token = "test-local-probe"
	a.probes.registerTokenForTest(token)
	for _, name := range []string{"asterhand_ask_user", "asterhand_submit", "asterhand_create_text", "asterhand_read_text", "asterhand_probe"} {
		body, _ := json.Marshal(map[string]string{"tool": name, "operation_id": model.ID()})
		req := httptest.NewRequest(http.MethodPost, "/internal/tool", bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		a.tool(w, req)
		want := http.StatusForbidden
		if name == "asterhand_probe" {
			want = http.StatusOK
		}
		if w.Code != want || a.probes.tokenCalledForTest(token) != (want == http.StatusOK) {
			t.Errorf("%s returned %d, probe = %v", name, w.Code, a.probes.tokenCalledForTest(token))
		}
	}
}
