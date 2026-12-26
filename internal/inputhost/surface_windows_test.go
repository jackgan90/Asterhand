//go:build windows

package inputhost

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/webviewhost/webviewtest"
)

func evaluate(t *testing.T, s *quickInputSurface, script string) string {
	t.Helper()
	return webviewtest.Evaluate(t, s.Surface, script)
}

func surfaceSync(t *testing.T, s *quickInputSurface, fn func()) {
	t.Helper()
	webviewtest.Sync(t, s.Surface, fn)
}

func waitChatScript(t *testing.T, s *quickInputSurface, script string) {
	t.Helper()
	webviewtest.WaitScript(t, s.Surface, script)
}

func captureExperience(t *testing.T, s *quickInputSurface, filename string) {
	t.Helper()
	webviewtest.CapturePreview(t, s.Surface, filename)
}

func requireNativeDesktop(t *testing.T) {
	t.Helper()
	webviewtest.RequireNativeDesktop(t)
}

func runChatGateAtMedium(t *testing.T) {
	t.Helper()
	webviewtest.RunAtMedium(t)
}

// These fixtures assert Chinese labels. The host supplies its locale at startup.
func useChineseChatLocale(t *testing.T) {
	t.Helper()
	prevPref := i18n.DefaultPreference()
	i18n.SetDefaultPreference("zh-CN")
	t.Cleanup(func() { i18n.SetDefaultPreference(prevPref) })
}

func TestNativeSurfacePrivateProfile(t *testing.T) {
	requireNativeDesktop(t)
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" {
		t.Skip("requires an explicitly enabled Windows interactive desktop")
	}
	loaded := make(chan struct{}, 1)
	s, err := startNativeSurface(t.TempDir(), func(raw string) {
		var message struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal([]byte(raw), &message) == nil && message.Kind == "ready" {
			select {
			case loaded <- struct{}{}:
			default:
			}
		}
	}, func(err error) { t.Errorf("renderer: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	select {
	case <-loaded:
		t.Logf("private surface loaded, runtime=%s", s.Version())
	case <-time.After(12 * time.Second):
		t.Fatal("no trusted ready message from private surface")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}
