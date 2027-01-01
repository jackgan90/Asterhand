package app

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/llm"
	"github.com/jackgan90/Asterhand/internal/network"
)

// Keep the request anonymous so JSON type errors retain their original field paths.
type nodeSettingsInput = struct {
	Operation          string         `json:"operation_id,omitempty"`
	Revision           string         `json:"expected_revision,omitempty"`
	Name               string         `json:"name"`
	NameEdited         *bool          `json:"name_edited,omitempty"`
	Endpoint           string         `json:"endpoint"`
	PeerListen         *string        `json:"peer_listen"`
	Model              string         `json:"model"` // Legacy clients.
	LLM                *llm.Selection `json:"llm"`
	AgentRuntime       string         `json:"agent_runtime"`
	Key                string         `json:"key"`
	DeleteKey          bool           `json:"delete_key"`
	CredentialRevision *string        `json:"expected_credential_revision,omitempty"`
}

func applySettingsNames(before, c config.Config, name string, nameEdited *bool) config.Config {
	if before.NameDefault && ((nameEdited != nil && !*nameEdited) || (nameEdited == nil && name == before.Name)) {
		c.Name = before.Name
		c.NameDefault = true
	} else {
		c.Name = name
		c.NameDefault = false
	}
	return c
}

func (a *App) prepareNodeSettings(c config.Config, input nodeSettingsInput) (config.Config, error) {
	before := c
	if input.PeerListen != nil && strings.TrimSpace(*input.PeerListen) != before.PeerListen || input.Endpoint != "" && input.Endpoint != before.Endpoint {
		return config.Config{}, i18n.Err("err.peer.invalid_node_identity")
	}
	if input.PeerListen != nil {
		c.PeerListen = strings.TrimSpace(*input.PeerListen)
		if err := network.ValidateOptionalListener(c.PeerListen); err != nil {
			return config.Config{}, err
		}
	}
	if input.LLM != nil {
		c.LLM = *input.LLM
	} else if input.Model != "" {
		c.LLM.Model = input.Model
	}
	if input.AgentRuntime != "" {
		c.AgentRuntime = input.AgentRuntime
	}
	if err := executor.ValidateSelection(c); err != nil {
		return config.Config{}, err
	}
	if input.Endpoint != "" {
		u, parseErr := url.Parse(input.Endpoint)
		if parseErr != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
			return config.Config{}, i18n.Err("err.app.endpoint_format")
		}
	}
	c = applySettingsNames(before, c, input.Name, input.NameEdited)
	c.Endpoint = before.Endpoint
	c.Configured = true
	return c, nil
}

func (a *App) settingsSnapshot() map[string]any {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	c := a.Config.Get()
	_, err := a.Config.Key()
	c.WebSearch = config.WebSearchPolicy{}
	c.LocalTools.WebSearch = config.WebSearchPolicy{}
	return map[string]any{
		"home": a.Config.Home, "config": c, "revision": nodeSettingsRevision(c), "has_key": err == nil,
		"credential_revision": a.credentialRevisionLocked(),
		"providers":           llm.Available(), "runtimes": executor.Available(),
	}
}

func (a *App) settings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		send(w, http.StatusOK, a.settingsSnapshot())
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	c := a.Config.Get()
	before := c
	var input nodeSettingsInput
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, http.StatusBadRequest, err)
		return
	}
	identity, finish, beginErr := a.beginHumanSettings(input.Operation, input)
	if beginErr != nil {
		a.fail(w, r, http.StatusConflict, beginErr)
		return
	}
	var rejected error
	defer func() { finish(rejected) }()
	reject := func(status int, err error) { rejected = err; a.fail(w, r, status, err) }
	if err := validateNodeName(input.Name); err != nil {
		reject(http.StatusBadRequest, err)
		return
	}
	if input.Revision != "" && input.Revision != nodeSettingsRevision(c) {
		reject(http.StatusConflict, automation.Fail("conflict", "Node settings changed; retain the current form and reload its baseline"))
		return
	}
	c, err := a.prepareNodeSettings(c, input)
	if err != nil {
		reject(http.StatusBadRequest, err)
		return
	}
	release, guardErr := a.settingsAdmissionLocked(r.Context(), before, c, input.Key != "" || input.DeleteKey)
	if guardErr != nil {
		reject(http.StatusConflict, guardErr)
		return
	}
	defer release()
	if input.Key != "" || input.DeleteKey {
		if input.CredentialRevision != nil && *input.CredentialRevision != a.credentialRevisionLocked() {
			reject(http.StatusConflict, i18n.Err("err.app.credential_conflict"))
			return
		}
		if input.DeleteKey {
			input.Key = ""
		}
		if err = a.setCredentialLocked(c.LLM.CredentialRef, input.Key); err != nil {
			a.fail(w, r, http.StatusInternalServerError, err)
			return
		}
	}
	diagnosticChanged := input.Key != "" || input.DeleteKey || executor.ExecutionIdentity(before) != executor.ExecutionIdentity(c)
	c, _, err = a.commitNodeConfigPatch(nodeConfigPatch{
		Name:              c.Name,
		NameDefault:       c.NameDefault,
		LLM:               c.LLM,
		AgentRuntime:      c.AgentRuntime,
		Configured:        c.Configured,
		DiagnosticChanged: diagnosticChanged,
		Identity:          identity,
	})
	if err != nil {
		a.fail(w, r, http.StatusInternalServerError, err)
		return
	}
	if before.LLM.CredentialRef != c.LLM.CredentialRef {
		a.credentialRevision = ""
	}
	a.notifyNodeSettings(before.LLM, c.LLM)
	send(w, http.StatusOK, map[string]any{"saved": true, "revision": nodeSettingsRevision(a.Config.Get()), "ready": c.ModelVerified, "capabilities": executor.ConfiguredCapabilities(a.Config, c).Localize(a.requestLocale(r)), "restart_required": a.peerListenRestartRequired(c.PeerListen)})
}

func (a *App) probe(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		send(w, http.StatusOK, a.probeSnapshot(a.requestLocale(r)))
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := a.startProbe(nil, nil); err != nil {
		status := http.StatusConflict
		if a.Stopping() {
			status = http.StatusServiceUnavailable
		}
		a.fail(w, r, status, err)
		return
	}
	send(w, http.StatusAccepted, map[string]string{"state": "running"})
}
