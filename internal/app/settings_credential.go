package app

import (
	"context"
	"net/http"
	"strings"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
)

func (a *App) settingsCredential(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var input credentialInput
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	result, status, err := a.saveCredential(r.Context(), a.requestLocale(r), input)
	if err != nil {
		a.fail(w, r, status, err)
		return
	}
	send(w, status, result)
}

type credentialInput struct {
	Key      string  `json:"key"`
	Delete   bool    `json:"delete"`
	Expected *string `json:"expected_credential_revision,omitempty"`
}

// Protected by settingsMu. The token is independent of key material and
// deliberately expires when a node restarts.
func (a *App) credentialRevisionLocked() string {
	if a.credentialRevision == "" {
		a.credentialRevision = model.ID()
	}
	return a.credentialRevision
}

func (a *App) setCredentialLocked(ref, key string) error {
	if err := a.Config.SetCredential(ref, key); err != nil {
		return i18n.Err("err.app.credential_save_failed")
	}
	a.credentialRevision = model.ID()
	return nil
}

func (a *App) saveCredential(ctx context.Context, locale string, input credentialInput) (any, int, error) {
	key := ""
	if !input.Delete {
		key = strings.TrimSpace(input.Key)
		if key == "" {
			return nil, http.StatusBadRequest, i18n.Err("err.app.credential_empty")
		}
	}
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	if input.Expected != nil && *input.Expected != a.credentialRevisionLocked() {
		return nil, http.StatusConflict, conversation.FailKey("revision_conflict", "err.app.credential_conflict")
	}
	c := a.Config.Get()
	release, guardErr := a.settingsAdmissionLocked(ctx, c, c, true)
	if guardErr != nil {
		return nil, http.StatusConflict, guardErr
	}
	defer release()
	if err := a.setCredentialLocked(c.LLM.CredentialRef, key); err != nil {
		return nil, http.StatusInternalServerError, err
	}
	updated, err := a.Config.Update(func(latest config.Config) (config.Config, error) {
		latest.InvalidateModelDiagnostic()
		return latest, nil
	})
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	a.probes.Reset(string(updated.DiagnosticStatus()))
	a.requestPeerSync()
	a.notifyRefresh("settings")
	_, keyErr := a.Config.Key()
	return map[string]any{
		"has_key":             keyErr == nil,
		"credential_revision": a.credentialRevisionLocked(),
		"revision":            nodeSettingsRevision(updated),
		"ready":               updated.ModelVerified,
		"capabilities":        executor.ConfiguredCapabilities(a.Config, updated).Localize(locale),
	}, http.StatusOK, nil
}
