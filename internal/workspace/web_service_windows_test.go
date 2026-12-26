//go:build windows

package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/workspace/web"
)

type webRoundTrip func(*http.Request) (*http.Response, error)

func (f webRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func webFixtureResponse(req *http.Request, status int, mime, body string) *http.Response {
	return &http.Response{Request: req, StatusCode: status, Header: http.Header{"Content-Type": {mime}}, Body: io.NopCloser(strings.NewReader(body))}
}

func registerWebFixture(t *testing.T, s *Service, scope Scope, id, tool, args string) (bridgeRequest, string) {
	t.Helper()
	action := "web/search"
	if tool == webFetchTool {
		action = "web/fetch"
	}
	_, digest, err := web.ParseBridgeArgs(tool, []byte(args))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Register(Register{ID: id, Batch: id, Scope: scope, Tool: tool, InputFingerprint: id}); err != nil {
		t.Fatal(err)
	}
	if err := s.SealBatch(SealBatch{Batch: id, Scope: scope, Items: []SealItem{{ID: id, Tool: tool, Fingerprint: digest, WebDigest: digest}}}); err != nil {
		t.Fatal(err)
	}
	return bridgeRequest{ID: id, Run: scope.Turn, Conversation: scope.Conversation, Action: action, WebArgs: []byte(args)}, digest
}

func acquireWebFixture(t *testing.T, s *Service, req bridgeRequest, digest string) {
	t.Helper()
	if op, err := s.Acquire(t.Context(), req.ID, digest); err != nil || op.Phase != PhaseRunning {
		t.Fatalf("acquire %s: %+v %v", req.ID, op, err)
	}
}

func setWebFixtureTransport(s *Service, rt http.RoundTripper) {
	s.web.SetTestTransports(rt, func(web.AddressClass) http.RoundTripper { return rt })
}

const webFixtureURL = `{"url":"https://example.com"}`

func TestWebSealAndSingleExecutionGate(t *testing.T) {
	s, scope := testTurnService(t)
	if _, err := s.Register(Register{ID: "bad", Batch: "bad", Scope: scope, Tool: webFetchTool, InputFingerprint: "bad"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SealBatch(SealBatch{Batch: "bad", Scope: scope, Items: []SealItem{{ID: "bad", Tool: webSearchTool, Fingerprint: "bad"}}}); Code(err) != "identity_conflict" {
		t.Fatalf("seal accepted changed tool: %v", err)
	}
	req, digest := registerWebFixture(t, s, scope, "fetch", webFetchTool, webFixtureURL)
	var calls atomic.Int32
	setWebFixtureTransport(s, webRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return webFixtureResponse(r, 200, "text/plain", "success"), nil
	}))
	if _, err := s.callWeb(t.Context(), req); Code(err) != "invalid_call" {
		t.Fatal("outbound before grant", err)
	}
	acquireWebFixture(t, s, req, digest)
	for _, tc := range []struct {
		name, code string
		edit       func(*bridgeRequest)
	}{
		{"turn", "invalid_turn", func(r *bridgeRequest) { r.Run = "other" }},
		{"conversation", "invalid_turn", func(r *bridgeRequest) { r.Conversation = "other" }},
		{"other tool", "invalid_call", func(r *bridgeRequest) { r.Action, r.WebArgs = "web/search", []byte(`{"query":"oops"}`) }},
		{"different arguments", "fingerprint_mismatch", func(r *bridgeRequest) { r.WebArgs = []byte(`{"url":"https://example.com","maxChars":500}`) }},
		{"wrong type", "invalid_request", func(r *bridgeRequest) { r.WebArgs = []byte(`{"url":"https://example.com","maxChars":"500"}`) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := req
			tc.edit(&bad)
			if _, err := s.callWeb(t.Context(), bad); Code(err) != tc.code {
				t.Fatalf("expected %s, got %v", tc.code, err)
			}
		})
	}
	var wg sync.WaitGroup
	errorsOut := make(chan error, 2)
	for range 2 {
		wg.Go(func() { _, err := s.callWeb(t.Context(), req); errorsOut <- err })
	}
	wg.Wait()
	close(errorsOut)
	success, replay := 0, 0
	for err := range errorsOut {
		switch {
		case err == nil:
			success++
		case Code(err) == "duplicate_execution":
			replay++
		default:
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 || success != 1 || replay != 1 {
		t.Fatalf("HTTP calls=%d success=%d duplicate=%d", calls.Load(), success, replay)
	}
	if _, err := s.End(req.ID, "completed", ""); err != nil {
		t.Fatal(err)
	}
}

func TestWebSubLimitAndTransportPools(t *testing.T) {
	s, scope := testTurnService(t)
	for i := 0; i < MaxWebCalls; i++ {
		req, digest := registerWebFixture(t, s, scope, fmt.Sprintf("web-%d", i), webFetchTool, webFixtureURL)
		acquireWebFixture(t, s, req, digest)
	}
	req, digest := registerWebFixture(t, s, scope, "web-queued", webFetchTool, webFixtureURL)
	if result, err := s.acquireBoundedPoll(t.Context(), req.ID, digest, 1); err != nil ||
		result["granted"] != false || result["operation"].(Operation).WaitReason != "web_limit" {
		t.Fatalf("web limit: %v %v", result, err)
	}
	if _, err := s.Begin(Begin{ID: "local", Tool: "list_dir", Scope: scope, Path: ".", Fingerprint: "local"}); err != nil {
		t.Fatal("Web limit starved filesystem", err)
	}
	if _, err := s.End("web-0", "completed", ""); err != nil {
		t.Fatal(err)
	}
	acquireWebFixture(t, s, req, digest)

	transport, err := ServeWithSlots(s, 1, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer transport.Close()
	release, ok := transport.AcquirePool("web/fetch")
	if !ok {
		t.Fatal("failed to reserve web wait slot")
	}
	defer release()
	if release, ok := transport.AcquirePool("web/search"); ok {
		release()
		t.Fatal("search did not share wait pool")
	}
	for _, action := range []string{"cancel", "end", "read"} {
		release, ok := transport.AcquirePool(action)
		if !ok {
			t.Fatalf("%s blocked by web wait slot", action)
		}
		release()
	}
}

type blockingWebBody struct {
	ctx                       context.Context
	reading, closing, release chan struct{}
}

func (b *blockingWebBody) Read([]byte) (int, error) {
	close(b.reading)
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}
func (b *blockingWebBody) Close() error {
	close(b.closing)
	<-b.release
	return nil
}

func waitWebSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Web lifecycle signal")
	}
}

type stalledWebHandshake struct {
	net.Conn
	reading, cancelled, release chan struct{}
}

func (c stalledWebHandshake) Read(p []byte) (int, error) {
	close(c.reading)
	n, err := c.Conn.Read(p)
	close(c.cancelled)
	<-c.release
	return n, err
}

func TestWebStopDrainsConnectionSetup(t *testing.T) {
	for _, stage := range []string{"dial", "tls"} {
		t.Run(stage, func(t *testing.T) {
			s, scope := testTurnService(t)
			tool, args := webFetchTool, webFixtureURL
			transport := web.DirectTransport(web.Public)
			started, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			resume := sync.OnceFunc(func() { close(release) })
			defer resume()

			stop := func(id string) error { return s.CancelCall(id, "") }
			if stage == "tls" {
				tool, args = webSearchTool, `{"query":"fixture"}`
				transport = web.FixedTransport()
				transport.Proxy = nil
				stop = func(string) error { return s.ReleaseTurn(scope.Turn, true) }
				conn, peer := net.Pipe()
				defer peer.Close()
				defer conn.Close()
				go io.Copy(io.Discard, peer)
				transport.DialContext = func(context.Context, string, string) (net.Conn, error) {
					return stalledWebHandshake{conn, started, cancelled, release}, nil
				}
			} else {
				transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
					if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 10*time.Second {
						t.Error("dial deadline exceeds 10 seconds")
					}
					close(started)
					<-ctx.Done()
					close(cancelled)
					<-release
					return nil, ctx.Err()
				}
			}
			if transport.TLSHandshakeTimeout != 10*time.Second {
				t.Fatal("unexpected TLS handshake timeout", transport.TLSHandshakeTimeout)
			}
			setWebFixtureTransport(s, transport)
			req, digest := registerWebFixture(t, s, scope, stage, tool, args)
			acquireWebFixture(t, s, req, digest)
			result, stopped := make(chan error, 1), make(chan error, 1)
			go func() { _, err := s.callWeb(t.Context(), req); result <- err }()
			waitWebSignal(t, started)
			go func() { stopped <- stop(req.ID) }()
			waitWebSignal(t, cancelled)
			select {
			case err := <-stopped:
				t.Fatalf("stop returned while %s was active: %v", stage, err)
			case err := <-result:
				t.Fatalf("call returned while %s was active: %v", stage, err)
			case <-time.After(25 * time.Millisecond):
			}
			resume()
			select {
			case err := <-stopped:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("stop did not finish after connection setup drained")
			}
			if err := <-result; Code(err) != "cancelled" {
				t.Fatal("expected cancelled outbound call", err)
			}
		})
	}
}

func TestWebStopDrainsBodyAndFinalizesOrphans(t *testing.T) {
	for _, stop := range []string{"cancel", "release", "runtime"} {
		t.Run(stop, func(t *testing.T) {
			s, scope := testTurnService(t)
			req, digest := registerWebFixture(t, s, scope, "fetch", webFetchTool, webFixtureURL)
			acquireWebFixture(t, s, req, digest)
			lateReq, lateDigest := registerWebFixture(t, s, scope, "before-outbound", webFetchTool, webFixtureURL)
			acquireWebFixture(t, s, lateReq, lateDigest)
			body := &blockingWebBody{reading: make(chan struct{}), closing: make(chan struct{}), release: make(chan struct{})}
			release := sync.OnceFunc(func() { close(body.release) })
			defer release()
			setWebFixtureTransport(s, webRoundTrip(func(r *http.Request) (*http.Response, error) {
				body.ctx = r.Context()
				resp := webFixtureResponse(r, 200, "text/plain", "")
				resp.Body = body
				return resp, nil
			}))
			result := make(chan error, 1)
			go func() { _, err := s.callWeb(t.Context(), req); result <- err }()
			waitWebSignal(t, body.reading)
			done := make(chan struct{})
			var stoppedErr error
			go func() {
				defer close(done)
				switch stop {
				case "cancel":
					s.CancelTurn(scope.Turn)
				case "release":
					stoppedErr = s.ReleaseTurn(scope.Turn, true)
				case "runtime":
					stoppedErr = s.RuntimeStopped()
				}
			}()
			waitWebSignal(t, body.closing)
			if _, err := s.Register(Register{ID: "late", Batch: "late", Scope: scope, Tool: webFetchTool, InputFingerprint: "late"}); Code(err) != "cancelled" {
				t.Fatalf("late registration accepted: %v", err)
			}
			if _, err := s.callWeb(t.Context(), lateReq); Code(err) != "cancelled" {
				t.Fatalf("late outbound accepted: %v", err)
			}
			select {
			case <-done:
				t.Fatal("stopped before response body closed")
			default:
			}
			release()
			waitWebSignal(t, done)
			if err := <-result; Code(err) != "cancelled" || stoppedErr != nil || s.web.CacheLen(webFetchTool) != 0 {
				t.Fatalf("outbound=%v stop=%v cache=%d", err, stoppedErr, s.web.CacheLen(webFetchTool))
			}
			detail := "turn_released"
			if stop == "cancel" {
				if err := s.ReleaseTurn(scope.Turn, true); err != nil {
					t.Fatal(err)
				}
			} else if stop == "runtime" {
				detail = "runtime_stopped"
			}
			for _, id := range []string{req.ID, lateReq.ID} {
				if op := s.records[id]; op.State != "cancelled" || op.Detail != detail || op.Phase != PhaseTerminal {
					t.Fatal(op)
				}
			}
			if state := s.Status(); !state.Ready || state.Busy {
				t.Fatal(state)
			}
			if err := s.AcquireTurn("next-turn", scope.Policy); err != nil {
				t.Fatal("next turn could not start", err)
			}
		})
	}
}

func TestWebCrashRecoveryAndEndJournalFailureStayUsable(t *testing.T) {
	t.Run("reopen", func(t *testing.T) {
		s, scope := testTurnService(t)
		req, digest := registerWebFixture(t, s, scope, "orphan", webSearchTool, `{"query":"reopen"}`)
		acquireWebFixture(t, s, req, digest)
		reopened, err := Open(s.root, s.journal, s.id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = reopened.RuntimeStopped() })
		op := reopened.records[req.ID]
		if op.State != "cancelled" || op.Detail != "runtime_stopped" || reopened.blocked {
			t.Fatal(op, reopened.blocked)
		}
		data, err := os.ReadFile(filepath.Join(s.journal, req.ID+".json"))
		if err != nil || !containsJSONState(data, "cancelled") {
			t.Fatalf("orphan terminal was not persisted: %s %v", data, err)
		}
	})
	t.Run("write failure", func(t *testing.T) {
		s, scope := testTurnService(t)
		req, digest := registerWebFixture(t, s, scope, "orphan", webFetchTool, webFixtureURL)
		acquireWebFixture(t, s, req, digest)
		path := filepath.Join(s.journal, req.ID+".json")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(path)
		if _, err := s.End(req.ID, "completed", ""); err == nil || s.blocked {
			t.Fatalf("journal error=%v blocked=%v", err, s.blocked)
		}
		if err := s.ReleaseTurn(scope.Turn, true); err != nil || s.Status().Busy {
			t.Fatal("lease did not release", err)
		}
	})
}

