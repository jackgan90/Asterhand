package quickinput

import (
	"context"
	"slices"
	"sync"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

// chatController outlives UI host generations. It keeps only RAM delivery intent
// and a draft digest; message bodies belong to the node's runtime.
type chatController struct {
	mu                sync.Mutex
	client            wire.Transport
	ctx               context.Context
	cancel            context.CancelFunc
	wg                sync.WaitGroup
	closing           bool
	inflight          int
	draftPreview      bool
	reads             int
	history           []*historyRead
	pending           map[string]*chatSubmission
	order             uint64
	selected          string
	selectedNode      string
	selectedRole      string
	selectionKnown    bool
	selectionRequest  string
	selectionInFlight int
}

type historyRead struct {
	id           string
	target       wire.Target
	conversation string
	cancel       context.CancelFunc
}

type chatSubmission struct {
	node           string
	identity       hostipc.PendingSubmission
	imageIDs       []string
	digest         string
	host           string
	sequence       uint64
	parentRevision uint64
	accepted       bool
	terminal       bool
	order          uint64
}

func (c *Controller) SetConversationClient(client wire.Transport) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	c.chat = &chatController{client: client, ctx: ctx, cancel: cancel, pending: map[string]*chatSubmission{}}
}

func (c *chatController) close() {
	c.mu.Lock()
	c.closing = true
	c.cancel()
	c.mu.Unlock()
	c.wg.Wait()
}

// A new foreground read supersedes history for another topic. A nonempty
// select can also be a title refresh, so it does not cancel anything.
func (c *chatController) cancelOldHistoryLocked(request wire.Request) {
	clearSelection := request.Action == "select" && request.Conversation == ""
	if !clearSelection && request.Action != "peer_hello" && request.Action != "history" {
		return
	}
	for _, h := range c.history {
		sameTarget := h.target.Node == request.Target.Node && chatRole(h.target.Role) == chatRole(request.Target.Role)
		if !clearSelection && sameTarget && (request.Action == "peer_hello" || request.Conversation == h.conversation) {
			continue
		}
		// Even a busy replacement invalidates the old selection. Its read
		// still counts towards both limits until the transport returns.
		if c.selectionRequest == h.id {
			c.selectionRequest = ""
		}
		h.cancel()
	}
}

// Unsent images for both local and paired chats are read on this device.
// Classify the request here, without trusting a priority flag from the UI.
func (c *chatController) acquireLocked(request *wire.Request) bool {
	if c.closing {
		return false
	}
	if isDraftPreview(request) {
		if c.draftPreview {
			return false
		}
		c.draftPreview = true
		return true
	}
	priority := request.Action == "peer_hello" || request.Action == "list" || request.Action == "select" || request.Action == "prepare" || request.Action == "enqueue" || request.Action == "queue" || request.Action == "queue_item" || request.Action == "cancel" || request.Action == "approve_tool"
	history := isHistoryRead(request)
	if c.inflight >= 8 || !priority && c.inflight >= 4 || history && c.reads >= 2 {
		return false
	}
	c.inflight++
	if history {
		c.reads++
	}
	return true
}

func isDraftPreview(r *wire.Request) bool {
	return r.Action == "image_read" && r.Conversation == "" && r.Transfer != nil && r.Transfer.Variant == "preview"
}

func isHistoryRead(r *wire.Request) bool {
	return r.Action == "history" || r.Action == "message" || r.Action == "reconcile"
}

func (c *chatController) releaseLocked(request *wire.Request) {
	if isDraftPreview(request) {
		c.draftPreview = false
		return
	}
	c.inflight--
	if isHistoryRead(request) {
		c.reads--
	}
}

