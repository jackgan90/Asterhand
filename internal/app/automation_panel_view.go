package app

import (
	"slices"
	"sort"
	"time"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/workers"
)

// Explicit allowlist DTOs ensure newly added internal fields on workers.Worker
// or workers.Turn never leak into a sandboxed desktop iframe by default.
type panelWorkerView struct {
	ID                    string                       `json:"worker_id"`
	WorkspaceRoot         string                       `json:"workspace_root"`
	Alias                 string                       `json:"alias,omitempty"`
	HarnessID             string                       `json:"harness_id"`
	AccessMode            string                       `json:"access_mode"`
	ApprovalMode          string                       `json:"approval_mode,omitempty"`
	EffectiveApprovalMode string                       `json:"effective_approval_mode,omitempty"`
	SessionAutoApprove    bool                         `json:"session_auto_approve,omitempty"`
	RoleHint              string                       `json:"role_hint,omitempty"`
	Model                 string                       `json:"model,omitempty"`
	ReasoningEffort       string                       `json:"reasoning_effort,omitempty"`
	ServiceTier           string                       `json:"service_tier,omitempty"`
	State                 string                       `json:"state"`
	LastTurnSeq           int                          `json:"last_turn_seq,omitempty"`
	ActiveTurnID          string                       `json:"active_turn_id,omitempty"`
	SupportsSteer         bool                         `json:"supports_steer"`
	ContextSnapshot       *workers.ContextSnapshotView `json:"context_snapshot,omitempty"`
	DetailsOmitted        []string                     `json:"details_omitted,omitempty"`
}

type panelWorkerEntry struct {
	Worker  panelWorkerView      `json:"worker"`
	Summary workers.TurnSummary  `json:"summary"`
	Latest  workers.TurnListItem `json:"latest"`
}

type panelTurnView struct {
	ID                  string               `json:"turn_id"`
	WorkerID            string               `json:"worker_id"`
	HarnessID           string               `json:"harness_id,omitempty"`
	TurnSeq             int                  `json:"turn_seq,omitempty"`
	State               string               `json:"state"`
	Model               string               `json:"model,omitempty"`
	ReasoningEffort     string               `json:"reasoning_effort,omitempty"`
	ServiceTier         string               `json:"service_tier,omitempty"`
	ElapsedSeconds      int                  `json:"elapsed_seconds,omitempty"`
	StartedAt           time.Time            `json:"started_at"`
	FinishedAt          *time.Time           `json:"finished_at,omitempty"`
	LatestCommentarySeq int64                `json:"latest_commentary_seq,omitempty"`
	ErrorCode           string               `json:"error_code,omitempty"`
	ErrorMessage        string               `json:"error_message,omitempty"`
	Progress            string               `json:"progress,omitempty"`
	BaselineVCS         *workers.VCSSnapshot `json:"baseline_vcs,omitempty"`
	AfterVCS            *workers.VCSSnapshot `json:"after_vcs,omitempty"`
	AnswerItemIDs       []string             `json:"answer_item_ids,omitempty"`
}

type panelInteractionView struct {
	workers.InteractionView
	Workdir          string   `json:"workdir,omitempty"`
	ReadPaths        []string `json:"read_paths,omitempty"`
	WritePaths       []string `json:"write_paths,omitempty"`
	NetworkRequested bool     `json:"network_requested,omitempty"`
	NetworkTarget    string   `json:"network_target,omitempty"`
	ScopeIncomplete  bool     `json:"scope_incomplete,omitempty"`
	CanReview        bool     `json:"can_review,omitempty"`
}

type panelDetailView struct {
	Turn                  panelTurnView          `json:"turn"`
	Activity              workers.PanelActivity  `json:"activity"`
	Interactions          []panelInteractionView `json:"interactions"`
	HasSecretInput        bool                   `json:"has_secret_input"`
	InteractionsTruncated bool                   `json:"interactions_truncated,omitempty"`
}

func projectPanelWorker(w workers.Worker, supportsSteer bool) panelWorkerView {
	var snap *workers.ContextSnapshotView
	if s := w.ContextSnapshot; s != nil {
		snap = &workers.ContextSnapshotView{
			Status: s.Status, SourceHarness: s.SourceHarness, SourceWindows: s.SourceWindows,
			ByteLen: s.ByteLen, Truncated: s.Truncated, Warnings: append([]string(nil), s.Warnings...),
		}
	}
	return fitPanelWorkerBudget(panelWorkerView{
		ID:                    w.ID,
		WorkspaceRoot:         w.WorkspaceRoot,
		Alias:                 w.Alias,
		HarnessID:             w.HarnessID,
		AccessMode:            w.AccessMode,
		ApprovalMode:          w.ApprovalMode,
		EffectiveApprovalMode: w.EffectiveApprovalMode,
		SessionAutoApprove:    w.SessionAutoApprove,
		RoleHint:              w.RoleHint,
		Model:                 w.Model,
		ReasoningEffort:       w.ReasoningEffort,
		ServiceTier:           w.ServiceTier,
		State:                 w.State,
		LastTurnSeq:           w.LastTurnSeq,
		ActiveTurnID:          w.ActiveTurnID,
		SupportsSteer:         supportsSteer,
		ContextSnapshot:       snap,
		DetailsOmitted:        append([]string(nil), w.DetailsOmitted...),
	})
}

