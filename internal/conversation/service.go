package conversation

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/chatmedia"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/store"
)

// Service manages per-role conversation slots under a node-wide concurrency cap.
// The catalog persists identities; queued text lives only in RAM until Runtime
// takes durable custody of the message body.
type Service struct {
	generator             ImageGenerator
	generating            sync.Mutex
	media                 *chatmedia.Store
	imageDrafts           map[string]imageDraft
	desktopImages         desktopImageAppends
	mu                    sync.Mutex
	catalog               catalog
	runtime               Runtime
	slots                 map[string]*roleSlot
	fairOrder             []string
	fairCursor            int
	fairPreferred         string
	fairWakeAt            time.Time
	maxConcurrentTurns    int
	roleLookup            RoleLookup
	stopping              bool
	configuring           bool
	fault                 error
	ctx                   context.Context
	cancel                context.CancelFunc
	wg                    sync.WaitGroup
	start                 sync.Once
	close                 sync.Once
	closeErr              error
	onCompleted           func()
	onTurnSettled         func(string)
	onChanged             func(string)
	firstUserText         map[string]pendingOpCandidate
	earliestHistoryUser   map[string]historyAnchor
	titleInFlight         map[string]bool
	titleAttemptedOp      map[string]string
	titleSummaryQueue     []titleSummaryJob
	titleSummaryQueued    map[string]int
	titleBackfillInFlight map[string]bool
	titleBackfillDone     map[string]bool
	titleBackfillQueue    []titleBackfillJob
	titleBackfillQueued   map[string]int
}

// SetCompletionHandler connects a best-effort desktop notification. The handler
// runs outside mu and must only enqueue bounded work, never call back into Call.
func (s *Service) SetCompletionHandler(handler func()) {
	s.mu.Lock()
	s.onCompleted = handler
	s.mu.Unlock()
}

// SetTurnSettledHandler registers a callback invoked outside mu whenever a
// role's active turn settles (completed, failed, cancelled, or interrupted).
func (s *Service) SetTurnSettledHandler(handler func(roleID string)) {
	s.mu.Lock()
	s.onTurnSettled = handler
	s.mu.Unlock()
}

func New(node string, records *store.Store, runtime Runtime) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		runtime:               runtime,
		slots:                 map[string]*roleSlot{},
		maxConcurrentTurns:    DefaultMaxConcurrentTurns,
		ctx:                   ctx,
		cancel:                cancel,
		firstUserText:         map[string]pendingOpCandidate{},
		earliestHistoryUser:   map[string]historyAnchor{},
		titleInFlight:         map[string]bool{},
		titleAttemptedOp:      map[string]string{},
		titleSummaryQueued:    map[string]int{},
		titleBackfillInFlight: map[string]bool{},
		titleBackfillDone:     map[string]bool{},
		titleBackfillQueued:   map[string]int{},
	}
	s.catalog = catalog{
		store:       records,
		people:      &participants{},
		nodeID:      node,
		target:      Target{Node: node, Role: DefaultRole},
		lookupState: s.roleState,
	}
	s.slotLocked(DefaultRole)
	s.recoverCatalog()
	s.recoverQueueIntents()
	if s.fault == nil {
		if err := s.reconcileLegacyActivity(); err != nil {
			s.fault = err
		}
	}
	return s
}

func (s *Service) Target() Target { return s.catalog.target }

func (s *Service) recoverCatalog() {
	records, err := s.catalog.turns()
	if err != nil {
		s.fault = err
		return
	}
	for _, record := range records {
		record.restoreAuthor()
		s.catalog.people.remember(record.Turn)
		if !record.Unsettled {
			continue
		}
		roleID := record.roleID()
		slot := s.slotLocked(roleID)
		if slot.fault != nil {
			continue
		}
		if slot.active != nil {
			slot.fault = FailKey("recovery_required", "err.conv.multiple_unreconciled")
			slot.active = nil
			continue
		}
		copy := record
		slot.active = &copy
		// A catalog write may have failed between reserving the turn and touching
		// its conversation. Restore the metadata pointer without replaying text.
		item, err := s.catalog.conversation(record.Turn.Conversation)
		if err == nil {
			item.LatestOperation = record.Turn.Operation
			err = s.catalog.saveConversation(item)
		}
		if err != nil {
			slot.fault = err
			slot.active = nil
		}
	}
}

func (s *Service) Start() {
	s.start.Do(func() {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					s.reconcileActiveSlots()
				case <-s.ctx.Done():
					return
				}
			}
		}()
	})
}

