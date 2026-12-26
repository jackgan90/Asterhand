package conversation

import (
	"context"
	"io"
	"slices"
	"strings"

	"github.com/jackgan90/Asterhand/internal/chatmedia"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

// ImageReader resolves only images belonging to the specified binding.
type ImageReader interface {
	ReadImage(context.Context, Binding, string) ([]byte, error)
}

type imageDraft struct {
	images  []Image
	quality string
}

// A slot separates compositions for the same owner. Only the desktop may
// supply a slot. File access is still checked against the original owner.
func draftKey(owner, slot string) string {
	if slot == "" {
		return owner
	}
	return owner + "\x00" + slot
}

func (s *Service) DraftForSlot(owner, slot string) ([]Image, string) {
	return s.ImageDraft(draftKey(owner, slot))
}

func (s *Service) imageDraftLocked(owner string) ([]Image, string) {
	draft := s.imageDrafts[owner]
	return slices.Clone(draft.images), draft.quality
}

// ImageDraft returns a copy for one local editor. The owner is derived by the
// router and is never a field supplied by a remote request.
func (s *Service) ImageDraft(owner string) ([]Image, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.imageDraftLocked(owner)
}

func (s *Service) EnableImages(root string) {
	s.media = chatmedia.Open(root)
	if db, ok := s.catalog.store.(*store.Store); ok {
		s.media.SetPersistRefHook(func(conv, imageID, hash string) error {
			roleID := DefaultRole
			if item, err := s.catalog.conversation(conv); err == nil {
				roleID = item.roleID()
			}
			return db.RecordMediaRef(roleID, conv, imageID, hash)
		})
	}
}

// OpenAttachment is a runtime callback. Role and conversation come from the
// admitted turn, never from the file name, message body or model parameters.
func (s *Service) OpenAttachment(ctx context.Context, roleID, conv, id string) (string, string, int64, io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return "", "", 0, nil, err
	}
	if s.media == nil || !ValidID(conv) || roleID == "" {
		return "", "", 0, nil, FailKey("invalid_file", "err.chatfile.invalid")
	}
	target := Target{Node: s.catalog.nodeID, Role: roleID}
	item, err := s.catalog.conversationForTarget(conv, target)
	if err != nil || item.Binding.Key != conv {
		return "", "", 0, nil, FailKey("invalid_file", "err.chatfile.invalid")
	}
	if role := s.roleState(roleID); !role.Exists || role.Archived || role.Deleting || role.Deleted {
		return "", "", 0, nil, FailKey("invalid_file", "err.chatfile.invalid")
	}
	im, src, err := s.media.OpenArchivedFile(conv, id)
	return im.Name, im.SHA256, int64(im.Size), src, err
}

// DeleteMediaGCItem executes one durable physical media GC task serialized
// against same-hash writes in chatmedia.Store.
func (s *Service) DeleteMediaGCItem(kind, pathKey, objectHash string, canDeleteObject func(string) (bool, error)) error {
	if s.media == nil {
		return nil
	}
	return s.media.DeleteGCItem(kind, pathKey, objectHash, canDeleteObject)
}

// CheckImageInput is shared by local admission and both ends of a peer upload.
func CheckImageInput(c Capabilities) error {
	if !c.ImageInput {
		return FailKey("model_no_vision", "err.chatimage.vision")
	}
	return nil
}

func (s *Service) checkImages(r Request, d Descriptor) error {
	if len(r.ImageIDs) == 0 {
		return nil
	}
	if s.media == nil {
		return FailKey("unsupported", "err.chatimage.invalid")
	}
	files, err := s.media.Resolve(r.ImageOwner, r.ImageIDs)
	for _, file := range files {
		if file.Image.Kind != "file" {
			return CheckImageInput(d.Capabilities)
		}
	}
	return err
}

