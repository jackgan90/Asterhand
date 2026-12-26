package workers

import (
	"context"

	"github.com/jackgan90/Asterhand/internal/automation/core"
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

func (s *Service) awaitModelProbeFlight(ctx context.Context, flight *modelProbeFlight) (HarnessModelCatalog, error) {
	var cancelCh <-chan struct{}
	if ctx != nil {
		cancelCh = ctx.Done()
	}
	select {
	case <-cancelCh:
		s.cancelModelFlightWaiter(flight)
		if s.isStoppingOrClosed() {
			return HarnessModelCatalog{}, core.Fail("unavailable", "Node is stopping")
		}
		return HarnessModelCatalog{}, core.Fail("cancelled", "Model catalog request was cancelled")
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
	lastWaiter, ap := s.modelCatalog.cancelFlightWaiterLocked(flight)
	s.mu.Unlock()
	if lastWaiter && ap != nil {
		ap.killAsync()
	}
}