func (s *Service) reconcileActiveSlots() {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	var roleIDs []string
	for _, id := range s.sortedSlotIDsLocked() {
		slot := s.slots[id]
		if slot.active != nil && !slot.dispatching && slot.fault == nil {
			roleIDs = append(roleIDs, id)
		}
	}
	s.mu.Unlock()
	if len(roleIDs) == 0 {
		return
	}
	if len(roleIDs) == 1 {
		_, _, _ = s.reconcileRole(s.ctx, roleIDs[0], "")
		return
	}
	for _, roleID := range roleIDs {
		roleID := roleID
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			_, _, _ = s.reconcileRole(s.ctx, roleID, "")
		}()
	}
}

func (s *Service) Call(ctx context.Context, request Request) (response Response, err error) {
	response = Response{Target: s.Target()}
	if request.Action == "connect" || request.Action == "connection" {
		response.Connection = "unavailable"
	}
	if len(request.ImageIDs) > 0 {
		request.ImageIDs = append([]string(nil), request.ImageIDs...)
	}
	if err := request.Validate(); err != nil {
		return response, err
	}
	if request.ImageAppend != nil {
		// Conditional uploads can only enter via the local desktop router.
		return response, FailKey("forbidden", "err.peer.chat_denied")
	}
	target, roleState, err := s.resolveTarget(request.Action, request.Target)
	if err != nil {
		return response, err
	}
	response.Target = target
	roleID := target.Role
	if roleID == "" && request.Action == "hello" {
		roleID = DefaultRole
	}
	s.mu.Lock()
	fault, stopping, configuring := s.fault, s.stopping, s.configuring
	var roleFault error
	if roleID != "" {
		slot := s.slotLocked(roleID)
		roleFault = slot.fault
		response.Busy = slot.active != nil
		if slot.active != nil {
			response.ActiveConversation = slot.active.Turn.Conversation
		}
	}
	s.mu.Unlock()
	if fault != nil {
		return response, fault
	}
	if roleFault != nil {
		return response, roleFault
	}
	if stopping {
		return response, FailKey("stopping", "err.conv.stopping_draft_kept")
	}
	if request.Action == "inbox" || request.Action == "mark_read" {
		return s.readAttention(request)
	}
	if request.Action == "pending_approvals" {
		if request.Source != "" {
			return Response{}, FailKey("forbidden", "err.peer.chat_denied")
		}
		return Response{Target: target, PendingApprovals: s.pendingApprovals(target.Role)}, nil
	}
	if request.Action == "results" {
		if _, err := s.catalog.conversationForTarget(request.Conversation, target); err != nil {
			return response, err
		}
		page, err := s.Results(request.Conversation, int64(request.Offset), 0)
		if err == nil && request.Source == "" {
			conv := Conversation{ID: request.Conversation, Target: target}
			if err = s.catalog.projectOne(&conv); err != nil {
				return response, err
			}
			page.ConversationVersion = withAccess(page.ConversationVersion, &conv)
		}
		return Response{Target: target, Results: &page}, err
	}
	response.GenerationEnabled = s.generator != nil
	if request.Action == "image_generate" {
		return s.generate(ctx, request)
	}
	switch request.Action {
	case "file_upload", "file_read", "image_upload", "image_read", "image_draft", "image_discard":
		return s.transfer(ctx, request)
	case "file_sync", "file_cancel":
		return response, FailKey("unsupported", "err.conv.unsupported_action")
	}
	defer func() {
		if projectionErr := s.catalog.annotateReply(request, &response); projectionErr != nil && err == nil {
			err = projectionErr
		}
		if request.Source == "" && response.ConversationVersion != "" {
			response.ConversationVersion = withAccess(response.ConversationVersion, response.Conversation)
		}
		if response.Turn != nil && (response.Turn.Delivery == "queued" || response.Turn.Delivery == "accepted") {
			s.clearImageDraft(request)
		}
		s.mu.Lock()
		if slotRole := roleID; slotRole != "" {
			response.Queue = s.queueSnapshotLocked(s.slotLocked(slotRole))
		}
		if request.Action == "hello" || (request.Action == "peer_hello" && request.Source == "") {
			response.DraftImages, response.DraftQuality = s.imageDraftLocked(draftKey(request.ImageOwner, request.RestoreSlot))
		}
		s.mu.Unlock()
	}()
	descriptor, describeErr := s.describeRole(roleID)
	response.Capabilities, response.CanSend = descriptor.Capabilities, descriptor.CanSend
	if roleState.Archived {
		response.RoleArchived = true
		response.CanSend = false
	}
	response.Prompt = descriptor.Prompt.Normalize()
	if files, wsErr := s.workspaceForRole(roleID); wsErr == nil && files != nil {
		if st := files.Status(); st.Authorized && st.ExecutionMode != "" {
			response.ExecutionMode = st.ExecutionMode
		}
	}
	if describeErr == nil {
		caps := descriptor.Capabilities
		if (request.Action == "create" || request.Action == "submit" || request.Action == "prepare" || request.Action == "enqueue") && (!caps.History || !caps.DurableReceipts) ||
			(request.Action == "history" || request.Action == "message") && !caps.History || request.Action == "cancel" && !caps.Cancellation {
			return response, FailKey("unsupported", "err.conv.capability_unsupported")
		}
	}
	switch request.Action {
	case "activities":
		response.Activities, err = s.activities(request)
		return response, err
	case "approve_tool":
		response.Activities, err = s.approveTool(request)
		return response, err
	case "connect", "connection":
		if configuring {
			response.Connection = "unavailable"
			return response, nil
		}
		if describeErr == nil {
			if roleConn, ok := s.runtime.(interface {
				ConnectionForRole(context.Context, string, bool) string
			}); ok {
				response.Connection = roleConn.ConnectionForRole(ctx, roleID, request.Action == "connect")
			} else if runtime, ok := s.runtime.(interface {
				Connection(context.Context, bool) string
			}); ok {
				response.Connection = runtime.Connection(ctx, request.Action == "connect")
			}
		}
		return response, nil
	case "prepare", "enqueue", "queue", "queue_item":
		if describeErr != nil && (request.Action == "prepare" || request.Action == "enqueue") {
			return response, describeErr
		}
		return s.queueCall(request, roleState, response)
	case "hello", "peer_hello":
		return response, describeErr
	case "list":
		s.mu.Lock()
		snap := s.listSnapshotLocked()
		s.mu.Unlock()
		// Collect local filter choices during the existing scan, before
		// narrowing by node or page. Never enumerate other senders for peers.
		if request.Offset == 0 && request.Source == "" && request.Include == nil && request.Membership != "current" {
			response.FormerSources = make(map[string]string)
		}
		convs, err := s.catalog.list(target.Role, request.Offset, request.Source, func(row conversationRecord) bool {
			conv := row.Conversation
			if !snap.visible(row) || request.Include != nil && !request.Include(conv.ID) {
				return false
			}
			if conv.PastMembership && response.FormerSources != nil {
				response.FormerSources[conv.SourceNode] = conv.SourceName
			}
			return matchesRelation(conv, request.RelationNode, request.Membership)
		})
		for i := range convs {
			convs[i] = snap.decorate(convs[i])
		}
		response.Conversations = convs
		return response, err
	case "select":
		if request.Conversation == "" {
			return response, nil
		}
		return s.readOrCancel(ctx, request, response)
	case "create":
		if describeErr != nil {
			return response, describeErr
		}
		item, err := s.create(ctx, target, roleState.Revision, request.Operation)
		response.Conversation = &item
		return response, err
	case "submit":
		if describeErr != nil {
			return response, describeErr
		}
		turn, err := s.submit(ctx, request)
		response.Turn = turn
		return response, err
	default:
		return s.readOrCancel(ctx, request, response)
	}
}

