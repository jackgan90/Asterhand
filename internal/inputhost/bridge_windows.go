//go:build windows

package inputhost

import (
	"context"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

func (r *quickInputRole) bridgeMessage(s *webviewhost.Surface, raw string) {
	m, err := DecodeBridgeMessage(raw)
	if err != nil {
		return
	}
	if m.Kind == "ready" && !s.DocumentReady() {
		s.SetDocumentReady(true)
		text, revision := r.draft.Read()
		if err := s.PostJSON(map[string]any{
			"kind": "init", "generation": s.Epoch(), "text": text, "revision": revision,
			"theme": s.Theme(), "locale": s.Locale(), "native_corners": s.NativeCorners(), "split": r.geometry.prefs.Split,
		}); err != nil {
			s.SignalReady(err)
		}
		return
	}
	if m.Epoch != s.Epoch() || !s.DocumentReady() {
		return
	}
	switch m.Kind {
	case "initialized":
		if !s.PageInitialized() {
			s.SetPageInitialized(true)
			s.Suspend(func() { s.SignalReady(nil) })
		}
	case "input_ready":
		r.revealPreparedInput(s, m.ID)
	case "size_edge":
		r.startSizing(s, m.Edge)
	case "layout_menu":
		r.layoutMenu(s)
	case "sidebar_split":
		if m.Split >= 0 && m.Split < 10000 && m.Split != r.geometry.prefs.Split {
			r.geometry.prefs.Split = m.Split
			r.saveLayout(s)
		}
	case "resize":
		if webviewhost.ValidSurfaceHeight(m.Height) && len(m.ID) <= 64 {
			r.layoutID = m.ID
			modeChanged := r.inputExpanded != m.Expanded
			r.inputExpanded = m.Expanded
			if r.pendingReveal != nil {
				// Draft switching and cached command choices may each resize.
				// Position the hidden viewport once, at the final measurement.
				r.height = m.Height
				return
			}
			if modeChanged || m.Height != r.height {
				r.height = m.Height
				r.positionCurrent(s, nil)
			} else {
				r.postLayoutApplied(s)
			}
		}
	case "draft_updated", "snapshot":
		r.handleDraftMessage(s, m)
	case "hide":
		s.Hide(true)
	case "copy":
		if len(m.Text) <= 64*1024 {
			if err := writeChatClipboard(s.HWND(), m.Text); err != nil {
				_ = s.PostJSON(map[string]string{"kind": "error", "message": i18n.T(s.Locale(), "err.quickinput.copy_failed"), "message_key": "err.quickinput.copy_failed"})
			}
		}
	case "capture":
		r.captureInput(s, m.Capture)
	case "chat":
		r.chatRequest(s, m)
	case "command":
		r.commandRequest(s, m)
	case "editor_reply":
		r.finishEditorRequest(s, m.EditorReply)
	}
}

func (r *quickInputRole) handleDraftMessage(s *webviewhost.Surface, m BridgeMessage) {
	if err := r.draft.Update(m.Text, m.Revision); err != nil {
		msg := map[string]any{"kind": "error", "message": err.Error()}
		if key, args, ok := i18n.ErrorDetails(err); ok {
			msg["message_key"] = key
			if len(args) > 0 {
				msg["message_args"] = args
			}
		}
		_ = s.PostJSON(msg)
		return
	}
	if r.remoteDraft != nil {
		id := ""
		var complete func()
		if m.Kind == "snapshot" {
			if _, ok := r.waiters[m.ID]; !ok {
				return
			}
			id = m.ID
			complete = func() { _ = s.Dispatch(context.Background(), func() { r.completeSnapshot(s, id) }) }
		}
		r.remoteDraft.submit(m.Text, m.Revision, id, complete)
	} else if m.Kind == "snapshot" {
		r.completeSnapshot(s, m.ID)
	}
}
