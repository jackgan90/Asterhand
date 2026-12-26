package quickinput

import (
	"context"
	"time"

	"github.com/jackgan90/Asterhand/internal/quickinput/recordsend"
	screenrec "github.com/jackgan90/Asterhand/internal/recording"
)

const (
	recordSendError   = recordsend.SendError
	recordSendUnknown = recordsend.SendUnknown
)

// Owned by captureRouter. A failed offer returns to the same recording;
// another attempt must get a new token from the capture process.
type recordingPicker struct {
	offer  capturePacket
	cancel context.CancelFunc
	done   chan recordingReceipt
}

type recordingReceipt struct {
	conversation, code string
}

func (p *recordingPicker) stop() {
	if p.cancel != nil {
		p.cancel()
	}
}

func (r *captureRouter) offerRecording(a *captureRequest, offer capturePacket) {
	a.picker = &recordingPicker{offer: offer}
	a.deadline = time.Now().Add(15 * time.Second)
	a.recipient = r.revealPicker(offer.ID)
	offer.Take = ""
	if a.recipient == nil || a.recipient != r.input() || a.recipient.sendCapture(offer) != nil {
		r.cancelRecordingPicker("quickinput.capture.native.unavailable")
	}
}

func (r *captureRouter) cancelRecordingPicker(code string) {
	if picker := r.pending.picker; picker.done != nil {
		picker.stop()
		return
	}
	r.finishRecordingPicker(recordingReceipt{code: code})
}

func (r *captureRouter) finishRecordingPicker(result recordingReceipt) {
	a := r.pending
	p := a.picker
	p.stop()
	pkt := capturePacket{Op: "record_result", ID: p.offer.ID, Token: p.offer.Token, Code: result.code, ConversationID: result.conversation}
	_ = a.recipient.sendCapture(pkt)
	a.recipient, a.picker, a.deadline = nil, nil, time.Time{}
	if result.code != "" {
		_ = r.host.process.GrantForeground()
	}
	pkt.ConversationID = ""
	_ = r.host.sendCapture(pkt)
}

func (r *captureRouter) recordingChoice(s *remoteSurface, choice capturePacket) {
	a := r.pending
	p := a.picker
	if p == nil || s != a.recipient || p.offer.Token != choice.Token || !choice.Valid(true) {
		return
	}
	switch choice.Op {
	case "record_ready":
		a.deadline = time.Time{}
	case "record_cancel":
		r.cancelRecordingPicker("cancel")
	case "record_send":
		if p.done != nil || !a.deadline.IsZero() {
			return
		}
		c := r.controller
		c.mu.Lock()
		chat, home := c.chat, c.home
		c.mu.Unlock()
		if chat == nil || !chat.startRecordingSend(p, home, choice, s) {
			r.cancelRecordingPicker(recordSendError)
		}
	}
}

func (c *chatController) startRecordingSend(p *recordingPicker, home string, choice capturePacket, recipient *remoteSurface) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing || c.client == nil {
		return false
	}
	ctx, cancel := context.WithCancel(c.ctx)
	done := make(chan recordingReceipt, 1)
	p.cancel, p.done = cancel, done
	c.wg.Add(1)
	go func(offer capturePacket) {
		defer c.wg.Done()
		defer cancel()
		result := recordingReceipt{code: recordSendError}
		defer func() { done <- result }()
		f, size, err := screenrec.OpenSource(home, offer.Take, offer.Format)
		if err != nil {
			return
		}
		defer f.Close()
		if size != int64(offer.Total) {
			return
		}
		var last time.Time
		progress := func(offset int) bool {
			if ctx.Err() != nil {
				return false
			}
			if offset != offer.Total && time.Since(last) < 100*time.Millisecond {
				return true
			}
			last = time.Now()
			return recipient.sendCapture(capturePacket{Op: "record_progress", ID: offer.ID, Token: offer.Token, Offset: offset, Total: offer.Total}) == nil
		}
		result.conversation, result.code = recordsend.Send(ctx, c.ctx, c.client, offer, choice, f, progress)
	}(p.offer)
	return true
}
