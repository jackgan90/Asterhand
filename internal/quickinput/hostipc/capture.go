package hostipc

import (
	"strings"
	"unicode/utf8"
)

const (
	Capture      Kind = "capture"
	CaptureChunk      = 24 << 10
	CaptureLimit      = 128 << 20
)

// CapturePacket is shared by two independent pipes. The parent additionally
// checks the role of each peer and its active request before forwarding.
type CapturePacket struct {
	Op       string              `json:"op"`
	ID       string              `json:"id"`
	Label    string              `json:"label,omitempty"`
	Hide     bool                `json:"hide,omitempty"`
	Revision string              `json:"revision,omitempty"`
	Code     string              `json:"code,omitempty"`
	Offset   int                 `json:"offset,omitempty"`
	Total    int                 `json:"total,omitempty"`
	Data     []byte              `json:"data,omitempty"`
	Focus    *CaptureFocusReport `json:"focus,omitempty"`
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
