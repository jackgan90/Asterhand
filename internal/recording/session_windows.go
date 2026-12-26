//go:build windows

package recording

import (
	"context"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

// Host decouples recording.Session from captureSurface while running on the
// same WebView2 STA thread.
type Host interface {
	CaptureID() string
	PreviewOrigin() string
	Active() bool
	Hidden() bool
	ActiveSession() *Session
	SetSession(*Session)
	EmitAction(action, code string, offer *hostipc.CapturePacket)
	FailClosed(code string)
	Finish(action string)
	RestoreCaptureLayout(s *webviewhost.Surface)
	HideForSend(s *webviewhost.Surface)
	StartSizing(s *webviewhost.Surface, edge int)
}

// Session owns the active recording state on the capture STA thread.
type Session struct {
	ctx            context.Context
	cancel         context.CancelFunc
	plan           Plan
	commands       chan string
	phase          string
	result         Result
	border         uintptr
	pendingStop    bool
	copied         bool
	confirming     bool
	sendBlocked    bool
	displayChanged bool
}

// NewSession constructs an active Session in the starting phase.
func NewSession(parent context.Context, plan Plan) *Session {
	ctx, cancel := context.WithCancel(parent)
	return &Session{
		ctx:      ctx,
		cancel:   cancel,
		plan:     plan,
		phase:    "starting",
		commands: make(chan string, 1),
	}
}

// NewTestSession builds a Session with custom initial phase/result for tests.
func NewTestSession(ctx context.Context, cancel context.CancelFunc, phase string, copied bool, result Result) *Session {
	return &Session{
		ctx:      ctx,
		cancel:   cancel,
		phase:    phase,
		copied:   copied,
		result:   result,
		commands: make(chan string, 1),
	}
}

func (r *Session) Ctx() context.Context { return r.ctx }
func (r *Session) Cancel() {
	if r != nil && r.cancel != nil {
		r.cancel()
	}
}
func (r *Session) Phase() string         { return r.phase }
func (r *Session) SetPhase(phase string) { r.phase = phase }
func (r *Session) Result() Result        { return r.result }
func (r *Session) Confirming() bool      { return r.confirming }
func (r *Session) SendBlocked() bool     { return r.sendBlocked }
func (r *Session) SetSendBlocked(v bool) { r.sendBlocked = v }
func (r *Session) Copied() bool          { return r.copied }
func (r *Session) Border() uintptr       { return r.border }

// ErrorKey maps a recorder failure code to its localized i18n catalog key.
func ErrorKey(code string) string {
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

// Offer binds a fresh one-time transfer token to this finalized recording.
func (r Result) Offer(home, id string) (hostipc.CapturePacket, string) {
	if r.Size > wire.MaxFileSize {
		return hostipc.CapturePacket{}, "quickinput.record.error.send_limit"
	}
	take := filepath.Base(filepath.Dir(r.Path))
	p := hostipc.CapturePacket{Op: "record_offer", ID: id, Token: model.ID(), Take: take, Format: r.Format, Total: int(r.Size)}
	if r.URL == "" || !p.Valid(true) || filepath.Join(home, CacheDir, take, "recording."+r.Format) != r.Path {
		return hostipc.CapturePacket{}, SendError
	}
	return p, ""
}

// ReplyDevices sends enumerated audio endpoint names to the overlay page.
func ReplyDevices(s *webviewhost.Surface, host Host, devices Devices) {
	if !host.Active() || s.Closing() {
		return
	}
	names := func(devs []Endpoint) []string {
		list := make([]string, len(devs))
		for i, d := range devs {
			list[i] = d.Name
		}
		return list
	}
	reply := map[string]any{
		"kind":       "record",
		"generation": s.Epoch(),
		"state":      "devices",
		"systems":    names(devices.Systems),
		"mics":       names(devices.Mics),
	}
	if s.PostJSON(reply) != nil {
		host.Finish("error")
	}
}

// ReplyError sends a recording error reply when no Session is active yet.
func ReplyError(s *webviewhost.Surface, host Host, code string) {
	if !host.Active() || s.Closing() {
		return
	}
	reply := map[string]any{"kind": "record", "generation": s.Epoch(), "state": "error"}
	if code != "" && code != "cancel" {
		reply["code"] = ErrorKey(code)
	}
	if s.PostJSON(reply) != nil {
		host.Finish("error")
	}
}

func (r *Session) Reply(s *webviewhost.Surface, host Host, state, code string) {
	if !host.Active() || s.Closing() || (state == "closeRequested" && r.phase == "sending") {
		return
	}
	reply := map[string]any{"kind": "record", "generation": s.Epoch(), "state": state}
	if code != "" && code != "cancel" {
		reply["code"] = ErrorKey(code)
	}
	if state == "preview" {
		reply["src"], reply["elapsed"], reply["size"] = r.result.URL, r.result.Elapsed, r.result.Size
		reply["copied"] = r.copied
		reply["sendBlocked"] = r.sendBlocked
	}
	if s.PostJSON(reply) != nil {
		host.Finish("error")
	}
}

func (r *Session) Reset(s *webviewhost.Surface, host Host, code string) {
	// An asynchronous encoder failure must never cover the foreground app
	// with an old desktop. Never authorize a new take with stale coordinates.
	if r.displayChanged && r.result.URL != "" {
		r.Reply(s, host, "preview", "device")
		return
	}
	if r.displayChanged || foregroundWindow() != s.HWND() {
		if code == "" {
			code = "device"
		}
		r.Cancel()
		host.FailClosed(ErrorKey(code))
		return
	}
	r.Detach(s)
	// Cancel releases the desktop before the original frozen selection returns.
	host.RestoreCaptureLayout(s)
	host.SetSession(nil)
	if !host.Active() || s.Closing() {
		return
	}
	host.EmitAction("editing", "", nil)
	if code != "" {
		ReplyError(s, host, code)
	} else {
		if s.PostJSON(map[string]any{"kind": "record", "generation": s.Epoch(), "state": "reset"}) != nil {
			host.Finish("error")
		}
	}
}

func (r *Session) Command(s *webviewhost.Surface, host Host, action string, edge int) {
	if r.ctx.Err() != nil || r.phase == "sending" {
		return
	}
	switch action {
	case "begin":
		if r.phase == "starting" {
			r.phase = "opening"
			go r.Run(s, host, s.Home(), host.PreviewOrigin())
		}
	case "reset":
		if r.phase != "saving" && r.phase != "copying" {
			r.Reset(s, host, "")
		}
	case "pause", "resume", "stop":
		r.Control(action)
	case "show_confirm", "hide_confirm":
		r.confirming = action == "show_confirm"
		if r.confirming {
			FitWindow(s)
		}
	case "drag":
		down, _, _ := webviewhost.User32DLL.NewProc("GetAsyncKeyState").Call(1)
		if foregroundWindow() == s.HWND() && down&webviewhost.KeyStateDown != 0 {
			webviewhost.User32DLL.NewProc("ReleaseCapture").Call()
			webviewhost.User32DLL.NewProc("PostMessageW").Call(s.HWND(), webviewhost.WmSysCommand, webviewhost.ScMoveDrag, 0)
		}
	case "resize":
		if r.phase == "preview" {
			host.StartSizing(s, edge)
		}
	case "send":
		if r.phase == "preview" && !r.confirming && !r.sendBlocked {
			r.OfferSend(s, host)
		}
	case "save", "copy":
		if r.phase == "preview" {
			if action == "save" {
				FitWindow(s)
			}
			r.Export(s, host, action)
		}
	}
}

func (r *Session) Control(action string) {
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

func (r *Session) ApplyUpdate(s *webviewhost.Surface, host Host, u Update) {
	if u.State == "error" {
		r.Reset(s, host, u.Code)
		return
	}
	r.phase = u.State
	if u.State == "preview" {
		r.result = u.Result
		r.CloseBorder()
		if !PlaceWindow(s, r.plan, true) {
			// After unplugging the selected display, still offer the result.
			fallback := r.plan
			fallback.Rect = fallback.Rect.Sub(fallback.Rect.Min)
			PlaceWindow(s, fallback, true)
		}
		if foregroundWindow() == s.HWND() && s.Controller() != nil {
			_ = s.Controller().Call(webviewhost.Wv2ControllerMoveFocus, 0)
		}
	}
	if r.pendingStop && (u.State == "paused" || u.State == "recording") {
		r.pendingStop = false
		r.Control("stop")
		return
	}
	r.Reply(s, host, u.State, u.Code)
}

func (r *Session) Export(s *webviewhost.Surface, host Host, action string) {
	r.phase = "saving"
	if action == "copy" {
		r.phase = "copying"
	}
	r.copied = false
	r.Reply(s, host, "saving", "")
	hwnd, locale, home, result := s.HWND(), s.Locale(), s.Home(), r.result
	go func() {
		var code string
		if action == "save" {
			code = result.SaveAs(r.ctx, hwnd, locale)
		} else {
			code = result.CopyFile(r.ctx, hwnd, home)
		}
		if r.ctx.Err() != nil {
			return
		}
		err := s.Dispatch(r.ctx, func() {
			if !host.Active() || host.ActiveSession() != r || r.ctx.Err() != nil {
				return
			}
			if code == "" && action == "save" {
				host.Finish("cancel") // Local success has no screenshot or chat payload.
				return
			}
			r.copied = code == "" && action == "copy"
			r.phase = "preview"
			r.Reply(s, host, "preview", code)
		})
		if err != nil && r.ctx.Err() == nil {
			s.NotifyFailure(err)
		}
	}()
}

func (r *Session) OfferSend(s *webviewhost.Surface, host Host) {
	if host.Hidden() || s.HWND() == 0 || foregroundWindow() != s.HWND() {
		r.Reply(s, host, "preview", SendError)
		return
	}
	offer, code := r.result.Offer(s.Home(), host.CaptureID())
	if code != "" {
		r.Reply(s, host, "preview", code)
		return
	}
	r.phase = "sending"
	r.Reply(s, host, "sending", "")
	if !host.Active() || s.Closing() || r.ctx.Err() != nil {
		return
	}
	host.HideForSend(s)
	if host.Active() && !s.Closing() && r.ctx.Err() == nil {
		host.EmitAction(offer.Op, "", &offer)
	}
}
