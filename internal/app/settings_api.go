package app

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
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
	Operation    string         `json:"operation_id,omitempty"`
	Revision     string         `json:"expected_revision,omitempty"`
	Name         string         `json:"name"`
	NameEdited   *bool          `json:"name_edited,omitempty"`
	Endpoint     string         `json:"endpoint"`
	PeerListen   *string        `json:"peer_listen"`
	Model        string         `json:"model"` // Legacy clients.
	LLM          *llm.Selection `json:"llm"`
	AgentRuntime string         `json:"agent_runtime"`
	Root         string         `json:"root"`
	Key          string         `json:"key"`
	DeleteKey    bool           `json:"delete_key"`
}

func applySettingsNames(before, c config.Config, name string, nameEdited *bool, root string) config.Config {
	if before.NameDefault && ((nameEdited != nil && !*nameEdited) || (nameEdited == nil && name == before.Name)) {
		c.Name = before.Name
		c.NameDefault = true
	} else {
		c.Name = name
		c.NameDefault = false
	}
	c.Projects = nil
	if root != "" {
		proj := config.DefaultWorkspaceProject(root)
		for _, prev := range before.Projects {
			if prev.ID == "workspace" {
				proj.Name = prev.Name
				proj.NameCustom = prev.NameCustom
				break
			}
		}
		c.Projects = []config.Project{proj}
	}
	return c
}

func (a *App) prepareNodeSettings(c config.Config, input nodeSettingsInput) (config.Config, string, error) {
	before := c
	if input.PeerListen != nil {
		c.PeerListen = strings.TrimSpace(*input.PeerListen)
		if err := network.ValidateOptionalListener(c.PeerListen); err != nil {
			return config.Config{}, "", err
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
		return config.Config{}, "", err
	}
	if input.Root != "" && !filepath.IsAbs(input.Root) {
		return config.Config{}, "", i18n.Err("err.app.root_must_be_abs")
	}
	root := ""
	var err error
	if input.Root != "" {
		root, err = filepath.Abs(input.Root)
		if err == nil {
			err = executor.ValidateWorkspace(c, a.Config.Home, root)
		}
		if err != nil {
			return config.Config{}, "", err
		}
	}
	if input.Endpoint != "" {
		u, parseErr := url.Parse(input.Endpoint)
		if parseErr != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
			return config.Config{}, "", i18n.Err("err.app.endpoint_format")
		}
	}
	c = applySettingsNames(before, c, input.Name, input.NameEdited, root)
	c.Endpoint = input.Endpoint
	c.Configured = true
	return c, root, nil
}

func (a *App) settings(w http.ResponseWriter, r *http.Request) {
	c := a.Config.Get()
	if r.Method == "GET" {
		_, err := a.Config.Key()
		c.LocalTools.WebSearch = config.WebSearchPolicy{}
		send(w, 200, map[string]any{"config": c, "revision": nodeSettingsRevision(c), "has_key": err == nil, "home": a.Config.Home, "providers": llm.Available(), "runtimes": executor.Available()})
		return
	}
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	c = a.Config.Get()
	before := c
	var input nodeSettingsInput
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, 400, err)
		return
	}
	identity, finish, beginErr := a.beginHumanSettings(input.Operation, input)
	if beginErr != nil {
		a.fail(w, r, 409, beginErr)
		return
	}
	var rejected error
	defer func() { finish(rejected) }()
	reject := func(status int, err error) { rejected = err; a.fail(w, r, status, err) }
	if err := validateNodeName(input.Name); err != nil {
		reject(400, err)
		return
	}
	if input.Revision != "" && input.Revision != nodeSettingsRevision(c) {
		reject(409, automation.Fail("conflict", "Node settings changed; retain the current form and reload its baseline"))
		return
	}
	c, root, err := a.prepareNodeSettings(c, input)
	if err != nil {
		reject(400, err)
		return
	}
	release, guardErr := a.settingsAdmissionLocked(before, c, input.Key != "" || input.DeleteKey)
	if guardErr != nil {
		reject(409, guardErr)
		return
	}
	defer release()
	if root != "" {
		if err = os.MkdirAll(root, 0700); err != nil {
			reject(400, err)
			return
		}
	}
	if input.Key != "" || input.DeleteKey {
		if input.DeleteKey {
			input.Key = ""
		}
		if err = a.Config.SetCredential(c.LLM.CredentialRef, input.Key); err != nil {
			a.fail(w, r, 500, i18n.Err("err.app.credential_save_failed"))
			return
		}
	}
	workspaceChanged := len(before.Projects) != len(c.Projects) || len(before.Projects) == 1 && (before.Projects[0].ID != "workspace" || before.Projects[0].Root != root)
	diagnosticChanged := input.Key != "" || input.DeleteKey || workspaceChanged || executor.ExecutionIdentity(before) != executor.ExecutionIdentity(c)
	if diagnosticChanged {
		c.InvalidateModelDiagnostic()
	}
	applySettings := func(latest config.Config) (config.Config, error) {
		next := c
		next.LocalTools = latest.LocalTools
		return next, nil
	}
	if identity != nil {
		c, err = a.Config.UpdateOperation(*identity, applySettings)
	} else {
		c, err = a.Config.Update(applySettings)
	}
	if err != nil {
		a.fail(w, r, 500, err)
		return
	}
	if diagnosticChanged {
		a.probeStatus, a.probeError, a.probeErrorKey, a.probeErrorArgs = string(c.DiagnosticStatus()), "", "", nil
	}
	a.requestPeerSync()
	send(w, 200, map[string]any{"saved": true, "revision": nodeSettingsRevision(a.Config.Get()), "ready": c.ModelVerified, "capabilities": executor.ConfiguredCapabilities(a.Config, c).Localize(a.requestLocale(r)), "restart_required": a.peerListenRestartRequired(c.PeerListen)})
}

func (a *App) probe(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		send(w, 200, a.probeSnapshot(a.requestLocale(r)))
		return
	}
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	if err := a.startProbe(nil, nil); err != nil {
		status := 409
		if a.Stopping() {
			status = 503
		}
		a.fail(w, r, status, err)
		return
	}
	send(w, 202, map[string]string{"state": "running"})
}
