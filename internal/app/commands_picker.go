package app

import (
	"context"
	"net/http"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/localcommands"
	"github.com/jackgan90/Asterhand/internal/quickinput"
)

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
		path, err = localcommands.ScriptPath(path)
	}
	if err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	send(w, http.StatusOK, map[string]any{"path": path, "cancelled": path == ""})
}
