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

// Service has one node-wide generation slot. It shares no scheduling state with
// file tasks. The catalog persists identities; queued text lives only in RAM
// until Runtime takes durable custody of the message body.
type Service struct {
	generator             ImageGenerator
	generating            sync.Mutex
	media                 *chatmedia.Store
	imageDrafts           map[string]imageDraft
	dispatchImages        []string
	queue                 []*queuedOperation
	queuePaused           string
	queueFailures         []*queuedOperation
	queueWake             chan struct{}
	queueStarted          bool
	queueRevision         uint64
	mu                    sync.Mutex
	observe               sync.Mutex
	catalog               catalog
	runtime               Runtime
	active                *turnRecord
	dispatching           bool
	creating              map[string]bool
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

func New(node string, records *store.Store, runtime Runtime) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{catalog: catalog{store: records, people: &participants{}, target: Target{Node: node, Role: DefaultRole}}, runtime: runtime,
		creating: map[string]bool{}, queueWake: make(chan struct{}, 1), ctx: ctx, cancel: cancel,
		firstUserText: map[string]pendingOpCandidate{}, earliestHistoryUser: map[string]historyAnchor{},
		titleInFlight: map[string]bool{}, titleAttemptedOp: map[string]string{},
		titleSummaryQueued: map[string]int{}, titleBackfillInFlight: map[string]bool{},
		titleBackfillDone: map[string]bool{}, titleBackfillQueued: map[string]int{}}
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
		if s.active != nil {
			s.fault = FailKey("recovery_required", "err.conv.multiple_unreconciled")
			return
		}
		copy := record
		s.active = &copy
		// A catalog write may have failed between reserving the turn and touching
		// its conversation. Restore the metadata pointer without replaying text.
		item, err := s.catalog.conversation(record.Turn.Conversation)
		if err == nil {
			item.LatestOperation = record.Turn.Operation
			err = s.catalog.saveConversation(item)
		}
		if err != nil {
			s.fault = err
			return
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
					_, _, _ = s.reconcile(s.ctx, "")
				case <-s.ctx.Done():
					return
				}
			}
		}()
	})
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
	if request.Action != "hello" && request.Target != s.Target() {
		return response, FailKey("wrong_target", "err.conv.wrong_node_target")
	}
	s.mu.Lock()
	fault, stopping := s.fault, s.stopping
	response.Busy = s.active != nil
	if s.active != nil {
		response.ActiveConversation = s.active.Turn.Conversation
	}
	s.mu.Unlock()
	if fault != nil {
		return response, fault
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
		return Response{Target: s.Target(), PendingApprovals: s.pendingApprovals()}, nil
	}
	if request.Action == "results" {
		page, err := s.Results(request.Conversation, int64(request.Offset), 0)
		if err == nil && request.Source == "" {
			conv := Conversation{ID: request.Conversation}
			if err = s.catalog.projectOne(&conv); err != nil {
				return response, err
			}
			page.ConversationVersion = withAccess(page.ConversationVersion, &conv)
		}
		return Response{Target: s.Target(), Results: &page}, err
	}
	response.GenerationEnabled = s.generator != nil
	if request.Action == "image_generate" {
		return s.generate(ctx, request)
	}
	if request.Action == "image_upload" || request.Action == "image_read" || request.Action == "image_draft" || request.Action == "image_discard" {
		return s.transfer(ctx, request)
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
		response.Queue = s.queueSnapshotLocked()
		if request.Action == "hello" {
			response.DraftImages, response.DraftQuality = s.imageDraftLocked(draftKey("", request.RestoreSlot))
		}
		s.mu.Unlock()
	}()
	descriptor, describeErr := s.runtime.Describe()
	response.Capabilities, response.CanSend = descriptor.Capabilities, descriptor.CanSend
	response.Prompt = descriptor.Prompt.Normalize()
	if files, wsErr := s.Workspace(); wsErr == nil && files != nil {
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
		if runtime, ok := s.runtime.(interface {
			Connection(context.Context, bool) string
		}); ok && describeErr == nil {
			response.Connection = runtime.Connection(ctx, request.Action == "connect")
		}
		return response, nil
	case "prepare", "enqueue", "queue", "queue_item":
		if describeErr != nil && (request.Action == "prepare" || request.Action == "enqueue") {
			return response, describeErr
		}
		return s.queueCall(request, response)
	case "hello":
		return response, describeErr
	case "list":
		s.mu.Lock()
		snap := s.listSnapshotLocked()
		s.mu.Unlock()
		convs, err := s.catalog.list(request.Offset, request.Source, func(row conversationRecord) bool {
			return snap.visible(row) && matchesRelation(row.Conversation, request.RelationNode) && (request.Include == nil || request.Include(row.Conversation.ID))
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
		item, err := s.create(ctx, request.Operation)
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
	item, err := s.catalog.conversation(request.Conversation)
	if err != nil {
		return response, err
	}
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
				if queued, source, ok, promoted := s.queuedTurn(request.Conversation, request.Operation); ok {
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
					record.Turn, record.Source = queued, source
					err = nil
				}
			}
		}
		if err != nil || record.Turn.Conversation != request.Conversation {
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
	// A cold remote history read must not wait out the transport deadline.
	// Inspect the binding before reconciliation, which may also need startup.
	if request.Source != "" && (request.Action == "history" || request.Action == "message") {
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
			turn, _, reconcileErr := s.reconcile(ctx, response.Turn.Operation)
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
			response.Turn, response.Live, err = s.reconcile(ctx, response.Turn.Operation)
			if snap, catErr := s.conversationSnapshot(request.Conversation); catErr == nil {
				response.Conversation = &snap
			}
			if err == nil {
				if acts, actErr := s.activities(Request{Conversation: request.Conversation, Operation: response.Turn.Operation, Offset: request.Offset}); actErr == nil && acts != nil {
					response.Activities = acts
				}
			}
		}
		return response, err
	}
	return response, FailKey("unsupported", "err.conv.unsupported_action")
}

