//go:build windows

package webviewhost

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"unsafe"
)

type stubTestRole struct{}

func (stubTestRole) TitleKey() string                 { return "brand.quickinput_window_title" }
func (stubTestRole) PageURL(*Surface) string          { return "https://test.asterhand.invalid/" }
func (stubTestRole) ProfileDir(s *Surface) string     { return filepath.Join(s.Home(), "test-profile") }
func (stubTestRole) WindowStyles() (uintptr, uintptr) { return WsPopup, WsExAppWindow }
func (stubTestRole) HandleMessage(*Surface, string)   {}

func TestNativeDispatchBeforeWindowCreation(t *testing.T) {
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" {
		t.Skip("requires native desktop message queue")
	}
	runtime.LockOSThread()
	s := NewSurface(Options{Home: t.TempDir(), Role: stubTestRole{}})
	defer s.dispose()
	_ = s.Update("frost")
	_ = s.UpdateLocale("en-US")
	completed := make(chan struct{}, 12)
	for range 2 {
		if err := s.Dispatch(context.Background(), func() { completed <- struct{}{} }); err != nil {
			t.Fatal(err)
		}
	}
	concurrent := make(chan error, 1)
	go func() {
		for range 10 {
			if err := s.Dispatch(context.Background(), func() { completed <- struct{}{} }); err != nil {
				concurrent <- err
				return
			}
		}
		concurrent <- nil
	}()
	if err := s.createWindow(); err != nil {
		t.Fatal(err)
	}
	if err := <-concurrent; err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for len(completed) < 12 && time.Now().Before(deadline) {
		var m NativeMessage
		for {
			has, _, _ := User32DLL.NewProc("PeekMessageW").Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, 1)
			if has == 0 {
				break
			}
			User32DLL.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&m)))
			User32DLL.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&m)))
		}
		time.Sleep(time.Millisecond)
	}
	if len(completed) != 12 || s.theme != "frost" || s.locale != "en-US" {
		t.Fatalf("stranded creation queue: completed=%d pending=%d theme=%s locale=%s", len(completed), len(s.commands), s.theme, s.locale)
	}
}
