package conversation

import (
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/model"
)

func TestPeerRevokeBeforeDispatchRejectsWithoutWaitingForWorker(t *testing.T) {
	for _, origin := range []string{"direct", "delegated"} {
		t.Run(origin, func(t *testing.T) {
			s, rt, records := queueFixture(t)
			id := createFixture(t, s)
			storage := &failingQueueSettlementStore{metadataStore: records}
			storage.fail.Store(true)
			s.catalog.store = storage
			rt.prepareGate = make(chan struct{})
			const source = "A.pair"
			req := queuedRequest(id, "withdraw before submit")
			req.Target = s.Target()
			if origin == "direct" {
				req.Source = source
			} else {
				req.AuthSource = source
			}
			queued := queueCallOK(t, s, req).Turn
			select {
			case <-rt.prepared:
			case <-time.After(3 * time.Second):
				t.Fatal("queue did not start preparing")
			}
			s.RevokePeer("A.other")
			if got := queueCallOK(t, s, req).Turn; got.Delivery != "queued" {
				t.Fatalf("another pairing withdrew the message: %+v", got)
			}
			s.RevokePeer(source)
			checkRejected := func(turn *Turn) {
				t.Helper()
				if turn == nil || turn.ID != queued.ID || turn.Operation != req.Operation ||
					turn.Delivery != "rejected" || turn.Run != "failed" {
					t.Fatalf("revoked turn: %+v", turn)
				}
			}
			// The worker cannot have settled the failed head yet.
			checkRejected(queueCallOK(t, s, Request{Action: "reconcile", Conversation: id, Operation: req.Operation}).Turn)
			checkRejected(queueCallOK(t, s, Request{Action: "queue_item", Conversation: id, Operation: req.Operation}).QueueItem.Turn)
			checkRejected(queueCallOK(t, s, req).Turn)
			_, status, err := s.OperationStatus(req.Operation)
			if err != nil {
				t.Fatal(err)
			}
			checkRejected(status)
			// Recheck the same request at the last admission lock, as if the
			// worker had already finished preparing when revocation took the lock.
			submit := req
			submit.Action = "submit"
			if _, err := s.dispatch(t.Context(), submit, true); PublicError(err).Code != "rejected" {
				t.Fatalf("revoked dispatch was not refused: %v", err)
			}
			close(rt.prepareGate)
			awaitQueue(t, s, func(q *QueueState) bool {
				return storage.failures.Load() > 0 && len(q.Entries) == 1 && q.Entries[0].State == "failed" && len(q.Failures) == 0
			})
			storage.fail.Store(false)
			awaitQueue(t, s, func(q *QueueState) bool { return len(q.Entries) == 0 && len(q.Failures) == 1 })
			var intent queueIntent
			if err := records.Get("chat-intent", req.Operation, &intent); err != nil {
				t.Fatal(err)
			}
			checkRejected(&intent.Turn)
			if len(rt.calls) != 0 {
				t.Fatal("revoked message was submitted to the runtime")
			}
		})
	}
}

