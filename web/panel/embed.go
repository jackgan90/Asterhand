// Package panel bundles the external MCP panel without embedding management pages.
package panel

import (
	"embed"
	"io/fs"
	"path"
	"strings"

	"github.com/jackgan90/Asterhand/web/sharedassets"
	"github.com/jackgan90/Asterhand/web/sharedweb"
)

//go:embed desktop-panel.html desktop-panel.css desktop-panel*.mjs
var files embed.FS

// Mount only the three asset directories, matching the layout below web_dir.
type panelTree struct{}

func (panelTree) Open(name string) (fs.File, error) {
	dir, child, _ := strings.Cut(name, "/")
	switch dir {
	case "panel":
		return files.Open(child)
	case "sharedweb":
		return sharedweb.FS.Open(child)
	case "sharedassets":
		return sharedassets.FS.Open(child)
	default:
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
}

// Keep the original flat bundle IDs while resolving the real ESM paths. Fast
// uses os.Root to keep all three directories inside the selected worktree.
func panelDependency(name, target string) (string, bool) {
	dir := path.Dir(name)
	file, local := strings.CutPrefix(target, "./")
	if !local {
		parent, child, ok := strings.Cut(target, "/")
		if !ok || parent != ".." || dir == "." {
			return "", false
		}
		dir, file, ok = strings.Cut(child, "/")
		if !ok || (dir != "sharedweb" && dir != "sharedassets") {
			return "", false
		}
	}
	if !fs.ValidPath(file) || strings.ContainsAny(file, "\\:#?%") || !strings.HasSuffix(file, ".mjs") {
		return "", false
	}
	return path.Join(dir, file), true
}
