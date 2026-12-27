package peer

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/network"
	"github.com/jackgan90/Asterhand/internal/store"
)

type Manager struct {
	chat         chatTransport
	health       peerHealthCache
	groupMu      sync.Mutex
	joins        joinState
	OnAccess     func(model.Peer, Access)
	OnChange     func()
	Ready        func() bool
	Candidates   func(context.Context, string) ([]network.Device, error)
	Reachability func(context.Context, string, string) (bool, bool)
	refresh      refreshGroup
	Config       *config.Manager
	Store        *store.Store
	Certificate  string
	TLS          tls.Certificate
}

const (
	ReachabilityUnknown     = ""
	ReachabilityOnline      = "online"
	ReachabilityOffline     = "offline"
	ReachabilityUnreachable = "unreachable"

	peerHealthTTL = 60 * time.Second
)

type peerHealth struct {
	key    [2]string
	online bool
	at     time.Time
}

type peerHealthCache struct {
	mu      sync.Mutex
	entries map[string]peerHealth
}

func (c *peerHealthCache) record(p model.Peer, online bool, now time.Time) {
	if p.ID == "" || p.PairID == "" || p.Endpoint == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]peerHealth)
	}
	if len(c.entries) >= 256 {
		for id, entry := range c.entries {
			if now.Sub(entry.at) > peerHealthTTL {
				delete(c.entries, id)
			}
		}
	}
	c.entries[p.ID] = peerHealth{key: [2]string{p.PairID, p.Endpoint}, online: online, at: now}
}

func (c *peerHealthCache) lookup(p model.Peer, now time.Time) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[p.ID]
	if !ok || entry.key != [2]string{p.PairID, p.Endpoint} || now.Sub(entry.at) > peerHealthTTL {
		return false, false
	}
	return entry.online, true
}

func Open(c *config.Manager, s *store.Store) (*Manager, error) {
	certPath, keyPath := filepath.Join(c.Home, "node.crt"), filepath.Join(c.Home, "node.key")
	if _, err := os.Stat(certPath); errors.Is(err, os.ErrNotExist) {
		if _, keyErr := os.Stat(keyPath); keyErr == nil {
			return nil, i18n.Err("err.peer.cert_missing_key_present")
		}
		if err = createCertificate(c.Get().NodeID, certPath, keyPath); err != nil {
			return nil, err
		}
	}
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}
	m := &Manager{Config: c, Store: s, Certificate: certificateText(cert), TLS: pair}
	m.Candidates = network.Candidates
	m.Reachability = network.EndpointReachability
	return m, nil
}
func createCertificate(id, certPath, keyPath string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return err
	}
	t := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: id}, DNSNames: []string{id}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(5, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}, BasicConstraintsValid: true, IsCA: true}
	der, err := x509.CreateCertificate(rand.Reader, t, t, &key.PublicKey, key)
	if err != nil {
		return err
	}
	priv, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	if err = config.AtomicFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv}), 0600); err != nil {
		return err
	}
	return config.AtomicFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600)
}
func endpoint(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return i18n.Err("err.peer.endpoint_https_host_port")
	}
	return nil
}

func (m *Manager) Get(id string) (model.Peer, error) {
	var p model.Peer
	err := m.Store.Get(store.BucketPeer, id, &p)
	return p, err
}

// VerifyActive reloads p from the store and reports whether the same pairing
// relationship is still active (exists, not revoked, non-empty matching PairID).
// A missing, revoked, or replaced pairing returns (current, false, nil); only
// unexpected storage errors return a non-nil error.
func (m *Manager) VerifyActive(p model.Peer) (model.Peer, bool, error) {
	if p.ID == "" || p.PairID == "" {
		return model.Peer{}, false, nil
	}
	current, err := m.Get(p.ID)
	if errors.Is(err, store.ErrNotFound) {
		return model.Peer{}, false, nil
	}
	if err != nil {
		return model.Peer{}, false, err
	}
	if current.Revoked || current.PairID != p.PairID {
		return current, false, nil
	}
	return current, true, nil
}

func (m *Manager) List() ([]model.Peer, error) {
	var peers []model.Peer
	err := m.Store.List(store.BucketPeer, &peers)
	if err != nil {
		return nil, err
	}
	return peers, nil
}

