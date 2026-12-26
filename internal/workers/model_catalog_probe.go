package workers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

const (
	maxGlobalModelProbes     = 4
	maxModelProbeItems       = 256
	maxModelProbePages       = 10
	defaultModelProbeTimeout = 20 * time.Second
)

func (s *Service) runModelProbeFlight(adapter ModelCatalogAdapter, flight *modelProbeFlight) {
	key := flight.flightKey.cache
	harnessID := key.harnessID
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
		Executable:    flight.executable,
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
			if !flight.matchesPolicy(snap) {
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

func (s *Service) classifyCancelledProbeWait(harnessID string, flight *modelProbeFlight) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.closed {
		return automation.Fail("unavailable", "Node is stopping")
	}
	if s.harnesses != nil {
		var revoked bool
		_ = s.harnesses.WithWorkerPolicySnapshot(harnessID, func(snap harnesses.WorkerPolicySnapshot) error {
			revoked = !flight.matchesPolicy(snap)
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
			revoked = !flight.matchesPolicy(snap)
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

func spawnProbeProcess(spawn spawnProcessFunc, spawnAdmit spawnWithAdmitFunc, spec ModelProbeSpec, args []string, workdir string) (workerProcess, error) {
	env := sanitizedWorkerEnv()
	if spawnAdmit != nil {
		return spawnAdmit(spec.Executable, args, workdir, env, spec.AdmitResume)
	}
	if spawn != nil {
		mp, err := spawn(spec.Executable, args, workdir, env)
		if err != nil {
			return nil, err
		}
		if spec.AdmitResume != nil {
			if aErr := spec.AdmitResume(mp, func() error { return nil }); aErr != nil {
				_ = mp.Kill()
				return nil, aErr
			}
		}
		return mp, nil
	}
	return defaultSpawnWorkerProcessWithAdmit(spec.Executable, args, workdir, env, spec.AdmitResume)
}
