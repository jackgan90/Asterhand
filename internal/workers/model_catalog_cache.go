package workers

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

const (
	modelCatalogTTL          = 5 * time.Minute
	modelCatalogMaxCacheKeys = 16
)

type modelCacheKey struct {
	harnessID     string
	exePath       string
	fileSize      int64
	modUnixNano   int64
	includeHidden bool
}

type modelCacheEntry struct {
	epoch    uint64
	catalog  HarnessModelCatalog
	storedAt time.Time
	lastUsed time.Time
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
			if !flight.matchesPolicy(snap) {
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
