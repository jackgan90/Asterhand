package logwindow

import (
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/i18n"
	commandswire "github.com/jackgan90/Asterhand/internal/localcommands/wire"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

// The log page has its own v1 bridge. Only the shape of the chrome descriptor
// is shared with the management page, never its session or capabilities.
type logChrome struct {
	ControlsPosition  string `json:"controls_position"`
	TitlebarInsetLeft int    `json:"titlebar_inset_left"`
}

type logInit struct {
	Kind        string    `json:"kind"`
	Epoch       string    `json:"generation"`
	CommandID   string    `json:"command_id"`
	RunID       string    `json:"run_id"`
	Theme       string    `json:"theme"`
	Locale      string    `json:"locale"`
	Platform    string    `json:"platform"`
	Chrome      logChrome `json:"chrome"`
	WindowState string    `json:"window_state"`
}

type logStateUpdate struct {
	Kind        string `json:"kind"`
	WindowState string `json:"window_state"`
}

func windowState(maximized bool) string {
	if maximized {
		return "maximized"
	}
	return "normal"
}

type logBridgeMsg struct {
	Version int                   `json:"version"`
	Kind    string                `json:"kind"`
	Epoch   string                `json:"generation"`
	ID      string                `json:"id,omitempty"`
	Command *commandswire.Request `json:"command,omitempty"`
	Action  string                `json:"action,omitempty"`
}

// Accept exact, unique envelope keys. In particular, even a null command or
// an empty id must not accompany a local window action.
func decodeLogBridgeMessage(raw string) (logBridgeMsg, error) {
	var m logBridgeMsg
	if len(raw) > 128*1024 || !utf8.ValidString(raw) || !hostipc.PairedSurrogates(raw) {
		return m, i18n.Err("err.quickinput.bridge_size_unicode")
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return m, i18n.Err("err.quickinput.bridge_schema")
	}
	fields := map[string]any{
		"version": &m.Version, "kind": &m.Kind, "generation": &m.Epoch,
		"id": &m.ID, "command": &m.Command, "action": &m.Action,
	}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] == nil || d.Decode(fields[name]) != nil {
			return m, i18n.Err("err.quickinput.bridge_schema")
		}
		delete(fields, name)
	}
	if _, err := d.Token(); err != nil || d.Decode(new(any)) != io.EOF || m.Version != 1 {
		return m, i18n.Err("err.quickinput.bridge_schema")
	}
	if !m.validFields(fields["id"] == nil, fields["command"] == nil, fields["action"] == nil) {
		return m, i18n.Err("err.quickinput.bridge_cmd_fields")
	}
	return m, nil
}

func (m logBridgeMsg) validFields(id, command, action bool) bool {
	if m.Kind == "ready" {
		return m.Epoch == "" && !id && !command && !action
	}
	if m.Epoch == "" {
		return false
	}
	switch m.Kind {
	case "initialized":
		return !id && !command && !action
	case "command":
		return commandswire.ValidID(m.ID) && m.Command != nil && !action
	case "window_action":
		switch m.Action {
		case "minimize", "maximize_toggle", "close", "start_drag":
			return !id && !command
		}
	}
	return false
}
