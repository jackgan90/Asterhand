package automation

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
)

const (
	defaultClientTimeout = 40 * time.Second
	defaultWriteTimeout  = 45 * time.Second
)

// MediaSendTimeoutPolicy scales write deadlines dynamically with the number of
// staged images or files attached to a send request, matching desktop chat budgets.
func MediaSendTimeoutPolicy(arguments json.RawMessage) time.Duration {
	var payload struct {
		ImageIDs      []string `json:"image_ids"`
		AttachmentIDs []string `json:"attachment_ids"`
	}
	if len(arguments) > 0 && json.Unmarshal(arguments, &payload) == nil && len(payload.ImageIDs)+len(payload.AttachmentIDs) > 0 {
		return wire.ChatTimeout("enqueue", len(payload.ImageIDs)+len(payload.AttachmentIDs)) + 15*time.Second
	}
	return defaultWriteTimeout
}

// FixedChatTimeoutPolicy aligns an operation's write deadline with a fixed
// chat wire timeout plus optional transport headroom.
func FixedChatTimeoutPolicy(action string, extra time.Duration) TimeoutPolicy {
	return func(json.RawMessage) time.Duration {
		return wire.ChatTimeout(action, 0) + extra
	}
}

// NodeChatReadTimeoutPolicy extends write deadlines dynamically when a paired
// read action streams image or file attachment data.
func NodeChatReadTimeoutPolicy(arguments json.RawMessage) time.Duration {
	var payload struct {
		Action string `json:"action"`
	}
	if len(arguments) > 0 && json.Unmarshal(arguments, &payload) == nil && (payload.Action == "image_read" || payload.Action == "file_read") {
		return wire.ChatTimeout(payload.Action, 0)
	}
	return defaultWriteTimeout
}

// defaultTimeoutPolicies serves remote CLI/MCP clients (which have no server
// Registry instance) and mirrors the declarative Definition.TimeoutPolicy entries
// registered on the server.
var defaultTimeoutPolicies = map[string]TimeoutPolicy{
	"node_chat_send":        MediaSendTimeoutPolicy,
	"conversations_send":    MediaSendTimeoutPolicy,
	"node_chat_file_sync":   FixedChatTimeoutPolicy("node_chat_file_sync", 15*time.Second),
	"node_chat_file_cancel": FixedChatTimeoutPolicy("node_chat_file_cancel", 15*time.Second),
	"node_chat_read":        NodeChatReadTimeoutPolicy,
}

// DefaultTimeoutPolicy returns the client-side dynamic timeout policy for
// operation, or nil when the operation uses the default transport deadline.
func DefaultTimeoutPolicy(operation string) TimeoutPolicy {
	return defaultTimeoutPolicies[operation]
}

// operationWriteTimeout aligns long-running media operations with the desktop
// chat transport budget while keeping default control/read deadlines tight.
func operationWriteTimeout(operation string, arguments json.RawMessage) time.Duration {
	if policy := defaultTimeoutPolicies[operation]; policy != nil {
		if d := policy(arguments); d > 0 {
			return d
		}
	}
	return defaultWriteTimeout
}

func operationClientTimeout(operation string, arguments json.RawMessage) time.Duration {
	if d := operationWriteTimeout(operation, arguments); d > defaultWriteTimeout {
		return d + 5*time.Second
	}
	return defaultClientTimeout
}

const maxPanelHTMLBytes = 4 << 20

type PanelHTMLDocument struct {
	HTML   string `json:"html"`
	Source string `json:"source"`
}

type panelHTMLResponse struct {
	Version  string `json:"api_version"`
	Instance string `json:"instance_id"`
	PanelHTMLDocument
}

type Server struct {
	PanelHTML func(callerID string) (PanelHTMLDocument, bool)
	Registry  *Registry
	Access    *Access
	server    *http.Server
	Handler   http.Handler
}

func PipeName(home, node string) string {
	hash := sha256.Sum256([]byte(strings.ToLower(home) + "\x00" + node))
	return `\\.\pipe\asterhand-automation-` + hex.EncodeToString(hash[:16])
}

func (s *Server) Start(ctx context.Context, pipe string, certificate tls.Certificate) error {
	listener, err := listenLocal(pipe)
	if err != nil {
		return err
	}
	s.Registry.Context = ctx
	handler := s.Handler
	if handler == nil {
		handler = s
	}
	s.server = &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: defaultWriteTimeout, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	go func() {
		_ = s.server.Serve(tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS13}))
	}()
	return nil
}

func (s *Server) Close(ctx context.Context) error {
	if s == nil || s.server == nil {
		return nil
	}
	return s.server.Shutdown(ctx)
}

const openPanelHeader = "X-Asterhand-Open-Panel"

func (s *Server) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if req.Method == http.MethodGet && req.URL.Path == "/v1/panel-html" && req.URL.RawQuery == "" && req.Header.Get("Origin") == "" {
		s.servePanelHTML(w, req)
		return
	}
	if req.Method == "GET" && req.URL.Path == "/v1/definitions" && req.URL.RawQuery == "" && req.Header.Get("Origin") == "" {
		token := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
		p, err := s.Access.Authenticate(token)
		if err != nil {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(Response{Version: APIVersion, Error: PublicError(err)})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"api_version":     APIVersion,
			"instance_id":     s.Registry.Instance,
			"policy_revision": p.PolicyRevision,
			"definitions":     s.Registry.Definitions(p),
		})
		return
	}
	if req.Method != "POST" || req.URL.Path != "/v1/call" || req.URL.RawQuery != "" || req.Header.Get("Origin") != "" || req.Header.Get("Content-Type") != "application/json" {
		http.Error(w, `{"error":{"code":"invalid_request"}}`, http.StatusBadRequest)
		return
	}
	token := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	if _, err := s.Access.Authenticate(token); err != nil {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(Response{Version: APIVersion, Error: PublicError(err)})
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, req.Body, MaxRequest))
	if err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	request, err := Decode[Request](b)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(Response{Version: APIVersion, Error: PublicError(err)})
		return
	}
	if deadline := s.Registry.WriteTimeout(request.Operation, request.Arguments); deadline > defaultWriteTimeout {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(deadline))
	}
	result := s.Registry.Dispatch(req.Context(), token, request)
	if result.openPanel && result.Error == nil && request.Operation == "workers_send" {
		w.Header().Set(openPanelHeader, "1")
	}
	_ = json.NewEncoder(w).Encode(result)
}

func (s *Server) servePanelHTML(w http.ResponseWriter, req *http.Request) {
	token, bearer := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	if !bearer {
		token = ""
	}
	p, err := s.Access.Authenticate(token)
	if err == nil {
		err = authorizeDesktopPanel(p)
	}
	if err != nil {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(Response{Version: APIVersion, Error: PublicError(err)})
		return
	}
	var doc PanelHTMLDocument
	var ok bool
	if s.PanelHTML != nil {
		doc, ok = s.PanelHTML(p.CallerID)
	}
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	b, err := json.Marshal(panelHTMLResponse{Version: APIVersion, Instance: s.Registry.Instance, PanelHTMLDocument: doc})
	if err != nil || len(b) > maxPanelHTMLBytes {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(Response{Version: APIVersion, Error: Fail("invalid_response", "Panel HTML exceeds the response budget")})
		return
	}
	_, _ = w.Write(b)
}

func pinnedTLS(profile Profile) (*tls.Config, error) {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(profile.Certificate)) {
		return nil, Fail("configuration", "The granted profile has an invalid server certificate")
	}
	return &tls.Config{RootCAs: roots, ServerName: profile.Node, MinVersion: tls.VersionTLS13}, nil
}
