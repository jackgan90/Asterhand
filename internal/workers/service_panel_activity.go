package workers

import (
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation/core"
)

const maxPanelPreviewBytes = 16 << 10

// The current segment is mutable only under Service.mu. Builder.String
// snapshots stay valid after appending more output or resetting the segment.
type panelPreview struct {
	id        string
	text      strings.Builder
	revision  int64
	truncated bool
}

func (p *panelPreview) observe(ev AdapterEvent) {
	if (ev.ToolStatus == "running" && ev.Kind != "approval_auto") || ev.Phase == "final_answer" || ev.Kind == "final_answer" {
		*p = panelPreview{}
		return
	}
	if ev.Kind == "partial_answer" || ev.Phase == "partial_answer" {
		if ev.ItemID == "" || p.id == ev.ItemID {
			*p = panelPreview{}
		}
		return
	}
	if ev.Kind != "delta" || ev.VisibleDelta == "" {
		return
	}
	if p.id != ev.ItemID {
		*p = panelPreview{id: ev.ItemID}
	}
	if p.truncated {
		return
	}
	n := clampUTF8String(ev.VisibleDelta, maxPanelPreviewBytes-p.text.Len())
	p.text.WriteString(ev.VisibleDelta[:n])
	p.truncated = n < len(ev.VisibleDelta)
	p.revision++
}

type PanelCommentary struct {
	Seq       int64  `json:"seq"`
	ItemID    string `json:"item_id"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

type PanelActivity struct {
	Preview          string            `json:"preview"`
	PreviewID        string            `json:"preview_id"`
	PreviewTruncated bool              `json:"preview_truncated"`
	PreviewRevision  int64             `json:"preview_revision"`
	Commentaries     []PanelCommentary `json:"commentaries"`
}

// PanelActivity is an in-memory supplement for a turn already verified via
// PanelTurn. It reads a segment and its preceding commentary in one snapshot.
func (s *Service) PanelActivity(turnID string, afterCommentarySeq int64) (PanelActivity, error) {
	if afterCommentarySeq < 0 {
		return PanelActivity{}, core.Fail("invalid_parameters", "Commentary sequence must be non-negative")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := PanelActivity{Commentaries: []PanelCommentary{}}
	comments := s.turnCommentaries[turnID]
	if rt := s.activeTurns[turnID]; rt != nil {
		comments = rt.commentaries
		if p := rt.preview; p != nil {
			out.PreviewID = p.id
			out.Preview = p.text.String()
			out.PreviewTruncated = p.truncated
			out.PreviewRevision = p.revision
		}
	}
	for _, comment := range comments {
		if comment.Seq > afterCommentarySeq {
			out.Commentaries = append(out.Commentaries, PanelCommentary{
				Seq: comment.Seq, ItemID: comment.itemID, Text: comment.Text, Truncated: comment.sourceTruncated,
			})
		}
	}
	return out, nil
}
