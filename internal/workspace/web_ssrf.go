package workspace

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxWebURLRunes         = 2048
	webConnectTimeout      = 10 * time.Second
	searxSaveLookupTimeout = 2 * time.Second
)

type webAddressClass uint8

const (
	webPublic webAddressClass = iota
	webLocal
)

var (
	blockedIPv4 = webPrefixes("0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24",
		"192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4")
	blockedIPv6 = webPrefixes("2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20")
	localRanges = webPrefixes("127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "::1/128", "fc00::/7")
	globalIPv6  = netip.MustParsePrefix("2000::/3")
)

func webPrefixes(values ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(values))
	for _, v := range values {
		out = append(out, netip.MustParsePrefix(v))
	}
	return out
}

func inWebRanges(ip netip.Addr, ranges []netip.Prefix) bool {
	for _, p := range ranges {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func webIPAllowed(ip netip.Addr, class webAddressClass) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if class == webLocal {
		return inWebRanges(ip, localRanges)
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	if ip.Is4() {
		return !inWebRanges(ip, blockedIPv4)
	}
	return globalIPv6.Contains(ip) && !inWebRanges(ip, blockedIPv6)
}

func parseWebURL(raw string) (*url.URL, error) {
	if raw == "" || !utf8.ValidString(raw) || utf8.RuneCountInString(raw) > maxWebURLRunes ||
		strings.ContainsRune(raw, '\\') || strings.ContainsFunc(raw, unicode.IsControl) {
		return nil, fail("invalid_request")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		u.Hostname() == "" || strings.Contains(u.Hostname(), "%") {
		return nil, fail("invalid_request")
	}
	if port := u.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return nil, fail("invalid_request")
		}
	}
	return u, nil
}

func webHost(host string) string {
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func localWebName(host string) bool {
	host = webHost(host)
	return host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal")
}

func validateWebTarget(u *url.URL, class webAddressClass) error {
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Is4In6() || !webIPAllowed(ip, class) {
			return fail("ssrf_blocked")
		}
	} else if class == webPublic && localWebName(host) {
		return fail("ssrf_blocked")
	}
	return nil
}

// A configured HTTP endpoint can only resolve into the local class. HTTPS
// also supports explicitly local names and literals, with normal TLS checks.
func searxEndpoint(raw string) (*url.URL, webAddressClass, error) {
	u, err := parseWebURL(raw)
	if err != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return nil, webPublic, fail("invalid_request")
	}
	class := webPublic
	ip, _ := netip.ParseAddr(u.Hostname())
	if u.Scheme == "http" || localWebName(u.Hostname()) || webIPAllowed(ip, webLocal) {
		class = webLocal
	}
	return u, class, validateWebTarget(u, class)
}

type webLookup func(context.Context, string, string) ([]netip.Addr, error)
type webDial func(context.Context, string, string) (net.Conn, error)

func ValidateWebSearchBaseURL(ctx context.Context, raw string) error {
	return validateWebSearchBaseURL(ctx, raw, net.DefaultResolver.LookupNetIP)
}

func validateWebSearchBaseURL(ctx context.Context, raw string, lookup webLookup) error {
	if raw == "" {
		return nil
	}
	u, _, err := searxEndpoint(raw)
	if err != nil {
		return fail("invalid_request")
	}
	host := u.Hostname()
	if u.Scheme == "https" || localWebName(host) {
		return nil
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, searxSaveLookupTimeout)
	defer cancel()
	ips, err := lookup(ctx, "ip", host)
	if err != nil || ctx.Err() != nil || len(ips) == 0 {
		return fail("invalid_request")
	}
	for _, ip := range ips {
		if !webIPAllowed(ip, webLocal) {
			return fail("invalid_request")
		}
	}
	return nil
}

func verifiedWebDial(class webAddressClass, lookup webLookup, dial webDial) webDial {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fail("ssrf_blocked")
		}
		var ips []netip.Addr
		if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
			ips = []netip.Addr{ip}
		} else {
			if class == webPublic && localWebName(host) {
				return nil, fail("ssrf_blocked")
			}
			ips, err = lookup(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
		}
		if len(ips) == 0 {
			return nil, fail("ssrf_blocked")
		}
		for _, ip := range ips {
			if !webIPAllowed(ip, class) {
				return nil, fail("ssrf_blocked")
			}
		}
		for _, ip := range ips {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var conn net.Conn
			conn, err = dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if err == nil {
				return conn, nil
			}
		}
		return nil, err
	}
}

func newWebTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: webConnectTimeout}
	return &http.Transport{
		DialContext: dialer.DialContext, TLSHandshakeTimeout: webConnectTimeout,
		DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10,
	}
}

func directWebTransport(class webAddressClass) *http.Transport {
	transport := newWebTransport()
	transport.DialContext = verifiedWebDial(class, net.DefaultResolver.LookupNetIP, transport.DialContext)
	return transport
}

func fixedWebTransport() *http.Transport {
	transport := newWebTransport()
	transport.Proxy = searchWebProxy
	return transport
}

type webCallConn struct {
	net.Conn
	stopWatching func() bool
}

func (c webCallConn) Close() error {
	c.stopWatching()
	return c.Conn.Close()
}

