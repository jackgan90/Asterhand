//go:build windows

package webviewhost_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	wv "github.com/jackgan90/Asterhand/internal/webviewhost"
	"github.com/jackgan90/Asterhand/internal/webviewhost/webviewtest"
)

const testOrigin = "https://test.asterhand.invalid/"

type nativeDropRole struct {
	invalid chan bool
}

func (*nativeDropRole) TitleKey() string                { return "brand.dialog_title" }
func (*nativeDropRole) PageURL(*wv.Surface) string      { return testOrigin }
func (*nativeDropRole) ProfileDir(s *wv.Surface) string { return filepath.Join(s.Home(), "profile") }
func (*nativeDropRole) ProfileName() string             { return "TestPrivateDrop" }
func (*nativeDropRole) InPrivate() bool                 { return true }
func (*nativeDropRole) WindowStyles() (uintptr, uintptr) {
	return wv.WsOverlappedWindow, wv.WsExAppWindow
}
func (*nativeDropRole) FramelessWindow() wv.FramelessConfig {
	return wv.FramelessConfig{TitlebarHeight: 40, MinWidth: 480, MinHeight: 160}
}
func (*nativeDropRole) ContentSecurityPolicy() string { return "default-src 'none'; script-src 'self'" }
func (*nativeDropRole) ServeResource(_ *wv.Surface, method, uri string) ([]byte, string, int) {
	if method == "GET" {
		switch uri {
		case testOrigin:
			return []byte(`<!doctype html><script src="./ready.js"></script>`), "text/html", 200
		case testOrigin + "ready.js":
			return []byte(`window.chrome.webview.postMessage("ready")`), "application/javascript", 200
		}
	}
	return []byte("{}"), "application/json", 403
}

func (*nativeDropRole) HandleMessage(s *wv.Surface, raw string) {
	if raw == `"ready"` && !s.DocumentReady() {
		s.SetDocumentReady(true)
		s.SignalReady(s.InstallDropBridge())
	}
}

func (r *nativeDropRole) HandleAdditionalObjects(_ *wv.Surface, raw string, paths []string, err error) {
	r.invalid <- raw == `"test"` && len(paths) == 0 && err != nil
}

// Run the real WebView2 runtime at Medium IL against a disposable profile on
// a hidden HWND. The test never opens a local file or grants script file access.
func TestNativePrivateDrop(t *testing.T) {
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" {
		t.Skip("requires Windows desktop and WebView2")
	}
	if os.Getenv("ASTERHAND_CHAT_GATE_CHILD") != "1" {
		webviewtest.RunAtMedium(t)
		return
	}
	if err := wv.CheckInteractiveDesktop(); err != nil {
		t.Fatal(err)
	}
	r := &nativeDropRole{invalid: make(chan bool, 1)}
	s, err := wv.StartSurface(wv.Options{Home: t.TempDir(), Role: r})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("browser cleanup: %v", err)
			return
		}
		if !s.BrowserExited() {
			t.Error("profile released without BrowserProcessExited")
		}
	})
	webviewtest.Sync(t, s, func() {
		core, err := s.Core().Query("{f75f09a8-667e-4983-88d6-c8773f315e84}") // ICoreWebView2_13
		if err != nil {
			t.Error(err)
			return
		}
		defer core.Release()
		profile, err := core.Object(105) // get_Profile
		if err != nil {
			t.Error(err)
			return
		}
		defer profile.Release()
		name, err := profile.Text(3) // get_ProfileName
		if err != nil || name != r.ProfileName() {
			t.Errorf("name=%q err=%v", name, err)
		}
		var private int32
		if err := profile.Call(4, uintptr(unsafe.Pointer(&private))); err != nil || private != 1 {
			t.Errorf("InPrivate=%d err=%v", private, err)
		}
	})
	result := webviewtest.Evaluate(t, s, `window.chrome.webview.postMessageWithAdditionalObjects("test", [null]); true`)
	if result != "true" {
		t.Fatalf("script result=%q", result)
	}
	select {
	case rejected := <-r.invalid:
		if !rejected {
			t.Fatal("expected null attachment to be rejected")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing WebMessage with native attachments")
	}
}