// TLSHandshakeTimeout allows for cold connections over a Tailscale relay.
const TLSHandshakeTimeout = 20 * time.Second

// PeerCurvePreferences keeps TLS 1.3 key shares within Tailscale's 1280-byte
// MTU so cold handshakes over high-latency DERP relays avoid fragmentation.
func PeerCurvePreferences() []tls.CurveID {
	return []tls.CurveID{tls.X25519, tls.CurveP256}
}

func (m *Manager) client(p model.Peer) (*http.Client, error) {
	if err := endpoint(p.Endpoint); err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(p.Certificate)) {
		return nil, i18n.Err("err.peer.invalid_cert")
	}
	block, _ := pem.Decode([]byte(p.Certificate))
	if block == nil {
		return nil, i18n.Err("err.peer.invalid_cert")
	}
	tlsConfig := &tls.Config{
		Certificates: []tls.Certificate{m.TLS}, MinVersion: tls.VersionTLS13,
		CurvePreferences: PeerCurvePreferences(),
		RootCAs:          roots,
		ServerName:       p.ID,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 || !bytes.Equal(block.Bytes, state.PeerCertificates[0].Raw) {
				return i18n.Err("err.peer.identity_changed")
			}
			return nil
		},
	}
	transport := &http.Transport{
		TLSClientConfig:       tlsConfig,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   TLSHandshakeTimeout,
		MaxConnsPerHost:       4,
		MaxIdleConns:          2,
		IdleConnTimeout:       time.Minute,
		ResponseHeaderTimeout: 20 * time.Second,
	}
	return &http.Client{Transport: transport, Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return i18n.Err("err.peer.redirect_forbidden") }}, nil
}

// Share connections between chat, previews and reply polling. Uploads need
// their own processing deadline, never a mutation of an active Transport.
type chatTransport struct {
	mu      sync.Mutex
	clients map[string]*peerClients
}

type peerClients struct {
	key             [3]string
	regular, upload *http.Client
	last            time.Time
	fileRange       atomic.Int64

	// Coalesce cold TLS/HTTP2 handshakes (including reconnects after peer
	// restart) without blocking HTTP/1.1 peers on slow response bodies: hold a
	// peer's header gate until the request finishes TLS/ALPN, registers any new
	// HTTP/2 connection in the pool, and writes headers.
	gateMu sync.Mutex
	gate   chan struct{}
}

func (c *peerClients) enterHeaderGate(ctx context.Context) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return ctx, func() {}, err
	}
	for {
		c.gateMu.Lock()
		wait := c.gate
		if wait == nil {
			done := make(chan struct{})
			c.gate = done
			c.gateMu.Unlock()

			var once sync.Once
			release := func() {
				once.Do(func() {
					c.gateMu.Lock()
					if c.gate == done {
						c.gate = nil
					}
					close(done)
					c.gateMu.Unlock()
				})
			}
			traced := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
				WroteHeaders: release,
			})
			return traced, release, nil
		}
		c.gateMu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx, func() {}, ctx.Err()
		}
	}
}

func (t *chatTransport) forget(id string) {
	if c := t.clients[id]; c != nil {
		c.regular.CloseIdleConnections()
		c.upload.CloseIdleConnections()
		delete(t.clients, id)
	}
}

const UploadTimeout = wire.ImageUploadTimeout

func (m *Manager) clientsFor(p model.Peer) (*peerClients, error) {
	t := &m.chat
	key := [3]string{p.PairID, p.Endpoint, p.Certificate}
	t.mu.Lock()
	defer t.mu.Unlock()
	if c := t.clients[p.ID]; c != nil && c.key == key {
		c.last = time.Now()
		return c, nil
	}
	c, err := m.client(p)
	if err != nil {
		return nil, err
	}
	t.forget(p.ID)
	if t.clients == nil {
		t.clients = make(map[string]*peerClients)
	}
	if len(t.clients) >= 16 {
		var oldest string
		for id, entry := range t.clients {
			if oldest == "" || entry.last.Before(t.clients[oldest].last) {
				oldest = id
			}
		}
		t.forget(oldest)
	}
	upload := *c
	tr := c.Transport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = UploadTimeout
	upload.Transport, upload.Timeout = tr, UploadTimeout
	entry := &peerClients{key: key, regular: c, upload: &upload, last: time.Now()}
	t.clients[p.ID] = entry
	return entry, nil
}

