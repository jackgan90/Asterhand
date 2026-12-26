package workers

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestCloneAndCompactInteractionDetailsContract(t *testing.T) {
	origEscAt := time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC)
	escAt := origEscAt
	// 3 leading spaces + 67 Chinese runes (201 bytes) + trailing spaces crosses the 200-byte UTF-8 boundary mid-rune.
	longSummary := "   " + strings.Repeat("中", 67) + "尾  "
	longReason := "  " + strings.Repeat("理", 68) + "  "
	longNote := "\t" + strings.Repeat("注", 68) + "\t"

	orig := &InteractionView{
		RequestID:      "req_1",
		Kind:           InteractionInput,
		WorkerID:       "wkr_1",
		TurnID:         "turn_1",
		Summary:        longSummary,
		Command:        "go test ./...",
		Paths:          []string{"internal/a.go", "internal/b.go"},
		Reason:         longReason,
		EscalationNote: longNote,
		EscalateAt:     &escAt,
		Questions: []InteractionQuestion{
			{
				ID:       "q1",
				Question: "选择方案",
				Required: true,
				Options: []InteractionOption{
					{Label: "方案A", Description: "保留原语义"},
					{Label: "方案B", Description: "仅裁剪"},
				},
			},
		},
	}

	// Clone must isolate slices, nested question options, and EscalateAt pointer.
	cloned := CloneInteractionView(orig)
	if cloned.EscalateAt == orig.EscalateAt {
		t.Fatal("EscalateAt shares the original pointer")
	}
	cloned.Paths[0] = "mutated.go"
	cloned.Questions[0].Options[0].Label = "mutated"
	*cloned.EscalateAt = origEscAt.Add(time.Hour)
	if orig.Paths[0] != "internal/a.go" || orig.Questions[0].Options[0].Label != "方案A" || !orig.EscalateAt.Equal(origEscAt) {
		t.Fatalf("CloneInteractionView shared mutable backing state with original: %+v", orig)
	}

	// Step 1 (workers batch compaction, dropQuestions=false): trims leading/trailing whitespace via truncateSummary,
	// clamps Chinese text cleanly on UTF-8 boundary, preserves Questions, and emits input-specific batch hint.
	inputKeepQ := CloneInteractionView(orig)
	compactInteractionDetails(inputKeepQ, "wkr_1", "turn_1", false)
	if !inputKeepQ.DetailsTruncated {
		t.Fatal("expected DetailsTruncated=true")
	}
	if inputKeepQ.Command != "" || len(inputKeepQ.Paths) != 0 {
		t.Fatalf("expected Command and Paths cleared, got cmd=%q paths=%v", inputKeepQ.Command, inputKeepQ.Paths)
	}
	wantSummary := strings.Repeat("中", 66) + "..."
	if inputKeepQ.Summary != wantSummary || !utf8.ValidString(inputKeepQ.Summary) {
		t.Fatalf("workers summary = %q (len=%d), want %q", inputKeepQ.Summary, len(inputKeepQ.Summary), wantSummary)
	}
	if strings.HasPrefix(inputKeepQ.Reason, " ") || !utf8.ValidString(inputKeepQ.Reason) || !strings.HasSuffix(inputKeepQ.Reason, "...") {
		t.Fatalf("workers reason should trim whitespace and clamp UTF-8 cleanly: %q", inputKeepQ.Reason)
	}
	if strings.HasPrefix(inputKeepQ.EscalationNote, "\t") || !utf8.ValidString(inputKeepQ.EscalationNote) || !strings.HasSuffix(inputKeepQ.EscalationNote, "...") {
		t.Fatalf("workers escalation_note should trim whitespace and clamp UTF-8 cleanly: %q", inputKeepQ.EscalationNote)
	}
	if len(inputKeepQ.Questions) != 1 || len(inputKeepQ.Questions[0].Options) != 2 {
		t.Fatalf("dropQuestions=false must retain nested Questions/Options, got %+v", inputKeepQ.Questions)
	}
	wantInputHint := interactionInspectHint("wkr_1", "turn_1", InteractionInput)
	if inputKeepQ.InspectHint != wantInputHint {
		t.Fatalf("input batch hint = %q, want %q", inputKeepQ.InspectHint, wantInputHint)
	}

	// Step 2 (dropQuestions=true): removes Questions while preserving original untouched.
	inputDropQ := CloneInteractionView(orig)
	compactInteractionDetails(inputDropQ, "wkr_1", "turn_1", true)
	if len(inputDropQ.Questions) != 0 || !inputDropQ.DetailsTruncated {
		t.Fatalf("dropQuestions=true must clear Questions and set DetailsTruncated: %+v", inputDropQ)
	}

	// Approval kind must emit approval-specific batch hint, and short whitespace-padded text must still trigger TrimSpace compaction.
	approval := &InteractionView{
		RequestID: "req_2",
		Kind:      InteractionApproval,
		WorkerID:  "wkr_1",
		TurnID:    "turn_2",
		Summary:   "  短审批说明  ",
	}
	approvalCopy := CloneInteractionView(approval)
	compactInteractionDetails(approvalCopy, "wkr_1", "turn_2", true)
	if !approvalCopy.DetailsTruncated || approvalCopy.Summary != "短审批说明" {
		t.Fatalf("approval short whitespace summary expected trimmed+truncated, got %+v", approvalCopy)
	}
	wantApprovalHint := interactionInspectHint("wkr_1", "turn_2", InteractionApproval)
	if approvalCopy.InspectHint != wantApprovalHint || wantApprovalHint == wantInputHint {
		t.Fatalf("approval batch hint = %q, want %q (distinct from input hint)", approvalCopy.InspectHint, wantApprovalHint)
	}

	// Original must remain completely unmodified.
	if orig.Command != "go test ./..." || len(orig.Paths) != 2 || orig.Summary != longSummary || len(orig.Questions) != 1 || orig.DetailsTruncated || orig.InspectHint != "" {
		t.Fatalf("original InteractionView was mutated: %+v", orig)
	}
}
