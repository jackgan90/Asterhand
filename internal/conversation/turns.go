package conversation

import (
	"context"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
)

func legacyRequestDigest(request Request) string {
	if len(request.ImageIDs) > 0 {
		return attachmentDigest(request)
	}
	return model.Hash(struct {
		Target       Target
		Conversation string
		Text         string
		Revision     uint64
	}{request.Target, request.Conversation, request.Text, request.DraftRevision})
}

func requestDigest(request Request) string {
	return "v2:" + model.Hash(struct {
		Target          Target
		Conversation    string
		Text            string
		Revision        uint64
		ImageIDs        []string
		Quality         string
		ImageOwner      string
		DelegationDepth uint8
		SourceRole      string
		DelegationID    string
		Automation      bool
	}{
		Target:          request.Target,
		Conversation:    request.Conversation,
		Text:            request.Text,
		Revision:        request.DraftRevision,
		ImageIDs:        request.ImageIDs,
		Quality:         request.Quality,
		ImageOwner:      request.ImageOwner,
		DelegationDepth: request.DelegationDepth,
		SourceRole:      request.SourceRole,
		DelegationID:    request.DelegationID,
		Automation:      request.Automation,
	})
}

func digestMatches(stored string, request Request) bool {
	if strings.HasPrefix(stored, "v2:") {
		return stored == requestDigest(request)
	}
	return stored == legacyRequestDigest(request)
}

func (s *Service) reserve(request Request, queued bool) (*turnRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	roleID := request.Target.Role
	if roleID == "" {
		roleID = DefaultRole
	}
	slot := s.slotLocked(roleID)
	if slot.fault != nil {
		return nil, false, slot.fault
	}
	// Same-node delegation keeps the original pairing in AuthSource.
	if queued && request.EffectiveAuthSource() != "" && (len(slot.queue) == 0 || slot.queue[0].item.Operation != request.Operation || slot.queue[0].item.State == "failed") {
		return nil, false, FailKey("rejected", "err.peer.chat_denied")
	}
	existing, intent, err := s.findExistingTurnLocked(request, roleID)
	if err != nil || existing != nil {
		return existing, false, err
	}
	descriptor, item, pendingRel, err := s.validateTurnAdmissionLocked(request, roleID, slot, queued)
	if err != nil {
		return nil, false, err
	}
	return s.persistReservedTurnLocked(request, roleID, slot, descriptor, item, pendingRel, intent)
}

func (s *Service) findExistingTurnLocked(request Request, roleID string) (*turnRecord, queueIntent, error) {
	old, err := s.catalog.turn(request.Operation)
	if err == nil {
		if old.Target != request.Target || !digestMatches(old.Digest, request) {
			return nil, queueIntent{}, FailKey("conflict", "err.conv.op_bound_other_draft")
		}
		return &old, queueIntent{}, nil
	}
	if !isMissing(err) {
		return nil, queueIntent{}, err
	}
	var intent queueIntent
	if err := s.loadQueueIntentLocked(request.Operation, &intent); err == nil {
		if intent.roleID() != roleID || !digestMatches(intent.Digest, request) {
			return nil, queueIntent{}, FailKey("conflict", "err.conv.op_bound_other")
		}
		if intent.Turn.Delivery == "rejected" {
			return &turnRecord{Turn: intent.Turn, Digest: intent.Digest, Target: request.Target}, intent, nil
		}
	} else if !isMissing(err) {
		return nil, queueIntent{}, err
	}
	return nil, intent, nil
}

