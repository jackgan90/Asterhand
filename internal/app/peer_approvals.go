package app

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

// Only the native desktop bridge has this transport. Neither the automation
// registry nor a chat tool can ask the ordinary peer router for a decision.
type desktopChatRouter struct{ a *App }

func (router desktopChatRouter) Call(ctx context.Context, r conversation.Request) (conversation.Response, error) {
	a := router.a
	switch r.Action {
	case "pending_approvals", "approve_tool", "approval_details":
	default:
		// The desktop has a retry timer for the current selection. Keep
		// blocking reads for local CLI/MCP clients and other callers.
		r.PollStartup = r.Action == "history"
		return (chatRouter{a}).Call(ctx, r)
	}
	if err := r.Validate(); err != nil {
		return conversation.Response{}, err
	}
	if r.Target.Node == a.Chat.Target().Node {
		if r.Action == "approval_details" {
			return conversation.Response{}, deniedChat()
		}
		resp, err := a.Chat.Call(ctx, r)
		if err == nil && r.Action == "pending_approvals" && a.Config.Get().PeerListen != "" {
			resp.PendingApprovals = append(resp.PendingApprovals, a.remoteApprovalHints(ctx)...)
		}
		return resp, err
	}
	if !permittedApprovalRequest(r) || a.Config.Get().PeerListen == "" {
		return conversation.Response{}, deniedChat()
	}
	p, err := a.Peers.Get(r.Target.Node)
	if err != nil || p.Revoked || p.PairID == "" {
		return conversation.Response{}, deniedChat()
	}
	items, err := a.queryPeerApprovals(ctx, p, r)
	if r.Action == "approve_tool" {
		// A lost decision reply is ambiguous. Drop the old navigation hint
		// until a fresh authorized poll confirms the ticket is still open.
		a.inbox.discardApproval(p, r.ApprovalID)
	}
	return conversation.Response{Target: r.Target, PendingApprovals: items}, err
}

func permittedApprovalRequest(r conversation.Request) bool {
	switch r.Action {
	case "pending_approvals", "approval_details":
		return true
	case "approve_tool":
		return r.Operation != "" && (r.Decision == "allow_once" || r.Decision == "deny")
	}
	return false
}

func (a *App) remoteApprovalHints(ctx context.Context) []wire.PendingApproval {
	var peers []model.Peer
	if err := a.Store.List("peer", &peers); err != nil || len(peers) == 0 {
		return nil
	}
	if a.Input != nil && a.Input.WatchingInbox() {
		return a.inbox.hints(peers, time.Now())
	}
	// Without a tray notifier there is no background reader or wake-up.
	// Keep the explicit query available, including on a cold connection.
	ctx, cancel := context.WithTimeout(ctx, peerReadTimeout)
	defer cancel()
	// An offline peer must not block all other decisions. Keep the join
	// order stable so that keyboard focus remains on the same approval.
	results := make([][]wire.PendingApproval, len(peers))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 6)
dispatch:
	for i, p := range peers {
		if p.Revoked || p.PairID == "" {
			continue
		}
		select {
		case <-ctx.Done():
			break dispatch
		case slots <- struct{}{}:
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-slots }()
				current, err := a.Peers.Get(p.ID)
				if err == nil && !current.Revoked && current.PairID == p.PairID {
					results[i], _ = a.peerPendingApprovals(ctx, current)
				}
			}()
		}
	}
	wg.Wait()
	var items []wire.PendingApproval
	for _, list := range results {
		items = append(items, list...)
	}
	return items
}

func (a *App) peerPendingApprovals(ctx context.Context, p model.Peer) ([]wire.PendingApproval, error) {
	return a.queryPeerApprovals(ctx, p, conversation.Request{Target: wire.Target{Node: p.ID, Role: ""}, Action: "pending_approvals"})
}

func (a *App) queryPeerApprovals(ctx context.Context, p model.Peer, r conversation.Request) ([]wire.PendingApproval, error) {
	var resp wire.Response
	if err := a.Peers.CallApproval(ctx, p, r, &resp); err != nil {
		if r.Action == "approve_tool" {
			return nil, wire.FailKey("unknown", "err.peer.approval_unknown")
		}
		return nil, wire.FailKey("unavailable", "quickinput.node.offline")
	}
	var current model.Peer
	if resp.Target != r.Target || a.Store.Get("peer", p.ID, &current) != nil || current.Revoked || current.PairID != p.PairID {
		return nil, deniedChat()
	}
	if resp.Error != nil {
		return nil, resp.Error
	}
	for _, item := range resp.PendingApprovals {
		targetMatch := item.Target == r.Target
		if r.Target.Role == "" {
			targetMatch = item.Target.Node == r.Target.Node && wire.ValidRoleID(item.Target.Role)
		}
		if !targetMatch || item.SourceNode != a.Chat.Target().Node ||
			!wire.ValidID(item.Conversation) || !wire.ValidID(item.Operation) || !wire.ValidID(item.Approval) {
			return nil, deniedChat()
		}
		if r.Action == "pending_approvals" && item.Details == nil {
			continue
		}
		d := item.Details
		if r.Action != "approval_details" || item.Conversation != r.Conversation ||
			d == nil || d.ID != item.Approval || d.Status != "pending" || d.CanSession || d.CanAlways {
			return nil, deniedChat()
		}
	}
	return resp.PendingApprovals, nil
}

func (a *App) receivePeerApproval(w http.ResponseWriter, req *http.Request, p model.Peer) {
	if req.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var r conversation.Request
	if err := read(w, req, &r); err != nil {
		a.fail(w, req, http.StatusBadRequest, err)
		return
	}
	resp := wire.Response{Target: r.Target}
	if resp.Target.Node == "" {
		resp.Target = a.Chat.Target()
	}
	if r.Validate() != nil || r.Target.Node != a.Chat.Target().Node || !permittedApprovalRequest(r) || a.Config.Get().PeerListen == "" {
		resp.Error = wire.PublicError(deniedChat())
	} else if r.Action != "pending_approvals" || p.Approve && p.Chat && p.Execute {
		err := a.Peers.WithApprovalAccess(p, func(current model.Peer) error {
			r.Source = current.ID + "." + current.PairID
			r.Grant = current.ExecutionGrant()
			var err error
			resp.PendingApprovals, err = a.Chat.ReviewPeerApprovals(r, current.Revision, func(id string) bool {
				return a.ownsPeerConversation(r.Source, id)
			})
			return err
		})
		if err != nil {
			resp.Error = wire.PublicError(err)
		} else if r.Action == "approve_tool" && a.Input != nil {
			a.Input.ChatChanged(r.Conversation)
		}
	}
	send(w, http.StatusOK, resp)
}