func (c *chatController) dispatch(surface *remoteSurface, message hostipc.Message) {
	request := *message.Chat
	if request.ImageAppend != nil {
		request.DesktopSession = surface.session
		request.DesktopActive = func() bool {
			surface.mu.Lock()
			defer surface.mu.Unlock()
			return !surface.closing && surface.err == nil
		}
	}
	c.mu.Lock()
	c.cancelOldHistoryLocked(request)
	// A targetless hello only discovers this node and its directory. A targeted
	// hello selects the destination even when the peer is currently offline.
	if request.Action == "peer_hello" && !c.selectedTarget(request.Target) {
		c.selectedRole = request.Target.Role
		c.selectedNode, c.selected, c.selectionKnown = request.Target.Node, "", false
		c.selectionRequest = ""
	}
	if request.Action == "hello" || request.Action == "peer_hello" {
		request.RestoreSlot = c.selected
	}
	if !c.acquireLocked(&request) {
		c.mu.Unlock()
		_ = surface.send(hostipc.Message{Kind: hostipc.ChatResult, ChatID: message.ChatID,
			ChatReply: &hostipc.ChatReply{Response: wire.Response{Error: wire.PublicError(wire.FailKey("busy", "err.quickinput.chat_busy_retry"))}}})
		return
	}
	c.wg.Add(1)
	changesSelection := request.Action == "select" || request.Action == "create" || request.Action == "prepare"
	if changesSelection {
		c.selectionInFlight++
	}
	if request.Action == "select" || request.Action == "create" || request.Action == "prepare" || request.Action == "history" {
		c.selectionRequest = message.ChatID
	}
	if (request.Action == "submit" || request.Action == "enqueue") && c.pending[request.Operation] == nil {
		for operation, intent := range c.pending {
			if intent.terminal || intent.accepted {
				delete(c.pending, operation)
			}
		}
		if len(c.pending) >= 16 {
			c.releaseLocked(&request)
			if changesSelection {
				c.selectionInFlight--
			}
			c.wg.Done()
			c.mu.Unlock()
			_ = surface.send(hostipc.Message{Kind: hostipc.ChatResult, ChatID: message.ChatID,
				ChatReply: &hostipc.ChatReply{Response: wire.Response{Error: wire.PublicError(wire.FailKey("busy", "err.quickinput.chat_reconcile_first"))}}})
			return
		}
		c.order++
		c.pending[request.Operation] = &chatSubmission{node: request.Target.Node, identity: hostipc.PendingSubmission{Role: request.Target.Role, Operation: request.Operation, Conversation: request.Conversation},
			imageIDs: slices.Clone(request.ImageIDs), digest: model.Digest([]byte(request.Text)),
			host: surface.session, sequence: message.Sequence, parentRevision: message.Revision, order: c.order}
	}
	ctx, cancel := context.WithTimeout(c.ctx, wire.ChatTimeout(request.Action, len(request.ImageIDs)))
	var history *historyRead
	if request.Action == "history" {
		history = &historyRead{id: message.ChatID, target: request.Target, conversation: request.Conversation, cancel: cancel}
		c.history = append(c.history, history)
	}
	c.mu.Unlock()
	go func() {
		defer func() {
			c.mu.Lock()
			c.releaseLocked(&request)
			if changesSelection {
				c.selectionInFlight--
			}
			if history != nil {
				c.history = slices.DeleteFunc(c.history, func(h *historyRead) bool { return h == history })
			}
			c.mu.Unlock()
			cancel()
			c.wg.Done()
		}()
		var response wire.Response
		err := ctx.Err()
		if err == nil {
			response, err = c.client.Call(ctx, request)
		}
		if err != nil {
			response.Error = wire.PublicError(err)
		}
		reply := c.decorate(surface, request, response, message.ChatID)
		_ = surface.send(hostipc.Message{Kind: hostipc.ChatResult, ChatID: message.ChatID, ChatReply: &reply})
	}()
}