func (s *Service) validateTurnAdmissionLocked(request Request, roleID string, slot *roleSlot, queued bool) (Descriptor, conversationRecord, *delegationRelation, error) {
	if err := s.catalog.checkJoin(request); err != nil {
		return Descriptor{}, conversationRecord{}, nil, err
	}
	if !queued && len(slot.queue) != 0 {
		return Descriptor{}, conversationRecord{}, nil, FailKey("busy", "err.conv.use_send_queue")
	}
	if s.stopping || s.configuring || slot.active != nil || len(slot.creating) != 0 {
		return Descriptor{}, conversationRecord{}, nil, FailKey("busy", "err.conv.active_turn_draft_kept")
	}
	if !s.canAcquireTurnSlotLocked(roleID, queued) {
		return Descriptor{}, conversationRecord{}, nil, FailKey("busy", "err.conv.active_turn_draft_kept")
	}
	// Refresh selection while holding the same admission lock as configuration.
	// A settings transaction may have completed after Call's public snapshot.
	descriptor, err := s.describeRole(roleID)
	if err != nil {
		return Descriptor{}, conversationRecord{}, nil, err
	}
	if err = s.mediaDrafts.checkImages(request, descriptor); err != nil {
		return Descriptor{}, conversationRecord{}, nil, err
	}
	if !descriptor.CanSend {
		if descriptor.SendErrorKey != "" {
			return Descriptor{}, conversationRecord{}, nil, FailKey("not_configured", descriptor.SendErrorKey, descriptor.SendErrorArgs)
		}
		if descriptor.SendError != "" {
			return Descriptor{}, conversationRecord{}, nil, Fail("not_configured", descriptor.SendError)
		}
		return Descriptor{}, conversationRecord{}, nil, FailKey("not_configured", "err.conv.configure_key_first")
	}
	item, err := s.catalog.conversationForTarget(request.Conversation, request.Target)
	if err != nil {
		return Descriptor{}, conversationRecord{}, nil, err
	}
	if item.Conversation.State != "ready" {
		return Descriptor{}, conversationRecord{}, nil, FailKey("not_ready", "err.conv.creating_refresh_send")
	}
	if item.Binding.Generation != descriptor.Binding || item.Binding.Runtime != descriptor.ID {
		return Descriptor{}, conversationRecord{}, nil, FailKey("binding_changed", "err.conv.binding_unavailable_restore")
	}
	pendingRel, err := s.catalog.checkDelegationAdmission(request, item)
	if err != nil {
		return Descriptor{}, conversationRecord{}, nil, err
	}
	return descriptor, item, pendingRel, nil
}

func (s *Service) persistReservedTurnLocked(request Request, roleID string, slot *roleSlot, descriptor Descriptor, item conversationRecord, pendingRel *delegationRelation, intent queueIntent) (*turnRecord, bool, error) {
	digest := requestDigest(request)
	if err := s.catalog.claimOperation(request.Operation, opClaim{Target: request.Target, Kind: "turn", Conversation: request.Conversation, Digest: digest}); err != nil {
		return nil, false, err
	}
	if pendingRel != nil {
		if err := s.catalog.saveDelegation(*pendingRel); err != nil {
			return nil, false, err
		}
	}
	now := time.Now().UTC()
	// A queued caller has already received this turn ID. Keep it stable
	// through runtime dispatch and later asynchronous result publication.
	turnID := intent.Turn.ID
	if turnID == "" {
		turnID = model.ID()
	}
	record := &turnRecord{Version: catalogVersion, Target: request.Target, Digest: digest, DraftRevision: request.DraftRevision,
		Source: request.Source, AuthSource: request.AuthSource, AuthGrant: request.AuthGrant,
		DelegationDepth: request.DelegationDepth, SourceRole: request.SourceRole, DelegationID: request.DelegationID,
		approvalRevision: request.ApprovalRevision,
		RuntimeRequest:   turnID, Binding: item.Binding, Unsettled: true,
		Turn: Turn{Prompt: descriptor.Prompt.Normalize(), ID: turnID, Operation: request.Operation, Conversation: request.Conversation,
			Delivery: "pending", Run: "pending", Persistence: "pending", Provider: descriptor.Provider, Model: descriptor.Model, StartedAt: now, UpdatedAt: now}}
	record.Turn.Author = turnAuthor(request.Target, request.Source, request.SourceRole, request.DelegationDepth, request.Automation)
	record.userPreview = activityPreview(request.Text)
	if err := s.catalog.saveTurn(*record); err != nil {
		return nil, false, err
	}
	slot.active = record
	s.advanceFairCursorLocked(roleID)
	allowFallback := s.titles.isFirstMessageCandidateLocked(item, request.Operation)
	if item.Conversation.TitleSource != TitleSourceGenerated {
		s.titles.cachePendingOpTextLocked(request, allowFallback)
	}
	item.LatestOperation, item.Conversation.UpdatedAt = request.Operation, now
	if err := s.catalog.saveConversation(item); err != nil {
		// Dispatch has not started. Retain this definite rejection in RAM and
		// retry its metadata write before reopening admission.
		s.titles.dropPendingOpTextLocked(request.Operation)
		record.Turn.Delivery, record.Turn.Run, record.Turn.Persistence = "rejected", "failed", "unknown"
		record.Unsettled = false
		return record, false, err
	}
	slot.dispatching = true
	if len(request.ImageIDs) > 0 {
		slot.dispatchImages = request.ImageIDs
		s.mediaDrafts.syncImageRefsLocked()
	}
	s.wg.Add(1)
	return record, true, nil
}

