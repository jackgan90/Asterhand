package conversation

import (
	"context"
	"io"
)

// ReceivePeerFile only stages a range. The caller authenticates the pairing
// for each request. A nil reader probes the last confirmed offset.
func (s *Service) ReceivePeerFile(ctx context.Context, owner string, target Target, conv, sourceID, name, digest string,
	size, offset int, src io.Reader) (ImageResult, error) {
	s.mu.Lock()
	stopping := s.stopping
	s.mu.Unlock()
	if stopping {
		return ImageResult{}, FailKey("stopping", "err.conv.stopping_draft_kept")
	}
	if s.media == nil || owner == "" || !ValidID(conv) {
		return ImageResult{}, FailKey("invalid_file", "err.chatfile.invalid")
	}
	if _, _, err := s.resolveTarget("file_sync", target); err != nil {
		return ImageResult{}, err
	}
	if _, err := s.catalog.conversationForTarget(conv, target); err != nil {
		return ImageResult{}, err
	}
	result, err := s.media.ReceivePeerFile(ctx, owner, target.Role, sourceID, name, digest, size, offset, src)
	if _, _, stateErr := s.resolveTarget("file_sync", target); stateErr != nil {
		if result.ID != "" {
			s.DiscardPeerUploads(owner, []string{result.ID})
		}
		return ImageResult{}, stateErr
	}
	return result, err
}
