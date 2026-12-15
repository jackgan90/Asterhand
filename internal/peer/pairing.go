package peer

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/network"
	"github.com/jackgan90/Asterhand/internal/store"
)

const (
	pairTTL = 3 * time.Minute
	// Bound a two-step exchange separately from the user's comparison window.
	pairExchangeTimeout = 45 * time.Second
)

type PairIdentity struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
}
type PairHello struct {
	ID   string       `json:"id"`
	Node PairIdentity `json:"node"`
}
type PairDecision struct {
	ID        string `json:"id"`
	Proof     string `json:"proof"`
	Reject    bool   `json:"reject"`
	From      string `json:"from"`
	Commit    bool   `json:"commit"`
	CheckOnly bool   `json:"check_only"`
}
type PairView struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Endpoint   string    `json:"endpoint"`
	Number     string    `json:"number"`
	Expires    time.Time `json:"expires"`
	Outgoing   bool      `json:"outgoing"`
	Approved   bool      `json:"approved"`
	Finalizing bool      `json:"finalizing"`
	Paired     bool      `json:"paired"`
}
type pairingState struct {
	mu           sync.Mutex
	until        time.Time
	current      *pendingPair
	starting     *PairHello
	startAddress string
}
type pendingPair struct {
	view    PairView
	target  model.Peer
	proof   string
	sending bool
}

func (m *Manager) Self() PairIdentity {
	c := m.Config.Get()
	return PairIdentity{c.NodeID, c.Name, c.Endpoint}
}
func (m *Manager) OpenWindow() {
	m.pair.mu.Lock()
	defer m.pair.mu.Unlock()
	if p := m.pair.current; p != nil {
		if p.view.Finalizing || (!p.view.Paired && time.Now().Before(p.view.Expires)) {
			return
		}
		m.pair.current = nil
	}
	m.pair.starting = nil
	m.pair.until = time.Now().Add(pairTTL)
}

func (m *Manager) WindowOpen() bool {
	m.pair.mu.Lock()
	defer m.pair.mu.Unlock()
	return time.Now().Before(m.pair.until)
}

func (m *Manager) CloseWindow() {
	m.pair.mu.Lock()
	defer m.pair.mu.Unlock()
	m.pair.until = time.Time{}
	m.pair.starting = nil
	if p := m.pair.current; p != nil && !p.view.Paired && !p.view.Finalizing {
		m.pair.current = nil
	}
}
func (m *Manager) ResetPairing() {
	m.pair.mu.Lock()
	defer m.pair.mu.Unlock()
	m.pair.starting = nil
	if p := m.pair.current; p != nil && !p.view.Finalizing {
		m.pair.current = nil
	}
	m.pair.until = time.Time{}
}

func (m *Manager) Pending() (PairView, time.Time) {
	m.pair.mu.Lock()
	defer m.pair.mu.Unlock()
	p := m.pair.current
	if p == nil || !p.view.Finalizing && !time.Now().Before(p.view.Expires) {
		return PairView{}, m.pair.until
	}
	return p.view, m.pair.until
}

func identity(cert *x509.Certificate) (string, error) {
	id := cert.Subject.CommonName
	if len(id) < 16 || len(id) > 128 || cert.VerifyHostname(id) != nil || cert.CheckSignatureFrom(cert) != nil ||
		time.Now().Before(cert.NotBefore) || time.Now().After(cert.NotAfter) {
		return "", i18n.Err("err.peer.invalid_cert")
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return "", i18n.Err("err.peer.invalid_cert")
		}
	}
	return id, nil
}
func certificateText(cert *x509.Certificate) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
}

