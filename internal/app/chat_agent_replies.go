package app

import (
	"context"
	"net/http"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/peer"
	"github.com/jackgan90/Asterhand/internal/platform/textcodec"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

// A bookmark is written before sending. Recovery asks only for new messages,
// never for process state, and never replays a possibly accepted instruction.
type replyBookmark struct {
	ID, Node, Pair, Name, Conversation, Turn string
	Query                                    replyQuery
	TransportKind                            string `json:"transport_kind,omitempty"`
	SourceRoleID                             string `json:"source_role_id,omitempty"`
	DestinationNodeID                        string `json:"destination_node_id,omitempty"`
	DestinationRoleID                        string `json:"destination_role_id,omitempty"`
	DestinationRoleName                      string `json:"destination_role_name,omitempty"`
	DestinationNodeName                      string `json:"destination_node_name,omitempty"`
	PairBinding                              string `json:"pair_binding,omitempty"`
}

func (b replyBookmark) transportKind() string {
	if b.TransportKind != "" {
		return b.TransportKind
	}
	return "peer"
}

func (b replyBookmark) destNode() string {
	if b.DestinationNodeID != "" {
		return b.DestinationNodeID
	}
	return b.Node
}

func (b replyBookmark) destRole() string {
	if b.DestinationRoleID != "" {
		return b.DestinationRoleID
	}
	if b.Query.RoleID != "" {
		return b.Query.RoleID
	}
	return conversation.DefaultRole
}

func (b replyBookmark) destPair() string {
	if b.PairBinding != "" {
		return b.PairBinding
	}
	return b.Pair
}

func (b replyBookmark) destNodeName() string {
	if b.DestinationNodeName != "" {
		return b.DestinationNodeName
	}
	return b.Name
}

type replyQuery struct {
	RoleID       string `json:"role_id,omitempty"`
	Conversation string `json:"conversation_id"`
	Operation    string `json:"operation_id"`
	Answered     bool   `json:"answered"`
	After        int64  `json:"after"`
}
type replyBatch struct {
	Answer         string                       `json:"answer,omitempty"`
	Results        []conversation.ResultMessage `json:"results,omitempty"`
	Next           int64                        `json:"next"`
	Done           bool                         `json:"done"`
	TerminalReason string                       `json:"terminal_reason,omitempty"`
}

func (a *App) chatNodeSend(ctx context.Context, req workspace.PlatformRequest) (any, error) {
	if req.DelegationDepth != 0 {
		return nil, platformError("not_authorized")
	}
	node := req.Args.String("target_node_id")
	targetRole := req.Args.String("role_id")
	if targetRole == "" {
		targetRole = conversation.DefaultRole
	}
	if !wire.ValidRoleID(targetRole) {
		return nil, platformError("invalid_request")
	}
	remote := req.Args.String("conversation_id")
	body := req.Args.String("text")
	if !conversation.ValidID(req.Conversation) || !conversation.ValidID(req.Turn) || req.OperationID == "" {
		return nil, platformError("invalid_request")
	}
	if _, err := a.Chat.Results(req.Conversation, 0, 1); err != nil {
		return nil, err
	}
	sourceRole := req.RoleID
	if storedRole, ok := a.conversationRoleID(req.Conversation); ok {
		if sourceRole != "" && sourceRole != storedRole {
			return nil, platformError("invalid_request")
		}
		sourceRole = storedRole
	}
	if sourceRole == "" {
		sourceRole = conversation.DefaultRole
	}
	if !wire.ValidRoleID(sourceRole) {
		return nil, platformError("invalid_request")
	}
	op := "agent_" + model.Hash([]string{req.Conversation, req.Turn, req.OperationID})[:32]
	if _, busy := a.chatLaunching.LoadOrStore(op, true); busy {
		return nil, platformError("conflict")
	}
	defer a.chatLaunching.Delete(op)
	if node == a.Chat.Target().Node {
		return a.chatLocalNodeSend(ctx, req, sourceRole, targetRole, remote, op, body)
	}
	p, err := a.Peers.Get(node)
	if err != nil || p.Revoked || p.PairID == "" {
		return nil, platformError("not_found")
	}
	reserved := false
	message := roleChatRequest(node, targetRole, "enqueue", remote, op)
	message.Text, message.DelegationDepth, message.SourceRole, message.DelegationID = body, 1, sourceRole, req.Conversation
	destRoleName := a.peerRoleDisplayName(p, targetRole)
	_, err = a.enqueueNodeChat(ctx, message, func(remoteID string) error {
		remote = remoteID
		link := replyBookmark{
			ID:                  op,
			Node:                node,
			Name:                p.Name,
			Pair:                p.PairID,
			Conversation:        req.Conversation,
			Turn:                req.Turn,
			TransportKind:       "peer",
			SourceRoleID:        sourceRole,
			DestinationNodeID:   node,
			DestinationRoleID:   targetRole,
			DestinationRoleName: destRoleName,
			DestinationNodeName: p.Name,
			PairBinding:         p.PairID,
			Query:               replyQuery{RoleID: targetRole, Conversation: remote, Operation: op},
		}
		if e := a.Store.AddPeerReply(req.Conversation, op, link); e != nil {
			return e
		}
		reserved = true
		return nil
	})
	if err != nil {
		if code := conversation.PublicError(err).Code; reserved && code != "unknown" && code != "unavailable" {
			_ = a.Store.RemovePeerReply(op)
		}
		return nil, err
	}
	return map[string]any{"target_node_id": node, "role_id": targetRole, "conversation_id": remote, "operation_id": op, "accepted": true}, nil
}

func (a *App) startPeerReplies(ctx context.Context) {
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		retries := make(map[string]replyRetry)
		timer := time.NewTicker(2 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			var links []replyBookmark
			if a.Store.List("chat-reply", &links) != nil {
				continue
			}
			peerEnabled := a.Config.Get().PeerListen != ""
			live := make(map[string]bool)
			for _, link := range links {
				live[link.ID] = true
				if link.transportKind() == "peer" {
					live[link.destNode()+"."+link.destPair()] = true
				}
			}
			for key := range retries {
				if !live[key] {
					delete(retries, key)
				}
			}
			for _, link := range links {
				if ctx.Err() != nil {
					return
				}
				now := time.Now()
				if _, busy := a.chatLaunching.Load(link.ID); busy || now.Before(retries[link.ID].next) {
					continue
				}
				if link.transportKind() == "local" {
					request, cancel := context.WithTimeout(ctx, peerReadTimeout)
					outcome := a.fetchLocalReplies(request, link)
					cancel()
					if outcome == replyRetryLink {
						retries[link.ID] = retries[link.ID].later(time.Now())
					} else {
						delete(retries, link.ID)
					}
					continue
				}
				if !peerEnabled {
					continue
				}
				pair := link.destNode() + "." + link.destPair()
				if now.Before(retries[pair].next) {
					continue
				}
				request, cancel := context.WithTimeout(ctx, peerReadTimeout)
				outcome := a.fetchPeerReplies(request, link)
				cancel()
				switch outcome {
				case replyOffline:
					retries[pair] = retries[pair].later(time.Now())
				case replyRetryLink:
					delete(retries, pair)
					retries[link.ID] = retries[link.ID].later(time.Now())
				default:
					delete(retries, pair)
					delete(retries, link.ID)
				}
			}
		}
	}()
}

