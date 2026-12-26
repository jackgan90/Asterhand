//go:build windows

package inputhost

import (
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

type captureReveal struct {
	id                        string
	token                     string
	hidden, paused, minimized bool
}

func (r *quickInputRole) captureInput(s *webviewhost.Surface, p *hostipc.CapturePacket) {
	if p == nil || r.chatSend == nil {
		return
	}
	switch p.Op {
	case "start", "view", "pin", "set_hide", "prefs", "ack", "result", "cancel":
	case "record_send", "record_ready", "record_cancel":
		if p.ID != r.capturePicker.id || p.Token != r.capturePicker.token {
			return
		}
		if p.Op == "record_cancel" {
			webviewhost.AllowForegroundTransfer()
		}
	default:
		return
	}
	if p.Op == "start" || (p.Op == "view" || p.Op == "pin") && p.Offset == 0 || p.Op == "result" {
		webviewhost.AllowForegroundTransfer()
	}
	if p.Op == "result" {
		r.finishCaptureReveal(s, p.ID, p.Code == "")
	}
	if err := r.chatSend(hostipc.Message{Kind: hostipc.Capture, Capture: p}); err != nil {
		// The parent must observe either the decision or a lost picker.
		if p.Token != "" && r.onFailure != nil {
			r.onFailure(err)
			return
		}
		_ = s.PostJSON(map[string]any{"kind": "capture", "capture": hostipc.CapturePacket{Op: "error", ID: p.ID, Code: "quickinput.capture.native.busy"}})
	}
}

func (r *quickInputRole) interruptCapture(s *webviewhost.Surface) {
	if r.capturePicker.token != "" {
		// A hotkey activation makes the chat explicitly visible. Keep the
		// pending choice addressable but no longer undo the activation.
		r.capturePicker = captureReveal{id: r.capturePicker.id, token: r.capturePicker.token}
	} else {
		r.capturePicker = captureReveal{}
	}
	if id := r.pausedForCapture; id != "" {
		r.pausedForCapture = ""
		r.captureInput(s, &hostipc.CapturePacket{Op: "cancel", ID: id})
	}
}

// A session lock supersedes temporary hiding. Convert that pause into a
// regular hide so the page leaves shared conversations and can suspend.
func (r *quickInputRole) cancelCaptureOnLock(s *webviewhost.Surface) {
	if r.pausedForCapture != "" {
		s.SetContentVisible(true)
	} else if r.capturePicker.token != "" {
		// A global recording has no input origin to receive "end". Keep
		// the token for record_result so the page can close its dialog.
		// interruptCapture drops the pre-lock visibility state below.
		r.captureInput(s, &hostipc.CapturePacket{Op: "record_cancel", ID: r.capturePicker.id, Token: r.capturePicker.token})
	} else if id := r.capturePicker.id; id != "" {
		r.captureInput(s, &hostipc.CapturePacket{Op: "cancel", ID: id})
	}
	r.interruptCapture(s)
}

func (r *quickInputRole) inputCaptureCommand(s *webviewhost.Surface, p hostipc.CapturePacket) {
	if s.Closing() || !s.PageInitialized() {
		return
	}
	hwnd := s.HWND()
	switch p.Op {
	case "hide":
		r.handleCaptureHide(s, hwnd, p.ID)
	case "restore":
		r.finishCaptureReveal(s, p.ID, true)
		if r.pausedForCapture != p.ID {
			return
		}
		r.pausedForCapture = ""
		s.ShowContent(true)
		webviewhost.User32DLL.NewProc("ShowWindow").Call(hwnd, 4)
		if r.captureFocused && r.captureCanFocus(s) {
			r.activate(s, hostipc.Capture)
		}
	case "reveal":
		r.handleCaptureReveal(s, hwnd, p.ID)
	case "record_offer":
		if r.capturePicker.id == p.ID && r.capturePicker.token == "" {
			r.capturePicker.token = p.Token
			if !s.ContentVisible() || s.PostJSON(map[string]any{"kind": "capture", "capture": p}) != nil {
				r.captureInput(s, &hostipc.CapturePacket{Op: "record_cancel", ID: p.ID, Token: p.Token})
			}
		}
	case "record_result":
		if r.capturePicker.id == p.ID && r.capturePicker.token == p.Token {
			_ = s.PostJSON(map[string]any{"kind": "capture", "capture": p})
			if p.Code != "" {
				webviewhost.AllowForegroundTransfer()
			}
			r.finishCaptureReveal(s, p.ID, p.Code == "")
		}
	default:
		if p.Op == "end" || p.Op == "error" {
			r.finishCaptureReveal(s, p.ID, false)
		}
		_ = s.PostJSON(map[string]any{"kind": "capture", "capture": p})
	}
}

func (r *quickInputRole) handleCaptureHide(s *webviewhost.Surface, hwnd uintptr, id string) {
	visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd)
	minimized, _, _ := webviewhost.User32DLL.NewProc("IsIconic").Call(hwnd)
	if visible != 0 && minimized == 0 {
		fg, _ := webviewhost.ActivationInputState()
		r.captureFocused = fg == hwnd
		r.pausedForCapture = id
		s.Resume()
		s.SetContentVisible(false)
		_ = s.PostJSON(map[string]any{"kind": "visibility", "visible": false, "capture": true})
		webviewhost.AllowForegroundTransfer()
		webviewhost.User32DLL.NewProc("ShowWindow").Call(hwnd, 0)
		r.captureBehind, _ = webviewhost.ActivationInputState()
		if shown, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd); shown != 0 {
			r.interruptCapture(s)
			s.ShowContent(true)
			return
		}
	}
	if r.chatSend != nil {
		_ = r.chatSend(hostipc.Message{Kind: hostipc.Capture, Capture: &hostipc.CapturePacket{Op: "hidden", ID: id}})
	}
}

