package inputassets

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/jackgan90/Asterhand/internal/quickinput/assets"
	"github.com/jackgan90/Asterhand/web/sharedassets"
)

const SurfaceOrigin = "https://quick-input.asterhand.invalid"
const SurfaceURL = SurfaceOrigin + "/quick-input/index.html"
const InputCSP = "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' blob:; connect-src 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'"

var inputResourceTypes = resourceTypes()

func resourceTypes() map[string]string {
	allowed := map[string]string{
		"index.html":         "text/html; charset=utf-8",
		"command-log.html":   "text/html; charset=utf-8",
		"notification.html":  "text/html; charset=utf-8",
		"worker-action.html": "text/html; charset=utf-8",
	}
	for _, name := range []string{"input.css", "chat.css", "commands.css", "command-log.css", "notification.css", "worker-action.css"} {
		allowed[name] = "text/css; charset=utf-8"
	}
	// Monochrome CSS mask icons; the page colors them with the theme.
	for _, name := range []string{"check", "cross", "alert", "logs", "stop", "gear", "more", "down"} {
		allowed["icons/"+name+".svg"] = "image/svg+xml"
	}
	for _, name := range []string{
		"input.js", "window-layout.mjs", "i18n.mjs", "i18n-catalog.mjs", "input-model.mjs", "composer-layout.mjs",
		"webview2-bridge.mjs", "chat-client.mjs", "chat-capture.mjs", "chat-capture-picker.mjs", "chat-images.mjs",
		"chat-files.mjs", "image-viewer.mjs", "chat-model.mjs", "chat-renderer.mjs", "chat-history-view.mjs",
		"chat-history-list.mjs", "chat-title-refresh.mjs", "chat-state.mjs", "chat-ui.mjs", "chat-viewport.mjs", "chat-reconcile.mjs",
		"chat-submission.mjs", "chat-activities.mjs", "chat-tool-group.mjs", "chat-approval.mjs", "live-input.mjs",
		"chat-outbox.mjs", "chat-status.mjs", "chat-queue.mjs", "chat-connection.mjs", "notification.mjs",
		"worker-action.mjs", "chat-results.mjs", "chat-attention.mjs", "chat-participants.mjs", "chat-role-sync.mjs",
		"chat-drafts.mjs", "chat-navigation.mjs", "chat-unread.mjs", "chat-history-cache.mjs", "chat-markup.mjs",
		"chat-math.mjs", "chat-table.mjs", "command-client.mjs", "command-model.mjs", "command-results.mjs",
		"command-ui.mjs", "command-log.mjs", "command-run.mjs", "log-model.mjs", "legacy-log-decoder.mjs",
		"legacy-log-tables.mjs", "log-graph.mjs", "log-node.mjs", "log-reader.mjs", "log-pane.mjs",
	} {
		allowed[name] = "application/javascript; charset=utf-8"
	}
	// The checked-in vendor manifest is the exact asset inventory, not a directory
	// prefix permission. LICENSE/metadata are shipped but not served to the page.
	data, _ := assets.FS.ReadFile("vendor/katex/manifest.json")
	var vendor struct {
		Files map[string]string `json:"files"`
	}
	if json.Unmarshal(data, &vendor) != nil {
		return allowed
	}
	for name := range vendor.Files {
		if path.Clean(name) != name || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "../") {
			continue
		}
		mime := map[string]string{
			".mjs":   "application/javascript; charset=utf-8",
			".css":   "text/css; charset=utf-8",
			".woff2": "font/woff2",
			".woff":  "font/woff",
			".ttf":   "font/ttf",
		}[path.Ext(name)]
		if mime != "" {
			allowed["vendor/katex/"+name] = mime
		}
	}
	return allowed
}

var sharedWebAssets = map[string]string{
	"command-run.mjs":              "application/javascript; charset=utf-8",
	"i18n-runtime.mjs":             "application/javascript; charset=utf-8",
	"crypto-fallback.mjs":          "application/javascript; charset=utf-8",
	"live-editors.mjs":             "application/javascript; charset=utf-8",
	"markdown-markup.mjs":          "application/javascript; charset=utf-8",
	"markdown-table.mjs":           "application/javascript; charset=utf-8",
	"markdown-render.mjs":          "application/javascript; charset=utf-8",
	"tokens.css":                   "text/css; charset=utf-8",
	"desktop-chrome.css":           "text/css; charset=utf-8",
	"markdown.css":                 "text/css; charset=utf-8",
	"worker-interaction-model.mjs": "application/javascript; charset=utf-8",
}

// InputResource serves embedded quick-input and shared web assets by exact-name
// allowlist lookup. Query strings, traversal, foreign origins, and non-GET
// requests are rejected with 403.
func InputResource(method, uri string) ([]byte, string, int) {
	const webPrefix = SurfaceOrigin + "/web/sharedassets/"
	if method == "GET" && strings.HasPrefix(uri, webPrefix) {
		file := strings.TrimPrefix(uri, webPrefix)
		if mime, ok := sharedWebAssets[file]; ok {
			if data, err := sharedassets.FS.ReadFile(file); err == nil {
				return data, mime, 200
			}
		}
	}
	const prefix = SurfaceOrigin + "/quick-input/"
	if method == "GET" && strings.HasPrefix(uri, prefix) {
		file := strings.TrimPrefix(uri, prefix)
		if mime, ok := inputResourceTypes[file]; ok {
			if data, err := assets.FS.ReadFile(file); err == nil {
				return data, mime, 200
			}
		}
	}
	return []byte("403"), "text/plain", 403
}
