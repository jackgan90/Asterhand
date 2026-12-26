package wire

import "slices"

// PeerRequest is the explicit cross-node allowlist DTO for /v2/chat requests.
// It carries only fields permitted to travel between paired nodes and omits
// both in-process CallContext state and local-only UI/approval/directory fields.
type PeerRequest struct {
	ActivitySeq     int64          `json:"activity_seq,omitempty"`
	Automation      bool           `json:"automation,omitempty"`
	DelegationDepth uint8          `json:"delegation_depth,omitempty"`
	SourceRole      string         `json:"source_role_id,omitempty"`
	DelegationID    string         `json:"delegation_id,omitempty"`
	ImageIDs        []string       `json:"image_ids,omitempty"`
	Quality         string         `json:"quality,omitempty"`
	Transfer        *ImageTransfer `json:"transfer,omitempty"`
	Action          string         `json:"action"`
	Target          Target         `json:"target"`
	Conversation    string         `json:"conversation_id,omitempty"`
	Operation       string         `json:"operation_id,omitempty"`
	Text            string         `json:"text,omitempty"`
	Message         string         `json:"message_id,omitempty"`
	Offset          int            `json:"offset,omitempty"`
	Cursor          string         `json:"cursor,omitempty"`
	DraftRevision   uint64         `json:"draft_revision,omitempty"`
}

// ToPeerRequest projects r onto the explicit cross-node request allowlist,
// dropping all CallContext and local-only fields.
func (r Request) ToPeerRequest() PeerRequest {
	var transfer *ImageTransfer
	if r.Transfer != nil {
		copied := *r.Transfer
		transfer = &copied
	}
	return PeerRequest{
		ActivitySeq:     r.ActivitySeq,
		Automation:      r.Automation,
		DelegationDepth: r.DelegationDepth,
		SourceRole:      r.SourceRole,
		DelegationID:    r.DelegationID,
		ImageIDs:        slices.Clone(r.ImageIDs),
		Quality:         r.Quality,
		Transfer:        transfer,
		Action:          r.Action,
		Target:          r.Target,
		Conversation:    r.Conversation,
		Operation:       r.Operation,
		Text:            r.Text,
		Message:         r.Message,
		Offset:          r.Offset,
		Cursor:          r.Cursor,
		DraftRevision:   r.DraftRevision,
	}
}

// ToRequest converts a decoded cross-node PeerRequest back into a Request with
// a zero CallContext and zero local-only fields.
func (p PeerRequest) ToRequest() Request {
	var transfer *ImageTransfer
	if p.Transfer != nil {
		copied := *p.Transfer
		transfer = &copied
	}
	return Request{
		ActivitySeq:     p.ActivitySeq,
		Automation:      p.Automation,
		DelegationDepth: p.DelegationDepth,
		SourceRole:      p.SourceRole,
		DelegationID:    p.DelegationID,
		ImageIDs:        slices.Clone(p.ImageIDs),
		Quality:         p.Quality,
		Transfer:        transfer,
		Action:          p.Action,
		Target:          p.Target,
		Conversation:    p.Conversation,
		Operation:       p.Operation,
		Text:            p.Text,
		Message:         p.Message,
		Offset:          p.Offset,
		Cursor:          p.Cursor,
		DraftRevision:   p.DraftRevision,
	}
}

// PeerResponse is the explicit cross-node allowlist DTO for /v2/chat responses.
// Local-only directory, draft, generation, sync alert, prompt, execution mode,
// and approval fields are excluded by type boundary and cannot cross the wire.
type PeerResponse struct {
	Inbox               *Inbox            `json:"inbox,omitempty"`
	ConversationVersion string            `json:"conversation_version,omitempty"`
	Results             *ResultPage       `json:"results,omitempty"`
	Media               *ImageResult      `json:"media,omitempty"`
	Activities          *ToolActivityPage `json:"activities,omitempty"`
	Connection          string            `json:"connection,omitempty"`
	Queue               *QueueState       `json:"queue,omitempty"`
	QueueItem           *QueueItem        `json:"queue_item,omitempty"`
	Target              Target            `json:"target"`
	Capabilities        Capabilities      `json:"capabilities"`
	CanSend             bool              `json:"can_send"`
	RoleArchived        bool              `json:"role_archived,omitempty"`
	Busy                bool              `json:"busy"`
	ActiveConversation  string            `json:"active_conversation,omitempty"`
	Conversations       []Conversation    `json:"conversations,omitempty"`
	Conversation        *Conversation     `json:"conversation,omitempty"`
	Turn                *Turn             `json:"turn,omitempty"`
	Live                *Message          `json:"live,omitempty"`
	Page                *Page             `json:"page,omitempty"`
	Fragment            *Fragment         `json:"fragment,omitempty"`
	Error               *Error            `json:"error,omitempty"`
}

// ToPeerResponse projects r onto the explicit cross-node response allowlist,
// matching the field boundary enforced by peer chat filtering.
func (r Response) ToPeerResponse() PeerResponse {
	return PeerResponse{
		Inbox:               r.Inbox,
		ConversationVersion: r.ConversationVersion,
		Results:             r.Results,
		Media:               r.Media,
		Activities:          r.Activities,
		Connection:          r.Connection,
		Queue:               r.Queue,
		QueueItem:           r.QueueItem,
		Target:              r.Target,
		Capabilities:        r.Capabilities,
		CanSend:             r.CanSend,
		RoleArchived:        r.RoleArchived,
		Busy:                r.Busy,
		ActiveConversation:  r.ActiveConversation,
		Conversations:       r.Conversations,
		Conversation:        r.Conversation,
		Turn:                r.Turn,
		Live:                r.Live,
		Page:                r.Page,
		Fragment:            r.Fragment,
		Error:               r.Error,
	}
}

// ToResponse converts a decoded cross-node PeerResponse back into a Response
// with all local-only fields guaranteed zero.
func (p PeerResponse) ToResponse() Response {
	return Response{
		Inbox:               p.Inbox,
		ConversationVersion: p.ConversationVersion,
		Results:             p.Results,
		Media:               p.Media,
		Activities:          p.Activities,
		Connection:          p.Connection,
		Queue:               p.Queue,
		QueueItem:           p.QueueItem,
		Target:              p.Target,
		Capabilities:        p.Capabilities,
		CanSend:             p.CanSend,
		RoleArchived:        p.RoleArchived,
		Busy:                p.Busy,
		ActiveConversation:  p.ActiveConversation,
		Conversations:       p.Conversations,
		Conversation:        p.Conversation,
		Turn:                p.Turn,
		Live:                p.Live,
		Page:                p.Page,
		Fragment:            p.Fragment,
		Error:               p.Error,
	}
}
