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

// operationWriteTimeout aligns long-running media operations with the desktop
// chat transport budget while keeping default control/read deadlines tight.
func operationWriteTimeout(operation string, arguments json.RawMessage) time.Duration {
	switch operation {
	case "node_chat_send", "conversations_send":
		var payload struct {
			ImageIDs      []string `json:"image_ids"`
			AttachmentIDs []string `json:"attachment_ids"`
		}
		if len(arguments) > 0 && json.Unmarshal(arguments, &payload) == nil && len(payload.ImageIDs)+len(payload.AttachmentIDs) > 0 {
			return wire.ChatTimeout("enqueue", len(payload.ImageIDs)+len(payload.AttachmentIDs)) + 15*time.Second
		}
	case "node_chat_file_sync", "node_chat_file_cancel":
		return wire.ChatTimeout(operation, 0) + 15*time.Second
	case "node_chat_read":
		var payload struct {
			Action string `json:"action"`
		}
		if len(arguments) > 0 && json.Unmarshal(arguments, &payload) == nil && (payload.Action == "image_read" || payload.Action == "file_read") {
			return wire.ChatTimeout(payload.Action, 0)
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

type Server struct {
	Registry *Registry
	Access   *Access
	server   *http.Server
	Handler  http.Handler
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

func (s *Server) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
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
	if deadline := operationWriteTimeout(request.Operation, request.Arguments); deadline > defaultWriteTimeout {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(deadline))
	}
	_ = json.NewEncoder(w).Encode(s.Registry.Dispatch(req.Context(), token, request))
}

func pinnedTLS(profile Profile) (*tls.Config, error) {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(profile.Certificate)) {
		return nil, Fail("configuration", "The granted profile has an invalid server certificate")
	}
	return &tls.Config{RootCAs: roots, ServerName: profile.Node, MinVersion: tls.VersionTLS13}, nil
}