func (m *Manager) CallChat(ctx context.Context, p model.Peer, input, output any) error {
	return m.pairedJSON(ctx, p, http.MethodPost, "/v2/chat", input, output)
}

func (m *Manager) CallApproval(ctx context.Context, p model.Peer, input, output any) error {
	return m.pairedJSON(ctx, p, http.MethodPost, "/v2/chat/approvals", input, output)
}

// WithApprovalAccess serializes the final authorization and local ticket
// decision against permission changes, revocation, and relationship replacement.
// The callback must never make a network call or wait for a human response.
func (m *Manager) WithApprovalAccess(authenticated model.Peer, fn func(model.Peer) error) error {
	m.groupMu.Lock()
	defer m.groupMu.Unlock()
	var p model.Peer
	if err := m.Store.Get(store.BucketPeer, authenticated.ID, &p); err != nil {
		return err
	}
	if p.Revoked || p.PairID == "" || p.PairID != authenticated.PairID ||
		p.Revision == "" || p.Revision != authenticated.Revision || !p.Chat || !p.Execute || !p.Approve {
		return i18n.Err("err.peer.chat_denied")
	}
	return fn(p)
}

func (m *Manager) CallReplies(ctx context.Context, p model.Peer, input, output any) error {
	return m.pairedJSON(ctx, p, http.MethodPost, "/v2/chat/replies", input, output)
}

// ReachableHint returns an advisory reachability hint for p without dialing
// the remote peer: "offline" when the network layer explicitly reports the
// device offline, "unreachable" when a recent transport call failed, "online"
// when a recent call reached the peer, or "" when unknown.
func (m *Manager) ReachableHint(ctx context.Context, p model.Peer) string {
	if p.Revoked || p.PairID == "" || p.Endpoint == "" {
		return ReachabilityUnknown
	}
	listener := m.Config.Get().PeerListen
	if listener == "" {
		return ReachabilityUnknown
	}
	probe := m.Reachability
	if probe == nil {
		probe = network.EndpointReachability
	}
	if online, known := probe(ctx, listener, p.Endpoint); known && !online {
		return ReachabilityOffline
	}
	if online, ok := m.health.lookup(p, time.Now()); ok {
		if online {
			return ReachabilityOnline
		}
		return ReachabilityUnreachable
	}
	return ReachabilityUnknown
}

func (m *Manager) pairedJSON(ctx context.Context, p model.Peer, method, path string, input, output any) error {
	if !network.AllowsCandidate(ctx, m.Config.Get().PeerListen, p.Endpoint) {
		return i18n.Err("err.peer.invalid_node_identity")
	}
	c, err := m.clientsFor(p)
	if err != nil {
		return err
	}
	callCtx := ctx
	if c.regular.Timeout > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, c.regular.Timeout)
		defer cancel()
	}
	reqCtx, release, err := c.enterHeaderGate(callCtx)
	if err != nil {
		if ctx.Err() == nil {
			m.health.record(p, false, time.Now())
		}
		return i18n.Wrap("err.peer.connect_failed", map[string]string{"endpoint": p.Endpoint}, err)
	}
	defer release()
	err = callJSON(reqCtx, c.regular, p, method, path, input, output)
	if err == nil || ReceivedResponse(err) {
		m.health.record(p, true, time.Now())
	} else if ctx.Err() == nil {
		m.health.record(p, false, time.Now())
	}
	return err
}

