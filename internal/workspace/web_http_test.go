package workspace

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"
)

type webRoundTrip func(*http.Request) (*http.Response, error)

func (f webRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func webFixtureResponse(req *http.Request, status int, mime, body string) *http.Response {
	return &http.Response{Request: req, StatusCode: status, Header: http.Header{"Content-Type": {mime}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestWebAddressClasses(t *testing.T) {
	for _, ip := range []string{"0.0.0.0", "10.1.2.3", "127.200.0.1", "169.254.169.254", "172.16.0.1",
		"192.168.3.1", "100.127.0.1", "192.0.2.1", "198.18.0.1", "198.19.255.255", "224.0.0.1",
		"240.1.2.3", "255.255.255.255", "::", "::1", "::ffff:127.0.0.1", "fe80::1", "fc00::2",
		"ff02::1", "2001:db8::1", "2002:7f00:1::1", "64:ff9b::7f00:1"} {
		t.Run(ip, func(t *testing.T) {
			a := netip.MustParseAddr(ip)
			if webIPAllowed(a, webPublic) {
				t.Fatalf("non-public address accepted: %s", ip)
			}
			u, err := parseWebURL("http://" + net.JoinHostPort(ip, "80"))
			if err != nil || Code(validateWebTarget(u, webPublic)) != "ssrf_blocked" {
				t.Fatalf("literal target did not get blocked: %v", err)
			}
		})
	}
	for _, address := range []string{"8.8.8.8", "2606:4700:4700::1111"} {
		if !webIPAllowed(netip.MustParseAddr(address), webPublic) {
			t.Fatal("rejected public address", address)
		}
	}
	for _, host := range []string{"localhost", "LOCALHOST.", "x.localhost", "router.local", "node.internal"} {
		u, _ := parseWebURL("http://" + host)
		if Code(validateWebTarget(u, webPublic)) != "ssrf_blocked" {
			t.Fatal("allowed local name", host)
		}
	}
	for _, address := range []string{"file:///tmp/x", "http://", "https://user:secret@example.com", "https://x\n.example", "https://[fe80::1%25eth0]"} {
		if _, err := parseWebURL(address); err == nil {
			t.Fatal("allowed invalid URL", address)
		}
	}
}

func TestVerifiedWebDialChecksAllAnswersAndPinsEachAttempt(t *testing.T) {
	safe, other, unsafe := netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("198.18.0.1")
	for _, bad := range []netip.Addr{unsafe, netip.MustParseAddr("::ffff:169.254.169.254")} {
		var dialed bool
		dial := verifiedWebDial(webPublic, func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{safe, bad}, nil
		}, func(context.Context, string, string) (net.Conn, error) { dialed = true; return nil, nil })
		if _, err := dial(context.Background(), "tcp", "rebind.example:443"); Code(err) != "ssrf_blocked" || dialed {
			t.Fatalf("mixed DNS triggered a dial: %v", err)
		}
	}
	var queried int
	var attempts []string
	dial := verifiedWebDial(webPublic, func(_ context.Context, network, host string) ([]netip.Addr, error) {
		queried++
		if host != "rebind.example" || network != "ip" {
			t.Fatalf("unexpected resolution: %q %q", network, host)
		}
		if queried > 1 {
			return []netip.Addr{unsafe}, nil
		}
		return []netip.Addr{safe, other}, nil
	}, func(_ context.Context, _, address string) (net.Conn, error) {
		attempts = append(attempts, address)
		return nil, errors.New("fixture dial refused")
	})
	_, _ = dial(context.Background(), "tcp", "rebind.example:443")
	if queried != 1 || !slices.Equal(attempts, []string{"8.8.8.8:443", "1.1.1.1:443"}) {
		t.Fatalf("unexpected DNS/dial sequence: %d %v", queried, attempts)
	}
	if _, err := dial(context.Background(), "tcp", "rebind.example:443"); Code(err) != "ssrf_blocked" || len(attempts) != 2 {
		t.Fatalf("rebinding on the next request was not blocked: %v (%v)", err, attempts)
	}
}

func TestWebFetchRedirectValidatesEveryHop(t *testing.T) {
	for _, tc := range []struct {
		name, location, code string
		wantCalls            int
	}{
		{"metadata", "http://169.254.169.254/latest/", "ssrf_blocked", 1},
		{"userinfo", "https://user@example.net/", "ssrf_blocked", 1},
		{"hop limit", "/next", "upstream_error", 6},
		{"cross origin", "https://example.net/final", "", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{CheckRedirect: webFetchRedirect, Transport: webRoundTrip(func(req *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					req.Header.Set("X-Fixture-Secret", "secret")
				}
				if tc.code == "" && calls == 2 {
					if req.Header.Get("X-Fixture-Secret") != "" || req.Header.Get("Referer") != "" {
						t.Fatal("redirect forwarded sensitive headers")
					}
					return webFixtureResponse(req, 200, "text/plain", "safe"), nil
				}
				resp := webFixtureResponse(req, 302, "text/plain", "")
				resp.Header.Set("Location", tc.location)
				return resp, nil
			})}
			res, err := fetchWeb(context.Background(), client, webFetchArgs{URL: "https://example.com/initial?token=fixture"})
			if calls != tc.wantCalls || err != nil && Code(err) != tc.code || err == nil && tc.code != "" {
				t.Fatalf("calls=%d result=%+v err=%v", calls, res, err)
			}
			if tc.code == "" && (res.FinalURL != tc.location || res.Body != "safe") {
				t.Fatal(res)
			}
		})
	}
}

func TestWebFetchPinsTLSHostAndRejectsRebindingOnRedirect(t *testing.T) {
	var requests atomic.Int32
	fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.TLS.ServerName != "example.com" || !strings.HasPrefix(r.Host, "example.com:") {
			t.Error("verified IP replaced the HTTP host or TLS SNI", r.Host, r.TLS.ServerName)
		}
		http.Redirect(w, r, "/rebind", http.StatusFound)
	}))
	defer fixture.Close()
	tlsConfig := fixture.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	if err := fixture.Certificate().VerifyHostname("example.com"); err != nil {
		t.Fatal(err)
	}
	transport := directWebTransport(webPublic)
	transport.TLSClientConfig = tlsConfig
	host, _ := url.Parse(fixture.URL)
	dialer := &net.Dialer{}
	resolves := 0
	transport.DialContext = verifiedWebDial(webPublic, func(_ context.Context, _, target string) ([]netip.Addr, error) {
		resolves++
		if target != "example.com" {
			t.Fatal("resolved unexpected host", target)
		}
		ip := "8.8.8.8"
		if resolves > 1 {
			ip = "127.0.0.1"
		}
		return []netip.Addr{netip.MustParseAddr(ip)}, nil
	}, func(ctx context.Context, network, target string) (net.Conn, error) {
		if target != net.JoinHostPort("8.8.8.8", host.Port()) {
			t.Fatal("dial did not use only the verified IP", target)
		}
		return dialer.DialContext(ctx, network, host.Host)
	})
	_, err := fetchWeb(t.Context(), &http.Client{Transport: transport, CheckRedirect: webFetchRedirect},
		webFetchArgs{URL: "https://example.com:" + host.Port() + "/start"})
	if Code(err) != "ssrf_blocked" || requests.Load() != 1 || resolves != 2 {
		t.Fatalf("redirect rebinding: http=%d dns=%d err=%v", requests.Load(), resolves, err)
	}
}

