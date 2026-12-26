//go:build windows

package inputhost

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

func TestCompletionAttentionQueuePressureDoesNotFailHost(t *testing.T) {
	role := newQuickInputRole(nil, nil)
	s := &quickInputSurface{Surface: webviewhost.NewSurface(webviewhost.Options{Role: role}), role: role}
	for range s.CommandCapacity() {
		_ = s.Dispatch(context.Background(), func() {})
	}
	for _, closed := range []bool{false, true} {
		if closed {
			s.CloseDone()
		}
		var busy atomic.Bool
		if err := serveHostCommand(context.Background(), s, nil, &busy, hostipc.Message{Kind: hostipc.ReplyCompleted}, nil, nil); err != nil {
			t.Fatalf("optional completion failed host command loop (closed=%v): %v", closed, err)
		}
		if s.PendingCommands() != s.CommandCapacity() {
			t.Fatal("completion replaced queued work")
		}
	}
}

// Showing without activation allows background/layout tests to run even when
// Windows has not granted this process foreground-activation permission.
func backgroundExperienceSurface(t *testing.T) *quickInputSurface {
	t.Helper()
	if err := webviewhost.CheckInteractiveDesktop(); err != nil {
		t.Fatal(err)
	}
	s, err := startNativeSurface(t.TempDir(), nil, func(err error) { t.Errorf("surface: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	surfaceSync(t, s, func() {
		s.role.positionForShow(s.Surface)
		s.ShowContent(true)
		webviewhost.User32DLL.NewProc("ShowWindow").Call(s.HWND(), 4) // SW_SHOWNOACTIVATE
	})
	return s
}

func TestNativeChatSendStability(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_GATE") != "1" {
		t.Skip("explicit desktop gate required")
	}
	if os.Getenv("ASTERHAND_CHAT_GATE_CHILD") != "1" {
		runChatGateAtMedium(t)
		return
	}
	useChineseChatLocale(t)
	s := backgroundExperienceSurface(t)
	fixture, err := os.ReadFile(filepath.Join("..", "..", "tests", "fixtures", "chat-send-stability.js"))
	if err != nil {
		t.Fatal(err)
	}
	evaluate(t, s, string(fixture))
	waitChatScript(t, s, `Boolean(window.__sendStability)`)
	result := evaluate(t, s, `window.__sendStability`)
	if !strings.Contains(result, `"ok":true`) {
		t.Fatal(result)
	}
	t.Log(result)
}

func TestNativeChatCompletionAttention(t *testing.T) {
	if os.Getenv("ASTERHAND_CHAT_GATE") != "1" {
		t.Skip("explicit desktop gate required")
	}
	if os.Getenv("ASTERHAND_CHAT_GATE_CHILD") != "1" {
		runChatGateAtMedium(t)
		return
	}
	s := backgroundExperienceSurface(t)
	var busy atomic.Bool
	deliver := func() {
		t.Helper()
		if err := serveHostCommand(context.Background(), s, nil, &busy, hostipc.Message{Kind: hostipc.ReplyCompleted}, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	var before uintptr
	surfaceSync(t, s, func() {
		before, _, _ = webviewhost.User32DLL.NewProc("GetForegroundWindow").Call()
		if before == s.HWND() {
			t.Error("fixture must be in background")
		}
	})
	deliver()
	surfaceSync(t, s, func() {
		foreground, _, _ := webviewhost.User32DLL.NewProc("GetForegroundWindow").Call()
		if !s.Attention() || foreground != before {
			t.Error("background completion did not request attention without activation")
		}
		// Activation message is tested here; a physical taskbar click remains a user check.
		s.role.HandleWindowEvent(s.Surface, s.HWND(), 0x0006, 1, 0)
		if s.Attention() {
			t.Error("activation retained attention")
		}
		webviewhost.User32DLL.NewProc("ShowWindow").Call(s.HWND(), 6)
	})
	deliver()
	surfaceSync(t, s, func() {
		iconic, _, _ := webviewhost.User32DLL.NewProc("IsIconic").Call(s.HWND())
		if !s.Attention() || iconic == 0 || s.ContentVisible() {
			t.Error("minimized completion resumed content/window or lost attention")
		}
		s.Hide(false)
		if s.Attention() {
			t.Error("hide retained attention")
		}
	})
	deliver()
	surfaceSync(t, s, func() {
		if s.Attention() {
			t.Error("hidden window requested taskbar attention")
		}
	})
	t.Log("Real parent-command dispatch, background/minimized attention state, no activation/resume, activation-message and hide cleanup passed; taskbar pixels require visual acceptance.")
}
