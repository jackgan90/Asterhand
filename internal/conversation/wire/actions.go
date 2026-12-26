package wire

import "slices"

// ActionTransferKind classifies the Transfer payload shape expected by an action.
type ActionTransferKind uint8

const (
	TransferNone ActionTransferKind = iota
	TransferImageUpload
	TransferImageRead
	TransferFileUpload
	TransferFileRead
	TransferFileSync
	TransferFileCancel
)

// IsFile reports whether the transfer kind belongs to the file attachment protocol.
func (k ActionTransferKind) IsFile() bool {
	return k == TransferFileUpload || k == TransferFileRead || k == TransferFileSync || k == TransferFileCancel
}

// IsImage reports whether the transfer kind belongs to the image attachment protocol.
func (k ActionTransferKind) IsImage() bool {
	return k == TransferImageUpload || k == TransferImageRead
}

// ActionMeta declaratively specifies one closed wire action's routing target,
// parameter requirements, capability prerequisites, role-lifecycle mutability,
// and cross-node (/v2/chat) admissibility.
type ActionMeta struct {
	Name                    string
	PeerAllowed             bool
	PeerRequiresConv        bool
	PeerRequiresOperation   bool
	MutatesRole             bool
	AllowDuringRoleDelete   bool
	NoTarget                bool
	AllowEmptyRole          bool
	NeedsConversation       bool
	AllowsConversation      bool
	NeedsOperation          bool
	AllowsOperation         bool
	AllowsText              bool
	AllowsOffset            bool
	AllowsCursor            bool
	AllowsDelegation        bool
	AllowsImages            bool
	RequiresImages          bool
	AllowsQuality           bool
	Transfer                ActionTransferKind
	RequiresHistory         bool
	RequiresDurableReceipts bool
	RequiresCancellation    bool
}

// SupportsCapabilities reports whether a runtime exposing c can serve this action.
func (m ActionMeta) SupportsCapabilities(c Capabilities) bool {
	if m.RequiresHistory && !c.History {
		return false
	}
	if m.RequiresDurableReceipts && !c.DurableReceipts {
		return false
	}
	if m.RequiresCancellation && !c.Cancellation {
		return false
	}
	return true
}