func TestWebProxyStaticRouting(t *testing.T) {
	if os.Getenv("ASTERHAND_TEST_WEB_PROXY_CHILD") == "1" {
		assertWebProxyEnvironment(t)
		return
	}
	for _, tc := range []struct{ target, server, override, want string }{
		{"https://www.bing.com/", "proxy:8080", "", "http://proxy:8080"},
		{"https://cn.bing.com/", "http=p:81; https=secure:82", "", "http://secure:82"},
		{"http://www.bing.com/", "http=p:81; https=secure:82", "", "http://p:81"},
		{"https://www.bing.com/", "http=p:81", "", ""},
		{"https://cn.bing.com/", "proxy:8080", "*.BING.com; local", ""},
		{"https://cn.bing.com/", "proxy:8080", "c?.bing.com", ""},
		{"https://myserver/", "proxy:8080", "<local>", ""},
		{"https://www.bing.com/", "proxy:8080", "<local>", "http://proxy:8080"},
		{"https://[2606:4700:4700::1111]/", "proxy:8080", "<local>", "http://proxy:8080"},
	} {
		target, _ := url.Parse(tc.target)
		got, err := staticWebProxy(target, tc.server, tc.override)
		if err != nil || got == nil && tc.want != "" || got != nil && got.String() != tc.want {
			t.Fatalf("%+v: got %v, %v", tc, got, err)
		}
	}
	for rule, want := range map[string]bool{"cn.bing.com": true, ".bing.com": true, "*.bing.com:443": true, "*": true,
		"www.bing.com": false, "*.bing.com:80": false, "notbing.com": false} {
		target, _ := url.Parse("https://cn.bing.com")
		if noProxyMatch(target, rule) != want {
			t.Fatalf("NO_PROXY=%q mismatch", rule)
		}
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWebProxyStaticRouting$")
	cmd.Env = append(os.Environ(), "ASTERHAND_TEST_WEB_PROXY_CHILD=1", "HTTPS_PROXY=http://proxy.example:9999", "NO_PROXY=cn.bing.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("environment proxy fixture: %v\n%s", err, out)
	}
	if directWebTransport(webPublic).Proxy != nil || directWebTransport(webLocal).Proxy != nil {
		t.Fatal("direct clients have a proxy")
	}
}

func assertWebProxyEnvironment(t *testing.T) {
	t.Helper()
	for host, want := range map[string]string{"cn.bing.com": "", "www.bing.com": "http://proxy.example:9999"} {
		req, _ := http.NewRequest(http.MethodGet, "https://"+host, nil)
		got, err := searchWebProxy(req)
		if err != nil || got == nil && want != "" || got != nil && got.String() != want {
			t.Fatalf("environment route for %s: %v %v", host, got, err)
		}
	}
}

func TestSearxDirectAddressClassAndNoRedirect(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/prefix/search" {
			t.Errorf("followed redirect or dropped base path: %v", r.URL)
		}
		http.Redirect(w, r, "/redirected", http.StatusFound)
	}))
	defer server.Close()
	for _, raw := range []string{"http://8.8.8.8", "http://169.254.169.254", "https://[fe80::1]", "http://100.64.0.1", "https://user:p@example.com", "https://example.com/?token=x"} {
		if ValidateWebSearchBaseURL(t.Context(), raw) == nil {
			t.Fatal("invalid SearXNG endpoint accepted", raw)
		}
	}
	w := newWebService()
	_, err := w.execute(context.Background(), WebSearchConfig{Provider: "searxng", BaseURL: server.URL + "/prefix"}, "", webSearchArgs{Query: "fixture", Count: 5})
	if Code(err) != "upstream_error" || hits.Load() != 1 {
		t.Fatalf("SearXNG redirect: hits=%d error=%v", hits.Load(), err)
	}
	for class, bad := range map[webAddressClass]string{webPublic: "192.168.0.1", webLocal: "169.254.169.254"} {
		dial := verifiedWebDial(class, func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr(bad)}, nil
		}, func(context.Context, string, string) (net.Conn, error) {
			t.Fatal("dialed wrong IP class")
			return nil, nil
		})
		if _, err := dial(context.Background(), "tcp", "searx.example:80"); Code(err) != "ssrf_blocked" {
			t.Fatal(err)
		}
	}
}

