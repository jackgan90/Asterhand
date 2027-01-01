package inputassets

import (
	"bytes"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/web/sharedassets"
)

func TestLogPageStyleClosure(t *testing.T) {
	entry, err := url.Parse(SurfaceOrigin + "/quick-input/command-log.html")
	if err != nil {
		t.Fatal(err)
	}
	page, mime, status := InputResource("GET", entry.String())
	if status != 200 || mime != "text/html; charset=utf-8" {
		t.Fatalf("log page status=%d type=%s", status, mime)
	}
	styles := regexp.MustCompile(`<link\s+rel="stylesheet"\s+href="([^"]+)"`)
	icons := regexp.MustCompile(`url\(\s*['"]?([^'") ]+)`)
	want := map[string]bool{"/quick-input/command-log.css": true, "/web/sharedassets/desktop-chrome.css": true, "/web/sharedassets/tokens.css": true}
	for _, match := range styles.FindAllSubmatch(page, -1) {
		sheet, err := entry.Parse(string(match[1]))
		if err != nil || !want[sheet.Path] {
			t.Fatalf("unexpected log stylesheet %q", match[1])
		}
		delete(want, sheet.Path)
		css, mime, status := InputResource("GET", sheet.String())
		if status != 200 || mime != "text/css; charset=utf-8" || len(css) == 0 {
			t.Fatalf("log style %s status=%d type=%s", sheet, status, mime)
		}
		if name, ok := strings.CutPrefix(sheet.Path, "/web/sharedassets/"); ok {
			src, err := sharedassets.FS.ReadFile(name)
			if err != nil || !bytes.Equal(src, css) {
				t.Fatalf("log style %s is not the shared asset", name)
			}
		}
		for _, icon := range icons.FindAllSubmatch(css, -1) {
			target, err := sheet.Parse(string(icon[1]))
			if err != nil {
				t.Fatal(err)
			}
			body, mime, status := InputResource("GET", target.String())
			if status != 200 || mime != "image/svg+xml" || len(body) == 0 {
				t.Fatalf("log icon %s status=%d type=%s", target, status, mime)
			}
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing log styles %v", want)
	}
	for _, file := range []string{"tokens.css?x", "desktop-chrome.css/../tokens.css", "../platform/desktop-bridge.mjs", "list-reconciler.mjs"} {
		if _, _, status := InputResource("GET", SurfaceOrigin+"/web/sharedassets/"+file); status != 403 {
			t.Errorf("input origin served %s", file)
		}
	}
}
