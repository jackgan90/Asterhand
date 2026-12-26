package quickinput

import (
	"cmp"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/capture"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

type capturePacket = hostipc.CapturePacket

type captureDelivery struct {
	source *remoteSurface
	packet capturePacket
}

// One serial owner per node. No tray lock or browser callback waits on
// another host's response. A packet is always tied to a specific pipe.
type captureDesk struct {
	mu         sync.Mutex
	queue      chan captureDelivery
	quit, done chan struct{}
	stopped    bool
}

func (c *Controller) receiveCapture(s *remoteSurface, p capturePacket) {
	d := &c.captureDesk
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return
	}
	if d.queue == nil {
		if p.Op == "appearance" {
			return
		}
		d.queue = make(chan captureDelivery, 32)
		d.quit = make(chan struct{})
		d.done = make(chan struct{})
		go (&captureRouter{controller: c}).run(d)
	}
	select {
	case d.queue <- captureDelivery{s, p}:
	default:
		if s != nil && p.Op == "record_offer" {
			_ = s.sendCapture(capturePacket{ID: p.ID, Token: p.Token, Op: "record_result", Code: "quickinput.capture.native.busy"})
			return
		}
		if s != nil && p.Token != "" {
			// Lost confirmations and cancellations must not strand a hidden
			// recording. Retire this input generation if the queue is full.
			go s.finish(hostFailure("host_queue_full"))
			return
		}
		if s != nil {
			_ = s.sendCapture(capturePacket{ID: p.ID, Op: "error", Code: "quickinput.capture.native.busy"})
		}
	}
}

func (c *Controller) startScreenCapture() {
	c.receiveCapture(nil, capturePacket{Op: "screen", ID: model.ID()})
}
func (c *Controller) refreshCaptureAppearance() {
	c.receiveCapture(nil, capturePacket{Op: "appearance"})
}
func (d *captureDesk) stop(_ *Controller) {
	d.mu.Lock()
	if !d.stopped && d.queue != nil {
		close(d.quit)
	}
	d.stopped = true
	done := d.done
	d.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (s *remoteSurface) sendCapture(p capturePacket) error {
	if s == nil {
		return errors.New("capture peer unavailable")
	}
	return s.send(hostipc.Message{Kind: hostipc.Capture, Capture: &p})
}

type captureRequest struct {
	begin                     capturePacket
	origin, recipient, hidden *remoteSurface
	waitingHide               bool
	recording                 bool
	picker                    *recordingPicker
	screenSource              uintptr
	activationSent            bool
	lastOffset, total         int
	deadline                  time.Time
}

type captureRouter struct {
	controller *Controller
	host       *remoteSurface
	pending    *captureRequest
}

func (r *captureRouter) input() *remoteSurface {
	c := r.controller
	c.mu.Lock()
	defer c.mu.Unlock()
	s, _ := c.surface.(*remoteSurface)
	if c.status.Surface != "ready" || c.stopping {
		return nil
	}
	if s != nil {
		select {
		case <-s.done:
			return nil
		default:
		}
	}
	return s
}

func (r *captureRouter) run(d *captureDesk) {
	defer close(d.done)
	defer r.retire()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		var failed <-chan struct{}
		if r.host != nil {
			failed = r.host.done
		}
		var delivered <-chan recordingReceipt
		if a := r.pending; a != nil && a.picker != nil {
			delivered = a.picker.done
		}
		select {
		case <-d.quit:
			if a := r.pending; a != nil && a.picker != nil {
				a.picker.stop()
			}
			return
		case result := <-delivered:
			r.finishRecordingPicker(result)
		case <-failed:
			r.complete("quickinput.capture.native.unavailable")
			r.retire()
		case <-ticker.C:
			if a := r.pending; a != nil {
				switch {
				case a.picker != nil:
					if a.recipient != r.input() || (!a.deadline.IsZero() && time.Now().After(a.deadline)) {
						r.cancelRecordingPicker("quickinput.capture.native.changed")
					}
				case !a.deadline.IsZero() && time.Now().After(a.deadline):
					r.abort("quickinput.capture.native.timeout")
				case !a.recording && a.origin != nil && r.input() != a.origin:
					r.abort("quickinput.capture.native.changed")
				case a.recipient != nil && a.recipient != r.input():
					_ = r.host.sendCapture(capturePacket{Op: "result", ID: a.begin.ID, Code: "quickinput.capture.native.changed"})
					a.recipient = nil
					a.deadline = time.Time{}
				}
			}
		case e := <-d.queue:
			switch {
			case e.source == nil && e.packet.Op == "appearance":
				r.appearance()
			case e.source == nil:
				r.begin(nil, e.packet)
			case e.source == r.host:
				r.fromCapture(e.packet)
			case e.source == r.input():
				r.fromInput(e.source, e.packet)
			}
		}
	}
}

