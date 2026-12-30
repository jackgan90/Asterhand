package workers

import (
	"context"
	"encoding/json"
	"time"
)

type acpSteerHandoff struct {
	ctx         context.Context
	sid         string
	text        string
	checkCaller func() error
	res         chan error
}

// acpDialect encapsulates harness-specific ACP v1 launch, handshake, config,
// update filtering, server-request handling, steering, and error semantics so
// generic ACP transport and session machinery stays completely harness-agnostic.
type acpDialect interface {
	harnessID() string
	displayName() string
	descriptor() AdapterDescriptor
	turnIDPrefix() string
	errorPrefix() string
	initTimeout() time.Duration

	launch(ctx context.Context, spawn spawnProcessFunc, s *acpSession) (workerProcess, error)
	clientCapabilities() map[string]any
	verifyInit(s *acpSession, initResult json.RawMessage) error
	sessionMeta(s *acpSession) map[string]any
	sessionMCPServers(s *acpSession) []any
	configureSession(ctx context.Context, s *acpSession, rawSession json.RawMessage) error

	configureTurn(ctx context.Context, s *acpSession, spec TurnStartSpec) error
	promptRolePrefix(roleHint string, firstTurn bool) string
	consumeInitialApprovalEventLocked(s *acpSession) string
	awaitPromptReply(s *acpSession, curID int64, replies <-chan rpcReply, active *acpActiveTurn) rpcReply

	isFatalResumeError(err error) bool
	mapRPCError(code int, message string) error
	mapTurnErrorCode(err error) string
	emitsVisibleDelta() bool
	shouldAcceptSessionUpdateLocked(s *acpSession, active *acpActiveTurn, sessionVerified bool) bool
	handleServerRequest(s *acpSession, proc workerProcess, rawID json.RawMessage, method string, params json.RawMessage)
	classifyUnknownStopReason(stopReason string) (state, code, msg string)
}
