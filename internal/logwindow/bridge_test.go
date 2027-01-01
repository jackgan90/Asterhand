package logwindow

import (
	"fmt"
	"strings"
	"testing"
)

func TestLogWindowActionsOnlyAcceptLocalFields(t *testing.T) {
	const prefix = `{"version":1,"kind":"window_action","generation":"page",`
	for _, action := range []string{"close", "start_drag", "minimize", "maximize_toggle"} {
		got, err := decodeLogBridgeMessage(prefix + fmt.Sprintf(`"action":%q}`, action))
		if err != nil || got.Epoch != "page" || got.Kind != "window_action" || got.Action != action || got.Command != nil {
			t.Errorf("action=%s got=%+v err=%v", action, got, err)
		}
	}
	for _, fields := range []string{
		`"action":""`, `"action":"stop"`, `"action":"stop_all"`, `"action":"open_chat"`,
		`"action":"placement"`, `"action":"close","placement":{}`, `"action":"close","command":null`,
		`"action":"close","id":""`, `"action":"close","command":{"action":"stop"}`,
		`"action":"close","action":"minimize"`, `"Action":"close"`, `"action":null`, `"action":{ "action":"close" }`,
	} {
		if _, err := decodeLogBridgeMessage(prefix + fields + "}"); err == nil {
			t.Errorf("accepted foreign fields %s", fields)
		}
	}
	const closeMessage = prefix + `"action":"close"}`
	for _, raw := range []string{
		`{"version":1,"kind":"window_action","action":"close"}`,
		`{"version":1,"kind":"initialized","generation":"page","action":"close"}`,
		`{"version":1,"kind":"ready","action":"close"}`,
		`{"version":1,"kind":"request","generation":"page","op":"commands.get"}`,
		strings.Replace(closeMessage, "window_action", "command", 1),
		strings.Replace(closeMessage, "1", "2", 1), closeMessage + "{}",
	} {
		if _, err := decodeLogBridgeMessage(raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestLogBridgePreservesReadAndStopEnvelopes(t *testing.T) {
	for _, action := range []string{"runs", "status", "read_log", "tail_log", "stop", "stop_all"} {
		raw := fmt.Sprintf(`{"version":1,"kind":"command","generation":"page","id":"1234567890abcdef","command":{"action":%q,"command_id":"abcdefghijklmnop"}}`, action)
		m, err := decodeLogBridgeMessage(raw)
		if err != nil || m.Command == nil || m.Command.Action != action || m.Action != "" {
			t.Errorf("action=%s got=%+v err=%v", action, m, err)
		}
	}
}