func (r *quickInputRole) handleCaptureReveal(s *webviewhost.Surface, hwnd uintptr, id string) {
	if r.capturePicker.id == id && r.capturePicker.token != "" {
		r.activate(s, hostipc.Capture)
		return
	}
	visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd)
	minimized, _, _ := webviewhost.User32DLL.NewProc("IsIconic").Call(hwnd)
	paused := r.pausedForCapture == id
	r.capturePicker = captureReveal{id: id, hidden: visible == 0, paused: paused, minimized: minimized != 0}
	r.pausedForCapture = ""
	if visible == 0 && !paused {
		r.presentInput(s, hostipc.Capture)
	} else {
		r.activate(s, hostipc.Capture)
	}
}

func (r *quickInputRole) captureCanFocus(s *webviewhost.Surface) bool {
	fg, _ := webviewhost.ActivationInputState()
	return fg == 0 || fg == r.captureBehind || fg == s.HWND()
}

// Undo only visibility changes caused by the picker. An explicit activation
// or minimize by the user takes precedence.
func (r *quickInputRole) finishCaptureReveal(s *webviewhost.Surface, id string, success bool) {
	previous := r.capturePicker
	if id == "" || previous.id != id {
		return
	}
	r.capturePicker = captureReveal{}
	if success || !s.ContentVisible() {
		return
	}
	hwnd := s.HWND()
	switch {
	case previous.paused:
		r.pausedForCapture = id
		s.SetContentVisible(false)
		_ = s.PostJSON(map[string]any{"kind": "visibility", "visible": false, "capture": true})
		webviewhost.User32DLL.NewProc("ShowWindow").Call(hwnd, 0)
		r.captureBehind, _ = webviewhost.ActivationInputState()
	case previous.minimized:
		webviewhost.User32DLL.NewProc("ShowWindow").Call(hwnd, 7)
	case previous.hidden:
		s.Hide(false)
	}
}
