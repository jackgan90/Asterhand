package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

// Permission changes remain on the authenticated human settings surface. The
// public CLI/MCP registry exposes status and ordinary business operations only.
func (a *App) workspacePolicyAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		files, err := a.Chat.Workspace()
		if err != nil {
			a.fail(w, r, http.StatusBadRequest, err)
			return
		}
		send(w, http.StatusOK, files.Status())
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var input humanRoleWorkspacePermissionInput
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	state, status, err := a.setWorkspacePermission(r.Context(), input)
	if err != nil {
		status, payload := publicFailure(errorPayload(a.requestLocale(r), err), status, err)
		send(w, status, payload)
		return
	}
	send(w, status, state)
}

func publicFailure(payload map[string]any, status int, err error) (int, map[string]any) {
	code := conversation.PublicError(err).Code
	var files *workspace.Error
	if errors.As(err, &files) {
		code = files.Code
	}
	switch code {
	case "revision_conflict", "conflict", "busy":
		status = http.StatusConflict
	}
	payload["code"] = code
	return status, payload
}

func (a *App) setWorkspacePermission(ctx context.Context, input humanRoleWorkspacePermissionInput) (any, int, error) {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	if input.Enabled == nil && (input.ExecutionMode != "" || input.RemoveRuleID != "") {
		state, err := a.Chat.SetWorkspaceTrustPolicy(ctx, input.ExecutionMode, input.RemoveRuleID)
		if err != nil {
			return nil, http.StatusBadRequest, err
		}
		a.notifyRefresh("settings", "roles")
		return state, http.StatusOK, nil
	}
	enabled := false
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	state, err := a.Chat.SetWorkspacePolicy(ctx, enabled, input.Revision)
	if err != nil {
		return nil, http.StatusConflict, err
	}
	a.notifyRefresh("settings", "roles")
	return state, http.StatusOK, nil
}

type webSearchSettingsInput struct {
	ExpectedRevision string  `json:"expected_revision"`
	Provider         *string `json:"provider"`
	BaseURL          *string `json:"base_url"`
	APIKey           *string `json:"api_key"`
	ClearAPIKey      bool    `json:"clear_api_key"`
}

func (a *App) workspaceWebSearchAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		policy := a.Config.Get().EffectiveWebSearch()
		send(w, http.StatusOK, workspace.WebSearchConfig(policy).Status())
	case http.MethodPost:
		var input webSearchSettingsInput
		if err := read(w, r, &input); err != nil {
			a.fail(w, r, http.StatusBadRequest, conversation.Fail("invalid_request", "err.web_search.invalid_settings"))
			return
		}
		state, err := a.updateWebSearch(r.Context(), input)
		if err != nil {
			status, payload := publicFailure(errorPayload(a.requestLocale(r), err), http.StatusBadRequest, err)
			send(w, status, payload)
			return
		}
		send(w, http.StatusOK, state)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (a *App) updateWebSearch(ctx context.Context, input webSearchSettingsInput) (workspace.WebSearchStatus, error) {
	a.webSearchMu.Lock()
	defer a.webSearchMu.Unlock()

	current := a.Config.Get().EffectiveWebSearch()
	conflict := conversation.Fail("revision_conflict", "err.web_search.conflict")
	invalid := conversation.Fail("invalid_request", "err.web_search.invalid_settings")
	saveErr := conversation.Fail("io_error", "err.web_search.save_failed")
	if current.Revision != input.ExpectedRevision {
		return workspace.WebSearchStatus{}, conflict
	}
	provider := current.Provider
	if input.Provider != nil {
		provider = *input.Provider
	}
	if !config.ValidWebSearchProvider(provider) || (input.BaseURL != nil && provider != "searxng") ||
		((input.APIKey != nil || input.ClearAPIKey) && !config.WebSearchNeedsKey(provider)) ||
		(input.APIKey != nil && input.ClearAPIKey) {
		return workspace.WebSearchStatus{}, invalid
	}
	baseURL := current.BaseURL
	if input.BaseURL != nil {
		baseURL = strings.TrimSpace(*input.BaseURL)
		if err := workspace.ValidateWebSearchBaseURL(ctx, baseURL); err != nil {
			return workspace.WebSearchStatus{}, conversation.Fail("invalid_request", "err.web_search.invalid_endpoint")
		}
	}
	key := ""
	if input.APIKey != nil {
		key = strings.TrimSpace(*input.APIKey)
		if key == "" || len(key) > 4096 || strings.ContainsFunc(key, unicode.IsControl) {
			return workspace.WebSearchStatus{}, invalid
		}
	}
	oldRef, newRef := current.CredentialRefs[provider], ""
	if key != "" {
		newRef = "web_search_" + provider + "_" + strings.ToLower(model.ID()[:16])
		if err := a.Config.SetCredential(newRef, key); err != nil {
			return workspace.WebSearchStatus{}, saveErr
		}
	}
	saved, err := a.Config.UpdateWebSearch(func(latest config.WebSearchPolicy) (config.WebSearchPolicy, error) {
		if latest.Revision != current.Revision {
			return config.WebSearchPolicy{}, conflict
		}
		latest.Provider, latest.BaseURL = provider, baseURL
		if newRef != "" {
			if latest.CredentialRefs == nil {
				latest.CredentialRefs = make(map[string]string)
			}
			latest.CredentialRefs[provider] = newRef
		} else if input.ClearAPIKey {
			delete(latest.CredentialRefs, provider)
		}
		return latest, nil
	})
	if err != nil {
		if newRef != "" {
			_ = a.Config.SetCredential(newRef, "")
		}
		if err == conflict {
			return workspace.WebSearchStatus{}, err
		}
		return workspace.WebSearchStatus{}, saveErr
	}
	reclaim := oldRef != "" && (newRef != "" || input.ClearAPIKey)
	a.Chat.ApplyWorkspaceWebSearch(saved, reclaim)
	if reclaim {
		_ = a.Config.SetCredential(oldRef, "")
	}
	a.notifyRefresh("settings")
	return workspace.WebSearchConfig(saved).Status(), nil
}
