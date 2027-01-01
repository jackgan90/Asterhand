// Package managementhost runs the isolated desktop management process.
// No network endpoint or browser session is exposed to its page.
package managementhost

import (
	"path"
	"strings"

	"github.com/jackgan90/Asterhand/internal/webviewhost"
	"github.com/jackgan90/Asterhand/web"
)

const (
	Origin  = "https://management.asterhand.invalid"
	PageURL = Origin + "/management.html"
	policy  = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'none'; frame-src 'none'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'none'"
)

// The browser's index, login flow and HTTP client must not become accessible
// simply because they live in the same embedded filesystem.
var resources = map[string]bool{
	"capture-settings.mjs":                      true,
	"command-selection.mjs":                     true,
	"confirm-dialog.css":                        true,
	"credential-settings.mjs":                   true,
	"desktop-autostart.mjs":                     true,
	"desktop-settings.mjs":                      true,
	"desktop-shortcut.mjs":                      true,
	"desktop-toggle.mjs":                        true,
	"dialogs.css":                               true,
	"graph-canvas.mjs":                          true,
	"graph-editor.css":                          true,
	"graph-editor.mjs":                          true,
	"graph-history.mjs":                         true,
	"graph-inspector.mjs":                       true,
	"graph-menu.mjs":                            true,
	"graph-model.mjs":                           true,
	"harnesses-settings.mjs":                    true,
	"hotkey-recorder.mjs":                       true,
	"icons/chevron.svg":                         true,
	"local-commands-data.mjs":                   true,
	"local-commands-list.mjs":                   true,
	"local-commands.css":                        true,
	"local-commands.mjs":                        true,
	"management-commands.css":                   true,
	"management-commands.mjs":                   true,
	"management-entry.mjs":                      true,
	"management-nodes.css":                      true,
	"management-nodes.mjs":                      true,
	"management-settings.css":                   true,
	"management-settings.mjs":                   true,
	"management-workers.css":                    true,
	"management-workers.mjs":                    true,
	"management.css":                            true,
	"management.html":                           true,
	"node-controller.mjs":                       true,
	"node-group.mjs":                            true,
	"node-network.css":                          true,
	"node-settings.mjs":                         true,
	"platform/admin-transport.mjs":              true,
	"platform/clipboard.mjs":                    true,
	"platform/confirm-dialog.mjs":               true,
	"platform/desktop-bridge.mjs":               true,
	"platform/view-client.mjs":                  true,
	"responsive.css":                            true,
	"roles-actions.mjs":                         true,
	"roles-form-state.mjs":                      true,
	"roles-settings.mjs":                        true,
	"roles-view.mjs":                            true,
	"roles.css":                                 true,
	"settings-async.mjs":                        true,
	"settings-feedback.mjs":                     true,
	"settings.css":                              true,
	"sharedassets/command-run.mjs":              true,
	"sharedassets/crypto-fallback.mjs":          true,
	"sharedassets/desktop-chrome.css":           true,
	"sharedassets/i18n-runtime.mjs":             true,
	"sharedassets/list-reconciler.mjs":          true,
	"sharedassets/live-editors.mjs":             true,
	"sharedassets/markdown-markup.mjs":          true,
	"sharedassets/markdown-render.mjs":          true,
	"sharedassets/markdown-table.mjs":           true,
	"sharedassets/markdown.css":                 true,
	"sharedassets/tokens.css":                   true,
	"sharedassets/worker-interaction-model.mjs": true,
	"sharedweb/i18n-catalog.mjs":                true,
	"sharedweb/i18n.mjs":                        true,
	"sharedweb/ui.mjs":                          true,
	"sharedweb/workers-action-log.mjs":          true,
	"sharedweb/workers-context.mjs":             true,
	"sharedweb/workers-markdown.mjs":            true,
	"sharedweb/workers-text-page.mjs":           true,
	"sharedweb/workers-timeline-format.mjs":     true,
	"shell/application.mjs":                     true,
	"shell/close-guard.mjs":                     true,
	"shell/layout.mjs":                          true,
	"shell/router.mjs":                          true,
	"shell/titlebar.mjs":                        true,
	"shell/view-lifecycle.mjs":                  true,
	"shell/workbench.mjs":                       true,
	"style.css":                                 true,
	"tool-settings.mjs":                         true,
	"web-search-settings.mjs":                   true,
	"workers-interactions.mjs":                  true,
	"workers-list.mjs":                          true,
	"workers-panel.mjs":                         true,
	"workers-selection.mjs":                     true,
	"workers-summary.mjs":                       true,
	"workers-timeline.mjs":                      true,
	"workers-turn-detail.mjs":                   true,
	"workers-turn-logs.mjs":                     true,
	"workers-turn-view.mjs":                     true,
	"workers.css":                               true,
}

type resourceServer struct{}

func (resourceServer) PageURL(*webviewhost.Surface) string { return PageURL }
func (resourceServer) ContentSecurityPolicy() string       { return policy }

func (resourceServer) ServeResource(_ *webviewhost.Surface, method, uri string) ([]byte, string, int) {
	name, local := strings.CutPrefix(uri, Origin+"/")
	if method == "GET" && local && resources[name] {
		if data, err := web.Files.ReadFile(name); err == nil && len(data) > 0 {
			mime := map[string]string{".html": "text/html", ".css": "text/css", ".mjs": "application/javascript", ".svg": "image/svg+xml"}[path.Ext(name)]
			return data, mime + "; charset=utf-8", 200
		}
	}
	return []byte("{}"), "application/json", 403
}
