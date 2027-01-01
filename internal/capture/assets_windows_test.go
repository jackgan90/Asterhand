//go:build windows

package capture

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackgan90/Asterhand/internal/quickinput/assets"
	"github.com/jackgan90/Asterhand/internal/testutil/webmodules"
	"github.com/jackgan90/Asterhand/web/sharedassets"
)

func TestCaptureModuleClosureIsEmbeddedAndAllowed(t *testing.T) {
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
	sharedRuntime, err := sharedassets.FS.ReadFile("i18n-runtime.mjs")
	if err != nil {
		t.Fatal(err)
	}
	closureFiles["shared/i18n-runtime.mjs"] = &fstest.MapFile{Data: sharedRuntime}
	captureAliases := map[string]string{
		"../../../web/sharedassets/i18n-runtime.mjs": "shared/i18n-runtime.mjs",
	}
	c := &captureSurface{id: "closure-check", frame: Frame{mime: "image/png", pixels: []byte{1}}}
	const epoch = "closure-epoch"
	sawRuntime := false
	for _, module := range webmodules.ClosureWithAliases(t, closureFiles, "capture.html", captureAliases) {
		uri := Origin + "/" + module
		if strings.HasPrefix(module, "shared/") {
			uri = Origin + "/web/sharedassets/" + strings.TrimPrefix(module, "shared/")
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
		Origin + "/web/sharedassets/worker-interaction-model.mjs",
		Origin + "/web/app.js",
		Origin + "/web/i18n.mjs",
		Origin + "/web/sharedassets/markdown.css",
		Origin + "/web/sharedassets/i18n-runtime.mjs?x",
		Origin + "/web/../i18n-runtime.mjs",
	} {
		if _, _, status := c.resource("GET", uri, epoch); status != 403 {
			t.Fatalf("capture origin allowed unexpected web resource %s (status=%d)", uri, status)
		}
	}
}
