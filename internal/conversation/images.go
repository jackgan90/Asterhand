package conversation

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/jackgan90/Asterhand/internal/chatmedia"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

type imageDraft struct {
	images  []Image
	quality string
}

// mediaDraftManager owns the node's attachment store, per-owner composer drafts,
// conditional desktop image appends, and image generation concurrency guard.
// Draft mutations share Service.mu so draft and queue image references stay
// atomic; desktop appends serialize under desktop.mu before acquiring mu.
type mediaDraftManager struct {
	mu                   *sync.Mutex
	ctx                  context.Context
	catalog              *catalog
	runtime              func() Runtime
	isStopping           func() bool
	roleState            func(string) RoleState
	resolveTarget        func(action string, target Target) (Target, RoleState, error)
	describeRole         func(roleID string) (Descriptor, error)
	collectSlotImages    func(live map[string]bool)
	revokeRoleQueueMedia func(roleID string)
	generator            ImageGenerator
	generating           sync.Mutex
	store                *chatmedia.Store
	drafts               map[string]imageDraft
	desktop              desktopImageAppends
}

func newMediaDraftManager(s *Service) *mediaDraftManager {
	return &mediaDraftManager{
		mu:                   &s.mu,
		ctx:                  s.ctx,
		catalog:              &s.catalog,
		runtime:              func() Runtime { return s.runtime },
		isStopping:           func() bool { return s.stopping },
		roleState:            s.roleState,
		resolveTarget:        s.resolveTarget,
		describeRole:         s.describeRole,
		collectSlotImages:    s.collectSlotImageRefsLocked,
		revokeRoleQueueMedia: s.revokeRoleQueueMediaLocked,
	}
}

func roleWritableError(st RoleState) error {
	if st.Deleted || st.Deleting {
		return FailKey("role_deleted", "err.conv.wrong_node_target")
	}
	if !st.Exists {
		return FailKey("wrong_target", "err.conv.wrong_node_target")
	}
	if st.Archived {
		return FailKey("role_archived", "err.conv.role_archived")
	}
	return nil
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
	return s.mediaDrafts.draftForSlot(owner, slot)
}

func (s *Service) ImageDraft(owner string) ([]Image, string) {
	return s.mediaDrafts.imageDraft(owner)
}

func (s *Service) EnableImages(root string) {
	s.mediaDrafts.enableImages(root)
}

// OpenAttachment is a runtime callback. Role and conversation come from the
// admitted turn, never from the file name, message body or model parameters.
func (s *Service) OpenAttachment(ctx context.Context, roleID, conv, id string) (string, string, int64, io.ReadCloser, error) {
	return s.mediaDrafts.openAttachment(ctx, roleID, conv, id)
}

// DeleteMediaGCItem executes one durable physical media GC task serialized
// against same-hash writes in chatmedia.Store.
func (s *Service) DeleteMediaGCItem(kind, pathKey, objectHash string, canDeleteObject func(string) (bool, error)) error {
	return s.mediaDrafts.deleteGCItem(kind, pathKey, objectHash, canDeleteObject)
}

// ClearSentImages clears sent attachments without clobbering a replacement draft.
func (s *Service) ClearSentImages(owner string, ids []string) {
	s.mediaDrafts.clearSentImages(owner, ids)
}

func (m *mediaDraftManager) draftForSlot(owner, slot string) ([]Image, string) {
	return m.imageDraft(draftKey(owner, slot))
}

func (m *mediaDraftManager) imageDraftLocked(owner string) ([]Image, string) {
	draft := m.drafts[owner]
	return slices.Clone(draft.images), draft.quality
}

// imageDraft returns a copy for one local editor. The owner is derived by the
// router and is never a field supplied by a remote request.
func (m *mediaDraftManager) imageDraft(owner string) ([]Image, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.imageDraftLocked(owner)
}

func (m *mediaDraftManager) enableImages(root string) {
	m.store = chatmedia.Open(root)
	if db, ok := m.catalog.store.(*store.Store); ok {
		m.store.SetPersistRefHook(func(conv, imageID, hash string) error {
			roleID := DefaultRole
			if item, err := m.catalog.conversation(conv); err == nil {
				roleID = item.roleID()
			}
			return db.RecordMediaRef(roleID, conv, imageID, hash)
		})
	}
}

