package conversation

import (
	"context"
	"image"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/prompt"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

// Binding is private to the owner node. Native session/lifecycle identities are
// immutable after creation, even if defaults or process incarnations change.
type Binding struct {
	Role       string `json:"role_id,omitempty"`
	Runtime    string `json:"runtime"`
	Generation string `json:"generation"`
	Key        string `json:"key"`
	Session    string `json:"session"`
	Lifecycle  string `json:"lifecycle"`
}

// Sessions written before role routing always belonged to the original
// default assistant. They keep that identity even if a new default is chosen.
func (b Binding) matchesRole(role string) bool {
	return b.Role == role || b.Role == "" && role == DefaultRole
}

type PixelConsumer = func(image.Image) error
type InputImage struct {
	Image  Image
	Decode func(context.Context, PixelConsumer) error
}

// InputFile gives an adapter display metadata, never a path or a byte reader.
type InputFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int    `json:"size"`
}

type Submission struct {
	Source, Grant   string
	DelegationDepth uint8
	OriginKind      string
	SourceRole      string
	Images          []InputImage
	Files           []InputFile
	Quality         string
	ID              string
	Text            string
	StartedAt       time.Time
}

type Receipt struct {
	Prompt      *prompt.Application `json:"prompt,omitempty"`
	Accepted    bool                `json:"accepted"`
	UserMessage string              `json:"user_message"`
}

// Stopped means the adapter proved that the original run cannot still execute
// or resume. A query timeout alone must never set it.
type Observation struct {
	Preview          string              `json:"preview,omitempty"`
	Prompt           *prompt.Application `json:"prompt,omitempty"`
	Accepted         bool                `json:"accepted"`
	UserMessage      string              `json:"user_message"`
	AssistantMessage string              `json:"assistant_message"`
	Stopped          bool                `json:"stopped"`
	Run              string              `json:"run"`
	Saved            bool                `json:"saved"`
	Live             *Message            `json:"live"`
}

type Runtime interface {
	Describe() (Descriptor, error)
	Create(context.Context, Binding) (Binding, error)
	Submit(context.Context, Binding, Submission) (Receipt, error)
	Observe(context.Context, Binding, string, time.Time) (Observation, error)
	History(context.Context, Binding, int, string) (Page, error)
	Message(context.Context, Binding, string, int) (Fragment, error)
	Cancel(context.Context, Binding, string) error
	Close() error
}

// Optional narrow runtime capability interfaces consolidated here so adapters
// and tests implement explicit contracts rather than scattered anonymous checks.

// RoleDescriptorRuntime returns effective configuration and capabilities for one role.
type RoleDescriptorRuntime interface {
	DescribeRole(roleID string) (Descriptor, error)
}

// WorkspaceRuntime is the optional workspace capability contract for a default role.
type WorkspaceRuntime interface {
	Workspace() (*workspace.Service, error)
	SetWorkspacePolicy(context.Context, bool, string) (workspace.Status, error)
}

// RoleWorkspaceRuntime exposes per-role isolated workspace services.
type RoleWorkspaceRuntime interface {
	WorkspaceForRole(roleID string) (*workspace.Service, error)
	CurrentWorkspaceForRole(roleID string) *workspace.Service
}

// CurrentWorkspaceRuntime reports an already-live default workspace without starting one.
type CurrentWorkspaceRuntime interface {
	CurrentWorkspace() *workspace.Service
}

// WorkspaceTrustRuntime updates live trust policy and registers approval attention hooks.
type WorkspaceTrustRuntime interface {
	SetWorkspaceTrustPolicy(ctx context.Context, executionMode, removeRuleID string) (workspace.Status, error)
	SetApprovalHandler(func())
}

// WorkspaceWebSearchRuntime publishes live web-search policy updates to active tools.
type WorkspaceWebSearchRuntime interface {
	ApplyWorkspaceWebSearch(config.WebSearchPolicy, bool)
}

// ConnectionRuntime probes or initiates a single-role runtime connection.
type ConnectionRuntime interface {
	Connection(context.Context, bool) string
}

// RoleConnectionRuntime probes or initiates a role-scoped runtime connection.
type RoleConnectionRuntime interface {
	ConnectionForRole(context.Context, string, bool) string
}

// ReadPreparer reports non-blocking readiness before desktop/peer history reads.
type ReadPreparer interface {
	PrepareRead(context.Context, Binding) (bool, error)
}

// SendPreparer warms a binding before queued turn dispatch.
type SendPreparer interface {
	Prepare(context.Context, Binding) error
}

