package webviewhost

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/quickinput/assets"
	"github.com/jackgan90/Asterhand/web"
)

func TestFormulaResourceInventoryAndIntegrity(t *testing.T) {
	data, err := assets.FS.ReadFile("vendor/katex/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var vendor struct {
		Version string            `json:"version"`
		Files   map[string]string `json:"files"`
	}
	if err = json.Unmarshal(data, &vendor); err != nil {
		t.Fatal(err)
	}
	if vendor.Version == "" || len(vendor.Files) < 4 {
		t.Fatal("missing formula dependency inventory")
	}
	for name, digest := range vendor.Files {
		body, err := assets.FS.ReadFile("vendor/katex/" + name)
		if err != nil {
			t.Fatal(err)
		}
		actual := sha256.Sum256(body)
		if hex.EncodeToString(actual[:]) != digest {
			t.Fatalf("vendor resource modified: %s", name)
		}
		if name != "LICENSE" {
			served, mime, status := InputResource("GET", SurfaceOrigin+"/quick-input/vendor/katex/"+name)
			if status != 200 || mime == "" || len(served) != len(body) {
				t.Fatalf("resource unavailable: %s %d %s", name, status, mime)
			}
		}
	}
	for _, name := range []string{"../katex.mjs", "fonts/unknown.woff2", "fonts/../katex.mjs", "katex.mjs?x", "LICENSE", "manifest.json"} {
		if _, _, status := InputResource("GET", SurfaceOrigin+"/quick-input/vendor/katex/"+name); status != 403 {
			t.Fatalf("unexpected resource permitted: %s", name)
		}
	}
	if !strings.Contains(InputCSP, "font-src 'self'") || strings.Contains(InputCSP, "unsafe-") {
		t.Fatal("formula CSP widened beyond local fonts")
	}
}

func TestSharedWebAssetsWhitelist(t *testing.T) {
	for _, name := range []string{"i18n-runtime.mjs", "worker-interaction-model.mjs"} {
		want, err := web.Files.ReadFile(name)
		if err != nil {
			t.Fatalf("read embedded web/%s: %v", name, err)
		}
		got, mime, status := InputResource("GET", SurfaceOrigin+"/web/"+name)
		if status != 200 || mime != "application/javascript; charset=utf-8" || string(got) != string(want) {
			t.Fatalf("shared web asset %s: status=%d mime=%q len=%d want=%d", name, status, mime, len(got), len(want))
		}
	}
	for _, blocked := range []string{
		"app.js",
		"i18n.mjs",
		"workers-panel.mjs",
		"../app.js",
		"i18n-runtime.mjs?query=1",
	} {
		if _, _, status := InputResource("GET", SurfaceOrigin+"/web/"+blocked); status != 403 {
			t.Fatalf("unauthorized web asset %s returned status=%d, want 403", blocked, status)
		}
	}
}
