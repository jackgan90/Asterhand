// Package transport serves the process-private loopback HTTP bridge between
// the managed OpenClaw workspace plugin and one or more workspace services.
package transport

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

// BridgeService is the narrow workspace-service interface required by the
// private HTTP bridge transport.
type BridgeService interface {
	ConfigurePDFRuntime(nodePath, workerScript, clawpdfPath string)
	PolicyRevision() string
	LookupOpState(id string) string
	VerifyTurn(run, conversation string) (contract.Scope, error)
	PermitBridge(req contract.BridgeRequest) error
	ReleaseDeniedPoll(scope contract.Scope, req contract.BridgeRequest)
	ChatPolicy() any
	RecentChatResults(req contract.BridgeRequest) ([]string, error)
	CallPlatform(ctx context.Context, req contract.BridgeRequest) (any, error)
	Register(req contract.Register) (contract.Operation, error)
	SealBatch(req contract.SealBatch) error
	AcquireBoundedPoll(ctx context.Context, id, fingerprint string, waitMs int) (map[string]any, error)
	BeginContext(ctx context.Context, req contract.Begin) (contract.Operation, error)
	CancelCall(id, detail string) error
	End(id, state, detail string) (contract.Operation, error)
	NativeRead(id, path string) ([]byte, error)
	ReadBootstrap(ctx context.Context, path string) ([]byte, error)
	NativeReadMedia(ctx context.Context, req contract.BridgeRequest) (any, error)
	NativeReadPDF(ctx context.Context, req contract.BridgeRequest) (json.RawMessage, error)
	MaterializeAttachment(ctx context.Context, req contract.BridgeRequest) (any, error)
	StatBootstrap(ctx context.Context, path string) (*contract.Entry, error)
	StatWithCall(id, path string) (*contract.Entry, error)
	ReadDirectoryContext(ctx context.Context, path string) ([]contract.Entry, error)
	ReadDirectoryWithCall(id, path string) ([]contract.Entry, error)
	SearchWithCallContext(ctx context.Context, id, path, query, cursor string, content, recursive bool) (contract.Page, error)
	Write(id, path string, data []byte, exclusive bool) (string, error)
	Remove(id, path string) error
	Mkdir(id, path string) error
	CallWeb(ctx context.Context, req contract.BridgeRequest) (any, error)
	StartExec(ctx context.Context, req contract.ExecStartRequest) (contract.ExecResult, error)
	WaitApproval(ctx context.Context, req contract.ExecApprovalWaitRequest) (contract.ExecResult, error)
	PollExec(ctx context.Context, req contract.ExecPollRequest) (contract.ExecResult, error)
	ControlExec(req contract.ExecControlRequest) (contract.ExecResult, error)
	KillExec(req contract.ExecKillRequest) (contract.ExecResult, error)
}

// Transport is a process-private file service, not the public automation API.
// Its bearer is given only to the owned adapter, never to model tool parameters.
// Control, wait and file I/O slots are separated so queued waiters or I/O floods
// never block cancellation, batch sealing or terminal completion.
type Transport struct {
	URL          string
	Token        string
	server       *http.Server
	service      BridgeService
	multi        *multiTransport
	totalSlots   chan struct{}
	ioSlots      chan struct{}
	waitSlots    chan struct{}
	controlSlots chan struct{}
}

// NewDirectTransport wraps service for direct in-process Call dispatch (without an HTTP listener).
func NewDirectTransport(service BridgeService) *Transport {
	return &Transport{service: service}
}

// NewPoolTransport creates a Transport configured only with bounded slot pools for pool-isolation tests.
func NewPoolTransport(ioCap, waitCap, controlCap int) *Transport {
	return &Transport{
		ioSlots:      make(chan struct{}, ioCap),
		waitSlots:    make(chan struct{}, waitCap),
		controlSlots: make(chan struct{}, controlCap),
	}
}

func (t *Transport) ConfigurePDFRuntime(nodePath, workerScript, clawpdfPath string) {
	if t.multi != nil {
		t.multi.mu.Lock()
		services := make([]BridgeService, 0, len(t.multi.byRole))
		for _, ep := range t.multi.byRole {
			services = append(services, ep.Service)
		}
		t.multi.mu.Unlock()
		for _, svc := range services {
			svc.ConfigurePDFRuntime(nodePath, workerScript, clawpdfPath)
		}
		return
	}
	if t.service != nil {
		t.service.ConfigurePDFRuntime(nodePath, workerScript, clawpdfPath)
	}
}

func Serve(service BridgeService) (*Transport, error) {
	return ServeWithSlots(service, 12, 24, 12)
}

