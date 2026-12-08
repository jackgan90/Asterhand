package app

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/peer"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type peerInfoCache struct {
	Info    map[string]any `json:"info"`
	Checked string         `json:"checked"`
}

type nodeListPosition struct {
	Before          int64  `json:"before"`
	ProjectOffset   int    `json:"project_offset,omitempty"`
	NodeID          string `json:"node_id,omitempty"`
	ProjectRevision string `json:"project_revision,omitempty"`
}

type chatNodeRow struct {
	id       string
	rowID    int64
	view     map[string]any
	projects []config.Project
}

func (a *App) chatNodesList(ctx context.Context, v workspace.PlatformArgs) (any, error) {
	c := a.Config.Get()
	binding := []string{"chat-nodes", c.NodeID}
	cursor, err := automation.ParseCursor(v.String("cursor"), binding)
	if err != nil {
		return nil, err
	}
	pos := nodeListPosition{Before: -1}
	if cursor.After != "" && (json.Unmarshal([]byte(cursor.After), &pos) != nil || pos.Before < -1 || pos.ProjectOffset < 0) {
		return nil, platformError("invalid_cursor")
	}
	rows, next, err := a.chatNodeRows(ctx, c, pos.Before, v.Int("limit"), v.Bool("refresh"))
	if err != nil {
		return nil, err
	}
	return fitChatNodes(c.NodeID, binding, rows, next, pos)
}

func (a *App) chatNodeRows(ctx context.Context, c config.Config, before int64, limit int, refresh bool) ([]chatNodeRow, int64, error) {
	rows := make([]chatNodeRow, 0, limit)
	if before < 0 {
		rows = append(rows, chatNodeRow{id: c.NodeID})
		rows[0].view = map[string]any{"node_id": c.NodeID, "name": c.Name, "online": true, "cached": false, "projects_known": true, "checked_at": model.Now(), "age_seconds": 0}
		rows[0].projects = c.Projects
	}
	if len(rows) == limit {
		return rows, -1, nil
	}
	records, next, err := a.Store.PageRows("peer", max(before, 0), limit-len(rows))
	if err != nil {
		return nil, 0, err
	}
	for _, record := range records {
		var p model.Peer
		if err := json.Unmarshal(record.Body, &p); err != nil {
			return nil, 0, err
		}
		if !p.Revoked {
			rows = append(rows, chatNodeRow{id: p.ID, rowID: record.RowID})
		}
	}
	refreshCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := range rows {
		if rows[i].rowID == 0 {
			continue
		}
		if refresh {
			wg.Go(func() { a.loadChatNode(refreshCtx, &rows[i], true) })
		} else {
			a.loadChatNode(ctx, &rows[i], false)
		}
	}
	wg.Wait()
	active := rows[:0]
	for _, row := range rows {
		if row.view != nil {
			active = append(active, row)
		}
	}
	return active, next, nil
}

func (a *App) loadChatNode(ctx context.Context, row *chatNodeRow, refresh bool) {
	p, err := a.Peers.Get(row.id)
	if err != nil || p.Revoked {
		return
	}
	var cache peerInfoCache
	known := a.Store.Get("peer-info", row.id, &cache) == nil && cache.Info != nil
	var online any = "unknown"
	cached := known
	if refresh {
		var info map[string]any
		err := peer.Call(ctx, p, "GET", "/v1/info", nil, &info)
		if err == nil && info["node_id"] == row.id {
			cache, known, cached, online = peerInfoCache{Info: info, Checked: model.Now()}, true, false, true
			_ = a.Store.Put("peer-info", row.id, cache)
		} else {
			online = false
		}
	}
	latest, err := a.Peers.Get(row.id)
	if err != nil || latest.Revoked {
		return
	}
	view := map[string]any{"node_id": row.id, "name": p.Name, "online": online, "cached": cached, "checked_at": cache.Checked, "age_seconds": 0}
	if name, ok := cache.Info["name"].(string); ok && name != "" {
		view["name"] = platformPreview(name, 512)
	}
	if checked, err := time.Parse(time.RFC3339Nano, cache.Checked); err == nil {
		view["age_seconds"] = max(0, int(time.Since(checked).Seconds()))
	}
	if value, ok := cache.Info["projects"]; known && ok {
		raw, err := json.Marshal(value)
		known = err == nil && json.Unmarshal(raw, &row.projects) == nil
	} else {
		known = false
	}
	view["projects_known"] = known
	row.view = view
}

func fitChatNodes(localID string, binding any, rows []chatNodeRow, next int64, pos nodeListPosition) (any, error) {
	items := []map[string]any{}
	out := map[string]any{"local_node_id": localID, "items": items}
	cursor := func(p nodeListPosition) {
		raw, _ := json.Marshal(p)
		out["next_cursor"], out["truncated"] = automation.EncodeCursor(binding, "", string(raw)), true
	}
	for i, row := range rows {
		projects := row.projects
		if projects == nil {
			projects = []config.Project{}
		}
		offset := pos.ProjectOffset
		if pos.NodeID != "" && (row.id != pos.NodeID || pos.ProjectRevision != model.Hash(projects)) {
			return nil, platformError("conflict")
		}
		if offset > len(projects) {
			return nil, platformError("invalid_cursor")
		}
		row.view["projects"] = projects[offset:]
		if offset > 0 {
			row.view["project_offset"] = offset
		}
		candidate := append(items, row.view)
		out["items"] = candidate
		nextPos := nodeListPosition{Before: row.rowID}
		if i+1 < len(rows) || next != 0 {
			cursor(nextPos)
		} else {
			delete(out, "next_cursor")
			delete(out, "truncated")
		}
		if !workspace.PlatformJSONFits(out) {
			if len(items) > 0 {
				out["items"] = items
				cursor(pos)
				return out, nil
			}
			pos.NodeID, pos.ProjectRevision = row.id, model.Hash(projects)
			for end := offset + 1; end <= len(projects); end++ {
				row.view["projects"] = projects[offset:end]
				row.view["projects_truncated"] = true
				pos.ProjectOffset = end
				cursor(pos)
				if !workspace.PlatformJSONFits(out) {
					if end == offset+1 {
						return nil, platformError("response_limit")
					}
					row.view["projects"] = projects[offset : end-1]
					pos.ProjectOffset = end - 1
					cursor(pos)
					return out, nil
				}
			}
			delete(row.view, "projects_truncated")
			if i+1 < len(rows) || next != 0 {
				cursor(nextPos)
			} else {
				delete(out, "next_cursor")
				delete(out, "truncated")
			}
			if !workspace.PlatformJSONFits(out) {
				return nil, platformError("response_limit")
			}
		}
		items = candidate
		pos = nextPos
	}
	if next > 0 {
		cursor(nodeListPosition{Before: next})
	}
	if next == -1 {
		cursor(nodeListPosition{Before: 0})
	}
	if len(rows) == 0 && pos.NodeID != "" {
		return nil, platformError("conflict")
	}
	return out, nil
}