// First learn the claimed key without sending any HTTP data. Only the second,
// pinned TLS handshake can start a comparison. No host root is installed.
func candidate(ctx context.Context, address string) (model.Peer, error) {
	if err := endpoint(address); err != nil {
		return model.Peer{}, err
	}
	u, _ := url.Parse(address)
	if net.ParseIP(u.Hostname()) == nil || u.Port() == "" {
		return model.Peer{}, i18n.Err("err.peer.invalid_node_identity")
	}
	ctx, cancel := context.WithTimeout(ctx, TLSHandshakeTimeout)
	defer cancel()
	d := tls.Dialer{Config: &tls.Config{MinVersion: tls.VersionTLS13, CurvePreferences: PeerCurvePreferences(), RootCAs: x509.NewCertPool()}}
	conn, err := d.DialContext(ctx, "tcp", u.Host)
	if conn != nil {
		conn.Close()
	}
	var verify *tls.CertificateVerificationError
	if err != nil && !errors.As(err, &verify) {
		return model.Peer{}, err
	}
	if verify == nil || len(verify.UnverifiedCertificates) != 1 {
		return model.Peer{}, i18n.Err("err.peer.invalid_cert")
	}
	cert := verify.UnverifiedCertificates[0]
	id, err := identity(cert)
	return model.Peer{ID: id, Endpoint: address, Certificate: certificateText(cert)}, err
}

