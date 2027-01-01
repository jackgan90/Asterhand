package workers

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/automation/core"
)

const (
	PanelPreviewModeIncremental = "incremental"
	PanelPreviewModeSkip        = "skip"

	maxPanelPreviewBytes      = MaxResultBytes // 2 MiB, aligned with persisted final answer cap
	maxPanelPreviewChunkBytes = 32 << 10       // 32 KiB per-response initial slice ceiling
)

// The current segment is mutable only under Service.mu. Builder.String
// snapshots are cloned into bounded chunks before returning.
type panelPreview struct {
	active     bool
	segmentSeq uint64
	id         string
	text       strings.Builder
	revision   int64
	truncated  bool
}

func (p *panelPreview) clear() {
	p.active = false
	p.id = ""
	p.text.Reset()
	p.revision = 0
	p.truncated = false
}

func (p *panelPreview) startSegment(itemID string) {
	p.segmentSeq++
	p.active = true
	p.id = itemID
	p.text.Reset()
	p.revision = 0
	p.truncated = false
}

func (p *panelPreview) observe(ev AdapterEvent) {
	if (ev.ToolStatus == "running" && ev.Kind != "approval_auto") || ev.Phase == "final_answer" || ev.Kind == "final_answer" {
		p.clear()
		return
	}
	if ev.Kind == "partial_answer" || ev.Phase == "partial_answer" {
		if ev.ItemID == "" || p.id == ev.ItemID {
			p.clear()
		}
		return
	}
	if ev.Kind != "delta" || ev.VisibleDelta == "" {
		return
	}
	if !p.active || p.id != ev.ItemID {
		p.startSegment(ev.ItemID)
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

type PanelActivityOptions struct {
	AfterCommentarySeq int64
	PreviewMode        string
	PreviewCursor      string
}

type PanelActivity struct {
	Preview          string            `json:"preview"`
	PreviewID        string            `json:"preview_id"`
	PreviewDelta     bool              `json:"preview_delta,omitempty"`
	PreviewCursor    string            `json:"preview_cursor,omitempty"`
	PreviewHasMore   bool              `json:"preview_has_more,omitempty"`
	PreviewTruncated bool              `json:"preview_truncated"`
	PreviewRevision  int64             `json:"preview_revision"`
	Commentaries     []PanelCommentary `json:"commentaries"`

	previewSegment         uint64
	previewStartOffset     int
	previewTotalBytes      int
	previewSourceTruncated bool
	previewLegacyMode      bool
}

func formatPreviewCursor(seg uint64, offset int) string {
	if seg == 0 || offset < 0 {
		return ""
	}
	return strconv.FormatUint(seg, 10) + ":" + strconv.Itoa(offset)
}

func parsePreviewCursor(raw string) (uint64, int, error) {
	segStr, offStr, ok := strings.Cut(raw, ":")
	if !ok || segStr == "" || offStr == "" || strings.Contains(offStr, ":") {
		return 0, 0, core.Fail("invalid_parameters", "Invalid preview cursor")
	}
	seg, err := strconv.ParseUint(segStr, 10, 64)
	if err != nil || seg == 0 {
		return 0, 0, core.Fail("invalid_parameters", "Invalid preview cursor")
	}
	off, err := strconv.ParseUint(offStr, 10, 31)
	if err != nil {
		return 0, 0, core.Fail("invalid_parameters", "Invalid preview cursor")
	}
	return seg, int(off), nil
}

// TrimPreview shortens Preview to at most maxUTF8Bytes on a valid UTF-8
// boundary without appending ellipsis, keeping cursor and truncation flags
// consistent with the active delivery mode.
func (a *PanelActivity) TrimPreview(maxUTF8Bytes int) {
	if maxUTF8Bytes < 0 {
		maxUTF8Bytes = 0
	}
	if maxUTF8Bytes >= len(a.Preview) {
		return
	}
	n := clampUTF8String(a.Preview, maxUTF8Bytes)
	a.Preview = a.Preview[:n]
	if a.previewSegment == 0 || a.previewLegacyMode {
		a.PreviewDelta = false
		a.PreviewCursor = ""
		a.PreviewHasMore = false
		a.PreviewTruncated = true
		return
	}
	deliveredEnd := a.previewStartOffset + n
	a.PreviewCursor = formatPreviewCursor(a.previewSegment, deliveredEnd)
	a.PreviewHasMore = deliveredEnd < a.previewTotalBytes
	a.PreviewTruncated = a.previewSourceTruncated && !a.PreviewHasMore
}

// PanelActivity is an in-memory supplement for a turn already verified via
// PanelTurn. It reads a bounded preview slice and preceding commentary in one snapshot.
func (s *Service) PanelActivity(turnID string, opts PanelActivityOptions) (PanelActivity, error) {
	if opts.AfterCommentarySeq < 0 {
		return PanelActivity{}, core.Fail("invalid_parameters", "Commentary sequence must be non-negative")
	}
	if opts.PreviewMode != "" && opts.PreviewMode != PanelPreviewModeIncremental && opts.PreviewMode != PanelPreviewModeSkip {
		return PanelActivity{}, core.Fail("invalid_parameters", "Unsupported preview mode")
	}
	var reqSeg uint64
	var reqOffset int
	hasCursor := opts.PreviewCursor != ""
	if hasCursor {
		if opts.PreviewMode != PanelPreviewModeIncremental {
			return PanelActivity{}, core.Fail("invalid_parameters", "Preview cursor requires incremental preview mode")
		}
		var err error
		reqSeg, reqOffset, err = parsePreviewCursor(opts.PreviewCursor)
		if err != nil {
			return PanelActivity{}, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := PanelActivity{Commentaries: []PanelCommentary{}}
	comments := s.turnCommentaries[turnID]
	if rt := s.activeTurns[turnID]; rt != nil {
		comments = rt.commentaries
		if opts.PreviewMode != PanelPreviewModeSkip && rt.preview != nil && rt.preview.active {
			if err := fillPanelPreview(&out, rt.preview, opts.PreviewMode == "", hasCursor, reqSeg, reqOffset); err != nil {
				return PanelActivity{}, err
			}
		}
	}
	for _, comment := range comments {
		if comment.Seq > opts.AfterCommentarySeq {
			out.Commentaries = append(out.Commentaries, PanelCommentary{
				Seq: comment.Seq, ItemID: comment.itemID, Text: comment.Text, Truncated: comment.sourceTruncated,
			})
		}
	}
	return out, nil
}

func fillPanelPreview(out *PanelActivity, p *panelPreview, legacy, hasCursor bool, reqSeg uint64, reqOffset int) error {
	buf := p.text.String()
	total := len(buf)
	startOffset := 0
	isDelta := false
	if !legacy && hasCursor && reqSeg == p.segmentSeq {
		if reqOffset > total {
			return core.Fail("invalid_parameters", "Preview cursor offset exceeds current buffer")
		}
		if reqOffset > 0 && reqOffset < total && !utf8.RuneStart(buf[reqOffset]) {
			return core.Fail("invalid_parameters", "Preview cursor offset does not align with a UTF-8 character boundary")
		}
		startOffset = reqOffset
		isDelta = true
	}
	rem := buf[startOffset:]
	take := clampUTF8String(rem, maxPanelPreviewChunkBytes)
	deliveredEnd := startOffset + take
	hasMore := deliveredEnd < total

	out.PreviewID = p.id
	out.Preview = strings.Clone(rem[:take])
	out.PreviewRevision = p.revision
	out.previewSegment = p.segmentSeq
	out.previewStartOffset = startOffset
	out.previewTotalBytes = total
	out.previewSourceTruncated = p.truncated
	out.previewLegacyMode = legacy

	if legacy {
		out.PreviewDelta = false
		out.PreviewCursor = ""
		out.PreviewHasMore = false
		out.PreviewTruncated = p.truncated || hasMore
		return nil
	}
	out.PreviewDelta = isDelta
	out.PreviewCursor = formatPreviewCursor(p.segmentSeq, deliveredEnd)
	out.PreviewHasMore = hasMore
	out.PreviewTruncated = p.truncated && !hasMore
	return nil
}
