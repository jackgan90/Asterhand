package app

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/localcommands/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/peer"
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
		Tasks:    a.Peers != nil && a.Engine != nil && a.Store != nil && a.Config != nil,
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
	case req.Tool == "nodes_list", strings.HasPrefix(req.Tool, "node_task_"):
		value, err = b.app.chatTask(ctx, req)
	default:
		err = platformError("invalid_request")
	}
	if err == nil {
		return workspace.PlatformResult{Value: value, Outcome: workspace.PlatformCommitted}, nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		outcome := workspace.PlatformCancelled
		if req.Tool == "coding_worker_send" && req.Action == "steer" {
			outcome = workspace.PlatformUnknown
		}
		return workspace.PlatformResult{Outcome: outcome}, err
	}
	code := chatDomainErrorCode(err)
	if code == "human_required" && strings.HasPrefix(req.Tool, "coding_") && req.Action != "reply" {
		code = "authorization_revoked"
	}
	outcome := workspace.PlatformFailed
	if code == "platform_failure" && platformMutation(req) || code == "steer_failed" {
		outcome = workspace.PlatformUnknown
	}
	return workspace.PlatformResult{Outcome: outcome}, platformError(code)
}

func platformMutation(req workspace.PlatformRequest) bool {
	switch req.Tool {
	case "local_command_run", "coding_worker_create", "coding_worker_send", "node_task_submit":
		return true
	}
	switch req.Action {
	case "stop", "cancel", "close", "answer":
		return true
	}
	return false
}

func platformError(code string) error { return &workspace.Error{Code: code} }

func chatDomainErrorCode(err error) string {
	var api *automation.Error
	var command *wire.Error
	var rejection *model.TaskRejection
	var answer *peer.AnswerRejection
	var workspaceErr *workspace.Error
	switch {
	case errors.As(err, &workspaceErr):
		return workspaceErr.Code
	case errors.As(err, &api):
		return normalizePlatformError(api.Code)
	case errors.As(err, &command):
		return normalizePlatformError(command.Code)
	case errors.As(err, &rejection):
		return rejection.Code
	case errors.As(err, &answer):
		return answer.Code
	case errors.Is(err, store.ErrNotFound), errors.Is(err, operations.ErrMissing), errors.Is(err, workers.ErrNotFound), os.IsNotExist(err):
		return "not_found"
	case errors.Is(err, store.ErrConflict), errors.Is(err, operations.ErrConflict):
		return "conflict"
	case errors.Is(err, operations.ErrInvalid):
		return "invalid_request"
	}
	key, _, _ := i18n.ErrorDetails(err)
	switch key {
	case "err.app.peer_revoked", "err.app.pair_target_first", "err.app.target_unpaired_or_revoked", "err.peer.token_invalid_or_revoked", "err.tasks.project_unauthorized":
		return "authorization_revoked"
	case "err.tasks.answer_invalid", "err.app.remote_invalid_answer", "err.app.target_selector_conflict", "err.tasks.invalid_request_bounds", "err.tasks.invalid_start_before", "err.tasks.start_before_too_far":
		return "invalid_request"
	case "err.tasks.answer_attempt_mismatch", "err.tasks.answer_already_answered", "err.app.remote_answer_conflict", "err.tasks.attempt_state_changed":
		return "conflict"
	case "err.tasks.question_expired":
		return "question_expired"
	case "err.tasks.approval_local_only":
		return "human_required"
	case "err.tasks.already_finished", "err.tasks.reconcile_first":
		return "conflict"
	case "err.app.node_stopping", "err.tasks.stopping_no_accept":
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
