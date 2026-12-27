package conversation

import "time"

func (entry *queuedOperation) rejectPendingSend() {
	if entry.item.Kind == "send" && entry.turn.Delivery == "queued" {
		entry.turn.Delivery, entry.turn.Run = "rejected", "failed"
		entry.turn.UpdatedAt = time.Now().UTC()
		entry.rejectionPending = true
	}
}

// A failed operation is terminal, not a user-managed queue item. Retain a
// bounded RAM snapshot for presentation and host reconstruction, outside FIFO.
func (s *Service) settleQueueFailureLocked(slot *roleSlot, entry *queuedOperation) bool {
	failed := []*queuedOperation{entry}
	if entry.item.Kind == "create" {
		for _, dependent := range slot.queue[1:] {
			if dependent.item.Conversation == entry.item.Conversation {
				dependent.item.State, dependent.item.Error = "failed", entry.item.Error
				failed = append(failed, dependent)
			}
		}
	}
	// Publish terminal metadata before releasing custody. A storage error leaves
	// the failed head in place for metadata-only retry, never another Submit.
	for _, item := range failed {
		item.rejectPendingSend()
		if !item.rejectionPending {
			continue
		}
		if err := s.saveQueueIntent(item.request, item.turn); err != nil {
			return false
		}
		item.rejectionPending = false
	}
	remove := make(map[*queuedOperation]bool, len(failed))
	for _, item := range failed {
		remove[item] = true
		slot.queueFailures = append(slot.queueFailures, item)
		if item.imagesRevoked && len(item.request.ImageIDs) > 0 {
			// Revocation may have run while dispatch still held the original.
			s.mediaDrafts.syncOwnerImagesLocked(item.request.ImageOwner, item.request.ImageIDs...)
		}
	}
	remaining := slot.queue[:0]
	for _, item := range slot.queue {
		if !remove[item] {
			remaining = append(remaining, item)
		}
	}
	clear(slot.queue[len(remaining):])
	slot.queue = remaining
	if excess := len(slot.queueFailures) - QueueMessageLimit; excess > 0 {
		discard := make(map[string][]string)
		for _, entry := range slot.queueFailures[:excess] {
			if len(entry.request.ImageIDs) > 0 {
				owner := entry.request.ImageOwner
				discard[owner] = append(discard[owner], entry.request.ImageIDs...)
			}
		}
		clear(slot.queueFailures[:excess])
		slot.queueFailures = slot.queueFailures[excess:]
		for owner, ids := range discard {
			s.mediaDrafts.syncOwnerImagesLocked(owner, ids...)
		}
	}
	slot.queuePaused = ""
	s.wakeSlotLocked(slot)
	return true
}
