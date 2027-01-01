//go:build windows

package managementhost

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/platform/filedialog"
	wv "github.com/jackgan90/Asterhand/internal/webviewhost"
)

func pickerOptions(locale string, m ipc.Message) (filedialog.Options, error) {
	if m.Op == "commands.pick_script" {
		return filedialog.Options{
			Title:   i18n.T(locale, "desktop.picker.title"),
			Filters: []filedialog.Filter{{Name: i18n.T(locale, "desktop.picker.filter_label"), Pattern: "*.bat;*.cmd;*.ps1"}},
		}, nil
	}
	var req struct {
		Mode string `json:"mode"`
	}
	if len(m.Payload) != 0 && json.Unmarshal(m.Payload, &req) != nil {
		return filedialog.Options{}, ipc.ErrProtocol
	}
	switch req.Mode {
	case "", "file":
		return filedialog.Options{Mode: filedialog.Open}, nil
	case "multiple":
		return filedialog.Options{Mode: filedialog.OpenMultiple}, nil
	case "folder":
		return filedialog.Options{Mode: filedialog.Folder}, nil
	}
	return filedialog.Options{}, ipc.ErrProtocol
}

func (r *role) pick(s *wv.Surface, m ipc.Message) {
	if r.picking || r.inspecting {
		r.fileError(s, m, i18n.Err("err.app.picker_busy"))
		return
	}
	opts, err := pickerOptions(s.Locale(), m)
	if err != nil {
		r.fileError(s, m, i18n.Err("err.management.protocol"))
		return
	}
	// Common Item Dialog runs its own message loop. Never show it from a
	// synchronous WebView2 callback and always bind it to this instance.
	r.picking = true
	err = s.Dispatch(context.Background(), func() {
		defer func() { r.picking = false }()
		if s.Closing() {
			return
		}
		paths, err := filedialog.Show(s.HWND(), opts)
		if s.Closing() {
			return
		}
		switch {
		case err != nil:
			r.fileError(s, m, i18n.Err("err.management.selection"))
		case len(paths) == 0:
			r.fileResult(s, m, ipc.Selection{Cancelled: true})
		default:
			r.stage(s, m, paths)
		}
	})
	if err != nil {
		r.picking = false
		r.fileError(s, m, i18n.Err("err.app.picker_busy"))
	}
}

func (r *role) stage(s *wv.Surface, m ipc.Message, paths []string) {
	r.inspectAsync(s, m, paths, func(msg ipc.Message, err error) {
		if err != nil {
			r.fileError(s, m, err)
			return
		}
		if err = r.peer.Send(msg); err != nil {
			delete(r.files.pending, m.ID)
			r.fileError(s, m, i18n.Err("err.management.unavailable"))
		}
	})
}

type selectionDispatcher interface {
	Dispatch(context.Context, func()) error
	Done() <-chan struct{}
	Closing() bool
	NotifyFailure(error)
}

// One inspection at a time. Only the path strings leave the STA; resolving
// junctions, opening files and reading network metadata can all block.
func (r *role) inspectAsync(s selectionDispatcher, m ipc.Message, paths []string, finish func(ipc.Message, error)) {
	if r.inspecting || (r.picking && m.Type == ipc.NativeDrag) {
		finish(ipc.Message{}, i18n.Err("err.app.picker_busy"))
		return
	}
	r.inspecting = true
	roots := r.files.roots
	go func() {
		v, err := inspectSelection(roots, paths, m, s.Done())
		select {
		case <-s.Done():
			return
		default:
		}
		dispatchErr := s.Dispatch(context.Background(), func() {
			r.inspecting = false
			if s.Closing() {
				return
			}
			if err != nil {
				finish(ipc.Message{}, err)
				return
			}
			finish(r.files.stage(v, time.Now()))
		})
		if dispatchErr != nil {
			s.NotifyFailure(dispatchErr)
		}
	}()
}

func (r *role) completeSelection(s *wv.Surface, m ipc.Message) {
	v, err := r.files.bind(m, time.Now())
	if err != nil {
		r.fileError(s, m, err)
		return
	}
	r.fileResult(s, m, v)
}

func (r *role) fileError(s *wv.Surface, m ipc.Message, err error) {
	text, key, _ := i18n.LocalizeError(s.Locale(), err)
	r.fileResult(s, m, ipc.Selection{ErrorKey: key, Error: text})
}

func (r *role) fileResult(s *wv.Surface, m ipc.Message, v ipc.Selection) {
	if m.Type == ipc.NativeDrag {
		_ = s.PostJSON(map[string]any{"type": "native_drop_staged", "payload": v})
		return
	}
	op := m.Op
	if op == "" {
		op = "files.pick"
	}
	_ = s.PostJSON(ipc.Message{Type: ipc.Response, ID: m.ID, Op: op, Failed: v.ErrorKey != "" || v.Error != "", Payload: ipc.Body(v)})
}

type drag struct{ Kind, Phase string }

func (r *role) dragEvent(s *wv.Surface, raw string) {
	var v drag
	if json.Unmarshal([]byte(raw), &v) != nil || v.Kind != "native_drag" {
		return
	}
	switch v.Phase {
	case "enter", "over", "leave":
		_ = s.PostJSON(map[string]string{"type": "native_drag_" + v.Phase})
	}
}

func (r *role) HandleAdditionalObjects(s *wv.Surface, raw string, paths []string, err error) {
	var event drag
	if !s.PageInitialized() || json.Unmarshal([]byte(raw), &event) != nil || event.Kind != "native_drag" || event.Phase != "drop" {
		return
	}
	m := ipc.Message{Type: ipc.NativeDrag, ID: rand.Text()}
	if err != nil || len(paths) == 0 {
		r.fileError(s, m, i18n.Err("err.desktop.drop_invalid"))
		return
	}
	r.stage(s, m, paths)
}
