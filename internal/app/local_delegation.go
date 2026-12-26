package app

import (
	"context"
	"strings"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/platform/textcodec"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

// chatLocalNodeSend implements same-node role-to-role single-hop delegation
// independent of PeerListen. Self-delegation and archived/missing targets fail.
func (a *App) chatLocalNodeSend(ctx context.Context, req workspace.PlatformRequest, sourceRoleID, targetRoleID, remoteConv, op, body string) (any, error) {
	if sourceRoleID == targetRoleID {
		return nil, platformError("invalid_request")
	}
	state := a.LookupRoleState(targetRoleID)
	if !state.Exists || state.Archived || state.Deleting {
		return nil, platformError("not_found")
	}
	localNode := a.Chat.Target().Node
	nodeName := a.Config.Get().Name
	destRoleName := a.localRoleDisplayName(targetRoleID)
	target := conversation.Target{Node: localNode, Role: targetRoleID}

	if remoteConv == "" {
		prepareOp := model.Hash([]string{"local-delegation-create", localNode, targetRoleID, op})[:32]
		prepared, err := a.Chat.Call(ctx, conversation.Request{
			CallContext: conversation.CallContext{
				AuthSource: req.Source,
				AuthGrant:  req.Grant,
			},
			Action:          "prepare",
			Target:          target,
			Operation:       prepareOp,
			DelegationDepth: 1,
			SourceRole:      sourceRoleID,
			DelegationID:    req.Conversation,
		})
		if err != nil {
			return nil, err
		}
		if prepared.Conversation == nil || !conversation.ValidID(prepared.Conversation.ID) || prepared.Conversation.Target != target {
			return nil, platformError("platform_failure")
		}
		remoteConv = prepared.Conversation.ID
	}

	link := replyBookmark{
		ID:                  op,
		Node:                localNode,
		Name:                nodeName,
		Conversation:        req.Conversation,
		Turn:                req.Turn,
		TransportKind:       "local",
		SourceRoleID:        sourceRoleID,
		DestinationNodeID:   localNode,
		DestinationRoleID:   targetRoleID,
		DestinationRoleName: destRoleName,
		DestinationNodeName: nodeName,
		Query: replyQuery{
			RoleID:       targetRoleID,
			Conversation: remoteConv,
			Operation:    op,
		},
	}
	if err := a.Store.AddPeerReply(req.Conversation, op, link); err != nil {
		return nil, err
	}
	message := conversation.Request{
		CallContext: conversation.CallContext{
			AuthSource: req.Source,
			AuthGrant:  req.Grant,
		},
		Action:          "enqueue",
		Target:          target,
		Conversation:    remoteConv,
		Operation:       op,
		Text:            body,
		DelegationDepth: 1,
		SourceRole:      sourceRoleID,
		DelegationID:    req.Conversation,
	}
	reply, err := a.Chat.Call(ctx, message)
	if err != nil {
		if code := conversation.PublicError(err).Code; code != "unknown" && code != "unavailable" {
			_ = a.Store.RemovePeerReply(op)
		}
		return nil, err
	}
	if reply.Turn == nil || reply.Turn.Operation != op || reply.Turn.Conversation != remoteConv {
		return nil, conversation.FailKey("unknown", "err.conv.wire.unavailable")
	}
	return map[string]any{
		"target_node_id":  localNode,
		"role_id":         targetRoleID,
		"conversation_id": remoteConv,
		"operation_id":    op,
		"accepted":        true,
	}, nil
}

// commitDelegationReplyBatch validates and persists a fetched reply batch into
// the caller's conversation result stream (shared by local and peer delegation
// while callers retain their own transport, PairID, revocation, and offline checks).
func (a *App) commitDelegationReplyBatch(link replyBookmark, batch replyBatch, nodeName, roleName string) replyOutcome {
	if batch.Next < link.Query.After {
		return replyRetryLink
	}
	if !batch.Done && batch.Next == link.Query.After && (link.Query.Answered || batch.Answer == "") && len(batch.Results) == 0 {
		return replyOK
	}
	header := formatRoleNodeHeader(roleName, link.destRole(), nodeName)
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

// collectDelegationReplyBatch extracts the terminal assistant answer and any
// new background results for a delegated turn after the caller has authorized
// and fetched the queue item.
func (a *App) collectDelegationReplyBatch(
	ctx context.Context,
	target conversation.Target,
	q replyQuery,
	turn *conversation.Turn,
	call func(context.Context, conversation.Request) (conversation.Response, error),
) (replyBatch, error) {
	out := replyBatch{Next: q.After}
	switch turn.Run {
	case "completed", "failed", "cancelled", "interrupted":
	default:
		return out, nil
	}
	if !q.Answered {
		if turn.AssistantMessage != "" {
			var err error
			out.Answer, err = extractAgentAnswer(ctx, target, q.Conversation, turn, call)
			if err != nil {
				return out, err
			}
		}
		out.Answer = decorateDelegationAnswer(turn.Run, out.Answer)
	}
	// Snapshot references first. A completed action appends its reply before
	// removing its reference, so it cannot fall between these two reads.
	var active []chatWork
	if err := a.Store.List(store.BucketChatWatch, &active); err != nil {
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

func (a *App) fetchLocalReplies(ctx context.Context, link replyBookmark) replyOutcome {
	destRole := link.destRole()
	q := link.Query
	q.RoleID = destRole
	batch, err := a.localReplies(ctx, q)
	if err != nil {
		return replyRetryLink
	}
	nodeName := a.Config.Get().Name
	if nodeName == "" {
		nodeName = link.destNodeName()
	}
	roleName := a.localRoleDisplayName(destRole)
	if roleName == "" {
		roleName = link.DestinationRoleName
	}
	return a.commitDelegationReplyBatch(link, batch, nodeName, roleName)
}

func (a *App) localReplies(ctx context.Context, q replyQuery) (replyBatch, error) {
	out := replyBatch{Next: q.After}
	roleID := q.RoleID
	if roleID == "" {
		roleID = conversation.DefaultRole
	}
	target := conversation.Target{Node: a.Chat.Target().Node, Role: roleID}
	response, err := a.Chat.Call(ctx, conversation.Request{
		Target:       target,
		Action:       "queue_item",
		Conversation: q.Conversation,
		Operation:    q.Operation,
	})
	if err != nil {
		code := conversation.PublicError(err).Code
		if code == "not_found" || code == "role_deleted" || code == "wrong_target" {
			if code == "role_deleted" {
				out.Answer = i18n.T(i18n.Effective(), "chat.peer.cancelled")
			} else {
				out.Answer = i18n.T(i18n.Effective(), "chat.peer.unknown")
			}
			out.Done = true
			return out, nil
		}
		return out, err
	}
	if response.QueueItem == nil || response.QueueItem.Turn == nil {
		return out, nil
	}
	return a.collectDelegationReplyBatch(ctx, target, q, response.QueueItem.Turn, a.Chat.Call)
}

func decorateDelegationAnswer(run, answer string) string {
	var status string
	switch run {
	case "failed":
		status = i18n.T(i18n.Effective(), "chat.peer.failed")
	case "cancelled":
		status = i18n.T(i18n.Effective(), "chat.peer.cancelled")
	case "interrupted":
		status = i18n.T(i18n.Effective(), "chat.peer.interrupted")
	}
	if status != "" {
		return strings.TrimSpace(status + "\n" + answer)
	}
	if answer == "" {
		return i18n.T(i18n.Effective(), "chat.peer.no_answer")
	}
	return answer
}

func extractAgentAnswer(ctx context.Context, target conversation.Target, id string, turn *conversation.Turn, call func(context.Context, conversation.Request) (conversation.Response, error)) (string, error) {
	full, err := call(ctx, conversation.Request{Action: "message", Target: target, Conversation: id, Message: turn.AssistantMessage})
	if err == nil && full.Fragment != nil && full.Fragment.Message == turn.AssistantMessage {
		text := strings.TrimSpace(full.Fragment.Text)
		if full.Fragment.HasMore {
			text += "…"
		}
		return text, nil
	}
	req := conversation.Request{Action: "history", Target: target, Conversation: id}
	for range 8 {
		result, err := call(ctx, req)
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
					full, e := call(ctx, conversation.Request{Action: "message", Target: target, Conversation: id, Message: message})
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
