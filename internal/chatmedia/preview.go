package chatmedia

import (
	"context"
	"image"
	"os"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

type mediaWork struct {
	done chan struct{}
	err  error
}

// Coalesce a cold import or a single rendered view. Unrelated work shares
// only the bounded decoder slots, never a mutex held during network or decode.
func (s *Store) generateOnce(ctx context.Context, key string, generate func() error) error {
	s.cacheMu.Lock()
	if prior := s.previews[key]; prior != nil {
		s.cacheMu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-prior.done:
			return prior.err
		}
	}
	if s.previews == nil {
		s.previews = make(map[string]*mediaWork)
	}
	job := &mediaWork{done: make(chan struct{})}
	s.previews[key] = job
	s.cacheMu.Unlock()
	job.err = generate()
	s.cacheMu.Lock()
	delete(s.previews, key)
	close(job.done)
	s.cacheMu.Unlock()
	return job.err
}

func (s *Store) preview(ctx context.Context, f File, view wire.ImageTransfer) (*os.File, error) {
	view.Offset = 0
	path := filepath.Join(s.root, "cache", model.Hash([]any{f.Hash, view})+".png")
	if ready, err := os.Open(path); err == nil {
		return ready, nil
	}
	err := s.generateOnce(ctx, path, func() error {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		return s.decodeView(ctx, f, view, func(im image.Image) error {
			im = render(im, view.Exposure)
			if view.Variant == "thumbnail" {
				im = Resize(im, 320)
			}
			data, err := PNG(isolate(im, view.Channel))
			if err != nil {
				return err
			}
			// Publish atomically. Readers must never see a partial PNG.
			temp := path + ".part"
			defer os.Remove(temp)
			if err := os.WriteFile(temp, data, 0600); err != nil {
				return err
			}
			s.trimMu.Lock()
			defer s.trimMu.Unlock()
			s.trimCache()
			return os.Rename(temp, path)
		})
	})
	if err != nil {
		return nil, err
	}
	return os.Open(path)
}