func (s *Service) create(ctx context.Context, operation string) (Conversation, error) {
	s.mu.Lock()
	if s.stopping || s.configuring {
		s.mu.Unlock()
		return Conversation{}, FailKey("busy", "err.conv.busy_switching")
	}
	descriptor, err := s.runtime.Describe()
	if err != nil {
		s.mu.Unlock()
		return Conversation{}, err
	}
	item := createRecord(s.Target(), operation, descriptor)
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
	if item.Conversation.State == "ready" || s.creating[item.Conversation.ID] {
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
	if s.stopping || s.configuring || s.creating[item.Conversation.ID] {
		s.mu.Unlock()
		return item, FailKey("busy", "err.conv.busy_creating_refresh")
	}
	s.creating[item.Conversation.ID] = true
	s.wg.Add(1)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.creating, item.Conversation.ID)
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.configuring || s.active != nil || len(s.creating) != 0 || len(s.queue) != 0 {
		return nil, FailKey("busy", "err.conv.busy_before_model_settings")
	}
	s.configuring = true
	var once sync.Once
	return func() { once.Do(func() { s.mu.Lock(); s.configuring = false; s.mu.Unlock() }) }, nil
}

func (s *Service) BeginStop(confirmed bool, otherAdmission ...func() bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !confirmed && (s.active != nil || len(s.creating) != 0 || len(s.queue) != 0) {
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
		s.discardQueueLocked()
		var operation string
		if s.active != nil {
			operation = s.active.Turn.Operation
		}
		s.mu.Unlock()
		if operation != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_ = s.cancelTurn(ctx, operation)
			_, _, _ = s.reconcile(ctx, operation)
			cancel()
		}
		s.cancel()
		s.closeErr = s.runtime.Close()
		s.wg.Wait()
		s.mu.Lock()
		s.queue = nil
		s.mu.Unlock()
	})
	return s.closeErr
}

func isMissing(err error) bool { return errors.Is(err, store.ErrNotFound) }
