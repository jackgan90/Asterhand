package conversation

import (
	"context"
	"io"

	"github.com/jackgan90/Asterhand/internal/chatmedia"
)

// OutboundImages resolves only the caller's staged originals. File locations
// stay in this process and are never part of a conversation response.
func (s *Service) OutboundImages(owner string, ids []string) ([]chatmedia.File, error) {
	return s.mediaDrafts.outboundImages(owner, ids)
}

func (s *Service) DiscardPeerUploads(owner string, ids []string) {
	s.mediaDrafts.discardPeerUploads(owner, ids)
}

func (s *Service) DiscardIncomingImages(ownerPrefix string) {
	s.mediaDrafts.discardIncomingImages(ownerPrefix)
}

// StagedPeerImage returns metadata only for a complete, matching upload.
func (s *Service) StagedPeerImage(owner, sourceID, name, digest string, size int) Image {
	return s.mediaDrafts.stagedPeerImage(owner, sourceID, name, digest, size)
}

// ReceivePeerImage only stages the original. Enqueue separately checks the
// complete ordered batch and the current model before assuming custody.
func (s *Service) ReceivePeerImage(ctx context.Context, owner, conv, sourceID, name, digest string, size int, src io.Reader) (Image, error) {
	return s.mediaDrafts.receivePeerImage(ctx, owner, conv, sourceID, name, digest, size, src)
}

func (m *mediaDraftManager) outboundImages(owner string, ids []string) ([]chatmedia.File, error) {
	if m.store == nil || owner == "" || len(ids) == 0 {
		return nil, FailKey("invalid_image", "err.chatimage.invalid")
	}
	return m.store.Resolve(owner, ids)
}

func (m *mediaDraftManager) discardPeerUploads(owner string, ids []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.syncOwnerImagesLocked(owner, ids...)
}

func (m *mediaDraftManager) discardIncomingImages(ownerPrefix string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.store != nil {
		m.syncImageRefsLocked()
		m.store.DiscardIncoming(ownerPrefix)
	}
}

func (m *mediaDraftManager) stagedPeerImage(owner, sourceID, name, digest string, size int) Image {
	if m.store == nil || owner == "" || !ValidID(sourceID) {
		return Image{}
	}
	return m.store.StagedPeerImage(owner, sourceID, name, digest, size)
}

func (m *mediaDraftManager) receivePeerImage(ctx context.Context, owner, conv, sourceID, name, digest string, size int, src io.Reader) (Image, error) {
	m.mu.Lock()
	stopping := m.isStopping()
	m.mu.Unlock()
	if stopping {
		return Image{}, FailKey("stopping", "err.conv.stopping_draft_kept")
	}
	if m.store == nil || owner == "" || !ValidID(conv) {
		return Image{}, FailKey("invalid_image", "err.chatimage.invalid")
	}
	item, err := m.catalog.conversation(conv)
	if err != nil {
		return Image{}, err
	}
	roleID := item.roleID()
	if stateErr := roleWritableError(m.roleState(roleID)); stateErr != nil {
		return Image{}, stateErr
	}
	descriptor, err := m.describeRole(roleID)
	if err != nil {
		return Image{}, err
	}
	if err := CheckImageInput(descriptor.Capabilities); err != nil {
		return Image{}, err
	}
	im, err := m.store.ReceivePeerImageForRole(ctx, owner, roleID, sourceID, name, digest, size, src)
	if err != nil {
		return Image{}, err
	}
	if stateErr := roleWritableError(m.roleState(roleID)); stateErr != nil {
		if im.ID != "" {
			m.discardPeerUploads(owner, []string{im.ID})
		}
		return Image{}, stateErr
	}
	return im, nil
}
