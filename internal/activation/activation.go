// Package activation lets local launchers focus one node's management window.
// The only accepted input is a navigation target, never a management operation.
package activation

import (
	"errors"
	"regexp"
)

var (
	ErrUnsupported   = errors.New("unsupported")
	ErrInvalidTarget = errors.New("invalid_target")
	ErrUnavailable   = errors.New("desktop_unavailable")
)

// Target{} requests focus without changing the open view or editor.
type Target struct {
	View      string `json:"view,omitempty"`
	CommandID string `json:"command_id,omitempty"`
}

// Match the command wire format without depending on the command domain.
var commandID = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,64}$`)

func (t Target) Valid() bool {
	switch t.View {
	case "", "nodes", "workers":
		return t.CommandID == ""
	case "commands", "settings":
		return t.CommandID == "" || commandID.MatchString(t.CommandID)
	}
	return false
}
