//go:build windows

package quickinput

import (
	"os"
	"path/filepath"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"golang.org/x/sys/windows"
)

func launchCaptureHost() (hostProcess, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return launchWindowsHostKind(filepath.Dir(exe), "--capture-host")
}

func reportCaptureError(key string) {
	go captureAlert(0, i18n.Effective(), key, mbIconWarning|mbTopmost)
}

func captureAlert(hwnd uintptr, locale, key string, flags uintptr) uintptr {
	text, _ := windows.UTF16PtrFromString(i18n.T(locale, key))
	title, _ := windows.UTF16PtrFromString(i18n.T(locale, "quickinput.capture.native.title"))
	answer, _, _ := uiDLL.NewProc("MessageBoxW").Call(hwnd, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), flags)
	return answer
}

func (s *nativeSurface) captureInput(p *capturePacket) {
	if p == nil || s.chatSend == nil {
		return
	}
	switch p.Op {
	case "start", "view", "pin", "set_hide", "prefs", "ack", "result", "cancel":
	case "record_send", "record_ready", "record_cancel":
		if p.ID != s.capturePicker.id || p.Token != s.capturePicker.token {
			return
		}
		if p.Op == "record_cancel" {
			allowForegroundTransfer()
		}
	default:
		return
	}
	if p.Op == "start" || (p.Op == "view" || p.Op == "pin") && p.Offset == 0 || p.Op == "result" {
		allowForegroundTransfer()
	}
	if p.Op == "result" {
		s.finishCaptureReveal(p.ID, p.Code == "")
	}
	if err := s.chatSend(hostipc.Message{Kind: hostipc.Capture, Capture: p}); err != nil {
		// The parent must observe either the decision or a lost picker.
		if p.Token != "" && s.onFailure != nil {
			s.onFailure(err)
			return
		}
		_ = s.postJSON(map[string]any{"kind": "capture", "capture": capturePacket{Op: "error", ID: p.ID, Code: "quickinput.capture.native.busy"}})
	}
}

func (s *nativeSurface) interruptCapture() {
	if s.capturePicker.token != "" {
		// A hotkey activation makes the chat explicitly visible. Keep the
		// pending choice addressable but no longer undo the activation.
		s.capturePicker = captureReveal{id: s.capturePicker.id, token: s.capturePicker.token}
	} else {
		s.capturePicker = captureReveal{}
	}
	if id := s.pausedForCapture; id != "" {
		s.pausedForCapture = ""
		s.captureInput(&capturePacket{Op: "cancel", ID: id})
	}
}

// A session lock supersedes temporary hiding. Convert that pause into a
// regular hide so the page leaves shared conversations and can suspend.
func (s *nativeSurface) cancelCaptureOnLock() {
	if s.pausedForCapture != "" {
		s.contentVisible = true
	} else if s.capturePicker.token != "" {
		// A global recording has no input origin to receive "end". Keep
		// the token for record_result so the page can close its dialog.
		// interruptCapture drops the pre-lock visibility state below.
		s.captureInput(&capturePacket{Op: "record_cancel", ID: s.capturePicker.id, Token: s.capturePicker.token})
	} else if id := s.capturePicker.id; id != "" {
		s.captureInput(&capturePacket{Op: "cancel", ID: id})
	}
	s.interruptCapture()
}

func (s *nativeSurface) inputCaptureCommand(p capturePacket) {
	if s.closing || !s.pageInitialized {
		return
	}
	hwnd := s.hwnd.Load()
	switch p.Op {
	case "hide":
		visible, _, _ := uiDLL.NewProc("IsWindowVisible").Call(hwnd)
		minimized, _, _ := uiDLL.NewProc("IsIconic").Call(hwnd)
		if visible != 0 && minimized == 0 {
			fg, _ := activationInputState()
			s.captureFocused = fg == hwnd
			s.pausedForCapture = p.ID
			s.resume()
			s.contentVisible = false
			_ = s.postJSON(map[string]any{"kind": "visibility", "visible": false, "capture": true})
			allowForegroundTransfer()
			uiDLL.NewProc("ShowWindow").Call(hwnd, 0)
			s.captureBehind, _ = activationInputState()
			if shown, _, _ := uiDLL.NewProc("IsWindowVisible").Call(hwnd); shown != 0 {
				s.interruptCapture()
				s.showContent(true)
				return
			}
		}
		if s.chatSend != nil {
			_ = s.chatSend(hostipc.Message{Kind: hostipc.Capture, Capture: &capturePacket{Op: "hidden", ID: p.ID}})
		}
	case "restore":
		s.finishCaptureReveal(p.ID, true)
		if s.pausedForCapture != p.ID {
			return
		}
		s.pausedForCapture = ""
		s.showContent(true)
		uiDLL.NewProc("ShowWindow").Call(hwnd, 4)
		if s.captureFocused && s.captureCanFocus() {
			s.activate(hostipc.Capture)
		}
	case "reveal":
		if s.capturePicker.id == p.ID && s.capturePicker.token != "" {
			s.activate(hostipc.Capture)
			return
		}
		visible, _, _ := uiDLL.NewProc("IsWindowVisible").Call(hwnd)
		minimized, _, _ := uiDLL.NewProc("IsIconic").Call(hwnd)
		paused := s.pausedForCapture == p.ID
		s.capturePicker = captureReveal{id: p.ID, hidden: visible == 0, paused: paused, minimized: minimized != 0}
		s.pausedForCapture = ""
		if visible == 0 && !paused {
			s.presentInput(hostipc.Capture)
		} else {
			s.activate(hostipc.Capture)
		}
	case "record_offer":
		if s.capturePicker.id == p.ID && s.capturePicker.token == "" {
			s.capturePicker.token = p.Token
			if !s.contentVisible || s.postJSON(map[string]any{"kind": "capture", "capture": p}) != nil {
				s.captureInput(&capturePacket{Op: "record_cancel", ID: p.ID, Token: p.Token})
			}
		}
	case "record_result":
		if s.capturePicker.id == p.ID && s.capturePicker.token == p.Token {
			_ = s.postJSON(map[string]any{"kind": "capture", "capture": p})
			if p.Code != "" {
				allowForegroundTransfer()
			}
			s.finishCaptureReveal(p.ID, p.Code == "")
		}
	default:
		if p.Op == "end" || p.Op == "error" {
			s.finishCaptureReveal(p.ID, false)
		}
		_ = s.postJSON(map[string]any{"kind": "capture", "capture": p})
	}
}

func (s *nativeSurface) captureCanFocus() bool {
	fg, _ := activationInputState()
	return fg == 0 || fg == s.captureBehind || fg == s.hwnd.Load()
}

type captureReveal struct {
	id                        string
	token                     string
	hidden, paused, minimized bool
}

// Undo only visibility changes caused by the picker. An explicit activation
// or minimize by the user takes precedence.
func (s *nativeSurface) finishCaptureReveal(id string, success bool) {
	previous := s.capturePicker
	if id == "" || previous.id != id {
		return
	}
	s.capturePicker = captureReveal{}
	if success || !s.contentVisible {
		return
	}
	hwnd := s.hwnd.Load()
	switch {
	case previous.paused:
		s.pausedForCapture = id
		s.contentVisible = false
		_ = s.postJSON(map[string]any{"kind": "visibility", "visible": false, "capture": true})
		uiDLL.NewProc("ShowWindow").Call(hwnd, 0)
		s.captureBehind, _ = activationInputState()
	case previous.minimized:
		uiDLL.NewProc("ShowWindow").Call(hwnd, 7)
	case previous.hidden:
		s.hide(false)
	}
}
