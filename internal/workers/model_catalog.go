package workers

import (
	"context"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func (s *Service) ListHarnessModels(ctx context.Context, q HarnessModelsQuery) (HarnessModelCatalog, error) {
	harnessID, catalogAdapter, includeHidden, err := s.validateStaticModelCatalogAdapter(q)
	if err != nil {
		return HarnessModelCatalog{}, err
	}
	cached, flight, launchLeader, err := s.prepareModelCatalogCall(ctx, harnessID, includeHidden, q.Refresh)
	if err != nil {
		return HarnessModelCatalog{}, err
	}
	if cached != nil {
		return *cached, nil
	}
	if launchLeader {
		go s.runModelProbeFlight(catalogAdapter, flight)
	}
	return s.awaitModelProbeFlight(ctx, flight)
}

func (s *Service) validateStaticModelCatalogAdapter(q HarnessModelsQuery) (string, ModelCatalogAdapter, bool, error) {
	harnessID := strings.TrimSpace(q.HarnessID)
	if harnessID == "" {
		return "", nil, false, automation.Fail("invalid_parameters", "harness_id is required")
	}
	caps, ok := harnesses.StaticCapabilities(harnessID)
	if !ok {
		return "", nil, false, automation.Fail("not_found", "Unknown harness_id")
	}
	adapter := s.adapters[harnessID]
	if !caps.SupportsWorker || adapter == nil {
		return "", nil, false, automation.Fail("unsupported_worker", "Harness is not supported as a managed worker")
	}
	catalogAdapter, ok := adapter.(ModelCatalogAdapter)
	if !caps.SupportsModelCatalog || !ok {
		return "", nil, false, automation.Fail("unsupported_model_catalog", "Read-only model catalog discovery is not supported for this harness; omit model when calling workers_create or workers_send to use its native default")
	}
	if s.harnesses == nil {
		return "", nil, false, automation.Fail("unavailable", "Harnesses service is unavailable")
	}
	return harnessID, catalogAdapter, q.IncludeHidden && harnessID == harnesses.HarnessCodex, nil
}

// Executable resolution and stat may block. Only join or start a probe after
// rechecking the policy under the service lock.
func (s *Service) prepareModelCatalogCall(ctx context.Context, harnessID string, includeHidden, refresh bool) (
	cached *HarnessModelCatalog, flight *modelProbeFlight, launchLeader bool, err error,
) {
	for attempt := 0; attempt < 2; attempt++ {
		s.mu.Lock()
		if s.stopping || s.closed {
			s.mu.Unlock()
			return nil, nil, false, automation.Fail("unavailable", "Node is stopping")
		}
		initial := s.modelPolicySnapshotLocked(harnessID)
		s.mu.Unlock()
		if !initial.Enabled {
			return nil, nil, false, automation.Fail("forbidden", "Target harness worker authorization is disabled")
		}
		exe, found := s.harnesses.ResolveWorkerExecutable(harnessID, initial.ManualPath)
		key := buildModelCacheKey(harnessID, exe, includeHidden)

		s.mu.Lock()
		if s.stopping || s.closed {
			s.mu.Unlock()
			return nil, nil, false, automation.Fail("unavailable", "Node is stopping")
		}
		snap := s.modelPolicySnapshotLocked(harnessID)
		if !snap.Enabled {
			s.mu.Unlock()
			return nil, nil, false, automation.Fail("forbidden", "Target harness worker authorization is disabled")
		}
		if snap.Epoch != initial.Epoch || snap.ManualPath != initial.ManualPath {
			s.mu.Unlock()
			continue
		}
		if !found || strings.TrimSpace(exe) == "" {
			s.mu.Unlock()
			return nil, nil, false, automation.Fail("unavailable", "Target harness executable was not found")
		}
		if ctx != nil && ctx.Err() != nil {
			s.mu.Unlock()
			return nil, nil, false, automation.Fail("cancelled", "Model catalog request was cancelled")
		}
		if !refresh {
			if hit, ok := s.lookupModelCacheLocked(key, snap.Epoch, s.now().UTC()); ok {
				s.mu.Unlock()
				return &hit, nil, false, nil
			}
		}
		flight, launchLeader = s.joinModelFlightLocked(key, exe, snap, refresh)
		s.mu.Unlock()
		return nil, flight, launchLeader, nil
	}
	return nil, nil, false, automation.Fail("unavailable", "Target harness policy changed concurrently during resolution")
}

func (s *Service) modelPolicySnapshotLocked(harnessID string) harnesses.WorkerPolicySnapshot {
	var snap harnesses.WorkerPolicySnapshot
	_ = s.harnesses.WithWorkerPolicySnapshot(harnessID, func(cur harnesses.WorkerPolicySnapshot) error {
		snap = cur
		return nil
	})
	return snap
}

func (s *Service) verifyCallerCatalogAccess(harnessID string, flight *modelProbeFlight) (HarnessModelCatalog, error) {
	var outErr error
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.closed {
		return HarnessModelCatalog{}, automation.Fail("unavailable", "Node is stopping")
	}
	if s.harnesses != nil {
		_ = s.harnesses.WithWorkerPolicySnapshot(harnessID, func(snap harnesses.WorkerPolicySnapshot) error {
			if !flight.matchesPolicy(snap) {
				outErr = automation.Fail("forbidden", "Target harness worker authorization changed during model catalog discovery")
			}
			return nil
		})
	}
	if outErr != nil {
		return HarnessModelCatalog{}, outErr
	}
	return cloneModelCatalog(flight.catalog), nil
}

func (s *Service) isStoppingOrClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopping || s.closed
}
