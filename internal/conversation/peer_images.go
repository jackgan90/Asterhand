package conversation

import (
	"context"
	"io"

	"github.com/jackgan90/Asterhand/internal/chatmedia"
)

// OutboundImages resolves only the caller's staged originals. File locations
// stay in this process and are never part of a conversation response.
func (s *Service) OutboundImages(owner string, ids []string) ([]chatmedia.File, error) {
	if s.media == nil || owner == "" || len(ids) == 0 {
		return nil, FailKey("invalid_image", "err.chatimage.invalid")
	}
	return s.media.Resolve(owner, ids)
}

func (s *Service) DiscardPeerUploads(owner string, ids []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncOwnerImagesLocked(owner, ids...)
}

func (s *Service) DiscardIncomingImages(ownerPrefix string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.media != nil {
		s.syncImageRefsLocked()
		s.media.DiscardIncoming(ownerPrefix)
	}
}

// StagedPeerImage returns metadata only for a complete, matching upload.
func (s *Service) StagedPeerImage(owner, sourceID, name, digest string, size int) Image {
	if s.media == nil || owner == "" || !ValidID(sourceID) {
		return Image{}
	}
	return s.media.StagedPeerImage(owner, sourceID, name, digest, size)
}

// ReceivePeerImage only stages the original. Enqueue separately checks the
// complete ordered batch and the current model before assuming custody.
func (s *Service) ReceivePeerImage(ctx context.Context, owner, conv, sourceID, name, digest string, size int, src io.Reader) (Image, error) {
	s.mu.Lock()
	stopping := s.stopping
	s.mu.Unlock()
	if stopping {
		return Image{}, FailKey("stopping", "err.conv.stopping_draft_kept")
	}
	if s.media == nil || owner == "" || !ValidID(conv) {
		return Image{}, FailKey("invalid_image", "err.chatimage.invalid")
	}
	if _, err := s.catalog.conversation(conv); err != nil {
		return Image{}, err
	}
	descriptor, err := s.runtime.Describe()
	if err != nil {
		return Image{}, err
	}
	if err := CheckImageInput(descriptor.Capabilities); err != nil {
		return Image{}, err
	}
	return s.media.ReceivePeerImage(ctx, owner, sourceID, name, digest, size, src)
}
