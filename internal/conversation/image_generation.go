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
func (s *Service) EnableImageGeneration(g ImageGenerator) {
	s.mediaDrafts.enableGeneration(g)
}

func (m *mediaDraftManager) enableGeneration(g ImageGenerator) {
	m.generator = g
}

func (m *mediaDraftManager) generationEnabled() bool {
	return m.generator != nil
}

func (m *mediaDraftManager) generate(ctx context.Context, r Request) (Response, error) {
	target := r.Target
	if target.Node == "" {
		target = m.catalog.target
	}
	out := Response{Target: target, GenerationEnabled: m.generator != nil}
	if m.generator == nil || m.store == nil {
		return out, FailKey("unsupported", "err.chatimage.generation_disabled")
	}
	if !m.generating.TryLock() {
		return out, FailKey("busy", "err.chatimage.generation_busy")
	}
	defer m.generating.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 85*time.Second)
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	defer cancel()
	data, err := m.generator.GeneratePNG(ctx, r.ImagePrompt)
	if err != nil || ctx.Err() != nil {
		return out, FailKey("generation_failed", "err.chatimage.generation_failed")
	}
	roleID := target.Role
	if roleID == "" {
		roleID = DefaultRole
	}
	if stateErr := roleWritableError(m.roleState(roleID)); stateErr != nil {
		return out, stateErr
	}
	v, err := m.store.StagePNGForRole(ctx, r.ImageOwner, roleID, data)
	if err == nil && v.ID != "" {
		if stateErr := roleWritableError(m.roleState(roleID)); stateErr != nil {
			m.discardPeerUploads(r.ImageOwner, []string{v.ID})
			return out, stateErr
		}
	}
	out.Media = &v
	return out, err
}