func (s *Service) transfer(ctx context.Context, r Request) (Response, error) {
	target := r.Target
	if target.Node == "" {
		target = s.Target()
	}
	result := Response{Target: target}
	if s.media == nil {
		return result, FailKey("unsupported", "err.chatimage.invalid")
	}
	var v ImageResult
	var err error
	if r.Action == "image_upload" || r.Action == "file_upload" {
		roleID := target.Role
		if roleID == "" {
			roleID = DefaultRole
		}
		if r.Action == "file_upload" {
			v, err = s.media.UploadFile(ctx, r.ImageOwner, roleID, *r.Transfer)
		} else {
			v, err = s.media.UploadForRole(ctx, r.ImageOwner, roleID, *r.Transfer)
		}
		if err == nil && v.ID != "" {
			if st := s.roleState(roleID); st.Deleted || st.Deleting || !st.Exists || st.Archived {
				s.DiscardPeerUploads(r.ImageOwner, []string{v.ID})
				if st.Deleted || st.Deleting {
					return result, FailKey("role_deleted", "err.conv.wrong_node_target")
				}
				if !st.Exists {
					return result, FailKey("wrong_target", "err.conv.wrong_node_target")
				}
				return result, FailKey("role_archived", "err.conv.role_archived")
			}
		}
	} else if r.Action == "image_read" || r.Action == "file_read" {
		var fetch chatmedia.Import
		if r.Conversation != "" {
			if !ValidID(r.Conversation) {
				return result, FailKey("invalid_request", "err.chatimage.invalid")
			}
			item, e := s.catalog.conversationForTarget(r.Conversation, target)
			if e != nil {
				return result, e
			}
			if reader, ok := s.runtime.(ImageReader); ok && r.Action == "image_read" {
				fetch = func(ctx context.Context, id string) ([]byte, error) { return reader.ReadImage(ctx, item.Binding, id) }
			}
		}
		if r.Source != "" && r.Conversation != "" {
			v, err = s.media.ReadPeerRange(ctx, r.ImageOwner, r.Conversation, *r.Transfer, fetch)
		} else {
			v, err = s.media.Read(ctx, r.ImageOwner, r.Conversation, *r.Transfer, fetch)
		}
	} else {
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.Action == "image_discard" {
			s.syncOwnerImagesLocked(r.ImageOwner, r.ImageIDs...)
			return result, nil
		}
		files, e := s.media.Resolve(r.ImageOwner, r.ImageIDs)
		if e != nil {
			return result, e
		}
		key := draftKey(r.ImageOwner, r.DraftSlot)
		removed := imageIDs(s.imageDrafts[key].images)
		if len(files) == 0 {
			delete(s.imageDrafts, key)
		} else {
			if s.imageDrafts == nil {
				s.imageDrafts = make(map[string]imageDraft)
			}
			s.removeDraftImagesLocked(r.ImageOwner, r.ImageIDs)
			s.imageDrafts[key] = imageDraft{imagesOf(files), r.Quality}
		}
		s.syncOwnerImagesLocked(r.ImageOwner, removed...)
		return result, nil
	}
	result.Media = &v
	return result, err
}

func imagesOf(files []chatmedia.File) []Image {
	var result []Image
	for _, f := range files {
		result = append(result, f.Image)
	}
	return result
}

func imageIDs(images []Image) []string {
	ids := make([]string, len(images))
	for i, v := range images {
		ids[i] = v.ID
	}
	return ids
}

// Called under the admission lock so removing a tile never races queue ownership.
func (s *Service) syncImageRefsLocked(discard ...string) {
	s.syncOwnerImagesLocked("", discard...)
}

func (s *Service) syncOwnerImagesLocked(owner string, discard ...string) {
	if s.media == nil {
		return
	}
	live := make(map[string]bool)
	for _, draft := range s.imageDrafts {
		for _, v := range draft.images {
			live[v.ID] = true
		}
	}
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
	s.media.UpdateOwnerReferences(owner, live, discard)
}

func (s *Service) clearImageDraft(r Request) {
	if len(r.ImageIDs) == 0 {
		return
	}
	s.ClearSentImages(r.ImageOwner, r.ImageIDs)
}