type replyOutcome int

const (
	replyOK replyOutcome = iota
	replyRetryLink
	replyOffline
)

type replyRetry struct {
	next  time.Time
	delay time.Duration
}

func (r replyRetry) later(now time.Time) replyRetry {
	r.delay = min(30*time.Second, max(4*time.Second, r.delay*2))
	r.next = now.Add(r.delay)
	return r
}

func (a *App) fetchPeerReplies(ctx context.Context, link replyBookmark) replyOutcome {
	destNode, destPair, destRole := link.destNode(), link.destPair(), link.destRole()
	p, err := a.Peers.Get(destNode)
	if err != nil {
		return replyRetryLink
	}
	if p.Revoked || p.PairID != destPair {
		if a.Store.RemovePeerReply(link.ID) != nil {
			return replyRetryLink
		}
		return replyOK
	}
	q := link.Query
	q.RoleID = destRole
	var batch replyBatch
	if err := a.Peers.CallReplies(ctx, p, q, &batch); err != nil {
		if peer.ReceivedResponse(err) {
			return replyRetryLink
		}
		return replyOffline
	}
	if err := a.Store.Get("peer", destNode, &p); err != nil || p.Revoked || p.PairID != destPair {
		return replyRetryLink
	}
	if batch.Next < link.Query.After {
		return replyRetryLink
	}
	if !batch.Done && batch.Next == link.Query.After && (link.Query.Answered || batch.Answer == "") && len(batch.Results) == 0 {
		return replyOK
	}
	nodeName := p.Name
	if nodeName == "" {
		nodeName = link.destNodeName()
	}
	roleName := a.peerRoleDisplayName(p, destRole)
	if roleName == "" {
		roleName = link.DestinationRoleName
	}
	header := formatRoleNodeHeader(roleName, destRole, nodeName)
	var items []conversation.ResultMessage
	save := func(id, text string) {
		msg := header + "\n" + text
		if len(msg) > conversation.MaxResultBytes {
			msg = textcodec.ClampUTF8String(msg, conversation.MaxResultBytes-len("…")) + "…"
		}
		items = append(items, conversation.ResultMessage{ID: id, Conversation: link.Conversation, Turn: link.Turn, Kind: "peer", Text: msg})
	}
	if batch.TerminalReason == "role_deleted" {
		notice := batch.Answer
		if notice == "" {
			notice = i18n.T(i18n.Effective(), "chat.peer.cancelled")
		}
		save(model.Hash([]string{link.ID, "role-deleted"})[:32], notice)
		link.Query.Answered = true
	} else if !link.Query.Answered && batch.Answer != "" {
		save(link.ID, batch.Answer)
		link.Query.Answered = true
	}
	for _, item := range batch.Results {
		save(model.Hash([]string{link.ID, item.ID})[:32], item.Text)
	}
	var next any
	if !batch.Done {
		link.Query.After = batch.Next
		next = link
	}
	if a.Chat.CommitPeerReply(link.Conversation, link.ID, next, items) != nil {
		return replyRetryLink
	}
	return replyOK
}

