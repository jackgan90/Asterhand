// Package hostipc defines the closed, bounded protocol of the input-only host.
// It has no operating system, browser, node, or task execution dependencies.
package hostipc

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/editors"
	commandswire "github.com/jackgan90/Asterhand/internal/localcommands/wire"
	notifwire "github.com/jackgan90/Asterhand/internal/notifications/wire"
)

const Version = 1
const MaxFrameBytes = 128 * 1024
const MaxTextBytes = 16000

type Kind string

const (
	Initialize      Kind = "initialize"
	Ready           Kind = "ready"
	Toggle          Kind = "toggle"
	OpenQuickInput  Kind = "quick_input"
	Theme           Kind = "theme"
	Locale          Kind = "locale"
	Snapshot        Kind = "snapshot"
	SnapshotDone    Kind = "snapshot_done"
	Edit            Kind = "edit"
	Accepted        Kind = "accepted"
	State           Kind = "state"
	Failure         Kind = "failure"
	Quit            Kind = "quit"
	ChatCall        Kind = "chat_call"
	ChatResult      Kind = "chat_result"
	ReplyCompleted  Kind = "reply_completed"
	ChatChanged     Kind = "chat_changed"
	ReviewApprovals Kind = "review_approvals"
	OpenWorkspace   Kind = "open_workspace"
	OpenInbox       Kind = "open_inbox"
	CommandCall     Kind = "command_call"
	CommandResult   Kind = "command_result"
	OpenLog         Kind = "open_log"
	LogProgress     Kind = "log_progress"
	EditorCall      Kind = "editor_call"
	EditorResult    Kind = "editor_result"

	ActivationProgress Kind = "activation_progress"
)

// Message contains only input-surface capabilities. Request is a command ID;
// Sequence is an editor revision within one Session. Revision belongs to the
// parent draft, and Epoch invalidates edits after an explicit draft reset.
type Message struct {
	Capture       *CapturePacket         `json:"capture,omitempty"`
	Notifications *notifwire.Snapshot    `json:"notifications,omitempty"`
	Notification  *notifwire.Event       `json:"notification,omitempty"`
	RunID         string                 `json:"run_id,omitempty"`
	Version       int                    `json:"version"`
	Session       string                 `json:"session"`
	Kind          Kind                   `json:"kind"`
	Request       uint64                 `json:"request,omitempty"`
	Sequence      uint64                 `json:"sequence,omitempty"`
	Epoch         uint64                 `json:"epoch,omitempty"`
	Revision      uint64                 `json:"revision,omitempty"`
	Text          string                 `json:"text,omitempty"`
	Theme         string                 `json:"theme,omitempty"`
	Locale        string                 `json:"locale,omitempty"`
	Home          string                 `json:"home,omitempty"`
	AppVersion    string                 `json:"app_version,omitempty"`
	Source        string                 `json:"source,omitempty"`
	Runtime       string                 `json:"runtime,omitempty"`
	Code          string                 `json:"code,omitempty"`
	Visible       bool                   `json:"visible,omitempty"`
	Recovered     bool                   `json:"recovered,omitempty"`
	ChatID        string                 `json:"chat_id,omitempty"`
	Chat          *wire.Request          `json:"chat,omitempty"`
	ChatReply     *ChatReply             `json:"chat_reply,omitempty"`
	CommandID     string                 `json:"command_request_id,omitempty"`
	Command       *commandswire.Request  `json:"command,omitempty"`
	CommandReply  *commandswire.Response `json:"command_reply,omitempty"`
	WindowID      string                 `json:"window_id,omitempty"`
	Anchor        *WindowAnchor          `json:"window_anchor,omitempty"`
	LogEvent      *LogWindowEvent        `json:"log_event,omitempty"`
	Activation    *ActivationTrace       `json:"activation,omitempty"`
	Editor        *EditorRequest         `json:"editor,omitempty"`
	EditorReply   *editors.Reply         `json:"editor_reply,omitempty"`
}

var ErrProtocol = errors.New("invalid input host protocol")

func validTheme(value string) bool { return value == "star" || value == "frost" }

func ValidText(text string) bool {
	return len(text) <= MaxTextBytes && utf8.ValidString(text) && !bytes.ContainsRune([]byte(text), '\r')
}

func Read(r io.Reader, fromHost bool) (Message, error) {
	var message Message
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return message, err
	}
	size := binary.LittleEndian.Uint32(header[:])
	if size == 0 || size > MaxFrameBytes {
		return message, ErrProtocol
	}
	data := make([]byte, int(size))
	if _, err := io.ReadFull(r, data); err != nil {
		return message, err
	}
	if !utf8.Valid(data) || !PairedSurrogates(string(data)) {
		return message, ErrProtocol
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&message); err != nil {
		return Message{}, ErrProtocol
	}
	if d.Decode(new(any)) != io.EOF {
		return Message{}, ErrProtocol
	}
	return message, message.Validate(fromHost)
}

// Write requires one writer per pipe; callers serialize through a bounded queue.
func Write(w io.Writer, m Message, fromHost bool) error {
	if err := m.Validate(fromHost); err != nil {
		return err
	}
	data, err := json.Marshal(m)
	// An older peer can return a full page with more attachment metadata
	// than fits after JSON escaping. Fail just that read, before writing any
	// bytes to the pipe. The input host and its unsent drafts stay alive.
	if err == nil && len(data) > MaxFrameBytes && !fromHost && m.Kind == ChatResult && m.ChatReply.Response.Page != nil {
		reply := *m.ChatReply
		reply.Response = wire.Response{Target: reply.Response.Target,
			Error: wire.PublicError(wire.FailKey("unavailable", "err.chatbridge.page_oversized"))}
		m.ChatReply = &reply
		data, err = json.Marshal(m)
	}
	if err != nil || len(data) > MaxFrameBytes {
		return ErrProtocol
	}
	var header [4]byte
	binary.LittleEndian.PutUint32(header[:], uint32(len(data)))
	for _, part := range [][]byte{header[:], data} {
		for len(part) != 0 {
			n, err := w.Write(part)
			if err != nil {
				return err
			}
			if n == 0 {
				return io.ErrShortWrite
			}
			part = part[n:]
		}
	}
	return nil
}
