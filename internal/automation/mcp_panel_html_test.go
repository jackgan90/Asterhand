package automation

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func panelTestClient(roundTrip roundTripFunc) *Client {
	return &Client{
		callerID: "codex", token: strings.Repeat("x", 40), Profile: Profile{Node: "node"},
		http: &http.Client{Transport: roundTrip},
	}
}

func activePanelHost(c Caller) *MCPHost {
	h := NewMCPHost(c, testPanelPrincipal("codex", true), nil)
	h.enablePanelNegotiation(func(string) string { return "fallback" })
	h.mu.Lock()
	h.panel.supported = true
	h.syncPanelLocked()
	h.mu.Unlock()
	return h
}

func panelTestResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func TestPanelHTMLReadEachTime(t *testing.T) {
	var reads atomic.Int32
	client := panelTestClient(func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.URL.RequestURI() != "/v1/panel-html" || req.Header.Get("Authorization") != "Bearer "+strings.Repeat("x", 40) {
			t.Errorf("unexpected request %s %s or missing bearer", req.Method, req.URL)
		}
		switch reads.Add(1) {
		case 1:
			return panelTestResponse(200, `{"api_version":"1","instance_id":"a","source":"live","html":"first"}`), nil
		case 2:
			return panelTestResponse(200, `{"api_version":"1","instance_id":"a","source":"live_error","html":"error"}`), nil
		case 3:
			return panelTestResponse(200, `{"api_version":"1","instance_id":"a","source":"live","html":"fixed"}`), nil
		default:
			return panelTestResponse(200, `{"api_version":"1","instance_id":"b","source":"embedded","html":"upgrade"}`), nil
		}
	})
	h := NewMCPHost(client, testPanelPrincipal("codex", true), nil)
	h.enablePanelNegotiation(func(string) string { return "old" })
	session := connectInMemoryPanel(t, h, true, false)
	for _, want := range []string{"first", "error", "fixed", "upgrade"} {
		res, err := session.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: codexPanelResourceURI})
		if err != nil || len(res.Contents) != 1 {
			t.Fatalf("read %s: %v", want, err)
		}
		got := res.Contents[0]
		if got.Text != want || got.MIMEType != panelContentType || got.URI != codexPanelResourceURI {
			t.Fatalf("unexpected resource for %s: %+v", want, got)
		}
		for _, key := range []string{"openai/ui", "ui"} {
			var display struct {
				Modes     []string `json:"availableDisplayModes"`
				Preferred string   `json:"preferredDisplayMode"`
			}
			raw, err := json.Marshal(got.Meta[key])
			if err != nil || json.Unmarshal(raw, &display) != nil || len(display.Modes) != 1 ||
				display.Modes[0] != "fullscreen" || display.Preferred != "fullscreen" {
				t.Fatalf("unexpected %s display modes for %s: %s", key, want, raw)
			}
		}
	}
}

func TestPanelHTMLClientFailures(t *testing.T) {
	const good = `{"api_version":"1","instance_id":"a","source":"live","html":"page"}`
	for _, tc := range []struct {
		name       string
		status     int
		body, code string
	}{
		{"revoked", 403, `{"error":{"code":"forbidden"}}`, "forbidden"},
		{"broken denial", 403, "{", "forbidden"},
		{"misleading denial", 403, `{"error":{"code":"unsupported"}}`, "forbidden"},
		{"bad request", 400, `{"error":{"code":"bad"}}`, "invalid_response"},
		{"server error", 500, good, "invalid_response"},
		{"malformed", 200, "{", "invalid_response"},
		{"invalid UTF-8", 200, strings.Replace(good, "page", "\xff", 1), "invalid_response"},
		{"oversize", 200, good + strings.Repeat(" ", maxPanelHTMLBytes+1-len(good)), "invalid_response"},
		{"version", 200, strings.Replace(good, `"1"`, `"2"`, 1), "invalid_response"},
		{"source", 200, strings.Replace(good, "live", "other", 1), "invalid_response"},
		{"empty", 200, strings.Replace(good, "page", "", 1), "invalid_response"},
		{"missing instance", 200, strings.Replace(good, `"a"`, `""`, 1), "invalid_response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := panelTestClient(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/v1/panel-html" {
					t.Fatal("unexpected fallback check")
				}
				return panelTestResponse(tc.status, tc.body), nil
			})
			got, err := activePanelHost(client).resolvePanelHTML(t.Context())
			if got != "" || err == nil || PublicError(err).Code != tc.code {
				t.Fatalf("got %q, %v; want %s", got, err, tc.code)
			}
		})
	}
	client := panelTestClient(func(*http.Request) (*http.Response, error) {
		t.Fatal("deleted token reached transport")
		return nil, nil
	})
	client.home = filepath.Join(t.TempDir(), "missing")
	if got, err := activePanelHost(client).resolvePanelHTML(t.Context()); got != "" || err == nil || PublicError(err).Code != "forbidden" {
		t.Fatalf("deleted credential: %q %v", got, err)
	}
}

