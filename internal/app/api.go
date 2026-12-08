package app

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/llm"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/network"
)

func decode(b []byte, v any) error { return json.Unmarshal(b, v) }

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
func (a *App) info(projects []string) map[string]any {
	return a.infoFor(projects, projects != nil, i18n.Effective())
}
func (a *App) infoFor(projects []string, filterProjects bool, locale string) map[string]any {
	if !i18n.ValidLocale(locale) {
		locale = i18n.Effective()
	}
	c := a.Config.Get()
	visible := []config.Project{}
	for _, p := range c.Projects {
		if !filterProjects || contains(projects, p.ID) {
			visible = append(visible, p)
		}
	}
	warningKey := a.peerNetworkWarningKey(c.Endpoint, c.PeerListen)
	warning := ""
	if warningKey != "" {
		warning = i18n.T(locale, warningKey)
	}
	_, _, listenState, listenErr := a.peerListenSnapshot()
	out := map[string]any{
		"node_id":             c.NodeID,
		"name":                c.Name,
		"name_default":        c.NameDefault,
		"version":             config.Version,
		"ready":               c.ModelVerified,
		"capabilities":        executor.ConfiguredCapabilities(a.Config, c).Localize(locale),
		"projects":            visible,
		"endpoint":            c.Endpoint,
		"model":               c.LLM.Model,
		"agent_runtime":       c.AgentRuntime,
		"source_sha256":       config.SourceDigest,
		"bundle_identity":     executor.BundleIdentity(),
		"network_warning":     warning,
		"network_warning_key": warningKey,
		"restart_required":    a.peerListenRestartRequired(c.PeerListen),
		"peer_listen_state":   listenState,
	}
	if listenState == peerListenStateDegraded && listenErr != "" {
		out["peer_listen_error"] = listenErr
	}
	return out
}
func (a *App) api(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/local-commands") {
		a.commandsAPI(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/desktop/") {
		a.desktopAPI(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/harnesses/") {
		a.harnessesAPI(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/workers/") {
		a.workersAPI(w, r)
		return
	}
	reqLocale := a.requestLocale(r)
	switch r.URL.Path {
	case "/api/info":
		send(w, 200, a.infoFor(nil, false, reqLocale))
	case "/api/stop":
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		send(w, 202, map[string]bool{"stopping": true})
		time.AfterFunc(100*time.Millisecond, func() { a.RequestStop(true) })
	case "/api/network":
		_, port, _ := net.SplitHostPort(a.Config.Get().PeerListen)
		if port == "" {
			port = "17433"
		}
		send(w, 200, network.Inspect(r.Context(), port).Localize(reqLocale))
	case "/api/settings":
		a.settings(w, r)
	case "/api/settings/credential":
		a.settingsCredential(w, r)
	case "/api/workspace/web-search":
		a.workspaceWebSearchAPI(w, r)
	case "/api/workspace/permission":
		a.workspacePolicyAPI(w, r)
	case "/api/probe":
		a.probe(w, r)
	case "/api/peers":
		a.peersAPI(w, r)
	case "/api/invite":
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		if status, err := a.checkPeerListenerReady(); err != nil {
			a.fail(w, r, status, err)
			return
		}
		code, err := a.Peers.Invite()
		if err != nil {
			a.fail(w, r, 400, err)
			return
		}
		send(w, 200, map[string]string{"code": code})
	case "/api/pair":
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		if status, err := a.checkPeerListenerReady(); err != nil {
			a.fail(w, r, status, err)
			return
		}
		var input struct {
			Code string `json:"code"`
		}
		if err := read(w, r, &input); err != nil {
			a.fail(w, r, 400, err)
			return
		}
		p, err := a.Peers.Pair(r.Context(), input.Code)
		if err != nil {
			a.fail(w, r, 400, err)
			return
		}
		a.requestPeerSync()
		send(w, 200, map[string]string{"id": p.ID, "name": p.Name})
	case "/api/jobs":
		a.jobsAPI(w, r)
	case "/api/outbox":
		var out []model.Outbox
		if err := a.Store.List("outbox", &out); err != nil {
			a.fail(w, r, 500, err)
			return
		}
		for idx := range out {
			out[idx] = localizeOutbox(reqLocale, out[idx])
		}
		send(w, 200, out)
	case "/api/stream":
		a.stream(w, r)
	default:
		if strings.HasPrefix(r.URL.Path, "/api/jobs/") {
			a.jobAPI(w, r, "local", true)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/remote/") {
			a.remoteAPI(w, r)
			return
		}
		http.NotFound(w, r)
	}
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
	var input struct {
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
	if input.PeerListen != nil {
		c.PeerListen = strings.TrimSpace(*input.PeerListen)
		if err := network.ValidateOptionalListener(c.PeerListen); err != nil {
			reject(400, err)
			return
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
		reject(400, err)
		return
	}
	if input.Root != "" && !filepath.IsAbs(input.Root) {
		reject(400, i18n.Err("err.app.root_must_be_abs"))
		return
	}
	root := ""
	var err error
	if input.Root != "" {
		root, err = filepath.Abs(input.Root)
		if err == nil {
			err = executor.ValidateWorkspace(c, a.Config.Home, root)
		}
		if err != nil {
			reject(400, err)
			return
		}
	}
	if input.Endpoint != "" {
		u, parseErr := url.Parse(input.Endpoint)
		if parseErr != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
			reject(400, i18n.Err("err.app.endpoint_format"))
			return
		}
	}
	c = applySettingsNames(before, c, input.Name, input.NameEdited, root)
	c.Endpoint = input.Endpoint
	c.Configured = true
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
func localizePeerInfo(locale string, info map[string]any) map[string]any {
	if info == nil {
		return nil
	}
	out := maps.Clone(info)
	if warnKey, ok := out["network_warning_key"].(string); ok && warnKey != "" {
		fallback, _ := out["network_warning"].(string)
		out["network_warning"] = i18n.LocalizeMessage(locale, warnKey, nil, fallback)
	}
	if caps, ok := out["capabilities"].(map[string]any); ok {
		capsCopy := maps.Clone(caps)
		for _, field := range []string{"chat", "model_tasks"} {
			entry, ok := capsCopy[field].(map[string]any)
			if !ok {
				continue
			}
			entryCopy := maps.Clone(entry)
			if msgKey, ok := entryCopy["message_key"].(string); ok && msgKey != "" {
				var args map[string]string
				if rawArgs, ok := entryCopy["message_args"].(map[string]any); ok {
					args = make(map[string]string, len(rawArgs))
					for k, v := range rawArgs {
						if s, ok := v.(string); ok {
							args[k] = s
						}
					}
				}
				fallback, _ := entryCopy["detail"].(string)
				entryCopy["detail"] = i18n.LocalizeMessage(locale, msgKey, args, fallback)
			}
			capsCopy[field] = entryCopy
		}
		out["capabilities"] = capsCopy
	}
	return out
}
func (a *App) peersAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method == "DELETE" {
		var input struct {
			ID string `json:"id"`
		}
		if err := read(w, r, &input); err != nil {
			a.fail(w, r, 400, err)
			return
		}
		var p model.Peer
		if err := a.Store.Get("peer", input.ID, &p); err != nil {
			a.fail(w, r, 404, err)
			return
		}
		p.Revoked = true
		if err := a.Store.Put("peer", p.ID, p); err != nil {
			a.fail(w, r, 500, err)
			return
		}
		send(w, 200, map[string]bool{"revoked": true})
		return
	}
	if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	peers, err := a.Peers.List()
	if err != nil {
		a.fail(w, r, 500, err)
		return
	}
	reqLocale := a.requestLocale(r)
	result := make([]map[string]any, len(peers))
	var wg sync.WaitGroup
	for idx, p := range peers {
		idx, p := idx, p
		row := map[string]any{"id": p.ID, "name": p.Name, "endpoint": p.Endpoint, "revoked": p.Revoked, "online": false}
		result[idx] = row
		if p.Revoked {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			var cached struct {
				Info    map[string]any `json:"info"`
				Checked string         `json:"checked"`
			}
			if a.Store.Get("peer-info", p.ID, &cached) == nil {
				row["info"] = localizePeerInfo(reqLocale, cached.Info)
				row["checked"] = cached.Checked
			}
			ctx, cancel := context.WithTimeout(r.Context(), peerProbeTimeout)
			info, err := a.Peers.Refresh(ctx, p.ID, "")
			cancel()
			if err == nil {
				row["name"], row["endpoint"] = info["name"], info["endpoint"]
				row["online"] = true
				row["info"] = localizePeerInfo(reqLocale, info)
				row["checked"] = model.Now()
				cached.Info = info
				cached.Checked = row["checked"].(string)
				a.Store.Put("peer-info", p.ID, cached)
			} else {
				msg, key, args := i18n.LocalizeError(reqLocale, err)
				row["error"] = msg
				if key != "" {
					row["error_key"] = key
				}
				if len(args) > 0 {
					row["error_args"] = args
				}
			}
		}()
	}
	wg.Wait()
	send(w, 200, result)
}
func (a *App) jobsAPI(w http.ResponseWriter, r *http.Request) {
	reqLocale := a.requestLocale(r)
	if r.Method == "GET" {
		var jobs []model.Job
		if err := a.Store.List("job", &jobs); err != nil {
			a.fail(w, r, 500, err)
			return
		}
		for idx := range jobs {
			jobs[idx] = localizeJob(reqLocale, jobs[idx])
		}
		send(w, 200, jobs)
		return
	}
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	var req model.Request
	if err := read(w, r, &req); err != nil {
		a.fail(w, r, 400, err)
		return
	}
	if req.Target == "" {
		req.Target = a.Config.Get().NodeID
	}
	req.Mode = "route"
	j, err := a.submitTask(req, "")
	if err != nil {
		failAdmission(w, reqLocale, req, err)
		return
	}
	send(w, 202, localizeJob(reqLocale, j))
}
func (a *App) stream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		w.WriteHeader(500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	editorCtx, cancelEditors := context.WithCancel(r.Context())
	defer cancelEditors()
	pages := a.Editors.Commands(editorCtx, "web", r.URL.Query().Get("editor_page"))
	for {
		refresh := a.refreshDone()
		workersCh := a.workersDone()
		http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := fmt.Fprintf(w, "event: refresh\ndata: %s\n\n", model.Now()); err != nil {
			return
		}
		flusher.Flush()
	waitRefresh:
		for {
			select {
			case <-r.Context().Done():
				return
			case <-refresh:
				break waitRefresh
			case <-workersCh:
				workersCh = a.workersDone()
				http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
				if _, err := fmt.Fprintf(w, "event: workers\ndata: %s\n\n", model.Now()); err != nil {
					return
				}
				flusher.Flush()
			case <-tick.C:
				break waitRefresh
			case msg, ok := <-pages:
				if !ok {
					pages = nil
					continue
				}
				http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
				if _, err := fmt.Fprintf(w, "event: editor\ndata: %s\n\n", compactResult(map[string]any{"node_id": a.Config.Get().NodeID, "request": msg})); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	}
}
