//go:build windows

package managementhost

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/jackgan90/Asterhand/internal/buildinfo"
	"github.com/jackgan90/Asterhand/internal/i18n"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/platform/userprocess"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"golang.org/x/sys/windows"
)

// Run accepts only the inherited anonymous pipes. No URL, login token or
// profile location is accepted from the command line or environment.
func Run() error {
	for _, f := range []*os.File{os.Stdin, os.Stdout} {
		h := windows.Handle(f.Fd())
		kind, err := windows.GetFileType(h)
		if err != nil || kind != windows.FILE_TYPE_PIPE {
			return ipc.ErrProtocol
		}
		if err = windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, 0); err != nil {
			return err
		}
	}
	if err := userprocess.VerifyToken(windows.GetCurrentProcessToken()); err != nil {
		return err
	}
	if err := webviewhost.CheckInteractiveDesktop(); err != nil {
		return err
	}
	if err := webviewhost.CheckRuntimePolicy(); err != nil {
		return err
	}
	webviewhost.User32DLL.NewProc("SetProcessDpiAwarenessContext").Call(^uintptr(3))
	peer, m, err := ipc.AcceptHost(os.Stdin, os.Stdout)
	if err != nil {
		return err
	}
	defer peer.Close()
	var init ipc.Initialization
	if json.Unmarshal(m.Payload, &init) != nil || !validInitialization(init) {
		return ipc.ErrProtocol
	}
	i18n.SetDefaultPreference(init.Locale)
	r := &role{init: init, peer: peer, files: selections{roots: init.ProtectedRoots}}
	return r.serve()
}

func validInitialization(init ipc.Initialization) bool {
	return init.Version == buildinfo.Version && init.Source == buildinfo.SourceDigest &&
		init.Platform == "windows" && filepath.IsAbs(init.Home) && slices.Contains(init.ProtectedRoots, init.Home) &&
		i18n.ValidLocale(init.Locale) && (init.Theme == "star" || init.Theme == "frost")
}

// Run the pipe reader independently of STA creation. Shutdown also works
// during navigation and while a close confirmation or native dialog is open.
func (r *role) serve() error {
	failed := make(chan error, 1)
	s := webviewhost.NewSurface(webviewhost.Options{
		Home: r.init.Home, Theme: r.init.Theme, Locale: r.init.Locale, Role: r,
		OnFailure: func(err error) {
			select {
			case failed <- err:
			default:
			}
		},
	})
	go s.Run()
	ended := make(chan error, 1)
	go func() { ended <- r.read(s) }()
	timeout := time.NewTimer(15 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case <-s.Done():
			return s.CloseError()
		case err := <-s.Ready():
			timeout.Stop()
			if err != nil {
				_ = s.Close()
				return err
			}
		case err := <-failed:
			_ = s.Close()
			return err
		case <-timeout.C:
			_ = s.Close()
			return i18n.Err("err.management.unavailable")
		case err := <-ended:
			closeErr := s.Close()
			if err != nil {
				return err
			}
			return closeErr
		}
	}
}

func (r *role) read(s *webviewhost.Surface) error {
	for {
		m, err := r.peer.Read()
		if err != nil {
			return err
		}
		if m.Type == ipc.Shutdown {
			return nil
		}
		if err = s.Dispatch(context.Background(), func() {
			if !s.Closing() && s.PageInitialized() {
				r.fromNode(s, m)
			}
		}); err != nil {
			return err
		}
	}
}
