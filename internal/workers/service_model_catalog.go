package workers

import (
	"context"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

// modelCatalogManager encapsulates model catalog caching, singleflight probe
// deduplication, concurrency slot tracking, and active/stopping probe lifecycle.
// All *Locked methods require the caller to hold Service.mu so policy checks,
// revocation, shutdown, and wg registration stay atomic across Service state.
type modelCatalogManager struct {
	probeCtx          context.Context
	probeCancel       context.CancelFunc
	cache             map[modelCacheKey]*modelCacheEntry
	flights           map[modelFlightKey]*modelProbeFlight
	activeProbes      map[uint64]*activeModelProbe
	stoppingProbes    []*activeModelProbe
	nextProbeID       uint64
	probeGlobalSlots  chan struct{}
	probeHarnessSlots map[string]chan struct{}
}

func newModelCatalogManager() modelCatalogManager {
	probeCtx, probeCancel := context.WithCancel(context.Background())
	return modelCatalogManager{
		probeCtx:          probeCtx,
		probeCancel:       probeCancel,
		cache:             map[modelCacheKey]*modelCacheEntry{},
		flights:           map[modelFlightKey]*modelProbeFlight{},
		activeProbes:      map[uint64]*activeModelProbe{},
		probeGlobalSlots:  make(chan struct{}, maxGlobalModelProbes),
		probeHarnessSlots: map[string]chan struct{}{},
	}
}

func (m *modelCatalogManager) lookupCacheLocked(key modelCacheKey, curEpoch uint64, now time.Time) (HarnessModelCatalog, bool) {
	entry, ok := m.cache[key]
	if !ok || entry == nil {
		return HarnessModelCatalog{}, false
	}
	if entry.epoch != curEpoch || now.Sub(entry.storedAt) >= modelCatalogTTL {
		delete(m.cache, key)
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

func (m *modelCatalogManager) storeCacheLocked(key modelCacheKey, epoch uint64, cat HarnessModelCatalog, now time.Time) {
	if m.cache == nil {
		m.cache = map[modelCacheKey]*modelCacheEntry{}
	}
	if _, exists := m.cache[key]; !exists && len(m.cache) >= modelCatalogMaxCacheKeys {
		var oldestKey modelCacheKey
		var oldestTime time.Time
		first := true
		for k, e := range m.cache {
			if first || e.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = e.lastUsed
				first = false
			}
		}
		if !first {
			delete(m.cache, oldestKey)
		}
	}
	m.cache[key] = &modelCacheEntry{
		epoch:    epoch,
		catalog:  cloneModelCatalog(cat),
		storedAt: now,
		lastUsed: now,
	}
}

func (m *modelCatalogManager) evictHarnessCacheLocked(harnessID string, upToEpoch uint64) {
	for k, e := range m.cache {
		if k.harnessID == harnessID && e.epoch <= upToEpoch {
			delete(m.cache, k)
		}
	}
}

func (m *modelCatalogManager) findFlightLocked(key modelFlightKey, snap harnesses.WorkerPolicySnapshot) *modelProbeFlight {
	flight := m.flights[key]
	if flight == nil || !flight.matchesPolicy(snap) {
		return nil
	}
	return flight
}

// A cache miss can share a refresh, but a refresh must never reuse an older
// ordinary query. The caller starts a new probe only after releasing Service.mu.
func (m *modelCatalogManager) joinFlightLocked(key modelCacheKey, exe string, snap harnesses.WorkerPolicySnapshot, refresh bool) (*modelProbeFlight, bool) {
	if m.flights == nil {
		m.flights = map[modelFlightKey]*modelProbeFlight{}
	}
	flightKey := modelFlightKey{cache: key, isRefresh: refresh}
	flight := m.findFlightLocked(flightKey, snap)
	if flight == nil && !refresh {
		flight = m.findFlightLocked(modelFlightKey{cache: key, isRefresh: true}, snap)
	}
	if flight != nil {
		flight.waiters++
		return flight, false
	}
	baseCtx := m.probeCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(baseCtx)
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
	m.flights[flightKey] = flight
	return flight, true
}

func (m *modelCatalogManager) deleteFlightIfMatchLocked(flight *modelProbeFlight) {
	if m.flights[flight.flightKey] == flight {
		delete(m.flights, flight.flightKey)
	}
}

func (m *modelCatalogManager) cancelFlightWaiterLocked(flight *modelProbeFlight) (bool, *activeModelProbe) {
	flight.waiters--
	lastWaiter := flight.waiters <= 0
	if !lastWaiter {
		return false, nil
	}
	m.deleteFlightIfMatchLocked(flight)
	if flight.flightCancel != nil {
		flight.flightCancel()
	}
	ap := flight.probe
	if ap != nil {
		m.trackDetachedProbesLocked([]*activeModelProbe{ap})
	}
	return true, ap
}

func (m *modelCatalogManager) registerActiveProbeLocked(harnessID string, flight *modelProbeFlight, cancel context.CancelFunc) *activeModelProbe {
	m.nextProbeID++
	ap := newActiveModelProbe(m.nextProbeID, harnessID, flight.startEpoch, cancel)
	if m.activeProbes == nil {
		m.activeProbes = map[uint64]*activeModelProbe{}
	}
	m.activeProbes[ap.id] = ap
	flight.probe = ap
	return ap
}

func (m *modelCatalogManager) unregisterActiveProbeLocked(id uint64) {
	ap := m.activeProbes[id]
	delete(m.activeProbes, id)
	if ap != nil && !ap.isCleanlyStopped() {
		m.trackDetachedProbesLocked([]*activeModelProbe{ap})
	}
}

func (m *modelCatalogManager) trackDetachedProbesLocked(probes []*activeModelProbe) {
	kept := m.stoppingProbes[:0]
	for _, ap := range m.stoppingProbes {
		if !ap.isCleanlyStopped() {
			kept = append(kept, ap)
		}
	}
	m.stoppingProbes = kept
	for _, ap := range probes {
		if ap == nil {
			continue
		}
		ap.markKillQueued()
		already := false
		for _, prev := range m.stoppingProbes {
			if prev == ap {
				already = true
				break
			}
		}
		if !already {
			m.stoppingProbes = append(m.stoppingProbes, ap)
		}
	}
}

func (m *modelCatalogManager) detachAllActiveProbesLocked() (context.CancelFunc, []*activeModelProbe) {
	out := make([]*activeModelProbe, 0, len(m.activeProbes))
	for id, ap := range m.activeProbes {
		out = append(out, ap)
		delete(m.activeProbes, id)
	}
	if len(out) > 0 {
		m.trackDetachedProbesLocked(out)
	}
	return m.probeCancel, out
}

func (m *modelCatalogManager) takeStoppingProbesLocked() []*activeModelProbe {
	out := append([]*activeModelProbe(nil), m.stoppingProbes...)
	m.stoppingProbes = nil
	return out
}

func (m *modelCatalogManager) revokeHarnessLocked(harnessID string, hasPolicy, latestEnabled bool, latestEpoch uint64) []*activeModelProbe {
	var stale []*activeModelProbe
	for id, ap := range m.activeProbes {
		if ap.harnessID != harnessID {
			continue
		}
		if !hasPolicy || !latestEnabled || ap.startEpoch < latestEpoch {
			stale = append(stale, ap)
			delete(m.activeProbes, id)
		}
	}
	if len(stale) > 0 {
		m.trackDetachedProbesLocked(stale)
	}
	for k, e := range m.cache {
		if k.harnessID != harnessID {
			continue
		}
		if !hasPolicy || !latestEnabled || e.epoch < latestEpoch {
			delete(m.cache, k)
		}
	}
	return stale
}

func (m *modelCatalogManager) harnessSlotLocked(harnessID string) chan struct{} {
	if m.probeHarnessSlots == nil {
		m.probeHarnessSlots = map[string]chan struct{}{}
	}
	ch := m.probeHarnessSlots[harnessID]
	if ch == nil {
		ch = make(chan struct{}, 1)
		m.probeHarnessSlots[harnessID] = ch
	}
	return ch
}

func (m *modelCatalogManager) globalSlotLocked() chan struct{} {
	if m.probeGlobalSlots == nil {
		m.probeGlobalSlots = make(chan struct{}, maxGlobalModelProbes)
	}
	return m.probeGlobalSlots
}