func TestSearxSaveValidatesPlaintextDNS(t *testing.T) {
	for _, raw := range []string{
		"https://example.com", "http://127.0.0.1:8080", "http://192.168.1.10:8080",
		"http://[::1]:8080", "http://localhost:8080", "http://searx.local", "http://searx.internal",
	} {
		lookup := func(context.Context, string, string) ([]netip.Addr, error) {
			t.Fatalf("unexpected lookup for %s", raw)
			return nil, nil
		}
		if err := validateWebSearchBaseURL(t.Context(), raw, lookup); err != nil {
			t.Fatalf("%s rejected: %v", raw, err)
		}
	}

	for _, tc := range []struct {
		name, code string
		addresses  []string
		lookupErr  error
	}{
		{name: "public", code: "invalid_request", addresses: []string{"8.8.8.8"}},
		{name: "mixed", code: "invalid_request", addresses: []string{"192.168.1.10", "8.8.8.8"}},
		{name: "metadata", code: "invalid_request", addresses: []string{"169.254.169.254"}},
		{name: "empty", code: "invalid_request"},
		{name: "resolver error", code: "invalid_request", lookupErr: errors.New("lookup failed")},
		{name: "local", addresses: []string{"127.0.0.1", "192.168.1.10", "::1", "fd00::1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			lookup := func(ctx context.Context, network, host string) ([]netip.Addr, error) {
				calls++
				deadline, bounded := ctx.Deadline()
				if !bounded || time.Until(deadline) > 2*time.Second || network != "ip" || host != "searx.example" {
					t.Fatalf("lookup deadline=%v, network=%s, host=%s", deadline, network, host)
				}
				var addresses []netip.Addr
				for _, address := range tc.addresses {
					addresses = append(addresses, netip.MustParseAddr(address))
				}
				return addresses, tc.lookupErr
			}
			err := validateWebSearchBaseURL(t.Context(), "http://searx.example/instance", lookup)
			if calls != 1 || (tc.code == "" && err != nil) || (tc.code != "" && Code(err) != tc.code) {
				t.Fatalf("lookups=%d, got %v, want %q", calls, err, tc.code)
			}
		})
	}
}

