package web

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

const (
	ConnectTimeout         = 10 * time.Second
	searxSaveLookupTimeout = 2 * time.Second
)

type AddressClass uint8

const (
	Public AddressClass = iota
	Local
)

var (
	blockedIPv4 = parsePrefixes("0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24",
		"192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4")
	blockedIPv6 = parsePrefixes("2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20")
	localRanges = parsePrefixes("127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "::1/128", "fc00::/7")
	globalIPv6  = netip.MustParsePrefix("2000::/3")
)

func parsePrefixes(values ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(values))
	for _, v := range values {
		out = append(out, netip.MustParsePrefix(v))
	}
	return out
}

func inRanges(ip netip.Addr, ranges []netip.Prefix) bool {
	for _, p := range ranges {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func IPAllowed(ip netip.Addr, class AddressClass) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if class == Local {
		return inRanges(ip, localRanges)
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	if ip.Is4() {
		return !inRanges(ip, blockedIPv4)
	}
	return globalIPv6.Contains(ip) && !inRanges(ip, blockedIPv6)
}

func ParseURL(raw string) (*url.URL, error) {
	if raw == "" || !utf8.ValidString(raw) || utf8.RuneCountInString(raw) > rules.URL.MaxRunes ||
		strings.ContainsRune(raw, '\\') || strings.ContainsFunc(raw, unicode.IsControl) {
		return nil, contract.Fail("invalid_request")
	}
	u, err := url.Parse(raw)
	if err != nil || !slices.Contains(rules.URL.Schemes, strings.ToLower(u.Scheme)) || u.User != nil ||
		u.Hostname() == "" || strings.Contains(u.Hostname(), "%") {
		return nil, contract.Fail("invalid_request")
	}
	if port := u.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < rules.URL.MinPort || number > rules.URL.MaxPort {
			return nil, contract.Fail("invalid_request")
		}
	}
	return u, nil
}

func Host(host string) string {
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func LocalName(host string) bool {
	host = Host(host)
	return host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal")
}

func ValidateTarget(u *url.URL, class AddressClass) error {
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Is4In6() || !IPAllowed(ip, class) {
			return contract.Fail("ssrf_blocked")
		}
	} else if class == Public && LocalName(host) {
		return contract.Fail("ssrf_blocked")
	}
	return nil
}

// SearxEndpoint classifies a configured SearXNG base URL. A configured HTTP
// endpoint can only resolve into the local class; HTTPS supports explicitly
// local names and literals as well as public endpoints.
func SearxEndpoint(raw string) (*url.URL, AddressClass, error) {
	u, err := ParseURL(raw)
	if err != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return nil, Public, contract.Fail("invalid_request")
	}
	class := Public
	ip, _ := netip.ParseAddr(u.Hostname())
	if u.Scheme == "http" || LocalName(u.Hostname()) || IPAllowed(ip, Local) {
		class = Local
	}
	return u, class, ValidateTarget(u, class)
}

type LookupFunc func(context.Context, string, string) ([]netip.Addr, error)
type DialFunc func(context.Context, string, string) (net.Conn, error)

func ValidateSearchBaseURL(ctx context.Context, raw string) error {
	return validateSearchBaseURL(ctx, raw, net.DefaultResolver.LookupNetIP)
}

func validateSearchBaseURL(ctx context.Context, raw string, lookup LookupFunc) error {
	if raw == "" {
		return nil
	}
	u, _, err := SearxEndpoint(raw)
	if err != nil {
		return contract.Fail("invalid_request")
	}
	host := u.Hostname()
	if u.Scheme == "https" || LocalName(host) {
		return nil
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, searxSaveLookupTimeout)
	defer cancel()
	ips, err := lookup(ctx, "ip", host)
	if err != nil || ctx.Err() != nil || len(ips) == 0 {
		return contract.Fail("invalid_request")
	}
	for _, ip := range ips {
		if !IPAllowed(ip, Local) {
			return contract.Fail("invalid_request")
		}
	}
	return nil
}