func (s *Service) submit(ctx context.Context, request Request) (*Turn, error) {
	return s.dispatch(ctx, request, false)
}

func (s *Service) dispatch(ctx context.Context, request Request, queued bool) (*Turn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	record, dispatch, err := s.reserve(request, queued)
	if err != nil {
		if record != nil {
			value := record.Turn
			return &value, err
		}
		return nil, err
	}
	if !dispatch {
		return &record.Turn, nil
	}
	defer s.wg.Done()
	roleID := record.roleID()
	// Once reserved, the operation belongs to the node. A host disappearing does
	// not cancel or replay it. The node owns the independent bounded deadline.
	runCtx, cancel := context.WithTimeout(s.ctx, 90*time.Second)
	defer cancel()
	receipt, callErr := s.mediaDrafts.submitToRuntime(runCtx, record, request)
	defer s.changed(request.Conversation)
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.slotLocked(roleID)
	slot.dispatching = false
	if record.cancelAfterDispatch {
		s.cancelPeerTurnLocked(record)
	}
	if len(slot.dispatchImages) > 0 {
		slot.dispatchImages = nil
		s.mediaDrafts.syncImageRefsLocked()
	}
	if receipt.Prompt != nil {
		record.Turn.Prompt = receipt.Prompt.Normalize()
	}
	if receipt.Accepted {
		record.Turn.Delivery, record.Turn.Run = "accepted", "running"
		record.Turn.UserMessage = receipt.UserMessage
	} else {
		record.Turn.Delivery, record.Turn.Run = "unknown", "unknown"
	}
	// Only an adapter's definite pre-dispatch rejection releases admission.
	if callErr != nil && PublicError(callErr).Code == "rejected" {
		record.Turn.Delivery, record.Turn.Run, record.Turn.Persistence = "rejected", "failed", "unknown"
		record.Unsettled = false
	}
	record.Turn.UpdatedAt = time.Now().UTC()
	record.noteTransitions(Turn{}, "")
	if err = s.catalog.saveObservedTurn(record); err != nil {
		record.needsSave = true
		return &record.Turn, err
	}
	if receipt.Accepted {
		candidate := s.titles.peekPendingOpCandidateLocked(record.Turn.Operation)
		s.markConversationActivityLocked(record.Turn.Conversation, true, candidate.localFallback)
	} else if callErr != nil && PublicError(callErr).Code == "rejected" {
		s.titles.dropPendingOpTextLocked(record.Turn.Operation)
	} else {
		// Unknown delivery makes the conversation visible in history without
		// persisting unconfirmed prompt text to the catalog database.
		s.markConversationActivityLocked(record.Turn.Conversation, false, "")
	}
	if !record.Unsettled {
		slot.active = nil
		s.wakeWaitingRolesLocked()
	}
	value := record.Turn
	return &value, callErr
}

