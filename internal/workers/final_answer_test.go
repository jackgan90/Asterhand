package workers

import "testing"

func TestSelectFinalAnswerRules(t *testing.T) {
	// 1. Commentary + tool + final_answer -> picks final_answer only.
	ans, src, avail, partial := SelectFinalAnswer(TurnCompleted, []NativeItem{
		{ItemID: "i1", Type: "agentMessage", Phase: "commentary", Text: "Checking files..."},
		{ItemID: "i2", Type: "commandExecution", Text: "git diff"},
		{ItemID: "i3", Type: "agentMessage", Phase: "final_answer", Text: "Finding 1: fix nil guard."},
		{ItemID: "i3", Type: "agentMessage", Phase: "final_answer", Text: "Finding 1: fix nil guard."}, // duplicate itemId deduped
	})
	if !avail || src != AnswerSourceFinal || ans != "Finding 1: fix nil guard." || partial != "" {
		t.Fatalf("unexpected final_answer result: ans=%q src=%q avail=%v partial=%q", ans, src, avail, partial)
	}

	// 2. Mixed phase: commentary followed by untagged final assistant reply -> picks untagged reply!
	ans, src, avail, _ = SelectFinalAnswer(TurnCompleted, []NativeItem{
		{ItemID: "i1", Type: "agentMessage", Phase: "commentary", Text: "Inspecting plan..."},
		{ItemID: "i2", Type: "agentMessage", Phase: "", Text: "Plan looks solid except step 3."},
	})
	if !avail || src != AnswerSourceFallback || ans != "Plan looks solid except step 3." {
		t.Fatalf("unexpected mixed-phase result: ans=%q src=%q avail=%v", ans, src, avail)
	}

	// 3. Only commentary -> answer_available=false.
	ans, src, avail, _ = SelectFinalAnswer(TurnCompleted, []NativeItem{
		{ItemID: "i1", Type: "agentMessage", Phase: "commentary", Text: "Still thinking"},
	})
	if avail || src != AnswerSourceNone || ans != "" {
		t.Fatalf("expected unavailable for commentary-only: ans=%q src=%q avail=%v", ans, src, avail)
	}

	// 4. partial_answer followed by interrupted -> NEVER promoted to final answer!
	ans, src, avail, partial = SelectFinalAnswer(TurnInterrupted, []NativeItem{
		{ItemID: "i1", Type: "agentMessage", Phase: "partial_answer", Text: "Halfway review text"},
	})
	if avail || src != AnswerSourceNone || ans != "" || partial != "Halfway review text" {
		t.Fatalf("interrupted partial_answer must stay partial: ans=%q src=%q avail=%v partial=%q", ans, src, avail, partial)
	}
}
