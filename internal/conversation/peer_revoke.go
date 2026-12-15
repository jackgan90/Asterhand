package conversation

import (
	"context"
	"time"
)

// RevokePeer withdraws only this pairing's work. Unknown deliveries keep
// their existing reconciliation records. A fresh pairing has another source.
func (s *Service) RevokePeer(source string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if source == "" || s.stopping {
		return
	}
	for _, entry := range s.queueFailures {
		if entry.request.Source == source {
			entry.imagesRevoked = true
		}
	}
	for _, entry := range s.queue {
		if entry.request.Source != source || entry.item.State == "unknown" {
			continue
		}
		// Dispatch holds its own references through Pin. A failed operation
		// must not keep those originals alive after this peer loses access.
		entry.imagesRevoked = true
		if s.active != nil && entry.item.Operation == s.active.Turn.Operation {
			continue
		}
		entry.item.State = "failed"
		entry.item.Error = PublicError(FailKey("rejected", "err.peer.chat_denied"))
	}
	if s.active != nil && s.active.Source == source && s.active.Unsettled {
		if s.dispatching {
			// The model may not have seen the run ID yet.
			s.active.cancelAfterDispatch = true
		} else {
			s.cancelPeerTurnLocked(s.active)
		}
	}
	if len(s.queue) > 0 {
		s.wakeQueueLocked()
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