func (s *Service) reconcile(ctx context.Context, operation string) (*Turn, *Message, error) {
	roleID := DefaultRole
	if operation != "" {
		s.mu.Lock()
		for id, slot := range s.slots {
			if slot.active != nil && slot.active.Turn.Operation == operation {
				roleID = id
				break
			}
		}
		s.mu.Unlock()
		if record, err := s.catalog.turn(operation); err == nil {
			roleID = record.roleID()
		}
	}
	return s.reconcileRole(ctx, roleID, operation)
}

func (s *Service) reconcileRole(ctx context.Context, roleID, operation string) (*Turn, *Message, error) {
	if roleID == "" {
		roleID = DefaultRole
	}
	s.mu.Lock()
	slot := s.slotLocked(roleID)
	s.mu.Unlock()
	if !slot.observe.TryLock() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if slot.active != nil && (operation == "" || operation == slot.active.Turn.Operation) {
			value := slot.active.Turn
			return &value, nil, nil
		}
		if operation == "" {
			return nil, nil, nil
		}
		record, err := s.catalog.turn(operation)
		return &record.Turn, nil, err
	}
	defer slot.observe.Unlock()
	s.mu.Lock()
	if operation == "" {
		if slot.active == nil || slot.dispatching {
			s.mu.Unlock()
			return nil, nil, nil
		}
		operation = slot.active.Turn.Operation
	}
	var record turnRecord
	var err error
	if slot.active != nil && slot.active.Turn.Operation == operation {
		record = *slot.active
		if slot.dispatching {
			s.mu.Unlock()
			return &record.Turn, nil, nil
		}
	} else {
		record, err = s.catalog.turn(operation)
	}
	s.mu.Unlock()
	if err != nil {
		return &record.Turn, nil, err
	}
	if !record.Unsettled {
		s.mu.Lock()
		if slot.active != nil && slot.active.Turn.Operation == operation {
			if err = s.catalog.saveObservedTurn(&record); err == nil {
				slot.active = nil
				s.wakeWaitingRolesLocked()
			}
		}
		s.mu.Unlock()
		if err != nil || record.Turn.Delivery == "rejected" || record.Turn.Delivery == "accepted" && record.Turn.Persistence == "saved" {
			return &record.Turn, nil, err
		}
	}
	queryCtx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	observation, err := s.runtime.Observe(queryCtx, record.Binding, record.RuntimeRequest, record.Turn.StartedAt)
	turn := &record.Turn
	var live *Message
	if err == nil {
		turn, live, err = s.commitObservation(slot, record, observation)
	}
	// Recover a terminal result before enforcing the timeout. A failed read
	// must not suppress cancellation of local tools for a still-active turn.
	if record.Unsettled && time.Since(record.Turn.StartedAt) >= TurnTimeout {
		if stopErr := s.stopTimedOutTurn(slot, operation); err == nil {
			err = stopErr
		}
	}
	return turn, live, err
}

// Polls from the UI and the background worker share the same durable budget.
// A timeout is only a reason to request a stop, never proof that it worked.
func (record *turnRecord) reserveTimeoutStop(now time.Time) bool {
	delays := [...]time.Duration{0, 5 * time.Second, 30 * time.Second}
	attempt := int(record.TimeoutStops)
	if !record.Unsettled || now.Sub(record.Turn.StartedAt) < TurnTimeout || attempt >= len(delays) ||
		now.Sub(record.TimeoutStopAt) < delays[attempt] {
		return false
	}
	record.TimeoutStops++
	record.TimeoutStopAt = now
	return true
}

// The caller holds slot.observe. The previous turn may already have settled
// and woken the next sender. Persist the attempt before issuing the RPC.
func (s *Service) stopTimedOutTurn(slot *roleSlot, operation string) error {
	s.mu.Lock()
	if s.stopping || slot.active == nil || slot.active.Turn.Operation != operation {
		s.mu.Unlock()
		return nil
	}
	record := *slot.active
	if !record.reserveTimeoutStop(time.Now().UTC()) {
		s.mu.Unlock()
		return nil
	}
	if err := s.catalog.saveObservedTurn(&record); err != nil {
		s.mu.Unlock()
		return err
	}
	record.needsSave = false
	*slot.active = record
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	defer cancel()
	_ = s.runtime.Cancel(ctx, record.Binding, record.RuntimeRequest)
	return nil
}

