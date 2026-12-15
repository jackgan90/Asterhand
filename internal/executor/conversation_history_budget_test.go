package executor

import (
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"strings"
	"testing"
)

func TestHistoryStateBeforeOptionalDetails(t *testing.T) {
	blocks := make([]conversation.Block, 3)
	var pending []historyToolUpdate
	for i := range blocks {
		blocks[i].Tool = &wire.ToolActivity{ID: string(rune('a' + i)), State: "started"}
		pending = append(pending, historyToolUpdate{&blocks[i], wire.ToolActivity{Sequence: int64(1000 + i), State: "completed", Detail: strings.Repeat("d", 48)}})
	}
	enrichWithinBudget(pending, 67)
	for i, b := range blocks {
		if b.Tool.Sequence != int64(1000+i) || b.Tool.State != "completed" || b.Tool.Detail != "" {
			t.Fatalf("wrong budget priority: %+v", b.Tool)
		}
	}
}
