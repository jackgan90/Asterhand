package app

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

type nodeListPosition struct {
	Before int64 `json:"before"`
}

type chatNodeRow struct {
	id    string
	rowID int64
	view  map[string]any
}

func (a *App) chatNodesList(ctx context.Context, v workspace.PlatformArgs) (any, error) {
	c := a.Config.Get()
	binding := []string{"chat-nodes", c.NodeID}
	cursor, err := automation.ParseCursor(v.String("cursor"), binding)
	if err != nil {
		return nil, err
	}
	pos := nodeListPosition{Before: -1}
	if cursor.After != "" && (json.Unmarshal([]byte(cursor.After), &pos) != nil || pos.Before < -1) {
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
		rows[0].view = map[string]any{"node_id": c.NodeID, "roles": wire.PublishedRoles(), "name": c.Name, "online": true, "cached": false, "checked_at": model.Now(), "age_seconds": 0}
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
	observed, cached := a.Peers.CachedInfo(p)
	var online any = "unknown"
	if refresh {
		fresh, err := a.Peers.Refresh(ctx, p.ID, "")
		if err == nil {
			observed, cached, online = fresh, false, true
		} else {
			online = false
		}
	}
	latest, err := a.Peers.Get(row.id)
	if err != nil || latest.Revoked || latest.PairID != p.PairID {
		return
	}
	row.view = pairedNodeView(latest, observed, cached, online)
}

func fitChatNodes(localID string, binding any, rows []chatNodeRow, next int64, pos nodeListPosition) (any, error) {
	items := []map[string]any{}
	out := map[string]any{"local_node_id": localID, "items": items}
	cursor := func(p nodeListPosition) {
		raw, _ := json.Marshal(p)
		out["next_cursor"], out["truncated"] = automation.EncodeCursor(binding, "", string(raw)), true
	}
	for i, row := range rows {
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
			return nil, platformError("response_limit")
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
	return out, nil
}
