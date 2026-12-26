package conversation

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
)

type desktopImageKey struct{ session, request string }

type desktopImageAppend struct {
	target        Target
	guard         wire.ImageAppend
	owner, upload string
	committed     bool
	expiry        *time.Timer
}

// Serialise only desktop copies, never hold the queue lock across image
// decoding or a remote permission check. Records contain no image data.
type desktopImageAppends struct {
	mu       sync.Mutex
	requests map[desktopImageKey]*desktopImageAppend
	closed   bool
}

func (m *mediaDraftManager) forgetDesktopImageLocked(key desktopImageKey, entry *desktopImageAppend) {
	if m.desktop.requests[key] != entry {
		return
	}
	entry.expiry.Stop()
	delete(m.desktop.requests, key)
	if !entry.committed && entry.upload != "" {
		m.discardPeerUploads(entry.owner, []string{entry.upload})
	}
}

func (m *mediaDraftManager) closeDesktop() {
	m.desktop.mu.Lock()
	defer m.desktop.mu.Unlock()
	m.desktop.closed = true
	for key, entry := range m.desktop.requests {
		m.forgetDesktopImageLocked(key, entry)
	}
}

func (m *mediaDraftManager) beginDesktopImageLocked(key desktopImageKey, r Request, owner string) (*desktopImageAppend, error) {
	requests := &m.desktop.requests
	if len(*requests) >= 64 {
		return nil, FailKey("busy", "quickinput.node.busy")
	}
	if *requests == nil {
		*requests = make(map[desktopImageKey]*desktopImageAppend)
	}
	entry := &desktopImageAppend{target: r.Target, guard: *r.ImageAppend, owner: owner}
	entry.guard.Previous = slices.Clone(entry.guard.Previous)
	(*requests)[key] = entry
	entry.expiry = time.AfterFunc(5*time.Minute, func() {
		m.desktop.mu.Lock()
		defer m.desktop.mu.Unlock()
		m.forgetDesktopImageLocked(key, entry)
	})
	return entry, nil
}

func (entry *desktopImageAppend) matches(r Request) bool {
	a, b := entry.guard, r.ImageAppend
	return entry.target == r.Target && a.Scope == b.Scope && a.Slot == b.Slot &&
		a.Joined == b.Joined && a.Quality == b.Quality && slices.Equal(a.Previous, b.Previous)
}

func draftChanged() error { return FailKey("conflict", "quickinput.capture.changed") }

// AppendDesktopImage handles a single staged PNG and its receipt. Cleanup
// remains addressable through the original session even after a re-pair.
func (s *Service) AppendDesktopImage(ctx context.Context, r Request, resolveOwner func() (string, error)) (Response, error) {
	return s.mediaDrafts.appendDesktopImage(ctx, r, resolveOwner)
}

func (m *mediaDraftManager) appendDesktopImage(ctx context.Context, r Request, resolveOwner func() (string, error)) (Response, error) {
	out := Response{Target: r.Target}
	if err := r.Validate(); err != nil {
		return out, err
	}
	if r.ImageAppend == nil || r.DesktopSession == "" || r.DesktopActive == nil || r.Source != "" || r.ImageOwner != "" || m.store == nil {
		return out, FailKey("forbidden", "err.peer.chat_denied")
	}
	m.desktop.mu.Lock()
	defer m.desktop.mu.Unlock()
	key := desktopImageKey{r.DesktopSession, r.ImageAppend.ID}
	entry := m.desktop.requests[key]
	if m.desktop.closed || !r.DesktopActive() || ctx.Err() != nil {
		return out, draftChanged()
	}
	if entry == nil {
		if r.Transfer == nil || r.Transfer.ID != "" {
			return out, draftChanged()
		}
	} else {
		if !entry.matches(r) || r.Transfer != nil && r.Transfer.ID != entry.upload ||
			r.Transfer == nil && r.ImageIDs[0] != entry.upload {
			return out, draftChanged()
		}
		if r.Action == "image_discard" {
			if !entry.committed {
				m.forgetDesktopImageLocked(key, entry)
			}
			return out, nil
		}
		if entry.committed && r.Transfer != nil || !entry.committed && r.ImageAppend.Receipt {
			return out, draftChanged()
		}
	}
	owner, err := resolveOwner()
	if err != nil {
		return out, err
	}
	if r.Target.Node == m.catalog.target.Node {
		if _, _, err := m.resolveTarget(r.Action, r.Target); err != nil {
			return out, err
		}
	}
	if entry == nil {
		entry, err = m.beginDesktopImageLocked(key, r, owner)
		if err != nil {
			return out, err
		}
	} else if entry.owner != owner {
		return out, draftChanged()
	}
	if r.Transfer != nil {
		role := r.Target.Role
		if r.Target.Node != m.catalog.target.Node {
			role = DefaultRole
		}
		result, err := m.store.UploadForRole(ctx, owner, role, *r.Transfer)
		if result.ID != "" {
			entry.upload = result.ID
		}
		if err == nil && result.Done && (result.Image == nil || result.Image.Format != "png") {
			err = FailKey("invalid_image", "err.chatimage.invalid")
		}
		if err != nil || !r.DesktopActive() {
			m.forgetDesktopImageLocked(key, entry)
			if err == nil {
				err = draftChanged()
			}
			return out, err
		}
		entry.expiry.Reset(5 * time.Minute)
		out.Media = &result
		return out, nil
	}
	return m.commitDesktopImage(ctx, r, entry)
}

func (m *mediaDraftManager) commitDesktopImage(ctx context.Context, r Request, entry *desktopImageAppend) (Response, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := Response{Target: r.Target}
	guard := entry.guard
	if m.isStopping() || ctx.Err() != nil || !r.DesktopActive() {
		return out, draftChanged()
	}
	if r.Target.Node == m.catalog.target.Node && ValidID(guard.Slot) {
		if _, err := m.catalog.conversationForTarget(guard.Slot, r.Target); err != nil {
			return out, err
		}
		if err := m.catalog.checkJoin(Request{Conversation: guard.Slot, JoinShared: guard.Joined}); err != nil {
			return out, err
		}
	}
	key := draftKey(entry.owner, guard.Slot)
	draft := m.drafts[key]
	expected := guard.Previous
	if entry.committed {
		expected = append(slices.Clone(expected), entry.upload)
	}
	quality := draft.quality
	if quality == "" {
		quality = "auto"
	}
	if !slices.Equal(imageIDs(draft.images), expected) || guard.Quality != quality {
		return out, draftChanged()
	}
	if !entry.committed {
		files, err := m.store.Resolve(entry.owner, append(slices.Clone(expected), entry.upload))
		if err != nil {
			return out, err
		}
		if m.drafts == nil {
			m.drafts = make(map[string]imageDraft)
		}
		m.drafts[key] = imageDraft{imagesOf(files), quality}
		entry.committed = true
		entry.expiry.Reset(5 * time.Minute)
		m.syncOwnerImagesLocked(entry.owner)
	}
	out.DraftImages, out.DraftQuality = m.imageDraftLocked(key)
	return out, nil
}