func (r *captureRouter) retire() {
	if h := r.host; h != nil {
		r.host = nil
		_ = h.Close()
	}
}

func (r *captureRouter) appearance() {
	if r.host != nil {
		status := r.controller.Status()
		_ = r.host.Update(status.Desired.Theme)
		_ = r.host.UpdateLocale(status.EffectiveLocale)
	}
}

func (r *captureRouter) begin(s *remoteSurface, p capturePacket) {
	if a := r.pending; a != nil {
		// Reuse the existing request. Replacing it would discard an unsaved take.
		if s == nil && p.Op == "screen" && a.recording && r.host != nil && !r.controller.isStopping() {
			if a.picker != nil {
				if a.recipient != nil && a.recipient == r.input() {
					_ = a.recipient.process.GrantForeground()
					_ = a.recipient.sendCapture(capturePacket{Op: "reveal", ID: a.begin.ID})
				}
				return
			}
			_ = r.host.process.GrantForeground()
			_ = r.host.sendCapture(capturePacket{Op: "reveal_recording", ID: a.begin.ID})
			return
		}
		_ = s.sendCapture(capturePacket{Op: "error", ID: p.ID, Code: "quickinput.capture.native.busy"})
		return
	}
	if p.Offset != 0 {
		return
	}
	a := &captureRequest{begin: p, origin: s, deadline: time.Now().Add(10 * time.Second)}
	r.pending = a
	foreground, _ := activationInputState()
	if r.host == nil {
		c := r.controller
		host, err := startRemoteSurface(c.home, c.Status().Desired.Theme, &Draft{}, launchCaptureHost, nil)
		if err != nil {
			if host != nil {
				_ = host.Close()
			}
			r.complete("quickinput.capture.native.unavailable")
			return
		}
		host.mu.Lock()
		host.onCapture = c.receiveCapture
		host.captureOnly = true
		host.mu.Unlock()
		r.host = host
	}
	current, _ := activationInputState()
	if foreground != 0 && current != foreground || (s != nil && r.input() != s) || r.controller.isStopping() {
		r.abort("quickinput.capture.native.changed")
		return
	}
	_ = r.host.process.GrantForeground()
	if p.Op == "start" || p.Op == "screen" {
		if hide, _ := r.controller.CapturePreference(); hide {
			if active := r.input(); active != nil {
				a.hidden = active
				a.waitingHide = true
				a.deadline = time.Now().Add(2 * time.Second)
				if active.sendCapture(capturePacket{Op: "hide", ID: p.ID}) != nil {
					r.abort("quickinput.capture.native.unavailable")
				}
				return
			}
		}
	}
	r.sendBegin()
}

func (r *captureRouter) sendBegin() {
	a := r.pending
	if a.begin.Op == "screen" {
		// Hiding the chat can legitimately change the foreground.
		a.screenSource, _ = activationInputState()
	}
	a.waitingHide = false
	a.deadline = time.Now().Add(10 * time.Second)
	if r.host.sendCapture(a.begin) != nil {
		r.abort("quickinput.capture.native.unavailable")
	}
}

// Input (including hotkey releases) during frame capture can invalidate the
// first grant. Refresh it once, while this editor is still hidden.
func (r *captureRouter) activateScreen(a *captureRequest) {
	if a.begin.Op != "screen" || a.activationSent || !time.Now().Before(a.deadline) || r.controller.isStopping() {
		return
	}
	if foreground, _ := activationInputState(); a.screenSource != 0 && foreground != a.screenSource {
		r.abort("")
		return
	}
	// If renewal fails the original grant may still work. The host checks
	// actual foreground and keyboard focus after showing the editor.
	_ = r.host.process.GrantForeground()
	a.activationSent = true
	if r.host.sendCapture(capturePacket{Op: "activate_screen", ID: a.begin.ID}) != nil {
		r.abort("quickinput.capture.native.unavailable")
	}
}

func (r *captureRouter) abort(code string) {
	if r.pending == nil {
		return
	}
	_ = r.host.sendCapture(capturePacket{ID: r.pending.begin.ID, Op: "cancel"})
	r.complete(code)
}

func (r *captureRouter) complete(code string) {
	a := r.pending
	if a == nil {
		return
	}
	r.pending = nil
	if a.picker != nil {
		a.picker.stop()
	}
	p := capturePacket{ID: a.begin.ID, Op: "end"}
	if code != "" {
		p.Op, p.Code = "error", code
	}
	if a.hidden != nil {
		_ = a.hidden.process.GrantForeground()
		_ = a.hidden.sendCapture(capturePacket{ID: p.ID, Op: "restore"})
	}
	if a.origin != nil {
		_ = a.origin.sendCapture(p)
	}
	if a.recipient != nil && a.origin != a.recipient {
		_ = a.recipient.sendCapture(p)
	}
	if a.origin == nil && code != "" && !r.controller.isStopping() {
		capture.ReportError(code)
	}
}

