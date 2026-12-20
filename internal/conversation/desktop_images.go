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

func (s *Service) forgetDesktopImageLocked(key desktopImageKey, entry *desktopImageAppend) {
	if s.desktopImages.requests[key] != entry {
		return
	}
	entry.expiry.Stop()
	delete(s.desktopImages.requests, key)
	if !entry.committed && entry.upload != "" {
		s.DiscardPeerUploads(entry.owner, []string{entry.upload})
	}
}

func (s *Service) closeDesktopImages() {
	s.desktopImages.mu.Lock()
	defer s.desktopImages.mu.Unlock()
	s.desktopImages.closed = true
	for key, entry := range s.desktopImages.requests {
		s.forgetDesktopImageLocked(key, entry)
	}
}

func (s *Service) beginDesktopImageLocked(key desktopImageKey, r Request, owner string) (*desktopImageAppend, error) {
	requests := &s.desktopImages.requests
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
		s.desktopImages.mu.Lock()
		defer s.desktopImages.mu.Unlock()
		s.forgetDesktopImageLocked(key, entry)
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
	out := Response{Target: r.Target}
	if err := r.Validate(); err != nil {
		return out, err
	}
	if r.ImageAppend == nil || r.DesktopSession == "" || r.DesktopActive == nil || r.Source != "" || r.ImageOwner != "" || s.media == nil {
		return out, FailKey("forbidden", "err.peer.chat_denied")
	}
	s.desktopImages.mu.Lock()
	defer s.desktopImages.mu.Unlock()
	key := desktopImageKey{r.DesktopSession, r.ImageAppend.ID}
	entry := s.desktopImages.requests[key]
	if s.desktopImages.closed || !r.DesktopActive() || ctx.Err() != nil {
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
				s.forgetDesktopImageLocked(key, entry)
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
	if r.Target.Node == s.Target().Node {
		if _, _, err := s.resolveTarget(r.Action, r.Target); err != nil {
			return out, err
		}
	}
	if entry == nil {
		entry, err = s.beginDesktopImageLocked(key, r, owner)
		if err != nil {
			return out, err
		}
	} else if entry.owner != owner {
		return out, draftChanged()
	}
	if r.Transfer != nil {
		role := r.Target.Role
		if r.Target.Node != s.Target().Node {
			role = DefaultRole
		}
		result, err := s.media.UploadForRole(ctx, owner, role, *r.Transfer)
		if result.ID != "" {
			entry.upload = result.ID
		}
		if err == nil && result.Done && (result.Image == nil || result.Image.Format != "png") {
			err = FailKey("invalid_image", "err.chatimage.invalid")
		}
		if err != nil || !r.DesktopActive() {
			s.forgetDesktopImageLocked(key, entry)
			if err == nil {
				err = draftChanged()
			}
			return out, err
		}
		entry.expiry.Reset(5 * time.Minute)
		out.Media = &result
		return out, nil
	}
	return s.commitDesktopImage(ctx, r, entry)
}

func (s *Service) commitDesktopImage(ctx context.Context, r Request, entry *desktopImageAppend) (Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := Response{Target: r.Target}
	guard := entry.guard
	if s.stopping || ctx.Err() != nil || !r.DesktopActive() {
		return out, draftChanged()
	}
	if r.Target.Node == s.Target().Node && ValidID(guard.Slot) {
		if _, err := s.catalog.conversationForTarget(guard.Slot, r.Target); err != nil {
			return out, err
		}
		if err := s.catalog.checkJoin(Request{Conversation: guard.Slot, JoinShared: guard.Joined}); err != nil {
			return out, err
		}
	}
	key := draftKey(entry.owner, guard.Slot)
	draft := s.imageDrafts[key]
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
		files, err := s.media.Resolve(entry.owner, append(slices.Clone(expected), entry.upload))
		if err != nil {
			return out, err
		}
		if s.imageDrafts == nil {
			s.imageDrafts = make(map[string]imageDraft)
		}
		s.imageDrafts[key] = imageDraft{imagesOf(files), quality}
		entry.committed = true
		entry.expiry.Reset(5 * time.Minute)
		s.syncOwnerImagesLocked(entry.owner)
	}
	out.DraftImages, out.DraftQuality = s.imageDraftLocked(key)
	return out, nil
}
