package managementhost

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/inputassets"
	"github.com/jackgan90/Asterhand/internal/testutil/webmodules"
	"github.com/jackgan90/Asterhand/web"
)

func TestManagementModuleAndStylesheetClosure(t *testing.T) {
	server := resourceServer{}
	page, err := web.Files.ReadFile("management.html")
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool)
	check := func(name, mime string) {
		seen[name] = true
		t.Helper()
		body, typ, status := server.ServeResource(nil, "GET", Origin+"/"+name)
		want, err := web.Files.ReadFile(name)
		if err != nil || status != 200 || !strings.HasPrefix(typ, mime+";") || !bytes.Equal(body, want) {
			t.Fatalf("resource %q: %d %q, %v", name, status, typ, err)
		}
	}
	check("management.html", "text/html")
	for _, module := range webmodules.Closure(t, web.Files, "management.html") {
		check(module, "application/javascript")
	}
	for _, match := range regexp.MustCompile(`<link rel="stylesheet" href="([^"]+)"`).FindAllSubmatch(page, -1) {
		check(strings.TrimPrefix(string(match[1]), "./"), "text/css")
	}
	check("icons/chevron.svg", "image/svg+xml")
	for name := range resources {
		if !seen[name] {
			t.Errorf("unused resource in management allowlist: %s", name)
		}
	}
	for _, part := range []string{"default-src 'none'", "script-src 'self'", "connect-src 'none'", "frame-ancestors 'none'", "object-src 'none'", "base-uri 'none'", "form-action 'none'"} {
		if !strings.Contains(server.ContentSecurityPolicy(), part) {
			t.Fatalf("missing CSP: %s", part)
		}
	}
}

func TestManagementPrivateOriginsMutuallyReject(t *testing.T) {
	server := resourceServer{}
	for _, url := range []string{inputassets.SurfaceURL, Origin + "/quick-input/index.html", Origin + "/index.html", Origin + "/app.js", Origin + "/api-client.mjs",
		Origin + "/panel/desktop-panel.html", Origin + "/desktop-panel.html", Origin + "/../management.html", PageURL + "?x", PageURL + "#x", Origin + "/%6danagement.html", "http://localhost/"} {
		if _, _, code := server.ServeResource(nil, "GET", url); code != 403 {
			t.Errorf("management served %s", url)
		}
	}
	if _, _, code := server.ServeResource(nil, "POST", PageURL); code != 403 {
		t.Fatal("management accepted POST")
	}
	for _, url := range []string{PageURL, inputassets.SurfaceOrigin + "/quick-input/management.html", inputassets.SurfaceOrigin + "/web/sharedweb/ui.mjs", inputassets.SurfaceOrigin + "/web/management-entry.mjs"} {
		if _, _, code := inputassets.InputResource("GET", url); code != 403 {
			t.Errorf("input served %s", url)
		}
	}
	if _, _, code := inputassets.InputResource("GET", inputassets.SurfaceURL); code != 200 {
		t.Fatal("input entry unreachable")
	}
}