func ServeWithSlots(service BridgeService, ioCap, waitCap, controlCap int) (*Transport, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	t := &Transport{
		URL:          "http://" + listener.Addr().String(),
		Token:        rand.Text(),
		service:      service,
		totalSlots:   make(chan struct{}, ioCap+waitCap+controlCap),
		ioSlots:      make(chan struct{}, ioCap),
		waitSlots:    make(chan struct{}, waitCap),
		controlSlots: make(chan struct{}, controlCap),
	}
	t.server = newHTTPServer(t)
	go func() { _ = t.server.Serve(listener) }()
	return t, nil
}

func newHTTPServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      45 * time.Second,
		IdleTimeout:       15 * time.Second,
		MaxHeaderBytes:    4096,
	}
}

func (t *Transport) Close() error { return t.server.Close() }

func isControlAction(action string) bool {
	return action == "register" || action == "seal" || action == "cancel" || action == "end" || action == "exec/kill"
}

func (t *Transport) AcquirePool(action string) (func(), bool) {
	var pool chan struct{}
	switch {
	case isControlAction(action):
		pool = t.controlSlots
	case action == "platform/call" || action == "acquire" || action == "exec/start" || action == "exec/approval_wait" || action == "exec/poll" || action == "web/search" || action == "web/fetch":
		pool = t.waitSlots
	default:
		pool = t.ioSlots
	}
	select {
	case pool <- struct{}{}:
		return func() { <-pool }, true
	default:
		return nil, false
	}
}

func (t *Transport) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/" || r.Header.Get("Origin") != "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+t.Token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	select {
	case t.totalSlots <- struct{}{}:
		defer func() { <-t.totalSlots }()
	default:
		http.Error(w, "busy", http.StatusTooManyRequests)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 3<<20)
	defer r.Body.Close()
	var req contract.BridgeRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&req) != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid_request", http.StatusBadRequest)
		return
	}
	releasePool, ok := t.AcquirePool(req.Action)
	if !ok {
		http.Error(w, "busy", http.StatusTooManyRequests)
		return
	}
	defer releasePool()

	value, err := t.Call(r.Context(), req)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	response := map[string]any{"value": value}
	if err != nil {
		code := contract.Code(err)
		if os.IsNotExist(err) {
			code = "not_found"
		}
		response = map[string]any{"error": code}
		var known *contract.Error
		if errors.As(err, &known) && known.Hint != "" {
			response["hint"] = known.Hint
		}
	}
	_ = json.NewEncoder(w).Encode(response)
}

func (t *Transport) Call(ctx context.Context, req contract.BridgeRequest) (any, error) {
	if t.multi != nil {
		return t.callMulti(ctx, req)
	}
	return t.callOnService(ctx, t.service, req)
}

func (t *Transport) callOnService(ctx context.Context, s BridgeService, req contract.BridgeRequest) (any, error) {
	if s == nil {
		return nil, contract.Fail("not_authorized")
	}
	if err := s.PermitBridge(req); err != nil {
		if req.Action == "acquire" {
			if scope, verifyErr := s.VerifyTurn(req.Run, req.Conversation); verifyErr == nil {
				s.ReleaseDeniedPoll(scope, req)
			}
		}
		return nil, err
	}
	switch req.Action {
	case "chat/policy":
		return s.ChatPolicy(), nil
	case "chat/results":
		return s.RecentChatResults(req)
	case "platform/call":
		return s.CallPlatform(ctx, req)
	case "register", "seal", "acquire", "begin", "cancel", "end":
		return callLifecycleBridge(ctx, s, req)
	case "read", "stat", "list", "search", "write", "create", "remove", "mkdir":
		return callFileBridge(ctx, s, req)
	case "media/read":
		return s.NativeReadMedia(ctx, req)
	case "media/read_pdf":
		return s.NativeReadPDF(ctx, req)
	case "attachment/materialize":
		return s.MaterializeAttachment(ctx, req)
	case "web/search", "web/fetch":
		return s.CallWeb(ctx, req)
	case "exec/start", "exec/approval_wait", "exec/poll", "exec/control", "exec/kill":
		return callExecBridge(ctx, s, req)
	default:
		return nil, contract.Fail("unsupported")
	}
}