type webCallTransport struct {
	*http.Transport
}

func (t webCallTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Transport detaches the dial from request cancellation. The bound
	// dialer and socket below cancel the I/O instead, so RoundTrip waits
	// for connection setup (including proxy CONNECT and TLS) to return.
	return t.Transport.RoundTrip(req.WithContext(context.WithoutCancel(req.Context())))
}

func bindWebTransport(ctx context.Context, rt http.RoundTripper) (http.RoundTripper, func()) {
	template, ok := rt.(*http.Transport)
	if !ok {
		return rt, func() {}
	}
	transport := template.Clone()
	dial := transport.DialContext
	transport.DialContext = func(_ context.Context, network, address string) (net.Conn, error) {
		dialCtx, cancel := context.WithTimeout(ctx, webConnectTimeout)
		defer cancel()
		if err := dialCtx.Err(); err != nil {
			return nil, err
		}
		conn, err := dial(dialCtx, network, address)
		if err != nil {
			return nil, err
		}
		if err := dialCtx.Err(); err != nil {
			_ = conn.Close()
			return nil, err
		}
		stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
		return webCallConn{Conn: conn, stopWatching: stop}, nil
	}
	return webCallTransport{Transport: transport}, transport.CloseIdleConnections
}

func webFetchRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 5 {
		return fail("upstream_error")
	}
	u, err := parseWebURL(req.URL.String())
	if err != nil {
		return fail("ssrf_blocked")
	}
	if err := validateWebTarget(u, webPublic); err != nil {
		return err
	}
	if req.URL.Scheme != via[len(via)-1].URL.Scheme || !strings.EqualFold(req.URL.Host, via[len(via)-1].URL.Host) {
		for key := range req.Header {
			switch key {
			case "Accept", "Accept-Encoding", "User-Agent":
			default:
				req.Header.Del(key)
			}
		}
	}
	return nil
}

func noWebRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func searchWebProxy(req *http.Request) (*url.URL, error) {
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		if os.Getenv(name) != "" {
			return http.ProxyFromEnvironment(req)
		}
	}
	noProxy := os.Getenv("NO_PROXY")
	if noProxy == "" {
		noProxy = os.Getenv("no_proxy")
	}
	if noProxyMatch(req.URL, noProxy) {
		return nil, nil
	}
	return platformWebProxy(req)
}

// NO_PROXY can explicitly bypass WinINET even without an environment proxy URL.
func noProxyMatch(target *url.URL, rules string) bool {
	host, port := webHost(target.Hostname()), target.Port()
	if port == "" {
		port = "443"
		if target.Scheme == "http" {
			port = "80"
		}
	}
	ip, _ := netip.ParseAddr(host)
	for _, rule := range strings.Split(rules, ",") {
		rule = strings.ToLower(strings.TrimSpace(rule))
		if rule == "*" {
			return true
		}
		if prefix, err := netip.ParsePrefix(rule); err == nil {
			if prefix.Contains(ip) {
				return true
			}
			continue
		}
		if withPort, rulePort, err := net.SplitHostPort(rule); err == nil {
			if rulePort != port {
				continue
			}
			rule = withPort
		}
		rule = strings.TrimPrefix(webHost(strings.Trim(rule, "[]")), "*")
		if rule == "" {
			continue
		}
		if check, err := netip.ParseAddr(rule); err == nil {
			if check.Unmap() == ip.Unmap() {
				return true
			}
		} else if host == rule || strings.HasSuffix(host, "."+strings.TrimPrefix(rule, ".")) {
			return true
		}
	}
	return false
}

func staticWebProxy(target *url.URL, server, override string) (*url.URL, error) {
	host := strings.ToLower(target.Hostname())
	for _, pattern := range strings.Split(override, ";") {
		pattern = strings.ToLower(strings.TrimSpace(pattern))
		if pattern == "" {
			continue
		}
		if pattern == "<local>" && !strings.Contains(host, ".") && net.ParseIP(host) == nil {
			return nil, nil
		}
		expr := strings.ReplaceAll(strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*"), `\?`, ".")
		if matched, _ := regexp.MatchString("^"+expr+"$", host); matched {
			return nil, nil
		}
	}
	address := strings.TrimSpace(server)
	if strings.Contains(address, "=") {
		address = ""
		for _, pair := range strings.Split(server, ";") {
			scheme, value, found := strings.Cut(pair, "=")
			if found && strings.EqualFold(strings.TrimSpace(scheme), target.Scheme) {
				address = strings.TrimSpace(value)
				break
			}
		}
	}
	if address == "" {
		return nil, nil
	}
	if !strings.Contains(address, "://") {
		address = "http://" + address
	}
	u, err := parseWebURL(address)
	if err != nil || u.Path != "" && u.Path != "/" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return nil, fail("upstream_error")
	}
	return u, nil
}

func matchesSearchDomain(host string, domains []string) bool {
	host = webHost(host)
	for _, domain := range domains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return len(domains) == 0
}

func bingOrigin(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && (u.Host == "www.bing.com" || u.Host == "cn.bing.com")
}

func bingRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 3 || !bingOrigin(req.URL) {
		return fail("ssrf_blocked")
	}
	return nil
}
