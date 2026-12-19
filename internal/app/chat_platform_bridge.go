package app

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/localcommands/wire"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/jackgan90/Asterhand/internal/workers"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

const chatPlatformActor = "assistant:chat"

type chatPlatformBridge struct{ app *App }

var _ workspace.PlatformBridge = (*chatPlatformBridge)(nil)

func (b *chatPlatformBridge) Capabilities() workspace.PlatformCapabilities {
	a := b.app
	return workspace.PlatformCapabilities{
		Commands: a.Commands != nil && a.Commands.ManagedAvailable(),
		Workers:  a.Harnesses != nil && a.Workers != nil,
		Nodes:    a.Peers != nil && a.Store != nil && a.Config != nil,
	}
}

func (b *chatPlatformBridge) Call(ctx context.Context, req workspace.PlatformRequest) (workspace.PlatformResult, error) {
	if err := ctx.Err(); err != nil {
		return workspace.PlatformResult{Outcome: workspace.PlatformCancelled}, err
	}
	var value any
	var err error
	switch {
	case strings.HasPrefix(req.Tool, "local_command"):
		value, err = b.app.chatCommand(ctx, req)
	case strings.HasPrefix(req.Tool, "coding_"):
		value, err = b.app.chatWorker(ctx, req)
	case req.Tool == "nodes_list":
		value, err = b.app.chatNodesList(ctx, req.Args)
	case req.Tool == "node_chat_send":
		value, err = b.app.chatNodeSend(ctx, req)
	default:
		err = platformError("invalid_request")
	}
	if err == nil {
		return workspace.PlatformResult{Value: value, Outcome: workspace.PlatformCommitted}, nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		outcome := workspace.PlatformCancelled
		if req.Tool == "coding_worker_send" && req.Action == "steer" || req.Tool == "node_chat_send" {
			outcome = workspace.PlatformUnknown
		}
		return workspace.PlatformResult{Outcome: outcome}, err
	}
	code := chatDomainErrorCode(err)
	if code == "human_required" && strings.HasPrefix(req.Tool, "coding_") && req.Action != "reply" {
		code = "authorization_revoked"
	}
	outcome := workspace.PlatformFailed
	if code == "platform_failure" && platformMutation(req) || code == "steer_failed" || req.Tool == "node_chat_send" && (code == "unknown" || code == "platform_unavailable" || code == "timeout") {
		outcome = workspace.PlatformUnknown
	}
	return workspace.PlatformResult{Outcome: outcome}, chatPlatformFailure(code, err)
}

func chatPlatformFailure(code string, err error) error {
	// Relay only the local test instance letter, never the other worker's
	// paths, prompts, identifiers or arbitrary error text.
	var api *automation.Error
	if code == "worktree_busy" && errors.As(err, &api) && api.MessageKey == "err.devnodes.worktree_busy" {
		switch node := api.Args["node"]; node {
		case "A", "B", "C":
			return &workspace.Error{Code: code, Hint: "dev_node_" + node}
		}
	}
	return platformError(code)
}

func platformMutation(req workspace.PlatformRequest) bool {
	switch req.Tool {
	case "local_command_run", "coding_worker_create", "coding_worker_send", "node_chat_send":
		return true
	}
	switch req.Action {
	case "stop", "cancel", "close":
		return true
	}
	return false
}

func platformError(code string) error { return &workspace.Error{Code: code} }

func chatDomainErrorCode(err error) string {
	var api *automation.Error
	var command *wire.Error
	var workspaceErr *workspace.Error
	var chat *conversation.Error
	switch {
	case errors.As(err, &chat):
		return normalizePlatformError(chat.Code)
	case errors.As(err, &workspaceErr):
		return workspaceErr.Code
	case errors.As(err, &api):
		return normalizePlatformError(api.Code)
	case errors.As(err, &command):
		return normalizePlatformError(command.Code)
	case errors.Is(err, store.ErrNotFound), errors.Is(err, operations.ErrMissing), errors.Is(err, workers.ErrNotFound), os.IsNotExist(err):
		return "not_found"
	case errors.Is(err, store.ErrConflict), errors.Is(err, operations.ErrConflict):
		return "conflict"
	case errors.Is(err, operations.ErrInvalid):
		return "invalid_request"
	}
	key, _, _ := i18n.ErrorDetails(err)
	switch key {
	case "err.peer.identity_changed", "err.app.peer_revoked":
		return "authorization_revoked"
	case "err.app.node_stopping":
		return "busy"
	case "err.peer.connect_failed":
		return "peer_unavailable"
	}
	return "platform_failure"
}

func normalizePlatformError(code string) string {
	switch code {
	case "invalid", "invalid_parameters", "workspace_mismatch":
		return "invalid_request"
	case "forbidden", "denied":
		return "human_required"
	case "worker_busy", "already_running":
		return "busy"
	case "unavailable", "unsupported":
		return "platform_unavailable"
	}
	return code
}