func (s *Service) readOrCancel(ctx context.Context, request Request, response Response) (Response, error) {
	item, err := s.catalog.conversationForTarget(request.Conversation, request.Target)
	if err != nil {
		return response, err
	}
	roleID := item.roleID()
	if request.Action == "history" {
		response.ConversationVersion = s.conversationVersion(item)
	}
	if item.Conversation.State == "creating" && request.Action == "history" {
		// Reading an unprepared or failed conversation never retries creation.
		// A subsequent explicit send queues a new preparation with the same key.
		if snap, snapErr := s.conversationSnapshot(request.Conversation); snapErr == nil {
			response.Conversation = &snap
		} else {
			response.Conversation = &item.Conversation
		}
		return response, nil
	}
	response.Conversation = &item.Conversation
	if request.Operation != "" {
		record, err := s.catalog.turn(request.Operation)
		if err != nil {
			if (request.Action == "reconcile" || request.Action == "cancel") && isMissing(err) {
				if queued, source, ok, promoted := s.queuedTurn(roleID, request.Conversation, request.Operation); ok {
					if request.Action == "cancel" && request.Source != "" && source != request.Source {
						return response, FailKey("forbidden", "err.peer.chat_denied")
					}
					response.Turn = &queued
					if !promoted {
						if request.Action == "cancel" {
							return response, FailKey("not_ready", "err.conv.nothing_to_stop")
						}
						if snap, snapErr := s.conversationSnapshot(request.Conversation); snapErr == nil {
							response.Conversation = &snap
						}
						response.Activities = &wire.ToolActivityPage{}
						return response, nil
					}
					record.Turn, record.Source, record.Target = queued, source, request.Target
					err = nil
				}
			}
		}
		if err != nil || record.Turn.Conversation != request.Conversation || record.Target != request.Target {
			return response, FailKey("not_found", "err.conv.op_wrong_conversation")
		}
		if request.Action == "cancel" && request.Source != "" && record.Source != request.Source {
			return response, FailKey("forbidden", "err.peer.chat_denied")
		}
		response.Turn = &record.Turn
	} else {
		response.Turn, err = s.catalog.latest(request.Conversation)
		if err != nil {
			return response, err
		}
	}
	// Desktop and peer reads must not wait out their transport deadline.
	// Inspect the binding before reconciliation, which may also need startup.
	if (request.PollStartup || request.Source != "") && (request.Action == "history" || request.Action == "message") {
		if rt, ok := s.runtime.(interface {
			PrepareRead(context.Context, Binding) (bool, error)
		}); ok {
			ready, err := rt.PrepareRead(ctx, item.Binding)
			if err != nil {
				return response, err
			}
			if !ready {
				response.Connection = "connecting"
				return response, FailKey("unavailable", "err.conv.runtime.starting_draft_kept")
			}
		}
	}
	switch request.Action {
	case "select":
		snap, snapErr := s.conversationSnapshot(request.Conversation)
		if snapErr != nil {
			return response, snapErr
		}
		response.Conversation = &snap
		return response, nil
	case "history":
		if response.Turn != nil && (response.Turn.Delivery != "accepted" || response.Turn.Persistence != "saved") {
			turn, _, reconcileErr := s.reconcileRole(ctx, roleID, response.Turn.Operation)
			if reconcileErr == nil {
				response.Turn = turn
			}
		}
		// Bound a later acknowledgement to activity already known when the
		// newest page was requested. Reconciliation above may have added it.
		activity, err := s.catalog.readActivities(request.Source, []string{request.Conversation})
		if err != nil {
			return response, err
		}
		page, err := s.runtime.History(ctx, item.Binding, request.Offset, request.Cursor)
		if err != nil && PublicError(err).MessageKey == "err.conv.runtime.starting_draft_kept" {
			// Other roles may already use the shared process while this
			// role's database is still being checked.
			response.Connection = "connecting"
			return response, err
		}
		if err == nil {
			s.decorateImages(request.Conversation, &page)
			updated := s.backfillHistoryConversation(item, page, request.Offset)
			if request.Offset == 0 {
				showActivity(&updated, activity[request.Conversation])
			}
			response.Conversation = &updated
		}
		response.Page = &page
		return response, err
	case "message":
		fragment, err := s.runtime.Message(ctx, item.Binding, request.Message, request.Offset)
		response.Fragment = &fragment
		return response, err
	case "cancel":
		if response.Turn == nil {
			return response, nil
		}
		if response.Turn.Delivery != "accepted" {
			return response, FailKey("not_ready", "err.conv.nothing_to_stop")
		}
		if err = s.cancelTurn(ctx, response.Turn.Operation); err != nil {
			return response, err
		}
		fallthrough
	case "reconcile":
		if response.Turn != nil {
			response.Turn, response.Live, err = s.reconcileRole(ctx, roleID, response.Turn.Operation)
			if snap, catErr := s.conversationSnapshot(request.Conversation); catErr == nil {
				response.Conversation = &snap
			}
			if err == nil {
				if acts, actErr := s.activities(Request{Target: request.Target, Conversation: request.Conversation, Operation: response.Turn.Operation, Offset: request.Offset}); actErr == nil && acts != nil {
					response.Activities = acts
				}
			}
		}
		return response, err
	}
	return response, FailKey("unsupported", "err.conv.unsupported_action")
}

