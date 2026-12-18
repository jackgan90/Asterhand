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
	target := r.Target
	if target.Node == "" {
		target = s.Target()
	}
	out := Response{Target: target, GenerationEnabled: s.generator != nil}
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
	roleID := target.Role
	if roleID == "" {
		roleID = DefaultRole
	}
	st := s.roleState(roleID)
	if st.Deleted || st.Deleting {
		return out, FailKey("role_deleted", "err.conv.wrong_node_target")
	}
	if !st.Exists {
		return out, FailKey("wrong_target", "err.conv.wrong_node_target")
	}
	if st.Archived {
		return out, FailKey("role_archived", "err.conv.role_archived")
	}
	v, err := s.media.StagePNGForRole(ctx, r.ImageOwner, roleID, data)
	if err == nil && v.ID != "" {
		if st = s.roleState(roleID); st.Deleted || st.Deleting || !st.Exists || st.Archived {
			s.DiscardPeerUploads(r.ImageOwner, []string{v.ID})
			if st.Deleted || st.Deleting {
				return out, FailKey("role_deleted", "err.conv.wrong_node_target")
			}
			if !st.Exists {
				return out, FailKey("wrong_target", "err.conv.wrong_node_target")
			}
			return out, FailKey("role_archived", "err.conv.role_archived")
		}
	}
	out.Media = &v
	return out, err
}
