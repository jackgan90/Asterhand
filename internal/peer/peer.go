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
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

type Manager struct {
	chat        chatTransport
	pair        pairingState
	refresh     refreshGroup
	Config      *config.Manager
	Store       *store.Store
	Certificate string
	TLS         tls.Certificate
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
	b, err := os.ReadFile(certPath)
	if err != nil {
		return nil, err
	}
	m := &Manager{Config: c, Store: s, Certificate: string(b), TLS: pair}
	return m, m.restoreFinalization()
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
	t := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: id}, DNSNames: []string{id}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(5, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true, IsCA: true}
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
func (m *Manager) Save(p model.Peer) error {
	var err error
	p.OutboundToken, err = config.Seal(p.OutboundToken)
	if err != nil {
		return err
	}
	return m.Store.Put("peer", p.ID, p)
}
func (m *Manager) Get(id string) (model.Peer, error) {
	var p model.Peer
	err := m.Store.Get("peer", id, &p)
	if err == nil {
		p.OutboundToken, err = config.Unseal(p.OutboundToken)
	}
	return p, err
}
func (m *Manager) List() ([]model.Peer, error) {
	var peers []model.Peer
	err := m.Store.List("peer", &peers)
	if err != nil {
		return nil, err
	}
	for i := range peers {
		peers[i].OutboundToken, err = config.Unseal(peers[i].OutboundToken)
		if err != nil {
			return nil, err
		}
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

func client(p model.Peer) (*http.Client, error) {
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
		MinVersion:       tls.VersionTLS13,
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

// pairClient aligns the single-request deadline with pairExchangeTimeout so
// cold relay handshakes are not cut short by the shorter steady-state budget.
func pairClient(p model.Peer) (*http.Client, error) {
	c, err := client(p)
	if err != nil {
		return nil, err
	}
	c.Timeout = pairExchangeTimeout
	return c, nil
}
func Call(ctx context.Context, p model.Peer, method, path string, input, output any) error {
	c, err := client(p)
	if err != nil {
		return err
	}
	defer c.CloseIdleConnections()
	return callJSON(ctx, c, p, method, path, input, output)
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
	c, err := client(p)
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
// decision against permission changes, revocation, and pairing replacement.
// The callback must never make a network call or wait for a human response.
func (m *Manager) WithApprovalAccess(authenticated model.Peer, fn func(model.Peer) error) error {
	m.pair.mu.Lock()
	defer m.pair.mu.Unlock()
	var p model.Peer
	if err := m.Store.Get("peer", authenticated.ID, &p); err != nil {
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

func (m *Manager) pairedJSON(ctx context.Context, p model.Peer, method, path string, input, output any) error {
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
		return i18n.Wrap("err.peer.connect_failed", map[string]string{"endpoint": p.Endpoint}, err)
	}
	defer release()
	return callJSON(reqCtx, c.regular, p, method, path, input, output)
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
	return call(ctx, c.upload, p, http.MethodPost, "/v2/chat/images", body, int64(len(header)+size), output)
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
	if p.OutboundToken != "" {
		req.Header.Set("Authorization", "Bearer "+p.OutboundToken)
	}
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
func (m *Manager) Authenticate(token string) (model.Peer, error) {
	var peers []model.Peer
	if err := m.Store.List("peer", &peers); err != nil {
		return model.Peer{}, err
	}
	hash := model.Digest([]byte(token))
	for _, p := range peers {
		if !p.Revoked && p.InboundHash == hash {
			return p, nil
		}
	}
	return model.Peer{}, i18n.Err("err.peer.token_invalid_or_revoked")
}