func VerifiedDial(class AddressClass, lookup LookupFunc, dial DialFunc) DialFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, contract.Fail("ssrf_blocked")
		}
		var ips []netip.Addr
		if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
			ips = []netip.Addr{ip}
		} else {
			if class == Public && LocalName(host) {
				return nil, contract.Fail("ssrf_blocked")
			}
			ips, err = lookup(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
		}
		if len(ips) == 0 {
			return nil, contract.Fail("ssrf_blocked")
		}
		for _, ip := range ips {
			if !IPAllowed(ip, class) {
				return nil, contract.Fail("ssrf_blocked")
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

func newTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: ConnectTimeout}
	return &http.Transport{
		DialContext: dialer.DialContext, TLSHandshakeTimeout: ConnectTimeout,
		DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10,
	}
}

func DirectTransport(class AddressClass) *http.Transport {
	transport := newTransport()
	transport.DialContext = VerifiedDial(class, net.DefaultResolver.LookupNetIP, transport.DialContext)
	return transport
}

func FixedTransport() *http.Transport {
	transport := newTransport()
	transport.Proxy = SearchProxy
	return transport
}

type callConn struct {
	net.Conn
	stopWatching func() bool
}

func (c callConn) Close() error {
	c.stopWatching()
	return c.Conn.Close()
}

type callTransport struct {
	*http.Transport
}

func (t callTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Transport detaches the dial from request cancellation. The bound
	// dialer and socket below cancel the I/O instead, so RoundTrip waits
	// for connection setup (including proxy CONNECT and TLS) to return.
	return t.Transport.RoundTrip(req.WithContext(context.WithoutCancel(req.Context())))
}

func BindTransport(ctx context.Context, rt http.RoundTripper) (http.RoundTripper, func()) {
	template, ok := rt.(*http.Transport)
	if !ok {
		return rt, func() {}
	}
	transport := template.Clone()
	dial := transport.DialContext
	transport.DialContext = func(_ context.Context, network, address string) (net.Conn, error) {
		dialCtx, cancel := context.WithTimeout(ctx, ConnectTimeout)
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
		return callConn{Conn: conn, stopWatching: stop}, nil
	}
	return callTransport{Transport: transport}, transport.CloseIdleConnections
}

func FetchRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 5 {
		return contract.Fail("upstream_error")
	}
	u, err := ParseURL(req.URL.String())
	if err != nil {
		return contract.Fail("ssrf_blocked")
	}
	if err := ValidateTarget(u, Public); err != nil {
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

func NoRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func SearchProxy(req *http.Request) (*url.URL, error) {
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		if os.Getenv(name) != "" {
			return http.ProxyFromEnvironment(req)
		}
	}
	noProxy := os.Getenv("NO_PROXY")
	if noProxy == "" {
		noProxy = os.Getenv("no_proxy")
	}
	if NoProxyMatch(req.URL, noProxy) {
		return nil, nil
	}
	return platformProxy(req)
}

// NoProxyMatch checks NO_PROXY rules so they can bypass WinINET without an env proxy URL.
func NoProxyMatch(target *url.URL, rules string) bool {
	host, port := Host(target.Hostname()), target.Port()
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
		rule = strings.TrimPrefix(Host(strings.Trim(rule, "[]")), "*")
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

func StaticProxy(target *url.URL, server, override string) (*url.URL, error) {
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
	u, err := ParseURL(address)
	if err != nil || u.Path != "" && u.Path != "/" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return nil, contract.Fail("upstream_error")
	}
	return u, nil
}

func MatchesSearchDomain(host string, domains []string) bool {
	host = Host(host)
	for _, domain := range domains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return len(domains) == 0
}

func BingOrigin(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && (u.Host == "www.bing.com" || u.Host == "cn.bing.com")
}

func BingRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 3 || !BingOrigin(req.URL) {
		return contract.Fail("ssrf_blocked")
	}
	return nil
}
