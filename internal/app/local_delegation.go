package app

import (
	"context"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/peer"
	"github.com/jackgan90/Asterhand/internal/platform/textcodec"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

func sanitizeDisplaySegment(s string, maxBytes int) string {
	var b strings.Builder
	b.Grow(min(len(s), maxBytes))
	for _, r := range s {
		if unicode.IsControl(r) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F || r == 0x061C {
			continue
		}
		if maxBytes > 0 && b.Len()+utf8.RuneLen(r) > maxBytes {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// formatRoleNodeHeader formats a reply attribution header in the unified
// "@角色名(节点名)" style shared across local and remote delegation mirrors.
func formatRoleNodeHeader(roleName, roleID, nodeName string) string {
	rn := sanitizeDisplaySegment(roleName, 120)
	if rn == "" {
		if roleID == "" || roleID == config.DefaultRoleID {
			rn = i18n.T(i18n.Effective(), "chat.role.default_name")
		} else {
			rn = roleID
		}
	}
	nn := sanitizeDisplaySegment(nodeName, 80)
	if nn == "" {
		return "@" + rn
	}
	return "@" + rn + "(" + nn + ")"
}

// activeWireRoles projects all local active roles into the closed wire catalog
// bounded by peer.MaxInfoRolesBytes (16 KiB).
func (a *App) activeWireRoles() (wire.Roles, string) {
	c := a.Config.Get()
	active := c.ActiveRoles()
	roles := make(wire.Roles, 0, len(active))
	for _, r := range active {
		if len(roles) >= peer.MaxInfoRoles {
			break
		}
		name := sanitizeDisplaySegment(r.Name, 120)
		if r.ID == config.DefaultRoleID && r.NameDefault {
			name = ""
		}
		roles = append(roles, wire.RoleChoice{
			Role:        r.ID,
			Name:        name,
			Description: sanitizeDisplaySegment(r.Description, 240),
			Default:     r.ID == config.DefaultRoleID,
		})
	}
	if len(roles) == 0 {
		roles = wire.PublishedRoles()
	}
	if raw, err := json.Marshal(roles); err != nil || len(raw) > peer.MaxInfoRolesBytes {
		for i := range roles {
			roles[i].Description = ""
		}
	}
	return roles, model.Hash(roles)[:16]
}

// archivedLocalWireRoles returns archived local roles for read-only history
// discovery (never entering active @ / new-chat pickers).
func (a *App) archivedLocalWireRoles() wire.Roles {
	c := a.Config.Get()
	var archived wire.Roles
	for _, r := range c.Roles {
		if !r.Archived || r.ID == config.DefaultRoleID {
			continue
		}
		archived = append(archived, wire.RoleChoice{
			Role: r.ID,
			Name: sanitizeDisplaySegment(r.Name, 120),
		})
	}
	return archived
}

// localRoleSyncAlerts returns lightweight plain-text metadata drift alerts for
// local roles so Quick-Input can display a non-intrusive drift banner.
func (a *App) localRoleSyncAlerts() []wire.RoleSyncAlert {
	if a.roleSync == nil {
		return nil
	}
	c := a.Config.Get()
	locale := i18n.Effective()
	var alerts []wire.RoleSyncAlert
	for _, r := range c.Roles {
		if r.Archived {
			continue
		}
		rec, ok := a.roleSync.GetSyncRecord(r.ID)
		if !ok {
			continue
		}
		switch string(rec.Status) {
		case "backend_changed", "conflict", "unparseable":
			backendName := ""
			if rec.ObservedBackend.Kind == "literal" {
				backendName = sanitizeDisplaySegment(rec.ObservedBackend.Value, 120)
			}
			alerts = append(alerts, wire.RoleSyncAlert{
				RoleID:      r.ID,
				RoleName:    sanitizeDisplaySegment(config.EffectiveRoleDisplayName(r, locale), 120),
				Status:      string(rec.Status),
				BackendName: backendName,
			})
		}
	}
	return alerts
}

func (a *App) cachedPeerRoles(p model.Peer) wire.Roles {
	if observed, ok := a.Peers.CachedInfo(p); ok && len(observed.Info.Roles) > 0 {
		return append(wire.Roles(nil), observed.Info.Roles...)
	}
	return wire.PublishedRoles()
}

func (a *App) cachedPeerHistoryRoles(p model.Peer) wire.Roles {
	if observed, ok := a.Peers.CachedInfo(p); ok && len(observed.Info.HistoryRoles) > 0 {
		return append(wire.Roles(nil), observed.Info.HistoryRoles...)
	}
	return nil
}

// peerArchivedHistoryRoles returns archived non-default roles on this node for
// which the authenticated peer p actually owns at least one historical
// conversation, allowing p to rediscover read-only history after archiving
// without disclosing unrelated archived roles.
func (a *App) peerArchivedHistoryRoles(p model.Peer) wire.Roles {
	if a.Store == nil || p.Revoked || p.PairID == "" || !p.Chat {
		return nil
	}
	source := p.ID + "." + p.PairID
	owners, err := a.Store.ChatOwners(nil)
	if err != nil || len(owners) == 0 {
		return nil
	}
	c := a.Config.Get()
	archivedByID := make(map[string]config.RoleConfig)
	for _, r := range c.Roles {
		if r.Archived && r.ID != config.DefaultRoleID {
			archivedByID[r.ID] = r
		}
	}
	if len(archivedByID) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	for convID, owner := range owners {
		if owner != source || convID == "" {
			continue
		}
		if roleID, ok := a.conversationRoleID(convID); ok {
			if _, archived := archivedByID[roleID]; archived {
				seen[roleID] = true
			}
		}
	}
	var out wire.Roles
	for _, r := range c.Roles {
		if !seen[r.ID] {
			continue
		}
		name := sanitizeDisplaySegment(r.Name, 120)
		if name == "" {
			name = r.ID
		}
		candidate := append(out, wire.RoleChoice{Role: r.ID, Name: name})
		if raw, err := json.Marshal(candidate); err != nil || len(raw) > peer.MaxInfoHistoryRolesBytes {
			break
		}
		out = candidate
		if len(out) >= peer.MaxInfoHistoryRoles {
			break
		}
	}
	return out
}

func (a *App) conversationRoleID(conversationID string) (string, bool) {
	if conversationID == "" || a.Store == nil {
		return "", false
	}
	var meta struct {
		Conversation struct {
			Target struct {
				Role string `json:"role_id"`
			} `json:"target"`
		} `json:"conversation"`
		Target struct {
			Role string `json:"role_id"`
		} `json:"target"`
	}
	if err := a.Store.Get("chat-conversation", conversationID, &meta); err != nil {
		return "", false
	}
	roleID := meta.Conversation.Target.Role
	if roleID == "" {
		roleID = meta.Target.Role
	}
	if roleID == "" {
		roleID = conversation.DefaultRole
	}
	return roleID, true
}

func (a *App) localRoleDisplayName(roleID string) string {
	c := a.Config.Get()
	if role, ok := c.Role(roleID); ok {
		if role.ID == config.DefaultRoleID && role.NameDefault {
			return ""
		}
		return role.Name
	}
	return ""
}

func (a *App) peerRoleDisplayName(p model.Peer, roleID string) string {
	for _, r := range a.cachedPeerRoles(p) {
		if r.Role == roleID {
			return r.Name
		}
	}
	return ""
}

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
			Action:          "prepare",
			Target:          target,
			Operation:       prepareOp,
			AuthSource:      req.Source,
			AuthGrant:       req.Grant,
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
		Action:          "enqueue",
		Target:          target,
		Conversation:    remoteConv,
		Operation:       op,
		Text:            body,
		AuthSource:      req.Source,
		AuthGrant:       req.Grant,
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

func (a *App) fetchLocalReplies(ctx context.Context, link replyBookmark) replyOutcome {
	destRole := link.destRole()
	q := link.Query
	q.RoleID = destRole
	batch, err := a.localReplies(ctx, q)
	if err != nil {
		return replyRetryLink
	}
	if batch.Next < link.Query.After {
		return replyRetryLink
	}
	if !batch.Done && batch.Next == link.Query.After && (link.Query.Answered || batch.Answer == "") && len(batch.Results) == 0 {
		return replyOK
	}
	nodeName := a.Config.Get().Name
	if nodeName == "" {
		nodeName = link.destNodeName()
	}
	roleName := a.localRoleDisplayName(destRole)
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
	turn := response.QueueItem.Turn
	switch turn.Run {
	case "completed", "failed", "cancelled", "interrupted":
	default:
		return out, nil
	}
	if !q.Answered {
		if turn.AssistantMessage != "" {
			out.Answer, err = a.localAgentAnswer(ctx, target, q.Conversation, turn)
			if err != nil {
				return out, err
			}
		}
		out.Answer = decorateDelegationAnswer(turn.Run, out.Answer)
	}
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

func (a *App) localAgentAnswer(ctx context.Context, target conversation.Target, id string, turn *conversation.Turn) (string, error) {
	return extractAgentAnswer(ctx, target, id, turn, func(ctx context.Context, req conversation.Request) (conversation.Response, error) {
		return a.Chat.Call(ctx, req)
	})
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
