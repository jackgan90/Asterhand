package conversation

import (
	"context"
	"io"
)

// ReceivePeerFile only stages a range. The caller authenticates the pairing
// for each request. A nil reader probes the last confirmed offset.
func (s *Service) ReceivePeerFile(ctx context.Context, owner string, target Target, conv, sourceID, name, digest string,
	size, offset int, src io.Reader) (ImageResult, error) {
	return s.mediaDrafts.receivePeerFile(ctx, owner, target, conv, sourceID, name, digest, size, offset, src)
}

func (m *mediaDraftManager) receivePeerFile(ctx context.Context, owner string, target Target, conv, sourceID, name, digest string,
	size, offset int, src io.Reader) (ImageResult, error) {
	m.mu.Lock()
	stopping := m.isStopping()
	m.mu.Unlock()
	if stopping {
		return ImageResult{}, FailKey("stopping", "err.conv.stopping_draft_kept")
	}
	if m.store == nil || owner == "" || !ValidID(conv) {
		return ImageResult{}, FailKey("invalid_file", "err.chatfile.invalid")
	}
	if _, _, err := m.resolveTarget("file_sync", target); err != nil {
		return ImageResult{}, err
	}
	if _, err := m.catalog.conversationForTarget(conv, target); err != nil {
		return ImageResult{}, err
	}
	result, err := m.store.ReceivePeerFile(ctx, owner, target.Role, sourceID, name, digest, size, offset, src)
	if _, _, stateErr := m.resolveTarget("file_sync", target); stateErr != nil {
		if result.ID != "" {
			m.discardPeerUploads(owner, []string{result.ID})
		}
		return ImageResult{}, stateErr
	}
	return result, err
}
