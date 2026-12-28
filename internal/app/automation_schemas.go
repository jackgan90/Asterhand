package app

import (
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/launch"
	"github.com/jackgan90/Asterhand/internal/notifications"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/quickinput"
)

func resultObject(text, flags, numbers string, extra map[string]any) map[string]any {
	props := map[string]any{}
	for _, group := range []struct{ names, kind string }{{text, "string"}, {flags, "boolean"}, {numbers, "integer"}} {
		for _, name := range strings.Fields(group.names) {
			props[name] = map[string]any{"type": group.kind}
		}
	}
	for name, schema := range extra {
		props[name] = schema
	}
	return map[string]any{"type": "object", "properties": props}
}

func arrayOf(schema map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": schema}
}

func schemaString() map[string]any { return map[string]any{"type": "string"} }
func schemaObject() map[string]any { return map[string]any{"type": "object"} }

func fragmentResultSchema() map[string]any {
	return resultObject("format text offset next", "complete", "", nil)
}

func capabilitiesResultSchema() map[string]any {
	return resultObject("api_version node_id instance_id caller_id policy_revision cli_path", "desktop_panel_enabled", "server_time_ms", map[string]any{
		"roles":      arrayOf(schemaString()),
		"toolsets":   schemaObject(),
		"operations": arrayOf(resultObject("name role toolset", "write batch", "", nil)),
		"limits":     schemaObject(),
	})
}

func nodeViewResultSchema() map[string]any {
	return resultObject("node_id name version checked_at automation_api roles_revision", "cached allow_chat allow_execute", "age_seconds protocol", map[string]any{
		"online":       map[string]any{"type": []string{"boolean", "string"}},
		"capabilities": schemaObject(),
		"roles":        arrayOf(automation.Schema[wire.RoleChoice]()),
	})
}

func chatViewResultSchema() map[string]any {
	return resultObject("connection active_conversation_id next", "can_send busy", "", map[string]any{
		"target":       automation.Schema[conversation.Target](),
		"capabilities": automation.Schema[conversation.Capabilities](),
		"conversation": automation.Schema[conversation.Conversation](),
		"turn":         schemaObject(),
		"live":         automation.Schema[conversation.Message](),
		"page":         automation.Schema[conversation.Page](),
		"fragment":     automation.Schema[conversation.Fragment](),
		"queue":        schemaObject(),
		"queue_item":   schemaObject(),
	})
}

func nodeChatReadResultSchema() map[string]any {
	return resultObject("target_node_id conversation_id turn_operation_id connection", "can_send busy", "next_offset", map[string]any{
		"media":         automation.Schema[conversation.ImageResult](),
		"activities":    resultObject("", "", "next", map[string]any{"items": arrayOf(automation.Schema[wire.ToolActivity]())}),
		"target":        automation.Schema[conversation.Target](),
		"capabilities":  automation.Schema[conversation.Capabilities](),
		"conversation":  automation.Schema[conversation.Conversation](),
		"conversations": arrayOf(automation.Schema[conversation.Conversation]()),
		"turn":          schemaObject(),
		"queue_item":    schemaObject(),
		"live":          automation.Schema[conversation.Message](),
		"page":          automation.Schema[conversation.Page](),
		"fragment":      automation.Schema[conversation.Fragment](),
		"results":       automation.Schema[conversation.ResultPage](),
	})
}

func nodeSettingsResultSchema() map[string]any {
	return resultObject("revision name provider model", "name_default", "", nil)
}

func settingsGetResultSchema() map[string]any {
	return resultObject("", "", "", map[string]any{
		"node":             nodeSettingsResultSchema(),
		"desktop":          automation.Schema[quickinput.Status](),
		"capture":          automation.Schema[quickinput.CaptureStatus](),
		"desktop_shortcut": automation.Schema[launch.ShortcutStatus](),
		"auto_start":       automation.Schema[launch.AutoStartStatus](),
		"notifications":    automation.Schema[notifications.Status](),
	})
}

func batchGetResultSchema() map[string]any {
	return resultObject("batch_id next", "complete", "", map[string]any{
		"items": arrayOf(resultObject("operation_id state", "", "", map[string]any{
			"receipt": automation.Schema[operations.Receipt](),
		})),
	})
}

func readManyResultSchema() map[string]any {
	return resultObject("next", "", "", map[string]any{
		"items": arrayOf(resultObject("", "", "index", map[string]any{
			"response": automation.Schema[automation.Response](),
		})),
	})
}
