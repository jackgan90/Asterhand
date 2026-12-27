package conversation

import (
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
)

const QueueMessageLimit = 8
const QueueBodyLimit = 128 * 1024
const queueOperationLimit = 16

type queuedOperation struct {
	request Request
	item    QueueItem
	turn    Turn
	// The caller can see a rejection before the worker durably settles it.
	rejectionPending bool
	// Keep the original request intact for idempotency even after revocation.
	imagesRevoked bool
}

// Only metadata is durable. A queued body is never dispatched unless its normal
// chat-turn reservation was durably written by submit first.
type queueIntent struct {
	RoleID          string `json:"role_id,omitempty"`
	Source          string `json:"source,omitempty"`
	AuthSource      string `json:"auth_source,omitempty"`
	DelegationDepth uint8  `json:"delegation_depth,omitempty"`
	SourceRole      string `json:"source_role_id,omitempty"`
	DelegationID    string `json:"delegation_id,omitempty"`
	Digest          string `json:"digest"`
	Turn            Turn   `json:"turn"`
}

func (s *Service) saveQueueIntent(request Request, turn Turn) error {
	roleID := request.Target.Role
	if roleID == "" {
		roleID = DefaultRole
	}
	return s.catalog.store.Put("chat-intent", request.Operation, queueIntent{
		RoleID: roleID, Source: request.Source, AuthSource: request.AuthSource, DelegationDepth: request.DelegationDepth,
		SourceRole: request.SourceRole, DelegationID: request.DelegationID,
		Digest: requestDigest(request), Turn: turn,
	})
}

// Until the worker persists a rejection, duplicate sends and status reads
// must see the same decision as reconcile. Keep the stored digest for dedup.
func (s *Service) loadQueueIntentLocked(operation string, intent *queueIntent) error {
	if err := s.catalog.store.Get("chat-intent", operation, intent); err != nil {
		return err
	}
	if slot := s.existingSlotLocked(intent.roleID()); slot != nil && intent.Turn.Delivery == "queued" {
		for _, entry := range slot.queue {
			if entry.rejectionPending && entry.item.Operation == operation {
				intent.Turn = entry.turn
				break
			}
		}
	}
	return nil
}

func (s *Service) recoverQueueIntents() {
	var intents []queueIntent
	if err := s.catalog.store.List("chat-intent", &intents); err != nil {
		s.fault = err
		return
	}
	for _, intent := range intents {
		if intent.Turn.Delivery != "queued" {
			continue
		}
		if _, err := s.catalog.turn(intent.Turn.Operation); err == nil {
			continue
		} else if !isMissing(err) {
			s.fault = err
			return
		}
		if intent.RoleID == "" {
			intent.RoleID = DefaultRole
		}
		intent.Turn.Delivery, intent.Turn.Run = "rejected", "cancelled"
		intent.Turn.UpdatedAt = time.Now().UTC()
		if err := s.catalog.store.Put("chat-intent", intent.Turn.Operation, intent); err != nil {
			s.fault = err
			return
		}
	}
}

func (s *Service) queueCall(request Request, roleState RoleState, response Response) (Response, error) {
	switch request.Action {
	case "prepare":
		item, err := s.prepareQueued(request, roleState.Revision)
		response.Conversation = &item
		return response, err
	case "enqueue":
		turn, err := s.enqueue(request)
		response.Turn = turn
		if err == nil && turn != nil && turn.Delivery == "queued" {
			s.changed(request.Conversation)
		}
		// The editor needs the queue owner's IDs immediately, even if the
		// queue starts dispatching before the first queue_item poll.
		if err == nil && turn != nil && len(request.ImageIDs) > 0 && (turn.Delivery == "queued" || turn.Delivery == "accepted") {
			response.QueueItem = &QueueItem{Operation: turn.Operation, Conversation: turn.Conversation,
				Kind: "send", State: turn.Delivery, Turn: turn, Images: s.queueImages(request)}
		}
		return response, err
	case "queue_item":
		return s.readQueueItem(request, response)
	}
	return response, nil
}

func (s *Service) queueImages(r Request) []Image {
	return s.mediaDrafts.queueImages(r)
}

func (s *Service) queuedTurn(roleID, conversationID, operation string) (Turn, string, bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slot := s.existingSlotLocked(roleID); slot != nil {
		for _, entry := range append(append([]*queuedOperation{}, slot.queue...), slot.queueFailures...) {
			if entry.item.Operation == operation && entry.item.Conversation == conversationID && entry.item.Kind == "send" {
				return entry.turn, entry.request.Source, true, false
			}
		}
	}
	if record, err := s.catalog.turn(operation); err == nil && record.Turn.Conversation == conversationID && record.roleID() == roleID {
		return record.Turn, record.Source, true, true
	}
	var intent queueIntent
	if err := s.catalog.store.Get("chat-intent", operation, &intent); err == nil && intent.Turn.Conversation == conversationID && intent.roleID() == roleID {
		return intent.Turn, intent.Source, true, false
	}
	return Turn{}, "", false, false
}