func callJSON(ctx context.Context, c *http.Client, p model.Peer, method, path string, input, output any) error {
	var body io.Reader
	if input != nil {
		b, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	return call(ctx, c, p, method, path, body, 0, output)
}

// SendChatImage streams one immutable file on the existing authenticated
// transport. The JSON metadata line is bounded separately from the raw bytes.
func (m *Manager) SendChatImage(ctx context.Context, p model.Peer, metadata any, src io.Reader, size int, output any) error {
	return m.sendAttachment(ctx, p, "/v2/chat/images", metadata, src, size, output)
}

// NextFileRange starts conservatively on an unmeasured connection. Replacing
// a pairing, endpoint or TLS certificate also resets the estimate.
func (m *Manager) NextFileRange(p model.Peer) int {
	c, err := m.clientsFor(p)
	if err == nil {
		if n := c.fileRange.Load(); n > 0 {
			return int(n)
		}
	}
	return 64 << 10
}

// Aim for a progress update every few seconds even over a slow relay.
// On timeout the next retry can make progress with a smaller block.
func nextFileRange(size int, elapsed time.Duration, failed bool) int {
	const minimum = 16 << 10
	if failed {
		return minimum
	}
	bytes := int64(size) * int64(4*time.Second) / int64(max(elapsed, time.Millisecond))
	return int(max(minimum, min(bytes, wire.PeerFileChunk)))
}

// SendChatFile sends one bounded range. The upload deadline applies to this
// range only, so a progressing transfer has no whole-file time limit.
func (m *Manager) SendChatFile(ctx context.Context, p model.Peer, metadata any, src io.Reader, size int, output any) error {
	if size < 0 || size > wire.PeerFileChunk {
		return i18n.Err("err.chatfile.limit")
	}
	return m.sendAttachment(ctx, p, "/v2/chat/files", metadata, src, size, output)
}

func (m *Manager) sendAttachment(ctx context.Context, p model.Peer, path string, metadata any, src io.Reader, size int, output any) error {
	if !network.AllowsCandidate(ctx, m.Config.Get().PeerListen, p.Endpoint) {
		return i18n.Err("err.peer.invalid_node_identity")
	}
	c, err := m.clientsFor(p)
	if err != nil {
		return err
	}
	header, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	header = append(header, '\n')
	body := io.MultiReader(bytes.NewReader(header), src)
	start := time.Now()
	err = call(ctx, c.upload, p, http.MethodPost, path, body, int64(len(header)+size), output)
	if path == "/v2/chat/files" && size > 0 {
		c.fileRange.Store(int64(nextFileRange(size, time.Since(start), err != nil)))
	}
	return err
}

type responseError struct{ error }

func (e responseError) Unwrap() error { return e.error }

// ReceivedResponse distinguishes a rejected query from an unreachable node.
func ReceivedResponse(err error) bool {
	var status responseError
	return errors.As(err, &status)
}

func call(ctx context.Context, c *http.Client, p model.Peer, method, path string, body io.Reader, streamSize int64, output any) error {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(p.Endpoint, "/")+path, body)
	if err != nil {
		return err
	}
	if streamSize > 0 {
		req.ContentLength = streamSize
		req.Header.Set("Content-Type", "application/octet-stream")
	} else {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Asterhand-Group", p.GroupID)
	req.Header.Set("X-Asterhand-Relation", p.PairID)
	res, err := c.Do(req)
	if err != nil {
		return i18n.Wrap("err.peer.connect_failed", map[string]string{"endpoint": p.Endpoint}, err)
	}
	defer res.Body.Close()
	const responseLimit = 2 * 1024 * 1024
	b, err := io.ReadAll(io.LimitReader(res.Body, responseLimit+1))
	if err != nil {
		return err
	}
	if len(b) > responseLimit {
		return i18n.Err("err.peer.response_oversized")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var failure struct {
			Error       string            `json:"error"`
			MessageKey  string            `json:"message_key"`
			MessageArgs map[string]string `json:"message_args"`
		}
		json.Unmarshal(b, &failure)
		if failure.MessageKey != "" && i18n.HasKey(failure.MessageKey) {
			return responseError{i18n.ErrArgs(failure.MessageKey, failure.MessageArgs)}
		}
		if failure.Error == "" {
			failure.Error = res.Status
		}
		return responseError{errors.New(failure.Error)}
	}
	if output != nil {
		return json.Unmarshal(b, output)
	}
	return nil
}

func (m *Manager) Call(ctx context.Context, p model.Peer, method, path string, input, output any) error {
	return m.pairedJSON(ctx, p, method, path, input, output)
}
