//go:build windows

package inputhost

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNativeSurfaceVisualCapture(t *testing.T) {
	requireNativeDesktop(t)
	directory := os.Getenv("ASTERHAND_SURFACE_CAPTURE")
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" || directory == "" {
		t.Skip("explicit visual output required")
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	s, err := startNativeSurface(t.TempDir(), nil, func(err error) { t.Errorf("surface: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// A visible WebView is required for a real compositor capture. This window
	// belongs to this isolated test; it never loads another application's page.
	s.Toggle()
	for _, theme := range []string{"star", "frost"} {
		if err = s.Update(theme); err != nil {
			t.Fatal(err)
		}
		evaluate(t, s, `document.querySelector('#input').value='在灵感出现的瞬间，记下来。\n下一步，从这里开始。';document.querySelector('#input').dispatchEvent(new Event('input'));true`)
		captureExperience(t, s, filepath.Join(directory, "quick-input-"+theme+".png"))
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
}