func (s *Service) readQueueItem(request Request, response Response) (Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.slotLocked(request.Target.Role)
	for _, entry := range append(append([]*queuedOperation{}, slot.queue...), slot.queueFailures...) {
		if entry.item.Operation != request.Operation || entry.item.Conversation != request.Conversation {
			continue
		}
		if entry.item.Kind != "send" {
			return response, FailKey("invalid_request", "err.conv.select_queued")
		}
		item := s.queueItemLocked(entry)
		item.Text = entry.request.Text
		item.Images = s.queueImages(entry.request)
		response.QueueItem = &item
		return response, nil
	}
	return s.finishedQueueItemLocked(request, response)
}

func (s *Service) prepareQueued(request Request, roleRevision string) (Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.configuring {
		return Conversation{}, FailKey("busy", "err.conv.busy_stopping_or_config")
	}
	roleID := request.Target.Role
	slot := s.slotLocked(roleID)
	if slot.fault != nil {
		return Conversation{}, slot.fault
	}
	descriptor, err := s.describeRole(roleID)
	if err != nil {
		return Conversation{}, err
	}
	item := createRecord(request.Target, roleRevision, request.Operation, descriptor)
	if err := s.catalog.claimOperation(request.Operation, opClaim{Target: request.Target, Kind: "create", Conversation: item.Conversation.ID}); err != nil {
		return Conversation{}, err
	}
	old, err := s.catalog.conversation(item.Conversation.ID)
	convExisted := false
	if err == nil {
		item = old
		convExisted = true
	} else if PublicError(err).Code != "not_found" {
		return Conversation{}, err
	}
	if err := s.catalog.ensureDelegationOnPrepare(request, item.Conversation.ID, convExisted); err != nil {
		return Conversation{}, err
	}
	if item.Conversation.State == "ready" || queuedCreationLocked(slot, item.Conversation.ID) {
		return item.Conversation, nil
	}
	if len(slot.queue) >= queueOperationLimit {
		return Conversation{}, FailKey("queue_full", "err.conv.queue_full_handle_existing")
	}
	if err = s.catalog.saveConversation(item); err != nil {
		return Conversation{}, err
	}
	slot.queue = append(slot.queue, &queuedOperation{request: request, item: QueueItem{Operation: request.Operation, Conversation: item.Conversation.ID, Kind: "create", State: "queued"}})
	s.wakeSlotLocked(slot)
	return item.Conversation, nil
}