var actionRegistry = map[string]ActionMeta{
	"hello": {
		Name:     "hello",
		NoTarget: true,
	},
	"peer_hello": {
		Name:        "peer_hello",
		PeerAllowed: true,
	},
	"list": {
		Name:                  "list",
		PeerAllowed:           true,
		AllowDuringRoleDelete: true,
		AllowsOffset:          true,
	},
	"connect": {
		Name:        "connect",
		PeerAllowed: true,
	},
	"connection": {
		Name:        "connection",
		PeerAllowed: true,
	},
	"select": {
		Name:                  "select",
		PeerAllowed:           true,
		AllowDuringRoleDelete: true,
		AllowsConversation:    true,
	},
	"create": {
		Name:                    "create",
		MutatesRole:             true,
		NeedsOperation:          true,
		RequiresHistory:         true,
		RequiresDurableReceipts: true,
	},
	"prepare": {
		Name:                    "prepare",
		PeerAllowed:             true,
		MutatesRole:             true,
		NeedsOperation:          true,
		AllowsDelegation:        true,
		RequiresHistory:         true,
		RequiresDurableReceipts: true,
	},
	"submit": {
		Name:                    "submit",
		MutatesRole:             true,
		NeedsConversation:       true,
		NeedsOperation:          true,
		AllowsText:              true,
		AllowsDelegation:        true,
		AllowsImages:            true,
		AllowsQuality:           true,
		RequiresHistory:         true,
		RequiresDurableReceipts: true,
	},
	"enqueue": {
		Name:                    "enqueue",
		PeerAllowed:             true,
		MutatesRole:             true,
		NeedsConversation:       true,
		NeedsOperation:          true,
		AllowsText:              true,
		AllowsDelegation:        true,
		AllowsImages:            true,
		AllowsQuality:           true,
		RequiresHistory:         true,
		RequiresDurableReceipts: true,
	},
	"history": {
		Name:                  "history",
		PeerAllowed:           true,
		AllowDuringRoleDelete: true,
		NeedsConversation:     true,
		AllowsOffset:          true,
		AllowsCursor:          true,
		RequiresHistory:       true,
	},
	"message": {
		Name:                  "message",
		PeerAllowed:           true,
		AllowDuringRoleDelete: true,
		NeedsConversation:     true,
		AllowsOffset:          true,
		RequiresHistory:       true,
	},
	"reconcile": {
		Name:                  "reconcile",
		PeerAllowed:           true,
		AllowDuringRoleDelete: true,
		NeedsConversation:     true,
		AllowsOperation:       true,
		AllowsOffset:          true,
	},
	"cancel": {
		Name:                  "cancel",
		PeerAllowed:           true,
		PeerRequiresOperation: true,
		MutatesRole:           true,
		NeedsConversation:     true,
		AllowsOperation:       true,
		RequiresCancellation:  true,
	},
	"queue": {
		Name:        "queue",
		PeerAllowed: true,
	},
	"queue_item": {
		Name:              "queue_item",
		PeerAllowed:       true,
		NeedsConversation: true,
		NeedsOperation:    true,
	},
	"activities": {
		Name:                  "activities",
		AllowDuringRoleDelete: true,
		NeedsConversation:     true,
		AllowsOperation:       true,
		AllowsOffset:          true,
	},
	"approve_tool": {
		Name:              "approve_tool",
		MutatesRole:       true,
		NeedsConversation: true,
		NeedsOperation:    true,
	},
	"pending_approvals": {
		Name:           "pending_approvals",
		AllowEmptyRole: true,
	},
	"approval_details": {
		Name:              "approval_details",
		NeedsConversation: true,
	},
	"inbox": {
		Name:           "inbox",
		PeerAllowed:    true,
		AllowEmptyRole: true,
	},
	"mark_read": {
		Name:              "mark_read",
		PeerAllowed:       true,
		NeedsConversation: true,
	},
	"results": {
		Name:                  "results",
		PeerAllowed:           true,
		AllowDuringRoleDelete: true,
		NeedsConversation:     true,
		AllowsOffset:          true,
	},
	"image_generate": {
		Name:        "image_generate",
		MutatesRole: true,
	},
	"image_upload": {
		Name:        "image_upload",
		MutatesRole: true,
		Transfer:    TransferImageUpload,
	},
	"image_read": {
		Name:                  "image_read",
		PeerAllowed:           true,
		PeerRequiresConv:      true,
		AllowDuringRoleDelete: true,
		AllowsConversation:    true,
		Transfer:              TransferImageRead,
	},
	"image_draft": {
		Name:          "image_draft",
		MutatesRole:   true,
		AllowsImages:  true,
		AllowsQuality: true,
	},
	"image_discard": {
		Name:           "image_discard",
		MutatesRole:    true,
		AllowsImages:   true,
		RequiresImages: true,
	},
	"file_upload": {
		Name:        "file_upload",
		MutatesRole: true,
		Transfer:    TransferFileUpload,
	},
	"file_read": {
		Name:                  "file_read",
		PeerAllowed:           true,
		PeerRequiresConv:      true,
		AllowDuringRoleDelete: true,
		AllowsConversation:    true,
		Transfer:              TransferFileRead,
	},
	"file_sync": {
		Name:              "file_sync",
		MutatesRole:       true,
		NeedsConversation: true,
		Transfer:          TransferFileSync,
	},
	"file_cancel": {
		Name:              "file_cancel",
		NeedsConversation: true,
		Transfer:          TransferFileCancel,
	},
}

// LookupAction returns the declarative metadata for a closed wire action.
func LookupAction(action string) (ActionMeta, bool) {
	meta, ok := actionRegistry[action]
	return meta, ok
}

// AllActions returns every registered wire action sorted by action name.
func AllActions() []ActionMeta {
	names := make([]string, 0, len(actionRegistry))
	for name := range actionRegistry {
		names = append(names, name)
	}
	slices.Sort(names)
	out := make([]ActionMeta, len(names))
	for i, name := range names {
		out[i] = actionRegistry[name]
	}
	return out
}

// IsPeerAction reports whether action is admitted over the /v2/chat peer wire.
func IsPeerAction(action string) bool {
	meta, ok := LookupAction(action)
	return ok && meta.PeerAllowed
}

// ActionMutatesRole reports whether action is rejected when the target role is archived.
func ActionMutatesRole(action string) bool {
	meta, ok := LookupAction(action)
	return ok && meta.MutatesRole
}

// AllowPeerRequest reports whether r is permitted to cross the /v2/chat peer
// transport, enforcing both action admissibility and peer-forbidden fields.
func AllowPeerRequest(r Request) bool {
	meta, ok := LookupAction(r.Action)
	if !ok || !meta.PeerAllowed {
		return false
	}
	if r.ImageAppend != nil || r.JoinShared || r.RelationNode != "" || r.Membership != "" ||
		r.RememberRole || r.DraftSlot != "" || r.ApprovalID != "" || r.Decision != "" {
		return false
	}
	if r.ImagePrompt != "" || (len(r.ImageIDs) != 0 || r.Quality != "") && r.Action != "enqueue" ||
		r.Transfer != nil && !meta.PeerRequiresConv {
		return false
	}
	if meta.PeerRequiresConv {
		return ValidID(r.Conversation) && r.Transfer != nil
	}
	if meta.PeerRequiresOperation {
		return r.Operation != ""
	}
	return true
}