func (s *Service) create(ctx context.Context, target Target, roleRevision string, operation string) (Conversation, error) {
	s.mu.Lock()
	if s.stopping || s.configuring {
		s.mu.Unlock()
		return Conversation{}, FailKey("busy", "err.conv.busy_switching")
	}
	slot := s.slotLocked(target.Role)
	if slot.fault != nil {
		err := slot.fault
		s.mu.Unlock()
		return Conversation{}, err
	}
	descriptor, err := s.describeRole(target.Role)
	if err != nil {
		s.mu.Unlock()
		return Conversation{}, err
	}
	item := createRecord(target, roleRevision, operation, descriptor)
	if err := s.catalog.claimOperation(operation, opClaim{Target: target, Kind: "create", Conversation: item.Conversation.ID}); err != nil {
		s.mu.Unlock()
		return Conversation{}, err
	}
	old, err := s.catalog.conversation(item.Conversation.ID)
	if err == nil {
		item = old
	} else if PublicError(err).Code != "not_found" {
		s.mu.Unlock()
		return Conversation{}, err
	} else if err = s.catalog.saveConversation(item); err != nil {
		s.mu.Unlock()
		return Conversation{}, err
	}
	if item.Conversation.State == "ready" || slot.creating[item.Conversation.ID] {
		s.mu.Unlock()
		return item.Conversation, nil
	}
	s.mu.Unlock()
	item, err = s.finishCreation(ctx, item)
	return item.Conversation, err
}

