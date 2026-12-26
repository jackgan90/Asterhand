package workspace

import (
	"context"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/workspace/web"
)

const (
	webSearchTool = web.SearchTool
	webFetchTool  = web.FetchTool
)

func isWebTool(name string) bool { return web.IsTool(name) }

func isCancellableBridgeTool(name string) bool {
	return isWebTool(name) || name == readPDFTool || name == readImageTool || name == materializeAttachmentTool
}

func isReadOnlyFileTool(name string) bool {
	return name == "read_file" || name == "list_dir" || name == "search_files"
}

// These calls can be drained on stop and retired after a crash. Attachment
// publication is create-only and a retry checks the digest before reuse.
func isRestartSafeTool(name string) bool {
	return isCancellableBridgeTool(name) || isReadOnlyFileTool(name)
}

func (s *Service) ConfigureWebSearch(policy config.WebSearchPolicy, readKey func(string) (string, error)) {
	s.web.Configure(policy, readKey)
}

// WaitForWebSecretReaders drains readers of the previous snapshot before the
// caller removes its credential. No reader holds this lock during network I/O.
func (s *Service) WaitForWebSecretReaders() {
	s.web.WaitForSecretReaders()
}

func (s *Service) enterWebCall(ctx context.Context, req bridgeRequest, tool, digest string) (context.Context, *schedEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sched.mu.Lock()
	defer s.sched.mu.Unlock()
	if s.turn == "" || req.Run != s.turn || !strings.EqualFold(req.Conversation, s.scope.Conversation) {
		return nil, nil, fail("invalid_turn")
	}
	if !s.enabled || !platformSupported() || s.scope.Policy != s.policy || s.blocked {
		return nil, nil, fail("not_authorized")
	}
	if s.turnCancelled {
		return nil, nil, fail("cancelled")
	}
	c := s.callsByID[req.ID]
	if c == nil || c.op.Scope != s.scope || c.op.Tool != tool || c.webRequestDigest == "" {
		return nil, nil, fail("invalid_call")
	}
	e := c.entry
	if e.admissionClosed || e.phase != PhaseRunning {
		return nil, nil, fail("cancelled")
	}
	if digest != c.webRequestDigest {
		return nil, nil, fail("fingerprint_mismatch")
	}
	if e.webExecuted {
		return nil, nil, fail("duplicate_execution")
	}
	timeout := web.DefaultTimeout
	if req.TimeoutSec > 0 {
		timeout = time.Duration(min(req.TimeoutSec, int(web.MaxTimeout/time.Second))) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	e.webExecuted, e.cancelFn = true, cancel
	e.inflight++
	return ctx, e, nil
}

// closeTurnAdmissionLocked closes the turn before inspecting the scheduler.
// Signal all selected calls before waiting for their work to exit.
func (s *Service) closeTurnAdmissionLocked(turn, reason string, cancellableOnly bool) []string {
	return s.closeAdmissionsLocked(reason, func(e *schedEntry) bool {
		return e.scope.Turn == turn && (!cancellableOnly || isCancellableBridgeTool(e.tool))
	})
}

func (s *Service) closeAdmissionsLocked(reason string, includes func(*schedEntry) bool) []string {
	s.turnCancelled = true
	s.sched.mu.Lock()
	defer s.sched.mu.Unlock()
	var ids []string
	for id, e := range s.sched.entries {
		if e.system || !includes(e) {
			continue
		}
		e.admissionClosed, e.cancelReason = true, reason
		if e.cancelFn != nil {
			e.cancelFn()
		}
		ids = append(ids, id)
	}
	s.sched.broadcastLocked()
	return ids
}

func (s *Service) finishStoppedNonBlockingCalls(ids []string, reason string) error {
	var firstErr error
	for _, id := range ids {
		s.sched.mu.Lock()
		e := s.sched.entries[id]
		var prepared <-chan struct{}
		if e != nil {
			prepared = e.readPrepared
		}
		s.sched.mu.Unlock()
		_ = s.CancelCall(id, reason)
		if prepared != nil {
			<-prepared
			if _, err := s.End(id, "cancelled", reason); err != nil && Code(err) != "not_found" && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (s *Service) closeCancellableCall(e *schedEntry) {
	s.sched.mu.Lock()
	if e.cancelFn != nil {
		e.cancelFn()
		e.cancelFn = nil
	}
	e.inflight--
	s.sched.broadcastLocked()
	s.sched.mu.Unlock()
}

func (s *Service) callWeb(ctx context.Context, req bridgeRequest) (any, error) {
	tool := webFetchTool
	if req.Action == "web/search" {
		tool = webSearchTool
	}
	args, digest, err := web.ParseBridgeArgs(tool, req.WebArgs)
	if err != nil {
		return nil, err
	}
	ctx, entry, err := s.enterWebCall(ctx, req, tool, digest)
	if err != nil {
		return nil, err
	}
	defer s.closeCancellableCall(entry)

	w := s.web
	var cfg web.Config
	var key string
	if tool == webSearchTool {
		cfg, key, err = w.SearchSnapshot()
		if err != nil {
			return nil, err
		}
	} else {
		cfg, _ = w.Snapshot()
	}
	cacheKey := cfg.Revision + ":" + cfg.Provider + ":" + digest
	start := time.Now()
	hit, exists := w.CacheLookup(tool, cacheKey)
	if ctx.Err() != nil {
		return nil, web.HTTPError(ctx, ctx.Err())
	}
	if exists && start.Sub(hit.Saved) < web.CacheTTL {
		return web.StampResult(hit.Value, start, true), nil
	}
	result, err := w.Execute(ctx, cfg, key, args)
	if err != nil || ctx.Err() != nil {
		return nil, web.HTTPError(ctx, err)
	}
	if fetched, ok := result.(web.FetchResult); !ok || !fetched.Truncated {
		s.commitWebCache(ctx, entry, tool, cfg.Revision, cacheKey, result)
	}
	return web.StampResult(result, start, false), nil
}

func (s *Service) commitWebCache(ctx context.Context, e *schedEntry, tool, rev, key string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sched.mu.Lock()
	defer s.sched.mu.Unlock()
	if ctx.Err() != nil || e.admissionClosed || s.turnCancelled {
		return
	}
	s.web.CommitCache(tool, rev, key, value)
}
