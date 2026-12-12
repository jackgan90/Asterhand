package conversation

import (
	"context"
	"slices"
	"strings"

	"github.com/jackgan90/Asterhand/internal/chatmedia"
	"github.com/jackgan90/Asterhand/internal/model"
)

// ImageReader resolves only images belonging to the specified binding.
type ImageReader interface {
	ReadImage(context.Context, Binding, string) ([]byte, error)
}

func (s *Service) EnableImages(root string) { s.media = chatmedia.Open(root) }

func (s *Service) checkImages(r Request, d Descriptor) error {
	if len(r.ImageIDs) == 0 {
		return nil
	}
	if !d.Capabilities.ImageInput {
		return FailKey("model_no_vision", "err.chatimage.vision")
	}
	if s.media == nil {
		return FailKey("unsupported", "err.chatimage.invalid")
	}
	_, err := s.media.Resolve(r.ImageOwner, r.ImageIDs)
	return err
}

func (s *Service) transfer(ctx context.Context, r Request) (Response, error) {
	result := Response{Target: s.Target()}
	if s.media == nil {
		return result, FailKey("unsupported", "err.chatimage.invalid")
	}
	var v ImageResult
	var err error
	if r.Action == "image_upload" {
		v, err = s.media.Upload(ctx, r.ImageOwner, *r.Transfer)
	} else if r.Action == "image_read" {
		var fetch chatmedia.Import
		if r.Conversation != "" {
			if !ValidID(r.Conversation) {
				return result, FailKey("invalid_request", "err.chatimage.invalid")
			}
			item, e := s.catalog.conversation(r.Conversation)
			if e != nil {
				return result, e
			}
			if reader, ok := s.runtime.(ImageReader); ok {
				fetch = func(ctx context.Context, id string) ([]byte, error) { return reader.ReadImage(ctx, item.Binding, id) }
			}
		}
		v, err = s.media.Read(ctx, r.ImageOwner, r.Conversation, *r.Transfer, fetch)
	} else {
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.Action == "image_discard" {
			s.syncImageRefsLocked(r.ImageIDs...)
			return result, nil
		}
		files, e := s.media.Resolve("", r.ImageIDs)
		if e != nil {
			return result, e
		}
		old := s.imageDraft
		s.imageDraft = imagesOf(files)
		s.imageQuality = r.Quality
		s.syncImageRefsLocked(imageIDs(old)...)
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
	if s.media == nil {
		return
	}
	live := make(map[string]bool)
	for _, v := range s.imageDraft {
		live[v.ID] = true
	}
	for _, id := range s.dispatchImages {
		live[id] = true
	}
	for _, entries := range [][]*queuedOperation{s.queue, s.queueFailures} {
		for _, entry := range entries {
			for _, id := range entry.request.ImageIDs {
				live[id] = true
			}
		}
	}
	s.media.UpdateReferences(live, discard)
}

func (s *Service) clearImageDraft(r Request) {
	if len(r.ImageIDs) == 0 || r.ImageOwner != "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.Equal(imageIDs(s.imageDraft), r.ImageIDs) {
		s.imageDraft = nil
		s.imageQuality = ""
		s.syncImageRefsLocked(r.ImageIDs...)
	}
}

func (s *Service) submitToRuntime(ctx context.Context, record *turnRecord, r Request) (Receipt, error) {
	sub := Submission{ID: record.RuntimeRequest, Text: r.Text, StartedAt: record.Turn.StartedAt, Quality: r.Quality}
	if len(r.ImageIDs) > 0 {
		files, err := s.media.Resolve(r.ImageOwner, r.ImageIDs)
		if err != nil || s.media.Pin(r.Conversation, sub.ID, files) != nil {
			return Receipt{}, FailKey("rejected", "err.chatimage.invalid")
		}
		for _, file := range files {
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
		// Preserve the native message and its text even if a runtime omitted media.
		if !slices.ContainsFunc(m.Blocks, func(b Block) bool { return b.Type == "image" }) {
			continue
		}
		images := s.media.History(conv, m.Turn)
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
