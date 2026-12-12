package conversation

import (
	"context"
	"time"
)

// ImageGenerator is independent of conversation runtime selection. Implementations
// return a single PNG, never a URL or a path outside the attachment store.
type ImageGenerator interface {
	GeneratePNG(context.Context, string) ([]byte, error)
}

// EnableImageGeneration is configured once, before Start.
func (s *Service) EnableImageGeneration(g ImageGenerator) { s.generator = g }

func (s *Service) generate(ctx context.Context, r Request) (Response, error) {
	out := Response{Target: s.Target(), GenerationEnabled: s.generator != nil}
	if s.generator == nil || s.media == nil {
		return out, FailKey("unsupported", "err.chatimage.generation_disabled")
	}
	if !s.generating.TryLock() {
		return out, FailKey("busy", "err.chatimage.generation_busy")
	}
	defer s.generating.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 85*time.Second)
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	defer cancel()
	data, err := s.generator.GeneratePNG(ctx, r.ImagePrompt)
	if err != nil || ctx.Err() != nil {
		return out, FailKey("generation_failed", "err.chatimage.generation_failed")
	}
	v, err := s.media.StagePNG(ctx, r.ImageOwner, data)
	out.Media = &v
	return out, err
}
