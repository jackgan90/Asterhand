package web

import (
	"testing"

	"github.com/jackgan90/Asterhand/internal/testutil/webmodules"
)

func TestPageModuleRoots(t *testing.T) {
	for _, page := range []string{"index.html", "management.html"} {
		for _, name := range webmodules.Closure(t, Files, page) {
			if data, err := Files.ReadFile(name); err != nil || len(data) == 0 {
				t.Fatalf("missing %s module %s: %v", page, name, err)
			}
		}
	}
	for _, name := range []string{
		"desktop-panel.html", "desktop-panel-app.mjs", "panel/desktop-panel.html",
		"panel/desktop-panel-app.mjs", "input.js", "capture.html", "sharedweb/../panel/desktop-panel.html",
	} {
		if _, err := Files.ReadFile(name); err == nil {
			t.Errorf("private resource exposed to web: %s", name)
		}
	}
}