// An acknowledgement for an earlier send must not clear a replacement draft.
func (s *Service) ClearSentImages(owner string, ids []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeDraftImagesLocked(owner, ids)
	// Automation uploads have no editor draft. Release unreferenced originals
	// there too, while retaining pinned history, queued sends and newer edits.
	s.syncOwnerImagesLocked(owner, ids...)
}

func (s *Service) removeDraftImagesLocked(owner string, ids []string) {
	for key, draft := range s.imageDrafts {
		if key != owner && !strings.HasPrefix(key, owner+"\x00") {
			continue
		}
		draft.images = slices.DeleteFunc(draft.images, func(im Image) bool { return slices.Contains(ids, im.ID) })
		if len(draft.images) == 0 {
			delete(s.imageDrafts, key)
		} else {
			s.imageDrafts[key] = draft
		}
	}
}

func (s *Service) submitToRuntime(ctx context.Context, record *turnRecord, r Request) (Receipt, error) {
	originKind := "human"
	if r.DelegationDepth != 0 {
		originKind = "agent"
	} else if r.Automation {
		originKind = "automation"
	}
	sub := Submission{Source: r.EffectiveAuthSource(), Grant: r.EffectiveAuthGrant(), DelegationDepth: r.DelegationDepth,
		OriginKind: originKind, SourceRole: r.SourceRole,
		ID: record.RuntimeRequest, Text: r.Text, StartedAt: record.Turn.StartedAt, Quality: r.Quality}
	if len(r.ImageIDs) > 0 {
		files, err := s.media.Resolve(r.ImageOwner, r.ImageIDs)
		if err == nil {
			err = s.media.Pin(r.Conversation, sub.ID, files)
		}
		if err != nil {
			// Nothing has reached the runtime. Keep the specific validation
			// error (e.g. a changed file digest) while rejecting this attempt.
			failure := PublicError(err)
			failure.Code = "rejected"
			return Receipt{}, failure
		}
		for _, file := range files {
			if im := file.Image; im.Kind == "file" {
				sub.Files = append(sub.Files, InputFile{ID: im.ID, Name: im.Name, Size: im.Size})
				continue
			}
			file := file
			sub.Images = append(sub.Images, InputImage{Image: file.Image, Decode: func(ctx context.Context, fn PixelConsumer) error { return s.media.Decode(ctx, file, fn) }})
		}
	}
	return s.runtime.Submit(ctx, record.Binding, sub)
}

func (s *Service) imageTitle(r Request) string {
	if strings.TrimSpace(r.Text) != "" || len(r.ImageIDs) == 0 {
		return r.Text
	}
	if files, err := s.media.Resolve(r.ImageOwner, r.ImageIDs); err == nil {
		return files[0].Image.Name
	}
	return ""
}

func (s *Service) decorateImages(conv string, p *Page) {
	if s.media == nil {
		return
	}
	for i := range p.Messages {
		m := &p.Messages[i]
		if m.Role != "user" || m.Turn == "" {
			continue
		}
		if !slices.ContainsFunc(m.Blocks, func(b Block) bool { return b.Type == "image" || b.Type == "file" }) {
			continue
		}
		images := s.media.History(conv, m.Turn)
		if slices.ContainsFunc(images, func(im Image) bool { return im.Kind == "file" }) {
			// Native runtimes only have image placeholders. The pinned manifest
			// is authoritative for attachment order and all download IDs.
			blocks := make([]Block, 0, len(images)+len(m.Blocks))
			for j := range images {
				kind := "image"
				if images[j].Kind == "file" {
					kind = "file"
				}
				blocks = append(blocks, Block{Type: kind, Image: &images[j]})
			}
			for _, b := range m.Blocks {
				if b.Type != "image" && b.Type != "file" {
					blocks = append(blocks, b)
				}
			}
			m.Blocks = blocks
			continue
		}
		j := 0
		for k := range m.Blocks {
			b := &m.Blocks[k]
			if b.Type == "image" && j < len(images) {
				b.Image = &images[j]
				j++
			}
		}
	}
}

func attachmentDigest(r Request) string {
	return model.Hash([]any{r.Target, r.Conversation, r.Text, r.DraftRevision, r.ImageIDs, r.Quality, r.ImageOwner})
}
