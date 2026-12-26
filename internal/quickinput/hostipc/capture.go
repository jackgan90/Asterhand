package hostipc

import (
	"strings"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
)

const (
	Capture      Kind = "capture"
	CaptureChunk      = 24 << 10
	CaptureLimit      = 128 << 20
)

// CapturePacket is shared by two independent pipes. The parent additionally
// checks the role of each peer and its active request before forwarding.
type CapturePacket struct {
	Op             string              `json:"op"`
	ID             string              `json:"id"`
	Label          string              `json:"label,omitempty"`
	Hide           bool                `json:"hide,omitempty"`
	Revision       string              `json:"revision,omitempty"`
	Code           string              `json:"code,omitempty"`
	Offset         int                 `json:"offset,omitempty"`
	Total          int                 `json:"total,omitempty"`
	Data           []byte              `json:"data,omitempty"`
	Focus          *CaptureFocusReport `json:"focus,omitempty"`
	Token          string              `json:"token,omitempty"`
	Take           string              `json:"take,omitempty"`
	Format         string              `json:"format,omitempty"`
	NodeID         string              `json:"node_id,omitempty"`
	RoleID         string              `json:"role_id,omitempty"`
	ConversationID string              `json:"conversation_id,omitempty"`
	Scope          string              `json:"scope,omitempty"`
	Text           string              `json:"text,omitempty"`
}

// CaptureFocusReport travels only on the capture host's final response.
// Keep diagnostics closed sets: no page text or window metadata.
type CaptureFocusReport struct {
	Initial  string `json:"initial,omitempty"`
	Verified string `json:"verified,omitempty"`
	Recovery string `json:"recovery"`
	Exit     string `json:"exit,omitempty"`
}

func (f *CaptureFocusReport) valid() bool {
	for _, target := range [...]string{f.Initial, f.Verified} {
		switch target {
		case "", "editor", "overlay", "source", "other", "none":
		default:
			return false
		}
	}
	switch f.Recovery {
	case "restored", "already_active", "retry_foreground", "retry_editor",
		"not_fullscreen", "expired", "switch_key", "timer_failed",
		"pointer_button", "source_visible", "target_changed", "lost_again",
		"dispatch_failed", "denied", "not_foreground", "unavailable":
	default:
		return false
	}
	switch f.Exit {
	case "", "cancel", "focus_lost", "initial_focus", "display_change", "dpi_change", "lock":
		return true
	}
	return false
}

func (p *CapturePacket) Valid(fromHost bool) bool {
	if p == nil || len(p.ID) < 8 || len(p.ID) > 64 || len(p.Code) > 100 || len(p.Revision) > 100 ||
		utf8.RuneCountInString(p.Label) > 256 || strings.ContainsAny(p.Label, "\r\n\x00") {
		return false
	}
	for _, r := range p.ID {
		if r != '-' && r != '_' && !(r >= '0' && r <= '9') && !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') {
			return false
		}
	}
	if p.Focus != nil && (!fromHost || (p.Op != "end" && p.Op != "error") || !p.Focus.valid()) {
		return false
	}
	if p.Op != "prefs" && p.Op != "set_hide" && (p.Hide || p.Revision != "") {
		return false
	}
	if strings.HasPrefix(p.Op, "record_") {
		return p.validRecording(fromHost)
	}
	if p.Token != "" || p.Take != "" || p.Format != "" || p.NodeID != "" || p.RoleID != "" ||
		p.ConversationID != "" || p.Scope != "" || p.Text != "" {
		return false
	}
	if p.Op != "result" && p.Op != "error" && p.Op != "prefs" && p.Code != "" {
		return false
	}
	if p.Op != "start" && p.Label != "" {
		return false
	}
	switch p.Op {
	case "view", "pin", "append", "choose":
		return p.Total > 0 && p.Total <= CaptureLimit && p.Offset >= 0 && len(p.Data) > 0 && len(p.Data) <= CaptureChunk && p.Offset <= p.Total-len(p.Data)
	}
	if p.Total != 0 || p.Data != nil {
		return false
	}
	if p.Op == "ack" {
		return p.Offset > 0 && p.Offset <= CaptureLimit
	}
	if p.Offset != 0 {
		return false
	}
	switch p.Op {
	case "start", "result", "end", "error", "prefs", "cancel":
		return true
	case "hidden", "set_hide", "idle", "editing", "recording", "prepared":
		return fromHost
	case "screen", "hide", "restore", "reveal", "activate_screen", "reveal_recording":
		return !fromHost
	}
	return false
}

// The capture process alone names a native take. The input process can only
// answer the issued token. Neither pipe carries recording bytes.
func (p *CapturePacket) validRecording(fromHost bool) bool {
	if !wire.ValidID(p.Token) || p.Data != nil || p.Label != "" ||
		(p.Op != "record_result" && p.Code != "") ||
		(p.Op != "record_progress" && p.Offset != 0) ||
		(p.Op != "record_offer" && (p.Take != "" || p.Format != "")) ||
		(p.Op != "record_send" && (p.Text != "" || p.Scope != "" || p.RoleID != "" || p.NodeID != "")) ||
		(p.ConversationID != "" && ((p.Op != "record_send" && p.Op != "record_result") || !wire.ValidID(p.ConversationID))) {
		return false
	}
	switch p.Op {
	case "record_offer":
		return p.Total > 0 && p.Total <= wire.MaxFileSize && (p.Format == "mp4" || p.Format == "gif") &&
			((!fromHost && p.Take == "") || (fromHost && ValidRecordingTake(p.Take)))
	case "record_progress":
		return !fromHost && p.Total > 0 && p.Total <= wire.MaxFileSize && p.Offset >= 0 && p.Offset <= p.Total
	case "record_result":
		return !fromHost && p.Total == 0 && (p.Code == "" || p.ConversationID == "")
	case "record_cancel", "record_ready":
		return fromHost && p.Total == 0
	case "record_send":
		return fromHost && p.Total == 0 && wire.ValidID(p.NodeID) && wire.ValidRoleID(p.RoleID) &&
			(p.Scope == "" || (len(p.Scope) == 16 && strings.Trim(p.Scope, "0123456789abcdef") == "")) &&
			len(p.Text) <= wire.MaxInputBytes && utf8.ValidString(p.Text) && !strings.ContainsRune(p.Text, '\r')
	}
	return false
}

func ValidRecordingTake(take string) bool {
	n, ok := strings.CutPrefix(take, "take-")
	return ok && len(n) > 0 && len(n) <= 10 && strings.Trim(n, "0123456789") == ""
}
