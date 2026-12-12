package app

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/network"
)

func decode(b []byte, v any) error { return json.Unmarshal(b, v) }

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
		a.inviteAPI(w, r)
	case "/api/pair":
		a.pairAPI(w, r)
	case "/api/jobs":
		a.jobsAPI(w, r)
	case "/api/outbox":
		a.outboxAPI(w, r, reqLocale)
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