func (a *App) receivePeerReplies(w http.ResponseWriter, r *http.Request, p model.Peer) {
	var q replyQuery
	if r.Method != "POST" || read(w, r, &q) != nil || q.After < 0 || !conversation.ValidID(q.Operation) || !conversation.ValidID(q.Conversation) || (q.RoleID != "" && !wire.ValidRoleID(q.RoleID)) {
		w.WriteHeader(400)
		return
	}
	batch, err := a.peerReplies(r.Context(), p, q)
	if err != nil {
		a.fail(w, r, 409, err)
		return
	}
	send(w, 200, batch)
}

func (a *App) peerReplies(ctx context.Context, p model.Peer, q replyQuery) (replyBatch, error) {
	out := replyBatch{Next: q.After}
	roleID := q.RoleID
	if roleID == "" {
		if storedRole, ok := a.conversationRoleID(q.Conversation); ok {
			roleID = storedRole
		} else {
			roleID = conversation.DefaultRole
		}
	}
	target := conversation.Target{Node: a.Chat.Target().Node, Role: roleID}
	req := conversation.Request{Target: target, Action: "queue_item", Conversation: q.Conversation, Operation: q.Operation}
	response, err := a.peerConversation(ctx, p, req)
	if err != nil {
		if conversation.PublicError(err).Code == "not_found" {
			out.Answer = i18n.T(i18n.Effective(), "chat.peer.unknown")
			out.Done = true
			return out, nil
		}
		if p.Chat && !p.Revoked && p.PairID != "" {
			var deleted struct {
				Source string `json:"source"`
			}
			if a.Store.Get("chat-peer-deleted", q.Conversation, &deleted) == nil && deleted.Source == p.ID+"."+p.PairID {
				out.Answer = i18n.T(i18n.Effective(), "chat.peer.cancelled")
				out.TerminalReason = "role_deleted"
				out.Done = true
				return out, nil
			}
		}
		return out, err
	}
	if response.QueueItem == nil || response.QueueItem.Turn == nil {
		return out, nil
	}
	turn := response.QueueItem.Turn
	if turn.AuthorKind != "agent" {
		return out, deniedChat()
	}
	switch turn.Run {
	case "completed", "failed", "cancelled", "interrupted":
	default:
		return out, nil
	}
	if !q.Answered {
		if turn.AssistantMessage != "" {
			out.Answer, err = a.agentAnswer(ctx, p, target, q.Conversation, turn)
			if err != nil {
				return out, err
			}
		}
		out.Answer = decorateDelegationAnswer(turn.Run, out.Answer)
	}
	// Snapshot references first. A completed action appends its reply before
	// removing its reference, so it cannot fall between these two reads.
	var active []chatWork
	if err = a.Store.List("chat-watch", &active); err != nil {
		return out, err
	}
	page, err := a.Chat.Results(q.Conversation, q.After, 0)
	if err != nil {
		return out, err
	}
	out.Next = page.Next
	for _, m := range page.Items {
		if m.Turn == turn.ID {
			out.Results = append(out.Results, m)
		}
	}
	out.Done = !page.HasMore
	for _, w := range active {
		if w.Conversation == q.Conversation && w.Turn == turn.ID {
			out.Done = false
			break
		}
	}
	return out, nil
}

func (a *App) agentAnswer(ctx context.Context, p model.Peer, target conversation.Target, id string, turn *conversation.Turn) (string, error) {
	return extractAgentAnswer(ctx, target, id, turn, func(ctx context.Context, req conversation.Request) (conversation.Response, error) {
		return a.peerConversation(ctx, p, req)
	})
}