func fitPanelWorkerBudget(w panelWorkerView) panelWorkerView {
	if serializedJSONBytes(w) <= workerViewMaxPayloadJSONBytes {
		return w
	}
	if w.RoleHint != "" {
		w.RoleHint = ""
		w.DetailsOmitted = appendUniqueField(w.DetailsOmitted, "role_hint")
	}
	if serializedJSONBytes(w) <= workerViewMaxPayloadJSONBytes {
		return w
	}
	if w.ContextSnapshot != nil && len(w.ContextSnapshot.Warnings) > 0 {
		cp := *w.ContextSnapshot
		cp.Warnings = nil
		w.ContextSnapshot = &cp
		w.DetailsOmitted = appendUniqueField(w.DetailsOmitted, "context_warnings")
	}
	return w
}

func projectPanelTurn(t workers.Turn, maxBytes int) panelTurnView {
	progress := t.Progress
	if t.HasSecretInput {
		progress = ""
	}
	view := panelTurnView{
		ID:                  t.ID,
		WorkerID:            t.WorkerID,
		HarnessID:           t.HarnessID,
		TurnSeq:             t.TurnSeq,
		State:               t.State,
		Model:               t.Model,
		ReasoningEffort:     t.ReasoningEffort,
		ServiceTier:         t.ServiceTier,
		ElapsedSeconds:      t.ElapsedSeconds,
		StartedAt:           t.StartedAt,
		FinishedAt:          t.FinishedAt,
		LatestCommentarySeq: t.LatestCommentarySeq,
		ErrorCode:           t.ErrorCode,
		ErrorMessage:        t.ErrorMessage,
		Progress:            progress,
		BaselineVCS:         t.BaselineVCS,
		AfterVCS:            t.AfterVCS,
		AnswerItemIDs:       t.PanelAnswerItemIDs(),
	}
	if serializedJSONBytes(view) <= maxBytes {
		return view
	}
	view.BaselineVCS = nil
	view.AfterVCS = nil
	view.ErrorMessage = truncateWaitText(view.ErrorMessage, 256)
	view.Progress = truncateWaitText(view.Progress, 120)
	if serializedJSONBytes(view) <= maxBytes {
		return view
	}
	return panelTurnView{
		ID:                  t.ID,
		WorkerID:            t.WorkerID,
		HarnessID:           t.HarnessID,
		TurnSeq:             t.TurnSeq,
		State:               t.State,
		ServiceTier:         t.ServiceTier,
		ElapsedSeconds:      t.ElapsedSeconds,
		StartedAt:           t.StartedAt,
		FinishedAt:          t.FinishedAt,
		LatestCommentarySeq: t.LatestCommentarySeq,
		ErrorCode:           t.ErrorCode,
		AnswerItemIDs:       t.PanelAnswerItemIDs(),
	}
}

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
	page := make([]panelWorkerEntry, 0, min(len(rows), 20))
	remaining := workerViewMaxPayloadJSONBytes
	next := ""
	for _, raw := range rows {
		entry := panelWorkerEntry{
			Worker:  projectPanelWorker(raw.Worker, a.Workers.SupportsSteering(raw.Worker.HarnessID)),
			Summary: raw.Summary,
			Latest:  raw.Latest,
		}
		size := serializedJSONBytes(entry)
		if len(page) > 0 && (size > remaining || len(page) == 20) {
			next = page[len(page)-1].Worker.ID
			break
		}
		page = append(page, entry)
		remaining -= size
	}
	return map[string]any{"workers": page, "next_cursor": next, "preview_incremental": true}, nil
}

