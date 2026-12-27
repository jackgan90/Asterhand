package conversation

import (
	"context"
	"strings"
	"time"
)

// RevokePeer withdraws only this pairing's work across every role slot on the
// node. Unknown deliveries keep their existing reconciliation records.
func (s *Service) RevokePeer(source string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if source == "" || s.stopping {
		return
	}
	for _, id := range s.sortedSlotIDsLocked() {
		slot := s.slots[id]
		for _, entry := range slot.queueFailures {
			if entry.request.EffectiveAuthSource() == source {
				entry.imagesRevoked = true
			}
		}
		for _, entry := range slot.queue {
			if entry.request.EffectiveAuthSource() != source || entry.item.State == "unknown" {
				continue
			}
			// Dispatch holds its own references through Pin. A failed operation
			// must not keep those originals alive after this peer loses access.
			entry.imagesRevoked = true
			if slot.active != nil && entry.item.Operation == slot.active.Turn.Operation {
				continue
			}
			entry.item.State = "failed"
			entry.item.Error = PublicError(FailKey("rejected", "err.peer.chat_denied"))
			entry.rejectPendingSend()
		}
		if slot.active != nil && slot.active.effectiveAuthSource() == source && slot.active.Unsettled {
			if slot.dispatching {
				// The model may not have seen the run ID yet.
				slot.active.cancelAfterDispatch = true
			} else {
				s.cancelPeerTurnLocked(slot.active)
			}
		}
		if len(slot.queue) > 0 {
			s.wakeSlotLocked(slot)
		}
	}
}

// RevokeRole withdraws queued work and requests cancellation for a single role
// (for example, during archive/teardown).
func (s *Service) RevokeRole(roleID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if roleID == "" || s.stopping {
		return
	}
	slot := s.existingSlotLocked(roleID)
	if slot == nil {
		return
	}
	for _, entry := range slot.queue {
		if entry.item.State == "unknown" {
			continue
		}
		entry.imagesRevoked = true
		if slot.active != nil && entry.item.Operation == slot.active.Turn.Operation {
			continue
		}
		entry.item.State = "failed"
		entry.item.Error = PublicError(FailKey("role_archived", "err.conv.role_archived"))
	}
	if slot.active != nil && slot.active.Unsettled {
		if slot.dispatching {
			slot.active.cancelAfterDispatch = true
		} else {
			s.cancelPeerTurnLocked(slot.active)
		}
	}
	if len(slot.queue) > 0 {
		s.wakeSlotLocked(slot)
	}
}

func (s *Service) collectSlotImageRefsLocked(live map[string]bool) {
	for _, slot := range s.slots {
		for _, id := range slot.dispatchImages {
			live[id] = true
		}
		for _, entries := range [][]*queuedOperation{slot.queue, slot.queueFailures} {
			for _, entry := range entries {
				if entry.imagesRevoked {
					continue
				}
				for _, id := range entry.request.ImageIDs {
					live[id] = true
				}
			}
		}
	}
}

func (s *Service) revokeRoleQueueMediaLocked(roleID string) {
	if slot := s.existingSlotLocked(roleID); slot != nil {
		for _, entry := range slot.queueFailures {
			entry.imagesRevoked = true
		}
		slot.queueFailures = nil
		for _, entry := range slot.queue {
			entry.imagesRevoked = true
		}
	}
}

// PurgeRoleDrafts discards all composer image draft slots, failed-queue image
// references, and unpinned automation/peer staging drafts owned by a permanently
// deleted non-default role (never called on archive so drafts survive restore).
func (s *Service) PurgeRoleDrafts(roleID string) {
	s.mediaDrafts.purgeRoleDrafts(roleID)
}

func (m *mediaDraftManager) purgeRoleDrafts(roleID string) {
	if roleID == "" || roleID == DefaultRole {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	owner := "local-role:" + roleID
	var removed []string
	for key, draft := range m.drafts {
		if key != owner && !strings.HasPrefix(key, owner+"\x00") {
			continue
		}
		removed = append(removed, imageIDs(draft.images)...)
		delete(m.drafts, key)
	}
	if m.revokeRoleQueueMedia != nil {
		m.revokeRoleQueueMedia(roleID)
	}
	m.syncOwnerImagesLocked(owner, removed...)
	if m.store != nil {
		m.store.PurgeRoleDrafts(roleID, m.liveImageIDsLocked())
	}
}

func (s *Service) cancelPeerTurnLocked(record *turnRecord) {
	binding, run := record.Binding, record.RuntimeRequest
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
		defer cancel()
		_ = s.runtime.Cancel(ctx, binding, run)
	}()
}
