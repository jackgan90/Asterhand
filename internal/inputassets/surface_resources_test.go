package inputassets

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/quickinput/assets"
	"github.com/jackgan90/Asterhand/web/sharedassets"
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
	for _, name := range []string{"crypto-fallback.mjs", "i18n-runtime.mjs", "worker-interaction-model.mjs"} {
		want, err := sharedassets.FS.ReadFile(name)
		if err != nil {
			t.Fatalf("read embedded web/%s: %v", name, err)
		}
		got, mime, status := InputResource("GET", SurfaceOrigin+"/web/sharedassets/"+name)
		if status != 200 || mime != "application/javascript; charset=utf-8" || string(got) != string(want) {
			t.Fatalf("shared web asset %s: status=%d mime=%q len=%d want=%d", name, status, mime, len(got), len(want))
		}
	}
	for _, blocked := range []string{
		"app.js",
		"management.html",
		"../sharedweb/ui.mjs",
		"i18n.mjs",
		"workers-panel.mjs",
		"../app.js",
		"i18n-runtime.mjs?query=1",
	} {
		if _, _, status := InputResource("GET", SurfaceOrigin+"/web/sharedassets/"+blocked); status != 403 {
			t.Fatalf("unauthorized web asset %s returned status=%d, want 403", blocked, status)
		}
	}
}

func TestCaptureSharedThemeAllowlist(t *testing.T) {
	const prefix = CaptureOrigin + "/web/sharedassets/"
	want, err := sharedassets.FS.ReadFile("tokens.css")
	if err != nil {
		t.Fatal(err)
	}
	body, mime, status := CaptureResource(prefix+"tokens.css", "epoch")
	if status != 200 || mime != "text/css; charset=utf-8" || string(body) != string(want) {
		t.Fatalf("capture theme: status=%d mime=%q len=%d want=%d", status, mime, len(body), len(want))
	}
	for _, blocked := range []string{"tokens.css?x", "desktop-chrome.css", "crypto-fallback.mjs", "../style.css"} {
		if _, _, status := CaptureResource(prefix+blocked, "epoch"); status != 403 {
			t.Fatalf("capture served %s: status=%d", blocked, status)
		}
	}
}
