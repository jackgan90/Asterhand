package app

import (
	"mime"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/testutil/webmodules"
	"github.com/jackgan90/Asterhand/web"
)

func TestWebStylesheetsAreEmbeddedAndServed(t *testing.T) {
	for _, page := range []string{"index.html", "management.html"} {
		html, err := web.Files.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		links := regexp.MustCompile(`<link\s+rel="stylesheet"\s+href="([^"]+)"`).FindAllSubmatch(html, -1)
		if len(links) == 0 {
			t.Fatal("no stylesheet links in the embedded page")
		}
		a := &App{webAddress: "127.0.0.1:17432"}
		for _, link := range links {
			path := "/" + strings.TrimPrefix(strings.TrimPrefix(string(link[1]), "./"), "/")
			t.Run(page+path, func(t *testing.T) {
				want, err := web.Files.ReadFile(strings.TrimPrefix(path, "/"))
				if err != nil {
					t.Fatal(err)
				}
				w := httptest.NewRecorder()
				a.local(w, httptest.NewRequest(http.MethodGet, "http://"+a.webAddress+path, nil))
				kind, _, err := mime.ParseMediaType(w.Header().Get("Content-Type"))
				if w.Code != http.StatusOK || err != nil || kind != "text/css" {
					t.Fatalf("stylesheet response: status=%d type=%q error=%v", w.Code, kind, err)
				}
				if len(want) == 0 || w.Body.String() != string(want) {
					t.Fatal("stylesheet content differs from embedded resource or is empty")
				}
			})
		}
	}
}

func TestWebModulesUseExecutableMIMEWithNoSniff(t *testing.T) {
	// Windows MIME associations can register .mjs as plain text. The served
	// application must not depend on the host's file associations.
	previous := mime.TypeByExtension(".mjs")
	if previous == "" {
		previous = "text/javascript"
	}
	if err := mime.AddExtensionType(".mjs", "text/plain"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mime.AddExtensionType(".mjs", previous) })
	a := &App{webAddress: "127.0.0.1:17432"}
	for _, page := range []string{"index.html", "management.html"} {
		for _, module := range webmodules.Closure(t, web.Files, page) {
			path := "/" + module
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				t.Run(page+"/"+method+path, func(t *testing.T) {
					r := httptest.NewRequest(method, "http://"+a.webAddress+path, nil)
					w := httptest.NewRecorder()
					a.local(w, r)
					kind, _, err := mime.ParseMediaType(w.Header().Get("Content-Type"))
					if w.Code != http.StatusOK || err != nil || kind != "application/javascript" {
						t.Fatalf("module response: status=%d type=%q error=%v", w.Code, kind, err)
					}
					if w.Header().Get("X-Content-Type-Options") != "nosniff" {
						t.Fatal("module response removed nosniff")
					}
					data, err := web.Files.ReadFile(module)
					if err != nil || (method == http.MethodGet && w.Body.String() != string(data)) {
						t.Fatal("module content differs from embedded resource")
					}
					if method == http.MethodHead && w.Body.Len() != 0 {
						t.Fatal("HEAD returned a body")
					}
				})
			}
		}
	}
	for _, path := range []string{"/missing.mjs", "/webview2-bridge.mjs"} {
		w := httptest.NewRecorder()
		a.local(w, httptest.NewRequest(http.MethodGet, "http://"+a.webAddress+path, nil))
		if w.Code == http.StatusOK || strings.Contains(w.Body.String(), "<script") {
			t.Fatalf("unknown asset served as page: %s status=%d", path, w.Code)
		}
	}
}
