package localcommands

import (
	"encoding/json"
	"slices"

	"github.com/jackgan90/Asterhand/internal/localcommands/wire"
)

// DirectoryPage contains editable metadata. A full graph is fetched by Get.
type DirectoryPage struct {
	Revision   string    `json:"revision"`
	Items      []Command `json:"items"`
	Total      int       `json:"total"`
	NextOffset int       `json:"next_offset,omitempty"`
}

// ListPage reads the catalog's own order without copying or probing other
// commands. Offsets are valid only within the revision that issued them.
func (r *Registry) ListPage(revision string, offset, limit int) (DirectoryPage, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if err := r.ready(); err != nil {
		return DirectoryPage{}, err
	}
	if revision != r.catalog.Revision && (offset > 0 || revision != "") {
		return DirectoryPage{}, problem("conflict", "err.localcmd.list_updated")
	}
	if offset < 0 || offset > len(r.catalog.Commands) || limit < 0 || limit > 200 {
		return DirectoryPage{}, problem("invalid", "err.localcmd.invalid_wire_req")
	}
	if limit == 0 {
		limit = 100
	}
	page := DirectoryPage{Revision: r.catalog.Revision, Total: len(r.catalog.Commands), Items: []Command{}}
	size := 0
	for _, item := range r.catalog.Commands[offset:min(offset+limit, page.Total)] {
		item.Graph = nil
		raw, err := json.Marshal(item)
		if err != nil {
			return DirectoryPage{}, err
		}
		size += len(raw) + 1
		if size > 512<<10 {
			break
		}
		item.Aliases = slices.Clone(item.Aliases)
		if item.TimeoutSeconds != nil {
			timeout := *item.TimeoutSeconds
			item.TimeoutSeconds = &timeout
		}
		page.Items = append(page.Items, item)
	}
	if next := offset + len(page.Items); next < page.Total {
		page.NextOffset = next
	}
	return page, nil
}

// RunState deliberately excludes catalog fields. Idle commands encode as {}.
type RunState struct {
	Active       int      `json:"active_count,omitempty"`
	Failed       int      `json:"failed_count,omitempty"`
	Interrupted  int      `json:"interrupted_count,omitempty"`
	ActiveRunIDs []string `json:"active_run_ids,omitempty"`
	RunID        string   `json:"run_id,omitempty"`
	Phase        string   `json:"phase,omitempty"`
	Result       string   `json:"result,omitempty"`
	Reason       string   `json:"reason,omitempty"`
}

func (r *Registry) RunStatesBatch(ids []string) (map[string]RunState, error) {
	if len(ids) == 0 || len(ids) > 256 {
		return nil, problem("invalid", "err.localcmd.invalid_wire_req")
	}
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !wire.ValidID(id) || selected[id] {
			return nil, problem("invalid", "err.localcmd.invalid_wire_req")
		}
		selected[id] = true
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if err := r.ready(); err != nil {
		return nil, err
	}
	states := make(map[string]RunState, len(ids))
	for i := range r.catalog.Commands {
		id := r.catalog.Commands[i].ID
		if !selected[id] {
			continue
		}
		s := r.managed.Summary(id)
		states[id] = RunState{
			Active: s.Active, ActiveRunIDs: s.ActiveRunIDs, Failed: s.Failed, Interrupted: s.Interrupted,
			RunID: s.RunID, Phase: s.Phase, Result: s.Result, Reason: s.Reason,
		}
	}
	return states, nil
}
