package workers

// CompactInteractionOptions configures text trimming, question retention, and
// truncation hint generation for CompactInteractionView.
type CompactInteractionOptions struct {
	DropQuestions bool
	TrimText      func(text string, maxBytes int) string
	TruncatedHint func(view InteractionView) string
}

// CloneInteractionView returns a deep copy of v, duplicating slices and pointer fields.
func CloneInteractionView(v *InteractionView) *InteractionView {
	if v == nil {
		return nil
	}
	cp := *v
	if len(v.Paths) > 0 {
		cp.Paths = append([]string(nil), v.Paths...)
	}
	if len(v.Questions) > 0 {
		qs := make([]InteractionQuestion, len(v.Questions))
		for i, q := range v.Questions {
			if len(q.Options) > 0 {
				q.Options = append([]InteractionOption(nil), q.Options...)
			}
			qs[i] = q
		}
		cp.Questions = qs
	}
	if v.EscalateAt != nil {
		t := *v.EscalateAt
		cp.EscalateAt = &t
	}
	return &cp
}

// CompactInteractionView trims or omits heavy fields on pi in place to fit a
// response budget, returning true when any field was modified.
func CompactInteractionView(pi *InteractionView, opts CompactInteractionOptions) bool {
	if pi == nil {
		return false
	}
	trim := opts.TrimText
	if trim == nil {
		trim = truncateSummary
	}
	changed := false
	if pi.Command != "" {
		pi.Command = ""
		changed = true
	}
	if len(pi.Paths) > 0 {
		pi.Paths = nil
		changed = true
	}
	if s := trim(pi.Summary, 200); s != pi.Summary {
		pi.Summary = s
		changed = true
	}
	if r := trim(pi.Reason, 200); r != pi.Reason {
		pi.Reason = r
		changed = true
	}
	if n := trim(pi.EscalationNote, 200); n != pi.EscalationNote {
		pi.EscalationNote = n
		changed = true
	}
	if opts.DropQuestions && len(pi.Questions) > 0 {
		pi.Questions = nil
		changed = true
	}
	if changed {
		pi.DetailsTruncated = true
		if opts.TruncatedHint != nil {
			pi.InspectHint = opts.TruncatedHint(*pi)
		}
	}
	return changed
}
