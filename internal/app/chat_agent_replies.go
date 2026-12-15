package app

import (
	"context"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/peer"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

// A bookmark is written before sending. Recovery asks only for new messages,
// never for process state, and never replays a possibly accepted instruction.
type replyBookmark struct {
	ID, Node, Pair, Name, Conversation, Turn string
	Query                                    replyQuery
}
type replyQuery struct {
	Conversation string `json:"conversation_id"`
	Operation    string `json:"operation_id"`
	Answered     bool   `json:"answered"`
	After        int64  `json:"after"`
}
type replyBatch struct {
	Answer  string                       `json:"answer,omitempty"`
	Results []conversation.ResultMessage `json:"results,omitempty"`
	Next    int64                        `json:"next"`
	Done    bool                         `json:"done"`
}

func (a *App) chatNodeSend(ctx context.Context, req workspace.PlatformRequest) (any, error) {
	node := req.Args.String("target_node_id")
	remote := req.Args.String("conversation_id")
	body := req.Args.String("text")
	if node == a.Chat.Target().Node || !conversation.ValidID(req.Conversation) || !conversation.ValidID(req.Turn) || req.OperationID == "" {
		return nil, platformError("invalid_request")
	}
	if _, err := a.Chat.Results(req.Conversation, 0, 1); err != nil {
		return nil, err
	}
	p, err := a.Peers.Get(node)
	if err != nil || p.Revoked || p.PairID == "" {
		return nil, platformError("not_found")
	}
	op := "agent_" + model.Hash([]string{req.Conversation, req.Turn, req.OperationID})[:32]
	if _, busy := a.chatLaunching.LoadOrStore(op, true); busy {
		return nil, platformError("conflict")
	}
	defer a.chatLaunching.Delete(op)
	reserved := false
	message := roleChatRequest(node, req.Args.String("role_id"), "enqueue", remote, op)
	message.Text, message.DelegationDepth = body, 1
	_, err = a.enqueueNodeChat(ctx, message, func(remoteID string) error {
		remote = remoteID
		link := replyBookmark{ID: op, Node: node, Name: p.Name, Pair: p.PairID, Conversation: req.Conversation, Turn: req.Turn, Query: replyQuery{Conversation: remote, Operation: op}}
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
	return map[string]any{"target_node_id": node, "conversation_id": remote, "operation_id": op, "accepted": true}, nil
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
			if a.Config.Get().PeerListen == "" {
				continue
			}
			var links []replyBookmark
			if a.Store.List("chat-reply", &links) != nil {
				continue
			}
			live := make(map[string]bool)
			for _, link := range links {
				live[link.ID] = true
				live[link.Node+"."+link.Pair] = true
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
				pair := link.Node + "." + link.Pair
				now := time.Now()
				if _, busy := a.chatLaunching.Load(link.ID); busy || now.Before(retries[pair].next) || now.Before(retries[link.ID].next) {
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
	p, err := a.Peers.Get(link.Node)
	if err != nil {
		return replyRetryLink
	}
	if p.Revoked || p.PairID != link.Pair {
		if a.Store.RemovePeerReply(link.ID) != nil {
			return replyRetryLink
		}
		return replyOK
	}
	var batch replyBatch
	if err := a.Peers.CallReplies(ctx, p, link.Query, &batch); err != nil {
		if peer.ReceivedResponse(err) {
			return replyRetryLink
		}
		return replyOffline
	}
	if err := a.Store.Get("peer", link.Node, &p); err != nil || p.Revoked || p.PairID != link.Pair {
		return replyRetryLink
	}
	if batch.Next < link.Query.After {
		return replyRetryLink
	}
	if !batch.Done && batch.Next == link.Query.After && (link.Query.Answered || batch.Answer == "") && len(batch.Results) == 0 {
		return replyOK
	}
	var items []conversation.ResultMessage
	save := func(id, text string) {
		msg := "@" + link.Name + "\n" + text
		if len(msg) > conversation.MaxResultBytes {
			msg = msg[:conversation.MaxResultBytes-3]
			for !utf8.ValidString(msg) {
				msg = msg[:len(msg)-1]
			}
			msg += "…"
		}
		items = append(items, conversation.ResultMessage{ID: id, Conversation: link.Conversation, Turn: link.Turn, Kind: "peer", Text: msg})
	}
	if !link.Query.Answered && batch.Answer != "" {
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
	if r.Method != "POST" || read(w, r, &q) != nil || q.After < 0 || !strings.HasPrefix(q.Operation, "agent_") {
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
	req := conversation.Request{Target: a.Chat.Target(), Action: "queue_item", Conversation: q.Conversation, Operation: q.Operation}
	response, err := a.peerConversation(ctx, p, req)
	if err != nil {
		if conversation.PublicError(err).Code == "not_found" {
			out.Answer = i18n.T(i18n.Effective(), "chat.peer.unknown")
			out.Done = true
			return out, nil
		}
		return out, err
	}
	if response.QueueItem == nil || response.QueueItem.Turn == nil {
		return out, nil
	}
	turn := response.QueueItem.Turn
	switch turn.Run {
	case "completed", "failed", "cancelled", "interrupted":
	default:
		return out, nil
	}
	if !q.Answered {
		if turn.AssistantMessage != "" {
			out.Answer, err = a.agentAnswer(ctx, p, q.Conversation, turn)
			if err != nil {
				return out, err
			}
		}
		var status string
		switch turn.Run {
		case "failed":
			status = i18n.T(i18n.Effective(), "chat.peer.failed")
		case "cancelled":
			status = i18n.T(i18n.Effective(), "chat.peer.cancelled")
		case "interrupted":
			status = i18n.T(i18n.Effective(), "chat.peer.interrupted")
		}
		if status != "" {
			out.Answer = strings.TrimSpace(status + "\n" + out.Answer)
		} else if out.Answer == "" {
			out.Answer = i18n.T(i18n.Effective(), "chat.peer.no_answer")
		}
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

func (a *App) agentAnswer(ctx context.Context, p model.Peer, id string, turn *conversation.Turn) (string, error) {
	req := conversation.Request{Action: "message", Target: a.Chat.Target(), Conversation: id, Message: turn.AssistantMessage}
	full, err := a.peerConversation(ctx, p, req)
	if err == nil && full.Fragment != nil && full.Fragment.Message == turn.AssistantMessage {
		text := strings.TrimSpace(full.Fragment.Text)
		if full.Fragment.HasMore {
			text += "…"
		}
		return text, nil
	}
	// Older or oversized messages can still have a usable history preview.
	// Missing pages never turn into a successful empty answer.
	req = conversation.Request{Action: "history", Target: a.Chat.Target(), Conversation: id}
	for range 8 {
		result, err := a.peerConversation(ctx, p, req)
		if err != nil {
			return "", err
		}
		if result.Page == nil || result.Page.Reset {
			break
		}
		for _, m := range result.Page.Messages {
			if m.Role != "assistant" || m.ID != turn.AssistantMessage {
				continue
			}
			var texts []string
			for _, b := range m.Blocks {
				if b.Type != "text" {
					continue
				}
				text := b.Text
				if m.Truncated || b.Truncated {
					message := b.ID
					if message == "" {
						message = m.ID
					}
					full, e := a.peerConversation(ctx, p, conversation.Request{Action: "message", Target: a.Chat.Target(), Conversation: id, Message: message})
					if e == nil && full.Fragment != nil && full.Fragment.Message == message {
						text = full.Fragment.Text
						if full.Fragment.HasMore {
							text += "…"
						}
					} else {
						text += "…"
					}
				}
				texts = append(texts, text)
			}
			return strings.TrimSpace(strings.Join(texts, "\n")), nil
		}
		if !result.Page.HasMore || result.Page.Next <= req.Offset {
			break
		}
		req.Offset, req.Cursor = result.Page.Next, result.Page.Cursor
	}
	return "", conversation.FailKey("unavailable", "err.conv.wire.unavailable")
}
