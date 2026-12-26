package quickinput

import (
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/editors"
	"github.com/jackgan90/Asterhand/internal/i18n"
	commandswire "github.com/jackgan90/Asterhand/internal/localcommands/wire"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

type bridgeMessage struct {
	Capture     *hostipc.CapturePacket `json:"capture,omitempty"`
	Edge        int                    `json:"edge,omitempty"`
	Split       int                    `json:"split,omitempty"`
	Version     int                    `json:"version"`
	Kind        string                 `json:"kind"`
	Epoch       string                 `json:"generation"`
	Revision    uint64                 `json:"revision"`
	Text        string                 `json:"text"`
	ID          string                 `json:"id"`
	Height      int                    `json:"height,omitempty"`
	Expanded    bool                   `json:"expanded,omitempty"`
	Chat        *wire.Request          `json:"chat,omitempty"`
	Command     *commandswire.Request  `json:"command,omitempty"`
	EditorReply *editors.Reply         `json:"editor_reply,omitempty"`
}

func decodeBridgeMessage(raw string) (bridgeMessage, error) {
	var message bridgeMessage
	if len(raw) > 128*1024 || !utf8.ValidString(raw) || !pairedSurrogates(raw) {
		return message, i18n.Err("err.quickinput.bridge_size_unicode")
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&message); err != nil {
		return message, err
	}
	if d.Decode(new(any)) != io.EOF || message.Version != 1 {
		return message, i18n.Err("err.quickinput.bridge_schema")
	}
	if (message.Capture != nil) != (message.Kind == "capture") || message.Capture != nil &&
		(!message.Capture.Valid(true) || message.Capture.Focus != nil || message.Capture.Op == "prepared" || message.Capture.Op == "record_offer" ||
			message.Chat != nil || message.Command != nil || message.EditorReply != nil) {
		return message, hostipc.ErrProtocol
	}
	if message.Command != nil && message.Kind != "command" || message.Kind == "command" && message.Chat != nil {
		return message, i18n.Err("err.quickinput.bridge_cmd_fields")
	}
	if message.EditorReply != nil && message.Kind != "editor_reply" || message.Kind == "editor_reply" && (message.EditorReply == nil || message.EditorReply.ID == "" || message.Chat != nil || message.Command != nil) {
		return message, hostipc.ErrProtocol
	}
	return message, nil
}

// encoding/json replaces isolated surrogate escapes with U+FFFD. Reject them
// before decoding so a malformed edit is never silently changed into a draft.
func pairedSurrogates(raw string) bool {
	return hostipc.PairedSurrogates(raw)
}
