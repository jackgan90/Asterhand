package workers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

const (
	modelCatalogTTL          = 5 * time.Minute
	modelCatalogMaxCacheKeys = 16
	maxGlobalModelProbes     = 4
	maxModelCatalogJSONBytes = 44 << 10
	maxModelDescBytes        = 240
	maxModelProbeItems       = 256
	maxModelProbePages       = 10
	defaultModelProbeTimeout = 20 * time.Second
)

type modelCacheKey struct {
	harnessID     string
	exePath       string
	fileSize      int64
	modUnixNano   int64
	includeHidden bool
}

type modelFlightKey struct {
	cache     modelCacheKey
	isRefresh bool
}

type modelCacheEntry struct {
	key      modelCacheKey
	epoch    uint64
	catalog  HarnessModelCatalog
	storedAt time.Time
	lastUsed time.Time
}

type modelProbeFlight struct {
	key          modelCacheKey
	flightKey    modelFlightKey
	isRefresh    bool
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

func (s *Service) isStoppingOrClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopping || s.closed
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

func (s *Service) resolveInitialPolicySnapshot(harnessID string) (harnesses.WorkerPolicySnapshot, string, bool, modelCacheKey, error) {
	s.mu.Lock()
	if s.stopping || s.closed {
		s.mu.Unlock()
		return harnesses.WorkerPolicySnapshot{}, "", false, modelCacheKey{}, automation.Fail("unavailable", "Node is stopping")
	}
	var snap harnesses.WorkerPolicySnapshot
	_ = s.harnesses.WithWorkerPolicySnapshot(harnessID, func(cur harnesses.WorkerPolicySnapshot) error {
		snap = cur
		return nil
	})
	s.mu.Unlock()

	if !snap.Enabled {
		return snap, "", false, modelCacheKey{}, automation.Fail("forbidden", "Target harness worker authorization is disabled")
	}
	exe, found := s.harnesses.ResolveWorkerExecutable(harnessID, snap.ManualPath)
	key := buildModelCacheKey(harnessID, exe, false)
	return snap, exe, found, key, nil
}

func (s *Service) prepareModelCatalogCall(ctx context.Context, q HarnessModelsQuery, harnessID string, includeHidden bool) (
	exe string,
	key modelCacheKey,
	cached *HarnessModelCatalog,
	flight *modelProbeFlight,
	launchLeader bool,
	err error,
) {
	for attempt := 0; attempt < 2; attempt++ {
		snap1, resolvedExe, found, baseKey, rErr := s.resolveInitialPolicySnapshot(harnessID)
		if rErr != nil {
			return "", modelCacheKey{}, nil, nil, false, rErr
		}
		baseKey.includeHidden = includeHidden

		s.mu.Lock()
		if s.stopping || s.closed {
			s.mu.Unlock()
			return "", modelCacheKey{}, nil, nil, false, automation.Fail("unavailable", "Node is stopping")
		}
		var snap2 harnesses.WorkerPolicySnapshot
		_ = s.harnesses.WithWorkerPolicySnapshot(harnessID, func(cur harnesses.WorkerPolicySnapshot) error {
			snap2 = cur
			return nil
		})
		if !snap2.Enabled {
			s.mu.Unlock()
			return "", modelCacheKey{}, nil, nil, false, automation.Fail("forbidden", "Target harness worker authorization is disabled")
		}
		if snap2.Epoch != snap1.Epoch || snap2.ManualPath != snap1.ManualPath {
			s.mu.Unlock()
			continue
		}
		if !found || strings.TrimSpace(resolvedExe) == "" {
			s.mu.Unlock()
			return "", modelCacheKey{}, nil, nil, false, automation.Fail("unavailable", "Target harness executable was not found")
		}
		if ctx != nil && ctx.Err() != nil {
			s.mu.Unlock()
			return "", modelCacheKey{}, nil, nil, false, automation.Fail("cancelled", "Model catalog request was cancelled")
		}

		if !q.Refresh {
			if hitCat, hit := s.lookupModelCacheLocked(baseKey, snap2.Epoch, s.now().UTC()); hit {
				s.mu.Unlock()
				return resolvedExe, baseKey, &hitCat, nil, false, nil
			}
			if existing := s.modelFlights[modelFlightKey{cache: baseKey, isRefresh: false}]; existing != nil && existing.startEpoch == snap2.Epoch && existing.manualPath == snap2.ManualPath {
				flight = existing
			} else if existing := s.modelFlights[modelFlightKey{cache: baseKey, isRefresh: true}]; existing != nil && existing.startEpoch == snap2.Epoch && existing.manualPath == snap2.ManualPath {
				flight = existing
			}
		} else {
			if existing := s.modelFlights[modelFlightKey{cache: baseKey, isRefresh: true}]; existing != nil && existing.startEpoch == snap2.Epoch && existing.manualPath == snap2.ManualPath {
				flight = existing
			}
		}
		if flight == nil {
			fCtx, fCancel := context.WithCancel(s.probeCtx)
			fKey := modelFlightKey{cache: baseKey, isRefresh: q.Refresh}
			flight = &modelProbeFlight{
				key:          baseKey,
				flightKey:    fKey,
				isRefresh:    q.Refresh,
				startEpoch:   snap2.Epoch,
				manualPath:   snap2.ManualPath,
				flightCtx:    fCtx,
				flightCancel: fCancel,
				done:         make(chan struct{}),
			}
			s.modelFlights[fKey] = flight
			s.wg.Add(1)
			launchLeader = true
		}
		flight.waiters++
		s.mu.Unlock()
		return resolvedExe, baseKey, nil, flight, launchLeader, nil
	}
	return "", modelCacheKey{}, nil, nil, false, automation.Fail("unavailable", "Target harness policy changed concurrently during resolution")
}

func (s *Service) ListHarnessModels(ctx context.Context, q HarnessModelsQuery) (HarnessModelCatalog, error) {
	harnessID, catalogAdapter, includeHidden, err := s.validateStaticModelCatalogAdapter(q)
	if err != nil {
		return HarnessModelCatalog{}, err
	}
	exe, key, cached, flight, launchLeader, err := s.prepareModelCatalogCall(ctx, q, harnessID, includeHidden)
	if err != nil {
		return HarnessModelCatalog{}, err
	}
	if cached != nil {
		return *cached, nil
	}
	if launchLeader {
		go s.runModelProbeFlight(catalogAdapter, harnessID, exe, key, flight)
	}

	var cancelCh <-chan struct{}
	if ctx != nil {
		cancelCh = ctx.Done()
	}
	select {
	case <-cancelCh:
		s.releaseModelFlightWaiterCancel(key, flight)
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
	return s.verifyCallerCatalogAccess(harnessID, flight)
}

func (s *Service) releaseModelFlightWaiterCancel(key modelCacheKey, flight *modelProbeFlight) {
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

func (s *Service) verifyCallerCatalogAccess(harnessID string, flight *modelProbeFlight) (HarnessModelCatalog, error) {
	var outErr error
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.closed {
		return HarnessModelCatalog{}, automation.Fail("unavailable", "Node is stopping")
	}
	if s.harnesses != nil {
		_ = s.harnesses.WithWorkerPolicySnapshot(harnessID, func(snap harnesses.WorkerPolicySnapshot) error {
			if !snap.Enabled || snap.Epoch != flight.startEpoch || snap.ManualPath != flight.manualPath {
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

func (s *Service) acquireModelProbeSlots(ctx context.Context, harnessID string, flight *modelProbeFlight) (func(), error) {
	hSem := s.harnessProbeSlot(harnessID)
	gSem := s.globalProbeSlot()
	var (
		gotHarness bool
		gotGlobal  bool
	)
	release := func() {
		if gotGlobal {
			<-gSem
		}
		if gotHarness {
			<-hSem
		}
	}
	select {
	case hSem <- struct{}{}:
		gotHarness = true
	case <-ctx.Done():
		return func() {}, s.classifyCancelledProbeWait(harnessID, flight)
	}
	select {
	case gSem <- struct{}{}:
		gotGlobal = true
	case <-ctx.Done():
		release()
		return func() {}, s.classifyCancelledProbeWait(harnessID, flight)
	}
	return release, nil
}

func (s *Service) classifyCancelledProbeWait(harnessID string, flight *modelProbeFlight) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.closed {
		return automation.Fail("unavailable", "Node is stopping")
	}
	if s.harnesses != nil {
		var revoked bool
		_ = s.harnesses.WithWorkerPolicySnapshot(harnessID, func(snap harnesses.WorkerPolicySnapshot) error {
			revoked = !snap.Enabled || snap.Epoch != flight.startEpoch || snap.ManualPath != flight.manualPath
			return nil
		})
		if revoked {
			return automation.Fail("forbidden", "Target harness worker authorization changed during model catalog discovery")
		}
	}
	return automation.Fail("cancelled", "Model catalog discovery was cancelled")
}

func (s *Service) mapModelProbeError(harnessID string, flight *modelProbeFlight, runCtx context.Context, err error) error {
	if errors.Is(err, ErrProcessStopUnconfirmed) {
		return automation.Fail("probe_failed", "Model catalog probe process stop could not be confirmed")
	}
	if s.isStoppingOrClosed() {
		return automation.Fail("unavailable", "Node is stopping")
	}
	if s.harnesses != nil {
		var revoked bool
		s.mu.Lock()
		_ = s.harnesses.WithWorkerPolicySnapshot(harnessID, func(snap harnesses.WorkerPolicySnapshot) error {
			revoked = !snap.Enabled || snap.Epoch != flight.startEpoch || snap.ManualPath != flight.manualPath
			return nil
		})
		s.mu.Unlock()
		if revoked {
			return automation.Fail("forbidden", "Target harness worker authorization changed during model catalog discovery")
		}
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return automation.Fail("probe_timeout", "Model catalog discovery timed out")
	}
	var autoErr *automation.Error
	if errors.As(err, &autoErr) {
		return autoErr
	}
	if flight.flightCtx != nil && flight.flightCtx.Err() != nil {
		return automation.Fail("cancelled", "Model catalog discovery was cancelled")
	}
	return automation.Fail("probe_failed", "Model catalog discovery failed")
}

func (s *Service) runModelProbeFlight(
	adapter ModelCatalogAdapter,
	harnessID, exe string,
	key modelCacheKey,
	flight *modelProbeFlight,
) {
	defer s.wg.Done()
	defer close(flight.done)

	releaseSlots := func() {}
	finish := func(cat HarnessModelCatalog, err error) {
		releaseSlots()
		s.mu.Lock()
		if s.modelFlights[flight.flightKey] == flight {
			delete(s.modelFlights, flight.flightKey)
		}
		s.mu.Unlock()
		if flight.flightCancel != nil {
			flight.flightCancel()
		}
		flight.catalog = cat
		flight.err = err
	}

	if flight.flightCtx == nil {
		finish(HarnessModelCatalog{}, automation.Fail("unavailable", "Node is stopping"))
		return
	}
	var slotErr error
	releaseSlots, slotErr = s.acquireModelProbeSlots(flight.flightCtx, harnessID, flight)
	if slotErr != nil {
		finish(HarnessModelCatalog{}, slotErr)
		return
	}

	runCtx, runCancel := context.WithTimeout(flight.flightCtx, defaultModelProbeTimeout)
	defer runCancel()

	ap, regErr := s.registerActiveProbe(harnessID, flight, runCancel)
	if regErr != nil {
		finish(HarnessModelCatalog{}, regErr)
		return
	}
	defer s.unregisterActiveProbe(ap.id)

	watchDone := make(chan struct{})
	go func() {
		select {
		case <-runCtx.Done():
			ap.killAsync()
		case <-watchDone:
		}
	}()
	defer close(watchDone)

	spec := ModelProbeSpec{
		Executable:    exe,
		IncludeHidden: key.includeHidden,
		AdmitResume: func(proc workerProcess, resume func() error) error {
			return s.admitModelProbeResume(harnessID, flight, runCtx, ap, proc, resume)
		},
	}

	rawCatalog, err := adapter.ProbeModels(runCtx, spec)
	if err != nil {
		if errors.Is(err, ErrProcessStopUnconfirmed) {
			ap.recordDirectStopError(err)
		}
		finish(HarnessModelCatalog{}, s.mapModelProbeError(harnessID, flight, runCtx, err))
		return
	}

	now := s.now().UTC()
	rawCatalog.HarnessID = harnessID
	rawCatalog.CheckedAt = now
	rawCatalog.AgeSeconds = 0
	rawCatalog.Cached = false
	if rawCatalog.Source == "" {
		rawCatalog.Source = "live_probe"
	}
	// Pre-fit JSON payload outside locks; both ready and login_required honor 44 KiB ceiling.
	rawCatalog = fitModelCatalogBudget(rawCatalog)

	outCatalog, commitErr := s.commitModelProbeOutcome(harnessID, key, flight, runCtx, rawCatalog, now)
	if commitErr != nil {
		finish(HarnessModelCatalog{}, commitErr)
		return
	}
	finish(outCatalog, nil)
}

func (s *Service) commitModelProbeOutcome(
	harnessID string,
	key modelCacheKey,
	flight *modelProbeFlight,
	runCtx context.Context,
	fitted HarnessModelCatalog,
	now time.Time,
) (HarnessModelCatalog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.closed {
		return HarnessModelCatalog{}, automation.Fail("unavailable", "Node is stopping")
	}
	var (
		policyDenied bool
		commitCtxErr error
	)
	commitAction := func() {
		commitCtxErr = runCtx.Err()
		if commitCtxErr != nil {
			return
		}
		switch fitted.Status {
		case "ready":
			s.storeModelCacheLocked(key, flight.startEpoch, fitted, now)
		case "login_required":
			s.evictHarnessModelCacheLocked(harnessID, flight.startEpoch)
		}
	}
	if s.harnesses != nil {
		_ = s.harnesses.WithWorkerPolicySnapshot(harnessID, func(snap harnesses.WorkerPolicySnapshot) error {
			if !snap.Enabled || snap.Epoch != flight.startEpoch || snap.ManualPath != flight.manualPath {
				policyDenied = true
				return nil
			}
			commitAction()
			return nil
		})
	} else {
		commitAction()
	}
	if policyDenied {
		return HarnessModelCatalog{}, automation.Fail("forbidden", "Target harness worker authorization changed during model catalog discovery")
	}
	if commitCtxErr != nil {
		if errors.Is(commitCtxErr, context.DeadlineExceeded) {
			return HarnessModelCatalog{}, automation.Fail("probe_timeout", "Model catalog discovery timed out")
		}
		return HarnessModelCatalog{}, automation.Fail("cancelled", "Model catalog discovery was cancelled")
	}
	return fitted, nil
}

func (s *Service) admitModelProbeResume(
	harnessID string,
	flight *modelProbeFlight,
	runCtx context.Context,
	ap *activeModelProbe,
	proc workerProcess,
	resume func() error,
) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.closed || flight.waiters <= 0 || runCtx.Err() != nil {
		return errors.New("probe cancelled or service stopping")
	}
	if s.harnesses != nil {
		return s.harnesses.WithWorkerPolicySnapshot(harnessID, func(snap harnesses.WorkerPolicySnapshot) error {
			if !snap.Enabled || snap.Epoch != flight.startEpoch || snap.ManualPath != flight.manualPath {
				return errors.New("harness worker authorization revoked")
			}
			if flight.waiters <= 0 || runCtx.Err() != nil {
				return errors.New("probe cancelled or timed out before resume")
			}
			ap.setProc(proc)
			if rErr := resume(); rErr != nil {
				ap.setProc(nil)
				return rErr
			}
			return nil
		})
	}
	ap.setProc(proc)
	if rErr := resume(); rErr != nil {
		ap.setProc(nil)
		return rErr
	}
	return nil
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
			allowed = snap.Enabled && snap.Epoch == flight.startEpoch && snap.ManualPath == flight.manualPath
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

func (s *Service) harnessProbeSlot(harnessID string) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.probeHarnessSlots == nil {
		s.probeHarnessSlots = map[string]chan struct{}{}
	}
	ch := s.probeHarnessSlots[harnessID]
	if ch == nil {
		ch = make(chan struct{}, 1)
		s.probeHarnessSlots[harnessID] = ch
	}
	return ch
}

func (s *Service) globalProbeSlot() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.probeGlobalSlots == nil {
		s.probeGlobalSlots = make(chan struct{}, maxGlobalModelProbes)
	}
	return s.probeGlobalSlots
}

func buildModelCacheKey(harnessID, exe string, includeHidden bool) modelCacheKey {
	canon := exe
	if c, err := harnesses.CanonicalPath(exe); err == nil && c != "" {
		canon = c
	}
	var size int64
	var modNano int64
	if info, err := os.Stat(exe); err == nil && !info.IsDir() {
		size = info.Size()
		modNano = info.ModTime().UnixNano()
	}
	return modelCacheKey{
		harnessID:     harnessID,
		exePath:       strings.ToLower(canon),
		fileSize:      size,
		modUnixNano:   modNano,
		includeHidden: includeHidden,
	}
}

func (s *Service) lookupModelCacheLocked(key modelCacheKey, curEpoch uint64, now time.Time) (HarnessModelCatalog, bool) {
	entry, ok := s.modelCache[key]
	if !ok || entry == nil {
		return HarnessModelCatalog{}, false
	}
	if entry.epoch != curEpoch || now.Sub(entry.storedAt) >= modelCatalogTTL {
		delete(s.modelCache, key)
		return HarnessModelCatalog{}, false
	}
	entry.lastUsed = now
	cat := cloneModelCatalog(entry.catalog)
	cat.Cached = true
	cat.Source = "cache"
	age := int(now.Sub(entry.storedAt).Seconds())
	if age < 0 {
		age = 0
	}
	cat.AgeSeconds = age
	return cat, true
}

func (s *Service) storeModelCacheLocked(key modelCacheKey, epoch uint64, cat HarnessModelCatalog, now time.Time) {
	if s.modelCache == nil {
		s.modelCache = map[modelCacheKey]*modelCacheEntry{}
	}
	if _, exists := s.modelCache[key]; !exists && len(s.modelCache) >= modelCatalogMaxCacheKeys {
		var oldestKey modelCacheKey
		var oldestTime time.Time
		first := true
		for k, e := range s.modelCache {
			if first || e.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = e.lastUsed
				first = false
			}
		}
		if !first {
			delete(s.modelCache, oldestKey)
		}
	}
	s.modelCache[key] = &modelCacheEntry{
		key:      key,
		epoch:    epoch,
		catalog:  cloneModelCatalog(cat),
		storedAt: now,
		lastUsed: now,
	}
}

func (s *Service) evictHarnessModelCacheLocked(harnessID string, upToEpoch uint64) {
	for k, e := range s.modelCache {
		if k.harnessID == harnessID && e.epoch <= upToEpoch {
			delete(s.modelCache, k)
		}
	}
}

func cloneModelCatalog(in HarnessModelCatalog) HarnessModelCatalog {
	out := in
	if in.Models != nil {
		out.Models = make([]HarnessModelInfo, len(in.Models))
		for i, m := range in.Models {
			out.Models[i] = m
			if m.Aliases != nil {
				out.Models[i].Aliases = append([]string(nil), m.Aliases...)
			}
			if m.SupportedReasoningEfforts != nil {
				out.Models[i].SupportedReasoningEfforts = append([]string(nil), m.SupportedReasoningEfforts...)
			}
		}
	}
	if in.Warnings != nil {
		out.Warnings = append([]string(nil), in.Warnings...)
	}
	return out
}

func createIsolatedProbeDir(prefix string) (string, error) {
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	return os.MkdirTemp("", prefix+hex.EncodeToString(rnd[:])+"-")
}

func removeTempDirWithRetry(dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	for attempt := 0; attempt < 5; attempt++ {
		if err := os.RemoveAll(dir); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}
