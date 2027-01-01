//go:build windows

package inputassets

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackgan90/Asterhand/internal/quickinput/assets"
	"github.com/jackgan90/Asterhand/internal/testutil/webmodules"
	"github.com/jackgan90/Asterhand/web/sharedassets"
)

func TestInputModuleClosureIsEmbeddedAndAllowed(t *testing.T) {
	closureFiles := fstest.MapFS{}
	if err := fs.WalkDir(assets.FS, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := fs.ReadFile(assets.FS, name)
		closureFiles[name] = &fstest.MapFile{Data: body}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	aliases := map[string]string{}
	for _, name := range []string{
		"command-run.mjs",
		"i18n-runtime.mjs",
		"crypto-fallback.mjs",
		"live-editors.mjs",
		"markdown-markup.mjs",
		"markdown-table.mjs",
		"markdown-render.mjs",
		"worker-interaction-model.mjs",
	} {
		shared, err := sharedassets.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		closureFiles["shared/"+name] = &fstest.MapFile{Data: shared}
		aliases["../../../web/sharedassets/"+name] = "shared/" + name
	}
	for _, entry := range []string{"index.html", "command-log.html", "notification.html", "worker-action.html"} {
		for _, module := range webmodules.ClosureWithAliases(t, closureFiles, entry, aliases) {
			uri := SurfaceOrigin + "/quick-input/" + module
			if strings.HasPrefix(module, "shared/") {
				uri = SurfaceOrigin + "/web/sharedassets/" + strings.TrimPrefix(module, "shared/")
			}
			body, mime, status := InputResource("GET", uri)
			if status != 200 || mime != "application/javascript; charset=utf-8" || len(body) == 0 {
				t.Fatalf("module %s status=%d type=%s", module, status, mime)
			}
		}
	}
	if body, mime, status := InputResource("GET", SurfaceOrigin+"/quick-input/chat-state.mjs"); status != 200 || mime != "application/javascript; charset=utf-8" || len(body) == 0 {
		t.Fatalf("chat-state.mjs status=%d type=%s", status, mime)
	}
	if body, mime, status := InputResource("GET", SurfaceOrigin+"/web/sharedassets/markdown.css"); status != 200 || mime != "text/css; charset=utf-8" || len(body) == 0 {
		t.Fatalf("shared markdown.css status=%d type=%s", status, mime)
	}
	for _, uri := range []string{
		SurfaceOrigin + "/quick-input/unknown.mjs", SurfaceOrigin + "/quick-input/chat-state.mjs?query",
		SurfaceOrigin + "/quick-input/../app.js",
		SurfaceOrigin + "/quick-input/webview2-bridge.mjs?query", "https://example.invalid/input.js",
		SurfaceOrigin + ".evil/quick-input/input.js",
		SurfaceOrigin + "/web/app.js", SurfaceOrigin + "/web/sharedweb/i18n.mjs",
		SurfaceOrigin + "/web/panel/desktop-panel.html", "https://management.asterhand.invalid/management.html",
		SurfaceOrigin + "/web/sharedassets/i18n-runtime.mjs?x", SurfaceOrigin + "/web/sharedassets/../app.js",
	} {
		if _, _, status := InputResource("GET", uri); status != 403 {
			t.Fatalf("allowed unexpected resource %s", uri)
		}
	}
	if _, _, status := InputResource("POST", SurfaceURL); status != 403 {
		t.Fatal("allowed a write")
	}
	if !strings.Contains(InputCSP, "connect-src 'none'") {
		t.Fatal("input networking enabled")
	}
}
