package workers

import (
	"sort"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation/core"
)

// interactionCoordinator manages pending worker interactions, reply receipts,
// human-interaction observers, and per-turn waiter subscriptions.
// All *Locked methods require the caller to hold Service.mu so interaction
// state transitions commit atomically with turns, workers, and store writes.
type interactionCoordinator struct {
	publishMu        sync.Mutex // serialize popup snapshots from decisions and fallback timers
	pending          map[string]*pendingInteraction
	replyReceipts    map[replyReceiptKey]replyReceipt
	onChanged        func([]InteractionView)
	onDetailsChanged func([]InteractionDetails)
	waiters          map[string][]chan struct{} // turnID -> waiter notification channels
}

func newInteractionCoordinator() interactionCoordinator {
	return interactionCoordinator{
		pending: map[string]*pendingInteraction{},
		waiters: map[string][]chan struct{}{},
	}
}

func (c *interactionCoordinator) addPendingLocked(reqID string, pi *pendingInteraction) {
	if c.pending == nil {
		c.pending = map[string]*pendingInteraction{}
	}
	c.pending[reqID] = pi
}

func (c *interactionCoordinator) getPendingLocked(reqID string) (*pendingInteraction, bool) {
	pi, ok := c.pending[reqID]
	return pi, ok
}

func (c *interactionCoordinator) deletePendingLocked(reqID string) {
	if pi := c.pending[reqID]; pi != nil && pi.popupTimer != nil {
		pi.popupTimer.Stop()
	}
	delete(c.pending, reqID)
}

func (c *interactionCoordinator) pendingListForTurnLocked(turnID string) []*pendingInteraction {
	type item struct {
		pi   *pendingInteraction
		view InteractionView
	}
	var list []item
	for _, pi := range c.pending {
		if pi.isResolved() {
			continue
		}
		v := pi.snapshot()
		if v.TurnID == turnID {
			list = append(list, item{pi: pi, view: v})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		return compareInteractionView(list[i].view, list[j].view)
	})
	out := make([]*pendingInteraction, len(list))
	for i := range list {
		out[i] = list[i].pi
	}
	return out
}

func (c *interactionCoordinator) pendingForTurnLocked(turnID string) *InteractionView {
	list := c.pendingListForTurnLocked(turnID)
	if len(list) == 0 {
		return nil
	}
	v := list[0].snapshot()
	return &v
}

func (c *interactionCoordinator) waitingApprovalLocked(t Turn) bool {
	if t.State == TurnWaitingApproval {
		return true
	}
	pending := c.pendingForTurnLocked(t.ID)
	return pending != nil && pending.Kind == InteractionApproval
}

func (c *interactionCoordinator) listHumanDetailsLocked() []InteractionDetails {
	out := make([]InteractionDetails, 0, len(c.pending))
	for _, pi := range c.pending {
		if pi.isResolved() {
			continue
		}
		d := pi.detailSnapshot()
		if d.VisibleToHuman {
			out = append(out, d)
		}
	}
	return out
}

func (c *interactionCoordinator) listAllDetailsLocked() []InteractionDetails {
	out := make([]InteractionDetails, 0, len(c.pending))
	for _, pi := range c.pending {
		if pi.isResolved() {
			continue
		}
		out = append(out, pi.detailSnapshot())
	}
	return out
}

func (c *interactionCoordinator) listHumanLocked() []InteractionView {
	out := make([]InteractionView, 0, len(c.pending))
	for _, pi := range c.pending {
		if pi.isResolved() {
			continue
		}
		v := pi.snapshot()
		if v.VisibleToHuman {
			out = append(out, v)
		}
	}
	return out
}

func (c *interactionCoordinator) listAllLocked() []InteractionView {
	out := make([]InteractionView, 0, len(c.pending))
	for _, pi := range c.pending {
		if pi.isResolved() {
			continue
		}
		out = append(out, pi.snapshot())
	}
	return out
}

func (c *interactionCoordinator) lookupAndPruneReceiptLocked(key replyReceiptKey, now time.Time) (ReplyResult, bool, error) {
	if receipt, ok := c.replyReceipts[key]; ok && now.Sub(receipt.saved) < 24*time.Hour {
		return receipt.result, true, nil
	}
	for k, receipt := range c.replyReceipts {
		if now.Sub(receipt.saved) >= 24*time.Hour {
			delete(c.replyReceipts, k)
		}
	}
	if len(c.replyReceipts) >= 4096 {
		return ReplyResult{}, false, core.Fail("busy", "Worker reply receipt capacity is exhausted")
	}
	return ReplyResult{}, false, nil
}

func (c *interactionCoordinator) saveReceiptLocked(key replyReceiptKey, res ReplyResult, now time.Time) {
	if c.replyReceipts == nil {
		c.replyReceipts = make(map[replyReceiptKey]replyReceipt)
	}
	c.replyReceipts[key] = replyReceipt{res, now}
}

func (c *interactionCoordinator) setObserverLocked(fn func([]InteractionView)) {
	c.onChanged = fn
}

func (c *interactionCoordinator) observerLocked() func([]InteractionView) {
	return c.onChanged
}

func (c *interactionCoordinator) setDetailsObserverLocked(fn func([]InteractionDetails)) {
	c.onDetailsChanged = fn
}

func (c *interactionCoordinator) detailsObserverLocked() func([]InteractionDetails) {
	return c.onDetailsChanged
}

func (c *interactionCoordinator) subscribeWaiterLocked(turnID string) chan struct{} {
	if c.waiters == nil {
		c.waiters = map[string][]chan struct{}{}
	}
	ch := make(chan struct{}, 1)
	c.waiters[turnID] = append(c.waiters[turnID], ch)
	return ch
}

func (c *interactionCoordinator) unsubscribeWaiterLocked(turnID string, target chan struct{}) {
	list := c.waiters[turnID]
	for i, ch := range list {
		if ch == target {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(c.waiters, turnID)
	} else {
		c.waiters[turnID] = list
	}
}

func (c *interactionCoordinator) snapshotWaitersLocked(turnID string) []chan struct{} {
	return append([]chan struct{}(nil), c.waiters[turnID]...)
}
