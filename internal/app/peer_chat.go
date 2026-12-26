package app

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/prompt"
)

type chatRouter struct{ a *App }

func deniedChat() error { return conversation.FailKey("forbidden", "err.peer.chat_denied") }

func localImageOwner(roleID string) string {
	if roleID == "" || roleID == conversation.DefaultRole {
		return ""
	}
	return "local-role:" + roleID
}

// fitLocalDirectoryFrame keeps aggregated multi-node local directory responses safely
// inside Quick-Input's 128 KiB IPC frame limit by progressively shedding optional
// descriptions and shortening display names BEFORE ever trimming target entries,
// preserving all active and archived history target IDs across large directories.
func fitLocalDirectoryFrame(resp *conversation.Response) {
	const maxLocalDirectoryBytes = 96 * 1024
	if resp == nil {
		return
	}
	sizeOf := func() int {
		raw, err := json.Marshal(resp)
		if err != nil {
			return maxLocalDirectoryBytes + 1
		}
		return len(raw)
	}
	if sizeOf() <= maxLocalDirectoryBytes {
		return
	}
	if resp.FormerSources != nil {
		// Preserve every conversation. The UI can still discover senders
		// from each page when the optional directory would overflow IPC.
		resp.FormerSources = nil
		return
	}
	// Stage 1: drop optional descriptions and redundant node names already carried in Nodes.
	knownNodes := make(map[string]bool, len(resp.Nodes))
	for i := range resp.Nodes {
		knownNodes[resp.Nodes[i].Node] = true
		for j := range resp.Nodes[i].Roles {
			resp.Nodes[i].Roles[j].Description = ""
		}
	}
	for i := range resp.HistoryTargets {
		if knownNodes[resp.HistoryTargets[i].Node] {
			resp.HistoryTargets[i].Name = ""
		}
		for j := range resp.HistoryTargets[i].Roles {
			resp.HistoryTargets[i].Roles[j].Description = ""
		}
	}
	if sizeOf() <= maxLocalDirectoryBytes {
		return
	}
	// Stage 2-3: progressively shorten display names while keeping every active & archived role ID.
	for _, lim := range []struct{ nodeBytes, roleBytes int }{{48, 32}, {24, 16}} {
		for i := range resp.Nodes {
			resp.Nodes[i].Name = sanitizeDisplaySegment(resp.Nodes[i].Name, lim.nodeBytes)
			for j := range resp.Nodes[i].Roles {
				resp.Nodes[i].Roles[j].Name = sanitizeDisplaySegment(resp.Nodes[i].Roles[j].Name, lim.roleBytes)
			}
		}
		for i := range resp.HistoryTargets {
			if resp.HistoryTargets[i].Name != "" {
				resp.HistoryTargets[i].Name = sanitizeDisplaySegment(resp.HistoryTargets[i].Name, lim.nodeBytes)
			}
			for j := range resp.HistoryTargets[i].Roles {
				resp.HistoryTargets[i].Roles[j].Name = sanitizeDisplaySegment(resp.HistoryTargets[i].Roles[j].Name, lim.roleBytes)
			}
		}
		if sizeOf() <= maxLocalDirectoryBytes {
			return
		}
	}
	// Stage 4: omit HistoryTargets role names (UI falls back to role_id) and tighten active names.
	for i := range resp.HistoryTargets {
		for j := range resp.HistoryTargets[i].Roles {
			resp.HistoryTargets[i].Roles[j].Name = ""
		}
	}
	for i := range resp.Nodes {
		resp.Nodes[i].Name = sanitizeDisplaySegment(resp.Nodes[i].Name, 16)
		for j := range resp.Nodes[i].Roles {
			resp.Nodes[i].Roles[j].Name = sanitizeDisplaySegment(resp.Nodes[i].Roles[j].Name, 12)
		}
	}
	if sizeOf() <= maxLocalDirectoryBytes {
		return
	}
	// Stage 5: absolute IPC frame safety fuse for pathological >2000-role payloads.
	for len(resp.HistoryTargets) > 0 && sizeOf() > maxLocalDirectoryBytes {
		last := &resp.HistoryTargets[len(resp.HistoryTargets)-1]
		if len(last.Roles) > 1 {
			last.Roles = last.Roles[:len(last.Roles)-1]
		} else {
			resp.HistoryTargets = resp.HistoryTargets[:len(resp.HistoryTargets)-1]
		}
	}
}

