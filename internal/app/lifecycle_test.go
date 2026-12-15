package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type failingLogWindowHost struct {
	failure error
	closes  int
}

func (h *failingLogWindowHost) Open(context.Context, string) error { return nil }
func (h *failingLogWindowHost) Update(string, string)              {}
func (h *failingLogWindowHost) Close() error                       { h.closes++; return h.failure }

func TestCloseReportsLogHostExitFailure(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	if err := n.app.CommandLogs.Close(); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("fixture: log host exit unconfirmed")
	host := &failingLogWindowHost{failure: failure}
	n.app.CommandLogs = host
	for range 2 {
		if err := n.app.Close(); !errors.Is(err, failure) {
			t.Fatal("log host shutdown error discarded", err)
		}
	}
	if host.closes != 1 {
		t.Fatal("shutdown repeated", host.closes)
	}
}

func TestConfirmedExitClosesBothListeners(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	if !n.app.RequestStop(true) {
		t.Fatal("confirmed stop refused")
	}
	webAddress, peerAddress := n.app.Address(), n.app.PeerAddress()
	n.close()
	for _, address := range []string{webAddress, peerAddress} {
		if conn, err := net.DialTimeout("tcp", address, time.Second); err == nil {
			conn.Close()
			t.Fatal("listener survived exit", address)
		}
	}

}

func TestCloseWaitsForAdmittedHandlersBeforeClosingStore(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	entered, release, written := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	handler := n.app.requests.wrap(func(http.ResponseWriter, *http.Request) {
		close(entered)
		<-release
		written <- n.app.Store.Put("lifecycle-test", "late", map[string]string{"value": "committed"})
	})
	go handler(httptest.NewRecorder(), httptest.NewRequest("POST", "/accepted-before-exit", nil))
	<-entered
	if !n.app.RequestStop(false) {
		t.Fatal("idle exit refused")
	}
	denied := httptest.NewRecorder()
	n.app.requests.wrap(func(http.ResponseWriter, *http.Request) { t.Error("late handler admitted") })(denied, httptest.NewRequest("GET", "/health", nil))
	if denied.Code != http.StatusServiceUnavailable {
		t.Fatal("late request did not get 503", denied.Code)
	}
	closed := make(chan error, 1)
	go func() { closed <- n.app.Close() }()
	select {
	case err := <-closed:
		t.Fatal("closed store before admitted handler finished", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-written; err != nil {
		t.Fatal("late handler lost persistence", err)
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("close did not finish")
	}
	if err := n.app.Close(); err != nil {
		t.Fatal("repeated close failed", err)
	}
}

func TestProbeCountsAsBusyAndCannotBeginAfterStop(t *testing.T) {
	n := newNode(t, &fakeExecutor{})
	n.app.mu.Lock()
	n.app.probeRunning = true
	n.app.mu.Unlock()
	if n.app.RequestStop(false) {
		t.Fatal("probe was treated as idle")
	}
	n.app.mu.Lock()
	n.app.probeRunning = false
	n.app.mu.Unlock()
	if !n.app.RequestStop(false) {
		t.Fatal("idle stop refused")
	}
	w := httptest.NewRecorder()
	n.app.probe(w, httptest.NewRequest("POST", "/api/probe", nil))
	if w.Code != 503 {
		t.Fatal("probe started during shutdown", w.Code)
	}
}
