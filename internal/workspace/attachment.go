package workspace

import (
	"context"
	"io"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/workspace/media"
)

const (
	materializeAttachmentTool            = "materialize_attachment"
	SemanticAttachmentMaterialize        = "attachment.materialize"
	EffectMaterialize             Effect = "materialize"
)

// AttachmentSource opens only archived originals owned by the active role and
// conversation. The workspace never receives a path into the archive.
type AttachmentSource func(ctx context.Context, roleID, conversationID, id string) (name, digest string, size int64, src io.ReadCloser, err error)

func (s *Service) ConfigureAttachmentSource(source AttachmentSource) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attachmentSource = source
}

type attachmentResult struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func attachmentDescriptor() ToolDescriptor {
	return ToolDescriptor{
		Name: materializeAttachmentTool, Semantic: SemanticAttachmentMaterialize, Assistant: true, Modifying: true,
		Effects: []Effect{EffectMaterialize},
		Prepare: func(in DescriptorInput) (PreparedPlan, error) {
			// Path is the private seal envelope's single string. It denotes an
			// attachment ID here and is never interpreted as a filesystem path.
			if !wire.ValidFileID(in.Path) || len(in.Targets) != 0 || in.NewBytes != 0 {
				return PreparedPlan{}, fail("invalid_attachment")
			}
			// Serialize quota measurement and atomic publication with every other
			// workspace writer. The custom effect grants no general file I/O.
			claim := ResourceClaim{Domain: DomainFS, Root: defaultRootID(in.RootID), Coverage: CoverageSubtree, Access: AccessExclusive}
			return PreparedPlan{
				Tool: materializeAttachmentTool, Semantic: SemanticAttachmentMaterialize, Modifying: true,
				Claims: []ResourceClaim{claim}, Effects: effectSet(EffectMaterialize), AttachmentID: in.Path,
			}, nil
		},
	}
}

func (s *Service) enterAttachment(ctx context.Context, req bridgeRequest) (context.Context, *schedEntry, AttachmentSource, error) {
	if req.Path != "" || len(req.Targets) != 0 || req.NewBytes != 0 || len(req.Data) != 0 || req.Bootstrap {
		return nil, nil, nil, fail("invalid_request")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turn == "" || req.Run != s.turn || s.scope.RoleID == "" || s.scope.Conversation == "" ||
		req.RoleID != "" && req.RoleID != s.scope.RoleID || !strings.EqualFold(req.Conversation, s.scope.Conversation) {
		return nil, nil, nil, fail("invalid_turn")
	}
	if !s.enabled || !platformSupported() || s.scope.Policy != s.policy || s.blocked {
		return nil, nil, nil, fail("not_authorized")
	}
	c := s.callsByID[req.ID]
	if c == nil || c.entry == nil || c.op.Scope != s.scope || c.op.Tool != materializeAttachmentTool {
		return nil, nil, nil, fail("invalid_call")
	}
	s.sched.mu.Lock()
	defer s.sched.mu.Unlock()
	e := c.entry
	if s.turnCancelled || e.admissionClosed {
		return nil, nil, nil, fail("cancelled")
	}
	if err := media.ContextError(ctx); err != nil {
		return nil, nil, nil, err
	}
	if !e.sealed || e.phase != PhaseRunning || !ClaimCoversAccess(e.plan.Claims, e.plan.Effects, DefaultRoot, "", EffectMaterialize, true) {
		return nil, nil, nil, fail("invalid_call")
	}
	if e.attachmentExecuted {
		return nil, nil, nil, fail("duplicate_execution")
	}
	if s.attachmentSource == nil {
		return nil, nil, nil, fail("attachment_unavailable")
	}
	ctx, e.cancelFn = context.WithTimeout(ctx, 40*time.Second)
	e.attachmentExecuted = true
	e.inflight++
	return ctx, e, s.attachmentSource, nil
}

func (s *Service) materializeAttachment(ctx context.Context, req bridgeRequest) (attachmentResult, error) {
	ctx, e, source, err := s.enterAttachment(ctx, req)
	if err != nil {
		return attachmentResult{}, err
	}
	defer s.closeCancellableCall(e)
	// Grants can change during a large transfer. Check again before publishing
	// the staged file, outside both the service and the scheduler locks.
	check := func() error {
		if err := media.ContextError(ctx); err != nil {
			return err
		}
		if e.isAdmissionClosed(s.sched) {
			return fail("cancelled")
		}
		if !s.scopePolicy(e.scope).permitsPlan(e.tool, e.plan) {
			return fail("not_authorized")
		}
		return nil
	}
	if err := check(); err != nil {
		return attachmentResult{}, err
	}
	name, digest, size, src, err := source(ctx, e.scope.RoleID, e.scope.Conversation, e.plan.AttachmentID)
	if src != nil {
		defer src.Close()
	}
	if contextErr := media.ContextError(ctx); contextErr != nil {
		return attachmentResult{}, contextErr
	}
	if err != nil || src == nil {
		return attachmentResult{}, fail("attachment_unavailable")
	}
	rel, err := s.publishAttachment(ctx, e.plan.AttachmentID, name, digest, size, src, check)
	if err != nil {
		return attachmentResult{}, err
	}
	s.sched.mu.Lock()
	e.attachmentPublished = true
	s.sched.mu.Unlock()
	return attachmentResult{Path: rel, Size: size, SHA256: digest}, nil
}
