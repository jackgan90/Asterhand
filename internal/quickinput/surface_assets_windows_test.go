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
	for _, name := range []string{
		"command-run.mjs",
		"i18n-runtime.mjs",
		"live-editors.mjs",
		"markdown-markup.mjs",
		"markdown-table.mjs",
		"markdown-render.mjs",
		"worker-interaction-model.mjs",
	} {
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
		surfaceOrigin + "/web/app.js", surfaceOrigin + "/web/i18n.mjs",
		surfaceOrigin + "/web/i18n-runtime.mjs?x", surfaceOrigin + "/web/../app.js",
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

func TestCaptureModuleClosureIsEmbeddedAndAllowed(t *testing.T) {
	files, err := fs.Sub(inputAssets, "assets")
	if err != nil {
		t.Fatal(err)
	}
	closureFiles := fstest.MapFS{}
	if err = fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := fs.ReadFile(files, name)
		closureFiles[name] = &fstest.MapFile{Data: body}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sharedRuntime, err := web.Files.ReadFile("i18n-runtime.mjs")
	if err != nil {
		t.Fatal(err)
	}
	closureFiles["shared/i18n-runtime.mjs"] = &fstest.MapFile{Data: sharedRuntime}
	captureAliases := map[string]string{
		"../../../web/i18n-runtime.mjs": "shared/i18n-runtime.mjs",
	}
	c := &captureSurface{id: "closure-check", frame: captureFrame{mime: "image/png", pixels: []byte{1}}}
	const epoch = "closure-epoch"
	sawRuntime := false
	for _, module := range webmodules.ClosureWithAliases(t, closureFiles, "capture.html", captureAliases) {
		uri := captureOrigin + "/" + module
		if strings.HasPrefix(module, "shared/") {
			uri = captureOrigin + "/web/" + strings.TrimPrefix(module, "shared/")
			if module == "shared/i18n-runtime.mjs" {
				sawRuntime = true
			}
		}
		body, mime, status := c.resource("GET", uri, epoch)
		if status != 200 || mime != "application/javascript; charset=utf-8" || len(body) == 0 {
			t.Fatalf("capture module %s (%s) status=%d type=%s", module, uri, status, mime)
		}
	}
	if !sawRuntime {
		t.Fatal("capture.html closure did not include shared/i18n-runtime.mjs")
	}
	for _, uri := range []string{
		captureOrigin + "/web/worker-interaction-model.mjs",
		captureOrigin + "/web/app.js",
		captureOrigin + "/web/i18n.mjs",
		captureOrigin + "/web/markdown.css",
		captureOrigin + "/web/i18n-runtime.mjs?x",
		captureOrigin + "/web/../i18n-runtime.mjs",
	} {
		if _, _, status := c.resource("GET", uri, epoch); status != 403 {
			t.Fatalf("capture origin allowed unexpected web resource %s (status=%d)", uri, status)
		}
	}
}