func (r *captureRouter) fromInput(s *remoteSurface, p capturePacket) {
	a := r.pending
	switch p.Op {
	case "prefs", "set_hide":
		var err error
		if p.Op == "set_hide" {
			err = r.controller.SetCaptureHide(p.Hide, p.Revision)
		}
		hide, rev := r.controller.CapturePreference()
		response := capturePacket{Op: "prefs", ID: p.ID, Hide: hide, Revision: rev}
		if err != nil {
			response.Code = "quickinput.capture.native.settings_failed"
		}
		_ = s.sendCapture(response)
		return
	case "start", "pin", "view":
		if p.Offset == 0 {
			r.begin(s, p)
			return
		}
	}
	if a == nil || a.begin.ID != p.ID {
		return
	}
	switch p.Op {
	case "record_ready", "record_send", "record_cancel":
		r.recordingChoice(s, p)
	case "hidden":
		if a.waitingHide && a.hidden == s {
			r.sendBegin()
		}
	case "cancel":
		if a.recording {
			// Reopening the hidden chat does not discard a local recording.
			// The capture host independently observes lock and shutdown.
			return
		}
		if a.origin == s || a.hidden == s || a.recipient == s {
			r.abort("")
		}
	case "pin", "view":
		if s == a.origin && p.Op == a.begin.Op && p.Total == a.begin.Total {
			a.deadline = time.Now().Add(15 * time.Second)
			_ = r.host.sendCapture(p)
		}
	case "result", "ack":
		if s == a.recipient && !a.recording {
			if p.Op == "ack" && (p.Offset != a.lastOffset || a.total == 0) {
				return
			}
			if p.Op == "result" || p.Offset == a.total {
				a.deadline = time.Time{}
				a.total = 0
			}
			_ = r.host.sendCapture(p)
		}
	}
}

func (r *captureRouter) fromCapture(p capturePacket) {
	if p.Op == "idle" {
		if r.pending == nil {
			r.retire()
		}
		return
	}
	if r.pending == nil && p.Op == "choose" && p.Offset == 0 {
		r.pending = &captureRequest{begin: capturePacket{ID: p.ID, Op: "pin"}}
	}
	a := r.pending
	if a == nil || p.ID != a.begin.ID || a.waitingHide {
		return
	}
	switch p.Op {
	case "prepared":
		r.activateScreen(a)
	case "editing":
		a.deadline = time.Time{}
		a.recording = false
	case "recording":
		if a.begin.Op == "screen" || a.begin.Op == "start" {
			a.recording = true
			a.deadline = time.Time{}
		}
	case "record_offer":
		if a.recording && a.picker == nil && p.Valid(true) {
			r.offerRecording(a, p)
		} else if !a.recording && p.Valid(true) {
			_ = r.host.sendCapture(capturePacket{Op: "record_result", ID: p.ID, Token: p.Token, Code: recordSendError})
		}
	case "end", "error":
		if f := p.Focus; f != nil && a.begin.Op == "screen" {
			log.Printf("capture_focus id=%s initial=%s verified=%s recovery=%s exit=%s",
				p.ID, cmp.Or(f.Initial, "skipped"), cmp.Or(f.Verified, "skipped"), f.Recovery, cmp.Or(f.Exit, p.Op))
		}
		if p.Op == "error" && p.Code == "" {
			p.Code = "quickinput.capture.native.unavailable"
		}
		r.complete(p.Code)
	case "ack":
		if a.origin != nil && (a.begin.Op == "view" || a.begin.Op == "pin") {
			_ = a.origin.sendCapture(p)
		}
	case "append", "choose":
		if !a.recording {
			r.deliver(a, p)
		}
	}
}

func (r *captureRouter) deliver(a *captureRequest, p capturePacket) {
	if p.Offset == 0 {
		if p.Op == "append" && a.begin.Op == "start" {
			a.recipient = a.origin
		} else if p.Op == "choose" {
			a.recipient = r.revealPicker(p.ID)
		} else {
			return
		}
	}
	if a.recipient == nil || a.recipient != r.input() || a.recipient.sendCapture(p) != nil {
		_ = r.host.sendCapture(capturePacket{Op: "result", ID: p.ID, Code: "quickinput.capture.native.unavailable"})
		return
	}
	a.deadline = time.Now().Add(15 * time.Second)
	a.lastOffset = p.Offset + len(p.Data)
	a.total = p.Total
}

func (r *captureRouter) revealPicker(id string) *remoteSurface {
	recipient := r.input()
	if recipient == nil {
		c := r.controller
		if c.op.TryLock() {
			if !c.isStopping() {
				_, _ = c.ReadySurface()
			}
			c.op.Unlock()
		}
		recipient = r.input()
	}
	if recipient != nil {
		_ = recipient.process.GrantForeground()
		if recipient.sendCapture(capturePacket{Op: "reveal", ID: id}) != nil {
			return nil
		}
	}
	return recipient
}
