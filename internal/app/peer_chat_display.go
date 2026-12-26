package app

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

// The same projection runs on both sides of /v2/chat. Build fresh slices so a
// peer read cannot remove blocks or approval information from B's local view.
func filterPeerDisplay(resp *conversation.Response) {
	if resp.Page != nil {
		page := *resp.Page
		page.Messages = make([]conversation.Message, 0, len(resp.Page.Messages))
		for _, m := range resp.Page.Messages {
			if visible, ok := peerMessage(m); ok {
				page.Messages = append(page.Messages, visible)
			}
		}
		// Offsets and cursors refer to the native history, including hidden rows.
		resp.Page = &page
	}
	if resp.Live != nil {
		if m, ok := peerMessage(*resp.Live); ok {
			resp.Live = &m
		} else {
			resp.Live = nil
		}
	}
	if activities := resp.Activities; activities != nil {
		resp.Activities = nil
		if resp.Turn == nil || resp.Turn.ID == "" {
			return
		}
		page := &wire.ToolActivityPage{Next: activities.Next, Items: []wire.ToolActivity{}}
		for _, item := range activities.Items {
			if item.Turn != resp.Turn.ID {
				continue
			}
			if tool, ok := peerTool(item); ok {
				page.Items = append(page.Items, tool)
			}
		}
		resp.Activities = page
	}
}

func peerMessage(m conversation.Message) (conversation.Message, bool) {
	if m.Role != "assistant" && m.Role != "user" {
		return conversation.Message{}, false
	}
	blocks := make([]conversation.Block, 0, len(m.Blocks))
	visible := false
	for _, b := range m.Blocks {
		switch {
		case b.Type == "text" && b.Tool == nil && b.Image == nil:
			blocks = append(blocks, b)
			visible = visible || m.Truncated || b.Truncated || strings.TrimSpace(b.Text) != ""
		case b.Type == "file" && b.Tool == nil && b.Image != nil && validPeerFile(*b.Image):
			blocks = append(blocks, conversation.Block{Type: "file", Image: b.Image})
			visible = true
		case b.Type == "image" && b.Tool == nil && (b.Image == nil || b.Image.Kind != "file" && wire.ValidID(b.Image.ID)):
			// Only a display reference travels with the timeline. Reading the
			// bytes requires a separate check of this conversation's ownership.
			// A nil image is the runtime's missing-attachment placeholder.
			blocks = append(blocks, conversation.Block{Type: "image", Image: b.Image})
			visible = true
		case m.Role == "assistant" && b.Type == "tool" && b.Tool != nil:
			if m.Turn != "" && b.Tool.Turn != "" && m.Turn != b.Tool.Turn {
				continue
			}
			if tool, ok := peerTool(*b.Tool); ok {
				blocks = append(blocks, conversation.Block{Type: "tool", Tool: &tool})
				visible = true
			}
		}
	}
	m.Blocks = blocks
	return m, visible
}

// These are display fields, not an Operation. In particular, approval targets,
// command previews, free-form progress and workspace details stay on the owner.
func peerTool(item wire.ToolActivity) (wire.ToolActivity, bool) {
	if item.ID == "" || item.Tool == "" {
		return wire.ToolActivity{}, false
	}
	out := wire.ToolActivity{ID: item.ID, Turn: item.Turn, Tool: item.Tool, Sequence: item.Sequence}
	switch item.Tool {
	case "ls", "read", "write", "edit", "apply_patch":
		// Older transcripts use these built-in aliases, also known to the UI.
	default:
		if desc, ok := workspace.LookupDescriptor(item.Tool); !ok || !desc.Assistant {
			// Do not publish private integration or server names.
			out.Tool = "tool"
		}
	}
	switch item.State {
	case "queued", "started", "awaiting_approval", "completed", "failed", "denied", "cancelled", "reconciled":
		out.State = item.State
	default:
		out.State = "unknown"
	}
	if out.Tool != "web_fetch" || out.State == "completed" {
		out.Summary = peerToolSummary(out.Tool, item.Summary)
	}
	return out, true
}

var (
	peerSearchWords = regexp.MustCompile(`^"[\p{L}\p{N} ]{1,56}"$`)
	peerWebSite     = regexp.MustCompile(`(?i)^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
)

// The chat bridge already redacts and bounds local summaries. Only share
// simple quoted search words or a site name, never the full local summary by default.
func peerToolSummary(tool, summary string) string {
	switch tool {
	case "web_search":
		if len(summary) <= 130 && peerSearchWords.MatchString(summary) {
			return summary
		}
	case "web_fetch":
		if len(summary) > workspace.MaxSummaryBytes {
			return ""
		}
		u, err := url.Parse("//" + summary)
		if err != nil || u.User != nil || !peerWebSite.MatchString(u.Hostname()) {
			return ""
		}
		host := strings.ToLower(u.Hostname())
		for _, domain := range []string{"local", "internal", "localhost", "ts.net", "lan", "home.arpa", "corp"} {
			if host == domain || strings.HasSuffix(host, "."+domain) {
				return ""
			}
		}
		return host
	}
	return ""
}