func (m *mediaDraftManager) openAttachment(ctx context.Context, roleID, conv, id string) (string, string, int64, io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return "", "", 0, nil, err
	}
	if m.store == nil || !ValidID(conv) || roleID == "" {
		return "", "", 0, nil, FailKey("invalid_file", "err.chatfile.invalid")
	}
	target := Target{Node: m.catalog.nodeID, Role: roleID}
	item, err := m.catalog.conversationForTarget(conv, target)
	if err != nil || item.Binding.Key != conv {
		return "", "", 0, nil, FailKey("invalid_file", "err.chatfile.invalid")
	}
	if role := m.roleState(roleID); !role.Exists || role.Archived || role.Deleting || role.Deleted {
		return "", "", 0, nil, FailKey("invalid_file", "err.chatfile.invalid")
	}
	im, src, err := m.store.OpenArchivedFile(conv, id)
	return im.Name, im.SHA256, int64(im.Size), src, err
}

func (m *mediaDraftManager) deleteGCItem(kind, pathKey, objectHash string, canDeleteObject func(string) (bool, error)) error {
	if m.store == nil {
		return nil
	}
	return m.store.DeleteGCItem(kind, pathKey, objectHash, canDeleteObject)
}

// CheckImageInput is shared by local admission and both ends of a peer upload.
func CheckImageInput(c Capabilities) error {
	if !c.ImageInput {
		return FailKey("model_no_vision", "err.chatimage.vision")
	}
	return nil
}

func (m *mediaDraftManager) checkImages(r Request, d Descriptor) error {
	if len(r.ImageIDs) == 0 {
		return nil
	}
	if m.store == nil {
		return FailKey("unsupported", "err.chatimage.invalid")
	}
	files, err := m.store.Resolve(r.ImageOwner, r.ImageIDs)
	for _, file := range files {
		if file.Image.Kind != "file" {
			return CheckImageInput(d.Capabilities)
		}
	}
	return err
}

func (m *mediaDraftManager) transfer(ctx context.Context, r Request) (Response, error) {
	target := r.Target
	if target.Node == "" {
		target = m.catalog.target
	}
	result := Response{Target: target}
	if m.store == nil {
		return result, FailKey("unsupported", "err.chatimage.invalid")
	}
	switch r.Action {
	case "image_upload", "file_upload":
		return m.transferUpload(ctx, r, target, result)
	case "image_read", "file_read":
		return m.transferRead(ctx, r, target, result)
	default:
		return m.transferDraft(r, result)
	}
}

func (m *mediaDraftManager) transferUpload(ctx context.Context, r Request, target Target, result Response) (Response, error) {
	roleID := target.Role
	if roleID == "" {
		roleID = DefaultRole
	}
	var v ImageResult
	var err error
	if r.Action == "file_upload" {
		v, err = m.store.UploadFile(ctx, r.ImageOwner, roleID, *r.Transfer)
	} else {
		v, err = m.store.UploadForRole(ctx, r.ImageOwner, roleID, *r.Transfer)
	}
	if err == nil && v.ID != "" {
		if stateErr := roleWritableError(m.roleState(roleID)); stateErr != nil {
			m.discardPeerUploads(r.ImageOwner, []string{v.ID})
			return result, stateErr
		}
	}
	result.Media = &v
	return result, err
}

func (m *mediaDraftManager) transferRead(ctx context.Context, r Request, target Target, result Response) (Response, error) {
	var fetch chatmedia.Import
	if r.Conversation != "" {
		if !ValidID(r.Conversation) {
			return result, FailKey("invalid_request", "err.chatimage.invalid")
		}
		item, e := m.catalog.conversationForTarget(r.Conversation, target)
		if e != nil {
			return result, e
		}
		if reader, ok := asImageReader(m.runtime()); ok && r.Action == "image_read" {
			fetch = func(ctx context.Context, id string) ([]byte, error) { return reader.ReadImage(ctx, item.Binding, id) }
		}
	}
	var v ImageResult
	var err error
	if r.Source != "" && r.Conversation != "" {
		v, err = m.store.ReadPeerRange(ctx, r.ImageOwner, r.Conversation, *r.Transfer, fetch)
	} else {
		v, err = m.store.Read(ctx, r.ImageOwner, r.Conversation, *r.Transfer, fetch)
	}
	result.Media = &v
	return result, err
}

