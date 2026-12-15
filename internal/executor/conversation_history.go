package executor

import (
	"encoding/json"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

// The native transcript determines display order. The workspace journal may
// enrich that same call with an observed result, never add or reorder messages.
func enrichHistoryTools(page *conversation.Page, conversationID string, files *workspace.Service) {
	encoded, err := json.Marshal(page)
	if err != nil {
		return
	}
	// Leave space for the enclosing conversation and automation response.
	remaining := conversation.PageBytes - len(encoded) - 4096
	var updates []historyToolUpdate
	for i := range page.Messages {
		message := &page.Messages[i]
		for j := range message.Blocks {
			block := &message.Blocks[j]
			if block.Type != "tool" || block.Tool == nil || message.Turn == "" {
				continue
			}
			op, err := files.Operation(block.Tool.ID)
			if err != nil || op.Scope.Conversation != conversationID || op.Scope.Turn != message.Turn || op.Tool != block.Tool.Tool {
				continue
			}
			updates = append(updates, historyToolUpdate{block, conversation.ProjectToolActivity(op)})
		}
	}
	enrichWithinBudget(updates, remaining)
}

type historyToolUpdate struct {
	block     *conversation.Block
	projected wire.ToolActivity
}

// Reserve the ordered state of every tool before spending space on optional
// progress. Earlier, verbose tools must not crowd out later completions.
func enrichWithinBudget(updates []historyToolUpdate, remaining int) {
	if remaining < 0 {
		return
	}
	for _, u := range updates {
		core := *u.block.Tool
		if !(core.State == "failed" && u.projected.State == "completed") {
			core.State = u.projected.State
		}
		core.Sequence = u.projected.Sequence
		before, _ := json.Marshal(u.block.Tool)
		after, _ := json.Marshal(core)
		if delta := len(after) - len(before); delta <= remaining {
			u.block.Tool = &core
			remaining -= delta
		}
	}
	for _, u := range updates {
		activity := *u.block.Tool
		p := u.projected
		if activity.Summary == "" {
			activity.Summary = p.Summary
		}
		activity.ApprovalMode, activity.Detail = p.ApprovalMode, p.Detail
		activity.Approval, activity.Progress = p.Approval, p.Progress
		before, _ := json.Marshal(u.block.Tool)
	optional:
		for {
			after, _ := json.Marshal(activity)
			if delta := len(after) - len(before); delta <= remaining {
				u.block.Tool = &activity
				remaining -= delta
				break
			}
			switch {
			case activity.Approval != nil && activity.Approval.CommandPreview != "":
				approval := *activity.Approval
				approval.CommandPreview = ""
				activity.Approval = &approval
			case len(activity.Progress) > 0:
				activity.Progress = nil
			case activity.Approval != nil:
				activity.Approval = nil
			case activity.ApprovalMode != "" || activity.Detail != "":
				activity.ApprovalMode, activity.Detail = "", ""
			case activity.Summary != u.block.Tool.Summary:
				activity.Summary = u.block.Tool.Summary
			default:
				break optional
			}
		}
	}
}

func hasHistoryTools(page conversation.Page) bool {
	for _, message := range page.Messages {
		for _, block := range message.Blocks {
			if block.Type == "tool" && block.Tool != nil {
				return true
			}
		}
	}
	return false
}
