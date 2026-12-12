package app

import (
	"context"
	"maps"
	"net/http"
	"sync"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
)

func (a *App) inviteAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	if status, err := a.checkPeerListenerReady(); err != nil {
		a.fail(w, r, status, err)
		return
	}
	code, err := a.Peers.Invite()
	if err != nil {
		a.fail(w, r, 400, err)
		return
	}
	send(w, 200, map[string]string{"code": code})
}

func (a *App) pairAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	if status, err := a.checkPeerListenerReady(); err != nil {
		a.fail(w, r, status, err)
		return
	}
	var input struct {
		Code string `json:"code"`
	}
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, 400, err)
		return
	}
	p, err := a.Peers.Pair(r.Context(), input.Code)
	if err != nil {
		a.fail(w, r, 400, err)
		return
	}
	a.requestPeerSync()
	send(w, 200, map[string]string{"id": p.ID, "name": p.Name})
}

func localizePeerInfo(locale string, info map[string]any) map[string]any {
	if info == nil {
		return nil
	}
	out := maps.Clone(info)
	if warnKey, ok := out["network_warning_key"].(string); ok && warnKey != "" {
		fallback, _ := out["network_warning"].(string)
		out["network_warning"] = i18n.LocalizeMessage(locale, warnKey, nil, fallback)
	}
	if caps, ok := out["capabilities"].(map[string]any); ok {
		capsCopy := maps.Clone(caps)
		for _, field := range []string{"chat", "model_tasks"} {
			entry, ok := capsCopy[field].(map[string]any)
			if !ok {
				continue
			}
			entryCopy := maps.Clone(entry)
			if msgKey, ok := entryCopy["message_key"].(string); ok && msgKey != "" {
				var args map[string]string
				if rawArgs, ok := entryCopy["message_args"].(map[string]any); ok {
					args = make(map[string]string, len(rawArgs))
					for k, v := range rawArgs {
						if s, ok := v.(string); ok {
							args[k] = s
						}
					}
				}
				fallback, _ := entryCopy["detail"].(string)
				entryCopy["detail"] = i18n.LocalizeMessage(locale, msgKey, args, fallback)
			}
			capsCopy[field] = entryCopy
		}
		out["capabilities"] = capsCopy
	}
	return out
}

func (a *App) peersAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method == "DELETE" {
		var input struct {
			ID string `json:"id"`
		}
		if err := read(w, r, &input); err != nil {
			a.fail(w, r, 400, err)
			return
		}
		var p model.Peer
		if err := a.Store.Get("peer", input.ID, &p); err != nil {
			a.fail(w, r, 404, err)
			return
		}
		p.Revoked = true
		if err := a.Store.Put("peer", p.ID, p); err != nil {
			a.fail(w, r, 500, err)
			return
		}
		send(w, 200, map[string]bool{"revoked": true})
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
	result := make([]map[string]any, len(peers))
	var wg sync.WaitGroup
	for idx, p := range peers {
		idx, p := idx, p
		row := map[string]any{"id": p.ID, "name": p.Name, "endpoint": p.Endpoint, "revoked": p.Revoked, "online": false}
		result[idx] = row
		if p.Revoked {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			var cached struct {
				Info    map[string]any `json:"info"`
				Checked string         `json:"checked"`
			}
			if a.Store.Get("peer-info", p.ID, &cached) == nil {
				row["info"] = localizePeerInfo(reqLocale, cached.Info)
				row["checked"] = cached.Checked
			}
			ctx, cancel := context.WithTimeout(r.Context(), peerProbeTimeout)
			info, err := a.Peers.Refresh(ctx, p.ID, "")
			cancel()
			if err == nil {
				row["name"], row["endpoint"] = info["name"], info["endpoint"]
				row["online"] = true
				row["info"] = localizePeerInfo(reqLocale, info)
				row["checked"] = model.Now()
				cached.Info = info
				cached.Checked = row["checked"].(string)
				a.Store.Put("peer-info", p.ID, cached)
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