func (c *chatController) decorate(surface *remoteSurface, request wire.Request, response wire.Response, requestID string) hostipc.ChatReply {
	c.mu.Lock()
	defer c.mu.Unlock()
	reply := hostipc.ChatReply{Response: response}
	// Directory and inbox reads may address a different node or role. They
	// never carry receipts or update the foreground editor's selection.
	switch request.Action {
	case "list", "pending_approvals", "approval_details", "inbox", "mark_read":
		return reply
	}
	if c.selected != "" {
		c.selectionKnown = true
	}
	clearSelection := request.Action == "select" && request.Conversation == ""
	if response.Error == nil && c.selectionRequest == requestID && (response.Conversation != nil || clearSelection) {
		c.selectedNode, c.selectedRole = response.Target.Node, response.Target.Role
		c.selected, c.selectionKnown = "", true
		if response.Conversation != nil {
			c.selected = response.Conversation.ID
		}
	}
	var receiptIntent *chatSubmission
	observe := func(turn *wire.Turn) {
		if turn == nil {
			return
		}
		if intent := c.pending[turn.Operation]; intent != nil && intent.matches(response.Target) && intent.identity.Conversation == turn.Conversation {
			intent.accepted = intent.accepted || turn.Delivery == "accepted" || turn.Delivery == "queued"
			intent.terminal = turn.Run == "completed" || turn.Run == "cancelled" || turn.Run == "failed" || turn.Run == "interrupted"
			if receiptIntent == nil || intent.order > receiptIntent.order {
				receiptIntent = intent
			}
		}
	}
	observe(response.Turn)
	if response.QueueItem != nil {
		observe(response.QueueItem.Turn)
	}
	if response.Queue != nil {
		for _, entry := range response.Queue.Entries {
			observe(entry.Turn)
		}
		for _, entry := range response.Queue.Failures {
			observe(entry.Turn)
		}
		observe(response.Queue.Active)
	}
	if (request.Action == "submit" || request.Action == "enqueue") && response.Turn == nil && response.Error != nil && response.Error.Code != "unavailable" && response.Error.Code != "unknown" {
		delete(c.pending, request.Operation)
	}
	if request.Action == "hello" && c.selectedNode != "" && !c.selectedTarget(response.Target) {
		// The replacement host needs a second, targeted handshake before it can
		// restore a selection or apply any draft/queue acknowledgements.
		reply.SelectedNode = c.selectedNode
		reply.SelectedRole = chatRole(c.selectedRole)
		return reply
	}
	pending := c.pendingFor(response.Target)
	if receiptIntent == nil && (request.Action == "hello" || request.Action == "peer_hello") {
		receiptIntent = pending
	}
	if receiptIntent != nil && receiptIntent.accepted {
		if receiptIntent.host == surface.session {
			sequence := receiptIntent.sequence
			reply.ClearSequence = &sequence
		} else {
			text, revision := surface.draft.Read()
			if receiptIntent.parentRevision != 0 && revision == receiptIntent.parentRevision && model.Digest([]byte(text)) == receiptIntent.digest {
				reply.ClearSequence = &revision
			}
		}
	}
	if pending != nil {
		identity := pending.identity
		reply.Pending = &identity
	}
	if c.selectedNode != "" && !c.selectedTarget(response.Target) {
		return reply
	}
	if request.Action == "hello" || request.Action == "peer_hello" {
		for _, intent := range c.pending {
			if intent.matches(response.Target) && !intent.accepted && !intent.terminal && len(intent.imageIDs) > 0 {
				reply.PendingImages = append(reply.PendingImages, hostipc.PendingImageSubmission{PendingSubmission: intent.identity, ImageIDs: slices.Clone(intent.imageIDs)})
			}
		}
	}
	// A replacement host has lost its outbox. Carry the original local IDs
	// alongside acknowledgements, even if the text draft has since changed.
	if receiptIntent != nil {
		for _, intent := range c.pending {
			if intent.accepted && intent.matches(response.Target) {
				reply.ClearImageIDs = append(reply.ClearImageIDs, intent.imageIDs...)
			}
		}
	}
	reply.Selected = c.selected
	reply.SelectionCleared = c.selected == "" && c.selectionKnown
	return reply
}

func (c *chatController) edited(host string, sequence, revision uint64, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for operation, pending := range c.pending {
		if !pending.accepted && !pending.terminal {
			continue
		}
		if pending.host == host && sequence > pending.sequence || revision > pending.parentRevision && model.Digest([]byte(text)) != pending.digest {
			delete(c.pending, operation)
		}
	}
}

func chatRole(role string) string {
	if role == "" {
		return wire.DefaultRole
	}
	return role
}

func (c *chatController) selectedTarget(target wire.Target) bool {
	return c.selectedNode == target.Node && chatRole(c.selectedRole) == chatRole(target.Role)
}

func (intent *chatSubmission) matches(target wire.Target) bool {
	return intent.node == target.Node && chatRole(intent.identity.Role) == chatRole(target.Role)
}

func (c *chatController) pendingFor(target wire.Target) *chatSubmission {
	var latest *chatSubmission
	for _, pending := range c.pending {
		if pending.matches(target) && (latest == nil || pending.order > latest.order) {
			latest = pending
		}
	}
	return latest
}
