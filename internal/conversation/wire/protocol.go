// Package wire defines the closed conversation client protocol. It has no node,
// database, runtime, credential, filesystem, or browser dependencies.
package wire

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/prompt"
)

const (
	DefaultRole   = "default"
	MaxInputBytes = 16000
	PageBytes     = 64 * 1024
	FragmentBytes = 8 * 1024
	TurnTimeout   = 10 * time.Minute
)

type Target struct {
	Node string `json:"node_id"`
	Role string `json:"role_id"`
}

type Capabilities struct {
	ImageInput      bool `json:"image_input,omitempty"`
	ImageOutput     bool `json:"image_output,omitempty"`
	History         bool `json:"history"`
	Streaming       bool `json:"streaming"`
	Cancellation    bool `json:"cancellation"`
	DurableReceipts bool `json:"durable_receipts"`
}

// Descriptor describes the currently configured logical runtime, not a process.
// Binding changes only when the runtime/storage identity changes.
type Descriptor struct {
	ID            string
	Binding       string
	Provider      string
	Model         string
	CanSend       bool
	SendError     string
	SendErrorKey  string
	SendErrorArgs map[string]string
	Capabilities  Capabilities
	Prompt        prompt.Application
}

type Conversation struct {
	LastActivityAt time.Time `json:"last_activity_at,omitzero"`
	ActivitySeq    int64     `json:"activity_seq,omitempty"`
	ActivityKind   string    `json:"activity_kind,omitempty"`
	Preview        string    `json:"preview,omitempty"`
	Unread         bool      `json:"unread"`
	Shared         bool      `json:"shared"`
	SourceKind     string    `json:"source_kind,omitempty"`
	SourceNode     string    `json:"source_node_id,omitempty"`
	SourceName     string    `json:"source_node_name,omitempty"`
	SourceRole     string    `json:"source_role_id,omitempty"`
	Delegated      bool      `json:"delegated,omitempty"`
	AccessClosed   bool      `json:"access_closed"`
	PastMembership bool      `json:"past_membership,omitempty"`
	RoleArchived   bool      `json:"role_archived"`
	ID             string    `json:"id"`
	Target         Target    `json:"target"`
	RoleRevision   string    `json:"role_revision"`
	Runtime        string    `json:"runtime"`
	State          string    `json:"state"`
	Title          string    `json:"title,omitempty"`
	TitleSource    string    `json:"title_source,omitempty"`
	TitlePending   bool      `json:"title_pending,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Turn separates custody, execution, and assistant persistence. A disconnected
// client must not infer any one of these facts from the other two.
type Turn struct {
	Author
	Prompt           prompt.Application `json:"prompt"`
	ID               string             `json:"id"`
	Operation        string             `json:"operation_id"`
	Conversation     string             `json:"conversation_id"`
	Delivery         string             `json:"delivery"`
	Run              string             `json:"run"`
	Persistence      string             `json:"persistence"`
	UserMessage      string             `json:"user_message_id,omitempty"`
	AssistantMessage string             `json:"assistant_message_id,omitempty"`
	Provider         string             `json:"provider"`
	Model            string             `json:"model"`
	StartedAt        time.Time          `json:"started_at"`
	UpdatedAt        time.Time          `json:"updated_at"`
}

type Block struct {
	Image     *Image        `json:"image,omitempty"`
	Type      string        `json:"type"`
	Text      string        `json:"text,omitempty"`
	ID        string        `json:"id,omitempty"`
	Truncated bool          `json:"truncated,omitempty"`
	Tool      *ToolActivity `json:"tool,omitempty"`
}

type Message struct {
	Author
	ID        string  `json:"id"`
	Role      string  `json:"role"`
	Turn      string  `json:"turn_id,omitempty"`
	Timestamp string  `json:"timestamp,omitempty"`
	Blocks    []Block `json:"blocks"`
	Truncated bool    `json:"truncated,omitempty"`
	Transient bool    `json:"transient,omitempty"`
}

type Page struct {
	Messages []Message `json:"messages"`
	Next     int       `json:"next_offset,omitempty"`
	HasMore  bool      `json:"has_more"`
	Cursor   string    `json:"cursor"`
	Reset    bool      `json:"reset,omitempty"`
}

type Fragment struct {
	Message string `json:"message_id"`
	Text    string `json:"text"`
	Offset  int    `json:"offset"`
	Next    int    `json:"next_offset"`
	HasMore bool   `json:"has_more"`
}

// Request is a closed semantic protocol shared by local and future transports.
// It contains no native RPC name, URL, credential, or filesystem path.
type Request struct {
	ActivitySeq      int64             `json:"activity_seq,omitempty"`
	RelationNode     string            `json:"relation_node_id,omitempty"`
	Membership       string            `json:"membership,omitempty"`
	JoinShared       bool              `json:"join_shared,omitempty"`
	Automation       bool              `json:"automation,omitempty"`
	RememberRole     bool              `json:"remember_role,omitempty"`
	Source           string            `json:"-"`
	PollStartup      bool              `json:"-"`
	Include          func(string) bool `json:"-"`
	Grant            string            `json:"-"`
	AuthSource       string            `json:"-"`
	AuthGrant        string            `json:"-"`
	ApprovalRevision string            `json:"-"`
	DelegationDepth  uint8             `json:"delegation_depth,omitempty"`
	SourceRole       string            `json:"source_role_id,omitempty"`
	DelegationID     string            `json:"delegation_id,omitempty"`
	ImagePrompt      string            `json:"image_prompt,omitempty"`
	ImageIDs         []string          `json:"image_ids,omitempty"`
	Quality          string            `json:"quality,omitempty"`
	Transfer         *ImageTransfer    `json:"transfer,omitempty"`
	ImageOwner       string            `json:"-"`
	// DesktopScope binds a multi-step native transfer to the pairing the user
	// selected. A pointer to "" means the local node only.
	DesktopScope   *string      `json:"-"`
	ImageAppend    *ImageAppend `json:"image_append,omitempty"`
	DesktopSession string       `json:"-"`
	DesktopActive  func() bool  `json:"-"`
	DraftSlot      string       `json:"draft_slot,omitempty"`
	RestoreSlot    string       `json:"-"`
	Action         string       `json:"action"`
	Target         Target       `json:"target"`
	Conversation   string       `json:"conversation_id,omitempty"`
	Operation      string       `json:"operation_id,omitempty"`
	Text           string       `json:"text,omitempty"`
	Message        string       `json:"message_id,omitempty"`
	Offset         int          `json:"offset,omitempty"`
	Cursor         string       `json:"cursor,omitempty"`
	DraftRevision  uint64       `json:"draft_revision,omitempty"`
	ApprovalID     string       `json:"approval_id,omitempty"`
	Decision       string       `json:"decision,omitempty"`
}

// EffectiveAuthSource returns the pairing identity governing execution
// authorization, preserving remote provenance across same-node delegation.
func (r Request) EffectiveAuthSource() string {
	if r.Source != "" {
		return r.Source
	}
	return r.AuthSource
}

// EffectiveAuthGrant returns the execution grant revision governing execution
// authorization, preserving remote provenance across same-node delegation.
func (r Request) EffectiveAuthGrant() string {
	if r.Source != "" {
		return r.Grant
	}
	return r.AuthGrant
}

type NodeChoice struct {
	Roles []RoleChoice `json:"roles"`
	Node  string       `json:"node_id"`
	Name  string       `json:"name"`
	// Local directory only. Rejoining the same node starts a new history scope.
	HistoryScope string `json:"history_scope,omitempty"`
}

// PendingApproval is a navigation hint. Only the desktop's explicit detail
// request for an authorized conversation may include the decision card.
type PendingApproval struct {
	Details      *ToolApproval `json:"details,omitempty"`
	Target       Target        `json:"target"`
	Conversation string        `json:"conversation_id"`
	Turn         string        `json:"turn_id"`
	Operation    string        `json:"operation_id"`
	Approval     string        `json:"approval_id"`
	Kind         string        `json:"kind"`
	Tool         string        `json:"tool"`
	SourceNode   string        `json:"source_node_id,omitempty"`
}

// Inbox is a count and one navigation hint, without approval details or text.
type Inbox struct {
	UnreadCount int           `json:"unread_count"`
	Latest      *Conversation `json:"latest,omitempty"`
}

// RoleSyncAlert is a local-only plain-text metadata drift notice for Quick-Input.
type RoleSyncAlert struct {
	RoleID      string `json:"role_id"`
	RoleName    string `json:"role_name"`
	Status      string `json:"status"`
	BackendName string `json:"backend_name,omitempty"`
}

type Response struct {
	Inbox               *Inbox             `json:"inbox,omitempty"`
	PendingApprovals    []PendingApproval  `json:"pending_approvals,omitempty"`
	ConversationVersion string             `json:"conversation_version,omitempty"`
	Nodes               []NodeChoice       `json:"nodes,omitempty"`
	HistoryTargets      []NodeChoice       `json:"history_targets,omitempty"`
	FormerSources       map[string]string  `json:"former_sources,omitempty"`
	LastLocalRole       string             `json:"last_local_role_id,omitempty"`
	RoleSyncAlerts      []RoleSyncAlert    `json:"role_sync_alerts,omitempty"`
	Results             *ResultPage        `json:"results,omitempty"`
	GenerationEnabled   bool               `json:"generation_enabled,omitempty"`
	Media               *ImageResult       `json:"media,omitempty"`
	DraftQuality        string             `json:"draft_quality,omitempty"`
	DraftImages         []Image            `json:"draft_images,omitempty"`
	Activities          *ToolActivityPage  `json:"activities,omitempty"`
	ExecutionMode       string             `json:"execution_mode,omitempty"`
	Connection          string             `json:"connection,omitempty"`
	Queue               *QueueState        `json:"queue,omitempty"`
	QueueItem           *QueueItem         `json:"queue_item,omitempty"`
	Prompt              prompt.Application `json:"prompt"`
	Target              Target             `json:"target"`
	Capabilities        Capabilities       `json:"capabilities"`
	CanSend             bool               `json:"can_send"`
	RoleArchived        bool               `json:"role_archived,omitempty"`
	Busy                bool               `json:"busy"`
	ActiveConversation  string             `json:"active_conversation,omitempty"`
	Conversations       []Conversation     `json:"conversations,omitempty"`
	Conversation        *Conversation      `json:"conversation,omitempty"`
	Turn                *Turn              `json:"turn,omitempty"`
	Live                *Message           `json:"live,omitempty"`
	Page                *Page              `json:"page,omitempty"`
	Fragment            *Fragment          `json:"fragment,omitempty"`
	Error               *Error             `json:"error,omitempty"`
}

type Error struct {
	Code        string            `json:"code"`
	Message     string            `json:"message"`
	MessageKey  string            `json:"message_key,omitempty"`
	MessageArgs map[string]string `json:"message_args,omitempty"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.MessageKey != "" {
		return i18n.LocalizeMessage(i18n.Effective(), e.MessageKey, e.MessageArgs, e.Message)
	}
	return e.Message
}

