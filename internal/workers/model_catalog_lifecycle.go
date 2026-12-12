package workers

import (
	"context"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type activeModelProbe struct {
	id         uint64
	harnessID  string
	startEpoch uint64
	cancel     context.CancelFunc
	mu         sync.Mutex
	proc       workerProcess
	killed     bool
	killQueued bool
	killOnce   sync.Once
	killDone   chan struct{}
	killErr    error
}

func newActiveModelProbe(id uint64, harnessID string, startEpoch uint64, cancel context.CancelFunc) *activeModelProbe {
	return &activeModelProbe{
		id:         id,
		harnessID:  harnessID,
		startEpoch: startEpoch,
		cancel:     cancel,
		killDone:   make(chan struct{}),
	}
}

func (ap *activeModelProbe) setProc(p workerProcess) {
	ap.mu.Lock()
	ap.proc = p
	ap.mu.Unlock()
}

func (ap *activeModelProbe) killAsync() {
	ap.killOnce.Do(func() {
		ap.mu.Lock()
		ap.killed = true
		p := ap.proc
		ap.mu.Unlock()
		if p == nil {
			close(ap.killDone)
			return
		}
		go func() {
			ap.killErr = p.Kill()
			close(ap.killDone)
		}()
	})
}

func (ap *activeModelProbe) recordDirectStopError(err error) {
	if ap == nil || err == nil {
		return
	}
	ap.killOnce.Do(func() {
		ap.mu.Lock()
		ap.killed = true
		ap.killErr = err
		ap.mu.Unlock()
		close(ap.killDone)
	})
}

func (ap *activeModelProbe) markKillQueued() {
	if ap == nil {
		return
	}
	ap.mu.Lock()
	ap.killQueued = true
	ap.mu.Unlock()
}

func (ap *activeModelProbe) awaitKill(ctx context.Context) error {
	if ap == nil {
		return nil
	}
	// Prefer an already-completed stop outcome even if ctx has also expired.
	select {
	case <-ap.killDone:
		return ap.killErr
	default:
	}
	var cancelCh <-chan struct{}
	if ctx != nil {
		cancelCh = ctx.Done()
	}
	select {
	case <-ap.killDone:
		return ap.killErr
	case <-cancelCh:
		select {
		case <-ap.killDone:
			return ap.killErr
		default:
			return ErrProcessStopUnconfirmed
		}
	case <-time.After(2 * time.Second):
		select {
		case <-ap.killDone:
			return ap.killErr
		default:
			return ErrProcessStopUnconfirmed
		}
	}
}

func (ap *activeModelProbe) isCleanlyStopped() bool {
	if ap == nil {
		return true
	}
	ap.mu.Lock()
	mustConfirm := ap.killed || ap.killQueued
	ap.mu.Unlock()
	if !mustConfirm {
		return true
	}
	select {
	case <-ap.killDone:
		return ap.killErr == nil
	default:
		return false
	}
}

func (s *Service) registerActiveProbe(harnessID string, flight *modelProbeFlight, cancel context.CancelFunc) (*activeModelProbe, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.closed {
		return nil, automation.Fail("unavailable", "Node is stopping")
	}
	allowed := true
	if s.harnesses != nil {
		_ = s.harnesses.WithWorkerPolicySnapshot(harnessID, func(snap harnesses.WorkerPolicySnapshot) error {
			allowed = flight.matchesPolicy(snap)
			return nil
		})
	}
	if !allowed {
		return nil, automation.Fail("forbidden", "Target harness worker authorization changed before probe start")
	}
	if flight.waiters <= 0 || (flight.flightCtx != nil && flight.flightCtx.Err() != nil) {
		return nil, automation.Fail("cancelled", "Model catalog discovery was cancelled")
	}
	s.nextProbeID++
	ap := newActiveModelProbe(s.nextProbeID, harnessID, flight.startEpoch, cancel)
	if s.activeProbes == nil {
		s.activeProbes = map[uint64]*activeModelProbe{}
	}
	s.activeProbes[ap.id] = ap
	flight.probe = ap
	return ap, nil
}

func (s *Service) unregisterActiveProbe(id uint64) {
	s.mu.Lock()
	ap := s.activeProbes[id]
	delete(s.activeProbes, id)
	if ap != nil && !ap.isCleanlyStopped() {
		s.trackDetachedProbesLocked([]*activeModelProbe{ap})
	}
	s.mu.Unlock()
}

func (s *Service) trackDetachedProbesLocked(probes []*activeModelProbe) {
	kept := s.stoppingProbes[:0]
	for _, ap := range s.stoppingProbes {
		if !ap.isCleanlyStopped() {
			kept = append(kept, ap)
		}
	}
	s.stoppingProbes = kept
	for _, ap := range probes {
		if ap == nil {
			continue
		}
		ap.markKillQueued()
		already := false
		for _, prev := range s.stoppingProbes {
			if prev == ap {
				already = true
				break
			}
		}
		if !already {
			s.stoppingProbes = append(s.stoppingProbes, ap)
		}
	}
}

func (s *Service) detachAllActiveProbesLocked() []*activeModelProbe {
	out := make([]*activeModelProbe, 0, len(s.activeProbes))
	for id, ap := range s.activeProbes {
		out = append(out, ap)
		delete(s.activeProbes, id)
	}
	if len(out) > 0 {
		s.trackDetachedProbesLocked(out)
	}
	return out
}

func (s *Service) revokeModelCatalogLocked(harnessID string, hasPolicy, latestEnabled bool, latestEpoch uint64) []*activeModelProbe {
	var stale []*activeModelProbe
	for id, ap := range s.activeProbes {
		if ap.harnessID != harnessID {
			continue
		}
		if !hasPolicy || !latestEnabled || ap.startEpoch < latestEpoch {
			stale = append(stale, ap)
			delete(s.activeProbes, id)
		}
	}
	if len(stale) > 0 {
		s.trackDetachedProbesLocked(stale)
	}
	for k, e := range s.modelCache {
		if k.harnessID != harnessID {
			continue
		}
		if !hasPolicy || !latestEnabled || e.epoch < latestEpoch {
			delete(s.modelCache, k)
		}
	}
	return stale
}

func cancelDetachedModelProbes(probeCancel context.CancelFunc, probes []*activeModelProbe) {
	if probeCancel != nil {
		probeCancel()
	}
	for _, ap := range probes {
		if ap == nil {
			continue
		}
		if ap.cancel != nil {
			ap.cancel()
		}
		ap.killAsync()
	}
}
