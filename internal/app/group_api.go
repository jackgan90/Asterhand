package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/network"
	"github.com/jackgan90/Asterhand/internal/peer"
)

func (a *App) groupAPI(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if path == "/api/group" && r.Method == http.MethodGet {
		view, err := a.Peers.View()
		if err != nil {
			a.fail(w, r, http.StatusInternalServerError, err)
			return
		}
		send(w, http.StatusOK, view)
		return
	}
	if path == "/api/group" || r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	action := strings.ReplaceAll(strings.TrimPrefix(path, "/api/group/"), "/", "_")
	result, status, err := a.changeGroup(r.Context(), action, func(input *groupChange) error {
		if r.ContentLength == 0 {
			return nil
		}
		return read(w, r, input)
	})
	if err != nil {
		a.fail(w, r, status, err)
		return
	}
	send(w, status, result)
}

type groupChange struct {
	Group     string `json:"group_id"`
	Name      string `json:"name"`
	ID        string `json:"id"`
	RequestID string `json:"request_id"`
	Revision  string `json:"revision"`
	Reject    bool   `json:"reject"`
}

// Network admission precedes payload decoding on both transports. A disabled
// or restarting listener must report its own actionable status first.
func (a *App) changeGroup(ctx context.Context, action string, decode func(*groupChange) error) (any, int, error) {
	switch action {
	case "leave", "remove", "join_cancel", "rename":
	default:
		if status, err := a.checkPeerListenerReady(); err != nil {
			return nil, status, err
		}
	}
	var input groupChange
	if err := decode(&input); err != nil {
		return nil, http.StatusBadRequest, err
	}
	var err error
	var result any = map[string]bool{"saved": true}
	switch action {
	case "discover":
		result, err = a.Peers.Discover(ctx)
	case "create":
		err = a.Peers.Create(input.Name)
	case "rename":
		err = a.Peers.Rename(input.Group, input.Name)
	case "join":
		err = a.Peers.Join(ctx, input.Group)
	case "join_cancel":
		a.Peers.CancelJoin(false)
	case "join_decision":
		err = a.Peers.Decide(ctx, input.RequestID, input.Reject)
	case "leave":
		err = a.Peers.Remove(input.Group, "", "")
	case "remove":
		if input.ID == "" {
			return nil, http.StatusBadRequest, i18n.Err("err.management.protocol")
		}
		err = a.Peers.Remove(input.Group, input.ID, input.Revision)
	default:
		return nil, http.StatusNotFound, i18n.Err("err.management.protocol")
	}
	if err != nil {
		return nil, http.StatusConflict, err
	}
	return result, http.StatusOK, nil
}

func (a *App) receiveGroup(w http.ResponseWriter, r *http.Request) {
	if status, err := a.checkPeerListenerReady(); err != nil {
		a.fail(w, r, status, err)
		return
	}
	client, err := peer.ClientIdentity(r.TLS)
	if err != nil {
		a.fail(w, r, http.StatusUnauthorized, err)
		return
	}
	client.Endpoint = r.Header.Get("X-Asterhand-Endpoint")
	if client.Endpoint == "" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	sourceOK := pairSourceMatches(r.RemoteAddr, client.Endpoint) && network.AllowsCandidate(r.Context(), a.PeerAddress(), client.Endpoint)
	loopback := network.LoopbackListener(r.RemoteAddr)
	path := r.URL.Path
	if path != "/v4/group/sync" && !sourceOK {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if path == "/v4/group/discover" && r.Method == http.MethodGet {
		d, e := a.Peers.Summary()
		if e != nil {
			a.fail(w, r, http.StatusInternalServerError, e)
			return
		}
		send(w, http.StatusOK, d)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	dec.DisallowUnknownFields()
	if path == "/v4/group/sync" {
		gen, parseErr := strconv.ParseUint(r.Header.Get("X-Asterhand-Generation"), 10, 64)
		if parseErr != nil || gen == 0 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var in model.GroupState
		if err = dec.Decode(&in); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		g, e := a.Peers.ReceiveSync(client, r.Header.Get("X-Asterhand-Group"), gen, sourceOK, loopback, in)
		var gone *peer.Gone
		if errors.As(e, &gone) {
			send(w, http.StatusGone, gone)
			return
		}
		if e != nil {
			a.fail(w, r, http.StatusUnauthorized, e)
			return
		}
		send(w, http.StatusOK, g)
		return
	}
	if !strings.HasPrefix(path, "/v4/group/join/") {
		http.NotFound(w, r)
		return
	}
	var msg peer.JoinMessage
	if err = dec.Decode(&msg); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if err = a.Peers.ReceiveJoin(client, strings.TrimPrefix(path, "/v4/group/join/"), msg, loopback); err != nil {
		a.fail(w, r, http.StatusConflict, err)
		return
	}
	send(w, http.StatusOK, map[string]bool{"accepted": true})
}
