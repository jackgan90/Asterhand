//go:build windows

package capture

import (
	"context"
	"io"
	"path/filepath"
	"slices"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hdr"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/recording"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

type capturePacket = hostipc.CapturePacket

// ReportError displays a topmost warning dialog on a background goroutine.
func ReportError(key string) {
	go Alert(0, i18n.Effective(), key, webviewhost.MbIconWarning|webviewhost.MbTopmost)
}

// Alert shows a localized native Win32 warning message box for screen capture.
func Alert(hwnd uintptr, locale, key string, flags uintptr) uintptr {
	text, _ := windows.UTF16PtrFromString(i18n.T(locale, key))
	title, _ := windows.UTF16PtrFromString(i18n.T(locale, "quickinput.capture.native.title"))
	answer, _, _ := webviewhost.User32DLL.NewProc("MessageBoxW").Call(hwnd, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), flags)
	return answer
}

// The coordinator owns the request, including transfers. It never runs on
// the WebView STA or on a pin's message pump.
type captureHost struct {
	peer                *hostipc.Peer
	home, theme, locale string
	events              chan captureEvent
	pins                pinCollection
	active              *captureJob
	editor              *webviewhost.Surface
	standby             <-chan struct{}
	idleSince           time.Time
	pressure            captureMemoryPressure
	graphics            hdr.Cache
}

type captureJob struct {
	id, mode, label    string
	ctx                context.Context
	cancel             context.CancelFunc
	screen             *webviewhost.Surface
	ready              <-chan error
	source             captureSource
	awaitingActivation bool
	incoming           Stream
	sending            Stream
	recordToken        string
	next               int
	exporting          bool
}

// ServeHost runs the dedicated --capture-host child process loop.
func ServeHost(input io.Reader, output io.Writer, initial hostipc.Message) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	peer := hostipc.NewPeer(ctx, input, output, initial.Session)
	if err := webviewhost.CheckRuntimePolicy(); err != nil {
		peer.TerminalFailure("runtime_override")
		return err
	}
	if initial.Locale != "" {
		i18n.SetDefaultPreference(initial.Locale)
	}
	h := captureHost{
		peer: peer, home: initial.Home, theme: initial.Theme, locale: i18n.Effective(),
		events: make(chan captureEvent, 16), pins: newPinCollection(ctx),
	}
	if err := peer.Send(hostipc.Message{Kind: hostipc.Ready, AppVersion: initial.AppVersion, Source: initial.Source, Runtime: "capture"}); err != nil {
		return err
	}
	recording.CleanCache(filepath.Join(initial.Home, recording.CacheDir), "take-", "")
	return h.run()
}

func (h *captureHost) run() error {
	defer h.pins.closeAll()
	defer h.release()
	h.pressure = watchCaptureMemory()
	defer h.pressure.close()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		var ready <-chan error
		var closed <-chan struct{}
		if h.editor != nil {
			closed = h.editor.Done()
		}
		if j := h.active; j != nil {
			ready = j.ready
		}
		select {
		case err := <-h.peer.Failures:
			return err
		case err := <-ready:
			if err != nil {
				h.editorLost("quickinput.capture.native.unavailable")
				continue
			}
			h.active.ready = nil
			h.send(capturePacket{Op: "editing", ID: h.active.id})
		case <-closed:
			h.editorLost("quickinput.capture.native.unavailable")
		case m := <-h.peer.In:
			switch m.Kind {
			case hostipc.Quit:
				return nil
			case hostipc.Theme, hostipc.Locale:
				h.appearance(m)
			case hostipc.Capture:
				h.command(*m.Capture)
			default:
				return hostipc.ErrProtocol
			}
		case e := <-h.events:
			if e.source != nil {
				if e.source == h.editor {
					code := "quickinput.capture.native.unavailable"
					if e.action == "lock" {
						code = ""
					}
					h.editorLost(code)
				}
			} else if h.active != nil && h.active.id == e.id {
				h.event(e)
			}
		case e := <-h.pins.events:
			h.pinEvent(e)
		case now := <-ticker.C:
			if j := h.active; j != nil && (j.incoming.Expired(now) || j.sending.Expired(now)) {
				h.finish("quickinput.capture.native.timeout")
			}
			h.maintain(now)
		}
	}
}

