package app

import (
	"slices"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/workers"
)

// A page may contain role text and context metadata for several workers.
// Page on the last worker actually delivered, not the last one fetched.
func (a *App) panelWorkers(thread, cursor string) (any, error) {
	rows, err := a.Workers.PanelWorkers(thread)
	if err != nil {
		return nil, err
	}
	if cursor != "" {
		idx := slices.IndexFunc(rows, func(w workers.PanelWorker) bool { return w.Worker.ID == cursor })
		if idx < 0 {
			return nil, automation.Fail("invalid_cursor", "Reload the panel worker list")
		}
		rows = rows[idx+1:]
	}
	page := make([]workers.PanelWorker, 0, min(len(rows), 20))
	remaining := workerViewMaxPayloadJSONBytes
	next := ""
	for _, entry := range rows {
		w := &entry.Worker
		w.NativeSessionID, w.ActorID, w.OperationID, w.WorktreeKey = "", "", "", ""
		if s := w.ContextSnapshot; s != nil {
			w.ContextSnapshot = &workers.ContextSnapshotView{
				Status: s.Status, SourceHarness: s.SourceHarness, SourceWindows: s.SourceWindows,
				ByteLen: s.ByteLen, Truncated: s.Truncated, Warnings: s.Warnings,
			}
		}
		*w = fitWorkerViewBudget(*w)
		size := serializedJSONBytes(entry)
		if len(page) > 0 && (size > remaining || len(page) == 20) {
			next = page[len(page)-1].Worker.ID
			break
		}
		page = append(page, entry)
		remaining -= size
	}
	return map[string]any{"workers": page, "next_cursor": next}, nil
}

type panelDetailView struct {
	Turn                  workers.Turn              `json:"turn"`
	Activity              workers.PanelActivity     `json:"activity"`
	Interactions          []workers.InteractionView `json:"interactions"`
	HasSecretInput        bool                      `json:"has_secret_input"`
	InteractionsTruncated bool                      `json:"interactions_truncated,omitempty"`
}

func (a *App) panelDetail(t workers.Turn, after int64, visible []string) (any, error) {
	activity, err := a.Workers.PanelActivity(t.ID, after)
	if err != nil {
		return nil, err
	}
	// PendingInteraction may be a human-only request. Rebuild a filtered queue
	// instead of sending the turn's first question or any submitted answers.
	t.PendingInteraction = nil
	t.PartialOutput = ""
	t.NativeSessionID, t.NativeTurnID, t.ClientCorrelationID, t.OperationID, t.ActorID = "", "", "", "", ""
	t.WriteLockRoot, t.WriteLockKey = "", ""
	if t.HasSecretInput {
		t.Progress = ""
	}
	view := panelDetailView{Turn: fitTurnViewBudget(t, 18<<10), Activity: activity, Interactions: []workers.InteractionView{}}
	if t.State == workers.TurnWaitingApproval || t.State == workers.TurnWaitingInput {
		view.selectInteractions(a.Workers.ListAllPendingInteractions())
		if len(visible) > 0 {
			var shown []string
			for _, item := range view.Interactions {
				if !item.DetailsTruncated && slices.Contains(visible, item.RequestID) {
					shown = append(shown, item.RequestID)
				}
			}
			a.Workers.PanelShowing(t.ID, shown)
		}
	}
	view.fitActivity()
	return view, nil
}

func (v *panelDetailView) selectInteractions(pending []workers.InteractionView) {
	remaining := 18 << 10
	for _, p := range pending {
		if p.TurnID != v.Turn.ID {
			continue
		}
		if slices.ContainsFunc(p.Questions, func(q workers.InteractionQuestion) bool { return q.IsSecret }) {
			v.HasSecretInput = true
			v.Turn.Progress = ""
			continue
		}
		if serializedJSONBytes(p) > remaining {
			compactWaitInteraction(&p, p.WorkerID, p.TurnID, true)
		}
		size := serializedJSONBytes(p)
		if size > remaining {
			v.InteractionsTruncated = true
			continue
		}
		remaining -= size
		v.Interactions = append(v.Interactions, p)
	}
}

// Reserve room for JSON escaping and the transport envelope. Keep the first
// undelivered commentary available through the next after_commentary_seq.
func (v *panelDetailView) fitActivity() {
	const budget = automation.MaxResponse - (2 << 10)
	activity := &v.Activity
	comments := activity.Commentaries
	activity.Commentaries = []workers.PanelCommentary{}
	for serializedJSONBytes(v) > budget-(4<<10) && len(activity.Preview) > 0 {
		activity.PreviewTruncated = true
		if len(activity.Preview) <= 16 {
			activity.Preview = ""
			break
		}
		activity.Preview = truncateWaitText(activity.Preview, len(activity.Preview)/2)
	}
	left := budget - serializedJSONBytes(v)
	for _, c := range comments {
		if serializedJSONBytes(c)+1 > left && len(activity.Commentaries) > 0 {
			break
		}
		if serializedJSONBytes(c)+1 > left {
			c.Text = truncateWaitText(c.Text, 512)
			c.Truncated = true
		}
		left -= serializedJSONBytes(c) + 1
		activity.Commentaries = append(activity.Commentaries, c)
	}
}