func (m *mediaDraftManager) transferDraft(r Request, result Response) (Response, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.Action == "image_discard" {
		m.syncOwnerImagesLocked(r.ImageOwner, r.ImageIDs...)
		return result, nil
	}
	files, err := m.store.Resolve(r.ImageOwner, r.ImageIDs)
	if err != nil {
		return result, err
	}
	key := draftKey(r.ImageOwner, r.DraftSlot)
	removed := imageIDs(m.drafts[key].images)
	if len(files) == 0 {
		delete(m.drafts, key)
	} else {
		if m.drafts == nil {
			m.drafts = make(map[string]imageDraft)
		}
		m.removeDraftImagesLocked(r.ImageOwner, r.ImageIDs)
		m.drafts[key] = imageDraft{imagesOf(files), r.Quality}
	}
	m.syncOwnerImagesLocked(r.ImageOwner, removed...)
	return result, nil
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

func (m *mediaDraftManager) liveImageIDsLocked() map[string]bool {
	live := make(map[string]bool)
	for _, draft := range m.drafts {
		for _, v := range draft.images {
			live[v.ID] = true
		}
	}
	if m.collectSlotImages != nil {
		m.collectSlotImages(live)
	}
	return live
}

// Called under the admission lock so removing a tile never races queue ownership.
func (m *mediaDraftManager) syncImageRefsLocked(discard ...string) {
	m.syncOwnerImagesLocked("", discard...)
}

func (m *mediaDraftManager) syncOwnerImagesLocked(owner string, discard ...string) {
	if m.store == nil {
		return
	}
	m.store.UpdateOwnerReferences(owner, m.liveImageIDsLocked(), discard)
}

func (m *mediaDraftManager) clearImageDraft(r Request) {
	if len(r.ImageIDs) == 0 {
		return
	}
	m.clearSentImages(r.ImageOwner, r.ImageIDs)
}

func (m *mediaDraftManager) clearSentImages(owner string, ids []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.removeDraftImagesLocked(owner, ids)
	// Automation uploads have no editor draft. Release unreferenced originals
	// there too, while retaining pinned history, queued sends and newer edits.
	m.syncOwnerImagesLocked(owner, ids...)
}

func (m *mediaDraftManager) removeDraftImagesLocked(owner string, ids []string) {
	for key, draft := range m.drafts {
		if key != owner && !strings.HasPrefix(key, owner+"\x00") {
			continue
		}
		draft.images = slices.DeleteFunc(draft.images, func(im Image) bool { return slices.Contains(ids, im.ID) })
		if len(draft.images) == 0 {
			delete(m.drafts, key)
		} else {
			m.drafts[key] = draft
		}
	}
}

func (m *mediaDraftManager) queueImages(r Request) []Image {
	if m.store == nil || len(r.ImageIDs) == 0 {
		return nil
	}
	files, _ := m.store.Resolve(r.ImageOwner, r.ImageIDs)
	return imagesOf(files)
}

func (m *mediaDraftManager) submitToRuntime(ctx context.Context, record *turnRecord, r Request) (Receipt, error) {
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
		files, err := m.store.Resolve(r.ImageOwner, r.ImageIDs)
		if err == nil {
			err = m.store.Pin(r.Conversation, sub.ID, files)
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
			sub.Images = append(sub.Images, InputImage{Image: file.Image, Decode: func(ctx context.Context, fn PixelConsumer) error { return m.store.Decode(ctx, file, fn) }})
		}
	}
	return m.runtime().Submit(ctx, record.Binding, sub)
}

func (m *mediaDraftManager) imageTitle(r Request) string {
	if strings.TrimSpace(r.Text) != "" || len(r.ImageIDs) == 0 {
		return r.Text
	}
	if files, err := m.store.Resolve(r.ImageOwner, r.ImageIDs); err == nil {
		return files[0].Image.Name
	}
	return ""
}

func (m *mediaDraftManager) decorateImages(conv string, p *Page) {
	if m.store == nil {
		return
	}
	for i := range p.Messages {
		msg := &p.Messages[i]
		if msg.Role != "user" || msg.Turn == "" {
			continue
		}
		if !slices.ContainsFunc(msg.Blocks, func(b Block) bool { return b.Type == "image" || b.Type == "file" }) {
			continue
		}
		images := m.store.History(conv, msg.Turn)
		if slices.ContainsFunc(images, func(im Image) bool { return im.Kind == "file" }) {
			// Native runtimes only have image placeholders. The pinned manifest
			// is authoritative for attachment order and all download IDs.
			blocks := make([]Block, 0, len(images)+len(msg.Blocks))
			for j := range images {
				kind := "image"
				if images[j].Kind == "file" {
					kind = "file"
				}
				blocks = append(blocks, Block{Type: kind, Image: &images[j]})
			}
			for _, b := range msg.Blocks {
				if b.Type != "image" && b.Type != "file" {
					blocks = append(blocks, b)
				}
			}
			msg.Blocks = blocks
			continue
		}
		j := 0
		for k := range msg.Blocks {
			b := &msg.Blocks[k]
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