func (router chatRouter) Call(ctx context.Context, r conversation.Request) (conversation.Response, error) {
	a := router.a
	var resp conversation.Response
	if err := r.Validate(); err != nil {
		return resp, err
	}
	scope := r.DesktopScope
	r.DesktopScope = nil
	if scope != nil && (r.Target.Node == a.Chat.Target().Node) != (*scope == "") {
		return resp, deniedChat()
	}
	if r.ImageAppend != nil {
		return a.Chat.AppendDesktopImage(ctx, r, func() (string, error) {
			return a.desktopImageOwner(ctx, r)
		})
	}
	if r.Action == "peer_hello" {
		a.peerMedia.resetReads()
	}
	if r.Action == "hello" || r.Target.Node == a.Chat.Target().Node {
		if r.Source == "" && r.ImageOwner == "" && r.Target.Node == a.Chat.Target().Node {
			r.ImageOwner = localImageOwner(r.Target.Role)
		}
		if r.Action == "peer_hello" && r.RememberRole && r.Source == "" && wire.ValidRoleID(r.Target.Role) {
			_ = a.SetLastLocalRoleID(r.Target.Role)
		}
		result, err := a.Chat.Call(ctx, r)
		if r.Action == "hello" || (r.Action == "peer_hello" && r.Source == "") {
			if r.Action == "hello" {
				a.refreshLocalRoleSyncReadOnly(ctx)
			} else {
				a.refreshSingleLocalRoleSyncReadOnly(ctx, r.Target.Role)
			}
			result.LastLocalRole = a.LastLocalRoleID()
			result.RoleSyncAlerts = a.localRoleSyncAlerts()
		}
		if r.Action == "hello" {
			c := a.Config.Get()
			localRoles, _ := a.activeWireRoles()
			result.Nodes = []wire.NodeChoice{{Node: c.NodeID, Name: c.Name, Roles: compactNodeRoles(localRoles, 120)}}
			if archived := a.archivedLocalWireRoles(); len(archived) > 0 {
				result.HistoryTargets = []wire.NodeChoice{{Node: c.NodeID, Name: c.Name, Roles: archived}}
			}
			var peers []model.Peer
			if c.PeerListen != "" && a.Store.List("peer", &peers) == nil {
				for _, p := range peers {
					if !p.Revoked && p.PairID != "" {
						result.Nodes = append(result.Nodes, wire.NodeChoice{
							Node: p.ID, Name: p.Name, Roles: compactNodeRoles(a.cachedPeerRoles(p), 120),
							HistoryScope: model.Digest([]byte(p.PairID))[:16],
						})
						if hr := a.cachedPeerHistoryRoles(p); len(hr) > 0 {
							result.HistoryTargets = append(result.HistoryTargets, wire.NodeChoice{Node: p.ID, Name: p.Name, Roles: hr})
						}
					}
				}
			}
		}
		if r.Action == "hello" || len(result.FormerSources) != 0 {
			fitLocalDirectoryFrame(&result)
		}
		return result, err
	}
	resp.Target = r.Target
	if a.Config.Get().PeerListen == "" {
		return resp, conversation.FailKey("forbidden", "err.app.peer_listen_disabled")
	}
	localTransfer := r.Action == "file_sync" || r.Action == "file_cancel"
	if !peerAction(r) && !outgoingImageDraft(r) && !localTransfer {
		return resp, deniedChat()
	}
	p, err := a.Peers.Get(r.Target.Node)
	if err != nil || p.Revoked || p.PairID == "" || scope != nil && *scope != model.Digest([]byte(p.PairID))[:16] {
		return resp, deniedChat()
	}
	if outgoingImageDraft(r) {
		return a.editPeerDraft(ctx, p, r)
	}
	if localTransfer {
		return a.syncPeerFile(ctx, p, r)
	}
	if r.Action == "file_read" || r.Action == "image_read" && r.Transfer.Variant != "pixel" {
		return a.readPeerImage(ctx, p, r)
	}
	if r.Action == "enqueue" && len(r.ImageIDs) > 0 {
		return a.sendPeerImages(ctx, p, r)
	}
	return a.callPeerChat(ctx, p, r)
}

