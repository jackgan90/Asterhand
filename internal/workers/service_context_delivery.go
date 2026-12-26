package workers

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// contextDeliveryCoordinator manages context extraction concurrency/shutdown,
// pending unpersisted reconciliation records, and late start-ACK persistence.
// All *Locked methods require the caller to hold Service.mu so context delivery
// and reconciliation records stay atomic with turn, worker, and lock state.
type contextDeliveryCoordinator struct {
	extractCtx          context.Context
	extractCancel       context.CancelFunc
	ctxExtractSlots     chan struct{}
	reconcileProbeSlots chan struct{}
	pendingReconcile    map[string]pendingReconcileInfo // turnID -> unpersisted reconciliation
	pendingLateAcks     map[string]pendingLateAckInfo   // turnID -> unpersisted late ACK
}

func newContextDeliveryCoordinator() contextDeliveryCoordinator {
	extractCtx, extractCancel := context.WithCancel(context.Background())
	return contextDeliveryCoordinator{
		extractCtx:          extractCtx,
		extractCancel:       extractCancel,
		ctxExtractSlots:     make(chan struct{}, maxGlobalContextExtracts),
		reconcileProbeSlots: make(chan struct{}, maxGlobalContextExtracts),
		pendingReconcile:    map[string]pendingReconcileInfo{},
		pendingLateAcks:     map[string]pendingLateAckInfo{},
	}
}

func (c *contextDeliveryCoordinator) setPendingReconcileLocked(turnID string, info pendingReconcileInfo) {
	if c.pendingReconcile == nil {
		c.pendingReconcile = map[string]pendingReconcileInfo{}
	}
	c.pendingReconcile[turnID] = info
}

func (c *contextDeliveryCoordinator) getPendingReconcileLocked(turnID string) (pendingReconcileInfo, bool) {
	pr, ok := c.pendingReconcile[turnID]
	return pr, ok
}

func (c *contextDeliveryCoordinator) deletePendingReconcileLocked(turnID string) {
	delete(c.pendingReconcile, turnID)
}

func (c *contextDeliveryCoordinator) hasPendingReconcileForWorkerLocked(workerID string) bool {
	for _, pr := range c.pendingReconcile {
		if pr.workerID == workerID {
			return true
		}
	}
	return false
}

func (c *contextDeliveryCoordinator) markPendingReconcileRevokedLocked(turnID, reason string) bool {
	pr, ok := c.pendingReconcile[turnID]
	if !ok {
		return false
	}
	if !pr.revoked {
		pr.revoked = true
		pr.revokeReason = firstNonEmpty(pr.revokeReason, reason)
		c.pendingReconcile[turnID] = pr
	}
	return true
}

func (c *contextDeliveryCoordinator) setPendingLateAckLocked(turnID string, info pendingLateAckInfo) {
	if c.pendingLateAcks == nil {
		c.pendingLateAcks = map[string]pendingLateAckInfo{}
	}
	c.pendingLateAcks[turnID] = info
}

func (c *contextDeliveryCoordinator) deletePendingLateAckLocked(turnID string) {
	delete(c.pendingLateAcks, turnID)
}

func (c *contextDeliveryCoordinator) flushPendingLateAckLocked(store *Store, turnID string) error {
	la, ok := c.pendingLateAcks[turnID]
	if !ok {
		return nil
	}
	_, _, _, err := store.CommitSnapshotDeliveredAndPromoteSID(la.workerID, la.turnID, la.nativeTurnID, "", la.attemptEpoch, false, la.deliveredAt)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	delete(c.pendingLateAcks, turnID)
	return nil
}

func (c *contextDeliveryCoordinator) flushPendingLateAcksForWorkerLocked(store *Store, workerID string) error {
	for tid, la := range c.pendingLateAcks {
		if la.workerID != workerID {
			continue
		}
		_, _, _, err := store.CommitSnapshotDeliveredAndPromoteSID(la.workerID, la.turnID, la.nativeTurnID, "", la.attemptEpoch, false, la.deliveredAt)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		delete(c.pendingLateAcks, tid)
	}
	return nil
}

func (c *contextDeliveryCoordinator) flushAllPendingLateAcksLocked(store *Store) error {
	var errs []error
	for tid, la := range c.pendingLateAcks {
		_, _, _, err := store.CommitSnapshotDeliveredAndPromoteSID(la.workerID, la.turnID, la.nativeTurnID, "", la.attemptEpoch, false, la.deliveredAt)
		if err == nil || errors.Is(err, ErrNotFound) {
			delete(c.pendingLateAcks, tid)
		} else {
			errs = append(errs, fmt.Errorf("flush late ack %s: %w", tid, err))
		}
	}
	return errors.Join(errs...)
}

func (c *contextDeliveryCoordinator) appendProtectedWorkersLocked(seen map[string]bool, out []string) []string {
	for _, pr := range c.pendingReconcile {
		if pr.workerID != "" && !seen[pr.workerID] {
			seen[pr.workerID] = true
			out = append(out, pr.workerID)
		}
	}
	for _, la := range c.pendingLateAcks {
		if la.workerID != "" && !seen[la.workerID] {
			seen[la.workerID] = true
			out = append(out, la.workerID)
		}
	}
	return out
}

func (c *contextDeliveryCoordinator) recordStartAckResultLocked(store *Store, workerID, turnID, nativeTurnID string, attemptEpoch int, now time.Time) {
	_, _, _, err := store.CommitSnapshotDeliveredAndPromoteSID(workerID, turnID, nativeTurnID, "", attemptEpoch, false, now)
	if err != nil {
		c.setPendingLateAckLocked(turnID, pendingLateAckInfo{
			turnID:       turnID,
			workerID:     workerID,
			nativeTurnID: nativeTurnID,
			attemptEpoch: attemptEpoch,
			deliveredAt:  now,
		})
		return
	}
	c.deletePendingLateAckLocked(turnID)
}
