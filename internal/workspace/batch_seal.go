package workspace

import "github.com/jackgan90/Asterhand/internal/workspace/web"

// SealBatch prepares resource claims outside the locks, then checks the
// batch again before publishing the final arguments and waking waiters.
func (s *Service) SealBatch(req SealBatch) error {
	if !validStrictID(req.Batch) || len(req.Items) == 0 {
		return fail("invalid_batch")
	}
	byID, alreadySealed, err := s.validateBatchSealHeader(req)
	if err != nil || alreadySealed {
		return err
	}
	plans, itemFailures := s.prepareSealPlans(req.Items)
	return s.commitSealedBatch(req.Batch, byID, plans, itemFailures)
}

func (s *Service) validateBatchSealHeader(req SealBatch) (map[string]SealItem, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabled || req.Scope.Policy != s.policy || !platformSupported() {
		return nil, false, fail("not_authorized")
	}
	if s.blocked {
		s.abortBatchLocked(req.Batch, "reconciliation_required")
		return nil, false, fail("reconciliation_required")
	}
	s.sched.mu.Lock()
	b := s.sched.batches[req.Batch]
	if b == nil || b.scope != req.Scope {
		s.sched.mu.Unlock()
		return nil, false, fail("invalid_batch")
	}
	if b.sealed {
		s.sched.mu.Unlock()
		return nil, true, nil
	}
	byID := make(map[string]SealItem, len(req.Items))
	for _, item := range req.Items {
		if _, dup := byID[item.ID]; dup {
			s.sched.mu.Unlock()
			s.abortBatchLocked(req.Batch, "invalid_batch")
			return nil, false, fail("invalid_batch")
		}
		byID[item.ID] = item
	}
	if len(byID) != len(b.ids) {
		s.sched.mu.Unlock()
		s.abortBatchLocked(req.Batch, "invalid_batch")
		return nil, false, fail("invalid_batch")
	}
	s.sched.mu.Unlock()
	return byID, false, nil
}

func resolveBatchSummary(itemSummary, planSummary, existing string) string {
	if s, err := sanitizeSummary(itemSummary); err == nil && s != "" {
		return s
	}
	if planSummary != "" {
		return planSummary
	}
	return existing
}

func (s *Service) prepareSealPlans(items []SealItem) (map[string]PreparedPlan, map[string]string) {
	s.mu.Lock()
	homeRoot := s.homeRoot
	s.mu.Unlock()
	plans := make(map[string]PreparedPlan, len(items))
	itemFailures := make(map[string]string)
	for _, item := range items {
		if item.Aborted {
			continue
		}
		if err := s.permitBridge(bridgeRequest{Action: "begin", Tool: item.Tool, Path: item.Path, Targets: item.Targets}); err != nil {
			itemFailures[item.ID] = Code(err)
			continue
		}
		if item.Fingerprint == "" || item.NewBytes < 0 || item.NewBytes > MaxBatchBytes || len(item.Targets) > MaxTargets {
			itemFailures[item.ID] = "batch_limit"
			continue
		}
		if err := validateProgress(item.Progress); err != nil {
			itemFailures[item.ID] = Code(err)
			continue
		}
		if _, err := sanitizeSummary(item.Summary); err != nil {
			itemFailures[item.ID] = Code(err)
			continue
		}
		if isPlatformTool(item.Tool) && !web.DigestValid(item.PlatformDigest) || isWebTool(item.Tool) && !web.DigestValid(item.WebDigest) {
			itemFailures[item.ID] = "invalid_request"
			continue
		}
		plan, err := PrepareTool(item.Tool, DescriptorInput{PlatformAction: item.PlatformAction, WorkspaceRoot: s.root, HomeRoot: homeRoot, Targets: item.Targets, Path: item.Path, NewBytes: item.NewBytes})
		if err != nil {
			itemFailures[item.ID] = Code(err)
			continue
		}
		plans[item.ID] = plan
	}
	return plans, itemFailures
}

func hasPriorBatchMutation(plan PreparedPlan, priorMutated map[string]bool) bool {
	if plan.Semantic != SemanticFileWrite {
		return false
	}
	for _, t := range plan.Targets {
		if priorMutated[pathKey(t.Path)] {
			return true
		}
	}
	return false
}

