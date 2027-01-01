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
	if r.Method == http.MethodPost {
		var input peerAccessInput
		if err := read(w, r, &input); err != nil {
			a.fail(w, r, http.StatusBadRequest, err)
			return
		}
		result, status, err := a.updatePeerAccess(input)
		if err != nil {
			a.fail(w, r, status, err)
			return
		}
		send(w, status, result)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	result, err := a.peersSnapshot(r.Context(), r.URL.Query().Get("cached") == "1", a.requestLocale(r))
	if err != nil {
		a.fail(w, r, http.StatusInternalServerError, err)
		return
	}
	send(w, http.StatusOK, result)
}

type peerAccessInput struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
	Chat     bool   `json:"allow_chat"`
	Execute  bool   `json:"allow_execute"`
	Approve  bool   `json:"allow_approve"`
}

func (a *App) updatePeerAccess(input peerAccessInput) (any, int, error) {
	access := peer.Access{Chat: input.Chat, Execute: input.Execute, Approve: input.Approve}
	if err := a.Peers.SetPermissions(input.ID, input.Revision, access); err != nil {
		return nil, http.StatusConflict, err
	}

	current, err := a.Peers.Get(input.ID)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	return map[string]any{"saved": true, "revision": current.Revision, "allow_chat": current.Chat, "allow_execute": current.Execute, "allow_approve": current.Approve}, http.StatusOK, nil
}

func (a *App) peersSnapshot(ctx context.Context, cachedOnly bool, reqLocale string) (any, error) {
	peers, err := a.Peers.List()
	if err != nil {
		return nil, err
	}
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
		case <-ctx.Done():
			wg.Wait()
			return nil, ctx.Err()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			ctx, cancel := context.WithTimeout(ctx, peerReadTimeout)
			observed, err := a.Peers.Refresh(ctx, p.ID)
			cancel()
			if err == nil {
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
	return result, nil
}

func (a *App) peerAccessChanged(previous model.Peer, access peer.Access) {
	source := previous.ID + "." + previous.PairID
	if a.chatRuntime != nil && (!access.Chat || !access.Execute) {
		a.chatRuntime.InvalidatePeerApprovals(source, previous.ExecutionGrant())
	}
	if !access.Chat {
		if a.Chat != nil {
			a.Chat.RevokePeer(source)
		}
		a.clearPeerMedia(previous)
	}
	if a.Input != nil {
		a.Input.ChatChanged("")
	}
}
