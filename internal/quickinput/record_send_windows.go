//go:build windows

package quickinput

import (
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

// Only the native result identifies a file. The preview page can request a
// picker but cannot name a take, a path, an attachment or a recipient.
func (r recordingResult) offer(home, id string) (capturePacket, string) {
	if r.size > wire.MaxFileSize {
		return capturePacket{}, "quickinput.record.error.send_limit"
	}
	take := filepath.Base(filepath.Dir(r.path))
	p := capturePacket{Op: "record_offer", ID: id, Token: model.ID(), Take: take, Format: r.format, Total: int(r.size)}
	if r.url == "" || !p.Valid(true) || filepath.Join(home, recordingCache, take, "recording."+r.format) != r.path {
		return capturePacket{}, recordSendError
	}
	return p, ""
}

func (c *captureSurface) offerRecording(s *nativeSurface, r *recordingSession) {
	if c.hidden || s.hwnd.Load() == 0 || captureForeground() != s.hwnd.Load() {
		c.recordReply(s, "preview", recordSendError)
		return
	}
	offer, code := r.result.offer(s.home, c.id)
	if code != "" {
		c.recordReply(s, "preview", code)
		return
	}
	r.phase = "sending"
	c.recordReply(s, "sending", "")
	if c.closed || s.closing || r.ctx.Err() != nil {
		return
	}
	c.hidden = true
	allowForegroundTransfer()
	uiDLL.NewProc("ShowWindow").Call(s.hwnd.Load(), 0)
	if !c.closed && !s.closing && r.ctx.Err() == nil {
		c.events <- captureEvent{id: c.id, action: offer.Op, offer: &offer}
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
	if err := s.dispatch(j.ctx, func() {
		c := s.capture
		if c == nil || c.id != j.id || c.closed || s.closing || c.record == nil || c.record.phase != "sending" || c.record.ctx.Err() != nil {
			return
		}
		if p.Code == "" {
			c.finish("cancel") // Delivery is complete. Do not send a screenshot payload.
			return
		}
		c.record.phase = "preview"
		c.record.sendBlocked = p.Code == recordSendUnknown
		fitRecordingWindow(s)
		c.show(s, false)
		c.recordReply(s, "preview", p.Code)
	}); err != nil {
		h.editorLost("quickinput.capture.native.unavailable")
	}
}