func (e *Error) I18nKey() (string, map[string]string) {
	if e == nil {
		return "", nil
	}
	return e.MessageKey, i18n.CloneArgs(e.MessageArgs)
}

func Fail(code, message string) error {
	if i18n.HasKey(message) {
		return FailKey(code, message)
	}
	return &Error{Code: code, Message: message}
}

func FailKey(code, key string, args ...map[string]string) error {
	var params map[string]string
	if len(args) > 0 {
		params = i18n.CloneArgs(args[0])
	}
	return &Error{
		Code:        code,
		Message:     i18n.T(i18n.Effective(), key, params),
		MessageKey:  key,
		MessageArgs: params,
	}
}

func PublicError(err error) *Error {
	var known *Error
	if errors.As(err, &known) {
		out := *known
		out.Message = out.Error()
		out.MessageArgs = i18n.CloneArgs(known.MessageArgs)
		return &out
	}
	if key, args, ok := i18n.ErrorDetails(err); ok {
		return &Error{
			Code:        "unavailable",
			Message:     i18n.LocalizeMessage(i18n.Effective(), key, args, err.Error()),
			MessageKey:  key,
			MessageArgs: args,
		}
	}
	return &Error{
		Code:       "unavailable",
		Message:    i18n.T(i18n.Effective(), "err.conv.wire.unavailable"),
		MessageKey: "err.conv.wire.unavailable",
	}
}

