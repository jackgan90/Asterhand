package app

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/buildinfo"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/store"
)

func (a *App) registerAutomationNodes(r *automation.Registry) {
	a.registerNodeChat(r)
	nodeStatusSchema := resultObject("node_id instance_id version", "running stopping", "", nil)
	nodeView := nodeViewResultSchema()
	automation.Register(r, automation.Definition{Name: "node_start", Description: "Explicitly start the human-granted installed node, or acknowledge the already running instance; never installs or changes configuration", Role: "execute", Write: true, ScopeFamily: automation.ScopeNode, DataSchema: nodeStatusSchema}, func(v automation.Empty) string { return r.Node }, func(p automation.Principal, v automation.Empty) error { return p.Require("node", r.Node) },
		func(ctx context.Context, call automation.Call, v automation.Empty) (automation.Outcome, error) {
			data := map[string]any{"running": true, "node_id": r.Node, "instance_id": r.Instance}
			return automation.Outcome{Data: data, Summary: data, Accepted: true}, nil
		})
	automation.Register(r, automation.Definition{Name: "nodes_list", Description: "Read permitted local and paired nodes from bounded cached metadata", Role: "read", ScopeFamily: automation.ScopeNode, DataSchema: resultObject("next", "", "", map[string]any{"items": arrayOf(nodeView)}), TextProjector: automation.RichMCPText}, nil, nil, a.automationNodesList)
	for _, name := range []string{"nodes_get", "nodes_capabilities"} {
		automation.Register(r, automation.Definition{Name: name, Description: "Read local model capabilities or the paired node's last observed grants to this node, including the observation time", Role: "read", ScopeFamily: automation.ScopeNode, DataSchema: nodeView, TextProjector: automation.RichMCPText}, func(v automation.NodeGet) string { return v.ID }, func(p automation.Principal, v automation.NodeGet) error { return p.Require("node", v.ID) },
			func(ctx context.Context, call automation.Call, v automation.NodeGet) (automation.Outcome, error) {
				data, err := a.automationNode(v.ID)
				return automation.Outcome{Data: data}, err
			})
	}
	automation.Register(r, automation.Definition{Name: "node_status", Description: "Read this node instance's status without starting it or making a model call", Role: "read", ScopeFamily: automation.ScopeNode, DataSchema: nodeStatusSchema}, nil, func(p automation.Principal, v automation.Empty) error { return p.Require("node", r.Node) },
		func(ctx context.Context, call automation.Call, v automation.Empty) (automation.Outcome, error) {
			return automation.Outcome{Data: map[string]any{"node_id": r.Node, "instance_id": r.Instance, "running": true, "stopping": a.Stopping(), "version": buildinfo.Version}}, nil
		})
	automation.Register(r, automation.Definition{Name: "node_stop", Description: "Stop this exact node instance; active work requires explicit stop_active_work", Role: "execute", Write: true, Control: true, ScopeFamily: automation.ScopeNode, DataSchema: nodeStatusSchema}, func(v automation.NodeStop) string { return r.Node }, func(p automation.Principal, v automation.NodeStop) error { return p.Require("node", r.Node) },
		func(ctx context.Context, call automation.Call, v automation.NodeStop) (automation.Outcome, error) {
			if v.Instance != r.Instance {
				return automation.Outcome{}, automation.Fail("instance_changed", "The requested node instance has changed")
			}
			if err := call.Check(); err != nil {
				return automation.Outcome{}, err
			}
			if !a.RequestStop(v.StopActive) {
				return automation.Outcome{}, automation.Fail("busy", "The node has active work or queued input; stopping it requires an explicit choice")
			}
			summary := map[string]any{"node_id": r.Node, "instance_id": r.Instance, "stopping": true}
			return automation.Outcome{Data: summary, Summary: summary, Accepted: true}, nil
		})
}

func (a *App) automationNode(id string) (map[string]any, error) {
	c := a.Config.Get()
	if id == c.NodeID {
		roles, rolesRev := a.activeWireRoles()
		return map[string]any{"node_id": c.NodeID, "roles": roles, "roles_revision": rolesRev, "name": c.Name, "version": buildinfo.Version, "online": true, "checked_at": model.Now(), "capabilities": executor.ConfiguredCapabilities(a.Config, c), "automation_api": automation.APIVersion}, nil
	}
	peer, err := a.Peers.Get(id)
	if err != nil || peer.Revoked {
		return nil, automation.Fail("not_found", "The permitted node is not paired or has been revoked")
	}
	observed, cached := a.Peers.CachedInfo(peer)
	return pairedNodeView(peer, observed, cached, "unknown"), nil
}

func (a *App) automationNodesList(ctx context.Context, call automation.Call, v automation.NodeList) (automation.Outcome, error) {
	limit, err := automation.PageLimit(v.Limit)
	if err != nil {
		return automation.Outcome{}, err
	}
	limit = min(limit, 25)
	binding := []any{"nodes", call.Principal.ID, call.Principal.Scopes}
	cursor, err := automation.ParseCursor(v.Cursor, binding)
	if err != nil {
		return automation.Outcome{}, err
	}
	before := int64(0)
	if cursor.After != "" {
		before, err = strconv.ParseInt(cursor.After, 10, 64)
		if err != nil {
			return automation.Outcome{}, automation.Fail("invalid_cursor", "Invalid node cursor")
		}
	}
	const nodesListPageBytes = 48 * 1024
	items := []any{}
	pageBytes := 0
	if v.Cursor == "" && call.Principal.Allows("node", a.Config.Get().NodeID) {
		local, err := a.automationNode(a.Config.Get().NodeID)
		if err != nil {
			return automation.Outcome{}, err
		}
		encoded, _ := json.Marshal(local)
		items = append(items, local)
		pageBytes += len(encoded)
	}
	rows, next, err := a.Store.PageRows(store.BucketPeer, before, limit)
	if err != nil {
		return automation.Outcome{}, err
	}
	hasNext := next != 0
	for _, row := range rows {
		if len(items) == limit {
			next, hasNext = before, true
			break
		}
		var peer model.Peer
		if err = json.Unmarshal(row.Body, &peer); err != nil {
			return automation.Outcome{}, err
		}
		if !peer.Revoked && call.Principal.Allows("node", peer.ID) {
			data, err := a.automationNode(peer.ID)
			if err == nil {
				encoded, _ := json.Marshal(data)
				if len(items) > 0 && pageBytes+len(encoded) > nodesListPageBytes {
					next, hasNext = before, true
					break
				}
				items = append(items, data)
				pageBytes += len(encoded)
			}
		}
		before = row.RowID
	}
	nextCursor := ""
	if hasNext {
		nextCursor = automation.EncodeCursor(binding, "", strconv.FormatInt(next, 10))
	}
	return automation.Outcome{Data: map[string]any{"items": items, "next": nextCursor}}, nil
}