func TestPeerRevokeReleasesPendingAndFailedImages(t *testing.T) {
	s, rt, _ := queueFixture(t)
	s.EnableImages(t.TempDir())
	rt.capabilities = &Capabilities{History: true, DurableReceipts: true, ImageInput: true}
	rt.prepareGate = make(chan struct{})
	conv := queueCallOK(t, s, Request{Action: "create", Operation: model.ID()}).Conversation.ID
	const source, prefix = "A.pair", "owner."
	owner := prefix + conv
	pending := queuedRequest(conv, "with image")
	pending.Target = s.Target()
	pending.Source, pending.ImageOwner = source, owner
	pending.ImageIDs = []string{uploadDraft(t, s, owner)}
	old := uploadDraft(t, s, owner)
	pinned := uploadDraft(t, s, owner)
	files, err := s.mediaDrafts.store.Resolve(owner, []string{pinned})
	if err != nil {
		t.Fatal(err)
	}
	turn := model.ID()
	if err := s.mediaDrafts.store.Pin(conv, turn, files); err != nil {
		t.Fatal(err)
	}
	other := uploadDraft(t, s, "another")
	s.mu.Lock()
	slot := s.slotLocked(DefaultRole)
	slot.queueFailures = []*queuedOperation{
		{request: Request{CallContext: CallContext{Source: source, ImageOwner: owner}, ImageIDs: []string{old, pinned}}, item: QueueItem{Kind: "send", State: "failed", Conversation: conv}},
		{request: Request{CallContext: CallContext{Source: "A.other", ImageOwner: "another"}, ImageIDs: []string{other}}, item: QueueItem{Kind: "send", State: "failed", Conversation: conv}},
	}
	s.mu.Unlock()
	queued := queueCallOK(t, s, pending)
	select {
	case <-rt.prepared:
	case <-time.After(3 * time.Second):
		t.Fatal("queue did not start preparing")
	}
	s.RevokePeer(source)
	s.DiscardIncomingImages(prefix)
	close(rt.prepareGate)
	awaitQueue(t, s, func(q *QueueState) bool {
		for _, item := range q.Failures {
			if item.Operation == pending.Operation {
				return true
			}
		}
		return false
	})
	for _, id := range []string{old, pending.ImageIDs[0]} {
		if _, err := s.mediaDrafts.store.Resolve(owner, []string{id}); err == nil {
			t.Fatal("revocation retained unpinned image")
		}
	}
	var intent queueIntent
	if err := s.catalog.store.Get("chat-intent", pending.Operation, &intent); err != nil || intent.Digest != requestDigest(pending) || intent.Turn.ID != queued.Turn.ID || intent.Turn.Delivery != "rejected" {
		t.Fatalf("lost intent: %+v %v", intent, err)
	}
	if history := s.mediaDrafts.store.History(conv, turn); len(history) != 1 || history[0].ID != pinned {
		t.Fatal("archive lost")
	}
	if _, err := s.mediaDrafts.store.Resolve("another", []string{other}); err != nil {
		t.Fatal("other pairing lost its image")
	}
}

func TestPeerRevokeIsScopedToActiveAndQueuedSource(t *testing.T) {
	s, rt, _ := queueFixture(t)
	rt.dispatchGate = make(chan struct{})
	delegationID := model.ID()
	target := queueCallOK(t, s, Request{
		CallContext: CallContext{Source: "A.pair"},
		Action:      "prepare", Operation: model.ID(),
		DelegationDepth: 1, SourceRole: DefaultRole, DelegationID: delegationID,
	}).Conversation
	first := queuedRequest(target.ID, "one")
	first.Source, first.Grant, first.DelegationDepth, first.SourceRole, first.DelegationID = "A.pair", "first", 1, DefaultRole, delegationID
	queueCallOK(t, s, first)
	launch := waitQueueSend(t, rt)
	if launch.submission.DelegationDepth != 1 || launch.submission.Grant != first.Grant {
		t.Fatal("queue did not preserve the admitted turn scope")
	}
	pending := queuedRequest(target.ID, "two")
	pending.Source, pending.DelegationDepth, pending.SourceRole, pending.DelegationID = first.Source, 1, DefaultRole, delegationID
	queueCallOK(t, s, pending)
	s.RevokePeer("A.anotherpair")
	s.RevokePeer(first.Source)
	close(rt.dispatchGate)
	select {
	case got := <-rt.cancels:
		if got != launch.submission.ID {
			t.Fatalf("wrong model turn cancelled: %s", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("active peer turn was not cancelled after dispatch")
	}
	awaitQueue(t, s, func(q *QueueState) bool {
		return len(q.Failures) == 1 && q.Failures[0].Operation == pending.Operation
	})
	var intent queueIntent
	if err := s.catalog.store.Get("chat-intent", pending.Operation, &intent); err != nil || intent.Source != first.Source || intent.DelegationDepth != 1 || intent.Turn.Delivery != "rejected" {
		t.Fatalf("missing origin on cancelled queue entry: %+v %v", intent, err)
	}
	completeQueueTurn(t, s, rt)
	local := queuedRequest(target.ID, "three")
	queueCallOK(t, s, local)
	next := waitQueueSend(t, rt)
	if next.submission.Text != local.Text || next.submission.DelegationDepth != 0 {
		t.Fatalf("unexpected next submission: %+v", next)
	}
}
