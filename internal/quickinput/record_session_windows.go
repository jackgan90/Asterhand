//go:build windows

package quickinput

import (
	"context"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

// The capture STA owns the current session and page state. Background work
// holds an immutable plan and a context bound to this one edit, not the HWND.
type recordingSession struct {
	ctx            context.Context
	cancel         context.CancelFunc
	plan           recordingPlan
	commands       chan string
	phase          string
	result         recordingResult
	border         uintptr
	pendingStop    bool
	copied         bool
	confirming     bool
	sendBlocked    bool
	displayChanged bool
}

func (c *captureSurface) recordReply(s *nativeSurface, state, code string) {
	if c.closed || s.capture != c || s.closing || (state == "closeRequested" && c.record != nil && c.record.phase == "sending") {
		return
	}
	reply := map[string]any{"kind": "record", "generation": s.epoch, "state": state}
	if code != "" && code != "cancel" {
		reply["code"] = recordingError(code)
	}
	if state == "preview" && c.record != nil {
		r := c.record
		reply["src"], reply["elapsed"], reply["size"] = r.result.url, r.result.elapsed, r.result.size
		reply["copied"] = r.copied
		reply["sendBlocked"] = r.sendBlocked
	}
	if state == "devices" {
		names := func(devs []recordingEndpoint) []string {
			list := make([]string, len(devs))
			for i, d := range devs {
				list[i] = d.name
			}
			return list
		}
		reply["systems"], reply["mics"] = names(c.devices.systems), names(c.devices.mics)
	}
	if s.postJSON(reply) != nil {
		c.finish("error")
	}
}

func recordingError(code string) string {
	switch code {
	case "invalid":
		return "quickinput.record.error.invalid"
	case "region":
		return "quickinput.record.error.region"
	case "capture":
		return "quickinput.record.error.capture"
	case "encoder":
		return "quickinput.record.error.encoder"
	case "audio":
		return "quickinput.record.error.audio"
	case "write":
		return "quickinput.record.error.write"
	case "device":
		return "quickinput.record.error.device"
	case "unavailable":
		return "quickinput.record.error.unavailable"
	case "exclude":
		return "quickinput.record.error.exclude"
	case "timeout":
		return "quickinput.record.error.timeout"
	case "clipboard":
		return "quickinput.record.error.clipboard"
	case "space":
		return "quickinput.record.error.space"
	default:
		// Delivery errors already use the shared chat or recording catalog.
		if i18n.HasKey(code) {
			return code
		}
		return "quickinput.record.error.internal"
	}
}

func (c *captureSurface) startRecording(s *nativeSurface, m capturePageMessage) {
	plan, code := planRecording(c.frame, c.devices, m.X, m.Y, m.recordingOptions)
	if code != "" {
		c.recordReply(s, "error", code)
		return
	}
	if c.ctx == nil || c.ctx.Err() != nil || c.hidden || captureForeground() != s.hwnd.Load() {
		c.recordReply(s, "error", "unavailable")
		return
	}
	ctx, cancel := context.WithCancel(c.ctx)
	r := &recordingSession{ctx: ctx, cancel: cancel, plan: plan, phase: "starting", commands: make(chan string, 1)}
	c.record = r
	c.stopFocusCheck(s)
	c.startupFocus.armed, c.startupFocus.pending = false, false
	if !r.prepareWindow(s) {
		c.resetRecording(s, "exclude")
		return
	}
	c.events <- captureEvent{id: c.id, action: "recording"}
	c.recordReply(s, "starting", "")
}

func (c *captureSurface) resetRecording(s *nativeSurface, code string) {
	r := c.record
	// An asynchronous encoder failure must never cover the foreground app
	// with an old desktop. Never authorize a new take with stale coordinates.
	if r.displayChanged && r.result.url != "" {
		c.recordReply(s, "preview", "device")
		return
	}
	if r.displayChanged || captureForeground() != s.hwnd.Load() {
		if code == "" {
			code = "device"
		}
		r.cancel()
		c.closed = true
		c.events <- captureEvent{id: c.id, action: "record_failed", code: recordingError(code)}
		return
	}
	r.detach(s)
	// Cancel releases the desktop before the original frozen selection returns.
	c.place(s)
	c.record = nil
	if c.closed || s.closing {
		return
	}
	c.events <- captureEvent{id: c.id, action: "editing"}
	if code != "" {
		c.recordReply(s, "error", code)
	} else {
		c.recordReply(s, "reset", "")
	}
}

func (c *captureSurface) recordCommand(s *nativeSurface, m capturePageMessage) {
	r := c.record
	if r == nil {
		switch m.Action {
		case "devices":
			c.loadDevices(s)
		case "start":
			c.startRecording(s, m)
		}
		return
	}
	if r.ctx.Err() != nil || r.phase == "sending" {
		return
	}
	switch m.Action {
	case "begin":
		if r.phase == "starting" {
			r.phase = "opening"
			go r.run(s, s.home)
		}
	case "reset":
		if r.phase != "saving" && r.phase != "copying" {
			c.resetRecording(s, "")
		}
	case "pause", "resume", "stop":
		r.control(m.Action)
	case "show_confirm", "hide_confirm":
		r.confirming = m.Action == "show_confirm"
		if r.confirming {
			fitRecordingWindow(s)
		}
	case "drag":
		if captureForeground() == s.hwnd.Load() && captureKeyDown(1) {
			uiDLL.NewProc("ReleaseCapture").Call()
			uiDLL.NewProc("PostMessageW").Call(s.hwnd.Load(), wmSysCommand, scMoveDrag, 0)
		}
	case "resize":
		if r.phase == "preview" {
			s.startSizing(m.Edge)
		}
	case "send":
		if r.phase == "preview" && !r.confirming && !r.sendBlocked {
			c.offerRecording(s, r)
		}
	case "save", "copy":
		if r.phase == "preview" {
			if m.Action == "save" {
				fitRecordingWindow(s)
			}
			c.exportRecording(s, r, m.Action)
		}
	}
}

func (r *recordingSession) control(action string) {
	switch {
	case action == "pause" && r.phase == "recording":
		r.phase = "pausing"
	case action == "resume" && r.phase == "paused":
		r.phase = "resuming"
	case action == "stop" && (r.phase == "pausing" || r.phase == "resuming" || r.phase == "opening"):
		r.pendingStop = true
		return
	case action == "stop" && (r.phase == "recording" || r.phase == "paused"):
		r.phase = "stopping"
	default:
		return
	}
	r.commands <- action
}

func (c *captureSurface) applyRecording(s *nativeSurface, r *recordingSession, u recordUpdate) {
	if u.state == "error" {
		c.resetRecording(s, u.code)
		return
	}
	r.phase = u.state
	if u.state == "preview" {
		r.result = u.result
		r.closeBorder()
		if !placeRecordingWindow(s, r.plan, true) {
			// After unplugging the selected display, still offer the result.
			fallback := r.plan
			fallback.rect = fallback.rect.Sub(fallback.rect.Min)
			placeRecordingWindow(s, fallback, true)
		}
		if captureForeground() == s.hwnd.Load() {
			_ = s.controller.call(wv2ControllerMoveFocus, 0)
		}
	}
	if r.pendingStop && (u.state == "paused" || u.state == "recording") {
		r.pendingStop = false
		r.control("stop")
		return
	}
	c.recordReply(s, u.state, u.code)
}

func (c *captureSurface) exportRecording(s *nativeSurface, r *recordingSession, action string) {
	r.phase = "saving"
	if action == "copy" {
		r.phase = "copying"
	}
	r.copied = false
	c.recordReply(s, "saving", "")
	hwnd, locale, home, result := s.hwnd.Load(), s.locale, s.home, r.result
	go func() {
		var code string
		if action == "save" {
			code = result.saveAs(r.ctx, hwnd, locale)
		} else {
			code = result.copyFile(r.ctx, hwnd, home)
		}
		if r.ctx.Err() != nil {
			return
		}
		err := s.dispatch(r.ctx, func() {
			if s.capture != c || c.closed || c.record != r || r.ctx.Err() != nil {
				return
			}
			if code == "" && action == "save" {
				c.finish("cancel") // Local success has no screenshot or chat payload.
				return
			}
			r.copied = code == "" && action == "copy"
			r.phase = "preview"
			c.recordReply(s, "preview", code)
		})
		if err != nil && r.ctx.Err() == nil && s.onFailure != nil {
			s.onFailure(err)
		}
	}()
}
