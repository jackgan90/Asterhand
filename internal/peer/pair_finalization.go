package peer

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

// Only the request already confirmed by both people can survive a restart.
// This record is never consulted for normal peer authentication.
type finalization struct {
	Self  string
	View  PairView
	Peer  model.Peer
	Proof string
}

func (m *Manager) restoreFinalization() error {
	var sealed string
	err := m.Store.Get("pair-finalizing", "outgoing", &sealed)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	raw, err := config.Unseal(sealed)
	var v finalization
	if err != nil || json.Unmarshal([]byte(raw), &v) != nil || v.Self != m.Self().ID || !v.View.Finalizing || !v.View.Outgoing || !v.View.Approved {
		return m.Store.FinishPair(nil)
	}
	m.pair.current = &pendingPair{view: v.View, target: v.Peer, proof: v.Proof}
	return nil
}

func (m *Manager) beginFinalization(p *pendingPair) error {
	m.pair.mu.Lock()
	defer m.pair.mu.Unlock()
	if m.pair.current != p || !time.Now().Before(p.view.Expires) {
		return i18n.Err("err.peer.invite_expired")
	}
	view := p.view
	view.Finalizing = true
	data, err := json.Marshal(finalization{m.Self().ID, view, p.target, p.proof})
	if err != nil {
		return err
	}
	sealed, err := config.Seal(string(data))
	if err != nil {
		return err
	}
	if err = m.Store.Put("pair-finalizing", "outgoing", sealed); err != nil {
		return err
	}
	p.view = view
	return nil
}

func (m *Manager) confirm(ctx context.Context, p *pendingPair, view PairView, reject bool) (PairView, error) {
	timeout := pairExchangeTimeout
	if reject {
		timeout = 10 * time.Second // best-effort notification after local cancellation
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	target := p.target
	target.OutboundToken = ""
	if err := m.checkPairCandidate(ctx, target.Endpoint); err != nil {
		return view, err
	}
	// Reuse the pinned connection only for this prepare/commit exchange.
	c, err := pairClient(target)
	if err != nil {
		return view, err
	}
	defer c.CloseIdleConnections()
	d := PairDecision{ID: view.ID, Proof: p.proof, Reject: reject, From: m.Self().ID}
	var ready bool
	if !view.Finalizing {
		err = callJSON(ctx, c, target, "POST", "/v2/pair/confirm", d, &ready)
		if reject {
			return PairView{}, nil
		}
		if key, _, _ := i18n.ErrorDetails(err); key == "err.peer.invite_expired" {
			// A reset or cancellation before either side commits leaves no
			// outcome to reconcile. Release this request for a fresh comparison.
			m.pair.mu.Lock()
			if m.pair.current == p {
				m.pair.current = nil
			}
			m.pair.mu.Unlock()
			return PairView{}, err
		}
		if err != nil || !ready {
			return view, err
		}
		if err = m.beginFinalization(p); err != nil {
			return view, err
		}
		view.Finalizing = true
	}
	d.Commit = true
	d.CheckOnly = !time.Now().Before(view.Expires)
	err = callJSON(ctx, c, target, "POST", "/v2/pair/confirm", d, &ready)
	m.pair.mu.Lock()
	defer m.pair.mu.Unlock()
	if m.pair.current != p {
		return PairView{}, i18n.Err("err.peer.invite_expired")
	}
	if err != nil {
		if key, _, _ := i18n.ErrorDetails(err); key != "err.peer.invite_expired" {
			// Transport failure leaves the final result unknown. Retry exactly
			// this operation from status polling or the background peer sync.
			return view, nil
		}
	}
	if err != nil || !ready {
		if e := m.Store.FinishPair(nil); e != nil {
			return view, e
		}
		m.pair.current = nil
		return PairView{}, i18n.Err("err.peer.invite_expired")
	}
	target = p.target
	target.OutboundToken, err = config.Seal(target.OutboundToken)
	if err != nil {
		return view, err
	}
	if err = m.Store.FinishPair(&target); err != nil {
		return view, err
	}
	p.view.Finalizing, p.view.Paired = false, true
	// Let a reopened dialog observe successful recovery after the original TTL.
	p.view.Expires = time.Now().Add(pairTTL)
	return p.view, nil
}

func (d PairDecision) receipt() string {
	return model.Hash([]string{d.ID, d.From, d.Proof})[:32]
}