func (s *Service) commitObservation(slot *roleSlot, record turnRecord, observation Observation) (*Turn, *Message, error) {
	operation := record.Turn.Operation
	previous, unsettled := record.Turn, record.Unsettled
	wasCompleted := previous.Run == "completed"
	applyObservation(&record, observation)
	record.noteTransitions(previous, observation.Preview)
	changed := previous != record.Turn || unsettled != record.Unsettled
	if changed {
		record.Turn.UpdatedAt = time.Now().UTC()
	}
	var err error
	s.mu.Lock()
	if changed || record.needsSave {
		err = s.catalog.saveObservedTurn(&record)
		record.needsSave = err != nil
	}
	if slot.active != nil && slot.active.Turn.Operation == operation {
		*slot.active = record
	}
	var opCandidate pendingOpCandidate
	switch {
	case record.Turn.Delivery == "accepted":
		opCandidate = s.titles.peekPendingOpCandidateLocked(record.Turn.Operation)
		s.markConversationActivityLocked(record.Turn.Conversation, true, opCandidate.localFallback)
		if !record.Unsettled {
			s.titles.dropPendingOpTextLocked(record.Turn.Operation)
		}
	case record.Turn.Delivery == "rejected" || !record.Unsettled:
		s.titles.dropPendingOpTextLocked(record.Turn.Operation)
	}
	settledNow := false
	if err == nil && !record.Unsettled && slot.active != nil && slot.active.Turn.Operation == operation {
		slot.active = nil
		settledNow = true
		s.wakeWaitingRolesLocked()
	}
	handler := s.onCompleted
	onSettled := s.onTurnSettled
	settledRole := record.roleID()
	s.mu.Unlock()
	if changed && !record.Unsettled {
		s.changed(record.Turn.Conversation)
	}
	if settledNow && onSettled != nil {
		onSettled(settledRole)
	}
	// Completion and persistence are separate facts. A catalog write failure must
	// not hide a confirmed completion or trigger a second notification on retry.
	if !wasCompleted && record.Turn.Delivery == "accepted" && record.Turn.Run == "completed" {
		if handler != nil {
			handler()
		}
		s.titles.maybeStartSummary(record.Turn.Conversation, record.Turn.Operation, record.Binding, opCandidate)
	}
	return &record.Turn, observation.Live, err
}

func applyObservation(record *turnRecord, observation Observation) {
	if observation.Prompt != nil {
		record.Turn.Prompt = observation.Prompt.Normalize()
	}
	if observation.Accepted {
		record.Turn.Delivery = "accepted"
		if observation.UserMessage != "" {
			record.Turn.UserMessage = observation.UserMessage
		}
	}
	if observation.Run != "" && (record.Unsettled || observation.Stopped) {
		record.Turn.Run = observation.Run
	}
	if observation.AssistantMessage != "" {
		record.Turn.AssistantMessage = observation.AssistantMessage
	}
	if observation.Saved {
		record.Turn.Persistence = "saved"
	} else if observation.Stopped {
		record.Turn.Persistence = "unknown"
	}
	if observation.Stopped {
		if record.Turn.Prompt.State == "pending" {
			record.Turn.Prompt = record.Turn.Prompt.Fallback("unconfirmed")
		}
		record.Unsettled = false
		if record.Turn.Run == "pending" || record.Turn.Run == "running" || record.Turn.Run == "unknown" {
			record.Turn.Run = "interrupted"
		}
		if record.Turn.Delivery == "pending" {
			record.Turn.Delivery = "unknown"
		}
	}
}

func (s *Service) cancelTurn(ctx context.Context, operation string) error {
	record, err := s.catalog.turn(operation)
	if err != nil || !record.Unsettled {
		return err
	}
	return s.runtime.Cancel(ctx, record.Binding, record.RuntimeRequest)
}
