package app

import (
	"context"
	"net/http"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/devnodes"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/localcommands"
	"github.com/jackgan90/Asterhand/internal/platform/privatedirs"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
	"github.com/jackgan90/Asterhand/internal/quickinput"
)

func (a *App) validatePickedScript(path string) (string, error) {
	roots := privatedirs.SelectionRoots(a.Config.Home, devnodes.ProtectedRoots()...)
	path = winfs.ExpandShortPath(filepath.Clean(winfs.StripExtendedPrefix(path)))
	if privatedirs.Overlaps(path, roots) {
		return "", i18n.Err("err.management.protected")
	}
	real, err := winfs.ResolveExistingPath(path)
	if err != nil {
		return "", i18n.Wrap("err.management.selection", nil, err)
	}
	if privatedirs.Overlaps(real, roots) {
		return "", i18n.Err("err.management.protected")
	}
	return localcommands.ScriptPath(real)
}

func (a *App) browseCommandScript(w http.ResponseWriter, r *http.Request) {
	var input struct{}
	if err := readCommand(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	lifetime, stopping := a.shutdown.LifetimeContext()
	if stopping || !a.picker.TryAcquire() {
		a.fail(w, r, http.StatusConflict, i18n.Err("err.app.picker_busy"))
		return
	}
	defer a.picker.Release()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if lifetime != nil {
		stop := context.AfterFunc(lifetime, cancel)
		defer stop()
	}
	choose := a.picker.Picker()
	if choose == nil {
		choose = quickinput.PickLocalCommandScript
	}
	path, err := choose(ctx)
	if err == nil && path != "" {
		path, err = a.validatePickedScript(path)
	}
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	send(w, http.StatusOK, map[string]any{"path": path, "cancelled": path == ""})
}
