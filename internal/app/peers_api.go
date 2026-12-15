package app

import (
	"context"
	"net/http"
	"sync"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/peer"
)

func (a *App) peersAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method == "DELETE" || r.Method == "POST" {
		var input struct {
			ID       string `json:"id"`
			Revision string `json:"revision"`
			Chat     bool   `json:"allow_chat"`
			Execute  bool   `json:"allow_execute"`
			Approve  bool   `json:"allow_approve"`
		}
		if err := read(w, r, &input); err != nil {
			a.fail(w, r, 400, err)
			return
		}
		var previous model.Peer
		if err := a.Store.Get("peer", input.ID, &previous); err != nil {
			a.fail(w, r, 409, err)
			return
		}
		access := peer.Access{Chat: input.Chat, Execute: input.Execute, Approve: input.Approve, Revoke: r.Method == "DELETE"}
		if err := a.Peers.SetPermissions(input.ID, input.Revision, access); err != nil {
			a.fail(w, r, 409, err)
			return
		}
		source := previous.ID + "." + previous.PairID
		if a.chatRuntime != nil && (!access.Chat || !access.Execute || access.Revoke) {
			a.chatRuntime.InvalidatePeerApprovals(source, previous.ExecutionGrant())
		}
		if a.Input != nil {
			a.Input.ChatChanged("")
		}
		if !input.Chat || r.Method == "DELETE" {
			if a.Chat != nil {
				a.Chat.RevokePeer(source)
			}
			a.clearPeerMedia(previous)
		}
		a.notifyRefresh()
		var current model.Peer
		if err := a.Store.Get("peer", input.ID, &current); err != nil {
			a.fail(w, r, 500, err)
			return
		}
		send(w, 200, map[string]any{"saved": true, "revision": current.Revision, "allow_chat": current.Chat, "allow_execute": current.Execute, "allow_approve": current.Approve})
		return
	}
	if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	peers, err := a.Peers.List()
	if err != nil {
		a.fail(w, r, 500, err)
		return
	}
	reqLocale := a.requestLocale(r)
	cachedOnly := r.URL.Query().Get("cached") == "1"
	result := make([]map[string]any, len(peers))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 6)
	for idx, p := range peers {
		idx, p := idx, p
		row := map[string]any{"revision": p.Revision, "allow_chat": p.Chat, "allow_execute": p.Execute, "allow_approve": p.Approve, "id": p.ID, "name": p.Name, "endpoint": p.Endpoint, "revoked": p.Revoked, "online": false}
		result[idx] = row
		if p.Revoked {
			continue
		}
		if cached, ok := a.Peers.CachedInfo(p); ok {
			row["info"], row["checked"] = cached.Info, cached.Checked
		}
		if cachedOnly || a.Config.Get().PeerListen == "" {
			if cachedOnly {
				row["cached"] = true
			}
			continue
		}
		select {
		case slots <- struct{}{}:
		case <-r.Context().Done():
			wg.Wait()
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			ctx, cancel := context.WithTimeout(r.Context(), peerReadTimeout)
			observed, err := a.Peers.Refresh(ctx, p.ID, "")
			cancel()
			if err == nil {
				row["name"], row["endpoint"] = observed.Info.Name, observed.Info.Endpoint
				row["online"] = true
				row["info"], row["checked"] = observed.Info, observed.Checked
			} else {
				msg, key, args := i18n.LocalizeError(reqLocale, err)
				row["error"] = msg
				if key != "" {
					row["error_key"] = key
				}
				if len(args) > 0 {
					row["error_args"] = args
				}
			}
		}()
	}
	wg.Wait()
	send(w, 200, result)
}