func containsJSONState(data []byte, state string) bool {
	var record Operation
	return json.Unmarshal(data, &record) == nil && record.State == state
}

func TestWebTimeoutAndCacheBounds(t *testing.T) {
	s, scope := testTurnService(t)
	req, digest := registerWebFixture(t, s, scope, "timeout", webFetchTool, webFixtureURL)
	acquireWebFixture(t, s, req, digest)
	setWebFixtureTransport(s, webRoundTrip(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.callWeb(ctx, req); Code(err) != "timeout" || s.web.CacheLen(webFetchTool) != 0 {
		t.Fatalf("timeout cached an HTTP result: %v", err)
	}
	if _, err := s.End(req.ID, "failed", "timeout"); err != nil {
		t.Fatal(err)
	}

	var requests int
	setWebFixtureTransport(s, webRoundTrip(func(r *http.Request) (*http.Response, error) {
		requests++
		return webFixtureResponse(r, 200, "text/plain", "fixture"), nil
	}))
	for i := 0; i < web.CacheEntries+2; i++ {
		id := fmt.Sprintf("bounded-%d", i)
		args := fmt.Sprintf(`{"url":"https://example.com/%d"}`, i)
		req, digest := registerWebFixture(t, s, scope, id, webFetchTool, args)
		acquireWebFixture(t, s, req, digest)
		if _, err := s.callWeb(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		if _, err := s.End(id, "completed", ""); err != nil {
			t.Fatal(err)
		}
	}
	if s.web.CacheLen(webFetchTool) != web.CacheEntries || requests != web.CacheEntries+2 {
		t.Fatalf("fetch cache entries=%d requests=%d", s.web.CacheLen(webFetchTool), requests)
	}
	s.web.ExpireCacheForTest(webFetchTool)
	req, digest = registerWebFixture(t, s, scope, "expired", webFetchTool, fmt.Sprintf(`{"url":"https://example.com/%d"}`, web.CacheEntries+1))
	acquireWebFixture(t, s, req, digest)
	result, err := s.callWeb(t.Context(), req)
	if err != nil || result.(web.FetchResult).Cached || requests != web.CacheEntries+3 {
		t.Fatalf("expired entry was served: %+v %v", result, err)
	}
}

func TestWebMissingSearchConfigurationIsExplicit(t *testing.T) {
	s, scope := testTurnService(t)
	for provider, code := range map[string]string{"tavily": "missing_api_key", "searxng": "endpoint_not_configured"} {
		s.ConfigureWebSearch(config.WebSearchPolicy{Provider: provider, Revision: provider}, nil)
		req, digest := registerWebFixture(t, s, scope, provider, webSearchTool, `{"query":"fixture"}`)
		acquireWebFixture(t, s, req, digest)
		if _, err := s.callWeb(t.Context(), req); Code(err) != code {
			t.Fatalf("%s: %v", provider, err)
		}
		if _, err := s.End(req.ID, "failed", code); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWebHotRevisionCacheAndCredentialReaders(t *testing.T) {
	s, scope := testTurnService(t)
	read := make(chan struct{})
	allowRead := make(chan struct{})
	network := make(chan struct{})
	allowNetwork := make(chan struct{})
	unblockRead := sync.OnceFunc(func() { close(allowRead) })
	unblockNetwork := sync.OnceFunc(func() { close(allowNetwork) })
	defer unblockRead()
	defer unblockNetwork()
	policy := config.WebSearchPolicy{Provider: "tavily", Revision: "old", CredentialRefs: map[string]string{"tavily": "old-ref"}}
	readKey := func(ref string) (string, error) {
		switch ref {
		case "old-ref":
			close(read)
			<-allowRead
			return "old-key", nil
		case "new-ref":
			return "new-key", nil
		default:
			return "", errors.New("unexpected credential reference")
		}
	}
	s.ConfigureWebSearch(policy, readKey)
	policy.CredentialRefs["tavily"] = "uncommitted"
	snap, _ := s.web.Snapshot()
	snap.CredentialRefs["tavily"] = "wrong"
	var requested atomic.Int32
	setWebFixtureTransport(s, webRoundTrip(func(r *http.Request) (*http.Response, error) {
		if requested.Add(1) == 1 {
			if r.Header.Get("Authorization") != "Bearer old-key" {
				t.Error("old request did not retain its own credential")
			}
			close(network)
			<-allowNetwork
		} else if r.Header.Get("Authorization") != "Bearer new-key" {
			t.Error("hot update not visible on the next request")
		}
		return webFixtureResponse(r, 200, "application/json", `{"results":[]}`), nil
	}))
	const args = `{"query":"matching query"}`
	req, digest := registerWebFixture(t, s, scope, "old", webSearchTool, args)
	acquireWebFixture(t, s, req, digest)
	old := make(chan error, 1)
	go func() { _, err := s.callWeb(t.Context(), req); old <- err }()
	waitWebSignal(t, read)
	policy.Revision = "new"
	policy.CredentialRefs["tavily"] = "new-ref"
	s.ConfigureWebSearch(policy, readKey)
	drained := make(chan struct{})
	go func() { s.WaitForWebSecretReaders(); close(drained) }()
	select {
	case <-drained:
		t.Fatal("old credential read was still in progress")
	case <-time.After(20 * time.Millisecond):
	}
	unblockRead()
	waitWebSignal(t, network)
	waitWebSignal(t, drained)
	unblockNetwork()
	if err := <-old; err != nil || s.web.CacheLen(webSearchTool) != 0 {
		t.Fatalf("stale response refilled cache: %v %d", err, s.web.CacheLen(webSearchTool))
	}
	for i := range 2 {
		req, digest := registerWebFixture(t, s, scope, fmt.Sprintf("new-%d", i), webSearchTool, args)
		acquireWebFixture(t, s, req, digest)
		result, err := s.callWeb(t.Context(), req)
		if err != nil || result.(web.SearchResult).Cached != (i == 1) {
			t.Fatalf("cache miss/hit %d: %+v %v", i, result, err)
		}
	}
	if requested.Load() != 2 {
		t.Fatalf("made %d upstream calls", requested.Load())
	}
}
