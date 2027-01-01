//go:build windows

package managementhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/platform/filedialog"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
	wv "github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

// All window, editor and chooser state belongs to the surface STA.
type role struct {
	resourceServer
	init         ipc.Initialization
	peer         *ipc.Peer
	files        selections
	closePending bool
	picking      bool
	inspecting   bool
	minimized    bool
	shown        bool
	editors      map[string]bool
	restore      ipc.Placement
}

func (*role) TitleKey() string                 { return "brand.management_window_title" }
func (*role) ProfileName() string              { return "AsterhandManagement" }
func (*role) InPrivate() bool                  { return true }
func (*role) WindowClass() string              { return "Asterhand.Management" }
func (*role) MessageLimit() int                { return ipc.MaxMessageBytes }
func (*role) UseNativeFrame() bool             { return true }
func (*role) TransparentBackground() bool      { return true }
func (*role) WindowStyles() (uintptr, uintptr) { return wv.WsOverlappedWindow, wv.WsExAppWindow }
func (*role) FramelessWindow() wv.FramelessConfig {
	return wv.FramelessConfig{TitlebarHeight: 40, MinWidth: 880, MinHeight: 600}
}
func (r *role) ProfileDir(*wv.Surface) string {
	return filepath.Join(r.init.Home, "ui", "management", "profile")
}
func (r *role) AppUserModelID() string {
	path, err := winfs.PathIdentity(r.init.Home)
	if err != nil {
		return ""
	}
	hash := sha256.Sum256([]byte(path))
	return "Asterhand.Management." + hex.EncodeToString(hash[:16])
}

func (r *role) setTitle(s *wv.Surface) {
	title := i18n.T(s.Locale(), r.TitleKey())
	name := r.init.Name
	if name == "" {
		name = i18n.T(s.Locale(), "common.default_node_name")
	}
	title = name + " · " + title
	if r.init.Instance != "" {
		title = i18n.T(s.Locale(), "web.management.instance", map[string]string{"instance": r.init.Instance}) + " · " + title
	}
	ptr, _ := windows.UTF16PtrFromString(title)
	wv.User32DLL.NewProc("SetWindowTextW").Call(s.HWND(), uintptr(unsafe.Pointer(ptr)))
}

func (r *role) pageInitialization(runtimeVersion string) ipc.Message {
	r.init.PageInfo.Layout = r.init.Placement.Layout
	r.init.PageInfo.WebView2Version = runtimeVersion
	return ipc.Message{Type: ipc.Initialize, Payload: ipc.Body(r.init.PageInfo)}
}

func (r *role) startPage(s *wv.Surface, page string) {
	s.SetDocumentReady(true)
	r.restore.Layout = r.init.Placement.Layout
	r.setTitle(s)
	if err := s.InstallDropBridge(); err != nil {
		s.SignalReady(err)
		return
	}
	if err := s.PostJSON(r.pageInitialization(s.Version())); err != nil {
		s.SignalReady(err)
		return
	}
	s.SetPageInitialized(true)
	s.SignalReady(r.peer.Send(ipc.Message{Type: ipc.Ready, ID: page}))
}

func (r *role) HandleMessage(s *wv.Surface, raw string) {
	var m ipc.Message
	if json.Unmarshal([]byte(raw), &m) != nil {
		return
	}
	if !s.DocumentReady() {
		if m.Type == ipc.Ready && ipc.Validate(m, ipc.FromHost) == nil {
			r.startPage(s, m.ID)
		}
		return
	}
	if m.Type == "" {
		r.dragEvent(s, raw)
		return
	}
	if ipc.Validate(m, ipc.FromHost) != nil {
		return
	}
	switch m.Type {
	case ipc.WindowAction, ipc.Request:
		r.pageRequest(s, m, wv.AllowForegroundTransfer, func(msg ipc.Message) { r.send(s, msg) })
	case ipc.CloseDecision:
		if !r.closePending {
			return
		}
		r.closePending = false
		var decision ipc.Decision
		if json.Unmarshal(m.Payload, &decision) == nil {
			r.send(s, m)
			if decision.Allow {
				if err := s.Dispatch(context.Background(), s.BeginClose); err != nil {
					s.NotifyFailure(err)
				}
			} else if r.minimized && len(r.editors) == 0 {
				s.Suspend(nil)
			}
		}
	case ipc.EditorReply:
		if !r.editors[m.ID] {
			return
		}
		delete(r.editors, m.ID)
		r.send(s, m)
		if r.minimized && len(r.editors) == 0 && !r.closePending {
			s.Suspend(nil)
		}
	}
}