func TestPanelHTMLFallback(t *testing.T) {
	const allowed = `"data":{"caller_id":"codex","desktop_panel_enabled":true,"toolsets":{"collab":true}}`
	for _, tc := range []struct {
		name               string
		status             int
		capabilities, want string
	}{
		{"legacy", 400, allowed, "fallback"},
		{"missing", 404, allowed, "fallback"},
		{"disabled", 404, strings.Replace(allowed, "true", "false", 1), ""},
		{"toolset", 400, strings.Replace(allowed, `"collab":true`, `"collab":false`, 1), ""},
		{"denied", 404, `"error":{"code":"forbidden"}`, ""},
		{"capacity", 400, `"error":{"code":"capacity"}`, ""},
		{"broken", 404, "!", ""},
		{"unreachable", 0, "", "fallback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads, checks int
			client := panelTestClient(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v1/call" {
					checks++
					var call Request
					if json.NewDecoder(req.Body).Decode(&call) != nil || call.Operation != "capabilities" {
						t.Fatal("unexpected operation")
					}
					return panelTestResponse(200, `{"api_version":"1","node_id":"node","instance_id":"a",`+tc.capabilities+"}"), nil
				}
				reads++
				if tc.status == 0 {
					return nil, errors.New("pipe unavailable")
				}
				return panelTestResponse(tc.status, `{"error":{"code":"invalid_request"}}`), nil
			})
			h := activePanelHost(client)
			for range 2 {
				got, err := h.resolvePanelHTML(t.Context())
				if got != tc.want || (err == nil) != (tc.want != "") {
					t.Fatalf("got %q, %v", got, err)
				}
			}
			if reads != 2 || tc.status != 0 && checks != 2 || tc.status == 0 && checks != 0 {
				t.Fatalf("reads=%d checks=%d", reads, checks)
			}
		})
	}
	if got, err := activePanelHost(&stubPanelCaller{}).resolvePanelHTML(t.Context()); got != "fallback" || err != nil {
		t.Fatalf("no provider: %q %v", got, err)
	}
}

func TestPanelHTMLClientBoundary(t *testing.T) {
	const good = `{"api_version":"1","instance_id":"a","source":"live","html":"page"}`
	client := panelTestClient(func(req *http.Request) (*http.Response, error) {
		return panelTestResponse(200, good+strings.Repeat(" ", maxPanelHTMLBytes-len(good))), nil
	})
	doc, err := client.FetchPanelHTML(t.Context())
	if err != nil || doc.HTML != "page" || doc.Source != "live" {
		t.Fatalf("exactly 4 MiB: %+v %v", doc, err)
	}
	expired, cancel := context.WithDeadline(t.Context(), time.Unix(1, 0))
	defer cancel()
	if _, err = client.FetchPanelHTML(expired); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline not propagated: %v", err)
	}
}

func TestPanelHTMLCancellation(t *testing.T) {
	for _, recheck := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		client := panelTestClient(func(req *http.Request) (*http.Response, error) {
			if recheck && req.URL.Path == "/v1/panel-html" {
				return panelTestResponse(404, ""), nil
			}
			cancel()
			return nil, req.Context().Err()
		})
		got, err := activePanelHost(client).resolvePanelHTML(ctx)
		cancel()
		if got != "" || !errors.Is(err, context.Canceled) {
			t.Fatalf("recheck=%v: %q %v", recheck, got, err)
		}
	}
}

func TestPanelHTMLConcurrentRevocation(t *testing.T) {
	for _, offline := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		started, release := make(chan struct{}), make(chan struct{})
		client := panelTestClient(func(req *http.Request) (*http.Response, error) {
			if until, ok := req.Context().Deadline(); !ok || time.Until(until) > 5*time.Second {
				t.Error("missing five second bound")
			}
			close(started)
			select {
			case <-release:
			case <-req.Context().Done():
				t.Error("permission update blocked on the network request")
				return nil, req.Context().Err()
			}
			if offline {
				return nil, errors.New("offline")
			}
			return panelTestResponse(200, `{"api_version":"1","instance_id":"a","source":"live","html":"revoked"}`), nil
		})
		h := activePanelHost(client)
		done := make(chan error, 1)
		go func() {
			got, err := h.resolvePanelHTML(ctx)
			if got != "" {
				err = errors.New("returned revoked HTML")
			}
			done <- err
		}()
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("request did not start")
		}
		h.SyncPrincipal(testPanelPrincipal("codex", false))
		close(release)
		select {
		case err := <-done:
			if err == nil || PublicError(err).Code != "forbidden" {
				t.Fatalf("revoked read: %v", err)
			}
		case <-ctx.Done():
			t.Fatal("resource read did not finish")
		}
	}
}

func TestPanelHTTPEndpointGuards(t *testing.T) {
	p := testPanelPrincipal("codex", true)
	access := NewAccess(t.TempDir())
	access.ResolveCaller = func(string) (Principal, bool, error) { return p, true, nil }
	server := &Server{Registry: NewRegistry("node", "instance", nil), Access: access}
	check := func(method, path, origin string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+strings.Repeat("t", 40))
		req.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		server.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: %d, want %d", method, path, w.Code, want)
		}
		if want == 500 {
			var resp Response
			if json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Error == nil {
				t.Fatal("missing error envelope")
			}
		}
	}
	const path = "/v1/panel-html"
	check("GET", path, "", 404)
	check("GET", path+"?x=1", "", 400)
	check("GET", path, "https://example.org", 400)
	check("POST", path, "", 400)
	server.PanelHTML = func(string) (PanelHTMLDocument, bool) { return PanelHTMLDocument{}, false }
	check("GET", path, "", 404)
	for _, revoke := range []func(*Principal){
		func(p *Principal) { p.CallerID = "" },
		func(p *Principal) { p.DesktopPanelEnabled = false },
		func(p *Principal) { p.CollabCallerEpoch = 0 },
		func(p *Principal) { p.Roles = nil },
		func(p *Principal) { p.Toolsets[ToolsetCollab] = false },
		func(p *Principal) { p.Scopes = nil },
	} {
		p = testPanelPrincipal("codex", true)
		revoke(&p)
		check("GET", path, "", 403)
	}
	p = testPanelPrincipal("codex", true)
	server.PanelHTML = func(string) (PanelHTMLDocument, bool) {
		return PanelHTMLDocument{Source: "live", HTML: strings.Repeat("<", maxPanelHTMLBytes/5)}, true
	}
	check("GET", path, "", 500)
}
