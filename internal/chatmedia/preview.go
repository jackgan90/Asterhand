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
		if isExternalTextureFile(f) {
			return s.renderExternalPreview(ctx, f, view, path)
		}
		return s.decodeWebView(ctx, f, view, func(im image.Image) error {
			if view.Variant == "thumbnail" {
				im = Resize(im, 320)
			}
			data, err := PNG(isolate(im, view.Channel))
			if err != nil {
				return err
			}
			return s.publishCachePNG(path, func(temp string) error {
				return os.WriteFile(temp, data, 0600)
			})
		})
	})
	if err != nil {
		return nil, err
	}
	return os.Open(path)
}

func (s *Store) publishCachePNG(path string, write func(temp string) error) error {
	// Publish atomically. Readers must never see a partial PNG.
	temp := path + "." + model.ID() + ".part"
	defer os.Remove(temp)
	if err := write(temp); err != nil {
		return err
	}
	s.trimMu.Lock()
	defer s.trimMu.Unlock()
	s.trimCache()
	return os.Rename(temp, path)
}

func (s *Store) renderExternalPreview(ctx context.Context, f File, view wire.ImageTransfer, path string) error {
	if f.Image.Format != "dds" && (view.Mip != 0 || view.Layer != 0 || view.Slice != 0 || view.Face != "") {
		return invalid()
	}
	job, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer job.release()
	srcPath, header, cleanup, err := s.resolveVerifiedSource(f)
	if err != nil {
		return err
	}
	defer cleanup()
	if err := job.reserveFloatForHeader(header, view.Mip); err != nil {
		return err
	}
	return s.publishCachePNG(path, func(temp string) error {
		_, err := s.runDecoder(ctx, decoderRequest{
			Op:         decoderOpPreview,
			InputPath:  srcPath,
			Name:       f.Image.Name,
			OutputPath: temp,
			Variant:    view.Variant,
			Exposure:   view.Exposure,
			Channel:    view.Channel,
			Mip:        view.Mip,
			Layer:      view.Layer,
			Face:       view.Face,
			Slice:      view.Slice,
		})
		return err
	})
}
