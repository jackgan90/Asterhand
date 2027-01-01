// Package managementipc defines the private, versioned management-host
// protocol. It has no browser, operating system, or node business dependencies.
package managementipc

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"unicode/utf8"
)

const (
	Version         = 1
	MaxMessageBytes = 2 << 20
	MaxFrameBytes   = 128 << 10
	MaxRequestBytes = 256 << 10
	MaxCommandBytes = 1 << 20
)

var (
	ErrProtocol  = errors.New("invalid_management_message")
	ErrQueueFull = errors.New("management_queue_full")
	ErrTooLarge  = errors.New("management_message_too_large")
)

type Direction string

const (
	FromNode Direction = "node"
	FromHost Direction = "host"

	Initialize    = "initialize"
	Ready         = "ready"
	Activate      = "activate"
	Request       = "request"
	Response      = "response"
	Chunk         = "chunk"
	Changed       = "changed"
	EditorRequest = "editor_request"
	EditorReply   = "editor_reply"
	Appearance    = "appearance"
	WindowAction  = "window_action"
	CloseRequest  = "close_request"
	CloseDecision = "close_decision"
	NativeDrag    = "native_drag"
	FilePick      = "file_pick"
	Shutdown      = "shutdown"
)

// Message is the logical message. The transport, not the page, supplies
// session, epoch, version and sender. Chunks never reach callers.
type Message struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	Op      string          `json:"op,omitempty"`
	Failed  bool            `json:"failed,omitempty"` // Only response failures. Successful status data may carry its own error.
	Payload json.RawMessage `json:"payload,omitempty"`
}

var identifier = regexp.MustCompile(`^[-_.a-zA-Z0-9]{1,128}$`)

// editors.Broker joins the live page ID and per-call ID with a colon.
// Keep that separator out of session IDs and ordinary request IDs.
var brokerID = regexp.MustCompile(`^[-_.a-zA-Z0-9]{16,64}:[-_.a-zA-Z0-9]{16,64}$`)

func (m Message) validID() bool {
	if m.ID == "" || identifier.MatchString(m.ID) {
		return true
	}
	return (m.Type == EditorRequest || m.Type == EditorReply) && brokerID.MatchString(m.ID)
}

func allowed(kind string, from Direction) bool {
	switch kind {
	case Initialize, Activate, Response, Changed, EditorRequest, Appearance, Shutdown:
		return from == FromNode
	case Ready, Request, EditorReply, WindowAction, CloseRequest, CloseDecision:
		return from == FromHost
	case NativeDrag, FilePick:
		return from == FromNode || from == FromHost
	default:
		return false
	}
}

// Validate checks capabilities and body budgets before enqueueing and again
// after decoding. Domain handlers still own business-level argument validation.
func Validate(m Message, from Direction) error {
	if !allowed(m.Type, from) || !m.validID() || (m.Failed && m.Type != Response) {
		return ErrProtocol
	}
	if len(m.Payload) > MaxMessageBytes {
		return ErrTooLarge
	}
	if len(m.Payload) != 0 && (!utf8.Valid(m.Payload) || !json.Valid(m.Payload)) {
		return ErrProtocol
	}
	if m.Op != "" {
		if _, ok := Lookup(m.Op); !ok || m.Type != Request && m.Type != Response {
			return ErrProtocol
		}
	}
	switch m.Type {
	case Request:
		if m.ID == "" || m.Op == "" || (len(m.Payload) != 0 && !bytes.HasPrefix(bytes.TrimSpace(m.Payload), []byte("{"))) {
			return ErrProtocol
		}
		if len(m.Payload) > requestLimit(m) {
			return ErrTooLarge
		}
	case Ready, Shutdown, CloseRequest:
		if len(m.Payload) > 0 {
			return ErrProtocol
		}
	case CloseDecision:
		var decision struct {
			Allow *bool `json:"allow"`
		}
		if json.Unmarshal(m.Payload, &decision) != nil || decision.Allow == nil {
			return ErrProtocol
		}
	case WindowAction:
		if !validWindowAction(m.Payload) {
			return ErrProtocol
		}
	case NativeDrag, FilePick:
		if m.ID == "" || !bytes.HasPrefix(bytes.TrimSpace(m.Payload), []byte("{")) {
			return ErrProtocol
		}
	case Response, EditorRequest, EditorReply:
		if m.ID == "" {
			return ErrProtocol
		}
	case Changed:
		var change struct {
			Domain string `json:"domain"`
		}
		if json.Unmarshal(m.Payload, &change) != nil {
			return ErrProtocol
		}
		switch change.Domain {
		case "nodes", "commands", "workers", "settings", "roles", "harnesses", "transfers":
		default:
			return ErrProtocol
		}
	}
	return nil
}

func validWindowAction(payload json.RawMessage) bool {
	var command WindowCommand
	if json.Unmarshal(payload, &command) != nil {
		return false
	}
	if command.Action == "layout" {
		return command.Layout != nil && command.Layout.Valid() && command.Placement == nil
	}
	if command.Layout != nil {
		return false
	}
	switch command.Action {
	case "placement":
		return command.Placement != nil
	case "minimize", "maximize_toggle", "start_drag", "close", "open_chat", "restore":
		return command.Placement == nil
	}
	return false
}

// Charge the complete encoded operation body, including revision and receipt
// fields. The nested arguments alone are never the unit of accounting.
func requestLimit(m Message) int {
	switch m.Op {
	case "commands.save":
		return MaxCommandBytes
	case "automation.human_call":
		var call struct {
			Operation string `json:"operation"`
		}
		if json.Unmarshal(m.Payload, &call) == nil {
			return HumanCallLimit(call.Operation)
		}
	}
	return MaxRequestBytes
}

// HumanCallLimit applies equally to the HTTP body and the inner IPC request.
func HumanCallLimit(operation string) int {
	if operation == "commands_create" || operation == "commands_patch" {
		return MaxCommandBytes
	}
	return MaxRequestBytes
}

func (m Message) control() bool {
	switch m.Type {
	case Initialize, Ready, CloseRequest, CloseDecision, Shutdown, WindowAction:
		return true
	case Request, Response:
		op, ok := Lookup(m.Op)
		return ok && op.Control
	}
	return false
}
