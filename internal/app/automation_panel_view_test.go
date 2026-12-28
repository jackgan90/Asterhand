package app

import (
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/workers"
)

func TestCodexPanelViewFiltersSecretQuestionsAndKeepsApprovals(t *testing.T) {
	v := panelDetailView{Turn: workers.Turn{ID: "t", Progress: "hidden summary"}}
	v.selectInteractions([]workers.InteractionView{
		{TurnID: "different", Summary: "hidden other thread"},
		{TurnID: "t", Kind: workers.InteractionApproval, RequestID: "ask", Command: "read example.txt"},
		{TurnID: "t", Kind: workers.InteractionInput, Summary: "hidden question",
			Questions: []workers.InteractionQuestion{{Question: "hidden", IsSecret: true, Options: []workers.InteractionOption{{Label: "hidden"}}}}},
	})
	if !v.HasSecretInput || len(v.Interactions) != 1 || v.Interactions[0].RequestID != "ask" || strings.Contains(string(compactResult(v)), "hidden") {
		t.Fatal("secret or unrelated interaction disclosed, or approval omitted")
	}
}

func TestCodexPanelViewPreservesCommentaryCursorWithinBudget(t *testing.T) {
	v := panelDetailView{Turn: workers.Turn{ID: "t"}}
	v.Activity.Preview = strings.Repeat("<", 16<<10)
	for i := int64(1); i <= 20; i++ {
		v.Activity.Commentaries = append(v.Activity.Commentaries, workers.PanelCommentary{Seq: i, Text: strings.Repeat("&", 2048)})
	}
	v.fitActivity()
	page := v.Activity.Commentaries
	if !v.Activity.PreviewTruncated || len(page) == 0 || len(page) >= 20 || serializedJSONBytes(v) >= automation.MaxResponse {
		t.Fatalf("unbounded panel detail or missing cursor: count=%d bytes=%d", len(page), serializedJSONBytes(v))
	}
	for i, c := range page {
		if c.Seq != int64(i+1) {
			t.Fatalf("missing seq %d", i+1)
		}
	}
}
