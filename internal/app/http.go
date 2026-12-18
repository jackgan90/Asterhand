package app

import (
	"crypto/subtle"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/peer"
	"github.com/jackgan90/Asterhand/web"
)

func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func requestLocaleFor(r *http.Request, fallback string) string {
	if r != nil {
		if hdr := strings.TrimSpace(r.Header.Get("X-Asterhand-Locale")); i18n.ValidLocale(hdr) {
			return hdr
		}
	}
	if i18n.ValidLocale(fallback) {
		return fallback
	}
	return i18n.Effective()
}

func (a *App) requestLocale(r *http.Request) string {
	fallback := ""
	if a != nil && a.Input != nil {
		fallback = a.Input.Status().EffectiveLocale
	}
	return requestLocaleFor(r, fallback)
}

func errorPayload(locale string, err error) map[string]any {
	msg, key, args := i18n.LocalizeError(locale, err)
	payload := map[string]any{"error": msg}
	if key != "" {
		payload["message_key"] = key
	}
	if len(args) > 0 {
		payload["message_args"] = args
	}
	return payload
}

func failLocale(w http.ResponseWriter, locale string, status int, err error) {
	send(w, status, errorPayload(locale, err))
}

func fail(w http.ResponseWriter, status int, err error) {
	failLocale(w, i18n.Effective(), status, err)
}

func (a *App) fail(w http.ResponseWriter, r *http.Request, status int, err error) {
	failLocale(w, a.requestLocale(r), status, err)
}

func read(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 256*1024)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	return d.Decode(v)
}
func bearer(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}
func securityHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
}
func (a *App) local(w http.ResponseWriter, r *http.Request) {
	securityHeaders(w)
	if r.Host != a.webAddress {
		a.fail(w, r, 403, i18n.Err("err.http.invalid_host"))
		return
	}
	if r.URL.Path == "/health" && r.Method == "GET" {
		locale := i18n.Effective()
		localeMode := "auto"
		sysDetected := false
		if a.Input != nil {
			st := a.Input.Status()
			if i18n.ValidLocale(st.EffectiveLocale) {
				locale = st.EffectiveLocale
			}
			if st.Desired.Locale != "" {
				localeMode = st.Desired.Locale
			}
			sysDetected = st.SystemLocaleDetected
		} else {
			_, sysDetected = i18n.ResolveLocale("auto")
		}
		send(w, 200, map[string]any{
			"node_id":                a.Config.Get().NodeID,
			"pid":                    os.Getpid(),
			"locale":                 locale,
			"locale_mode":            localeMode,
			"system_locale_detected": sysDetected,
		})
		return
	}
	if r.URL.Path == "/internal/tool" {
		a.tool(w, r)
		return
	}
	if r.URL.Path == "/api/login" {
		a.login(w, r)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		if r.Method != "GET" && r.Method != "HEAD" {
			w.WriteHeader(405)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".js") || strings.HasSuffix(r.URL.Path, ".mjs") {
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		}
		http.FileServer(http.FS(web.Files)).ServeHTTP(w, r)
		return
	}
	s, ok := a.authorize(r)
	if !ok {
		a.fail(w, r, 401, i18n.Err("err.http.login_link_required"))
		return
	}
	if r.Method != "GET" && (r.Header.Get("Origin") != "http://"+a.webAddress || r.Header.Get("X-Asterhand-CSRF") != s.csrf) {
		a.fail(w, r, 403, i18n.Err("err.http.origin_failed"))
		return
	}
	if r.URL.Path == "/api/session" {
		send(w, 200, map[string]string{"csrf": s.csrf})
		return
	}
	if a.automationHumanAPI(w, r) {
		return
	}
	a.api(w, r)
}
func (a *App) login(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" || r.Header.Get("Origin") != "http://"+a.webAddress {
		a.fail(w, r, 403, i18n.Err("err.http.local_login_required"))
		return
	}
	var input struct {
		Token string `json:"token"`
	}
	if err := read(w, r, &input); err != nil {
		a.fail(w, r, 400, err)
		return
	}
	if subtle.ConstantTimeCompare([]byte(input.Token), []byte(a.loginToken)) != 1 {
		a.fail(w, r, 401, i18n.Err("err.http.invalid_token"))
		return
	}
	id := model.ID()
	s := session{expires: time.Now().Add(12 * time.Hour), csrf: model.ID()}
	a.mu.Lock()
	for k, v := range a.sessions {
		if time.Now().After(v.expires) {
			delete(a.sessions, k)
		}
	}
	a.sessions[id] = s
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: a.sessionCookieName(), Value: id, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 43200})
	send(w, 200, map[string]string{"csrf": s.csrf})
}
func (a *App) authorize(r *http.Request) (session, bool) {
	c, err := r.Cookie(a.sessionCookieName())
	if err != nil {
		return session{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[c.Value]
	return s, ok && time.Now().Before(s.expires)
}
func (a *App) tool(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if r.Method != "POST" || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		w.WriteHeader(403)
		return
	}
	var call struct {
		Tool        string          `json:"tool"`
		OperationID string          `json:"operation_id"`
		Arguments   json.RawMessage `json:"arguments"`
	}
	if err := read(w, r, &call); err != nil {
		a.fail(w, r, 400, err)
		return
	}
	token := bearer(r)
	a.mu.Lock()
	_, isProbe := a.probeTokens[token]
	if isProbe && call.Tool == "asterhand_probe" {
		a.probeTokens[token] = true
		a.mu.Unlock()
		send(w, 200, map[string]string{"status": "ready", "node_id": a.Config.Get().NodeID})
		return
	}
	a.mu.Unlock()
	w.WriteHeader(http.StatusForbidden)
}
func (a *App) remote(w http.ResponseWriter, r *http.Request) {
	securityHeaders(w)
	if strings.HasPrefix(r.URL.Path, "/v2/pair/") {
		a.receivePair(w, r)
		return
	}
	p, err := a.Peers.Authenticate(bearer(r))
	if err != nil {
		a.fail(w, r, 401, err)
		return
	}
	if r.URL.Path == "/v2/chat/approvals" {
		a.receivePeerApproval(w, r, p)
		return
	}
	if r.URL.Path == "/v2/chat/replies" {
		a.receivePeerReplies(w, r, p)
		return
	}
	if r.URL.Path == "/v2/chat/images" {
		a.receivePeerImage(w, r, p)
		return
	}
	if r.URL.Path == "/v2/chat" {
		a.receiveChat(w, r, p)
		return
	}
	if r.URL.Path == "/v1/info" && r.Method == "GET" {
		c := a.Config.Get()
		roles, rolesRev := a.activeWireRoles()
		historyRoles := a.peerArchivedHistoryRoles(p)
		send(w, 200, peer.Info{
			NodeID: c.NodeID, Name: c.Name, Endpoint: c.Endpoint,
			Protocol: peer.ProtocolVersion, Chat: p.Chat, Execute: p.Execute,
			Roles: roles, HistoryRoles: historyRoles, RolesRevision: rolesRev,
		})
		return
	}
	if r.URL.Path == "/v1/metadata" {
		a.receiveMetadata(w, r, p)
		return
	}
	http.NotFound(w, r)
}
