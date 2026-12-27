package conversation

import (
	"context"
	"time"
)

func (s *Service) wakeSlotLocked(slot *roleSlot) {
	if !slot.queueStarted && !s.stopping {
		slot.queueStarted = true
		s.wg.Add(1)
		s.Start()
		go s.runQueue(slot)
	}
	select {
	case slot.queueWake <- struct{}{}:
	default:
	}
}

func (s *Service) runQueue(slot *roleSlot) {
	defer s.wg.Done()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-slot.queueWake:
		case <-ticker.C:
		}
		if entry := s.nextQueued(slot); entry != nil {
			s.executeQueued(slot, entry)
		}
	}
}

func (s *Service) nextQueued(slot *roleSlot) *queuedOperation {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || slot.fault != nil || len(slot.queue) == 0 {
		return nil
	}
	entry := slot.queue[0]
	if entry.item.State == "unknown" {
		record, err := s.catalog.turn(entry.request.Operation)
		if err != nil {
			return nil
		}
		entry.turn = record.Turn
		if record.Turn.Delivery == "accepted" {
			slot.queue[0] = nil
			slot.queue = slot.queue[1:]
			if len(entry.request.ImageIDs) > 0 {
				s.mediaDrafts.syncImageRefsLocked()
			}
			if slot.queuePaused == "unknown" {
				slot.queuePaused = ""
			}
			s.wakeSlotLocked(slot)
			return nil
		}
		if !record.Unsettled {
			entry.item.State = "failed"
		}
	}
	if entry.item.State == "failed" {
		s.settleQueueFailureLocked(slot, entry)
		return nil
	}
	if slot.queuePaused != "" || slot.active != nil || s.configuring || entry.item.State != "queued" {
		return nil
	}
	if entry.item.Kind == "send" && !s.canAcquireTurnSlotLocked(slot.roleID, true) {
		return nil
	}
	entry.item.State = "preparing"
	entry.item.Error = nil
	return entry
}

func (s *Service) executeQueued(slot *roleSlot, entry *queuedOperation) {
	ctx, cancel := context.WithTimeout(s.ctx, 210*time.Second)
	defer cancel()
	item, err := s.catalog.conversation(entry.item.Conversation)
	if err == nil && entry.item.Kind == "create" {
		_, err = s.finishCreation(ctx, item)
	}
	if err == nil && entry.item.Kind == "send" {
		err = runtimePrepareSend(s.runtime, ctx, item.Binding)
	}
	s.mu.Lock()
	if s.stopping || len(slot.queue) == 0 || slot.queue[0] != entry {
		s.mu.Unlock()
		return
	}
	if entry.item.State == "failed" {
		s.settleQueueFailureLocked(slot, entry)
		s.mu.Unlock()
		return
	}
	if err != nil {
		if PublicError(err).Code == "busy" {
			entry.item.State = "queued"
		} else {
			entry.item.State = "failed"
			entry.item.Error = PublicError(err)
			s.settleQueueFailureLocked(slot, entry)
		}
		s.mu.Unlock()
		return
	}
	if entry.item.Kind == "create" {
		slot.queue[0] = nil
		slot.queue = slot.queue[1:]
		s.wakeSlotLocked(slot)
		s.mu.Unlock()
		return
	}
	if slot.queuePaused != "" {
		entry.item.State = "queued"
		s.mu.Unlock()
		return
	}
	entry.item.State = "sending"
	s.mu.Unlock()
	request := entry.request
	request.Action = "submit"
	turn, err := s.dispatch(s.ctx, request, true)
	s.mu.Lock()
	if turn != nil {
		entry.turn = *turn
	}
	if turn != nil && turn.Delivery == "accepted" {
		slot.queue[0] = nil
		slot.queue = slot.queue[1:]
		if len(entry.request.ImageIDs) > 0 {
			s.mediaDrafts.syncImageRefsLocked()
		}
	} else if turn != nil && turn.Delivery == "unknown" {
		entry.item.State = "unknown"
		slot.queuePaused = "unknown"
	} else if entry.item.State == "failed" {
		// Revocation may have won the lock after dispatch returned busy.
		s.settleQueueFailureLocked(slot, entry)
	} else if PublicError(err).Code == "busy" {
		entry.item.State = "queued"
	} else {
		entry.item.State = "failed"
		entry.item.Error = PublicError(err)
		s.settleQueueFailureLocked(slot, entry)
	}
	s.wakeSlotLocked(slot)
	s.wakeWaitingRolesLocked()
	s.mu.Unlock()
}