func (m *Manager) checkPairCandidate(ctx context.Context, address string) error {
	if network.AllowsCandidate(ctx, m.Config.Get().PeerListen, address) {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return i18n.Err("err.peer.invalid_node_identity")
}

func (m *Manager) Begin(ctx context.Context, address string) (PairView, error) {
	hello := PairHello{model.ID(), m.Self()}
	m.pair.mu.Lock()
	if p := m.pair.current; p != nil && !p.view.Outgoing && !p.view.Paired && p.target.Endpoint == address && time.Now().Before(p.view.Expires) {
		m.pair.mu.Unlock()
		return m.incomingView(address)
	}
	if !time.Now().Before(m.pair.until) || m.pair.starting != nil {
		m.pair.mu.Unlock()
		return PairView{}, i18n.Err("err.peer.pair_window")
	}
	m.pair.starting, m.pair.startAddress = &hello, address
	m.pair.mu.Unlock()
	defer func() {
		m.pair.mu.Lock()
		defer m.pair.mu.Unlock()
		if m.pair.starting == &hello {
			m.pair.starting = nil
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, pairExchangeTimeout)
	defer cancel()
	if err := m.checkPairCandidate(ctx, address); err != nil {
		return PairView{}, err
	}
	target, err := candidate(ctx, address)
	if err != nil {
		return PairView{}, err
	}
	if target.ID == m.Self().ID {
		return PairView{}, i18n.Err("err.peer.self_pair")
	}
	c, err := pairClient(target)
	if err != nil {
		return PairView{}, err
	}
	c.Transport.(*http.Transport).TLSClientConfig.Certificates = []tls.Certificate{m.TLS}
	defer c.CloseIdleConnections()
	data, _ := json.Marshal(hello)
	req, err := http.NewRequestWithContext(ctx, "POST", address+"/v2/pair/start", bytes.NewReader(data))
	if err != nil {
		return PairView{}, err
	}
	res, err := c.Do(req)
	if err != nil {
		return PairView{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return m.incomingView(address)
	}
	var reply PairIdentity
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&reply); err != nil {
		return PairView{}, err
	}
	if reply.ID != target.ID || reply.Endpoint != address {
		return PairView{}, i18n.Err("err.peer.invalid_node_identity")
	}
	return m.compare(res.TLS, hello, reply, true, time.Time{})
}
func (m *Manager) incomingView(address string) (PairView, error) {
	view, _ := m.Pending()
	if view.ID != "" && !view.Outgoing && view.Endpoint == address {
		return view, nil
	}
	return PairView{}, i18n.Err("err.peer.pair_window")
}
func (m *Manager) Receive(state *tls.ConnectionState, hello PairHello, window time.Time) (PairIdentity, error) {
	self := m.Self()
	_, err := m.compare(state, hello, self, false, window)
	return self, err
}

func (m *Manager) compare(state *tls.ConnectionState, hello PairHello, reply PairIdentity, outgoing bool, window time.Time) (PairView, error) {
	m.pair.mu.Lock()
	defer m.pair.mu.Unlock()
	now := time.Now()
	other := hello.Node
	if outgoing {
		other = reply
	}
	bad := i18n.Err("err.peer.invalid_node_identity")
	if state == nil || len(state.PeerCertificates) != 1 || len(hello.ID) < 16 || len(hello.ID) > 128 ||
		other.ID == m.Self().ID || strings.TrimSpace(other.Name) == "" || len(other.Name) > 256 || endpoint(other.Endpoint) != nil {
		return PairView{}, bad
	}
	cert := state.PeerCertificates[0]
	if id, err := identity(cert); err != nil || id != other.ID {
		return PairView{}, bad
	}
	// Begin admitted this request while the window was open. Closing or
	// replacing the window clears starting, but natural expiry does not.
	if outgoing {
		if m.pair.starting == nil || m.pair.starting.ID != hello.ID {
			return PairView{}, i18n.Err("err.peer.pair_window")
		}
	} else if !now.Before(m.pair.until) || !window.Equal(m.pair.until) {
		return PairView{}, i18n.Err("err.peer.pair_window")
	}
	if !outgoing && m.pair.starting != nil {
		// The same endpoint can start a request in each direction before
		// either response arrives. Keep the lower ID's outgoing handshake.
		if m.pair.startAddress != other.Endpoint || reply.ID < other.ID {
			return PairView{}, i18n.Err("err.peer.pair_busy")
		}
	}
	if old := m.pair.current; old != nil && !old.view.Paired && now.Before(old.view.Expires) {
		return PairView{}, i18n.Err("err.peer.pair_busy")
	}
	// Separate the comparison, confirmation proof and both bearer secrets.
	transcript, _ := json.Marshal([]any{hello, reply})
	key, err := state.ExportKeyingMaterial("EXPORTER-Asterhand-pair-v2", transcript, 100)
	if err != nil {
		return PairView{}, err
	}
	in, out := key[4:36], key[36:68]
	if outgoing {
		in, out = out, in
	}
	p := &pendingPair{
		view: PairView{ID: hello.ID, Name: other.Name, Endpoint: other.Endpoint, Outgoing: outgoing, Expires: now.Add(pairTTL),
			Number: fmt.Sprintf("%06d", binary.BigEndian.Uint32(key[:4])%1000000)},
		target: model.Peer{ID: other.ID, Name: other.Name, Endpoint: other.Endpoint, Certificate: certificateText(cert), PairID: model.ID(), Revision: model.ID(),
			Chat: true, OutboundToken: hex.EncodeToString(out), InboundHash: model.Digest([]byte(hex.EncodeToString(in)))},
		proof: hex.EncodeToString(key[68:]),
	}
	m.pair.current = p
	m.pair.starting = nil
	m.pair.until = time.Time{}
	return p.view, nil
}

func (m *Manager) Approve(ctx context.Context, id string, reject bool) (PairView, error) {
	m.pair.mu.Lock()
	p := m.pair.current
	if p == nil || p.view.ID != id || !p.view.Finalizing && !time.Now().Before(p.view.Expires) {
		m.pair.mu.Unlock()
		return PairView{}, i18n.Err("err.peer.invite_expired")
	}
	// An in-flight commit may already have been accepted by the receiver.
	// Keep the recovery record until that request has finished.
	if p.view.Paired || (p.sending && (!reject || p.view.Finalizing)) {
		v := p.view
		m.pair.mu.Unlock()
		return v, nil
	}
	if reject {
		if p.view.Finalizing {
			// Before expiry the other node might still receive our commit.
			// Afterwards a user can abandon reconciliation with an offline peer.
			if time.Now().Before(p.view.Expires) {
				v := p.view
				m.pair.mu.Unlock()
				return v, nil
			}
			if err := m.Store.FinishPair(nil); err != nil {
				m.pair.mu.Unlock()
				return PairView{}, err
			}
			m.pair.current = nil
			m.pair.mu.Unlock()
			return PairView{}, nil
		}
		m.pair.current = nil
	} else {
		p.view.Approved = true
	}
	v := p.view
	if !v.Outgoing && !reject {
		m.pair.mu.Unlock()
		return v, nil
	}
	p.sending = true
	m.pair.mu.Unlock()
	defer func() {
		m.pair.mu.Lock()
		p.sending = false
		m.pair.mu.Unlock()
	}()
	return m.confirm(ctx, p, v, reject)
}

func (m *Manager) Finish(d PairDecision) (bool, error) {
	m.pair.mu.Lock()
	defer m.pair.mu.Unlock()
	if d.Commit && !d.Reject && d.From != "" {
		// The receiving node can acknowledge a committed request even after
		// its comparison window has expired, without granting anything anew.
		var current model.Peer
		err := m.Store.Get("peer", d.From, &current)
		if err == nil && !current.Revoked && current.PairID == d.receipt() {
			return true, nil
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return false, err
		}
	}
	p := m.pair.current
	if d.CheckOnly || p == nil || !time.Now().Before(p.view.Expires) || d.ID != p.view.ID || p.target.ID != d.From || subtle.ConstantTimeCompare([]byte(d.Proof), []byte(p.proof)) != 1 {
		return false, i18n.Err("err.peer.invite_expired")
	}
	if d.Reject && !p.view.Paired && !p.view.Finalizing {
		m.pair.current = nil
		return false, nil
	}
	if d.Reject || p.view.Outgoing || !p.view.Approved {
		return false, nil
	}
	if !d.Commit {
		return true, nil
	}
	if !p.view.Paired {
		target := p.target
		target.PairID = d.receipt()
		if err := m.Save(target); err != nil {
			return false, err
		}
		p.view.Paired = true
	}
	return true, nil
}

func (m *Manager) Permissions(id, revision string, chat, execute, revoke bool) error {
	return m.SetPermissions(id, revision, Access{Chat: chat, Execute: execute, Revoke: revoke})
}

type Access struct {
	Chat, Execute, Approve, Revoke bool
}

func (m *Manager) SetPermissions(id, revision string, access Access) error {
	chat, execute, revoke := access.Chat, access.Execute, access.Revoke
	m.pair.mu.Lock()
	defer m.pair.mu.Unlock()
	if p := m.pair.current; revoke && p != nil && p.view.Finalizing && p.target.ID == id {
		var existing model.Peer
		if err := m.Store.Get("peer", id, &existing); err != nil {
			return err
		}
		if existing.Revoked || existing.Revision != revision {
			return i18n.Err("err.peer.identity_changed")
		}
		if err := m.Store.FinishPair(nil); err != nil {
			return err
		}
		m.pair.current = nil
	}
	err := m.Store.Modify("peer", id, func(raw []byte) (any, error) {
		var p model.Peer
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.Revoked || revision != p.Revision {
			return nil, i18n.Err("err.peer.identity_changed")
		}
		keepExecution := p.Chat && p.Execute && chat && execute && !revoke
		oldGrant := p.ExecutionGrant()
		p.Chat, p.Execute, p.Revoked, p.Revision = chat && !revoke, chat && execute && !revoke, revoke, model.ID()
		p.Approve = p.Execute && access.Approve
		p.ExecuteGrant = ""
		if keepExecution {
			p.ExecuteGrant = oldGrant
		}
		if revoke {
			p.InboundHash = ""
			p.OutboundToken = ""
		}
		return p, nil
	})
	if err == nil && revoke && m.pair.current != nil && m.pair.current.target.ID == id {
		m.pair.current = nil
	}
	return err
}