// The foreground host must grant permission before the node asks its
// sibling input host to present a chat or log window.
func (r *role) pageRequest(s *wv.Surface, m ipc.Message, grant func(), send func(ipc.Message)) {
	if m.Type == ipc.WindowAction {
		var cmd ipc.WindowCommand
		if json.Unmarshal(m.Payload, &cmd) != nil {
			return
		}
		switch cmd.Action {
		case "layout":
			r.restore.Layout = *cmd.Layout
		case "open_chat":
			grant()
			send(m)
		case "restore":
			if r.closePending && r.minimized {
				// Restore outside the WebView callback. ShowWindow can synchronously
				// dispatch size/visibility events back into this surface.
				err := s.Dispatch(context.Background(), func() {
					if !s.Closing() && r.closePending && r.minimized {
						r.show(s)
					}
				})
				if err != nil {
					s.NotifyFailure(err)
				}
			}
		default:
			s.WindowAction(cmd.Action)
		}
		return
	}
	switch m.Op {
	case "commands.pick_script", "files.pick":
		r.pick(s, m)
	case "commands.open_logs":
		m = withLogAnchor(s.HWND(), m)
		grant()
		send(m)
	default:
		send(m)
	}
}

func (r *role) send(s *wv.Surface, m ipc.Message) {
	if err := r.peer.Send(m); err != nil {
		s.NotifyFailure(err)
	}
}

func (r *role) fromNode(s *wv.Surface, m ipc.Message) {
	switch m.Type {
	case ipc.Activate:
		r.show(s)
	case ipc.Appearance:
		var next ipc.AppearanceInfo
		if json.Unmarshal(m.Payload, &next) != nil {
			return
		}
		r.init.AppearanceInfo = next
		s.SetThemeLocale(next.Theme, next.Locale)
		i18n.SetDefaultPreference(next.Locale)
		s.ApplyFrameColor()
		r.setTitle(s)
	case ipc.EditorRequest:
		if r.editors == nil {
			r.editors = make(map[string]bool)
		}
		r.editors[m.ID] = true
		if r.minimized {
			s.Resume()
		}
	case ipc.FilePick, ipc.NativeDrag:
		r.completeSelection(s, m)
		return
	case ipc.Response, ipc.Changed:
	default:
		return
	}
	if err := s.PostJSON(m); err != nil {
		s.NotifyFailure(err)
	}
}

func (r *role) OnClose(s *wv.Surface) {
	if s.Closing() || r.closePending {
		return
	}
	if !s.PageInitialized() {
		s.BeginClose()
		return
	}
	r.closePending = true
	if r.minimized {
		s.Resume()
	}
	m := ipc.Message{Type: ipc.CloseRequest}
	r.send(s, m)
	if err := s.PostJSON(m); err != nil {
		s.NotifyFailure(err)
	}
}

func (r *role) OnBeforeClose(s *wv.Surface) {
	filedialog.Cancel(s.HWND())
	if !r.shown {
		return
	}
	r.remember(s)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	payload := ipc.Body(ipc.WindowCommand{Action: "placement", Placement: &r.restore})
	_ = r.peer.SendAndWait(ctx, ipc.Message{Type: ipc.WindowAction, Payload: payload})
}
