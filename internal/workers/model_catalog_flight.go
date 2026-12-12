package workers

import (
	"context"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type modelFlightKey struct {
	cache     modelCacheKey
	isRefresh bool
}

// The key and launch parameters are fixed at registration. Service.mu guards
// waiters and probe. Closing done publishes catalog and err to all waiters.
type modelProbeFlight struct {
	flightKey    modelFlightKey
	executable   string
	startEpoch   uint64
	manualPath   string
	waiters      int
	flightCtx    context.Context
	flightCancel context.CancelFunc
	probe        *activeModelProbe
	done         chan struct{}
	catalog      HarnessModelCatalog
	err          error
}

func (f *modelProbeFlight) matchesPolicy(snap harnesses.WorkerPolicySnapshot) bool {
	return snap.Enabled && snap.Epoch == f.startEpoch && snap.ManualPath == f.manualPath
}

func (s *Service) findModelFlightLocked(key modelFlightKey, snap harnesses.WorkerPolicySnapshot) *modelProbeFlight {
	flight := s.modelFlights[key]
	if flight == nil || !flight.matchesPolicy(snap) {
		return nil
	}
	return flight
}

// A cache miss can share a refresh, but a refresh must never reuse an older
// ordinary query. The caller starts a new probe only after releasing s.mu.
func (s *Service) joinModelFlightLocked(key modelCacheKey, exe string, snap harnesses.WorkerPolicySnapshot, refresh bool) (*modelProbeFlight, bool) {
	flightKey := modelFlightKey{cache: key, isRefresh: refresh}
	flight := s.findModelFlightLocked(flightKey, snap)
	if flight == nil && !refresh {
		flight = s.findModelFlightLocked(modelFlightKey{cache: key, isRefresh: true}, snap)
	}
	if flight != nil {
		flight.waiters++
		return flight, false
	}

	ctx, cancel := context.WithCancel(s.probeCtx)
	flight = &modelProbeFlight{
		flightKey:    flightKey,
		executable:   exe,
		startEpoch:   snap.Epoch,
		manualPath:   snap.ManualPath,
		waiters:      1,
		flightCtx:    ctx,
		flightCancel: cancel,
		done:         make(chan struct{}),
	}
	s.modelFlights[flightKey] = flight
	s.wg.Add(1)
	return flight, true
}

func (s *Service) awaitModelProbeFlight(ctx context.Context, flight *modelProbeFlight) (HarnessModelCatalog, error) {
	var cancelCh <-chan struct{}
	if ctx != nil {
		cancelCh = ctx.Done()
	}
	select {
	case <-cancelCh:
		s.cancelModelFlightWaiter(flight)
		if s.isStoppingOrClosed() {
			return HarnessModelCatalog{}, automation.Fail("unavailable", "Node is stopping")
		}
		return HarnessModelCatalog{}, automation.Fail("cancelled", "Model catalog request was cancelled")
	case <-flight.done:
		s.mu.Lock()
		flight.waiters--
		s.mu.Unlock()
	}

	if flight.err != nil {
		return HarnessModelCatalog{}, flight.err
	}
	return s.verifyCallerCatalogAccess(flight.flightKey.cache.harnessID, flight)
}

func (s *Service) cancelModelFlightWaiter(flight *modelProbeFlight) {
	s.mu.Lock()
	flight.waiters--
	lastWaiter := flight.waiters <= 0
	var ap *activeModelProbe
	if lastWaiter {
		if s.modelFlights[flight.flightKey] == flight {
			delete(s.modelFlights, flight.flightKey)
		}
		if flight.flightCancel != nil {
			flight.flightCancel()
		}
		ap = flight.probe
		if ap != nil {
			s.trackDetachedProbesLocked([]*activeModelProbe{ap})
		}
	}
	s.mu.Unlock()
	if lastWaiter && ap != nil {
		ap.killAsync()
	}
}