func (s *Service) enqueue(request Request) (*Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	roleID := request.Target.Role
	slot := s.slotLocked(roleID)
	if slot.fault != nil {
		return nil, slot.fault
	}
	if record, err := s.catalog.turn(request.Operation); err == nil {
		if record.Target != request.Target || !digestMatches(record.Digest, request) {
			return nil, FailKey("conflict", "err.conv.op_bound_other")
		}
		return &record.Turn, nil
	} else if !isMissing(err) {
		return nil, err
	}
	var old queueIntent
	if err := s.loadQueueIntentLocked(request.Operation, &old); err == nil {
		if old.roleID() != roleID || !digestMatches(old.Digest, request) {
			return nil, FailKey("conflict", "err.conv.op_bound_other")
		}
		return &old.Turn, nil
	} else if !isMissing(err) {
		return nil, err
	}
	if s.stopping || s.configuring {
		return nil, FailKey("busy", "err.conv.busy_draft_kept")
	}
	if err := s.catalog.checkJoin(request); err != nil {
		return nil, err
	}
	descriptor, err := s.describeRole(roleID)
	if err != nil {
		return nil, err
	}
	if err = s.mediaDrafts.checkImages(request, descriptor); err != nil {
		return nil, err
	}
	if !descriptor.CanSend {
		if descriptor.SendErrorKey != "" {
			return nil, FailKey("not_configured", descriptor.SendErrorKey, descriptor.SendErrorArgs)
		}
		if descriptor.SendError != "" {
			return nil, Fail("not_configured", descriptor.SendError)
		}
		return nil, FailKey("not_configured", "err.conv.configure_key_first")
	}
	item, err := s.catalog.conversationForTarget(request.Conversation, request.Target)
	if err != nil {
		return nil, err
	}
	if item.Binding.Runtime != descriptor.ID || item.Binding.Generation != descriptor.Binding {
		return nil, FailKey("binding_changed", "err.conv.binding_changed_new")
	}
	count, bytes := 0, len(request.Text)
	for _, entry := range slot.queue {
		if entry.item.Kind == "send" {
			count++
			bytes += len(entry.request.Text)
		}
	}
	needsCreation := item.Conversation.State != "ready" && !queuedCreationLocked(slot, item.Conversation.ID)
	operations := len(slot.queue) + 1
	if needsCreation {
		operations++
	}
	if count >= QueueMessageLimit || bytes > QueueBodyLimit || operations > queueOperationLimit {
		return nil, FailKey("queue_full", "err.conv.send_queue_full")
	}
	pendingRel, err := s.catalog.checkDelegationAdmission(request, item)
	if err != nil {
		return nil, err
	}
	digest := requestDigest(request)
	if err := s.catalog.claimOperation(request.Operation, opClaim{Target: request.Target, Kind: "turn", Conversation: request.Conversation, Digest: digest}); err != nil {
		return nil, err
	}
	if pendingRel != nil {
		if err := s.catalog.saveDelegation(*pendingRel); err != nil {
			return nil, err
		}
	}
	now := time.Now().UTC()
	turn := Turn{ID: model.ID(), Operation: request.Operation, Conversation: request.Conversation, Delivery: "queued", Run: "queued", Persistence: "pending", Provider: descriptor.Provider, Model: descriptor.Model, StartedAt: now, UpdatedAt: now}
	turn.Author = turnAuthor(request.Target, request.Source, request.SourceRole, request.DelegationDepth, request.Automation)
	if err := s.saveQueueIntent(request, turn); err != nil {
		return nil, err
	}
	s.catalog.people.remember(turn)
	if needsCreation {
		slot.queue = append(slot.queue, &queuedOperation{request: Request{CallContext: CallContext{Source: request.Source}, Target: request.Target}, item: QueueItem{Operation: model.ID(), Conversation: request.Conversation, Kind: "create", State: "queued"}})
	}
	slot.queue = append(slot.queue, &queuedOperation{request: request, turn: turn, item: QueueItem{Operation: request.Operation, Conversation: request.Conversation, Kind: "send", State: "queued"}})
	if len(request.ImageIDs) > 0 {
		s.mediaDrafts.syncImageRefsLocked()
	}
	s.wakeSlotLocked(slot)
	return &turn, nil
}

func queuedCreationLocked(slot *roleSlot, conversation string) bool {
	for _, entry := range slot.queue {
		if entry.item.Kind == "create" && entry.item.Conversation == conversation {
			return true
		}
	}
	return false
}

func (s *Service) queueItemLocked(entry *queuedOperation) QueueItem {
	item := entry.item
	if item.Kind == "send" {
		turn := entry.turn
		item.Author = turn.Author
		item.Turn = &turn
	}
	return item
}

func (s *Service) queueSnapshotLocked(slot *roleSlot) *QueueState {
	slot.queueRevision++
	state := &QueueState{Revision: slot.queueRevision, Entries: make([]QueueItem, 0, len(slot.queue)), Paused: slot.queuePaused != "", Limit: QueueMessageLimit}
	for _, entry := range slot.queue {
		state.Entries = append(state.Entries, s.queueItemLocked(entry))
	}
	for _, entry := range slot.queueFailures {
		state.Failures = append(state.Failures, s.queueItemLocked(entry))
	}
	if slot.active != nil {
		turn := slot.active.Turn
		state.Active = &turn
	}
	return state
}

func (s *Service) finishedQueueItemLocked(request Request, response Response) (Response, error) {
	record, err := s.catalog.turn(request.Operation)
	turn := record.Turn
	matchedRole := record.roleID()
	if isMissing(err) {
		var intent queueIntent
		err = s.catalog.store.Get("chat-intent", request.Operation, &intent)
		turn = intent.Turn
		matchedRole = intent.roleID()
	}
	if err != nil || turn.Conversation != request.Conversation || matchedRole != request.Target.Role {
		return response, FailKey("not_found", "err.conv.op_wrong_conversation")
	}
	response.QueueItem = &QueueItem{Operation: request.Operation, Conversation: request.Conversation, Kind: "send", State: "settled", Turn: &turn}
	return response, nil
}

func (s *Service) rejectQueuedLocked(entry *queuedOperation) error {
	turn := entry.turn
	turn.Delivery, turn.Run, turn.UpdatedAt = "rejected", "cancelled", time.Now().UTC()
	return s.saveQueueIntent(entry.request, turn)
}

func (s *Service) discardQueueLocked(slot *roleSlot) {
	for _, entry := range slot.queue {
		if entry.item.Kind == "send" && entry.item.State != "sending" && entry.item.State != "unknown" {
			_ = s.rejectQueuedLocked(entry)
		}
	}
}