// Update entries and activity records under the service and scheduler locks.
// Rejected activities are persisted only after releasing the scheduler lock.
func (s *Service) commitSealedBatch(batchID string, byID map[string]SealItem, plans map[string]PreparedPlan, itemFailures map[string]string) error {
	type rejectedItem struct{ id, tool, fp, summary, reason string }
	var rejected []rejectedItem

	s.mu.Lock()
	defer s.mu.Unlock()
	// Re-check live policy inside commitSealedBatch so revocation racing with
	// prepareSealPlans can still settle aborted/cleanup items but never admit new execution.
	livePolicy := policyForScope(s.scope, s.turnPolicy)
	if !s.enabled || !platformSupported() {
		livePolicy = turnPolicyView{}
	}
	s.sched.mu.Lock()
	b := s.sched.batches[batchID]
	if b == nil {
		s.sched.mu.Unlock()
		return fail("invalid_batch")
	}
	if b.sealed {
		s.sched.mu.Unlock()
		return nil
	}
	for _, id := range b.ids {
		if e := s.sched.entries[id]; e != nil && byID[id].Tool != e.tool {
			s.sched.mu.Unlock()
			s.abortBatchLocked(batchID, "identity_conflict")
			return fail("identity_conflict")
		}
	}
	priorMutated := make(map[string]bool, len(b.ids))
	for _, id := range b.ids {
		e := s.sched.entries[id]
		item := byID[id]
		if e == nil {
			continue
		}
		if failReason, bad := itemFailures[id]; bad {
			s.sched.releaseEntryLocked(e)
			rejected = append(rejected, rejectedItem{id: id, tool: item.Tool, fp: item.Fingerprint, summary: resolveBatchSummary(item.Summary, "", ""), reason: failReason})
			continue
		}
		if item.Aborted || e.admissionClosed || s.turnCancelled {
			reason := item.Reason
			if reason == "" {
				reason = e.cancelReason
			}
			s.sched.releaseEntryLocked(e)
			rejected = append(rejected, rejectedItem{id: id, tool: item.Tool, fp: item.Fingerprint, summary: resolveBatchSummary(item.Summary, "", ""), reason: reason})
			continue
		}
		plan := plans[id]
		if !livePolicy.permitsPlan(item.Tool, plan) {
			s.sched.releaseEntryLocked(e)
			rejected = append(rejected, rejectedItem{id: id, tool: item.Tool, fp: item.Fingerprint, summary: resolveBatchSummary(item.Summary, plan.Summary, e.summary), reason: "not_authorized"})
			continue
		}
		if hasPriorBatchMutation(plan, priorMutated) {
			s.sched.releaseEntryLocked(e)
			rejected = append(rejected, rejectedItem{id: id, tool: item.Tool, fp: item.Fingerprint, summary: resolveBatchSummary(item.Summary, plan.Summary, e.summary), reason: "conflicting_batch_write"})
			s.recordTrace(id, item.Tool, "rejected", "", DefaultRoot, "conflicting_batch_write", "")
			continue
		}
		if plan.Modifying {
			for _, t := range plan.Targets {
				priorMutated[pathKey(t.Path)] = true
			}
		}
		s.sched.applyClaimFaults(&plan)
		sum := resolveBatchSummary(item.Summary, plan.Summary, e.summary)
		e.plan, e.fingerprint, e.newBytes, e.summary, e.progress = plan, item.Fingerprint, item.NewBytes, sum, item.Progress
		e.webRequestDigest = item.WebDigest
		e.platformAction, e.platformDigest, e.platformOutcome = item.PlatformAction, item.PlatformDigest, PlatformNone
		e.sealed, e.waitReason = true, ""
		if op, ok := s.records[id]; ok {
			s.sequence++
			op.Sequence = s.sequence
			op.Tool, op.Fingerprint, op.Summary, op.Progress, op.WaitReason = item.Tool, item.Fingerprint, sum, item.Progress, ""
			s.records[id] = op
		}
		s.recordTrace(id, item.Tool, "sealed", "", DefaultRoot, "", "")
	}
	b.sealed = true
	s.sched.pruneBatchIfEmptyLocked(batchID, b)
	s.sched.broadcastLocked()
	s.sched.mu.Unlock()
	for _, r := range rejected {
		if op, ok := s.records[r.id]; ok && op.State == "started" {
			if r.tool != "" {
				op.Tool = r.tool
			}
			if r.fp != "" {
				op.Fingerprint = r.fp
			}
			if r.summary != "" {
				op.Summary = r.summary
			}
			s.records[r.id] = op
		}
		s.releaseRegisteredSlotLocked(r.id, r.reason)
	}
	return nil
}
