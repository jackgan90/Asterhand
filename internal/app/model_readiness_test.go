package app

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/executor"
)

func clearDiagnostic(t *testing.T, n *testNode) {
	t.Helper()
	c := n.cfg.Get()
	c.ModelVerified, c.ModelDiagnostic = false, config.DiagnosticNotRun
	c.VerifiedBundle, c.VerifiedExecution = "", ""
	if err := n.cfg.Save(c); err != nil {
		t.Fatal(err)
	}
}

func TestNewNodeStartsAndServesWithoutModelConfiguration(t *testing.T) {
	c, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := c.Get()
	cfg.WebListen, cfg.PeerListen = "127.0.0.1:0", "127.0.0.1:0"
	if err := c.Save(cfg); err != nil {
		t.Fatal(err)
	}
	a, err := New(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer a.Close()
	if _, err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	health, err := http.Get("http://" + a.Address() + "/health")
	if err != nil {
		t.Fatal(err)
	}
	health.Body.Close()
	if health.StatusCode != http.StatusOK {
		t.Fatal("model-less node is not healthy", health.StatusCode)
	}
	status := a.infoFor("")["capabilities"].(executor.ConfigurationCapabilities)
	if status.Chat.Available || status.Probe.Available || status.Chat.Code != executor.CredentialMissing {
		t.Fatal("new node advertised missing model as configured", status)
	}
	for _, endpoint := range []string{"/api/settings", "/api/probe", "/api/info"} {
		response := httptest.NewRecorder()
		a.api(response, httptest.NewRequest(http.MethodGet, endpoint, nil))
		if response.Code != http.StatusOK {
			t.Fatal("base entry requires model", endpoint, response.Code)
		}
	}
	for _, name := range []string{"runs", "conversations"} {
		if _, err := os.Stat(filepath.Join(c.Home, name)); !os.IsNotExist(err) {
			t.Fatal("node/read-only access initialized model runtime", name, err)
		}
	}
}

func TestProbeRemainsOptionalAndExpiresWithoutBlockingChat(t *testing.T) {
	f := &fakeExecutor{}
	n := newNode(t, f)
	clearDiagnostic(t, n)
	response := httptest.NewRecorder()
	n.app.probe(response, httptest.NewRequest(http.MethodPost, "/api/probe", nil))
	if response.Code != http.StatusAccepted {
		t.Fatal(response.Code, response.Body.String())
	}
	await(t, "manual diagnostic completed", func() bool { return n.cfg.Get().ModelVerified })
	if f.probes.Load() != 1 {
		t.Fatal("explicit probe did not execute exactly once")
	}
	c := n.cfg.Get()
	c.VerifiedBundle = "older-source"
	if err := n.cfg.Save(c); err != nil {
		t.Fatal(err)
	}
	if err := executor.InvalidateStaleVerification(n.cfg); err != nil {
		t.Fatal(err)
	}
	n.close()
	n.start(t, f)
	response = httptest.NewRecorder()
	n.app.probe(response, httptest.NewRequest(http.MethodGet, "/api/probe", nil))
	if !bytes.Contains(response.Body.Bytes(), []byte(`"stale"`)) || !executor.ConfiguredCapabilities(n.cfg, n.cfg.Get()).Chat.Available {
		t.Fatal("expired evidence blocked configured capability", response.Body.String())
	}
}
