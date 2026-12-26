//go:build windows

package webviewhost

import "github.com/wailsapp/go-webview2/pkg/combridge"

type suspendCallback interface {
	combridge.IUnknown
	Completed(uintptr, int32) uintptr
}
type suspendHandler struct{ fn func(uintptr, int32) uintptr }

func (h *suspendHandler) Completed(code uintptr, success int32) uintptr { return h.fn(code, success) }

func init() {
	combridge.RegisterVTable[combridge.IUnknown, suspendCallback]("{00f206a7-9d17-4605-91f6-4e8e4de192e3}", func(this, code uintptr, success int32) uintptr {
		return combridge.Resolve[suspendCallback](this).Completed(code, success)
	})
}

// Resume wakes the WebView2 renderer and pushes current theme and locale.
func (s *Surface) Resume() {
	s.wantsSuspended = false
	s.powerGeneration++
	if s.core == nil || s.closing {
		return
	}
	if extension, err := s.core.Query("{A0D6DF20-3B92-416D-AA0C-437A9C727857}"); err == nil {
		_ = extension.Call(Wv2Core3Resume)
		extension.Release()
	}
	if s.documentReady {
		_ = s.PostJSON(map[string]string{"kind": "theme", "theme": s.theme})
		if s.locale != "" {
			_ = s.PostJSON(map[string]string{"kind": "locale", "locale": s.locale})
		}
	}
}

// Suspend invokes ICoreWebView2_3::TrySuspend when allowed by the current role.
func (s *Surface) Suspend(complete func()) {
	if policy, ok := s.role.(SuspendPolicy); ok && !policy.CanSuspend(s) {
		if complete != nil {
			complete()
		}
		return
	}
	s.wantsSuspended = true
	if s.core == nil || s.closing {
		if complete != nil {
			complete()
		}
		return
	}
	_ = s.controller.Call(Wv2ControllerPutIsVisible, 0)
	extension, err := s.core.Query("{A0D6DF20-3B92-416D-AA0C-437A9C727857}")
	if err != nil {
		if complete != nil {
			complete()
		}
		return
	}
	s.powerGeneration++
	generation := s.powerGeneration
	h := combridge.New[suspendCallback](&suspendHandler{fn: func(_ uintptr, _ int32) uintptr {
		defer extension.Release()
		if generation != s.powerGeneration && !s.wantsSuspended && !s.closing {
			_ = extension.Call(Wv2Core3Resume)
		}
		if complete != nil {
			complete()
		}
		return 0
	}})
	defer h.Close()
	if err = extension.Call(Wv2Core3TrySuspend, h.Ref()); err != nil {
		extension.Release()
		if complete != nil {
			complete()
		}
	}
}