func (a *App) panelDetail(t workers.Turn, after int64, previewMode, previewCursor string, visible []string) (any, error) {
	activity, err := a.Workers.PanelActivity(t.ID, workers.PanelActivityOptions{
		AfterCommentarySeq: after,
		PreviewMode:        previewMode,
		PreviewCursor:      previewCursor,
	})
	if err != nil {
		return nil, err
	}
	view := panelDetailView{
		Turn:         projectPanelTurn(t, 18<<10),
		Activity:     activity,
		Interactions: []panelInteractionView{},
	}
	if t.State == workers.TurnWaitingApproval || t.State == workers.TurnWaitingInput {
		view.selectInteractions(a.Workers.ListTurnPendingInteractionDetails(t.ID), func(item workers.InteractionView) bool {
			return a.Workers.CanReviewPanelApproval(t, item)
		})
		if shown := view.actionableVisibleRequests(visible); len(shown) > 0 {
			a.Workers.PanelShowing(t.ID, shown)
		}
	}
	view.fitActivity()
	return view, nil
}

func (v *panelDetailView) actionableVisibleRequests(visible []string) []string {
	if len(visible) == 0 {
		return nil
	}
	var shown []string
	for _, item := range v.Interactions {
		if item.DetailsTruncated || !slices.Contains(visible, item.RequestID) {
			continue
		}
		if item.Kind == workers.InteractionApproval && !item.CanReview {
			continue
		}
		shown = append(shown, item.RequestID)
	}
	return shown
}

func (v *panelDetailView) selectInteractions(pending []workers.InteractionDetails, canReview func(workers.InteractionView) bool) {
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
		entry := panelInteractionView{
			InteractionView:  p.InteractionView,
			Workdir:          p.Workdir,
			ReadPaths:        append([]string(nil), p.ReadPaths...),
			WritePaths:       append([]string(nil), p.WritePaths...),
			NetworkRequested: p.NetworkRequested,
			NetworkTarget:    p.NetworkTarget,
			ScopeIncomplete:  p.ScopeIncomplete,
		}
		if len(entry.ReadPaths) > 0 || len(entry.WritePaths) > 0 {
			// Avoid duplicating merged paths in the panel payload when split
			// read/write scopes are already provided (risk flags stay intact).
			entry.Paths = nil
		}
		entry.CanReview = canReview != nil && canReview(entry.InteractionView)
		if serializedJSONBytes(entry) > remaining {
			compactWaitInteraction(&entry.InteractionView, entry.WorkerID, entry.TurnID, true)
			if len(entry.ReadPaths) > 0 || len(entry.WritePaths) > 0 {
				entry.ReadPaths = nil
				entry.WritePaths = nil
				entry.DetailsTruncated = true
			}
			if serializedJSONBytes(entry) > remaining && entry.Workdir != "" {
				entry.Workdir = ""
				entry.DetailsTruncated = true
			}
			entry.CanReview = canReview != nil && canReview(entry.InteractionView)
		}
		size := serializedJSONBytes(entry)
		if size > remaining {
			v.InteractionsTruncated = true
			continue
		}
		remaining -= size
		v.Interactions = append(v.Interactions, entry)
	}
}

// Reserve room for JSON escaping and the transport envelope. Pack seq-indexed
// commentaries first so one-shot commentaries are not truncated by a large
// preview, then fit the largest UTF-8 preview prefix into the remaining budget
// without injecting "..." or dropping bytes on incremental cursors.
func (v *panelDetailView) fitActivity() {
	const budget = automation.MaxResponse - (2 << 10)
	origActivity := v.Activity
	comments := origActivity.Commentaries

	base := origActivity
	base.Commentaries = []workers.PanelCommentary{}
	base.TrimPreview(0)
	v.Activity = base
	left := budget - serializedJSONBytes(v)
	packed := make([]workers.PanelCommentary, 0, len(comments))
	for _, c := range comments {
		size := serializedJSONBytes(c) + 1
		if size > left && len(packed) > 0 {
			break
		}
		if size > left {
			c.Text = truncateWaitText(c.Text, 512)
			c.Truncated = true
			size = serializedJSONBytes(c) + 1
		}
		left -= size
		packed = append(packed, c)
	}

	cand := origActivity
	cand.Commentaries = packed
	v.Activity = cand
	if serializedJSONBytes(v) <= budget || len(origActivity.Preview) == 0 {
		return
	}

	preview := origActivity.Preview
	bounds := make([]int, 1, len(preview)+1)
	bounds[0] = 0
	for i := 0; i < len(preview); {
		_, sz := utf8.DecodeRuneInString(preview[i:])
		if sz <= 0 {
			sz = 1
		}
		i += sz
		if i < len(preview) {
			bounds = append(bounds, i)
		}
	}
	tooLarge := sort.Search(len(bounds), func(idx int) bool {
		probe := *v
		a := cand
		a.TrimPreview(bounds[idx])
		probe.Activity = a
		return serializedJSONBytes(probe) > budget
	})
	best := 0
	if tooLarge > 0 {
		best = bounds[tooLarge-1]
	}
	bestActivity := cand
	bestActivity.TrimPreview(best)
	v.Activity = bestActivity
}