func callLifecycleBridge(ctx context.Context, s BridgeService, req contract.BridgeRequest) (any, error) {
	switch req.Action {
	case "register":
		scope, err := s.VerifyTurn(req.Run, req.Conversation)
		if err != nil {
			return nil, err
		}
		fp := req.InputFingerprint
		if fp == "" {
			fp = req.Fingerprint
		}
		return s.Register(contract.Register{
			ID: req.ID, Batch: req.Batch, Order: req.Order, Scope: scope, Tool: req.Tool,
			InputFingerprint: fp, Targets: req.Targets, Path: req.Path, NewBytes: req.NewBytes, Summary: req.Summary, Progress: req.Progress,
		})
	case "seal":
		scope, err := s.VerifyTurn(req.Run, req.Conversation)
		if err != nil {
			return nil, err
		}
		return map[string]any{"sealed": true}, s.SealBatch(contract.SealBatch{Batch: req.Batch, Scope: scope, Items: req.Items})
	case "acquire":
		if _, err := s.VerifyTurn(req.Run, req.Conversation); err != nil {
			return nil, err
		}
		waitMs := 0
		if req.WaitMs != nil {
			waitMs = *req.WaitMs
		}
		return s.AcquireBoundedPoll(ctx, req.ID, req.Fingerprint, waitMs)
	case "begin":
		scope, err := s.VerifyTurn(req.Run, req.Conversation)
		if err != nil {
			return nil, err
		}
		return s.BeginContext(ctx, contract.Begin{
			ID: req.ID, Scope: scope, Tool: req.Tool, Targets: req.Targets,
			Path: req.Path, NewBytes: req.NewBytes, Fingerprint: req.Fingerprint, Summary: req.Summary, Progress: req.Progress,
		})
	case "cancel":
		return map[string]any{"cancelled": true}, s.CancelCall(req.ID, req.Detail)
	case "end":
		return s.End(req.ID, req.State, req.Detail)
	default:
		return nil, contract.Fail("unsupported")
	}
}

func callFileBridge(ctx context.Context, s BridgeService, req contract.BridgeRequest) (any, error) {
	switch req.Action {
	case "read":
		if req.ID != "" {
			return s.NativeRead(req.ID, req.Path)
		}
		if !req.Bootstrap {
			return nil, contract.Fail("invalid_call")
		}
		return s.ReadBootstrap(ctx, req.Path)
	case "stat":
		if req.ID == "" {
			if !req.Bootstrap {
				return nil, contract.Fail("invalid_call")
			}
			return s.StatBootstrap(ctx, req.Path)
		}
		return s.StatWithCall(req.ID, req.Path)
	case "list":
		if req.ID == "" {
			if !req.Bootstrap {
				return nil, contract.Fail("invalid_call")
			}
			return s.ReadDirectoryContext(ctx, req.Path)
		}
		return s.ReadDirectoryWithCall(req.ID, req.Path)
	case "search":
		if req.ID == "" {
			return nil, contract.Fail("invalid_call")
		}
		return s.SearchWithCallContext(ctx, req.ID, req.Path, req.Query, req.Cursor, req.Content, true)
	case "write":
		return s.Write(req.ID, req.Path, req.Data, false)
	case "create":
		return s.Write(req.ID, req.Path, req.Data, true)
	case "remove":
		return nil, s.Remove(req.ID, req.Path)
	case "mkdir":
		return nil, s.Mkdir(req.ID, req.Path)
	default:
		return nil, contract.Fail("unsupported")
	}
}

func callExecBridge(ctx context.Context, s BridgeService, req contract.BridgeRequest) (any, error) {
	switch req.Action {
	case "exec/start":
		return s.StartExec(ctx, contract.ExecStartRequest{
			CallID: req.ID, Command: req.Command, Workdir: req.Workdir, Env: req.Env, YieldMs: req.YieldMs, TimeoutSec: req.TimeoutSec,
			Escalated: req.Escalated, EscalationReason: req.EscalationReason, ExternalPaths: req.ExternalPaths,
		})
	case "exec/approval_wait":
		return s.WaitApproval(ctx, contract.ExecApprovalWaitRequest{
			CallID: req.ID, ApprovalID: req.ApprovalID, WaitMs: req.WaitMs,
		})
	case "exec/poll":
		return s.PollExec(ctx, contract.ExecPollRequest{
			CallID: req.ID, SessionID: req.SessionID, Offset: req.Offset, Limit: req.Limit, WaitMs: req.WaitMs,
		})
	case "exec/control":
		return s.ControlExec(contract.ExecControlRequest{
			CallID: req.ID, Action: req.Subaction, SessionID: req.SessionID, Offset: max(int64(0), derefInt64(req.Offset)), Limit: req.Limit,
		})
	case "exec/kill":
		return s.KillExec(contract.ExecKillRequest{
			CallID: req.ID, SessionID: req.SessionID, Reason: req.Detail,
		})
	default:
		return nil, contract.Fail("unsupported")
	}
}

func derefInt64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