func (a *App) callPeerChat(ctx context.Context, p model.Peer, r conversation.Request) (conversation.Response, error) {
	var resp conversation.Response
	if err := a.Peers.CallChat(ctx, p, r, &resp); err != nil {
		return conversation.Response{Target: r.Target}, conversation.FailKey("unavailable", "quickinput.node.offline")
	}
	var current model.Peer
	if resp.Target != r.Target || a.Store.Get("peer", p.ID, &current) != nil || current.Revoked || current.PairID != p.PairID {
		return conversation.Response{Target: r.Target}, deniedChat()
	}
	// Only the local service can provide a choice of destinations.
	resp.Nodes = nil
	resp.HistoryTargets = nil
	resp.FormerSources = nil
	resp.LastLocalRole = ""
	resp.RoleSyncAlerts = nil
	resp.PendingApprovals = nil
	if r.Action != "inbox" {
		resp.Inbox = nil
	} else if resp.Inbox != nil {
		summary := resp.Inbox
		if summary.UnreadCount < 0 || (summary.Latest == nil) != (summary.UnreadCount == 0) {
			return conversation.Response{Target: r.Target}, deniedChat()
		}
		if latest := summary.Latest; latest != nil {
			targetMatch := latest.Target == r.Target
			if r.Target.Role == "" {
				targetMatch = latest.Target.Node == r.Target.Node && wire.ValidRoleID(latest.Target.Role)
			}
			if !targetMatch || !conversation.ValidID(latest.ID) || latest.ActivitySeq <= 0 || !latest.Unread {
				return conversation.Response{Target: r.Target}, deniedChat()
			}
		}
	}
	a.observePeerImageReceipts(p, &resp)
	resp.DraftImages, resp.DraftQuality, resp.GenerationEnabled = nil, "", false
	if r.Action == "peer_hello" {
		resp.DraftImages, resp.DraftQuality = a.Chat.DraftForSlot(outgoingImageOwner(p, r.Target.Role, ""), r.RestoreSlot)
	}
	if r.Action != "image_read" && r.Action != "file_read" {
		resp.Media = nil
	}
	// Older peers can send empty assistant rows. Never render a peer's
	// approval controls, even if it uses a different display policy.
	filterPeerDisplay(&resp)
	if resp.Error != nil {
		return resp, resp.Error
	}
	return resp, nil
}

func peerAction(r conversation.Request) bool {
	if r.ImageAppend != nil || r.JoinShared || r.RelationNode != "" || r.Membership != "" || r.RememberRole {
		return false
	}
	if r.ImagePrompt != "" || (len(r.ImageIDs) != 0 || r.Quality != "") && r.Action != "enqueue" ||
		r.Transfer != nil && r.Action != "image_read" && r.Action != "file_read" {
		return false
	}
	switch r.Action {
	case "image_read", "file_read":
		return conversation.ValidID(r.Conversation) && r.Transfer != nil
	case "peer_hello", "list", "inbox", "mark_read", "connect", "connection", "prepare", "enqueue", "history", "select", "queue", "queue_item", "message", "reconcile", "results":
		return true
	case "cancel":
		return r.Operation != ""
	}
	return false
}

func (a *App) checkChatTurn(source, grant string) (bool, bool) {
	id, pair, ok := strings.Cut(source, ".")
	var p model.Peer
	if !ok || pair == "" || a.Config.Get().PeerListen == "" || a.Store.Get("peer", id, &p) != nil || p.PairID != pair || p.Revoked || !p.Chat {
		return false, false
	}
	return true, grant != "" && p.ExecutionGrant() == grant && p.Execute
}