func (h *captureHost) appearance(m hostipc.Message) {
	if m.Kind == hostipc.Theme {
		h.theme = m.Theme
	} else {
		h.locale = m.Locale
		i18n.SetDefaultPreference(m.Locale)
	}
	if j := h.active; j != nil && j.screen != nil {
		if m.Kind == hostipc.Theme {
			_ = j.screen.Update(h.theme)
		} else {
			_ = j.screen.UpdateLocale(h.locale)
		}
	}
	if err := h.peer.Send(hostipc.Message{Kind: hostipc.State, Request: m.Request}); err != nil {
		h.peer.Fail(err)
	}
}

func (h *captureHost) send(p capturePacket) {
	if err := h.peer.Send(hostipc.Message{Kind: hostipc.Capture, Capture: &p}); err != nil {
		h.peer.Fail(err)
	}
}

func (h *captureHost) newJob(id, mode, label string) *captureJob {
	ctx, cancel := context.WithCancel(h.peer.Ctx)
	h.active = &captureJob{id: id, mode: mode, label: label, ctx: ctx, cancel: cancel}
	if mode == "screen" {
		h.active.source = captureSource{window: captureForeground(), switching: captureSwitchInProgress(captureKeyDown)}
	}
	return h.active
}

func (h *captureHost) command(p capturePacket) {
	if p.Op == "screen" || p.Op == "start" || (p.Op == "pin" || p.Op == "view") && p.Offset == 0 {
		if h.active != nil {
			h.send(capturePacket{Op: "error", ID: p.ID, Code: "quickinput.capture.native.busy"})
			return
		}
		h.newJob(p.ID, p.Op, p.Label)
	}
	j := h.active
	if j == nil && p.Op == "cancel" {
		h.idle()
		return
	}
	if j == nil || j.id != p.ID {
		return
	}
	switch p.Op {
	case "cancel":
		h.finish("")
	case "screen", "start":
		h.open(nil)
	case "record_result":
		h.recordResult(j, p)
	case "reveal_recording":
		if s := j.screen; s != nil && (j.mode == "start" || j.mode == "screen") {
			_ = s.Dispatch(j.ctx, func() {
				if c, ok := surfaceCapture(s); ok && c.id == j.id && c.record != nil {
					c.record.Reveal(s, !c.hidden && !c.closed)
				}
			})
		}
	case "activate_screen":
		if j.mode != "screen" || !j.awaitingActivation || j.screen == nil {
			return
		}
		j.awaitingActivation = false
		s := j.screen
		if err := s.Dispatch(j.ctx, func() {
			if c, ok := surfaceCapture(s); ok && c.id == j.id && c.activationRequested {
				c.startEditor(s)
			}
		}); err != nil {
			h.editorLost("quickinput.capture.native.unavailable")
		}
	case "pin", "view":
		if j.mode != p.Op || j.screen != nil || !j.incoming.Accept(p.Op, p.Offset, p.Total, p.Data, time.Now()) {
			h.finish("quickinput.capture.native.invalid")
			return
		}
		h.send(capturePacket{Op: "ack", ID: j.id, Offset: len(j.incoming.data)})
		if len(j.incoming.data) < p.Total {
			return
		}
		data := j.incoming.data
		j.incoming = Stream{}
		if p.Op == "pin" {
			h.finish(h.pins.add(data, cursorPoint(), true))
			return
		}
		h.open(data)
	case "ack":
		if j.sending.total == 0 || p.Offset != j.next {
			return
		}
		if p.Offset == j.sending.total {
			// The picker can stay open indefinitely after the last ACK.
			j.sending.data = nil
			j.sending.total = 0
		} else {
			h.forward()
		}
	case "result", "error":
		if j.sending.op != "" {
			j.sending = Stream{}
			j.next = 0
			h.result(p.Code)
		}
	}
}

// A cancelled picker may be reopened for the same take. Consume its token
// only once and before dispatching, so a late result cannot close a retry.
func (h *captureHost) recordResult(j *captureJob, p capturePacket) {
	s := j.screen
	if s == nil || j.recordToken == "" || p.Token != j.recordToken || p.ConversationID != "" {
		return
	}
	j.recordToken = ""
	if err := s.Dispatch(j.ctx, func() {
		c, ok := surfaceCapture(s)
		if !ok || c.id != j.id || c.closed || s.Closing() || c.record == nil || c.record.Phase() != "sending" || c.record.Ctx().Err() != nil {
			return
		}
		if p.Code == "" {
			c.finish("cancel") // Delivery is complete. Do not send a screenshot payload.
			return
		}
		c.record.SetPhase("preview")
		c.record.SetSendBlocked(p.Code == recording.SendUnknown)
		recording.FitWindow(s)
		c.show(s, false)
		c.record.Reply(s, c, "preview", p.Code)
	}); err != nil {
		h.editorLost("quickinput.capture.native.unavailable")
	}
}

