package app

import (
	"net/http"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/buildinfo"
	"github.com/jackgan90/Asterhand/internal/devnodes"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/i18n"
)

func (a *App) infoFor(locale string) map[string]any {
	if !i18n.ValidLocale(locale) {
		locale = i18n.Effective()
	}
	c := a.Config.Get()
	warningKey := a.peerNetworkWarningKey(c.Endpoint, c.PeerListen)
	warning := ""
	if warningKey != "" {
		warning = i18n.T(locale, warningKey)
	}
	_, _, listenState, listenErr := a.peerListenSnapshot()
	_, dev := devnodes.Current()
	out := map[string]any{
		"development":         dev,
		"node_id":             c.NodeID,
		"name":                c.Name,
		"name_default":        c.NameDefault,
		"version":             buildinfo.Version,
		"ready":               c.ModelVerified,
		"capabilities":        executor.ConfiguredCapabilities(a.Config, c).Localize(locale),
		"endpoint":            c.Endpoint,
		"model":               c.LLM.Model,
		"agent_runtime":       c.AgentRuntime,
		"source_sha256":       buildinfo.SourceDigest,
		"bundle_identity":     executor.BundleIdentity(),
		"network_warning":     warning,
		"network_warning_key": warningKey,
		"restart_required":    a.peerListenRestartRequired(c.PeerListen),
		"peer_listen_state":   listenState,
	}
	if a.Input != nil {
		out["webview2_version"] = a.Input.Status().RuntimeVersion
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
	if r.URL.Path == "/api/roles" || strings.HasPrefix(r.URL.Path, "/api/roles/") {
		a.rolesAPI(w, r)
		return
	}
	if r.URL.Path == "/api/ui-pref/last-local-role" {
		a.uiPrefLastLocalRoleAPI(w, r)
		return
	}
	reqLocale := a.requestLocale(r)
	switch r.URL.Path {
	case "/api/info":
		send(w, http.StatusOK, a.infoFor(reqLocale))
	case "/api/stop":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		send(w, http.StatusAccepted, map[string]bool{"stopping": true})
		time.AfterFunc(100*time.Millisecond, func() { a.RequestStop(true) })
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
	case "/api/network/switch":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		a.networkSwitch(w, r)
	case "/api/group", "/api/group/discover", "/api/group/create", "/api/group/rename", "/api/group/join",
		"/api/group/join/cancel", "/api/group/join/decision", "/api/group/leave", "/api/group/remove":
		a.groupAPI(w, r)
	case "/api/stream":
		a.stream(w, r)
	default:
		http.NotFound(w, r)
	}
}