func TestWebFetchMIMECharsetAndCompression(t *testing.T) {
	for _, tc := range []struct {
		name, body, typ, category, contains string
	}{
		{"GBK header", encodeWebFixture(t, simplifiedchinese.GBK.NewEncoder().String, "网页"), "text/plain; charset=gbk", "text", "网页"},
		{"GB18030 meta", encodeWebFixture(t, simplifiedchinese.GB18030.NewEncoder().String, "<meta charset=gb18030><article>中文</article>"), "text/html", "html", "中文"},
		{"Big5", encodeWebFixture(t, traditionalchinese.Big5.NewEncoder().String, "網頁"), "text/plain; charset=big5", "text", "網頁"},
		{"UTF16", encodeWebFixture(t, unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().String, "网页"), "text/plain; charset=utf-16", "text", "网页"},
		{"JSON", `{"hello":"世界"}`, "application/problem+json", "json", "世界"},
		{"markdown", "# Text", "text/markdown", "markdown", "# Text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: webRoundTrip(func(req *http.Request) (*http.Response, error) {
				return webFixtureResponse(req, 200, tc.typ, tc.body), nil
			})}
			res, err := fetchWeb(context.Background(), client, webFetchArgs{URL: "https://example.com"})
			if err != nil || res.Category != tc.category || !strings.Contains(res.Body, tc.contains) {
				t.Fatalf("%+v %v", res, err)
			}
		})
	}
	for _, typ := range []string{"image/png", "audio/wav", "video/mp4", "application/pdf", "application/zip", "application/octet-stream"} {
		if _, _, _, err := webContentType(typ, nil); Code(err) != "unsupported_content_type" {
			t.Fatal(typ, err)
		}
	}
	for _, coding := range []string{"gzip", "deflate", "raw deflate"} {
		t.Run(coding, func(t *testing.T) {
			var packed bytes.Buffer
			var writer io.WriteCloser
			header := coding
			switch coding {
			case "gzip":
				writer = gzip.NewWriter(&packed)
			case "deflate":
				writer = zlib.NewWriter(&packed)
			case "raw deflate":
				writer, _ = flate.NewWriter(&packed, flate.BestSpeed)
				header = "deflate"
			}
			if _, err := fmt.Fprint(writer, strings.Repeat("x", maxWebBody+1024)); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			resp := &http.Response{Header: http.Header{"Content-Encoding": {header}}, Body: io.NopCloser(&packed)}
			b, truncated, err := readWebBody(resp)
			if err != nil || !truncated || len(b) != maxWebBody {
				t.Fatalf("length=%d truncated=%v error=%v", len(b), truncated, err)
			}
		})
	}
}

func encodeWebFixture(t *testing.T, encode func(string) (string, error), s string) string {
	t.Helper()
	value, err := encode(s)
	if err != nil {
		t.Fatal(err)
	}
	return value
}