func (h *captureHost) open(data []byte) {
	frame, code := h.freezeFrame(data)
	if code != "" {
		h.graphics.Close()
		h.finish(code)
		return
	}
	h.openFrame(frame)
}

func (h *captureHost) event(e captureEvent) {
	j := h.active
	switch e.action {
	case "recording", "editing":
		if j.mode == "screen" || j.mode == "start" {
			h.send(capturePacket{Op: e.action, ID: j.id})
		}
	case "record_failed":
		h.finish(e.code)
	case "record_offer":
		if (j.mode == "screen" || j.mode == "start") && j.screen != nil && j.recordToken == "" &&
			e.offer != nil && e.offer.ID == j.id && e.offer.Op == e.action && e.offer.Valid(true) {
			j.recordToken = e.offer.Token
			h.send(*e.offer)
		}
	case "cancel":
		h.finish("")
	case "prepared":
		if j.mode == "screen" && j.ready != nil && !j.awaitingActivation {
			j.awaitingActivation = true
			h.send(capturePacket{Op: "prepared", ID: j.id})
		}
	case "error":
		h.editorLost("quickinput.capture.native.unavailable")
	case "done":
		j.exporting = false
		h.result(e.code)
	case "append", "choose", "copy", "pin", "save":
		if _, ok := PNGBounds(e.png); !ok {
			h.result("quickinput.capture.native.invalid")
			return
		}
		switch e.action {
		case "append", "choose":
			j.sending = Stream{op: e.action, total: len(e.png), data: e.png, started: time.Now()}
			h.forward()
		case "pin":
			h.result(h.pins.add(e.png, e.point, j.mode == "view"))
		default:
			j.exporting = true
			hwnd, locale := j.screen.HWND(), h.locale
			go func() {
				var code string
				if e.action == "copy" {
					code = copyCapture(j.ctx, hwnd, e.png, nil)
				} else {
					code = saveCapture(j.ctx, hwnd, locale, e.png)
				}
				select {
				case h.events <- captureEvent{id: e.id, action: "done", code: code}:
				case <-j.ctx.Done():
				}
			}()
		}
	}
}

func (h *captureHost) forward() {
	j := h.active
	out := &j.sending
	start := j.next
	j.next = min(start+hostipc.CaptureChunk, out.total)
	out.last = time.Now()
	h.send(capturePacket{ID: j.id, Op: out.op, Offset: start, Total: out.total, Data: out.data[start:j.next]})
}

func (h *captureHost) result(code string) {
	j := h.active
	if j.screen == nil {
		if code != "" && code != "cancel" {
			ReportError(code)
		}
		h.finish("")
		return
	}
	if code == "" {
		h.finish("")
		return
	}
	if j.screen.Dispatch(j.ctx, func() {
		if c, ok := surfaceCapture(j.screen); ok {
			c.retry(j.screen, code)
		}
	}) != nil {
		h.finish("quickinput.capture.native.unavailable")
	}
}

func (h *captureHost) release() {
	if j := h.active; j != nil {
		h.active = nil
		j.cancel()
	}
	h.closeEditor()
}

func (h *captureHost) finish(code string) {
	h.endJob(code, true)
}

func (h *captureHost) endJob(code string, reuse bool) {
	j := h.active
	p := capturePacket{ID: j.id, Op: "end"}
	if code != "" && code != "cancel" {
		p.Op, p.Code = "error", code
	}
	// Release the foreground before the input host attempts to restore it.
	// Do not wait for browser-process cleanup to acknowledge the result.
	if j.screen != nil {
		reuse, p.Focus = h.park(j, reuse && !j.exporting)
	}
	j.cancel()
	h.active = nil
	h.send(p)
	if j.screen != nil && !reuse {
		h.closeEditor()
	}
	h.idle()
}

func (h *captureHost) idle() {
	if h.active == nil && h.editor == nil && len(h.pins.windows) == 0 {
		h.send(capturePacket{Op: "idle", ID: model.ID()})
	}
}

func (h *captureHost) pinEvent(e pinEvent) {
	if !slices.Contains(h.pins.windows, e.pin) {
		return
	}
	switch e.action {
	case "closed":
		h.pins.remove(e.pin)
		h.idle()
	case "all":
		h.pins.closeAll()
	case "choose":
		if h.active != nil {
			ReportError("quickinput.capture.native.busy")
			return
		}
		j := h.newJob(model.ID(), "forward", "")
		j.sending = Stream{op: "choose", data: e.pin.png, total: len(e.pin.png), started: time.Now()}
		h.forward()
	}
}
