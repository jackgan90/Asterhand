// Package web serves the browser and desktop management pages.
package web

import (
	"embed"
	"io/fs"
	"strings"

	"github.com/jackgan90/Asterhand/web/sharedassets"
	"github.com/jackgan90/Asterhand/web/sharedweb"
)

//go:embed index.html app.js style.css locale-controller.mjs desktop-settings.mjs desktop-shortcut.mjs api-client.mjs app-lifecycle.mjs browser-actions.mjs node-controller.mjs node-settings.mjs local-commands.mjs graph-model.mjs graph-editor.mjs graph-history.mjs graph-canvas.mjs graph-inspector.mjs graph-menu.mjs graph-editor.css
//go:embed desktop-autostart.mjs hotkey-recorder.mjs capture-settings.mjs
//go:embed command-selection.mjs
//go:embed tool-settings.mjs web-search-settings.mjs
//go:embed roles-settings.mjs roles-form-state.mjs roles-view.mjs roles-actions.mjs roles.css
//go:embed harnesses-settings.mjs
//go:embed dialogs.css settings.css local-commands.css responsive.css
//go:embed workers-panel.mjs
//go:embed workers-selection.mjs
//go:embed workers-timeline.mjs workers-summary.mjs
//go:embed workers-turn-detail.mjs workers-turn-logs.mjs workers-turn-view.mjs
//go:embed workers-interactions.mjs
//go:embed workers.css
//go:embed credential-settings.mjs
//go:embed node-group.mjs node-network.css
//go:embed settings-feedback.mjs settings-async.mjs
//go:embed icons/chevron.svg
//go:embed desktop-toggle.mjs
//go:embed local-commands-data.mjs local-commands-list.mjs workers-list.mjs
//go:embed management.html management.css management-entry.mjs confirm-dialog.css
//go:embed management-nodes.mjs management-nodes.css management-commands.mjs management-commands.css
//go:embed management-workers.mjs management-workers.css management-settings.mjs management-settings.css
//go:embed platform/*.mjs shell/*.mjs
var pages embed.FS

// Files exposes the same paths used by native ES modules in the worktree.
var Files site

type site struct{}

func source(name string) (embed.FS, string) {
	dir, child, _ := strings.Cut(name, "/")
	switch dir {
	case "sharedassets":
		return sharedassets.FS, child
	case "sharedweb":
		return sharedweb.FS, child
	default:
		return pages, name
	}
}

func (site) Open(name string) (fs.File, error) {
	files, file := source(name)
	return files.Open(file)
}

func (site) ReadFile(name string) ([]byte, error) {
	files, file := source(name)
	return files.ReadFile(file)
}
