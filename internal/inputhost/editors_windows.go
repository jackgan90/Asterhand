//go:build windows

package inputhost

import (
	"context"
	"time"

	"github.com/jackgan90/Asterhand/internal/editors"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

type surfaceEditorRequest struct {
	request uint64
	id      string
	timer   *time.Timer
}

// All methods run on the WebView thread. A request can wake its renderer
// without showing the window or moving keyboard focus.
func (r *quickInputRole) beginEditorRequest(s *webviewhost.Surface, m hostipc.Message) {
	command := m.Editor.Command
	if r.activeEditor != nil {
		_ = r.editorSend(hostipc.Message{Kind: hostipc.EditorResult, Request: m.Request, EditorReply: &editors.Reply{ID: command.ID, Error: "busy"}})
		return
	}
	entry := &surfaceEditorRequest{request: m.Request, id: command.ID}
	r.activeEditor = entry
	entry.timer = time.AfterFunc(26*time.Second, func() {
		_ = s.Dispatch(context.Background(), func() {
			r.finishEditorRequest(s, &editors.Reply{ID: command.ID, Error: "result_unknown"})
		})
	})
	s.Resume()
	if err := s.PostJSON(map[string]any{"kind": "editor_request", "node_id": m.Editor.Node, "request": command}); err != nil {
		r.finishEditorRequest(s, &editors.Reply{ID: command.ID, Error: "editor_closed"})
	}
}

func (r *quickInputRole) finishEditorRequest(s *webviewhost.Surface, reply *editors.Reply) {
	entry := r.activeEditor
	if entry == nil || reply == nil || entry.id != reply.ID {
		return
	}
	entry.timer.Stop()
	r.activeEditor = nil
	_ = r.editorSend(hostipc.Message{Kind: hostipc.EditorResult, Request: entry.request, EditorReply: reply})
	if visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(s.HWND()); visible == 0 && len(r.waiters) == 0 {
		s.Suspend(nil)
	}
}
