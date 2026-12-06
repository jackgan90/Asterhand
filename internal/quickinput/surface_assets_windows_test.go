//go:build windows

package quickinput

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackgan90/Asterhand/internal/testutil/webmodules"
	"github.com/jackgan90/Asterhand/web"
)

func TestInputModuleClosureIsEmbeddedAndAllowed(t *testing.T) {
	files, err := fs.Sub(inputAssets, "assets")
	if err != nil {
		t.Fatal(err)
	}
	closureFiles := fstest.MapFS{}
	if err = fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		body, err := fs.ReadFile(files, name)
		closureFiles[name] = &fstest.MapFile{Data: body}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	aliases := map[string]string{}
	for _, name := range []string{"command-run.mjs", "live-editors.mjs", "markdown-markup.mjs", "markdown-table.mjs", "markdown-render.mjs"} {
		shared, err := web.Files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		closureFiles["shared/"+name] = &fstest.MapFile{Data: shared}
		aliases["../../../web/"+name] = "shared/" + name
	}
	for _, entry := range []string{"index.html", "command-log.html", "notification.html", "worker-action.html"} {
		for _, module := range webmodules.ClosureWithAliases(t, closureFiles, entry, aliases) {
			uri := surfaceOrigin + "/quick-input/" + module
			if strings.HasPrefix(module, "shared/") {
				uri = surfaceOrigin + "/web/" + strings.TrimPrefix(module, "shared/")
			}
			body, mime, status := inputResource("GET", uri)
			if status != 200 || mime != "application/javascript; charset=utf-8" || len(body) == 0 {
				t.Fatalf("module %s status=%d type=%s", module, status, mime)
			}
		}
	}
	if body, mime, status := inputResource("GET", surfaceOrigin+"/web/markdown.css"); status != 200 || mime != "text/css; charset=utf-8" || len(body) == 0 {
		t.Fatalf("shared markdown.css status=%d type=%s", status, mime)
	}
	for _, uri := range []string{
		surfaceOrigin + "/quick-input/unknown.mjs", surfaceOrigin + "/quick-input/../app.js",
		surfaceOrigin + "/quick-input/webview2-bridge.mjs?query", "https://example.invalid/input.js",
		surfaceOrigin + ".evil/quick-input/input.js",
	} {
		if _, _, status := inputResource("GET", uri); status != 403 {
			t.Fatalf("allowed unexpected resource %s", uri)
		}
	}
	if _, _, status := inputResource("POST", surfaceURL); status != 403 {
		t.Fatal("allowed a write")
	}
	if !strings.Contains(inputCSP, "connect-src 'none'") {
		t.Fatal("input networking enabled")
	}
}