func (a *App) receiveChat(w http.ResponseWriter, r *http.Request, p model.Peer) {
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	var request conversation.Request
	if err := read(w, r, &request); err != nil {
		a.fail(w, r, 400, err)
		return
	}
	resp, err := a.peerConversation(r.Context(), p, request)
	if request.Target.Node != "" {
		resp.Target = request.Target
	} else {
		resp.Target = a.Chat.Target()
	}
	if err != nil {
		resp.Error = conversation.PublicError(err)
	}
	send(w, 200, resp)
}

func (a *App) peerConversation(ctx context.Context, p model.Peer, r conversation.Request) (conversation.Response, error) {
	var empty conversation.Response
	if err := r.Validate(); err != nil {
		return empty, err
	}
	if !peerAction(r) || r.Target.Node != a.Chat.Target().Node || !p.Chat || p.Revoked || p.PairID == "" {
		return empty, deniedChat()
	}
	source := p.ID + "." + p.PairID
	if p.Execute {
		r.Grant = p.ExecutionGrant()
		if p.Approve {
			r.ApprovalRevision = p.Revision
		}
	}
	if ok, _ := a.checkChatTurn(source, r.Grant); !ok {
		return empty, deniedChat()
	}
	r.Source = source
	owns := func(id string) bool {
		return a.ownsPeerConversation(source, id)
	}
	switch r.Action {
	case "peer_hello":
	case "prepare":
		// Scope idempotent creation to this pairing, including re-pairs of the same device.
		r.Operation = model.Hash([]string{source, r.Operation})[:32]
		id := conversation.ConversationID(r.Target, r.Operation)
		if err := a.Store.Put("chat-peer-owner", id, source); err != nil {
			return empty, err
		}
	case "list":
		ids, e := a.Store.ConversationIDsForPeer(source)
		if e != nil {
			return empty, e
		}
		owns = func(id string) bool { return ids[id] }
		r.Include = owns
	default:
		if r.Conversation != "" && !owns(r.Conversation) {
			return empty, deniedChat()
		}
	}
	if r.Action == "image_read" || r.Action == "file_read" || len(r.ImageIDs) > 0 {
		r.ImageOwner = incomingImageOwner(source, r.Conversation)
	}
	resp, err := a.Chat.Call(ctx, r)
	if ok, _ := a.checkChatTurn(source, r.Grant); !ok {
		return empty, deniedChat()
	}
	filterPeerChat(&resp, owns)
	return resp, err
}

func filterPeerChat(resp *conversation.Response, owns func(string) bool) {
	resp.PendingApprovals = nil
	resp.Nodes = nil
	resp.HistoryTargets = nil
	resp.FormerSources = nil
	resp.LastLocalRole = ""
	resp.RoleSyncAlerts = nil
	resp.Prompt = prompt.Application{}
	resp.ExecutionMode = ""
	resp.GenerationEnabled = false
	resp.DraftImages = nil
	resp.DraftQuality = ""
	if !owns(resp.ActiveConversation) {
		resp.ActiveConversation = ""
		resp.Busy = false
	}
	cleanTurn := func(t *conversation.Turn) {
		if t != nil {
			t.Prompt = prompt.Application{}
			t.Provider = ""
			t.Model = ""
		}
	}
	cleanTurn(resp.Turn)
	if q := resp.Queue; q != nil {
		if q.Active != nil && !owns(q.Active.Conversation) {
			q.Active = nil
		}
		cleanTurn(q.Active)
		exclude := func(item conversation.QueueItem) bool { return !owns(item.Conversation) }
		q.Entries = slices.DeleteFunc(q.Entries, exclude)
		q.Failures = slices.DeleteFunc(q.Failures, exclude)
		for _, items := range [][]conversation.QueueItem{q.Entries, q.Failures} {
			for i := range items {
				items[i].Images = nil
				cleanTurn(items[i].Turn)
			}
		}
	}
	if item := resp.QueueItem; item != nil {
		cleanTurn(item.Turn)
	}
	filterPeerDisplay(resp)
}
