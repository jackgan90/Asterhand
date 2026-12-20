package app

import (
	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	convwire "github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/drafts"
	"github.com/jackgan90/Asterhand/internal/localcommands/wire"
)

func (a *App) validateLiveTarget(kind string, t drafts.Target) error {
	if t.Kind != "" && t.Kind != kind {
		return automation.Fail("invalid_parameters", "Mismatched draft target")
	}
	want := drafts.Target{Kind: kind, Node: t.Node, Baseline: t.Baseline}
	if t.Node == "" || len(t.Baseline) > 128 {
		return automation.Fail("invalid_parameters", "Invalid draft target or baseline")
	}
	switch kind {
	case "command":
		want.Command = t.Command
		if t.Command != "" && !wire.ValidID(t.Command) || t.Command != "" && t.Baseline == "" {
			return automation.Fail("invalid_parameters", "Existing commands require an identity and baseline")
		}
	case "chat":
		want.Conversation, want.Role = t.Conversation, t.Role
		if t.Conversation != "" && !conversation.ValidID(t.Conversation) || !convwire.ValidRoleID(t.Role) {
			return automation.Fail("invalid_parameters", "Invalid conversation target")
		}
	case "settings":
		want.Settings = t.Settings
		if t.Baseline == "" || t.Settings != "node" && t.Settings != "desktop" && t.Settings != "capture" {
			return automation.Fail("invalid_parameters", "Settings require an object and baseline")
		}
	default:
		return automation.Fail("invalid_parameters", "Unknown draft type")
	}
	t.Kind = kind
	if t != want {
		return automation.Fail("invalid_parameters", "Draft target contains fields belonging to another operation")
	}
	return nil
}