func ValidID(id string) bool {
	if len(id) < 16 || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func ValidMembershipFilter(value string) bool {
	return value == "" || value == "current" || value == "former"
}

func (r Request) Validate() error {
	if r.Action == "mark_read" && (r.ActivitySeq <= 0 || r.ActivitySeq > 1<<53-1) ||
		r.Action != "mark_read" && r.ActivitySeq != 0 {
		return FailKey("invalid_request", "err.conv.wire.invalid_page")
	}
	if r.RelationNode != "" && (r.Action != "list" || !ValidID(r.RelationNode)) ||
		r.Membership != "" && (r.Action != "list" || !ValidMembershipFilter(r.Membership)) ||
		(r.JoinShared || r.Automation) && r.Action != "enqueue" && r.Action != "submit" ||
		r.RememberRole && r.Action != "peer_hello" {
		return FailKey("invalid_request", "err.conv.wire.extra_fields")
	}
	if r.DelegationDepth > 1 {
		return FailKey("invalid_request", "err.conv.wire.extra_fields")
	}
	if r.DelegationDepth != 0 {
		if r.Action != "prepare" && r.Action != "enqueue" && r.Action != "submit" {
			return FailKey("invalid_request", "err.conv.wire.extra_fields")
		}
		if !ValidRoleID(r.SourceRole) || !ValidID(r.DelegationID) {
			return FailKey("invalid_request", "err.conv.wire.invalid_ids")
		}
	} else if r.SourceRole != "" || r.DelegationID != "" {
		return FailKey("invalid_request", "err.conv.wire.extra_fields")
	}
	if err := r.validateImages(); err != nil {
		return err
	}
	if len(r.Cursor) > 2048 || r.Offset < 0 || r.Offset > 32*1024*1024 {
		return FailKey("invalid_request", "err.conv.wire.invalid_page")
	}
	if r.Action == "hello" {
		if r.Target != (Target{}) {
			return FailKey("invalid_request", "err.conv.wire.hello_has_target")
		}
	} else if !ValidID(r.Target.Node) {
		return FailKey("invalid_target", "err.conv.wire.invalid_target")
	} else if r.Target.Role == "" {
		if r.Action != "inbox" && r.Action != "pending_approvals" {
			return FailKey("invalid_target", "err.conv.wire.invalid_target")
		}
	} else if !ValidRoleID(r.Target.Role) {
		return FailKey("invalid_target", "err.conv.wire.invalid_target")
	}
	needsConversation := r.Action == "mark_read" || r.Action == "results" || r.Action == "activities" || r.Action == "approve_tool" || r.Action == "history" || r.Action == "message" || r.Action == "submit" || r.Action == "enqueue" || r.Action == "queue_item" || r.Action == "reconcile" || r.Action == "cancel"
	needsOperation := r.Action == "create" || r.Action == "prepare" || r.Action == "submit" || r.Action == "enqueue" || r.Action == "queue_item" || r.Action == "approve_tool"
	needsConversation = needsConversation || r.Action == "approval_details" || r.Action == "file_sync" || r.Action == "file_cancel"
	if (needsConversation && !ValidID(r.Conversation)) ||
		(!needsConversation && r.Conversation != "" && (!ValidID(r.Conversation) ||
			r.Action != "select" && r.Action != "image_read" && r.Action != "file_read")) ||
		(needsOperation && !ValidID(r.Operation)) || (r.Operation != "" && !ValidID(r.Operation)) {
		return FailKey("invalid_request", "err.conv.wire.invalid_ids")
	}
	if r.Action != "submit" && r.Action != "enqueue" && (r.Text != "" || r.DraftRevision != 0) || r.Action != "message" && r.Message != "" ||
		r.Action != "approve_tool" && (r.ApprovalID != "" || r.Decision != "") ||
		r.Action != "results" && r.Action != "activities" && r.Action != "reconcile" && r.Action != "history" && r.Action != "message" && r.Action != "list" && r.Offset != 0 || r.Action != "history" && r.Cursor != "" {
		return FailKey("invalid_request", "err.conv.wire.extra_fields")
	}
	if r.Operation != "" && !needsOperation && r.Action != "activities" && r.Action != "approve_tool" && r.Action != "reconcile" && r.Action != "cancel" {
		return FailKey("invalid_request", "err.conv.wire.extra_op_id")
	}
	switch r.Action {
	case "mark_read", "inbox":
	case "file_upload", "file_read", "file_sync", "file_cancel":
	case "pending_approvals", "approval_details":
	case "peer_hello", "results", "image_generate", "image_upload", "image_read", "image_draft", "image_discard", "hello", "list", "connect", "connection", "select", "create", "prepare", "history", "reconcile", "cancel", "queue", "queue_item", "activities":
	case "approve_tool":
		if !ValidID(r.ApprovalID) || (r.Decision != "allow_once" && r.Decision != "allow_session" && r.Decision != "allow_always" && r.Decision != "deny") {
			return FailKey("invalid_request", "err.conv.wire.invalid_ids")
		}
	case "message":
		if !ValidID(r.Message) {
			return FailKey("invalid_request", "err.conv.wire.invalid_message_id")
		}
	case "submit", "enqueue":
		if strings.TrimSpace(r.Text) == "" && len(r.ImageIDs) == 0 || len(r.Text) > MaxInputBytes || !utf8.ValidString(r.Text) || strings.ContainsRune(r.Text, '\r') {
			return FailKey("invalid_text", "err.conv.wire.invalid_text")
		}
		if StartsWithSlashCommand(r.Text) {
			return FailKey("command_not_allowed", "err.conv.wire.slash_not_allowed")
		}
	default:
		return FailKey("unsupported", "err.conv.unsupported_action")
	}
	return nil
}

// StartsWithSlashCommand also lets attachment senders preflight captions
// before transferring the file to another node.
func StartsWithSlashCommand(text string) bool {
	return strings.HasPrefix(strings.TrimSpace(text), "/")
}

type Transport interface {
	Call(context.Context, Request) (Response, error)
}

// Client fixes a target independently of transport selection. Retrying a call
// never chooses another node or role.
type Client struct {
	Target    Target
	Transport Transport
}

func (c Client) Call(ctx context.Context, r Request) (Response, error) {
	if r.Action != "hello" && r.Target != c.Target {
		return Response{}, FailKey("wrong_target", "err.conv.wire.wrong_target")
	}
	return c.Transport.Call(ctx, r)
}
