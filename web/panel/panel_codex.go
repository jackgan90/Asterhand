package panel

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"sync"
)

// The bootstrap, transport and minimal catalog always come from the binary.
// In particular, a broken worktree must not break the diagnostic page.
var codexBootstrap = sync.OnceValue(func() string {
	return mustPanel(bundleESModules(panelTree{}, "panel/desktop-panel-codex-bootstrap.mjs"))
})

func codexDocument(kind string, fields map[string]string) string {
	payload := map[string]any{"format": "asterhand-panel", "version": 1, "kind": kind}
	for k, v := range fields {
		payload[k] = v
	}
	data, err := json.Marshal(payload) // Keep HTML escaping, including closing script tags.
	if err != nil {
		panic(err)
	}
	return `<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<style>:root{color-scheme:light dark;font:14px/1.5 system-ui}body{margin:1rem}pre{white-space:pre-wrap;overflow-wrap:anywhere}</style>
</head><body>
<script type="application/json" id="asterhand-panel-payload">` + string(data) + `</script>
<script type="module">` + codexBootstrap() + `</script></body></html>`
}

// Enforce our trusted template convention, not a general HTML sanitizer.
var (
	panelBoundaries = regexp.MustCompile(`(?i)</?(?:body|style|script)\b`)
	forbiddenLayout = regexp.MustCompile(`(?i)<(?:iframe|object|embed|base|link|meta)\b|[\s/](?:on[a-z]+|src(?:doc|set)?|(?:xlink:)?href|action|formaction)\s*=|asterhand-panel-(?:module|payload)`)
)

func buildCodexPanel(fsys fs.FS, css []string) (string, error) {
	tmpl, styles, script, err := panelAssets(fsys, "panel/desktop-panel.html", css, "panel/desktop-panel-codex-entry.mjs")
	if err != nil {
		return "", err
	}
	const app = `<script type="module"><!--app--></script>`
	head, tail, open := strings.Cut(tmpl, "<body>")
	body, end, closeBody := strings.Cut(tail, "</body>")
	layout, suffix, marker := strings.Cut(body, app)
	if !open || !closeBody || !marker || strings.TrimSpace(suffix) != "" ||
		!strings.Contains(head, "<style><!--styles--></style>") ||
		strings.TrimSpace(end) != "</html>" || len(panelBoundaries.FindAllStringIndex(tmpl, 7)) != 6 ||
		forbiddenLayout.MatchString(layout) || strings.TrimSpace(layout) == "" {
		return "", fmt.Errorf("desktop-panel.html: invalid layout, body or inline module boundary")
	}
	return codexDocument("app", map[string]string{"body_html": layout, "css": styles, "script": script}), nil
}
