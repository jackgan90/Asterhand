package workspace

import (
	"time"
	"unicode/utf8"
)

func validateProgress(steps []Step) error {
	if len(steps) > 20 {
		return fail("progress_limit")
	}
	for _, step := range steps {
		if len(step.Text) > 200 || !utf8.ValidString(step.Text) || (step.Status != "pending" && step.Status != "in_progress" && step.Status != "completed") {
			return fail("progress_limit")
		}
	}
	return nil
}

func (s *Service) Register(req Register) (Operation, error) {
	if !validStrictID(req.ID) || !validStrictID(req.Batch) || req.InputFingerprint == "" || len(req.Tool) > 100 {
		return Operation{}, fail("invalid_request")
	}
	if _, ok := LookupDescriptor(req.Tool); !ok {
		return Operation{}, fail("unsupported_tool")
	}
	if err := validateProgress(req.Progress); err != nil {
		return Operation{}, err
	}
	summary, err := sanitizeSummary(req.Summary)
	if err != nil {
		return Operation{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if (s.turnCancelled || s.platformClosed && isPlatformTool(req.Tool)) && req.Scope.Turn == s.turn {
		return Operation{}, fail("cancelled")
	}
	if prior, ok := s.records[req.ID]; ok {
		if prior.Scope != req.Scope || prior.Tool != req.Tool {
			return Operation{}, fail("identity_conflict")
		}
		return publicOperation(prior), nil
	}
	if !s.enabled || req.Scope.Policy != s.policy || !platformSupported() {
		return Operation{}, fail("not_authorized")
	}
	if s.blocked {
		return Operation{}, fail("reconciliation_required")
	}
	if s.turn == "" || req.Scope != s.scope {
		return Operation{}, fail("busy")
	}
	if s.calls >= MaxCalls {
		return Operation{}, fail("call_limit")
	}
	if err := s.pruneAndReserveActivityLocked(MaxOperationBytes); err != nil {
		return Operation{}, err
	}
	added, err := s.sched.registerCall(req, summary)
	if err != nil {
		return Operation{}, err
	}
	if !added {
		return s.records[req.ID], nil
	}

	s.calls++
	s.registered[req.ID] = true
	s.reservedActivityBytes += MaxOperationBytes
	s.sequence++
	op := Operation{
		ID: req.ID, Scope: req.Scope, Tool: req.Tool, Fingerprint: req.InputFingerprint,
		Sequence: s.sequence, Started: time.Now().UTC(), State: "started", Phase: PhaseRegistered,
		WaitReason: "batch_seal", Changes: []Change{}, Summary: summary, Progress: req.Progress,
	}
	s.records[req.ID] = publicOperation(op)
	s.recordTrace(req.ID, req.Tool, "registered", "", DefaultRoot, "", "")
	return publicOperation(op), nil
}

// registerCall returns true only when it issues a new ticket. The caller
// holds the service lock until the corresponding activity has been recorded.
func (sc *scheduler) registerCall(req Register, summary string) (bool, error) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if existing, ok := sc.entries[req.ID]; ok {
		if existing.inputFingerprint != req.InputFingerprint || existing.scope != req.Scope {
			return false, fail("identity_conflict")
		}
		return false, nil
	}
	if sc.queuedCountLocked() >= sc.maxQueued {
		return false, fail("queue_limit")
	}
	b := sc.batches[req.Batch]
	if b == nil {
		b = &schedBatch{id: req.Batch, scope: req.Scope}
		sc.batches[req.Batch] = b
	} else if b.sealed || b.scope != req.Scope {
		return false, fail("invalid_batch")
	}
	sc.nextTicket++
	entry := &schedEntry{
		id: req.ID, batch: req.Batch, order: req.Order, ticket: sc.nextTicket,
		scope: req.Scope, tool: req.Tool, inputFingerprint: req.InputFingerprint,
		newBytes: req.NewBytes, summary: summary, progress: req.Progress, phase: PhaseRegistered, waitReason: "batch_seal",
	}
	sc.entries[req.ID] = entry
	b.ids = append(b.ids, req.ID)
	return true, nil
}

func (s *Service) abortBatchLocked(batchID, reason string) {
	for _, id := range s.sched.abortBatch(batchID) {
		s.releaseRegisteredSlotLocked(id, reason)
	}
}

func (sc *scheduler) abortBatch(batchID string) []string {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	b := sc.batches[batchID]
	if b == nil {
		return nil
	}
	ids := append([]string(nil), b.ids...)
	delete(sc.batches, batchID)
	for _, id := range ids {
		if e := sc.entries[id]; e != nil && !e.granted {
			sc.releaseEntryLocked(e)
		}
	}
	return ids
}

func (s *Service) releaseRegisteredSlotLocked(id, reason string) {
	if s.reservedActivityBytes >= MaxOperationBytes {
		s.reservedActivityBytes -= MaxOperationBytes
	} else {
		s.reservedActivityBytes = 0
	}
	wasRegistered := s.registered[id]
	delete(s.registered, id)
	if op, ok := s.records[id]; ok && op.State == "started" && s.callsByID[id] == nil {
		if !wasRegistered {
			delete(s.records, id)
			return
		}
		if reason == "" {
			reason = "cancelled"
		}
		if reason == "cancelled" || reason == "runtime_stopped" || reason == "turn_released" {
			op.State = "cancelled"
		} else {
			op.State = "failed"
		}
		s.sequence++
		op.Sequence = s.sequence
		op.Phase = PhaseTerminal
		op.WaitReason = ""
		op.Detail = reason
		op.Finished = time.Now().UTC()
		if rawBytes, err := s.persist(op); err == nil {
			s.journalSizes[id] = int64(len(rawBytes))
		}
		s.records[id] = publicOperation(op)
	}
}
