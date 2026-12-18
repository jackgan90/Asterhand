package app

import (
	"net/http"
	"strings"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/i18n"
)

func (a *App) settingsCredential(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var input struct {
		Key    string `json:"key"`
		Delete bool   `json:"delete"`
	}
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	key := ""
	if !input.Delete {
		key = strings.TrimSpace(input.Key)
		if key == "" {
			a.fail(w, r, http.StatusBadRequest, i18n.Err("err.app.credential_empty"))
			return
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.Config.Get()
	release, guardErr := a.settingsAdmissionLocked(r.Context(), c, c, true)
	if guardErr != nil {
		a.fail(w, r, http.StatusConflict, guardErr)
		return
	}
	defer release()
	if err := a.Config.SetCredential(c.LLM.CredentialRef, key); err != nil {
		a.fail(w, r, http.StatusInternalServerError, i18n.Err("err.app.credential_save_failed"))
		return
	}
	updated, err := a.Config.Update(func(latest config.Config) (config.Config, error) {
		latest.InvalidateModelDiagnostic()
		return latest, nil
	})
	if err != nil {
		a.fail(w, r, http.StatusInternalServerError, err)
		return
	}
	a.probeStatus, a.probeError, a.probeErrorKey, a.probeErrorArgs = string(updated.DiagnosticStatus()), "", "", nil
	a.requestPeerSync()
	a.notifyRefresh()
	_, keyErr := a.Config.Key()
	send(w, http.StatusOK, map[string]any{
		"has_key":      keyErr == nil,
		"revision":     nodeSettingsRevision(updated),
		"ready":        updated.ModelVerified,
		"capabilities": executor.ConfiguredCapabilities(a.Config, updated).Localize(a.requestLocale(r)),
	})
}