func (s *Service) finishCreation(ctx context.Context, item conversationRecord) (conversationRecord, error) {
	s.mu.Lock()
	// A history read may have captured creating before another caller completed
	// creation and submitted a turn. Never publish that stale directory snapshot.
	current, err := s.catalog.conversation(item.Conversation.ID)
	if err != nil {
		s.mu.Unlock()
		return item, err
	}
	item = current
	if item.Conversation.State == "ready" {
		s.mu.Unlock()
		return item, nil
	}
	slot := s.slotLocked(item.roleID())
	if s.stopping || s.configuring || slot.creating[item.Conversation.ID] {
		s.mu.Unlock()
		return item, FailKey("busy", "err.conv.busy_creating_refresh")
	}
	slot.creating[item.Conversation.ID] = true
	s.wg.Add(1)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(slot.creating, item.Conversation.ID)
		s.mu.Unlock()
		s.wg.Done()
	}()
	bound, err := s.runtime.Create(ctx, item.Binding)
	if err != nil {
		return item, err
	}
	if !bound.matchesRole(item.Conversation.Target.Role) {
		return item, FailKey("binding_changed", "err.conv.catalog_mismatch")
	}
	bound.Role = item.Conversation.Target.Role
	item.Binding, item.Conversation.State = bound, "ready"
	item.Conversation.UpdatedAt = time.Now().UTC()
	if err = s.catalog.saveConversation(item); err != nil {
		return item, err
	}
	return item, nil
}

// BeginConfiguration closes admission atomically with the busy check. The app
// must defer the returned release until credentials and settings are settled.
func (s *Service) BeginConfiguration() (func(), error) {
	release, _, err := s.BeginConfigurationWithBusyRoles()
	return release, err
}

// BeginConfigurationWithBusyRoles closes admission atomically across all roles
// and reports any busy role IDs when L1 static configuration cannot proceed yet.
func (s *Service) BeginConfigurationWithBusyRoles() (func(), []string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.configuring || s.hasAnyWorkLocked() {
		return nil, s.busyRoleIDsLocked(), FailKey("busy", "err.conv.busy_before_model_settings")
	}
	s.configuring = true
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.configuring = false
			s.wakeWaitingRolesLocked()
			s.drainNextBackfillLocked()
			s.mu.Unlock()
		})
	}, nil, nil
}

func (s *Service) BeginStop(confirmed bool, otherAdmission ...func() bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !confirmed && s.hasAnyWorkLocked() {
		return false
	}
	for _, ready := range otherAdmission {
		if !ready() {
			return false
		}
	}
	s.stopping = true
	return true
}

func (s *Service) Close() error {
	s.close.Do(func() {
		s.BeginStop(true)
		s.mu.Lock()
		type activeTurn struct {
			roleID    string
			operation string
		}
		var active []activeTurn
		for _, id := range s.sortedSlotIDsLocked() {
			slot := s.slots[id]
			s.discardQueueLocked(slot)
			if slot.active != nil {
				active = append(active, activeTurn{roleID: id, operation: slot.active.Turn.Operation})
			}
		}
		s.mu.Unlock()
		if len(active) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			var cancelWG sync.WaitGroup
			for _, a := range active {
				a := a
				cancelWG.Add(1)
				go func() {
					defer cancelWG.Done()
					_ = s.cancelTurn(ctx, a.operation)
					_, _, _ = s.reconcileRole(ctx, a.roleID, a.operation)
				}()
			}
			cancelWG.Wait()
			cancel()
		}
		s.cancel()
		s.closeDesktopImages()
		s.closeErr = s.runtime.Close()
		s.wg.Wait()
		s.mu.Lock()
		for _, slot := range s.slots {
			slot.queue = nil
		}
		s.mu.Unlock()
	})
	return s.closeErr
}

func isMissing(err error) bool { return errors.Is(err, store.ErrNotFound) }
