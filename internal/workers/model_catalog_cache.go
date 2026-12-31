package workers

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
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
		return HarnessModelCatalog{}, core.Fail("unavailable", "Node is stopping")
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
			s.modelCatalog.storeCacheLocked(key, flight.startEpoch, fitted, now)
		case "login_required":
			s.modelCatalog.evictHarnessCacheLocked(harnessID, flight.startEpoch)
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
		return HarnessModelCatalog{}, core.Fail("forbidden", "Target harness worker authorization changed during model catalog discovery")
	}
	if commitCtxErr != nil {
		if errors.Is(commitCtxErr, context.DeadlineExceeded) {
			return HarnessModelCatalog{}, core.Fail("probe_timeout", "Model catalog discovery timed out")
		}
		return HarnessModelCatalog{}, core.Fail("cancelled", "Model catalog discovery was cancelled")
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

func cloneModelCatalog(in HarnessModelCatalog) HarnessModelCatalog {
	out := in
	if in.Models != nil {
		out.Models = make([]HarnessModelInfo, len(in.Models))
		for i, m := range in.Models {
			out.Models[i] = m
			if m.SupportedServiceTiers != nil {
				out.Models[i].SupportedServiceTiers = append([]string(nil), m.SupportedServiceTiers...)
			}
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