// TitleSummarizer generates a short topic title outside the conversation transcript
// and node generation concurrency slot.
type TitleSummarizer interface {
	SummarizeTitle(context.Context, TitleInput) (string, error)
}

// BackgroundSummarizer summarizes background completion facts for the default role.
type BackgroundSummarizer interface {
	SummarizeBackground(context.Context, string) (string, error)
}

// RoleBackgroundSummarizer summarizes background completion facts for one role.
type RoleBackgroundSummarizer interface {
	SummarizeBackgroundForRole(context.Context, string, string) (string, error)
}

// ImageReader resolves only images belonging to the specified binding.
type ImageReader interface {
	ReadImage(context.Context, Binding, string) ([]byte, error)
}

func runtimeDescribeRole(rt Runtime, roleID string) (Descriptor, error) {
	if roleID == "" {
		roleID = DefaultRole
	}
	if roleRT, ok := rt.(RoleDescriptorRuntime); ok {
		return roleRT.DescribeRole(roleID)
	}
	return rt.Describe()
}

func runtimeWorkspaceForRole(rt Runtime, roleID string) (*workspace.Service, error) {
	if roleID == "" {
		roleID = DefaultRole
	}
	if roleRT, ok := rt.(RoleWorkspaceRuntime); ok {
		return roleRT.WorkspaceForRole(roleID)
	}
	if roleID != DefaultRole {
		return nil, FailKey("unsupported", "err.workspace.unsupported")
	}
	provider, ok := asWorkspaceRuntime(rt)
	if !ok {
		return nil, FailKey("unsupported", "err.workspace.unsupported")
	}
	return provider.Workspace()
}

func runtimeCurrentWorkspaceForRole(rt Runtime, roleID string) *workspace.Service {
	if roleID == "" {
		roleID = DefaultRole
	}
	if roleRT, ok := rt.(RoleWorkspaceRuntime); ok {
		return roleRT.CurrentWorkspaceForRole(roleID)
	}
	if roleID != DefaultRole {
		return nil
	}
	if provider, ok := rt.(CurrentWorkspaceRuntime); ok {
		return provider.CurrentWorkspace()
	}
	return nil
}

func runtimeConnection(rt Runtime, ctx context.Context, roleID string, connect bool) (string, bool) {
	if roleConn, ok := rt.(RoleConnectionRuntime); ok {
		return roleConn.ConnectionForRole(ctx, roleID, connect), true
	}
	if conn, ok := rt.(ConnectionRuntime); ok {
		return conn.Connection(ctx, connect), true
	}
	return "", false
}

func runtimePrepareRead(rt Runtime, ctx context.Context, binding Binding) (ready bool, supported bool, err error) {
	preparer, ok := rt.(ReadPreparer)
	if !ok {
		return true, false, nil
	}
	ready, err = preparer.PrepareRead(ctx, binding)
	return ready, true, err
}

func runtimePrepareSend(rt Runtime, ctx context.Context, binding Binding) error {
	if preparer, ok := rt.(SendPreparer); ok {
		return preparer.Prepare(ctx, binding)
	}
	return nil
}

func runtimeSummarizeBackground(rt Runtime, ctx context.Context, roleID, facts string) string {
	if roleID == "" {
		roleID = DefaultRole
	}
	if summarizer, ok := rt.(RoleBackgroundSummarizer); ok {
		text, err := summarizer.SummarizeBackgroundForRole(ctx, roleID, facts)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(text)
	}
	summarizer, ok := rt.(BackgroundSummarizer)
	if !ok {
		return ""
	}
	text, err := summarizer.SummarizeBackground(ctx, facts)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(text)
}

func asTitleSummarizer(rt Runtime) (TitleSummarizer, bool) {
	s, ok := rt.(TitleSummarizer)
	return s, ok
}

func asImageReader(rt Runtime) (ImageReader, bool) {
	r, ok := rt.(ImageReader)
	return r, ok
}

func asWorkspaceRuntime(rt Runtime) (WorkspaceRuntime, bool) {
	w, ok := rt.(WorkspaceRuntime)
	return w, ok
}

func asWorkspaceTrustRuntime(rt Runtime) (WorkspaceTrustRuntime, bool) {
	w, ok := rt.(WorkspaceTrustRuntime)
	return w, ok
}

func asWorkspaceWebSearchRuntime(rt Runtime) (WorkspaceWebSearchRuntime, bool) {
	w, ok := rt.(WorkspaceWebSearchRuntime)
	return w, ok
}
